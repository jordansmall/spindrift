package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/testutil"
	"spindrift.dev/launcher/internal/waves"
)

// Exercises run's orchestration logic, not the bootstrap prologue, against a
// fake-populated launchContext with no ISSUE_NUMBER and no dispatchable issues.
func TestRun_EmptyQueue_ReturnsErrQueueEmpty(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
	fc := forge.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	err := run(lc, io.Discard, io.Discard)

	if !errors.Is(err, errQueueEmpty) {
		t.Fatalf("run(lc) = %v, want errQueueEmpty", err)
	}
}

// Pins the translation from errQueueEmpty to exit code 2 that main once did
// inline, against a fake-populated launchContext with no bootstrap.
func TestRunExitCode_EmptyQueue_ReturnsExitCode2(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
	fc := forge.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != 2 {
		t.Errorf("runExitCode(lc) = %d, want 2 (errQueueEmpty)", got)
	}
}

// The operator-facing line for an empty queue is part of the exit-2 contract:
// without it a bare exit 2 reads as a failure.
func TestRunExitCode_EmptyQueue_SaysNothingToDo(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
	fc := forge.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	var buf bytes.Buffer
	runExitCode(lc, &buf, io.Discard)
	out := buf.String()

	if want := "no open 'ready-for-agent' issues — nothing to do."; !strings.Contains(out, want) {
		t.Errorf("output missing %q:\n%s", want, out)
	}
}

// An issue the other family holds is not "no open issues": the terminal line
// must name it (#3584), while the exit code stays 2.
func TestRun_EmptyQueue_NamesCrossFamilyHeldIssue(t *testing.T) {
	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "42", Labels: []string{c.Label, "agent-research-in-progress"}})
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	var err error
	var buf bytes.Buffer
	err = run(lc, &buf, io.Discard)
	out := buf.String()

	if !errors.Is(err, errQueueEmpty) {
		t.Fatalf("run(lc) = %v, want errQueueEmpty", err)
	}
	if want := "no dispatchable 'ready-for-agent' issues — #42 held by agent-research-in-progress."; !strings.Contains(out, want) {
		t.Errorf("output missing %q:\n%s", want, out)
	}
	if bad := "no open 'ready-for-agent' issues"; strings.Contains(out, bad) {
		t.Errorf("output must not say %q:\n%s", bad, out)
	}
}

// One-shot run with a held issue beside a blocked dispatchable one: the run
// ends ErrOpenNoneDispatchable (exit 3), which says nothing about #42, so the
// per-issue line must come from discovery itself (#3584).
func TestRun_OneShot_NamesHeldIssueWhenRestBlocked(t *testing.T) {
	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Body: "## Blocked by\n- #2", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "2", State: "OPEN"})
	fc.SetIssue(forge.Issue{Number: "42", Labels: []string{c.Label, "agent-research-in-progress"}})
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	var err error
	var buf bytes.Buffer
	err = run(lc, &buf, io.Discard)
	out := buf.String()

	if !errors.Is(err, waves.ErrOpenNoneDispatchable) {
		t.Fatalf("run(lc) = %v, want ErrOpenNoneDispatchable", err)
	}
	if n := strings.Count(out, "==> #42 held by agent-research-in-progress — skipped"); n != 1 {
		t.Errorf("held line appeared %d time(s), want 1:\n%s", n, out)
	}
}

// Same, with #1 dispatchable: the held issue must not be dropped silently
// just because the run went on to dispatch (#3584).
func TestRun_OneShot_NamesHeldIssueAlongsideDispatchable(t *testing.T) {
	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.Label = "ready-for-agent"
	c.runnerKind = "bwrap"
	dir := tempLogDir(t)
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "42", Labels: []string{c.Label, "agent-research-in-progress"}})
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, runner.NewFake()),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	var buf bytes.Buffer
	runExitCode(lc, &buf, io.Discard)
	out := buf.String()

	if n := strings.Count(out, "==> #42 held by agent-research-in-progress — skipped"); n != 1 {
		t.Errorf("held line appeared %d time(s), want 1:\n%s", n, out)
	}
}

