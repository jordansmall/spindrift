package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/seambundle"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// queueRecoverFixture is a github-shaped tracker plus a working dir whose
// outbox and logs recoverQueueOne reads. The working dir is also the process's
// cwd, because the settler resolves the outbox through os.Getwd.
type queueRecoverFixture struct {
	c  config
	fc *forge.Fake
	// tracker is what recoverQueueOne drives: fc itself by default, or fc in
	// another adapter shape.
	tracker forge.IssueTracker
	cf      forge.CodeForge
	dir     string
}

func newQueueRecoverFixture(t *testing.T) *queueRecoverFixture {
	t.Helper()
	c := reconcileConfig()
	c.MaxRecoverAttempts = 3
	fc := forge.NewFake(dispatchLabels(c))
	fc.CreateDraftPRURL = testReconcilePR
	fc.SetCheckStates(testReconcilePR, []forge.RollupState{forge.StatePending, forge.StateSuccess, forge.StateSuccess})
	dir := tempLogDir(t)
	t.Chdir(dir)
	return &queueRecoverFixture{c: c, fc: fc, tracker: fc, cf: fc.AsGithub(), dir: dir}
}

// addFailed seeds an agent-failed issue with a bundle and a self-report line.
// An empty report writes no log at all.
func (x *queueRecoverFixture) addFailed(t *testing.T, num, report string) {
	t.Helper()
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{x.c.FailedLabel}})
	x.seedBundle(t, num)
	if report == "" {
		return
	}
	x.seedReport(t, num, forge.AgentBranchName(x.c.BranchPrefix, num), report)
}

func (x *queueRecoverFixture) seedOutbox(t *testing.T, num string) string {
	t.Helper()
	outbox := dispatch.OutboxDirFor(x.dir, num)
	if err := os.MkdirAll(outbox, 0o755); err != nil {
		t.Fatal(err)
	}
	return outbox
}

func (x *queueRecoverFixture) seedBundle(t *testing.T, num string) {
	t.Helper()
	outbox := x.seedOutbox(t, num)
	if err := os.WriteFile(filepath.Join(outbox, seambundle.FileName), []byte("bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (x *queueRecoverFixture) seedReport(t *testing.T, num, landing, status string) {
	t.Helper()
	// The marker a real Box run's Run() leaves, so recover's EnsureRunLineage
	// keeps this log rather than quarantining it as a prior run's.
	if err := os.WriteFile(filepath.Join(dispatch.HostLogDirFor(x.dir), "issue-"+num+".run-lineage"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dispatch.HostLogDirFor(x.dir), "issue-"+num+".log")
	if err := os.WriteFile(log, []byte("SPINDRIFT_OUTCOME: issue="+num+" landing="+landing+" status="+status+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// claimed lists the issues a recover run moved Failed->InProgress.
func (x *queueRecoverFixture) claimed() []string {
	var nums []string
	for _, call := range x.fc.TransitionStateCalls {
		if call.From == forge.Failed && call.To == forge.InProgress {
			nums = append(nums, call.Num)
		}
	}
	return nums
}

func (x *queueRecoverFixture) run(t *testing.T) (int, string) {
	t.Helper()
	return x.runWith(t, capsFor(x.tracker, x.cf))
}

func (x *queueRecoverFixture) runWith(t *testing.T, caps forge.Capabilities) (int, string) {
	t.Helper()
	var out strings.Builder
	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	err := recoverQueueOne(x.c, x.tracker, x.cf, caps, x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), &out, io.Discard)
	return exitCodeFor(err), out.String()
}

func (x *queueRecoverFixture) labels(t *testing.T, num string) []string {
	t.Helper()
	iss, err := x.fc.Issue(num)
	if err != nil {
		t.Fatalf("issue %s: %v", num, err)
	}
	return iss.Labels
}

func (x *queueRecoverFixture) assertUntouched(t *testing.T) {
	t.Helper()
	if len(x.fc.TransitionStateCalls) != 0 || len(x.fc.CommentCalls) != 0 {
		t.Errorf("tracker written: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
	}
}

func (x *queueRecoverFixture) assertStillAmbiguous(t *testing.T, num string) {
	t.Helper()
	if got := x.labels(t, num); !slices.Equal(got, []string{dispatchLabels(x.c).Ambiguous}) {
		t.Errorf("%s labels = %v, want only the ambiguous label", num, got)
	}
}

// seedRecord saves seed as num's attempt record; an empty seed.Bundle means the
// issue's current outbox bundle.
func (x *queueRecoverFixture) seedRecord(t *testing.T, num string, seed record.Record) {
	t.Helper()
	bundle := seed.Bundle
	if bundle == "" {
		id, err := record.BundleID(x.dir, num)
		if err != nil {
			t.Fatal(err)
		}
		bundle = id
	}
	rec := record.LoadAttempt(x.dir, num, bundle)
	rec.Count, rec.Last, rec.GaveUp, rec.LastError = seed.Count, seed.Last, seed.GaveUp, seed.LastError
	rec.WorkflowPermissionDenied = seed.WorkflowPermissionDenied
	if err := rec.Save(); err != nil {
		t.Fatal(err)
	}
}

// sharedFailedStatus simulates a Jira site that maps failed and ambiguous to
// one status: ListIssues(Failed) also returns the ambiguous cards, ahead of
// the genuinely failed ones, though they never wear the failed label.
type sharedFailedStatus struct {
	forge.IssueTracker
}

func (s sharedFailedStatus) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	failed, err := s.IssueTracker.ListIssues(state)
	if err != nil || state != forge.Failed {
		return failed, err
	}
	ambiguous, err := s.IssueTracker.ListIssues(forge.Ambiguous)
	if err != nil {
		return nil, err
	}
	return append(ambiguous, failed...), nil
}

// addAmbiguous seeds an issue the pre-implement gate halted: the ambiguous
// label, an empty outbox (the shape resetOutboxDir leaves) and an ambiguous
// self-report. A leftover bundle is a separate seedBundle.
func (x *queueRecoverFixture) addAmbiguous(t *testing.T, num string) {
	t.Helper()
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{dispatchLabels(x.c).Ambiguous}})
	x.seedOutbox(t, num)
	x.seedReport(t, num, "none", "ambiguous")
}

func TestRecoverQueueOne_ReadyBundleNoPRMergesAndCompletes(t *testing.T) {
	shapes := []struct {
		name    string
		tracker func(*forge.Fake) forge.IssueTracker
	}{
		{"github", func(fc *forge.Fake) forge.IssueTracker { return fc }},
		{"forgejo", func(fc *forge.Fake) forge.IssueTracker { return fc.AsForgejoShaped() }},
	}
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			x.tracker = shape.tracker(x.fc)
			x.addFailed(t, "42", "ready")

			code, _ := x.run(t)

			if code != 0 {
				t.Errorf("exit = %d, want 0", code)
			}
			if x.fc.Merged != testReconcilePR {
				t.Errorf("Merged = %q, want %q", x.fc.Merged, testReconcilePR)
			}
			got := x.labels(t, "42")
			if !slices.Contains(got, x.c.CompleteLabel) || slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.InProgressLabel) {
				t.Errorf("labels = %v, want %q only of the lifecycle labels", got, x.c.CompleteLabel)
			}
			if len(x.fc.TransitionStateCalls) == 0 {
				t.Fatalf("no tracker transitions recorded, want a 42 Failed->InProgress claim first")
			}
			first := x.fc.TransitionStateCalls[0]
			if first.Num != "42" || first.From != forge.Failed || first.To != forge.InProgress {
				t.Errorf("first transition = %+v, want 42 Failed->InProgress", first)
			}
		})
	}
}

