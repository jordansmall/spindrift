package waves

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/testutil"
)

// touchSetsOverlap delegates per-pair glob semantics to glob.Overlap, which
// internal/glob pins, so this only checks that one matching pair is enough.
func TestTouchSetsOverlap_LiteralPathHit(t *testing.T) {
	if !touchSetsOverlap([]string{"lib/env-schema.nix"}, []string{"README.md", "lib/env-schema.nix"}) {
		t.Error("expected overlap on lib/env-schema.nix")
	}
}

// declaredOnly builds entries from the tracker's TouchesOf alone, mirroring v1
// behavior, so a test can exercise overlapsInProgress without a PR-file fetch.
func declaredOnly(it forge.IssueTracker, issues []forge.Issue) []inProgressTouches {
	entries := make([]inProgressTouches, len(issues))
	for i, fi := range issues {
		touches, _ := forge.TouchesOf(it, fi.Number)
		entries[i] = inProgressTouches{number: fi.Number, touches: touches}
	}
	return entries
}

func TestOverlapsInProgress_CollidingTouches(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "10", Body: "## Touches\n- lib/env-schema.nix", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- lib/env-schema.nix", State: "OPEN", Labels: []string{"agent-in-progress"}})

	inProgress, err := fc.ListIssues(forge.InProgress)
	if err != nil {
		t.Fatalf("ListIssues: %v", err)
	}
	if v, _ := overlapsInProgress(fc, "10", declaredOnly(fc, inProgress)); v.Collider != "20" {
		t.Errorf("overlapsInProgress collider = %q, want \"20\"", v.Collider)
	}
}

func TestOverlapsInProgress_DisjointTouches(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "10", Body: "## Touches\n- lib/env-schema.nix", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- docs/reference.md", State: "OPEN", Labels: []string{"agent-in-progress"}})

	inProgress, _ := fc.ListIssues(forge.InProgress)
	if v, _ := overlapsInProgress(fc, "10", declaredOnly(fc, inProgress)); v.Collider != "" {
		t.Error("expected no hold: disjoint touch-sets")
	}
}

// A candidate with no ## Touches section must dispatch exactly as it did
// before the gate existed, so it is never held.
func TestOverlapsInProgress_NoDeclaredTouches(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "10", Body: "no touches section here", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- lib/env-schema.nix", State: "OPEN", Labels: []string{"agent-in-progress"}})

	inProgress, _ := fc.ListIssues(forge.InProgress)
	if v, _ := overlapsInProgress(fc, "10", declaredOnly(fc, inProgress)); v.Collider != "" {
		t.Error("expected no hold: candidate declared no touches")
	}
}

// A failed TouchesOf fetch for the candidate itself, unlike one for an
// in-progress entry, fails open as "no declared touches" and stays silent, so
// this also asserts that nothing is printed.
func TestOverlapsInProgress_CandidateTouchesOfErrorReturnsNoCollision(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "10", Body: "## Touches\n- lib/env-schema.nix", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- lib/env-schema.nix", State: "OPEN", Labels: []string{"agent-in-progress"}})
	fc.IssueErrByNum = map[string]error{"10": fmt.Errorf("boom")}

	inProgress, _ := fc.ListIssues(forge.InProgress)
	out := testutil.CaptureStdout(t, func() {
		if v, _ := overlapsInProgress(fc, "10", declaredOnly(fc, inProgress)); v.Collider != "" {
			t.Error("expected no hold: candidate TouchesOf fetch failed")
		}
	})
	if out != "" {
		t.Errorf("expected no diagnostic for a candidate-side TouchesOf error, got %q", out)
	}
}

