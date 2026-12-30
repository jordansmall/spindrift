package recovery_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// seedManifest writes num's outbox pass manifest, as the Box's review loop
// leaves it.
func (x *takeFixture) seedManifest(num string, entries ...passmanifest.Entry) {
	x.t.Helper()
	x.must(os.MkdirAll(dispatch.OutboxDirFor(x.pwd, num), 0o755))
	passmanifest.Write(filepath.Join(dispatch.OutboxDirFor(x.pwd, num), passmanifest.FileName), entries)
}

// fakeSettle swaps the real settler for a settle.Fake, whose LandRecover hook
// stands in for the landing, with a registry of its own for the gate to mark.
func (x *takeFixture) fakeSettle() *settle.Fake {
	s := settle.NewFake()
	x.taker.Settle = s
	x.taker.Terminated = terminate.NewRegistry()
	return s
}

func TestTakeNamed_RelaysABundleWithASuccessReport(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.seedBundle("42", true)

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Landed {
		t.Fatalf("take = %+v, %v; want Landed", out, err)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the relayed draft PR %q", x.fc.Merged, draftPR)
	}
	if len(x.fc.CreateDraftPRCalls) != 1 || x.fc.CreateDraftPRCalls[0].Head != prefix+"42" {
		t.Errorf("CreateDraftPRCalls = %+v, want exactly one on %q", x.fc.CreateDraftPRCalls, prefix+"42")
	}
	if x.transitionsTo(forge.Complete) != 1 {
		t.Errorf("transitions = %v, want the settle's agent-complete", x.fc.TransitionStateCalls)
	}
}

func TestTakeNamed_RetriesATransientPRLookup(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	x.taker.Config.PRAttempts = 2
	x.taker.Config.BackoffUnit = time.Millisecond
	x.fc.OpenPRForBranchErrs = []error{errors.New("HTTP 502: Bad Gateway"), nil}

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Landed {
		t.Fatalf("take = %+v, %v; want Landed after retrying the transient lookup error", out, err)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the open PR %q", x.fc.Merged, draftPR)
	}
}

type priorFailed struct{}

func (priorFailed) PriorClaimState(string) (forge.DispatchState, bool, error) {
	return forge.Failed, true, nil
}

// Only a prior agent-complete is restored: an issue that was already
// agent-failed still misses as an error for the workflow to park.
func TestTakeNamed_AMissOnAnIssueThatWasFailedIsStillAMiss(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.taker.PriorClaim = priorFailed{}

	out, err := x.takeNamed("42")

	if err == nil || out.Result != recovery.NotTaken || out.Miss != recovery.MissNoPR {
		t.Fatalf("take = %+v, %v; want the no-PR miss as the error", out, err)
	}
	if got := x.labelsOf("42"); slices.Contains(got, labels.Complete) || !x.wroteNothing() {
		t.Errorf("labels = %v, transitions = %v, want nothing restored", got, x.fc.TransitionStateCalls)
	}
}

// A refused restore of agent-complete comments the refusal and leaves the
// original miss as the error.
func TestTakeNamed_ARefusedRestoreCommentsTheRefusalAndKeepsTheMiss(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.taker.PriorClaim = priorComplete{}
	x.fc.TransitionStateErr = &forge.TransitionRefusedError{Issue: "42", From: "In Progress", To: "Done"}

	out, err := x.takeNamed("42")

	if err == nil || err.Error() != "issue 42: no open PR" || out.Result == recovery.Declined {
		t.Fatalf("take = %+v, %v; want the original miss, not a decline", out, err)
	}
	if x.commentsOn("42", `"Done"`) != 1 || len(x.fc.CommentCalls) != 1 {
		t.Errorf("comments = %+v, want one naming the refusal", x.fc.CommentCalls)
	}
}

func TestTakeNamed_ARedLandingParksThroughTheSettleNotTheTake(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	x.fc.SetCheckStates(draftPR, []forge.RollupState{forge.StateFailure})

	out, err := x.takeNamed("42")

	if err != nil {
		t.Fatalf("take = %+v, %v; want a nil error: the gate's result is expressed through labels", out, err)
	}
	if x.fc.Merged != "" {
		t.Errorf("merged = %q, want no merge on red CI", x.fc.Merged)
	}
	if n := len(x.fc.TransitionStateCalls); n == 0 || x.fc.TransitionStateCalls[n-1].To != forge.Failed {
		t.Errorf("transitions = %v, want the settle's last to be agent-failed", x.fc.TransitionStateCalls)
	}
}