func TestRecoverQueueOne_IneligibleIssuesAreLeftUntouched(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, x *queueRecoverFixture)
	}{
		{"blocked self-report", func(t *testing.T, x *queueRecoverFixture) { x.addFailed(t, "42", "blocked") }},
		{"no self-report", func(t *testing.T, x *queueRecoverFixture) { x.addFailed(t, "42", "") }},
		{"open PR", func(t *testing.T, x *queueRecoverFixture) {
			x.addFailed(t, "42", "ready")
			x.fc.SetPR(forge.AgentBranchName(x.c.BranchPrefix, "42"), forge.PR{URL: testReconcilePR})
		}},
		{"no bundle", func(t *testing.T, x *queueRecoverFixture) {
			x.addFailed(t, "42", "ready")
			if err := os.Remove(filepath.Join(dispatch.OutboxDirFor(x.dir, "42"), seambundle.FileName)); err != nil {
				t.Fatal(err)
			}
		}},
		{"not labelled agent-failed", func(t *testing.T, x *queueRecoverFixture) {
			x.addFailed(t, "42", "ready")
			x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{x.c.CompleteLabel}})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			tc.setup(t, x)

			code, _ := x.run(t)

			if code != 2 {
				t.Errorf("exit = %d, want 2", code)
			}
			x.assertUntouched(t)
			if x.fc.Merged != "" {
				t.Errorf("Merged = %q, want none", x.fc.Merged)
			}
		})
	}
}

func TestRecoverQueueOne_HeldHostClaimIsSkipped(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	release, err := dispatch.ClaimIssue(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	code, out := x.run(t)

	if code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	if !strings.Contains(out, "status=skipped") {
		t.Errorf("output = %q, want a skipped line", out)
	}
	x.assertUntouched(t)
}

func TestRecoverQueueOne_RelayFailureEndsAgentFailed(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")

	code, out := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0 (an issue was attempted)", code)
	}
	if !strings.Contains(out, "relay bundle failed: relay: boom") {
		t.Errorf("output = %q, want the relay cause on the per-attempt line", out)
	}
	if len(x.fc.CommentCalls) != 0 {
		t.Errorf("comments = %v, want none for an intermediate failure", x.fc.CommentCalls)
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.InProgressLabel) || slices.Contains(got, x.c.CompleteLabel) {
		t.Errorf("labels = %v, want %q only of the lifecycle labels", got, x.c.FailedLabel)
	}
}

func TestRecoverQueueOne_StopSignalExitsSevenWithoutParking(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	withClosedStopSignal(t)

	code, _ := x.run(t)

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	x.assertUntouched(t)
	if got := x.labels(t, "42"); !slices.Contains(got, x.c.FailedLabel) {
		t.Errorf("labels = %v, want agent-failed kept", got)
	}
}

func TestRecoverQueueOne_AttemptsOnlyOneEligibleIssue(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "41", "ready")
	x.addFailed(t, "42", "ready")

	code, _ := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0", code)
	}
	if started := x.claimed(); len(started) != 1 {
		t.Errorf("issues claimed = %v, want exactly one", started)
	}
}

// On a status shared with failed, queue recover skips an ambiguous-halted
// card: no claim, relay, label change or merge. Queue mode only: the hand-run
// `spindrift recover <n>` fetches the named issue rather than listing Failed,
// and running it on an ambiguous card is an operator choice.
func TestRecoverQueueOne_SharedStatusAmbiguousCardIsSkipped(t *testing.T) {
	cases := []struct {
		name           string
		leftoverBundle bool
	}{
		// Pins only the realistic empty-outbox shape: the missing bundle declines
		// whatever the self-report says.
		{"no bundle", false},
		// A leftover bundle isolates the self-report gate: status=ambiguous is not ready.
		{"leftover bundle", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			x.addAmbiguous(t, "41")
			if tc.leftoverBundle {
				x.seedBundle(t, "41")
			}
			x.tracker = sharedFailedStatus{IssueTracker: x.fc}

			code, _ := x.run(t)

			if code != 2 {
				t.Errorf("exit = %d, want 2", code)
			}
			x.assertUntouched(t)
			x.assertStillAmbiguous(t, "41")
			if len(x.fc.RelayBundleCalls) != 0 || len(x.fc.AddLabelsCalls) != 0 || len(x.fc.FlagAbandonedCalls) != 0 {
				t.Errorf("relay=%v addLabels=%v flagAbandoned=%v, want none", x.fc.RelayBundleCalls, x.fc.AddLabelsCalls, x.fc.FlagAbandonedCalls)
			}
			if x.fc.Merged != "" {
				t.Errorf("Merged = %q, want none", x.fc.Merged)
			}
			if _, err := os.Stat(record.AttemptPath(x.dir, "41")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("recover record for 41: stat err = %v, want not-exist", err)
			}
		})
	}
}

// The skip is a continue, not a stop: an ambiguous card listed first must not
// shadow the ready failed issue behind it.
func TestRecoverQueueOne_SharedStatusAmbiguousCardDoesNotShadowReadyIssue(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addAmbiguous(t, "41")
	x.seedBundle(t, "41")
	x.addFailed(t, "42", "ready")
	x.tracker = sharedFailedStatus{IssueTracker: x.fc}

	code, out := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0 (output %q)", code, out)
	}
	if started := x.claimed(); !slices.Equal(started, []string{"42"}) {
		t.Errorf("issues claimed = %v, want only 42", started)
	}
	if x.fc.Merged != testReconcilePR {
		t.Errorf("Merged = %q, want %q", x.fc.Merged, testReconcilePR)
	}
	x.assertStillAmbiguous(t, "41")
}

func TestRecoverQueueOne_PRLessForgeRefuses(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	local := x.fc.AsLocal()

	code, _ := x.runWith(t, capsFor(x.fc, local))

	if code != 1 {
		t.Errorf("exit = %d, want 1 (a refusal, not an empty queue)", code)
	}
	x.assertUntouched(t)
}

// withControlledStop stubs the signal install with a stop channel the test
// closes mid-run, so a stop can land at an exact seam rather than before the
// first checkpoint. The returned func is safe to call more than once.
func withControlledStop(t *testing.T) (stop func()) {
	t.Helper()
	stop, _ = withControlledSignals(t)
	return stop
}

// withControlledSignals is withControlledStop plus the second-signal abort
// func, equally safe to call more than once.
func withControlledSignals(t *testing.T) (stop, abort func()) {
	t.Helper()
	stopCh := make(chan struct{})
	abortCh := make(chan struct{})
	orig := installStopSignal
	installStopSignal = func() (<-chan struct{}, <-chan struct{}, func()) {
		return stopCh, abortCh, func() {}
	}
	t.Cleanup(func() { installStopSignal = orig })
	var stopOnce, abortOnce sync.Once
	return func() { stopOnce.Do(func() { close(stopCh) }) },
		func() { abortOnce.Do(func() { close(abortCh) }) }
}

