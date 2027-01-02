package main

import (
	"io"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/freshness"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// TestRunContinuousDispatch_CleanSuccessPreservesHostTaintGuard_Halts pins that
// runContinuousDispatch's success path keeps the freshness guard: were
// a clean run to wipe the rev an earlier stale run recorded, the next same-rev
// stale verdict would be a rebuild (exit 4) instead of a host-taint halt (exit 5).
func TestRunContinuousDispatch_CleanSuccessPreservesHostTaintGuard_Halts(t *testing.T) {
	const freshHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" // 32 chars
	const staleHash = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" // 32 chars, distinct

	c := baseConfig()
	c.ContinuousDispatch = true
	c.MaxParallel = 1
	c.runtime = "podman"
	c.BaseBranch = "main"
	c.Label = "ready-for-agent"
	c.IssueTracker = "local"
	c.CodeForge = "local"
	c.flakeImageAttr = ".#image"
	c.imageTag = "spindrift:" + freshHash // the loaded image

	// newStaleProbeRepo's dir/origin round-trip gives a real git rev that must
	// not move between the three calls below, so rev R stays the same guard key
	// across calls 1 and 3.
	dir, _ := newStaleProbeRepo(t)

	it := forge.NewFake(testDispatchLabels)
	it.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	cf := it // fully-local: the same fake stands in for both seams

	fr := runner.NewFake()
	f := testFactory(t, dir, fr)
	s := settle.NewFake()
	lp := fakeLiveness{}

	staleEval := &freshness.Fake{OutPath: "/nix/store/" + staleHash + "-img"}
	freshEval := &freshness.Fake{OutPath: "/nix/store/" + freshHash + "-img"}
	// All three calls share one realize fake: this test asserts nothing about
	// realize, only about the host-taint guard.
	realizeFake := freshness.NewRealizerFake()

	// Call 1: a stale probe with no prior guard is content staleness, so it
	// arms the guard at rev R.
	err1 := runContinuousDispatch(c, it, cf, dir, f, s, terminate.NewRegistry(), staleEval, realizeFake, lp, io.Discard, io.Discard)
	if got := exitCodeFor(err1); got != 4 {
		t.Fatalf("call 1: exitCodeFor(err1) = %d, want 4 (waves.ErrImageStale)", got)
	}
	rev := freshness.NewGuard(dir).Prior()
	if rev == "" {
		t.Fatalf("call 1: Guard.Prior() = %q, want a non-empty recorded rev (guard armed)", rev)
	}

	// Call 2: a fresh probe dispatches and settles issue #1, so
	// runContinuousDispatch takes its success path, which must leave the guard
	// armed by call 1 in place.
	err2 := runContinuousDispatch(c, it, cf, dir, f, s, terminate.NewRegistry(), freshEval, realizeFake, lp, io.Discard, io.Discard)
	if err2 != nil {
		t.Fatalf("call 2: runContinuousDispatch = %v, want nil (fresh probe + one dispatchable issue settles cleanly)", err2)
	}
	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "1" {
		t.Fatalf("call 2: fr.RunCalls = %v, want exactly one Run call for issue #1", fr.RunCalls)
	}
	if got := freshness.NewGuard(dir).Prior(); got != rev {
		t.Fatalf("call 2: Guard.Prior() = %q, want %q -- the fix under test: an unrelated clean success must PRESERVE the host-taint guard armed by call 1 (the success path no longer unconditionally clears the Guard's recorded rev)", got, rev)
	}

	// Call 3: stale again at the same rev R is the host-taint signature. The
	// guard survived call 2, so it halts with exit 5 rather than reporting content
	// staleness again.
	err3 := runContinuousDispatch(c, it, cf, dir, f, s, terminate.NewRegistry(), staleEval, realizeFake, lp, io.Discard, io.Discard)
	if got := exitCodeFor(err3); got != 5 {
		t.Fatalf("call 3: exitCodeFor(err3) = %d, want 5 (errImageHostTainted — same-rev repeat after the guard survived call 2's clean success)", got)
	}
	if got := freshness.NewGuard(dir).Prior(); got != "" {
		t.Fatalf("call 3: Guard.Prior() = %q, want empty (Guard.Classify's host-taint-halt path clears the recorded rev after reporting the non-convergence)", got)
	}
}
