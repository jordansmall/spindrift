package waves

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/testutil"
)

// lazyDrain builds the Input NewDrainInput would hand a capped drain and runs
// drainMaxJobs on it, so the tests exercise the real lazy wiring.
func lazyDrain(t *testing.T, c Config, fc *forge.Fake, fr *runner.Fake, origin Origin, issues []Issue) (out, dir string, runErr error) {
	t.Helper()
	in, err := NewDrainInput(c, fc, origin, issues)
	if err != nil {
		t.Fatalf("NewDrainInput: %v", err)
	}
	if !in.Lazy {
		t.Fatalf("NewDrainInput(MaxJobs=%d, origin=%v) is not Lazy", c.MaxJobs, origin)
	}
	dir = tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := newSettle(fc, fc)
	claimer := NewLabelClaimer(fc, "agent-trigger", testInProgressLabel)
	out = testutil.CaptureStdout(t, func() {
		runErr = drainMaxJobs(c, fc, fc, dir, f, s, in.Issues, in.Edges, in.Sources, in.Failed, in.Origin, in.Lazy, claimer, nil)
	})
	return out, dir, runErr
}

func lazyConfig() Config {
	c := baseConfig()
	c.MaxParallel = 1
	c.MaxJobs = 1
	return c
}

func numberedIssues(nums ...string) []Issue {
	issues := make([]Issue, len(nums))
	for i, n := range nums {
		issues[i] = Issue{Number: n, Title: "issue " + n}
	}
	return issues
}

// The point of #8012: a capped drain pays for the candidates it walks, not the
// whole queue.
func TestLazyDrain_ReadsOnlyUntilFirstUnblockedCandidate(t *testing.T) {
	c := lazyConfig()
	fc := forge.NewFake(dispatchLabels(c, "agent-trigger"))
	for _, n := range []string{"1", "2", "3", "4", "5"} {
		fc.SetIssue(forge.Issue{Number: n, Labels: []string{"agent-trigger"}})
	}
	fc.SetIssue(forge.Issue{Number: "10", State: "OPEN"})
	fc.NativeDeps = map[string][]string{"1": {"10"}, "2": {"10"}}
	fr := runner.NewFake()

	out, _, err := lazyDrain(t, c, fc, fr, OriginDiscovered, numberedIssues("1", "2", "3", "4", "5"))
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}

	if got := len(fc.NativeDepsCalls); got != 3 {
		t.Errorf("NativeDepsOf calls = %v, want 3 (candidates 1, 2, 3 only)", fc.NativeDepsCalls)
	}
	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "3" {
		t.Fatalf("RunCalls = %v, want exactly issue 3", fr.RunCalls)
	}
	if !strings.Contains(out, "4 issue(s) remain for a later invocation") {
		t.Errorf("output must count every unselected candidate, read or not; got:\n%s", out)
	}
}

func TestLazyDrain_DepsOfFailureHoldsCandidateAndWalkContinues(t *testing.T) {
	c := lazyConfig()
	fc := forge.NewFake(dispatchLabels(c, "agent-trigger"))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{"agent-trigger"}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{"agent-trigger"}})
	// The native read fails and so does the body fallback, so DepsOf errors.
	fc.NativeDepsErr = map[string]error{"1": errors.New("graphql down")}
	fc.IssueErrByNum = map[string]error{"1": errors.New("issue read down")}
	fr := runner.NewFake()

	out, _, err := lazyDrain(t, c, fc, fr, OriginDiscovered, numberedIssues("1", "2"))
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}

	if !strings.Contains(out, "#1 blocker check failed; will retry") {
		t.Errorf("output must hold #1 for retry; got:\n%s", out)
	}
	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "2" {
		t.Fatalf("RunCalls = %v, want exactly issue 2", fr.RunCalls)
	}
}

