package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/seambundle"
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
	var out strings.Builder
	ws := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	err := recoverQueueOne(x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), ws, ws.Registry(), &out, io.Discard)
	return exitCodeFor(err), out.String()
}

func (x *queueRecoverFixture) assertUntouched(t *testing.T) {
	t.Helper()
	if len(x.fc.TransitionStateCalls) != 0 || len(x.fc.CommentCalls) != 0 {
		t.Errorf("tracker written: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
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

// withControlledStop stubs the signal install with a stop channel the test
// closes mid-run, so a stop can land at an exact seam rather than before the
// first checkpoint. The returned func is safe to call more than once.
func withControlledStop(t *testing.T) (stop func()) {
	t.Helper()
	stopCh := make(chan struct{})
	orig := installStopSignal
	installStopSignal = func() (<-chan struct{}, <-chan struct{}, func()) {
		return stopCh, make(chan struct{}), func() {}
	}
	t.Cleanup(func() { installStopSignal = orig })
	var once sync.Once
	return func() { once.Do(func() { close(stopCh) }) }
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

func (x *queueRecoverFixture) openPR(num string, draft bool) {
	x.fc.SetPR(forge.AgentBranchName(x.c.BranchPrefix, num), forge.PR{URL: testReconcilePR})
	x.fc.SetDraft(testReconcilePR, draft)
}