func TestTakeNamed_AnOpenPRWithNoSuccessReportIsAdoptedDespiteAnUnfinishedManifest(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.seedManifest("42", passmanifest.Entry{Pass: 1, Kind: "implement"})
	x.openPR("42")

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Landed || out.Miss != recovery.MissNone {
		t.Fatalf("take = %+v, %v; want Landed with no unreviewed decline", out, err)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the open PR %q", x.fc.Merged, draftPR)
	}
}

func TestTakeNamed_AnOpenPRWithAReadyLandPassIsAdopted(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.seedBundle("42", true)
	x.seedManifest("42",
		passmanifest.Entry{Pass: 1, Kind: "implement", OutcomeFound: true},
		passmanifest.Entry{Pass: 2, Kind: "review"},
		passmanifest.Entry{Pass: 3, Kind: "land", OutcomeFound: true},
	)
	x.openPR("42")

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Landed || x.fc.Merged != draftPR {
		t.Fatalf("take = %+v, %v, merged %q; want Landed and the open PR %q merged", out, err, x.fc.Merged, draftPR)
	}
}

// A live run holding the claim keeps its log: the take neither quarantines it
// nor leaves a lineage marker, and the issue stays in progress.
func TestTakeNamed_AHeldLockLeavesTheLiveRunsLogAndLabelsAlone(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	logPath := filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-42.log")
	x.must(os.WriteFile(logPath, []byte("live run output\n"), 0o644))
	release, err := dispatch.ClaimIssue(x.pwd, "42")
	x.must(err)
	defer release()

	out, err := x.takeNamed("42")

	if err != nil || out.Reason != recovery.ReasonLockHeld {
		t.Fatalf("take = %+v, %v; want NotTaken on a held lock", out, err)
	}
	if got, err := os.ReadFile(logPath); err != nil || string(got) != "live run output\n" {
		t.Errorf("log = %q, %v, want untouched", got, err)
	}
	for _, path := range []string{logPath + ".1", filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-42.run-lineage")} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s created while another process holds the claim", path)
		}
	}
	if got := x.labelsOf("42"); !slices.Equal(got, []string{labels.InProgress}) {
		t.Errorf("labels = %v, want still in progress", got)
	}
}

// A stop landing during the open-PR lookup, after the first checkpoint, wins
// over the unreviewed decline: it is Stopped, not a miss, and writes nothing.
func TestTakeNamed_AStopAfterTheFirstCheckpointBeatsTheUnreviewedDecline(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.seedManifest("42", passmanifest.Entry{Pass: 1, Kind: "implement"})
	x.stopDuring("OpenPRForBranch")

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Stopped || out.Miss != recovery.MissNone {
		t.Fatalf("take = %+v, %v; want Stopped with no miss", out, err)
	}
	if !x.wroteNothing() {
		t.Errorf("a stopped hand-run wrote: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
	}
}

// An abort that lands mid-landing reclaims the issue to dispatchable, never
// leaving a terminal label on it.
func TestTakeNamed_AnAbortMidLandingReturnsTheIssueToDispatchable(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	s := x.fakeSettle()
	s.On("LandRecover", x.abortAndAwaitReclaim("42"))

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped", out, err)
	}
	if len(s.RecoverCalls) != 1 {
		t.Fatalf("RecoverCalls = %d, want 1: the landing ran before the abort", len(s.RecoverCalls))
	}
	got := x.labelsOf("42")
	if !slices.Contains(got, labels.Dispatchable) || slices.Contains(got, labels.Complete) || slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want %q reclaimed and no terminal label", got, labels.Dispatchable)
	}
}