// Regression test for #522/#477: with MAX_JOBS unset (0, the uncapped drain
// default) the queue path must not loop dispatchWaves waiting for a blocker; a
// batch with nothing dispatchable exits straight to code 3.
func TestRunExitCode_QueueMaxJobsZero_NoneDispatchable_ReturnsExitCode3(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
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

	if got := runExitCode(lc, io.Discard, io.Discard); got != 3 {
		t.Errorf("runExitCode(lc) = %d, want 3 (ErrOpenNoneDispatchable)", got)
	}
}

// Regression test for #524: zero selected with issues held (here all
// overlap-deferred) exits 3, matching the queue path, not the generic exit 1
// other selective-dispatch errors use.
func TestSelectiveDispatchExitCode_ZeroSelected_ReturnsExitCode3(t *testing.T) {
	c := baseConfig()
	c.Label = "agent-trigger"
	c.OverlapGate = "defer"
	dir := tempLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{
		Number: "10",
		Body:   "## Touches\n- lib/env-schema.nix",
		Labels: []string{c.Label},
	})
	fc.SetIssue(forge.Issue{
		Number: "20",
		Body:   "## Touches\n- lib/env-schema.nix",
		State:  "OPEN",
		Labels: []string{c.InProgressLabel},
	})

	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := selectiveDispatchExitCode(lc, []string{"10"}, true, io.Discard, io.Discard); got != 3 {
		t.Errorf("selectiveDispatchExitCode(lc, [10], true) = %d, want 3 (ErrOpenNoneDispatchable)", got)
	}
}

// A drain that passed over every issue for a live run dispatched nothing: it
// exits as an empty queue does, so the caller waits instead of refilling.
func TestAllLockHeldExitsQueueEmpty(t *testing.T) {
	err := fmt.Errorf("drain: %w", waves.ErrAllLockHeld)
	if got := exitCodeFor(err); got != int(exitcode.QueueEmpty) {
		t.Errorf("exitCodeFor = %d, want %d", got, exitcode.QueueEmpty)
	}
}

// A selective dispatch whose every listed issue a live run holds passes them
// over and exits 2 (queue-empty), not the generic exit 1.
func TestSelectiveDispatchExitCode_AllLockHeld_ReturnsExitCode2(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "10", State: "OPEN", Labels: []string{c.Label}})
	release, err := dispatch.ClaimIssue(dir, "10")
	if err != nil {
		t.Fatalf("ClaimIssue: %v", err)
	}
	t.Cleanup(release)

	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := selectiveDispatchExitCode(lc, []string{"10"}, true, io.Discard, io.Discard); got != int(exitcode.QueueEmpty) {
		t.Errorf("selectiveDispatchExitCode(lc, [10], true) = %d, want %d (ErrAllLockHeld)", got, exitcode.QueueEmpty)
	}
}

// A queue drain that passes over every issue for a live run still reconciles:
// the late-merge sweep claims its stamp before the run exits 2 (queue-empty).
func TestRunExitCode_AllLockHeld_ReconcilesAfterDispatch(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "10", State: "OPEN", Labels: []string{c.Label}})
	release, err := dispatch.ClaimIssue(dir, "10")
	if err != nil {
		t.Fatalf("ClaimIssue: %v", err)
	}
	t.Cleanup(release)

	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		capabilities: testCapabilities(t, c, fc, fc),
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != int(exitcode.QueueEmpty) {
		t.Errorf("runExitCode(lc) = %d, want %d (ErrAllLockHeld)", got, exitcode.QueueEmpty)
	}
	if _, err := os.Stat(hostpaths.LateMergeSweepLock(dir)); err != nil {
		t.Errorf("late-merge sweep lock: %v (reconcileAfterDispatch did not run)", err)
	}
}

// Pins selectiveDispatchExitCode's wiring of isStdinTTY(): without a terminal
// and without --yes, an unlabeled issue aborts before any Box launches.
func TestSelectiveDispatchExitCode_NonTTYUnlabeled_AbortsWithoutDispatch(t *testing.T) {
	withStdinTTY(t, false)

	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "15", Labels: []string{}})
	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	var stderr bytes.Buffer
	if got := selectiveDispatchExitCode(lc, []string{"15"}, false, io.Discard, &stderr); got != 1 {
		t.Errorf("selectiveDispatchExitCode(lc) = %d, want 1", got)
	}
	if !strings.Contains(stderr.String(), "--yes") {
		t.Errorf("stderr = %q, want a --yes hint", stderr.String())
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0", len(fr.RunCalls))
	}
}

