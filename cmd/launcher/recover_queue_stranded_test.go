package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/recoverrecord"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/testutil"
)

// runStranded is run with --include-stranded.
func (x *queueRecoverFixture) runStranded(t *testing.T) (int, string) {
	t.Helper()
	var out strings.Builder
	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	err := recoverQueueScan(x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), true, &out, io.Discard)
	return exitCodeFor(err), out.String()
}

// addStranded seeds an in-progress issue a dead launcher left behind: a claim
// marker and a free lock.
func (x *queueRecoverFixture) addStranded(t *testing.T, num string) {
	t.Helper()
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{x.c.InProgressLabel}})
	writeClaimMarkerFile(t, x.dir, num)
}

// openPRAt gives num's branch its own ready PR, so several issues can land in
// one test without sharing a PR.
func (x *queueRecoverFixture) openPRAt(num, url string) {
	x.fc.SetPR(forge.AgentBranchName(x.c.BranchPrefix, num), forge.PR{URL: url})
	x.fc.SetDraft(url, false)
	x.fc.SetCheckStates(url, []forge.RollupState{forge.StatePending, forge.StateSuccess, forge.StateSuccess})
}

func (x *queueRecoverFixture) complete(t *testing.T, num string) bool {
	t.Helper()
	return slices.Contains(x.labels(t, num), x.c.CompleteLabel)
}

func TestRecoverQueueScan_StrandedIssueAdoptedOnlyWithFlag(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.openPR("42", false)

	if code, _ := x.run(t); code != 2 {
		t.Fatalf("without the flag exit = %d, want 2", code)
	}
	x.assertUntouched(t)

	code, _ := x.runStranded(t)

	if code != 0 {
		t.Fatalf("with the flag exit = %d, want 0", code)
	}
	if x.fc.Merged != testReconcilePR || !x.complete(t, "42") {
		t.Errorf("Merged = %q, labels = %v, want the stranded issue's PR adopted and %q set", x.fc.Merged, x.labels(t, "42"), x.c.CompleteLabel)
	}
	if present, _ := dispatch.ClaimMarkerPresent(x.dir, "42"); present {
		t.Error("claim marker left behind after the adopt settled")
	}
}

