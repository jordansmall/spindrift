package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/report"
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

// Every issue demand --include-stranded counts is one recover takes.
func TestRecoverQueueScan_TakesExactlyWhatDemandCounts(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.seedThreeKinds(t)
	// Ineligible either way: no bundle, and a held lock.
	x.fc.SetIssue(forge.Issue{Number: "44", Labels: []string{x.c.FailedLabel}})
	x.addStranded(t, "45")
	release, err := dispatch.ClaimIssue(x.dir, "45")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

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

// A stranded issue is parked off agent-in-progress when recover cannot land it,
// and the bare `spindrift recover` the comment could suggest would not retake
// it: queue mode only takes agent-failed issues with a bundle, which this one
// lacks. The hand-run form with the issue number is the retry that works.
func TestRecoverQueueScan_StrandedParkCommentNamesHandRunRecover(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addStranded(t, "42")

	if code, out := x.runStranded(t); code != 0 {
		t.Fatalf("exit = %d, stdout %q, want 0", code, out)
	}

	if !slices.Contains(x.labels(t, "42"), x.c.FailedLabel) || slices.Contains(x.labels(t, "42"), x.c.InProgressLabel) {
		t.Errorf("labels = %v, want parked to %q and off %q", x.labels(t, "42"), x.c.FailedLabel, x.c.InProgressLabel)
	}
	if len(x.fc.CommentCalls) != 1 {
		t.Fatalf("comments = %+v, want one park comment", x.fc.CommentCalls)
	}
	body := x.fc.CommentCalls[0].Body
	if !strings.Contains(body, "run `spindrift recover 42` to try recover again") {
		t.Errorf("comment %q does not name the hand-run `spindrift recover 42`", body)
	}
	if strings.Contains(body, "run `spindrift recover` to") {
		t.Errorf("comment %q suggests the bare queue-mode recover, which would not retake this issue", body)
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
