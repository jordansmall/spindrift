package main

import (
	"io"
	"testing"

	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// withStubbedSignals overrides the installStopSignal seam so
// runContinuousDispatch sees stop and abort channels already in the requested
// state, without registering a real handler or sending a real signal.
func withStubbedSignals(t *testing.T, stopClosed, abortClosed bool) {
	t.Helper()
	orig := installStopSignal
	stopCh := make(chan struct{})
	abortCh := make(chan struct{})
	if stopClosed {
		close(stopCh)
	}
	if abortClosed {
		close(abortCh)
	}
	installStopSignal = func() (<-chan struct{}, <-chan struct{}, func()) {
		return stopCh, abortCh, func() {}
	}
	t.Cleanup(func() { installStopSignal = orig })
}

// withStdinTTY overrides the isStdinTTY seam for the test's lifetime.
func withStdinTTY(t *testing.T, tty bool) {
	t.Helper()
	orig := isStdinTTY
	t.Cleanup(func() { isStdinTTY = orig })
	isStdinTTY = func() bool { return tty }
}

// withClosedStopSignal stubs a first-signal-only world: stop is closed,
// abort stays open.
func withClosedStopSignal(t *testing.T) {
	t.Helper()
	withStubbedSignals(t, true, false)
}

// withClosedAbortSignal stubs a second-signal world: both stop and abort are
// closed, since stopsignal.Relay always closes stop before abort.
func withClosedAbortSignal(t *testing.T) {
	t.Helper()
	withStubbedSignals(t, true, true)
}

// withAbortOnlySignal closes abort but leaves stop open. No real Ctrl-C
// delivers that; it exists only so a test binds to the abort channel instead
// of short-circuiting on stop.
func withAbortOnlySignal(t *testing.T) {
	t.Helper()
	withStubbedSignals(t, false, true)
}

// A pre-closed stop channel must win over the empty-queue verdict (exit 2):
// RunContinuous observes the stop on its first refill call, before it
// discovers the queue is empty.
func TestRunExitCode_ContinuousDispatch_SignalledStop_WinsOverEmptyQueue(t *testing.T) {
	withClosedStopSignal(t)

	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	dir := tempCheckoutLogDir(t)
	fc := forge.NewFake(testDispatchLabels) // no open issues
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != int(exitcode.SignalledStop) {
		t.Errorf("runExitCode(lc) = %d, want %d (waves.ErrSignalledStop) -- must not flatten into exit 2", got, int(exitcode.SignalledStop))
	}
}

// The same precedence holds against the blocked-issue verdict (exit 3): an
// open issue exists but is blocked, and a pre-closed stop still wins.
func TestRunExitCode_ContinuousDispatch_SignalledStop_WinsOverAllBlocked(t *testing.T) {
	withClosedStopSignal(t)

	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	dir := tempCheckoutLogDir(t)
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "1",
		Body:   "## Blocked by\n- #2",
		Labels: []string{c.Label},
	})
	fc.SetIssue(forge.Issue{Number: "2", State: "OPEN"}) // blocker, not yet complete
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != int(exitcode.SignalledStop) {
		t.Errorf("runExitCode(lc) = %d, want %d (waves.ErrSignalledStop) -- must not flatten into exit 3", got, int(exitcode.SignalledStop))
	}
}

// A pre-closed abort channel must exit exitcode.SignalledStop the same as a
// pre-closed stop alone, so a driving loop like the daemon sees one exit code
// whichever escalation level fired.
func TestRunExitCode_ContinuousDispatch_SignalledAbort_ExitsSameCodeAsStop(t *testing.T) {
	withClosedAbortSignal(t)

	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	dir := tempCheckoutLogDir(t)
	fc := forge.NewFake(testDispatchLabels) // no open issues
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != int(exitcode.SignalledStop) {
		t.Errorf("runExitCode(lc) = %d, want %d (waves.ErrSignalledStop) -- an abort exits the same code as a graceful drain", got, int(exitcode.SignalledStop))
	}
}