func TestRecoverQueueScan_HeldLockAndUnmarkedInProgressSkippedEitherWay(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.openPR("42", false)
	release, err := dispatch.ClaimIssue(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// In progress with no marker: a launcher mid-claim, or one that predates markers.
	x.fc.SetIssue(forge.Issue{Number: "43", Labels: []string{x.c.InProgressLabel}})
	x.openPRAt("43", "https://example.test/pr/43")

	for _, flagged := range []bool{false, true} {
		run := x.run
		if flagged {
			run = x.runStranded
		}
		if code, _ := run(t); code != 2 {
			t.Errorf("flagged=%v exit = %d, want 2", flagged, code)
		}
	}
	if x.fc.Merged != "" || len(x.fc.CommentCalls) != 0 {
		t.Errorf("Merged = %q, comments = %v, want nothing touched", x.fc.Merged, x.fc.CommentCalls)
	}
	if present, _ := dispatch.ClaimMarkerPresent(x.dir, "42"); !present {
		t.Error("the live holder's claim marker was removed")
	}
}

// One queue holding all three kinds is drained in order: the trigger label,
// then stranded, then agent-failed.
func (x *queueRecoverFixture) seedThreeKinds(t *testing.T) {
	t.Helper()
	x.addLabeled("41", x.c.InProgressLabel)
	x.openPRAt("41", "https://example.test/pr/41")
	x.addStranded(t, "42")
	x.openPRAt("42", "https://example.test/pr/42")
	x.addFailed(t, "43", "ready")
}

func TestRecoverQueueScan_TakesTriggerThenStrandedThenFailed(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.seedThreeKinds(t)

	var done []string
	for _, want := range []string{"41", "42", "43"} {
		if code, out := x.runStranded(t); code != 0 {
			t.Fatalf("run for #%s: exit = %d, stdout %q", want, code, out)
		}
		for _, num := range []string{"41", "42", "43"} {
			if x.complete(t, num) && !slices.Contains(done, num) {
				done = append(done, num)
			}
		}
		if !slices.Equal(done, nextPrefix(want)) {
			t.Fatalf("after the run for #%s, completed = %v, want %v", want, done, nextPrefix(want))
		}
	}
	if code, _ := x.runStranded(t); code != 2 {
		t.Errorf("fourth run exit = %d, want 2 (queue empty)", code)
	}
}

func nextPrefix(last string) []string {
	all := []string{"41", "42", "43"}
	return all[:slices.Index(all, last)+1]
}

// Every issue demand --include-stranded counts is one recover takes, across
// each failed-issue ineligibility failedRecoverable mirrors from recoverIssue.
func TestRecoverQueueScan_TakesExactlyWhatDemandCounts(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.seedThreeKinds(t)
	// Ineligible either way: no bundle, and a stranded issue's held lock.
	x.fc.SetIssue(forge.Issue{Number: "44", Labels: []string{x.c.FailedLabel}})
	x.addStranded(t, "45")
	release, err := dispatch.ClaimIssue(x.dir, "45")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// Bundled failed issues, each ineligible for one reason.
	x.addFailed(t, "46", "ready")
	// Open PR, at its own URL: #43's recovery creates and merges testReconcilePR.
	x.openPRAt("46", "https://example.test/pr/46")
	// A backoff no test run can outlast keeps #47 waiting.
	x.c.TransientBackoffSecs = 3600
	x.addFailed(t, "47", "ready")
	x.seedRecord(t, "47", recoverrecord.Record{Count: 1, Last: time.Now()}) // backing off
	x.addFailed(t, "48", "ready")
	x.seedRecord(t, "48", recoverrecord.Record{Count: 1, GaveUp: true}) // gave up
	x.addFailed(t, "49", "ready")
	x.seedRecord(t, "49", recoverrecord.Record{Count: x.c.MaxRecoverAttempts}) // exhausted, give-up unposted
	x.addFailed(t, "50", "")                                                   // no self-report
	x.addFailed(t, "51", "ready")
	// Held lock: #45's stranded claim never reaches the failed path's lock check.
	releaseFailed, err := dispatch.ClaimIssue(x.dir, "51")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseFailed()

	counted, err := recoverReady(readContext{config: x.c, issueTracker: x.tracker, codeForge: x.cf, capabilities: capsFor(x.tracker, x.cf)}, x.dir, true)
	if err != nil {
		t.Fatal(err)
	}

	taken := 0
	for {
		code, out := x.runStranded(t)
		if code == 2 {
			break
		}
		if code != 0 || taken > 10 {
			t.Fatalf("exit = %d after %d runs, stdout %q", code, taken, out)
		}
		taken++
	}
	if counted != 3 || taken != counted {
		t.Errorf("demand counted %d, recover took %d, want both 3", counted, taken)
	}
	var done []string
	for n := 41; n <= 51; n++ {
		if num := strconv.Itoa(n); x.complete(t, num) {
			done = append(done, num)
		}
	}
	if want := []string{"41", "42", "43"}; !slices.Equal(done, want) {
		t.Errorf("completed = %v, want %v", done, want)
	}
}

// The recover record is the host's signal that a launcher owns the issue, so
// the lock and the marker must already be in place when it is written.
func TestRecoverQueueScan_RecoverRecordWrittenUnderLockAndMarker(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.openPR("42", false)
	// The fixture's marker carries no claim_time, so a stamped one at the record
	// can only be the fresh marker recoverStranded wrote.
	if before, err := dispatch.ClaimMarkerTime(x.dir, "42"); err != nil || !before.IsZero() {
		t.Fatalf("fixture marker claim time = %v (err %v), want the zero time", before, err)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	t.Cleanup(func() { w.Close() })
	rep := report.FromEnv(func(string) string { return strconv.Itoa(int(w.Fd())) }, os.Stderr)
	t.Cleanup(report.Install(rep))

	type seen struct {
		locked, marker bool
		claimed        time.Time
		err            error
	}
	got := make(chan seen, 1)
	var once sync.Once
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			var rec report.Record
			if err := json.Unmarshal(sc.Bytes(), &rec); err != nil || rec.Event != report.EventBox || rec.Phase != report.PhaseRecover {
				continue
			}
			var s seen
			release, claimErr := dispatch.ClaimIssue(x.dir, "42")
			if claimErr == nil {
				release()
			}
			s.locked = errors.Is(claimErr, dispatch.ErrIssueClaimed)
			s.marker, s.err = dispatch.ClaimMarkerPresent(x.dir, "42")
			if s.err == nil {
				s.claimed, s.err = dispatch.ClaimMarkerTime(x.dir, "42")
			}
			once.Do(func() { got <- s })
			return
		}
	}()
	// recoverIssue is parked on its first PR lookup, after the record, until
	// the reader has looked.
	var res seen
	x.fc.On("OpenPRForBranch", func(int) {
		select {
		case res = <-got:
		case <-time.After(10 * time.Second):
			t.Error("no recover record reached the report pipe")
		}
	})

	if code, _ := x.runStranded(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if res.err != nil || !res.locked || !res.marker || res.claimed.IsZero() {
		t.Errorf("at the recover record: lock held = %v, marker present = %v, claim time = %v (err %v), want a lock and a freshly stamped marker", res.locked, res.marker, res.claimed, res.err)
	}
}

// A stranded issue with nothing to salvage is released to dispatchable, not
// parked: its launcher died, the work did not fail. The attempt record is
// bumped so the release is backed off.
func TestRecoverQueueScan_StrandedWithNothingToSalvageIsReleased(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	path := stampPrimaryLog(t, x.dir, "42")
	read := testutil.InstallPipeReporter(t)

	if code, out := x.runStranded(t); code != 0 {
		t.Fatalf("exit = %d, stdout %q, want 0", code, out)
	}

	labels := x.labels(t, "42")
	if !slices.Contains(labels, x.c.Label) || slices.Contains(labels, x.c.InProgressLabel) || slices.Contains(labels, x.c.FailedLabel) {
		t.Errorf("labels = %v, want released to %q and off %q and %q", labels, x.c.Label, x.c.InProgressLabel, x.c.FailedLabel)
	}
	if len(x.fc.CommentCalls) != 1 || !strings.Contains(x.fc.CommentCalls[0].Body, "released this issue") || !strings.Contains(x.fc.CommentCalls[0].Body, "launcher stopped") {
		t.Errorf("comments = %+v, want one saying the issue was released after its launcher stopped", x.fc.CommentCalls)
	}
	requireRecoverSettled(t, path, "dispatchable", "released", report.OutcomeReleased, read())
	if rec := recoverrecord.LoadStranded(x.dir, "42"); rec.Count != 1 || rec.Last.IsZero() {
		t.Errorf("attempt record = %+v, want Count 1 and a stamped Last", rec)
	}
}

// A bundle without a genuine success self-report is not worth relaying: the
// strict gate releases the issue instead.
func TestRecoverQueueScan_StrandedBundleWithoutSuccessReportIsReleased(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.seedBundle(t, "42")

	if code, out := x.runStranded(t); code != 0 {
		t.Fatalf("exit = %d, stdout %q, want 0", code, out)
	}

	if labels := x.labels(t, "42"); !slices.Contains(labels, x.c.Label) || slices.Contains(labels, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want released to %q", labels, x.c.Label)
	}
	if len(x.fc.RelayBundleCalls) != 0 {
		t.Errorf("relay calls = %+v, want none", x.fc.RelayBundleCalls)
	}
	if len(x.fc.CommentCalls) != 1 || strings.Contains(x.fc.CommentCalls[0].Body, "no relayed bundle") {
		t.Errorf("comments = %+v, want one that does not claim there was no bundle", x.fc.CommentCalls)
	}
	if rec := recoverrecord.LoadStranded(x.dir, "42"); rec.Count != 1 {
		t.Errorf("attempt record = %+v, want Count 1", rec)
	}
}

// A stop that closes after the first checkpoint, here during the open-PR
// lookup, parks the stranded issue as stopped rather than releasing it.
func TestRecoverQueueScan_StrandedStopAfterFirstCheckpointIsParkedNotReleased(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	stop := withControlledStop(t)
	x.fc.On("OpenPRForBranch", func(int) { stop() })

	code, _ := x.runStranded(t)

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	labels := x.labels(t, "42")
	if !slices.Contains(labels, x.c.FailedLabel) || slices.Contains(labels, x.c.Label) {
		t.Errorf("labels = %v, want parked on %q and not released to %q", labels, x.c.FailedLabel, x.c.Label)
	}
	if rec := recoverrecord.LoadStranded(x.dir, "42"); rec.Count != 0 {
		t.Errorf("attempt record = %+v, want Count 0", rec)
	}
}

func TestRecoverQueueScan_StrandedBundleWithSuccessReportIsRelayed(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.seedBundle(t, "42")
	x.seedReport(t, "42", forge.AgentBranchName(x.c.BranchPrefix, "42"), "ready")

	if code, out := x.runStranded(t); code != 0 {
		t.Fatalf("exit = %d, stdout %q, want 0", code, out)
	}

	if len(x.fc.RelayBundleCalls) != 1 || !x.complete(t, "42") {
		t.Errorf("relay calls = %+v, labels = %v, want the bundle relayed and %q set", x.fc.RelayBundleCalls, x.labels(t, "42"), x.c.CompleteLabel)
	}
}

// noDraftForge is a PR-shaped, relay-capable Code Forge that cannot open a
// draft PR, so a relay on it opens nothing without error.
type noDraftForge struct {
	forge.CodeForge
	forge.PRForge
	forge.BundleRelay
}

// A relay that opens nothing without error (here a forge with no DraftPRCreator)
// is a failed relay, not nothing to salvage: the bundle carried a success
// report, so the issue is parked for a retry, never released to be redispatched
// over its work (issue #8462).
func TestRecoverQueueScan_StrandedRelayThatOpensNothingIsParkedNotReleased(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.seedBundle(t, "42")
	x.seedReport(t, "42", forge.AgentBranchName(x.c.BranchPrefix, "42"), "ready")
	gh := x.fc.AsGithub()
	x.cf = noDraftForge{CodeForge: gh, PRForge: gh.(forge.PRForge), BundleRelay: gh.(forge.BundleRelay)}
	caps := capsFor(x.tracker, x.cf)
	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)

	err := recoverQueueScan(x.c, x.tracker, x.cf, caps, x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), true, io.Discard, io.Discard)
	if code := exitCodeFor(err); code != 0 {
		t.Fatalf("exit = %d, err %v, want 0", code, err)
	}

	labels := x.labels(t, "42")
	if !slices.Contains(labels, x.c.FailedLabel) || slices.Contains(labels, x.c.Label) || slices.Contains(labels, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want parked on %q and not released to %q", labels, x.c.FailedLabel, x.c.Label)
	}
	if len(x.fc.CommentCalls) != 1 {
		t.Fatalf("comments = %+v, want one park comment", x.fc.CommentCalls)
	}
	if body := x.fc.CommentCalls[0].Body; !strings.Contains(body, "run `spindrift recover 42` to try recover again") {
		t.Errorf("comment %q does not name the hand-run `spindrift recover 42`", body)
	}
	if rec := recoverrecord.LoadStranded(x.dir, "42"); rec.Count != 0 {
		t.Errorf("attempt record = %+v, want Count 0", rec)
	}
}