// stopOnClaim stops the run on the claim, the first transition the
// fixture's tracker sees (addFailed seeds the issue without one).
func (x *queueRecoverFixture) stopOnClaim(stop func()) {
	x.fc.On("TransitionState", func(n int) {
		if n == 1 {
			stop()
		}
	})
}

// failRestore fails the InProgress->Failed transition (restore or park) and
// passes every other transition through, so the claim still succeeds.
type failRestore struct {
	forge.IssueTracker
}

func (w failRestore) TransitionState(num string, from, to forge.DispatchState) error {
	if from == forge.InProgress && to == forge.Failed {
		return errors.New("transition: boom")
	}
	return w.IssueTracker.TransitionState(num, from, to)
}
func (x *queueRecoverFixture) runOn(t *testing.T, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities) int {
	t.Helper()
	// A real runner, not nil: an abort whose watcher wins the race reaps
	// through the factory's runner.Kill.
	s := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	err := recoverQueueOne(x.c, it, cf, caps, x.dir, testFactory(t, x.dir, runner.NewFake()), s, s.Registry(), io.Discard, io.Discard)
	return exitCodeFor(err)
}

// A drain stop does not abandon the settle, so a settle that then fails to
// land must still park the issue and count the attempt before the stop exit
// (#4679); otherwise it is stranded on in-progress.
func TestRecoverQueueOne_StopDuringFailedSettleParksAndExitsSeven(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	stop := withControlledStop(t)
	x.fc.On("RelayBundle", func(int) { stop() })

	code := x.runOn(t, x.fc, x.cf, capsFor(x.tracker, x.cf))

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want %q and not %q", got, x.c.FailedLabel, x.c.InProgressLabel)
	}
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	if rec := record.LoadAttempt(x.dir, "42", id); rec.Count != 1 {
		t.Errorf("attempt count = %d, want 1", rec.Count)
	}
}

// An abort abandons the settle and reclaims the issue to dispatchable, so a
// settle that fails under it must not also park the issue or count an attempt.
func TestRecoverQueueOne_AbortDuringFailedSettleReclaimsAndDoesNotPark(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	_, abort := withControlledSignals(t)
	rf := newKillHook(runner.NewFake())
	// Block the relay on the watcher's reclaim so the abort provably lands while
	// the issue is in flight; only the first relay attempt waits.
	x.fc.On("RelayBundle", func(n int) {
		if n != 1 {
			return
		}
		abort()
		select {
		case <-rf.killed:
		case <-time.After(5 * time.Second):
			panic("timed out waiting for the watcher to reclaim 42")
		}
	})

	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	err := recoverQueueOne(x.c, x.fc, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, rf), ws, ws.Registry(), io.Discard, io.Discard)
	code := exitCodeFor(err)

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.Label) {
		t.Errorf("labels = %v, want dispatchable %q", got, x.c.Label)
	}
	for _, unwanted := range []string{x.c.FailedLabel, x.c.InProgressLabel} {
		if slices.Contains(got, unwanted) {
			t.Errorf("labels = %v, want no %q", got, unwanted)
		}
	}
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	if rec := record.LoadAttempt(x.dir, "42", id); rec.Count != 0 {
		t.Errorf("attempt count = %d, want 0", rec.Count)
	}
}

// An abort that reclaims nothing is handled like a drain stop: a failed settle
// must still park the issue, counting the attempt, rather than strand it on
// in-progress (#4694). If the watcher wins the race it reclaims the issue to
// dispatchable instead, with no attempt counted.
func TestRecoverQueueOne_AbortAfterFailedSettleDoesNotStrandInProgress(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	_, abort := withControlledSignals(t)
	// The failed relay is the last forge call the settle makes, so aborting on it
	// lands as the settle returns, before gate.Leave: the watcher races Leave and
	// usually loses, finding nothing in flight.
	x.fc.On("RelayBundle", func(int) { abort() })

	code := x.runOn(t, x.fc, x.cf, capsFor(x.tracker, x.cf))

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	got := x.labels(t, "42")
	if slices.Contains(got, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want no %q", got, x.c.InProgressLabel)
	}
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	if slices.Contains(got, x.c.FailedLabel) {
		want = 1
	} else if !slices.Contains(got, x.c.Label) {
		t.Errorf("labels = %v, want parked %q or dispatchable %q", got, x.c.FailedLabel, x.c.Label)
	}
	if rec := record.LoadAttempt(x.dir, "42", id); rec.Count != want {
		t.Errorf("attempt count = %d, want %d (labels %v)", rec.Count, want, got)
	}
}

// A landed settle has already written agent-complete, so the watcher's reclaim
// skips it deterministically; the attempt record must still be removed (#4694).
func TestRecoverQueueOne_AbortAfterLandingSettleRemovesRecordAndExitsSeven(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 1, Last: time.Now().Add(-time.Hour)})
	_, abort := withControlledSignals(t)
	// The usage comment is the settle's last forge call, after agent-complete.
	x.fc.On("Comment", func(int) { abort() })

	code := x.runOn(t, x.fc, x.cf, capsFor(x.tracker, x.cf))

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	if _, err := os.Stat(record.AttemptPath(x.dir, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("record stat err = %v, want not-exist", err)
	}
}

func TestRecoverQueueOne_StopDuringLandingSettleRemovesRecordAndExitsSeven(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 1, Last: time.Now().Add(-time.Hour)})
	stop := withControlledStop(t)
	x.fc.On("RelayBundle", func(int) { stop() })

	code := x.runOn(t, x.fc, x.cf, capsFor(x.tracker, x.cf))

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	if _, err := os.Stat(record.AttemptPath(x.dir, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("record stat err = %v, want not-exist", err)
	}
}

// A stop landing during the eligibility reads is only seen by the one handler
// installed ahead of them, so the run must still end in a stop, not a landing.
func TestRecoverQueueOne_StopDuringEligibilityReadsExitsSeven(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	stop := withControlledStop(t)
	caps := capsFor(x.tracker, x.cf)
	x.fc.On("OpenPRForBranch", func(int) { stop() })

	code := x.runOn(t, x.fc, x.cf, caps)

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	x.assertUntouched(t)
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
	if got := x.labels(t, "42"); !slices.Contains(got, x.c.FailedLabel) {
		t.Errorf("labels = %v, want agent-failed kept", got)
	}
}

func TestRecoverQueueOne_StopAfterClaimRestoresAgentFailed(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	stop := withControlledStop(t)

	x.stopOnClaim(stop)
	code := x.runOn(t, x.fc, x.cf, capsFor(x.tracker, x.cf))

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
	if len(x.fc.CommentCalls) != 0 {
		t.Errorf("comments = %v, want none", x.fc.CommentCalls)
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want agent-failed and not agent-in-progress", got)
	}
}

// A stop after the claim whose label restore also fails must not exit 7: the
// issue is stranded on agent-in-progress, which queue mode never revisits.
func TestRecoverQueueOne_StopAfterClaimFailedRestoreExitsOne(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	stop := withControlledStop(t)
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}

	x.stopOnClaim(stop)
	it := failRestore{IssueTracker: x.fc}
	code := x.runOn(t, it, x.cf, capsFor(x.tracker, x.cf))

	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.InProgressLabel) || slices.Contains(got, x.c.FailedLabel) {
		t.Errorf("labels = %v, want agent-in-progress and not agent-failed", got)
	}
	if rec := record.LoadAttempt(x.dir, "42", id); rec.Count != 0 {
		t.Errorf("attempt count = %d, want 0", rec.Count)
	}
}

