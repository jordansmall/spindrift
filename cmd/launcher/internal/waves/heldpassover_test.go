package waves

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/testutil"
)

// holdIssue takes num's per-issue lock the way a live run in the same checkout
// does, for the rest of the test.
func holdIssue(t *testing.T, dir, num string) {
	t.Helper()
	release, err := dispatch.ClaimIssue(dir, num)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
}

// heldDrain drains issues through drainMaxJobs with a recording claimer so a
// test can see which issues reached the tracker claim. lazy routes the batch
// through NewDrainInput as a capped discovery drain does.
func heldDrain(t *testing.T, c Config, dir string, lazy bool, nums ...string) (out string, fc *forge.Fake, fr *runner.Fake, q *FakeQueue, err error) {
	t.Helper()
	fc = forge.NewFake(dispatchLabels(c, "agent-trigger"))
	for _, n := range nums {
		fc.SetIssue(forge.Issue{Number: n, Labels: []string{"agent-trigger"}})
	}
	fr = runner.NewFake()
	q = NewFakeQueue()
	b := Batch{Issues: numberedIssues(nums...)}
	if lazy {
		in, derr := NewDrainInput(c, fc, OriginDiscovered, b.Issues)
		if derr != nil || !in.Lazy {
			t.Fatalf("NewDrainInput: lazy=%v err=%v", in.Lazy, derr)
		}
		b = in.Batch
	}
	f := testFactory(t, dir, fr)
	out = testutil.CaptureStdout(t, func() {
		err = drainMaxJobs(c, fc, fc, dir, f, newSettle(fc, fc), OriginDiscovered, b, q, nil)
	})
	return out, fc, fr, q, err
}

func TestDrainMaxJobs_PassesOverLockHeldIssueWithoutTakingAJob(t *testing.T) {
	for _, lazy := range []bool{false, true} {
		t.Run(fmt.Sprintf("lazy=%v", lazy), func(t *testing.T) {
			c := lazyConfig()
			dir := tempLogDir(t)
			holdIssue(t, dir, "1")
			out, fc, _, q, err := heldDrain(t, c, dir, lazy, "1", "2")
			if err != nil {
				t.Fatalf("drainMaxJobs: %v", err)
			}
			if len(q.ClaimCalls) != 1 || q.ClaimCalls[0] != "2" {
				t.Errorf("ClaimCalls=%v, want only #2", q.ClaimCalls)
			}
			if !strings.Contains(out, "#1 held by a live run in this checkout; passing over") {
				t.Errorf("stdout=%q, want pass-over line naming #1", out)
			}
			if strings.Contains(out, "remain") {
				t.Errorf("stdout=%q, a passed-over issue is not a remainder", out)
			}
			if lazy {
				for _, n := range fc.NativeDepsCalls {
					if n == "1" {
						t.Errorf("blocker read for held #1: %v", fc.NativeDepsCalls)
					}
				}
			}
		})
	}
}

func TestDrainMaxJobs_HeldIssueDoesNotCountTowardMaxJobs(t *testing.T) {
	c := lazyConfig()
	c.MaxJobs = 2
	dir := tempLogDir(t)
	holdIssue(t, dir, "1")
	_, _, _, q, err := heldDrain(t, c, dir, false, "1", "2", "3")
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}
	got := append([]string(nil), q.ClaimCalls...)
	slices.Sort(got) // the wave claims concurrently
	if len(got) != 2 || got[0] != "2" || got[1] != "3" {
		t.Errorf("ClaimCalls=%v, want #2 and #3", q.ClaimCalls)
	}
}

// Every listed issue held by a live run dispatches nothing, so it must read as
// "nothing to do" to the caller (exit 2), not as dispatched work.
func TestDrainMaxJobs_AllLockHeldIsNothingToDo(t *testing.T) {
	for _, lazy := range []bool{false, true} {
		t.Run(fmt.Sprintf("lazy=%v", lazy), func(t *testing.T) {
			c := lazyConfig()
			dir := tempLogDir(t)
			holdIssue(t, dir, "1")
			holdIssue(t, dir, "2")
			out, fc, fr, q, err := heldDrain(t, c, dir, lazy, "1", "2")
			if !errors.Is(err, ErrAllLockHeld) {
				t.Fatalf("err=%v, want ErrAllLockHeld", err)
			}
			if !strings.Contains(out, "no unblocked issues to drain — nothing to do.") {
				t.Errorf("stdout=%q, want nothing-to-do line", out)
			}
			if len(q.ClaimCalls) != 0 || len(fr.RunCalls) != 0 {
				t.Errorf("ClaimCalls=%v RunCalls=%d, want none", q.ClaimCalls, len(fr.RunCalls))
			}
			if len(fc.NativeDepsCalls) != 0 {
				t.Errorf("tracker blocker reads %v, want none", fc.NativeDepsCalls)
			}
		})
	}
}

// A leftover claim marker with a free lock is a dead launcher, not a live one.
func TestDrainMaxJobs_StaleClaimMarkerIsStillACandidate(t *testing.T) {
	c := lazyConfig()
	dir := tempLogDir(t)
	if err := os.WriteFile(claimMarkerPath(dir, "1"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, _, q, err := heldDrain(t, c, dir, false, "1", "2")
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}
	if len(q.ClaimCalls) != 1 || q.ClaimCalls[0] != "1" {
		t.Errorf("ClaimCalls=%v, want #1", q.ClaimCalls)
	}
	if strings.Contains(out, "passing over") {
		t.Errorf("stdout=%q, stale marker must not be passed over", out)
	}
}