// The workflow's claim never moved a label on a hand-run, so an agent-failed
// the issue was parked with is not this run's settle and must not spare an
// in-flight landing from the reaper.
func TestTakeNamed_AnAbortMidLandingReclaimsAnIssueParkedOnFailed(t *testing.T) {
	x := newTakeFixture(t)
	x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{labels.Failed}})
	x.openPR("42")
	s := x.fakeSettle()
	s.On("LandRecover", x.abortAndAwaitReclaim("42"))

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped", out, err)
	}
	reclaimed := slices.ContainsFunc(x.fc.TransitionStateCalls, func(c forge.TransitionStateCall) bool {
		return c.Num == "42" && c.From == forge.InProgress && c.To == forge.Dispatchable
	})
	if !reclaimed {
		t.Errorf("transitions = %+v, want #42 InProgress->Dispatchable", x.fc.TransitionStateCalls)
	}
	if x.commentsOn("42", terminate.CommentSuffix) != 1 {
		t.Errorf("comments = %+v, want one reclaim comment on #42", x.fc.CommentCalls)
	}
}

// completeThenAbort stands in for a second operator signal landing the instant
// after the settle moved the issue to agent-complete, so a wrongly triggered
// reclaim shows as a transition away from it.
func (x *takeFixture) completeThenAbort(s *settle.Fake) {
	s.On("LandRecover", func(int) {
		x.must(x.fc.TransitionState("42", forge.InProgress, forge.Complete))
		close(x.abort)
	})
}

// An abort closing after the landing settled the issue must not drag it back
// to dispatchable: the take leaves the verdict and only signals the stop.
func TestTakeNamed_AnAbortAfterTheLandingSettledDoesNotReclaim(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	x.completeThenAbort(x.fakeSettle())

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Landed || !out.Signalled {
		t.Fatalf("take = %+v, %v; want Landed and Signalled", out, err)
	}
	got := x.labelsOf("42")
	if !slices.Contains(got, labels.Complete) || slices.Contains(got, labels.Dispatchable) {
		t.Errorf("labels = %v, want %q kept and not reclaimed", got, labels.Complete)
	}
	if x.commentsOn("42", terminate.CommentSuffix) != 0 {
		t.Errorf("comments = %+v, want no reclaim comment on a settled issue", x.fc.CommentCalls)
	}
}

// An abort after a failed relay settled the issue still exits as a stop, and
// parks nothing: a hand-run never parks.
func TestTakeNamed_AnAbortAfterAFailedLandingSettledIsStoppedNotParked(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	s := x.fakeSettle()
	s.RecoverErr = errors.New("relay: boom")
	x.completeThenAbort(s)

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped", out, err)
	}
	if len(s.RecoverCalls) != 1 {
		t.Fatalf("RecoverCalls = %d, want 1", len(s.RecoverCalls))
	}
	if x.transitionsTo(forge.Failed) != 0 {
		t.Errorf("transitions = %v, want no agent-failed park", x.fc.TransitionStateCalls)
	}
}

// issueReadCounter counts tracker Issue reads. The gate's abort pass reads the
// issue to see whether its settle already wrote a terminal label, so a new read
// is the proof the watcher examined it.
type issueReadCounter struct {
	forge.IssueTracker
	reads atomic.Int64
}

func (r *issueReadCounter) Issue(num string) (forge.Issue, error) {
	r.reads.Add(1)
	return r.IssueTracker.Issue(num)
}

// A hand-run whose own settle wrote agent-failed must not have that terminal
// label reclaimed when an abort lands before the gate leaves the issue.
func TestTakeNamed_AnAbortAfterItsOwnFailedSettleSparesTheLabel(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	it := &issueReadCounter{IssueTracker: x.fc}
	x.taker.Tracker = it
	s := x.fakeSettle()
	s.On("LandRecover", func(int) {
		before := it.reads.Load()
		x.must(it.TransitionState("42", forge.InProgress, forge.Failed))
		close(x.abort)
		for deadline := time.Now().Add(5 * time.Second); it.reads.Load() == before; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				panic("timed out waiting for the watcher to examine #42")
			}
		}
	})

	out, err := x.takeNamed("42")

	if err != nil || !out.Signalled {
		t.Fatalf("take = %+v, %v; want a signalled stop", out, err)
	}
	got := x.labelsOf("42")
	if !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.Dispatchable) {
		t.Errorf("labels = %v, want %q kept and no %q", got, labels.Failed, labels.Dispatchable)
	}
	if x.commentsOn("42", terminate.CommentSuffix) != 0 {
		t.Errorf("comments = %+v, want no reclaim of a settled issue", x.fc.CommentCalls)
	}
}