// CONTINUOUS_DISPATCH must preserve exit-2 semantics unchanged (#527): an empty
// queue exits the same way whether or not continuous mode is enabled.
func TestRunExitCode_ContinuousDispatch_EmptyQueue_ReturnsExitCode2(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	dir := tempCheckoutLogDir(t)
	fc := forge.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != 2 {
		t.Errorf("runExitCode(lc) = %d, want 2 (errQueueEmpty)", got)
	}
}

// A tracker failure on continuous mode's one startup query must surface as a
// raw error (exit 1), not be swallowed into ErrOpenNoneDispatchable/exit 3 the
// way refill tolerates a later, mid-run discover failure.
func TestRun_ContinuousDispatch_StartupQueryError_Propagates(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	dir := tempCheckoutLogDir(t)
	fc := forge.NewFake()
	fc.ListIssuesErr = boxErr
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	err := run(lc, io.Discard, io.Discard)
	if !errors.Is(err, boxErr) {
		t.Fatalf("run(lc) = %v, want the raw ListIssuesErr", err)
	}
	if errors.Is(err, waves.ErrOpenNoneDispatchable) {
		t.Errorf("run(lc) = %v, must not flatten into ErrOpenNoneDispatchable", err)
	}
}

// Regression test for #1645's exit-code split: the only open issue is blocked,
// so continuous mode must exit 3 (ErrOpenNoneDispatchable), not fold into the
// empty-queue exit 2 that shares the same waves.RunContinuous call.
func TestRunExitCode_ContinuousDispatch_AllBlocked_ReturnsExitCode3(t *testing.T) {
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

	if got := runExitCode(lc, io.Discard, io.Discard); got != 3 {
		t.Errorf("runExitCode(lc) = %d, want 3 (ErrOpenNoneDispatchable)", got)
	}
}

// With CONTINUOUS_DISPATCH enabled and the freshness probe reporting
// not-applicable (RUNNER_KIND=bwrap, which never blocks a refill), a dispatchable
// issue launches and the run exits 0.
func TestRunExitCode_ContinuousDispatch_Fresh_DispatchesAndReturns0(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runnerKind = "bwrap"
	dir := tempCheckoutLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})

	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != 0 {
		t.Errorf("runExitCode(lc) = %d, want 0", got)
	}
	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "1" {
		t.Errorf("RunCalls: got %v, want exactly issue 1", fr.RunCalls)
	}
}

// Regression test for #1645: a standalone empty-queue precheck plus
// RunContinuous's bootstrap refill printed two "==> querying open" lines before
// the first Box launched. Exactly one must appear.
func TestRunExitCode_ContinuousDispatch_QueriesTrackerOnceBeforeFirstDispatch(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runnerKind = "bwrap"
	dir := tempCheckoutLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})

	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	out := captureRunStdout(t, lc, 0)

	firstDispatch := strings.Index(out, "    -> #")
	if firstDispatch == -1 {
		t.Fatalf("no dispatch line found in output:\n%s", out)
	}
	before := strings.Count(out[:firstDispatch], "==> querying open")
	if before != 1 {
		t.Errorf("\"==> querying open\" appeared %d time(s) before the first dispatch line, want exactly 1:\n%s", before, out)
	}
}

// Regression test for #1666, driven through the real runContinuousDispatch
// refill loop so it covers the wiring too. #1's Box adds #2 mid-run, so the
// refill must log exactly one line naming #2 and not repeat the baseline
// "querying open" line.
func TestRunExitCode_ContinuousDispatch_RefillAnnouncesOnlyNewIssue(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runnerKind = "bwrap"
	dir := tempCheckoutLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})

	fr := runner.NewFake()
	fr.RunFunc = func(box runner.Box) error {
		if box.Issue == "1" {
			fc.SetIssue(forge.Issue{Number: "2", Labels: []string{c.Label}})
		}
		return nil
	}
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	out := captureRunStdout(t, lc, 0)

	// The baseline line and the new-issue announcement share the "==> querying
	// open" prefix by design, so tell them apart by the "new:" suffix.
	total := strings.Count(out, "==> querying open")
	named := strings.Count(out, "new: #2")
	if total != 2 || named != 1 {
		t.Errorf("got %d \"==> querying open\" line(s) and %d \"new: #2\" line(s), want exactly one baseline line and one line naming #2:\n%s", total, named, out)
	}
}