// A stranded issue whose review loop stopped before its land pass has unreviewed
// work, not nothing to salvage: it is parked for triage, never released to be
// redispatched over it (issue #8462).
func TestRecoverQueueScan_StrandedUnreviewedBundleIsParkedNotReleased(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.seedBundle(t, "42")
	x.seedReport(t, "42", forge.AgentBranchName(x.c.BranchPrefix, "42"), "ready")
	x.seedManifest(t, "42",
		passmanifest.Entry{Pass: 1, Kind: "implement", OutcomeFound: true},
		passmanifest.Entry{Pass: 2, Kind: "review"},
	)

	_, out := x.runStranded(t)

	labels := x.labels(t, "42")
	if !slices.Contains(labels, x.c.FailedLabel) || slices.Contains(labels, x.c.Label) || slices.Contains(labels, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want parked on %q and not released to %q", labels, x.c.FailedLabel, x.c.Label)
	}
	if !strings.Contains(out, dispatchrecord.UnreviewedNote+"; needs human triage") {
		t.Errorf("stdout = %q, want the needs-human-triage note", out)
	}
	if len(x.fc.RelayBundleCalls) != 0 || x.fc.Merged != "" {
		t.Errorf("relays = %+v, Merged = %q, want nothing landed", x.fc.RelayBundleCalls, x.fc.Merged)
	}
	if rec := recoverrecord.LoadStranded(x.dir, "42"); rec.Count != 0 {
		t.Errorf("attempt record = %+v, want Count 0", rec)
	}
}