// pollGoroutines waits up to 2s for the goroutine count to fall back to at
// most baseline, rather than asserting on a single racy sample.
func pollGoroutines(baseline int) int {
	deadline := time.Now().Add(2 * time.Second)
	got := runtime.NumGoroutine()
	for got > baseline && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		runtime.Gosched()
		got = runtime.NumGoroutine()
	}
	return got
}

// A failed issue fetch is an early return that must still join the gate's
// abort watcher, or it lives for the life of the process.
func TestTakeNamed_AFailedIssueFetchLeaksNoWatcher(t *testing.T) {
	x := newTakeFixture(t)
	// #42 is never seeded, so Issue errors.
	runtime.GC()
	baseline := runtime.NumGoroutine()

	if _, err := x.takeNamed("42"); err == nil {
		t.Fatal("take of a missing issue = nil, want its fetch error")
	}

	runtime.GC()
	if got := pollGoroutines(baseline); got > baseline {
		t.Errorf("goroutines after the take = %d, want <= baseline %d (watcher leaked)", got, baseline)
	}
}

// A Failed take that a stop reaches right after its claim puts the issue back
// on agent-failed and reports it stopped.
func TestTake_AStopAfterTheClaimRestoresAgentFailedAndReportsStopped(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.stopDuring("TransitionState")

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped", out, err)
	}
	if !slices.Contains(x.labelsOf("42"), labels.Failed) {
		t.Errorf("labels = %v, want restored to %q", x.labelsOf("42"), labels.Failed)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonStopped {
		t.Errorf("settled = %+v, want one stopped report", x.settled)
	}
}

// A status-lifecycle tracker that refuses the restore move gets a comment and a
// transition-refused report instead of the stopped one.
func TestTake_ARefusedRestoreAfterAStopCommentsAndSettlesTransitionRefused(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.taker.Tracker = refuseRestore{x.fc}
	x.stopDuring("TransitionState")

	out, err := x.take("42")

	if err == nil || !errors.As(err, new(*forge.TransitionRefusedError)) {
		t.Fatalf("take = %+v, %v; want the restore's refusal as the error", out, err)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonTransitionRefused {
		t.Errorf("settled = %+v, want one transition-refused report", x.settled)
	}
	if x.commentsOn("42", "could not move") != 1 {
		t.Errorf("comments = %+v, want one naming the refusal", x.fc.CommentCalls)
	}
}

// refuseRestore refuses the InProgress->Failed move the way a status-lifecycle
// workflow without that edge would.
type refuseRestore struct{ forge.IssueTracker }

func (w refuseRestore) TransitionState(num string, from, to forge.DispatchState) error {
	if from == forge.InProgress && to == forge.Failed {
		return &forge.TransitionRefusedError{Issue: num, From: "In Progress", To: "Blocked"}
	}
	return w.IssueTracker.TransitionState(num, from, to)
}

// A refused park comments on the card and settles transition-refused rather
// than relay-failed.
func TestTake_ARefusedParkCommentsAndSettlesTransitionRefused(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom
	// The hook runs ahead of each call: the claim is the first, the park the second.
	x.fc.On("TransitionState", func(n int) {
		if n == 2 {
			x.fc.TransitionStateErr = &forge.TransitionRefusedError{Issue: "42", From: "In Progress", To: "Blocked"}
		}
	})

	if _, err := x.take("42"); !errors.As(err, new(*forge.TransitionRefusedError)) {
		t.Fatalf("take error = %v, want the park's refusal", err)
	}

	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonTransitionRefused {
		t.Errorf("settled = %+v, want one transition-refused report", x.settled)
	}
	if x.commentsOn("42", "could not move") != 1 {
		t.Errorf("comments = %+v, want one naming the refusal", x.fc.CommentCalls)
	}
}