// A landing failure whose park transition fails exits 1, not 0, but the
// attempt record is saved first so the next pass still backs off.
func TestRecoverQueueOne_FailedParkExitsOneAndKeepsRecord(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}

	code := x.runOn(t, failRestore{IssueTracker: x.fc}, x.cf, capsFor(x.tracker, x.cf))

	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if rec := record.LoadAttempt(x.dir, "42", id); rec.Count != 1 {
		t.Errorf("attempt count = %d, want 1", rec.Count)
	}
}

func TestRecoverQueueOne_LostClaimRaceIsSkipped(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.TransitionStateErr = forge.ErrAlreadyClaimed

	code, out := x.run(t)

	if code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	if !strings.Contains(out, "status=skipped") {
		t.Errorf("output = %q, want a skipped line", out)
	}
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
}

// relabelAfterList simulates a human relabeling an issue between the queue's
// list snapshot and the claim.
type relabelAfterList struct {
	forge.IssueTracker
	fc     *forge.Fake
	num    string
	labels []string
}

func (r *relabelAfterList) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	got, err := r.IssueTracker.ListIssues(state)
	r.fc.SetIssue(forge.Issue{Number: r.num, Labels: r.labels})
	return got, err
}

// The list is a snapshot: an issue a human moved off agent-failed before the
// claim must be left alone, not stacked with agent-in-progress.
func TestRecoverQueueOne_RelabeledBeforeClaimIsSkipped(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.tracker = &relabelAfterList{IssueTracker: x.fc, fc: x.fc, num: "42", labels: []string{"ready-for-agent"}}

	code, out := x.run(t)

	if code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	if !strings.Contains(out, "status=skipped") {
		t.Errorf("output = %q, want a skipped line", out)
	}
	if got := x.labels(t, "42"); !slices.Equal(got, []string{"ready-for-agent"}) {
		t.Errorf("labels = %v, want only ready-for-agent", got)
	}
	if len(x.fc.TransitionStateCalls) != 0 {
		t.Errorf("transitions = %v, want none", x.fc.TransitionStateCalls)
	}
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
}

// nativeFailed simulates a tracker whose Failed state is a workflow status
// (Jira), not a label: ListIssues still lists the issue, but Issue().Labels
// never carries the failed label.
type nativeFailed struct {
	forge.IssueTracker
	failed string
}

func (n nativeFailed) Issue(num string) (forge.Issue, error) {
	iss, err := n.IssueTracker.Issue(num)
	iss.Labels = slices.DeleteFunc(slices.Clone(iss.Labels), func(l string) bool { return l == n.failed })
	return iss, err
}

// The pre-claim re-check must ask the tracker for the Failed state, not look
// for the label: a native-status Failed issue is still eligible.
func TestRecoverQueueOne_NativeFailedStatusIsNotSkipped(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.tracker = nativeFailed{IssueTracker: x.fc, failed: x.c.FailedLabel}

	code, out := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0 (output %q)", code, out)
	}
	if x.fc.Merged != testReconcilePR {
		t.Errorf("Merged = %q, want %q", x.fc.Merged, testReconcilePR)
	}
	if len(x.fc.TransitionStateCalls) == 0 {
		t.Fatal("no tracker transitions recorded, want a 42 Failed->InProgress claim first")
	}
	first := x.fc.TransitionStateCalls[0]
	if first.Num != "42" || first.From != forge.Failed || first.To != forge.InProgress {
		t.Errorf("first transition = %+v, want 42 Failed->InProgress", first)
	}
}

// reListFails lets the scan's own list through and fails the pre-claim re-list.
type reListFails struct {
	forge.IssueTracker
	calls int
}

func (r *reListFails) ListIssues(s forge.DispatchState) ([]forge.Issue, error) {
	r.calls++
	if r.calls > 1 {
		return nil, errors.New("tracker: boom")
	}
	return r.IssueTracker.ListIssues(s)
}

func TestRecoverQueueOne_ReListFailureExitsOneWithoutClaim(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.tracker = &reListFails{IssueTracker: x.fc}

	code, out := x.run(t)

	if code != 1 {
		t.Errorf("exit = %d, want 1 (output %q)", code, out)
	}
	if len(x.fc.TransitionStateCalls) != 0 {
		t.Errorf("transitions = %v, want none", x.fc.TransitionStateCalls)
	}
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
}

// A lookup outage must surface, not read as an empty queue. Queue mode has
// claimed nothing before these reads, so a stale prior Complete state must not
// let the failure path write the tracker or mark the issue complete.
func TestRecoverQueueOne_PreClaimErrorFailsWithoutTransition(t *testing.T) {
	cases := []struct {
		name   string
		inject func(*testing.T, *queueRecoverFixture)
	}{
		{"issue lookup", func(_ *testing.T, x *queueRecoverFixture) { x.fc.IssueErr = errors.New("forge: boom") }},
		{"PR resolve", func(_ *testing.T, x *queueRecoverFixture) { x.fc.OpenPRForBranchErr = errors.New("forge: boom") }},
		{"host claim", func(t *testing.T, x *queueRecoverFixture) {
			// A directory at the lock path makes ClaimIssue's OpenFile fail with
			// EISDIR, an error other than ErrIssueClaimed.
			if err := os.MkdirAll(filepath.Join(dispatch.HostLogDirFor(x.dir), "issue-42.lock"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			x.addFailed(t, "42", "ready")
			x.fc.PriorClaimStates = map[string]forge.DispatchState{"42": forge.Complete}
			tc.inject(t, x)

			code, _ := x.run(t)

			if code != 1 {
				t.Errorf("exit = %d, want 1", code)
			}
			x.assertUntouched(t)
			x.fc.IssueErr = nil // labels() Fatalf's on a lookup error; clear the issue-lookup case's injected error
			got := x.labels(t, "42")
			if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.CompleteLabel) {
				t.Errorf("labels = %v, want agent-failed and not agent-complete", got)
			}
		})
	}
}

func queueLaunchContext(t *testing.T, x *queueRecoverFixture, cleaned *bool) *launchContext {
	t.Helper()
	st := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	return &launchContext{
		config:       x.c,
		pwd:          x.dir,
		issueTracker: x.tracker,
		codeForge:    x.cf,
		capabilities: capsFor(x.tracker, x.cf),
		factory:      testFactory(t, x.dir, nil),
		merge:        st,
		terminated:   st.Registry(),
		cleanup:      func() { *cleaned = true },
	}
}

// cmdRecoverQueue maps recoverQueueOne's verdicts onto exit codes (0
// attempted, 2 none eligible, 1 refusal) and runs cleanup on each; an empty
// queue is a verdict, so it prints nothing to stderr.
func TestCmdRecoverQueue_ExitCodesAndCleanup(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(*testing.T, *queueRecoverFixture) *launchContext
		want       int
		wantStderr string
	}{
		{"attempted", func(t *testing.T, x *queueRecoverFixture) *launchContext {
			x.addFailed(t, "42", "ready")
			return nil
		}, 0, ""},
		{"nothing eligible", func(t *testing.T, x *queueRecoverFixture) *launchContext { return nil }, 2, ""},
		{"no PR forge", func(t *testing.T, x *queueRecoverFixture) *launchContext {
			x.addFailed(t, "42", "ready")
			lc := queueLaunchContext(t, x, new(bool))
			lc.capabilities = forge.Capabilities{}
			return lc
		}, 1, "PR-shaped Code Forge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			var cleaned bool
			lc := tc.setup(t, x)
			if lc == nil {
				lc = queueLaunchContext(t, x, &cleaned)
			} else {
				lc.cleanup = func() { cleaned = true }
			}
			var stdout, stderr strings.Builder
			if got := cmdRecoverQueue(lc, &stdout, &stderr); got != tc.want {
				t.Errorf("cmdRecoverQueue = %d, want %d (stderr %q)", got, tc.want, stderr.String())
			}
			if tc.wantStderr == "" {
				if stderr.Len() != 0 {
					t.Errorf("stderr = %q, want empty", stderr.String())
				}
			} else if !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.wantStderr)
			}
			if !cleaned {
				t.Error("cmdRecoverQueue did not run lc.cleanup()")
			}
		})
	}
}