// Regression test for #600: a bare agent-in-progress issue with an open
// non-draft PR is what a live runner's work looks like, the same shape as a
// crash-stranded issue, and the discovered-origin sweep once force-pushed and
// merged over it. Two "runners" share one fake forge; this run must leave the
// issue's PR and labels untouched.
func TestRun_DoesNotAdoptLiveRunnersInProgressIssue(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.BranchPrefix = "agent/issue-"
	dir := tempLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	// Issue #5 is another runner's live work: agent-in-progress with an open PR
	// and no explicit recovery signal.
	fc.SetIssue(forge.Issue{Number: "5", Labels: []string{c.InProgressLabel}})
	fc.SetPR(forge.AgentBranchName(c.BranchPrefix, "5"), forge.PR{URL: "https://github.com/owner/repo/pull/5"})

	sf := settle.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, nil),
		merge:        sf,
		terminated:   terminate.NewRegistry(),
	}

	if err := run(lc, io.Discard, io.Discard); !errors.Is(err, errQueueEmpty) {
		t.Fatalf("run(lc) = %v, want errQueueEmpty (no other issue dispatchable)", err)
	}
	if len(sf.RecoverCalls) != 0 {
		t.Errorf("expected no Recover calls on a bare in-progress issue; got %v", sf.RecoverCalls)
	}
	if len(fc.TransitionStateCalls) != 0 {
		t.Errorf("expected no label churn on issue #5; got %v", fc.TransitionStateCalls)
	}
	if fc.Merged != "" {
		t.Errorf("expected no merge; fc.Merged=%q", fc.Merged)
	}
}

// Pins the exit code 4 case (#527): with the freshness probe reporting
// rebuild-needed, no Box launches. The test forces that verdict with a base-branch
// fetch that fails from a real repo whose configured origin is unreachable. #1579
// carves the not-a-repo case and #2034 the no-origin case out of this same
// fetch-failure path, so the fixture must be a genuine repo to still land here.
func TestRunExitCode_ContinuousDispatch_ImageStale_ReturnsExitCode4(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runtime = "podman"
	c.BaseBranch = "main"
	dir := tempLogDir(t)
	if err := runGit(dir, "init"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := runGit(dir, "remote", "add", "origin", "https://example.invalid/nope.git"); err != nil {
		t.Fatalf("git remote add: %v", err)
	}

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})

	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != 4 {
		t.Errorf("runExitCode(lc) = %d, want 4 (waves.ErrImageStale)", got)
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0 (no Box launches once the probe is stale)", len(fr.RunCalls))
	}
}

// Regression test for #2777: the stale-drain heldBack count comes from a
// reporting-only queue.Pending() call, never the CLI's discover() closure. A
// failing tracker query makes that call error, and the error must stay inert:
// no "==> querying open" line, still exit 4, still no Box.
func TestRunExitCode_ContinuousDispatch_ImageStaleOnFirstRefillWithTransientDiscoverError_ReturnsExitCode4(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runtime = "podman"
	c.BaseBranch = "main"
	dir := tempLogDir(t)
	if err := runGit(dir, "init"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := runGit(dir, "remote", "add", "origin", "https://example.invalid/nope.git"); err != nil {
		t.Fatalf("git remote add: %v", err)
	}

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	fc.ListIssuesErr = boxErr

	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	out := captureRunStdout(t, lc, 4) // 4: waves.ErrImageStale
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0 (no Box launches once the probe is stale)", len(fr.RunCalls))
	}
	if strings.Contains(out, "==> querying open") {
		t.Errorf("stdout must not contain \"==> querying open\" (heldBack discover() call is reporting-only, not a real poll):\n%s", out)
	}
}