// An issue that was complete before the launcher claimed it gets that state
// back, not a release to dispatchable that would redo finished work.
func TestRecoverQueueScan_StrandedPriorCompleteRestoredNotReleased(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.fc.PriorClaimStates = map[string]forge.DispatchState{"42": forge.Complete}

	if code, out := x.runStranded(t); code != 0 {
		t.Fatalf("exit = %d, stdout %q, want 0", code, out)
	}

	labels := x.labels(t, "42")
	if !slices.Contains(labels, x.c.CompleteLabel) || slices.Contains(labels, x.c.Label) {
		t.Errorf("labels = %v, want %q restored and %q not set", labels, x.c.CompleteLabel, x.c.Label)
	}
}

// The stranded set is read before the claim, so a hand-run recover can settle
// an issue in between; adopting it then would run recover on a settled issue.
func TestRecoverStranded_IssueSettledBeforeClaimIsSkipped(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{x.c.CompleteLabel}})
	writeClaimMarkerFile(t, x.dir, "42")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	t.Cleanup(func() { w.Close() })
	rep := report.FromEnv(func(string) string { return strconv.Itoa(int(w.Fd())) }, os.Stderr)
	t.Cleanup(report.Install(rep))

	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	var out strings.Builder
	err = recoverStranded(make(chan struct{}), make(chan struct{}), x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), "42", &out, io.Discard)

	if !errors.Is(err, errRecoverIneligible) {
		t.Fatalf("err = %v, want errRecoverIneligible", err)
	}
	w.Close()
	if recs, _ := io.ReadAll(r); len(recs) != 0 {
		t.Errorf("report pipe got %q, want no recover record", recs)
	}
	if len(x.fc.CommentCalls) != 0 || x.fc.Merged != "" {
		t.Errorf("comments = %v, Merged = %q, want nothing touched", x.fc.CommentCalls, x.fc.Merged)
	}
	if present, _ := dispatch.ClaimMarkerPresent(x.dir, "42"); present {
		t.Error("claim marker left behind after the skip")
	}
	release, claimErr := dispatch.ClaimIssue(x.dir, "42")
	if claimErr != nil {
		t.Fatalf("lock still held after the skip: %v", claimErr)
	}
	release()
}