func TestRecoverQueueOne_InsideBackoffWindowIsSkipped(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.c.TransientBackoffSecs = 3600
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 1, Last: time.Now()})

	code, out := x.run(t)

	if code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	if !strings.Contains(out, "status=skipped") {
		t.Errorf("output = %q, want a skipped line", out)
	}
	x.assertUntouched(t)
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
}

func TestRecoverQueueOne_OutsideBackoffWindowIsAttempted(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.c.TransientBackoffSecs = 3600
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 1, Last: time.Now().Add(-24 * time.Hour)})

	code, _ := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0", code)
	}
	if x.fc.Merged == "" {
		t.Error("issue not merged")
	}
}

func TestRecoverQueueOne_GivesUpAfterBoundWithOneComment(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")

	for run := 1; run <= 3; run++ {
		if code, _ := x.run(t); code != 0 {
			t.Fatalf("run %d: exit = %d, want 0", run, code)
		}
		want := 0
		if run == 3 {
			want = 1
		}
		if len(x.fc.CommentCalls) != want {
			t.Fatalf("after run %d: comments = %v, want %d", run, x.fc.CommentCalls, want)
		}
	}
	body := x.fc.CommentCalls[0].Body
	for _, sub := range []string{"Auto-recover gave up", "3 attempts", "spindrift recover 42", "relay bundle failed", "relay: boom"} {
		if !strings.Contains(body, sub) {
			t.Errorf("comment %q missing %q", body, sub)
		}
	}

	transitions := len(x.fc.TransitionStateCalls)
	code, out := x.run(t)

	if code != 2 {
		t.Errorf("4th run exit = %d, want 2", code)
	}
	if strings.Contains(out, "#42") {
		t.Errorf("output = %q, want no per-issue line once the give-up comment is posted", out)
	}
	if len(x.fc.CommentCalls) != 1 || len(x.fc.TransitionStateCalls) != transitions {
		t.Errorf("4th run wrote the tracker: comments=%v transitions=%v", x.fc.CommentCalls, x.fc.TransitionStateCalls[transitions:])
	}
}

// Issue #5411: retrying a Workflows-permission refusal cannot succeed, so the
// first such failure gives up with the cause and remedy instead of burning the
// remaining attempts.
func TestRecoverQueueOne_WorkflowPermissionDeniedGivesUpOnFirstAttempt(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = fmt.Errorf("git push: %w", forge.ErrWorkflowPermissionDenied)

	if code, _ := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	if len(x.fc.CommentCalls) != 1 {
		t.Fatalf("comments = %v, want exactly one", x.fc.CommentCalls)
	}
	body := x.fc.CommentCalls[0].Body
	for _, sub := range []string{"Auto-recover gave up", "Workflows permission", "by hand", "spindrift recover 42"} {
		if !strings.Contains(body, sub) {
			t.Errorf("comment %q missing %q", body, sub)
		}
	}
	if strings.Contains(body, "attempts") {
		t.Errorf("comment %q should not claim exhausted attempts", body)
	}
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	if rec := record.LoadAttempt(x.dir, "42", id); rec.Count != 1 || !rec.GaveUp || !rec.WorkflowPermissionDenied {
		t.Errorf("record = %+v, want Count=1 GaveUp=true WorkflowPermissionDenied=true", rec)
	}
	transitions := len(x.fc.TransitionStateCalls)

	code, _ := x.run(t)

	if code != 2 {
		t.Errorf("second run exit = %d, want 2", code)
	}
	if len(x.fc.CommentCalls) != 1 || len(x.fc.TransitionStateCalls) != transitions {
		t.Errorf("second run wrote the tracker: comments=%v transitions=%v", x.fc.CommentCalls, x.fc.TransitionStateCalls[transitions:])
	}
}

// A hand-run recover refused for Workflows permission prints the remedy beside
// the cause rather than leaving the operator to retry blindly.
func TestRecoverIssue_HandRunWorkflowPermissionNoteCarriesRemedy(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = fmt.Errorf("git push: %w", forge.ErrWorkflowPermissionDenied)
	stopCh, abortCh := make(chan struct{}), make(chan struct{})
	var out strings.Builder

	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	err := recoverIssue(stopCh, abortCh, recoverHandRun, x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), "42", &out, io.Discard)

	if err == nil {
		t.Fatal("recoverIssue succeeded, want a failure")
	}
	if !strings.Contains(out.String(), "status=failed") || !strings.Contains(out.String(), "Workflows permission") {
		t.Errorf("output %q, want status=failed with the remedy", out.String())
	}
}

// The scan stops ineligible plans before recoverIssue, so the under-lock
// re-rule only fires when a concurrent recover changes the record between
// planning and the claim. Calling recoverIssue directly stands in for that race.
func TestRecoverIssue_QueueReRuleRefusesAttemptRecordChangedSincePlanning(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed record.Record
	}{
		{"backing off", record.Record{Count: 1, Last: time.Now()}},
		{"gave up", record.Record{Count: 3, Last: time.Now().Add(-time.Hour), GaveUp: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			x.c.TransientBackoffSecs = 3600
			x.addFailed(t, "42", "ready")
			x.seedRecord(t, "42", tc.seed)
			stopCh, abortCh := make(chan struct{}), make(chan struct{})
			ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)

			err := recoverIssue(stopCh, abortCh, recoverQueueFailed, x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), "42", io.Discard, io.Discard)

			if !errors.Is(err, errRecoverIneligible) {
				t.Errorf("err = %v, want errRecoverIneligible", err)
			}
			x.assertUntouched(t)
			bundleID, berr := record.BundleID(x.dir, "42")
			if berr != nil {
				t.Fatal(berr)
			}
			if got := record.LoadAttempt(x.dir, "42", bundleID); got.Count != tc.seed.Count {
				t.Errorf("attempt count = %d, want %d unchanged", got.Count, tc.seed.Count)
			}
			if x.fc.Merged != "" {
				t.Errorf("Merged = %q, want none", x.fc.Merged)
			}
		})
	}
}

// The give-up comment names the draft PR failure, not just the relay stage.
func TestRecoverQueueOne_GiveUpCommentNamesDraftPRFailure(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.CreateDraftPRErr = errors.New("pr: boom")

	for run := 1; run <= 3; run++ {
		if code, _ := x.run(t); code != 0 {
			t.Fatalf("run %d: exit = %d, want 0", run, code)
		}
	}

	if len(x.fc.CommentCalls) != 1 {
		t.Fatalf("comments = %v, want exactly one", x.fc.CommentCalls)
	}
	body := x.fc.CommentCalls[0].Body
	for _, sub := range []string{"draft PR create failed", "pr: boom"} {
		if !strings.Contains(body, sub) {
			t.Errorf("comment %q missing %q", body, sub)
		}
	}
}