// Regression test for #2939: the headless pending closure once reported a raw
// len(queryOpenIssues(...)) with no readiness filtering, so a blocked
// candidate inflated heldBack. #1 is unblocked and #2 blocked by still-open
// #9, with the probe stale from the first refill: heldBack must be 1, not 2.
func TestRunExitCode_ContinuousDispatch_ImageStaleHeldBackExcludesBlockedIssue(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runtime = "podman"
	c.BaseBranch = "main"
	dir := tempLogDir(t)
	if err := runGit(dir, "init"); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := runGit(dir, "remote", "add", "origin", "https://example.invalid/nope.git"); err != nil {
		t.Fatalf("git remote add: %v", err)
	}

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{
		Number: "2",
		Body:   "## Blocked by\n- #9",
		Labels: []string{c.Label},
	})
	fc.SetIssue(forge.Issue{Number: "9", State: "OPEN"}) // #2's blocker, unmet

	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	out := captureRunStdout(t, lc, 4) // 4: waves.ErrImageStale
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0 (no Box launches once the probe is stale)", len(fr.RunCalls))
	}
	if !strings.Contains(out, "1 issue(s) held back") {
		t.Errorf("stdout: got %q, want a drain report line reporting exactly 1 issue held back (issue #2 excluded by its unresolved blocker)", out)
	}
	if strings.Contains(out, "2 issue(s) held back") {
		t.Errorf("stdout: got %q, must not count issue #2 as held back while it's still blocked by open #9", out)
	}
}

// continuousDispatchErr ranks a wrapped ErrImageStale above even a distinct
// non-nil firstQueryErr. No end-to-end test can reach this, since the
// stale-drain heldBack query never touches firstQueryErr (#2777).
func TestContinuousDispatchErr_ImageStaleWinsOverFirstQueryErr(t *testing.T) {
	err := fmt.Errorf("refill: %w", waves.ErrImageStale)
	firstQueryErr := errors.New("transient: tracker hiccup")

	got := continuousDispatchErr(err, firstQueryErr)

	if !errors.Is(got, waves.ErrImageStale) {
		t.Errorf("continuousDispatchErr(err, firstQueryErr) = %v, want errors.Is(got, waves.ErrImageStale)", got)
	}
}

// Proves continuousDispatchErr's next priority: when err carries neither
// sentinel, a non-nil firstQueryErr wins over err itself.
func TestContinuousDispatchErr_FirstQueryErrWinsWhenNotStale(t *testing.T) {
	firstQueryErr := errors.New("first query: distinct sentinel")
	err := errors.New("some other refill error")

	got := continuousDispatchErr(err, firstQueryErr)

	if got != firstQueryErr {
		t.Errorf("continuousDispatchErr(err, firstQueryErr) = %v, want firstQueryErr (%v)", got, firstQueryErr)
	}
}

// Proves continuousDispatchErr's fallback: with neither ErrImageStale nor a
// firstQueryErr in play, the raw err passes through unchanged.
func TestContinuousDispatchErr_FallsBackToRawErr(t *testing.T) {
	err := errors.New("raw refill error")

	got := continuousDispatchErr(err, nil)

	if got != err {
		t.Errorf("continuousDispatchErr(err, nil) = %v, want err (%v)", got, err)
	}
}

// continuousDispatchErr's top priority: a wrapped ErrSignalledStop wins even
// when err also carries ErrImageStale (#3520). RunContinuous returns one sentinel per call today, so this guards
// a future caller that could wrap both.
func TestContinuousDispatchErr_SignalledStopWinsOverImageStale(t *testing.T) {
	err := fmt.Errorf("refill: %w: %w", waves.ErrSignalledStop, waves.ErrImageStale)

	got := continuousDispatchErr(err, nil)

	if !errors.Is(got, waves.ErrSignalledStop) {
		t.Errorf("continuousDispatchErr(err, nil) = %v, want errors.Is(got, waves.ErrSignalledStop)", got)
	}
}