// A released issue is dispatchable, so a launcher that dies on it again strands
// it again; that second strand waits out the backoff instead of looping through
// release.
func TestRecoverQueueScan_RepeatedlyStrandedIssueIsBackedOff(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.c.TransientBackoffSecs = 3600
	x.addStranded(t, "42")
	if code, out := x.runStranded(t); code != 0 {
		t.Fatalf("first run exit = %d, stdout %q, want 0", code, out)
	}
	x.addStranded(t, "42") // the re-dispatched launcher died again
	comments := len(x.fc.CommentCalls)

	if code, out := x.runStranded(t); code != 2 {
		t.Fatalf("second run exit = %d, stdout %q, want 2 (queue empty)", code, out)
	}

	if !slices.Contains(x.labels(t, "42"), x.c.InProgressLabel) || len(x.fc.CommentCalls) != comments {
		t.Errorf("labels = %v, comments = %d, want #42 left in progress and no second release", x.labels(t, "42"), len(x.fc.CommentCalls))
	}
	if rec := recoverrecord.LoadStranded(x.dir, "42"); rec.Count != 1 {
		t.Errorf("attempt record = %+v, want Count 1", rec)
	}
	if n, err := recoverReady(x.recoverDemandContext(), x.dir, true); err != nil || n != 0 {
		t.Errorf("demand counted %d (err %v), want 0 while backing off", n, err)
	}

	rec := recoverrecord.LoadStranded(x.dir, "42")
	rec.Last = time.Now().Add(-2 * time.Hour)
	if err := rec.Save(); err != nil {
		t.Fatal(err)
	}
	if n, err := recoverReady(x.recoverDemandContext(), x.dir, true); err != nil || n != 1 {
		t.Errorf("demand counted %d (err %v), want 1 once the backoff elapsed", n, err)
	}
	if code, out := x.runStranded(t); code != 0 {
		t.Fatalf("third run exit = %d, stdout %q, want 0", code, out)
	}
	if rec := recoverrecord.LoadStranded(x.dir, "42"); rec.Count != 2 {
		t.Errorf("attempt record = %+v, want Count 2 after the second release", rec)
	}
}