// The Last stamp is what keeps a failed bundle out of the very next pass: with
// a long backoff, the second run must not touch the issue at all.
func TestRecoverQueueOne_FailedAttemptBacksOffTheNextRun(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.c.TransientBackoffSecs = 3600
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")

	if code, _ := x.run(t); code != 0 {
		t.Fatalf("first run exit = %d, want 0", code)
	}
	transitions := len(x.fc.TransitionStateCalls)

	code, _ := x.run(t)

	if code != 2 {
		t.Errorf("second run exit = %d, want 2", code)
	}
	if len(x.fc.TransitionStateCalls) != transitions || len(x.fc.CommentCalls) != 0 {
		t.Errorf("second run wrote the tracker: transitions=%v comments=%v", x.fc.TransitionStateCalls[transitions:], x.fc.CommentCalls)
	}
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
}

// A give-up comment that fails to post is retried by the next pass, once, and
// never again after it lands.
func TestRecoverQueueOne_GiveUpCommentFailureIsRetriedOnce(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	x.fc.CommentErr = errors.New("comment: boom")

	for run := 1; run <= 3; run++ {
		if code, _ := x.run(t); code != 0 {
			t.Fatalf("run %d: exit = %d, want 0", run, code)
		}
	}
	if len(x.fc.CommentCalls) != 1 {
		t.Fatalf("comments after failing give-up = %d, want 1 attempt", len(x.fc.CommentCalls))
	}
	x.fc.CommentErr = nil
	transitions := len(x.fc.TransitionStateCalls)

	if code, _ := x.run(t); code != 2 {
		t.Errorf("retry run exit = %d, want 2", code)
	}
	if len(x.fc.CommentCalls) != 2 {
		t.Errorf("comments after retry = %d, want 2", len(x.fc.CommentCalls))
	}
	if code, out := x.run(t); code != 2 || strings.Contains(out, "#42") {
		t.Errorf("further run = %d %q, want 2 and no per-issue line", code, out)
	}
	if len(x.fc.CommentCalls) != 2 || len(x.fc.TransitionStateCalls) != transitions {
		t.Errorf("further runs wrote the tracker: comments=%d transitions=%v", len(x.fc.CommentCalls), x.fc.TransitionStateCalls[transitions:])
	}
}

// An operator lowering MAX_RECOVER_ATTEMPTS below an existing count must still
// get the give-up comment, with no claim.
func TestRecoverQueueOne_RecordPastBoundGetsOneComment(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 5, Last: time.Now().Add(-time.Hour)})

	for run := 1; run <= 2; run++ {
		if code, _ := x.run(t); code != 2 {
			t.Fatalf("run %d: exit = %d, want 2", run, code)
		}
	}

	if len(x.fc.CommentCalls) != 1 {
		t.Errorf("comments = %v, want exactly one", x.fc.CommentCalls)
	}
	if len(x.fc.TransitionStateCalls) != 0 {
		t.Errorf("transitions = %v, want none", x.fc.TransitionStateCalls)
	}
	if body := fmt.Sprint(x.fc.CommentCalls); !strings.Contains(body, "kept failing") || strings.Contains(body, "failed with") {
		t.Errorf("comment %q, want the generic wording for a record with no cause", body)
	}
}

// A Workflows-permission give-up whose comment failed to post is retried on the
// Exhausted path with no settle error; the stored flag keeps the remedy body.
func TestRecoverQueueOne_RecordPastBoundKeepsWorkflowRemedy(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 5, Last: time.Now().Add(-time.Hour), WorkflowPermissionDenied: true})

	if code, _ := x.run(t); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}

	if len(x.fc.CommentCalls) != 1 {
		t.Fatalf("comments = %v, want exactly one", x.fc.CommentCalls)
	}
	body := x.fc.CommentCalls[0].Body
	if !strings.Contains(body, "Workflows permission") || strings.Contains(body, "attempts") {
		t.Errorf("comment %q, want the remedy body, not the attempts body", body)
	}
}

// A record carrying the last cause lets a give-up posted on a later pass, with
// no settle to produce an error, still name it.
func TestRecoverQueueOne_RecordPastBoundNamesStoredCause(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 5, Last: time.Now().Add(-time.Hour), LastError: "relay bundle failed: relay: boom"})

	if code, _ := x.run(t); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}

	if body := fmt.Sprint(x.fc.CommentCalls); !strings.Contains(body, "failed with: relay bundle failed: relay: boom") {
		t.Errorf("comment %q, want the stored cause", body)
	}
}

// A record written before LastError existed must still load.
func TestLoadRecoverAttempts_RecordWithoutLastErrorLoads(t *testing.T) {
	dir := tempLogDir(t)
	if err := os.WriteFile(record.AttemptPath(dir, "42"), []byte(`{"count":2,"last":"2026-01-02T03:04:05Z","bundle":"abc","gave_up":false}`), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := record.LoadAttempt(dir, "42", "abc")

	if rec.Count != 2 || rec.LastError != "" {
		t.Errorf("rec = %+v, want count 2 and no LastError", rec)
	}
}

// Manual recover has no attempt record; it reports the settle's cause instead
// of misreading a failed relay as a missing PR.
func TestCmdRecover_RelayFailureReportsCauseNotNoOpenPR(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	st := testNewSettle(x.c, x.fc, testWired(x.fc), x.cf)
	lc := &launchContext{
		config:       x.c,
		pwd:          x.dir,
		issueTracker: x.fc,
		codeForge:    x.cf,
		factory:      testFactory(t, x.dir, nil),
		merge:        st,
		terminated:   st.Registry(),
		cleanup:      func() {},
	}

	var stdout, stderr strings.Builder
	got := cmdRecover(lc, "42", &stdout, &stderr)

	if got != 1 {
		t.Errorf("cmdRecover = %d, want 1", got)
	}
	if !strings.Contains(stdout.String(), "relay bundle failed: relay: boom") || strings.Contains(stdout.String(), "no open PR") {
		t.Errorf("stdout = %q, want the relay cause and no %q", stdout.String(), "no open PR")
	}
}

// An unwritable record must not strand the issue on agent-in-progress: it is
// parked first and the save failure is reported after.
func TestRecoverQueueOne_UnsavableRecordStillParksAndFails(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	if err := os.Mkdir(record.AttemptPath(x.dir, "42"), 0o755); err != nil {
		t.Fatal(err)
	}

	code, _ := x.run(t)

	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	calls := x.fc.TransitionStateCalls
	if len(calls) == 0 {
		t.Fatal("no transitions recorded")
	}
	if last := calls[len(calls)-1]; last.From != forge.InProgress || last.To != forge.Failed {
		t.Errorf("last transition = %+v, want InProgress->Failed", last)
	}
}

// A gave-up record stays ineligible for its bundle even when the bound is
// raised above its count: the give-up is final, not a function of the bound.
func TestRecoverQueueOne_GaveUpRecordStaysIneligibleAfterRaisedBound(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	x.seedRecord(t, "42", record.Record{Count: 3, Last: time.Now().Add(-time.Hour), GaveUp: true})
	x.c.MaxRecoverAttempts = 4

	if code, _ := x.run(t); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}

	if len(x.fc.CommentCalls) != 0 {
		t.Errorf("comments = %v, want none", x.fc.CommentCalls)
	}
	if len(x.fc.TransitionStateCalls) != 0 {
		t.Errorf("transitions = %v, want none", x.fc.TransitionStateCalls)
	}
}