// Proves continuousDispatchErr's top priority also beats a stashed
// firstQueryErr, not just ErrImageStale: an operator's stop request must
// never be masked by a first-discover error either (#3520).
func TestContinuousDispatchErr_SignalledStopWinsOverFirstQueryErr(t *testing.T) {
	err := waves.ErrSignalledStop
	firstQueryErr := errors.New("transient: tracker hiccup")

	got := continuousDispatchErr(err, firstQueryErr)

	if !errors.Is(got, waves.ErrSignalledStop) {
		t.Errorf("continuousDispatchErr(err, firstQueryErr) = %v, want errors.Is(got, waves.ErrSignalledStop)", got)
	}
}

// The batch dispatch path (`run`) threads NewReadiness's failed set (#1103)
// through to the wave engine: an issue whose own DepsOf call errored is held for
// retry, not dispatched and not cascade-failed, while an unaffected sibling in the
// same batch still dispatches.
func TestRun_DepsOfCheckFailure_HoldsIssueNotDispatched(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	dir := tempLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{c.Label}})

	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: failDepsOf{Fake: fc, num: "1"},
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if err := run(lc, io.Discard, io.Discard); err != nil {
		t.Fatalf("run(lc): %v", err)
	}

	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "2" {
		t.Fatalf("RunCalls: got %v, want exactly issue 2", fr.RunCalls)
	}

	iss1, err := fc.Issue("1")
	if err != nil {
		t.Fatalf("Issue(1): %v", err)
	}
	if containsLabel(iss1.Labels, c.FailedLabel) {
		t.Errorf("issue 1 must NOT be cascade-failed on a DepsOf check failure; labels=%v", iss1.Labels)
	}
}

// CONTINUOUS_DISPATCH's discover closure threads NewReadiness's failed set (#1103)
// through to nextReady exactly as the batch path does: an issue whose own DepsOf
// call errored is held for retry rather than dispatched, while an unaffected
// sibling still dispatches.
func TestRunExitCode_ContinuousDispatch_DepsOfCheckFailure_HoldsIssueNotDispatched(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 2
	c.runnerKind = "bwrap"
	dir := tempCheckoutLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{c.Label}})

	fr := runner.NewFake()
	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: failDepsOf{Fake: fc, num: "1"},
		codeForge:    fc,
		factory:      testFactory(t, dir, fr),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	if got := runExitCode(lc, io.Discard, io.Discard); got != 0 {
		t.Errorf("runExitCode(lc) = %d, want 0", got)
	}
	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "2" {
		t.Fatalf("RunCalls: got %v, want exactly issue 2", fr.RunCalls)
	}

	iss1, err := fc.Issue("1")
	if err != nil {
		t.Fatalf("Issue(1): %v", err)
	}
	if containsLabel(iss1.Labels, c.FailedLabel) {
		t.Errorf("issue 1 must NOT be cascade-failed on a DepsOf check failure; labels=%v", iss1.Labels)
	}
}

// An issue the other family holds is announced once per run, and a continuous
// run whose first poll finds only held issues ends with the held-naming
// terminal line rather than "no open" (#3584). Exit stays 2.
func TestRunExitCode_ContinuousDispatch_AllHeld_NamesHeldIssue(t *testing.T) {
	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runnerKind = "bwrap"
	dir := tempCheckoutLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "42", Labels: []string{c.Label, "agent-research-in-progress"}})

	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: fc,
		codeForge:    fc,
		factory:      testFactory(t, dir, runner.NewFake()),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}
	var buf bytes.Buffer
	err := run(lc, &buf, io.Discard)
	out := buf.String()
	if !errors.Is(err, errQueueEmpty) {
		t.Fatalf("run(lc) = %v, want errQueueEmpty", err)
	}
	if got := exitCodeFor(err); got != 2 {
		t.Errorf("exitCodeFor = %d, want 2", got)
	}
	if want := "no dispatchable 'ready-for-agent' issues — #42 held by agent-research-in-progress."; !strings.Contains(out, want) {
		t.Errorf("output missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "no open") {
		t.Errorf("output must not say \"no open\":\n%s", out)
	}
	if n := strings.Count(out, "#42 held by agent-research-in-progress — skipped"); n != 1 {
		t.Errorf("held announcement appeared %d time(s), want 1:\n%s", n, out)
	}
}