func TestLazyDrain_IgnoreBlockersStillReadsEachWalkedCandidate(t *testing.T) {
	c := lazyConfig()
	c.IgnoreBlockers = true
	fc := forge.NewFake(dispatchLabels(c, "agent-trigger"))
	for _, n := range []string{"1", "2", "3"} {
		fc.SetIssue(forge.Issue{Number: n, Labels: []string{"agent-trigger"}})
	}
	fc.SetIssue(forge.Issue{Number: "10", State: "OPEN"})
	fc.NativeDeps = map[string][]string{"1": {"10"}}
	fr := runner.NewFake()

	if _, _, err := lazyDrain(t, c, fc, fr, OriginDiscovered, numberedIssues("1", "2", "3")); err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}

	if len(fc.NativeDepsCalls) != 1 || fc.NativeDepsCalls[0] != "1" {
		t.Errorf("NativeDepsOf calls = %v, want exactly [1]", fc.NativeDepsCalls)
	}
	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "1" {
		t.Errorf("RunCalls = %v, want issue 1 dispatched despite its blocker", fr.RunCalls)
	}
}

func TestLazyDrain_IgnoreBlockersCycleAbortsBeforeLaunch(t *testing.T) {
	c := lazyConfig()
	c.IgnoreBlockers = true
	c.MaxJobs = 2
	fc := forge.NewFake(dispatchLabels(c, "agent-trigger"))
	fc.SetIssue(forge.Issue{Number: "1", State: "OPEN", Labels: []string{"agent-trigger"}})
	fc.SetIssue(forge.Issue{Number: "2", State: "OPEN", Labels: []string{"agent-trigger"}})
	fc.NativeDeps = map[string][]string{"1": {"2"}, "2": {"1"}}
	fr := runner.NewFake()

	_, _, err := lazyDrain(t, c, fc, fr, OriginDiscovered, numberedIssues("1", "2"))
	if err == nil || !strings.Contains(err.Error(), "dependency cycle detected") {
		t.Fatalf("drainMaxJobs error = %v, want a dependency cycle error", err)
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls = %v, want none after a cycle", fr.RunCalls)
	}
}

func TestLazyDrain_CycleAmongReadCandidatesAbortsBeforeLaunch(t *testing.T) {
	c := lazyConfig()
	fc := forge.NewFake(dispatchLabels(c, "agent-trigger"))
	fc.SetIssue(forge.Issue{Number: "1", State: "OPEN", Labels: []string{"agent-trigger"}})
	fc.SetIssue(forge.Issue{Number: "2", State: "OPEN", Labels: []string{"agent-trigger"}})
	fc.NativeDeps = map[string][]string{"1": {"2"}, "2": {"1"}}
	fr := runner.NewFake()

	_, _, err := lazyDrain(t, c, fc, fr, OriginDiscovered, numberedIssues("1", "2"))
	if err == nil || !strings.Contains(err.Error(), "dependency cycle detected") {
		t.Fatalf("drainMaxJobs error = %v, want a dependency cycle error", err)
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls = %v, want none after a cycle", fr.RunCalls)
	}
}

func TestLazyDrain_ClaimedBlockedWritesBlockedMarker(t *testing.T) {
	c := lazyConfig()
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{testInProgressLabel}})
	fc.SetIssue(forge.Issue{Number: "3", State: "OPEN"})
	fc.NativeDeps = map[string][]string{"1": {"3"}}
	fr := runner.NewFake()

	_, dir, err := lazyDrain(t, c, fc, fr, OriginClaimed, numberedIssues("1"))
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}

	b, err := os.ReadFile(filepath.Join(dir, ".spindrift", "logs", blockedMarker))
	if err != nil {
		t.Fatalf("reading blocked marker: %v", err)
	}
	const want = "it is blocked by #3 (native), not yet `agent-complete` or closed. Re-trigger once the blocker is resolved."
	if string(b) != want {
		t.Errorf("blocked marker = %q, want %q", b, want)
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls = %v, want none", fr.RunCalls)
	}
}

func TestLazyDrain_ClaimedDepsOfFailedWritesTransientMarker(t *testing.T) {
	c := lazyConfig()
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{testInProgressLabel}})
	fc.NativeDepsErr = map[string]error{"1": errors.New("graphql down")}
	fc.IssueErrByNum = map[string]error{"1": errors.New("issue read down")}
	fr := runner.NewFake()

	_, dir, err := lazyDrain(t, c, fc, fr, OriginClaimed, numberedIssues("1"))
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}

	b, err := os.ReadFile(filepath.Join(dir, ".spindrift", "logs", blockedMarker))
	if err != nil {
		t.Fatalf("reading blocked marker: %v", err)
	}
	const want = "the blocker check failed transiently. Re-trigger to run it again."
	if string(b) != want {
		t.Errorf("blocked marker = %q, want %q", b, want)
	}
}