// A record at the bound whose give-up cannot be saved exits 1 after posting
// the comment once. The record stays readable so load still sees the count.
func TestRecoverQueueOne_GiveUpSaveFailureExitsOne(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the read-only mode this test relies on")
	}
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: x.c.MaxRecoverAttempts, Last: time.Now().Add(-time.Hour)})
	path := record.AttemptPath(x.dir, "42")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	code, _ := x.run(t)

	if code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if len(x.fc.CommentCalls) != 1 {
		t.Errorf("comments = %v, want exactly one", x.fc.CommentCalls)
	}
}

func TestRecoverQueueOne_NewBundleResetsTheCount(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 3, Last: time.Now(), Bundle: "sha-of-an-older-bundle"})

	code, _ := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0", code)
	}
	if x.fc.Merged == "" {
		t.Error("issue not merged")
	}
}

func TestRecoverQueueOne_SuccessRemovesRecord(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 1, Last: time.Now().Add(-time.Hour)})

	if code, out := x.run(t); code != 0 {
		t.Log(out)
		t.Fatalf("exit = %d, want 0", code)
	}
	if _, err := os.Stat(record.AttemptPath(x.dir, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("record stat err = %v, want not-exist", err)
	}
}

func TestRecoverByNumber_IgnoresAttemptRecord(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.c.TransientBackoffSecs = 3600
	x.seedRecord(t, "42", record.Record{Count: 3, Last: time.Now()})
	before, err := os.ReadFile(record.AttemptPath(x.dir, "42"))
	if err != nil {
		t.Fatal(err)
	}
	x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{x.c.InProgressLabel}})

	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	err = recoverByNumber(x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), "42", io.Discard, io.Discard)

	if err != nil {
		t.Fatalf("recoverByNumber: %v", err)
	}
	if x.fc.Merged == "" {
		t.Error("issue not merged")
	}
	after, err := os.ReadFile(record.AttemptPath(x.dir, "42"))
	if err != nil || string(after) != string(before) {
		t.Errorf("record changed: err=%v before=%q after=%q", err, before, after)
	}
}

// A failed attempt with no error of its own must not erase the cause an
// earlier attempt stored: the give-up it triggers still names it.
func TestParkQueueFailure_NilErrorKeepsEarlierCause(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 2, Last: time.Now().Add(-time.Hour), LastError: "X"})
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	rec := record.LoadAttempt(x.dir, "42", id)

	if err := parkQueueFailure(x.c, x.fc, "42", rec, nil, time.Now(), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}

	if body := fmt.Sprint(x.fc.CommentCalls); !strings.Contains(body, "failed with: X.") {
		t.Errorf("comment %q, want the earlier cause X", body)
	}
}

// A multi-line, over-long cause reaches the public comment and the one-line
// stdout note as a single capped line.
func TestParkQueueFailure_NormalizesCause(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.seedRecord(t, "42", record.Record{Count: 2, Last: time.Now().Add(-time.Hour)})
	id, err := record.BundleID(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	rec := record.LoadAttempt(x.dir, "42", id)
	cause := "line one\n\tline two\n" + strings.Repeat("é", 400)
	var out strings.Builder

	if err := parkQueueFailure(x.c, x.fc, "42", rec, errors.New(cause), time.Now(), &out, io.Discard); err != nil {
		t.Fatal(err)
	}

	if strings.Count(out.String(), "\n") != 1 || !strings.Contains(out.String(), "line one line two ") {
		t.Errorf("stdout = %q, want one line with whitespace collapsed", out.String())
	}
	saved := record.LoadAttempt(x.dir, "42", id).LastError
	if len(saved) > maxCauseBytes+len("…") || !strings.HasSuffix(saved, "…") || !utf8.ValidString(saved) || strings.ContainsAny(saved, "\n\t") {
		t.Errorf("stored cause = %q (%d bytes), want a single capped UTF-8 line", saved, len(saved))
	}
}

// The queue claim strips agent-failed, so an agent-failed the issue wears at
// abort is this run's own settle and must be spared, not reclaimed to
// dispatchable beside it (issue #4888).
func TestRecoverQueueOne_AbortAfterOwnFailedSettleSpared(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	_, abort := withControlledSignals(t)
	rf := newKillHook(runner.NewFake())
	it := &issueReadCounter{IssueTracker: x.fc}
	s := settle.NewFake()
	s.On("LandRecover", func(int) { failThenAbort(it, "42", abort) })

	err := recoverQueueOne(x.c, it, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, rf), s, terminate.NewRegistry(), io.Discard, io.Discard)

	if code := exitCodeFor(err); code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.Label) {
		t.Errorf("labels = %v, want %q kept and no dispatchable %q", got, x.c.FailedLabel, x.c.Label)
	}
	select {
	case name := <-rf.killed:
		t.Errorf("reaper killed %q, want the settled issue spared", name)
	default:
	}
}

// labeledTracker adds the LabeledBacklogLister capability the shared fake
// deliberately lacks (its findings dedup falls back without it).
type labeledTracker struct{ *forge.Fake }

func (l labeledTracker) ListIssuesWithLabels(_ forge.IssueState, labels []string) ([]forge.Issue, error) {
	open, err := l.ListOpenIssues()
	if err != nil {
		return nil, err
	}
	var out []forge.Issue
	for i := len(open) - 1; i >= 0; i-- {
		if slices.ContainsFunc(labels, func(lb string) bool { return slices.Contains(open[i].Labels, lb) }) {
			out = append(out, open[i])
		}
	}
	return out, nil
}

// addLabeled seeds an issue wearing the recover trigger plus extra labels.
func (x *queueRecoverFixture) addLabeled(num string, extra ...string) {
	x.tracker = labeledTracker{x.fc}
	x.fc.SetIssue(forge.Issue{Number: num, Labels: append([]string{queueTrigger}, extra...)})
}

// queueTrigger is the queue-mode trigger, read from the kind's axis;
// workflowTrigger is the Actions-only label queue mode must ignore.
var queueTrigger = dispatchkind.Recover.TriggerLabel

const workflowTrigger = "agent-recover-trigger"

func TestRecoverQueueOne_IgnoresTheWorkflowTriggerLabel(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.tracker = labeledTracker{x.fc}
	x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{workflowTrigger, x.c.InProgressLabel}})
	x.openPR("42", false)

	if code, _ := x.run(t); code != 2 {
		t.Fatalf("exit = %d, want 2 (nothing to pick)", code)
	}
	x.assertUntouched(t)
	if got := x.labels(t, "42"); !slices.Contains(got, workflowTrigger) {
		t.Errorf("labels = %v, want %q left for the workflow", got, workflowTrigger)
	}
}

func (x *queueRecoverFixture) openPR(num string, draft bool) {
	x.fc.SetPR(forge.AgentBranchName(x.c.BranchPrefix, num), forge.PR{URL: testReconcilePR})
	x.fc.SetDraft(testReconcilePR, draft)
}