// The refill that follows #1's completion polls again; the held #2 must not be
// announced a second time (#3584).
func TestRunExitCode_ContinuousDispatch_RefillDoesNotRepeatHeldAnnouncement(t *testing.T) {
	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.Label = "ready-for-agent"
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runnerKind = "bwrap"
	dir := tempCheckoutLogDir(t)

	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{c.Label, "agent-research-in-progress"}})
	tracker := &pollCountingTracker{IssueTracker: fc}

	lc := &launchContext{
		config:       c,
		pwd:          dir,
		issueTracker: tracker,
		codeForge:    fc,
		factory:      testFactory(t, dir, runner.NewFake()),
		merge:        settle.NewFake(),
		terminated:   terminate.NewRegistry(),
	}

	out := captureRunStdout(t, lc, 0)

	// Without a second poll the no-repeat assertion below would pass vacuously.
	if n := tracker.polls.Load(); n < 2 {
		t.Fatalf("ListIssues polled %d time(s), want >= 2 (a refill poll)", n)
	}
	if n := strings.Count(out, "held by"); n != 1 {
		t.Errorf("\"held by\" appeared %d time(s), want exactly 1:\n%s", n, out)
	}
	if !strings.Contains(out, "==> #2 held by agent-research-in-progress — skipped") {
		t.Errorf("output missing held announcement for #2:\n%s", out)
	}
}

// pollCountingTracker counts ListIssues calls so a test can prove a refill
// poll actually ran.
type pollCountingTracker struct {
	forge.IssueTracker
	polls atomic.Int32
}

func (p *pollCountingTracker) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	p.polls.Add(1)
	return p.IssueTracker.ListIssues(state)
}

// captureRunStdout runs lc, asserts the want exit code, and returns its stdout.
// Wave output still goes to process stdout, so the launcher's lines share the
// captured os.Stdout to stay in one ordered stream.
func captureRunStdout(t *testing.T, lc *launchContext, want int) string {
	t.Helper()
	return testutil.CaptureStdout(t, func() {
		if got := runExitCode(lc, os.Stdout, io.Discard); got != want {
			t.Errorf("runExitCode(lc) = %d, want %d", got, want)
		}
	})
}

// A MAX_JOBS-capped batch dispatch resolves blockers per candidate and stops
// once the cap is met, so five discovered candidates with the first unblocked
// cost one native-dependency read, not five (#8012). MAX_JOBS=0 keeps the
// eager sweep: every discovered candidate is read up front, so the cycle check
// sees the whole batch.
func TestRun_MaxJobsReadsOnlyWhatItWalks(t *testing.T) {
	cases := []struct {
		name      string
		maxJobs   int
		issues    []string
		wantReads []string
	}{
		{"cap reads only until met", 1, []string{"1", "2", "3", "4", "5"}, []string{"1"}},
		{"zero reads every candidate", 0, []string{"1", "2", "3"}, []string{"1", "2", "3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := baseConfig()
			c.Label = "ready-for-agent"
			c.MaxJobs = tc.maxJobs
			dir := tempLogDir(t)

			fc := forge.NewFake(testDispatchLabels)
			for _, n := range tc.issues {
				fc.SetIssue(forge.Issue{Number: n, Labels: []string{c.Label}})
			}
			fr := runner.NewFake()
			lc := &launchContext{
				config:       c,
				pwd:          dir,
				issueTracker: fc,
				codeForge:    fc,
				factory:      testFactory(t, dir, fr),
				merge:        settle.NewFake(),
				terminated:   terminate.NewRegistry(),
			}

			if err := run(lc, io.Discard, io.Discard); err != nil {
				t.Fatalf("run(lc): %v", err)
			}

			if tc.maxJobs == 1 && (len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "1") {
				t.Fatalf("RunCalls: got %v, want exactly issue 1", fr.RunCalls)
			}
			if got := slices.Sorted(slices.Values(fc.NativeDepsCalls)); !slices.Equal(got, tc.wantReads) {
				t.Errorf("NativeDepsOf calls = %v, want %v", got, tc.wantReads)
			}
		})
	}
}