func TestLazyDrain_TouchOverlapDefersCandidateAndWalkContinues(t *testing.T) {
	c := lazyConfig()
	c.OverlapGate = "defer"
	fc := forge.NewFake(dispatchLabels(c, "agent-trigger"))
	fc.SetIssue(forge.Issue{Number: "1", Body: "## Touches\n- lib/env-schema.nix", Labels: []string{"agent-trigger"}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{"agent-trigger"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- lib/env-schema.nix", State: "OPEN", Labels: []string{testInProgressLabel}})
	fr := runner.NewFake()

	out, _, err := lazyDrain(t, c, fc, fr, OriginDiscovered, numberedIssues("1", "2"))
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}

	if !strings.Contains(out, "#1 touches overlap in-progress #20; deferring") {
		t.Errorf("output must defer #1 on the overlap; got:\n%s", out)
	}
	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "2" {
		t.Fatalf("RunCalls = %v, want exactly issue 2", fr.RunCalls)
	}
	if got := fc.NativeDepsCalls; len(got) != 2 {
		t.Errorf("NativeDepsOf calls = %v, want 2 (candidates 1 and 2)", got)
	}
}

func TestLazyDrain_ClaimedOverlapWritesBlockedMarker(t *testing.T) {
	c := lazyConfig()
	c.OverlapGate = "defer"
	fc := claimedOverlapFixture(c)
	fr := runner.NewFake()

	_, dir, err := lazyDrain(t, c, fc, fr, OriginClaimed, numberedIssues("10"))
	if err != nil {
		t.Fatalf("drainMaxJobs: %v", err)
	}

	if len(fr.RunCalls) != 0 {
		t.Fatalf("RunCalls = %v, want none (overlap must defer the claimed issue)", fr.RunCalls)
	}
	b, err := os.ReadFile(filepath.Join(dir, ".spindrift", "logs", blockedMarker))
	if err != nil {
		t.Fatalf("blocked marker not written: %v", err)
	}
	if string(b) != overlapMarker20 {
		t.Errorf("marker = %q, want %q", b, overlapMarker20)
	}
}

func TestNewDrainInput(t *testing.T) {
	issues := numberedIssues("1", "2", "3")
	newFake := func() *forge.Fake {
		fc := forge.NewFake()
		for _, iss := range issues {
			fc.SetIssue(forge.Issue{Number: iss.Number})
		}
		fc.NativeDeps = map[string][]string{"1": {"2"}}
		return fc
	}
	cases := []struct {
		name      string
		maxJobs   int
		origin    Origin
		wantLazy  bool
		wantReads int
	}{
		{"uncapped is eager", 0, OriginDiscovered, false, 3},
		{"selective is eager even when capped", 2, OriginSelective, false, 3},
		{"capped discovered is lazy", 2, OriginDiscovered, true, 0},
		{"capped claimed is lazy", 1, OriginClaimed, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := newFake()
			in, err := NewDrainInput(Config{MaxJobs: tc.maxJobs}, fc, tc.origin, issues)
			if err != nil {
				t.Fatalf("NewDrainInput: %v", err)
			}
			if in.Lazy != tc.wantLazy {
				t.Errorf("Lazy = %v, want %v", in.Lazy, tc.wantLazy)
			}
			if got := len(fc.NativeDepsCalls); got != tc.wantReads {
				t.Errorf("NativeDepsOf calls = %d, want %d", got, tc.wantReads)
			}
			if in.Origin != tc.origin || len(in.Issues) != len(issues) {
				t.Errorf("Input = %+v, want origin %v and %d issues", in, tc.origin, len(issues))
			}
			if in.Edges == nil || in.Sources == nil || in.Failed == nil {
				t.Errorf("Edges/Sources/Failed must be non-nil: %+v", in.Batch)
			}
			if !tc.wantLazy && len(in.Edges["1"]) != 1 {
				t.Errorf("eager Edges[1] = %v, want [2]", in.Edges["1"])
			}
		})
	}
}