func TestRecoverQueueOne_LabeledInProgressIssueAdoptsDraftPR(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.InProgressLabel)
	x.openPR("42", true)

	code, _ := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0", code)
	}
	if x.fc.Merged != testReconcilePR {
		t.Errorf("Merged = %q, want the draft PR adopted and merged", x.fc.Merged)
	}
	got := x.labels(t, "42")
	if slices.Contains(got, queueTrigger) || slices.Contains(got, x.c.InProgressLabel) || !slices.Contains(got, x.c.CompleteLabel) {
		t.Errorf("labels = %v, want trigger and in-progress gone, %q set", got, x.c.CompleteLabel)
	}
}

func TestRecoverQueueOne_LabeledInProgressIssueAdoptsReadyPR(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.InProgressLabel)
	x.openPR("42", false)

	code, _ := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0", code)
	}
	if x.fc.Merged != testReconcilePR {
		t.Errorf("Merged = %q, want the ready PR adopted and merged", x.fc.Merged)
	}
	got := x.labels(t, "42")
	if slices.Contains(got, queueTrigger) || slices.Contains(got, x.c.InProgressLabel) || !slices.Contains(got, x.c.CompleteLabel) {
		t.Errorf("labels = %v, want trigger and in-progress gone, %q set", got, x.c.CompleteLabel)
	}
}

func TestRecoverQueueOne_LabeledClaimIsSelfClearing(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.FailedLabel, x.c.Label)
	x.openPR("42", false)

	x.run(t)

	if calls := x.fc.TransitionStateCalls; len(calls) == 0 || calls[0].Num != "42" || calls[0].To != forge.InProgress {
		t.Fatalf("transitions = %v, want 42 claimed onto InProgress first", calls)
	}
	got := x.labels(t, "42")
	for _, gone := range []string{queueTrigger, x.c.Label, x.c.FailedLabel} {
		if slices.Contains(got, gone) {
			t.Errorf("labels = %v, want %q stripped by the claim", got, gone)
		}
	}
	// A second scan finds nothing to pick up.
	if code, _ := x.run(t); code != 2 {
		t.Errorf("second run exit = %d, want 2 (label fired once)", code)
	}
}

func TestRecoverQueueOne_LabeledWithNothingToAdoptParksAgentFailed(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.InProgressLabel)

	code, _ := x.run(t)

	if code != 0 {
		t.Errorf("exit = %d, want 0 (an issue was attempted)", code)
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.InProgressLabel) || slices.Contains(got, queueTrigger) {
		t.Errorf("labels = %v, want parked on %q with in-progress and trigger gone", got, x.c.FailedLabel)
	}
	bodies := x.fc.CommentBodies("42")
	if len(bodies) != 1 {
		t.Fatalf("comments = %v, want exactly one", bodies)
	}
	for _, want := range []string{"did not land", "no open PR", "`" + queueTrigger + "`", x.c.Label, forge.AgentBranchName(x.c.BranchPrefix, "42")} {
		if !strings.Contains(bodies[0], want) {
			t.Errorf("comment = %q, want it to mention %q", bodies[0], want)
		}
	}
}

func TestRecoverQueueOne_LabeledInProgressIssueStripsStaleSettledLabels(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.InProgressLabel, x.c.CompleteLabel, x.c.FailedLabel)

	x.run(t)

	got := x.labels(t, "42")
	if slices.Contains(got, x.c.CompleteLabel) {
		t.Errorf("labels = %v, want stale %q stripped though the issue was already in progress", got, x.c.CompleteLabel)
	}
	if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want parked on %q only", got, x.c.FailedLabel)
	}
}

// A claim that fails for a transient reason must not strip the settled label:
// the issue would be left with no lifecycle label and no comment, invisible to
// every scan.
func TestRecoverQueueOne_LabeledClaimFailureKeepsSettledLabel(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.FailedLabel)
	x.fc.TransitionStateErr = errors.New("tracker: 502")

	code, _ := x.run(t)

	if code != int(exitcode.Failed) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.Failed))
	}
	got := x.labels(t, "42")
	if slices.Contains(got, queueTrigger) || !slices.Contains(got, x.c.FailedLabel) {
		t.Errorf("labels = %v, want trigger gone and %q kept", got, x.c.FailedLabel)
	}
}

// A stranded issue's settled-label strip failing must leave it on
// agent-in-progress and surface the error, not run recover on a mislabelled
// issue.
func TestRecoverQueueOne_LabeledSettledStripFailureKeepsInProgress(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.InProgressLabel, x.c.CompleteLabel)
	x.openPR("42", false)
	// The trigger removal precedes the claim; fail every later RemoveLabels.
	x.fc.On("TransitionState", func(int) { x.fc.RemoveLabelsErr = errors.New("tracker: 502") })
	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)

	err := recoverQueueOne(x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), io.Discard, io.Discard)

	if err == nil || !strings.Contains(err.Error(), "clear settled labels") {
		t.Fatalf("err = %v, want one wrapping \"clear settled labels\"", err)
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want %q kept", got, x.c.InProgressLabel)
	}
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want recover never run", x.fc.Merged)
	}
}

// A stop mid-run parks the labeled issue like any other failure and tells the
// operator, since the trigger is already gone.
func TestRecoverQueueOne_LabeledStopParksWithComment(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42")
	stop := withControlledStop(t)
	x.stopOnClaim(stop)

	code := x.runOn(t, x.tracker, x.cf, capsFor(x.tracker, x.cf))

	if code != int(exitcode.SignalledStop) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	got := x.labels(t, "42")
	if !slices.Contains(got, x.c.FailedLabel) || slices.Contains(got, x.c.InProgressLabel) {
		t.Errorf("labels = %v, want parked on %q", got, x.c.FailedLabel)
	}
	bodies := x.fc.CommentBodies("42")
	if len(bodies) != 1 || !strings.Contains(bodies[0], "stopped before recover finished") || !strings.Contains(bodies[0], "`"+queueTrigger+"`") {
		t.Errorf("comments = %v, want one naming the stop and the trigger", bodies)
	}
}

func TestRecoverQueueOne_InProgressWithoutTriggerIsNeverAdopted(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.tracker = labeledTracker{x.fc}
	x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{x.c.InProgressLabel}})
	x.openPR("42", false)

	code, _ := x.run(t)

	if code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	x.assertUntouched(t)
	if x.fc.Merged != "" {
		t.Errorf("Merged = %q, want none", x.fc.Merged)
	}
}

func TestRecoverQueueOne_LabeledIssueWithHeldClaimKeepsItsTrigger(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42", x.c.InProgressLabel)
	x.openPR("42", false)
	release, err := dispatch.ClaimIssue(x.dir, "42")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	code, out := x.run(t)

	if code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	if !strings.Contains(out, "status=skipped") {
		t.Errorf("output = %q, want a skipped line", out)
	}
	x.assertUntouched(t)
	if got := x.labels(t, "42"); !slices.Contains(got, queueTrigger) {
		t.Errorf("labels = %v, want the trigger left for the next scan", got)
	}
}

func TestRecoverQueueOne_OutboxPathStillRunsBesideTheLabeledScan(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.tracker = labeledTracker{x.fc}
	x.addFailed(t, "42", "ready")

	if code, _ := x.run(t); code != 0 || x.fc.Merged != testReconcilePR {
		t.Errorf("exit = %d, Merged = %q, want the outbox path unchanged", code, x.fc.Merged)
	}
}