// The v2 gate holds a candidate that collides with an in-progress issue's real
// PR-changed files, which is why #20 declares docs/reference.md and changes a
// different file.
func TestOverlapsInProgress_CollidesViaOpenPRChangedFiles(t *testing.T) {
	c := baseConfig()
	c.OverlapGate = "defer"
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake(dispatchLabels(c, ""))
	fc.SetIssue(forge.Issue{Number: "10", Body: "## Touches\n- internal/pkgx/foo.go", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- docs/reference.md", State: "OPEN", Labels: []string{"agent-in-progress"}})
	fc.SetPR("agent/issue-20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
	fc.SetPRFiles("https://github.com/owner/repo/pull/20", []string{"internal/pkgx/foo.go"})

	checkOverlap := waveOverlapCheck(c, fc, fc)
	collider, held := checkOverlap("10")
	if !held || collider != "20" {
		t.Errorf("checkOverlap(10) = (%q, %v), want (\"20\", true) via #20's open PR changed files", collider, held)
	}
}

// On CODE_FORGE=github the open PR's changed files are returned so a candidate
// can collide against files the issue never declared in ## Touches.
func TestPRTouchesOf_ReturnsOpenPRChangedFiles(t *testing.T) {
	fc := forge.NewFake()
	fc.SetPR("agent/issue-20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
	fc.SetPRFiles("https://github.com/owner/repo/pull/20", []string{"lib/env-schema.nix"})

	got, _ := prTouchesOf(fc, "agent/issue-", "20")
	if len(got) != 1 || got[0] != "lib/env-schema.nix" {
		t.Errorf("prTouchesOf = %v, want [lib/env-schema.nix]", got)
	}
}

// CODE_FORGE=git has no PR concept, so prTouchesOf must not attempt a PR-file
// lookup even when the fake holds one.
func TestPRTouchesOf_NonGithubForgeReturnsNil(t *testing.T) {
	fc := forge.NewFake()
	fc.SetPR("agent/issue-20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
	fc.SetPRFiles("https://github.com/owner/repo/pull/20", []string{"lib/env-schema.nix"})

	if got, _ := prTouchesOf(fc.AsPushOnly(), "agent/issue-", "20"); got != nil {
		t.Errorf("prTouchesOf on a non-github forge = %v, want nil", got)
	}
}

func TestPRTouchesOf_NoOpenPRReturnsNil(t *testing.T) {
	fc := forge.NewFake()

	if got, _ := prTouchesOf(fc, "agent/issue-", "20"); got != nil {
		t.Errorf("prTouchesOf with no open PR = %v, want nil", got)
	}
}

// A failed changed-files fetch returns the error with no files, so the gate
// falls back to the issue's declared touches.
func TestPRTouchesOf_ListPRFilesErrorReturnsNil(t *testing.T) {
	fc := forge.NewFake()
	fc.SetPR("agent/issue-20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
	fc.PRFilesErr = fmt.Errorf("boom")

	got, err := prTouchesOf(fc, "agent/issue-", "20")
	if got != nil || err == nil {
		t.Errorf("prTouchesOf on ListPRFiles error = (%v, %v), want (nil, the error)", got, err)
	}
}

// A failed TouchesOf fetch for an in-progress issue prints a diagnostic rather
// than being discarded silently, and the entry still collides through its open
// PR's changed files as if its declared touches were empty.
func TestWaveOverlapCheck_TouchesOfErrorFallsBackToPRFilesOnly(t *testing.T) {
	c := baseConfig()
	c.OverlapGate = "defer"
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake(dispatchLabels(c, ""))
	fc.SetIssue(forge.Issue{Number: "10", Body: "## Touches\n- internal/pkgx/foo.go", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- docs/reference.md", State: "OPEN", Labels: []string{"agent-in-progress"}})
	fc.IssueErrByNum = map[string]error{"20": fmt.Errorf("boom")}
	fc.SetPR("agent/issue-20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
	fc.SetPRFiles("https://github.com/owner/repo/pull/20", []string{"internal/pkgx/foo.go"})

	out := testutil.CaptureStdout(t, func() {
		checkOverlap := waveOverlapCheck(c, fc, fc)
		collider, held := checkOverlap("10")
		if !held || collider != "20" {
			t.Errorf("checkOverlap(10) = (%q, %v), want (\"20\", true) via #20's open PR changed files", collider, held)
		}
	})
	if !strings.Contains(out, "20") {
		t.Errorf("expected a diagnostic naming issue #20's failed TouchesOf fetch, got %q", out)
	}
}

// When TouchesOf fails for an in-progress issue that has no open PR, there is
// nothing to fall back to, so the diagnostic must not claim a PR-files
// fallback.
func TestWaveOverlapCheck_TouchesOfErrorNoOpenPRDoesNotClaimFallback(t *testing.T) {
	c := baseConfig()
	c.OverlapGate = "defer"
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake(dispatchLabels(c, ""))
	fc.SetIssue(forge.Issue{Number: "10", Body: "## Touches\n- internal/pkgx/foo.go", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- docs/reference.md", State: "OPEN", Labels: []string{"agent-in-progress"}})
	fc.IssueErrByNum = map[string]error{"20": fmt.Errorf("boom")}
	// Issue #20 deliberately gets no fc.SetPR call, so it has no open PR.

	out := testutil.CaptureStdout(t, func() {
		waveOverlapCheck(c, fc, fc)
	})
	if strings.Contains(out, "falling back to its open PR's changed files") {
		t.Errorf("diagnostic falsely claims a PR-files fallback with no open PR: %q", out)
	}
	if !strings.Contains(out, "no PR-changed-files available to fall back to") {
		t.Errorf("expected a diagnostic naming the no-fallback case, got %q", out)
	}
}

func TestPRTouchesOf_NamesBranchFromPrefix(t *testing.T) {
	fc := forge.NewFake()
	fc.SetPR("custom/20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
	fc.SetPRFiles("https://github.com/owner/repo/pull/20", []string{"lib/env-schema.nix"})

	if got, _ := prTouchesOf(fc, "custom/", "20"); len(got) != 1 {
		t.Errorf("prTouchesOf = %v, want the PR's changed files", got)
	}
}

func overlapFixture() (*forge.Fake, Config) {
	c := baseConfig()
	c.OverlapGate = "defer"
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake(dispatchLabels(c, ""))
	fc.SetIssue(forge.Issue{Number: "10", Body: "## Touches\n- lib/env-schema.nix", Labels: []string{"ready-for-agent"}})
	fc.SetIssue(forge.Issue{Number: "20", Body: "## Touches\n- lib/env-schema.nix", State: "OPEN", Labels: []string{"agent-in-progress"}})
	return fc, c
}

func TestOverlapSnapshotCheck_ReturnsCollider(t *testing.T) {
	fc, c := overlapFixture()
	out := testutil.CaptureStdout(t, func() {
		s, err := NewOverlapSnapshot(c, fc, fc)
		if err != nil {
			t.Fatalf("NewOverlapSnapshot: %v", err)
		}
		v, err := s.Check("10")
		if err != nil || v.Collider != "20" || v.Err != nil {
			t.Errorf("Check(10) = (%+v, %v), want collider 20", v, err)
		}
	})
	if out != "" {
		t.Errorf("snapshot and check printed %q, want nothing", out)
	}
}

func TestOverlapSnapshotCheck_Clear(t *testing.T) {
	fc, c := overlapFixture()
	fc.SetIssue(forge.Issue{Number: "30", Body: "## Touches\n- docs/reference.md", Labels: []string{"ready-for-agent"}})
	s, err := NewOverlapSnapshot(c, fc, fc)
	if err != nil {
		t.Fatalf("NewOverlapSnapshot: %v", err)
	}
	if v, err := s.Check("30"); err != nil || v != (OverlapVerdict{}) {
		t.Errorf("Check(30) = (%+v, %v), want clear", v, err)
	}
}

func TestOverlapSnapshotCheck_CandidateTouchesOfErrorCarriesErr(t *testing.T) {
	fc, c := overlapFixture()
	s, err := NewOverlapSnapshot(c, fc, fc)
	if err != nil {
		t.Fatalf("NewOverlapSnapshot: %v", err)
	}
	boom := fmt.Errorf("boom")
	fc.IssueErrByNum = map[string]error{"10": boom}
	v, err := s.Check("10")
	if err != nil || v.Collider != "" || v.Err != boom {
		t.Errorf("Check(10) = (%+v, %v), want Err boom and no collider", v, err)
	}
}

func TestOverlapSnapshotCheck_ListIssuesErrorCarriesErr(t *testing.T) {
	fc, c := overlapFixture()
	boom := fmt.Errorf("boom")
	fc.ListIssuesErr = boom
	s, err := NewOverlapSnapshot(c, fc, fc)
	if err != nil {
		t.Fatalf("NewOverlapSnapshot: %v", err)
	}
	v, err := s.Check("10")
	if err != nil || v.Collider != "" || v.Err != boom {
		t.Errorf("Check(10) = (%+v, %v), want Err boom and no collider", v, err)
	}
}

func TestOverlapSnapshotCheck_InProgressReadFailureCarriesErrOnClear(t *testing.T) {
	boom := fmt.Errorf("boom")
	t.Run("PR files", func(t *testing.T) {
		fc, c := overlapFixture()
		fc.SetIssue(forge.Issue{Number: "30", Body: "## Touches\n- docs/reference.md", Labels: []string{"ready-for-agent"}})
		fc.SetPR("agent/issue-20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
		fc.PRFilesErr = boom
		s, err := NewOverlapSnapshot(c, fc, fc)
		if err != nil {
			t.Fatalf("NewOverlapSnapshot: %v", err)
		}
		v, err := s.Check("30")
		if err != nil || v.Collider != "" || !errors.Is(v.Err, boom) {
			t.Errorf("Check(30) = (%+v, %v), want a clear verdict carrying boom", v, err)
		}
	})
	t.Run("declared touches", func(t *testing.T) {
		fc, c := overlapFixture()
		fc.SetIssue(forge.Issue{Number: "30", Body: "## Touches\n- docs/reference.md", Labels: []string{"ready-for-agent"}})
		fc.IssueErrByNum = map[string]error{"20": boom}
		s, err := NewOverlapSnapshot(c, fc, fc)
		if err != nil {
			t.Fatalf("NewOverlapSnapshot: %v", err)
		}
		v, err := s.Check("30")
		if err != nil || v.Collider != "" || !errors.Is(v.Err, boom) {
			t.Errorf("Check(30) = (%+v, %v), want a clear verdict carrying boom", v, err)
		}
	})
}

func TestOverlapSnapshotCheck_DisabledGateReadsNothing(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"gate off":        func(c *Config) { c.OverlapGate = "" },
		"ignore blockers": func(c *Config) { c.IgnoreBlockers = true },
	} {
		t.Run(name, func(t *testing.T) {
			fc, cfg := overlapFixture()
			mutate(&cfg)
			fc.ListIssuesErr = fmt.Errorf("must not be read")
			fc.IssueErr = fmt.Errorf("must not be read")
			s, err := NewOverlapSnapshot(cfg, fc, fc)
			if err != nil {
				t.Fatalf("NewOverlapSnapshot: %v", err)
			}
			if v, err := s.Check("10"); err != nil || v != (OverlapVerdict{}) {
				t.Errorf("Check(10) = (%+v, %v), want clear", v, err)
			}
		})
	}
}

func TestOverlapSnapshot_RateLimitSurfacesAsError(t *testing.T) {
	t.Run("candidate TouchesOf", func(t *testing.T) {
		fc, c := overlapFixture()
		s, err := NewOverlapSnapshot(c, fc, fc)
		if err != nil {
			t.Fatalf("NewOverlapSnapshot: %v", err)
		}
		fc.IssueErrByNum = map[string]error{"10": &forge.RateLimitError{}}
		v, err := s.Check("10")
		if !errors.Is(err, forge.ErrRateLimit) || v.Collider != "" || !errors.Is(v.Err, forge.ErrRateLimit) {
			t.Errorf("Check(10) = (%+v, %v), want a rate-limit error and no collider", v, err)
		}
	})
	t.Run("ListIssues", func(t *testing.T) {
		fc, c := overlapFixture()
		fc.ListIssuesErr = &forge.RateLimitError{}
		s, err := NewOverlapSnapshot(c, fc, fc)
		if !errors.Is(err, forge.ErrRateLimit) {
			t.Errorf("NewOverlapSnapshot err = %v, want ErrRateLimit", err)
		}
		if v, _ := s.Check("10"); v.Collider != "" || !errors.Is(v.Err, forge.ErrRateLimit) {
			t.Errorf("Check(10) = %+v, want no collider and the rate-limit Err", v)
		}
	})
	t.Run("in-progress TouchesOf", func(t *testing.T) {
		fc, c := overlapFixture()
		fc.IssueErrByNum = map[string]error{"20": &forge.RateLimitError{}}
		s, err := NewOverlapSnapshot(c, fc, fc)
		if !errors.Is(err, forge.ErrRateLimit) {
			t.Errorf("NewOverlapSnapshot err = %v, want ErrRateLimit", err)
		}
		if len(s.Notes) != 1 {
			t.Errorf("Notes = %q, want the failed-touches note still recorded", s.Notes)
		}
	})
	t.Run("PR files", func(t *testing.T) {
		fc, c := overlapFixture()
		fc.SetPR("agent/issue-20", forge.PR{URL: "https://github.com/owner/repo/pull/20"})
		fc.PRFilesErr = &forge.RateLimitError{}
		if _, err := NewOverlapSnapshot(c, fc, fc); !errors.Is(err, forge.ErrRateLimit) {
			t.Errorf("NewOverlapSnapshot err = %v, want ErrRateLimit", err)
		}
	})
}