// failRelease fails the InProgress->Dispatchable transition a release makes.
type failRelease struct {
	forge.IssueTracker
}

func (w failRelease) TransitionState(num string, from, to forge.DispatchState) error {
	if from == forge.InProgress && to == forge.Dispatchable {
		return errors.New("transition: boom")
	}
	return w.IssueTracker.TransitionState(num, from, to)
}

// One transient forge error on the release must not spend a strand: the next
// scan would bump again for the same launcher death and park one strand early.
func TestRecoverQueueScan_FailedReleaseDoesNotSpendAStrand(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.seedStrandedRecord(t, "42")
	prior := recoverrecord.LoadStranded(x.dir, "42")
	x.tracker = failRelease{IssueTracker: x.fc}

	if code, out := x.runStranded(t); code == 0 {
		t.Fatalf("exit = %d, stdout %q, want the failed release surfaced", code, out)
	}

	got := recoverrecord.LoadStranded(x.dir, "42")
	if got.Count != prior.Count || !got.Last.Equal(prior.Last) {
		t.Errorf("stranded record = %+v, want the prior %+v restored", got, prior)
	}
}

// With no earlier record, a failed release must leave none on disk rather than
// a zero-count file.
func TestRecoverQueueScan_FirstStrandFailedReleaseLeavesNoRecord(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.tracker = failRelease{IssueTracker: x.fc}

	if code, out := x.runStranded(t); code == 0 {
		t.Fatalf("exit = %d, stdout %q, want the failed release surfaced", code, out)
	}

	if _, err := os.Stat(recoverrecord.StrandedPath(x.dir, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stranded record stat err = %v, want none after a failed first release", err)
	}
}

// failPark fails the InProgress->Failed transition a park makes.
type failPark struct {
	forge.IssueTracker
}

func (w failPark) TransitionState(num string, from, to forge.DispatchState) error {
	if from == forge.InProgress && to == forge.Failed {
		return errors.New("transition: boom")
	}
	return w.IssueTracker.TransitionState(num, from, to)
}

// One transient forge error on the park must not spend a strand either: the
// next scan would bump past the cap and the comment would name MAX+1 runs.
func TestRecoverQueueScan_FailedParkDoesNotSpendAStrand(t *testing.T) {
	x := newQueueRecoverFixture(t)
	max := x.c.MaxRecoverAttempts
	x.addStranded(t, "42")
	prior := recoverrecord.LoadStranded(x.dir, "42")
	prior.Count, prior.Last = max-1, time.Now().Add(-time.Hour)
	if err := prior.Save(); err != nil {
		t.Fatal(err)
	}
	x.tracker = failPark{IssueTracker: x.fc}

	if code, out := x.runStranded(t); code == 0 {
		t.Fatalf("exit = %d, stdout %q, want the failed park surfaced", code, out)
	}
	got := recoverrecord.LoadStranded(x.dir, "42")
	if got.Count != prior.Count || !got.Last.Equal(prior.Last) {
		t.Fatalf("stranded record = %+v, want the prior %+v restored", got, prior)
	}

	x.tracker = x.fc
	x.addStranded(t, "42") // still stranded for the next scan
	if code, out := x.runStranded(t); code != 0 || !strings.Contains(out, "#42  status=failed") {
		t.Fatalf("retry exit = %d, stdout %q, want 0 and status=failed", code, out)
	}
	body := x.fc.CommentCalls[len(x.fc.CommentCalls)-1].Body
	if want := fmt.Sprintf("on %d consecutive runs", max); !strings.Contains(body, want) {
		t.Errorf("park comment %q lacks %q", body, want)
	}
}

// A launcher that keeps dying on the same issue would loop release, dispatch,
// strand forever; the MAX_RECOVER_ATTEMPTS-th strand parks it on agent-failed
// for a human instead, under the default backoff unit.
func TestRecoverQueueScan_RepeatedlyStrandedIssueIsParkedAtTheCap(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.c.TransientBackoffSecs = loadConfig(nil).TransientBackoffSecs
	for strand := 1; strand < x.c.MaxRecoverAttempts; strand++ {
		x.addStranded(t, "42")
		if code, out := x.runStranded(t); code != 0 {
			t.Fatalf("strand %d exit = %d, stdout %q, want 0", strand, code, out)
		}
		if labels := x.labels(t, "42"); !slices.Contains(labels, x.c.Label) || slices.Contains(labels, x.c.FailedLabel) {
			t.Fatalf("strand %d labels = %v, want released to %q", strand, labels, x.c.Label)
		}
		rec := recoverrecord.LoadStranded(x.dir, "42")
		rec.Last = time.Now().Add(-time.Hour)
		if err := rec.Save(); err != nil {
			t.Fatal(err)
		}
	}
	releases := len(x.fc.CommentCalls)

	x.addStranded(t, "42")
	code, out := x.runStranded(t)

	if code != 0 || !strings.Contains(out, "#42  status=failed") {
		t.Fatalf("final strand exit = %d, stdout %q, want 0 and status=failed", code, out)
	}
	labels := x.labels(t, "42")
	if !slices.Contains(labels, x.c.FailedLabel) || slices.Contains(labels, x.c.Label) || slices.Contains(labels, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want parked on %q only", labels, x.c.FailedLabel)
	}
	if len(x.fc.CommentCalls) != releases+1 {
		t.Fatalf("comments = %+v, want exactly one park comment after %d release comments", x.fc.CommentCalls, releases)
	}
	body := x.fc.CommentCalls[releases].Body
	for _, want := range []string{"parked", "launcher stopped before settling", strconv.Itoa(x.c.MaxRecoverAttempts), x.c.Label} {
		if !strings.Contains(body, want) {
			t.Errorf("park comment %q lacks %q", body, want)
		}
	}
	if _, err := os.Stat(recoverrecord.StrandedPath(x.dir, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stranded record stat err = %v, want it removed once parked", err)
	}
}

// An adopted issue whose PR is red goes through the merge gate's fix pass, run
// by the factory's runner like any other.
func TestRecoverQueueScan_StrandedRedPRRunsFixPass(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")
	x.openPR("42", false)
	x.fc.SetCheckStates(testReconcilePR, []forge.RollupState{forge.StateFailure})

	var fixPasses []string
	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		if box.Issue == "42" && box.Env["FIX_PASS"] != "" && box.Env["FIX_PASS"] != "0" {
			fixPasses = append(fixPasses, box.Env["FIX_PASS"])
		}
		return nil
	}
	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	var out strings.Builder
	err := recoverQueueScan(x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, fr), ws, ws.Registry(), true, &out, io.Discard)

	if err != nil {
		t.Fatalf("err = %v, stdout %q", err, out.String())
	}
	if len(fixPasses) == 0 {
		t.Errorf("no fix pass ran for the red stranded PR; stdout %q", out.String())
	}
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want no merge of a red PR", x.fc.Merged)
	}
}

// seedStrandedRecord leaves num a count from an earlier launcher death, due for
// another adoption.
func (x *queueRecoverFixture) seedStrandedRecord(t *testing.T, num string) {
	t.Helper()
	rec := recoverrecord.LoadStranded(x.dir, num)
	rec.Count, rec.Last = 1, time.Now().Add(-time.Hour)
	if err := rec.Save(); err != nil {
		t.Fatal(err)
	}
}

// A live launcher settling an adopted issue ends the run of launcher deaths the
// stranded record counts, so a later death starts at one, not at the cap.
func TestRecoverQueueScan_StrandedAdoptionThatLandsClearsTheStrandedRecord(t *testing.T) {
	cases := map[string]func(x *queueRecoverFixture, t *testing.T){
		"open PR": func(x *queueRecoverFixture, t *testing.T) { x.openPR("42", false) },
		"relayed bundle": func(x *queueRecoverFixture, t *testing.T) {
			x.seedBundle(t, "42")
			x.seedReport(t, "42", forge.AgentBranchName(x.c.BranchPrefix, "42"), "ready")
		},
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			x.addStranded(t, "42")
			seed(x, t)
			x.seedStrandedRecord(t, "42")

			if code, out := x.runStranded(t); code != 0 {
				t.Fatalf("exit = %d, stdout %q, want 0", code, out)
			}

			if !x.complete(t, "42") {
				t.Fatalf("labels = %v, want %q: the adoption should have landed", x.labels(t, "42"), x.c.CompleteLabel)
			}
			if _, err := os.Stat(recoverrecord.StrandedPath(x.dir, "42")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stranded record stat err = %v, want it removed once settled", err)
			}
		})
	}
}
