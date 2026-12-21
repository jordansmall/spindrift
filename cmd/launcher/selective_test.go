package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/waves"
)

// errBoom is a scripted error for tests that simulate a failing forge call.
var errBoom = errors.New("boom")

func TestSelectiveListDispatch_AllLabeledNoPrompt(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "first", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "second", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "18", Title: "third", Labels: []string{c.Label}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"12", "15", "18"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}

	if len(fr.RunCalls) != 3 {
		t.Errorf("RunCalls: got %d, want 3", len(fr.RunCalls))
	}
	if strings.Contains(stdout.String(), "[y/N]") {
		t.Errorf("unexpected confirmation prompt in output: %s", stdout.String())
	}
}

func TestSelectiveListDispatch_UnlabeledWarnsAndPrompts(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "labeled", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "unlabeled", Labels: []string{}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdin := strings.NewReader("y\n")
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"12", "15"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}

	out := stdout.String()
	if !strings.Contains(out, "⚠") || !strings.Contains(out, "15") {
		t.Errorf("expected warning for #15, got: %s", out)
	}
	if !strings.Contains(out, "[y/N]") {
		t.Errorf("expected confirmation prompt, got: %s", out)
	}
	if len(fr.RunCalls) != 2 {
		t.Errorf("RunCalls: got %d, want 2 (both dispatched after confirmation)", len(fr.RunCalls))
	}
}

func TestSelectiveListDispatch_UnlabeledAbortOnN(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "15", Title: "unlabeled", Labels: []string{}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdin := strings.NewReader("n\n")
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"15"}, false, true, stdin, stdout)
	if err == nil {
		t.Fatal("expected error on abort, got nil")
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0 (no dispatch after abort)", len(fr.RunCalls))
	}
}

func TestSelectiveListDispatch_YesFlagSkipsPrompt(t *testing.T) {
	// --yes must dispatch with or without a terminal.
	for _, interactive := range []bool{true, false} {
		t.Run(fmt.Sprintf("interactive=%v", interactive), func(t *testing.T) {
			c := baseConfig()
			c.Label = "ready-for-agent"
			c.MaxParallel = 4

			fc := forge.NewFake(dispatchLabels(c))
			fc.SetIssue(forge.Issue{Number: "15", Title: "unlabeled", Labels: []string{}})

			fr := runner.NewFake()
			dir := tempLogDir(t)
			f := testFactory(t, dir, fr)
			s := testNewSettle(c, fc, testWired(fc), fc)

			stdin := &bytes.Buffer{} // No input, so the test would hang if the prompt fired.
			stdout := &bytes.Buffer{}

			err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"15"}, true, interactive, stdin, stdout)
			if err != nil {
				t.Fatalf("selectiveListDispatch with --yes: %v", err)
			}
			if len(fr.RunCalls) != 1 {
				t.Errorf("RunCalls: got %d, want 1", len(fr.RunCalls))
			}
		})
	}
}

func TestSelectiveListDispatch_NonInteractiveAbort(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "15", Title: "unlabeled", Labels: []string{}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	// A piped "y" must not confirm when stdin is not a terminal.
	stdin := strings.NewReader("y\n")
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"15"}, false, false, stdin, stdout)
	if err == nil {
		t.Fatal("expected non-interactive abort error, got nil")
	}
	const want = "aborted: unlabeled issue(s) not confirmed (stdin is not a terminal; pass --yes to dispatch them)"
	if err.Error() != want {
		t.Errorf("abort error = %q, want %q", err, want)
	}
	if !errors.Is(err, errUnlabeledNotConfirmed) {
		t.Errorf("err = %v, want errUnlabeledNotConfirmed", err)
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0", len(fr.RunCalls))
	}
	if stdin.Len() != 2 {
		t.Errorf("stdin was read in non-interactive mode: %d bytes left, want 2", stdin.Len())
	}
	if strings.Contains(stdout.String(), "[y/N]") {
		t.Errorf("unexpected prompt in non-interactive mode: %s", stdout.String())
	}
}

func TestSelectiveListDispatch_InteractiveEOFAborts(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "15", Title: "unlabeled", Labels: []string{}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"15"}, false, true, &bytes.Buffer{}, stdout)
	if err == nil {
		t.Fatal("expected abort on EOF, got nil")
	}
	if !strings.Contains(stdout.String(), "[y/N]") {
		t.Errorf("expected confirmation prompt before EOF abort, got: %s", stdout.String())
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0", len(fr.RunCalls))
	}
}

func TestSelectiveListDispatch_BlockerOrderedAhead(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	// A closed #99 is one whose PR merged and auto-closed it, so it counts as done.
	fc.SetIssue(forge.Issue{Number: "99", Title: "blocker", State: "CLOSED", Labels: []string{c.Label}})
	// #99 is in the list and closed, so #15's edge is satisfied.
	fc.SetIssue(forge.Issue{Number: "15", Title: "dependent", Labels: []string{c.Label},
		Body: "## Blocked by\n- #99\n"})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)
	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"15", "99"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}

	if len(fr.RunCalls) != 2 {
		t.Errorf("RunCalls: got %d, want 2 (in-list blocker must not cause eviction)", len(fr.RunCalls))
	}
}

// Regression test for #524: `dispatch 12 15`, where #15 is blocked by in-list,
// unmerged #12, dispatches #12 only and never claims #15. The remaining-list
// output is covered in the waves package, since drainMaxJobs writes it to
// stdout directly rather than through the injected io.Writer.
func TestSelectiveListDispatch_InListUnmergedBlocker_DispatchesOnlyBlocker(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "blocker", State: "OPEN", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "dependent", Labels: []string{c.Label},
		Body: "## Blocked by\n- #12\n"})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)
	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"12", "15"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}

	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "12" {
		t.Fatalf("RunCalls: got %v, want exactly issue 12 (dependent must wait for a fresh invocation)", fr.RunCalls)
	}

	iss15, err := fc.Issue("15")
	if err != nil {
		t.Fatalf("Issue(15): %v", err)
	}
	if containsLabel(iss15.Labels, c.InProgressLabel) {
		t.Errorf("issue 15 must not be claimed while its blocker is unmet; labels=%v", iss15.Labels)
	}
}

func TestSelectiveListDispatch_UnmetExternalEviction(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "15", Title: "dependent", Labels: []string{c.Label},
		Body: "## Blocked by\n- #99\n"})
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Labels: []string{}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)
	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"15"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}

	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0 (evicted issue must not be dispatched)", len(fr.RunCalls))
	}
	if !strings.Contains(stdout.String(), "#99 (body)") {
		t.Errorf("output should mention unmet blocker #99, body-sourced end to end, got: %s", stdout.String())
	}
}

func TestPreviewIssues_WithList_ShowsAnnotations(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.RepoSlug = "owner/repo"

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "99", Title: "blocker issue", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "dependent", Labels: []string{c.Label},
		Body: "## Blocked by\n- #99\n"})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, []string{"15", "99"}, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "#15") {
		t.Errorf("output missing #15; got:\n%s", out)
	}
	if !strings.Contains(out, "#99") {
		t.Errorf("output missing #99; got:\n%s", out)
	}
	if !strings.Contains(out, "blocked by #99") {
		t.Errorf("output missing blocker annotation for #15; got:\n%s", out)
	}
}

// Regression test for #1420 at the second call site: previewSelectiveList must
// also thread result.Failed into waves.Input so a DepsOf failure renders
// distinctly rather than as a zero-blocker line.
func TestPreviewIssues_WithList_DepsOfCheckFailure_AnnotatesDistinctly(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.RepoSlug = "owner/repo"

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "deps-of-failed", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "clean", Labels: []string{c.Label}})

	it := failDepsOf{Fake: fc, num: "12"}

	var buf bytes.Buffer
	if err := previewIssues(c, it, it, capsFor(it, it), &buf, []string{"12", "15"}, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "#12  deps-of-failed  (blocker check failed; will retry)") {
		t.Errorf("output missing distinct DepsOf-failure annotation for #12; got:\n%s", out)
	}
	if !strings.Contains(out, "#15  clean\n") {
		t.Errorf("output missing plain line for unaffected #15; got:\n%s", out)
	}
}

func TestPreviewIssues_WithList_ShowsEviction(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.RepoSlug = "owner/repo"

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "15", Title: "dependent", Labels: []string{c.Label},
		Body: "## Blocked by\n- #200\n"})
	fc.SetIssue(forge.Issue{Number: "200", State: "OPEN", Labels: []string{}})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, []string{"15"}, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "200") {
		t.Errorf("output missing unmet blocker #200 in eviction notice; got:\n%s", out)
	}
}

func TestPreviewIssues_WithList_ShowsUnlabeledWarning(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.RepoSlug = "owner/repo"

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "15", Title: "unlabeled", Labels: []string{}})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, []string{"15"}, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "⚠") || !strings.Contains(out, "15") {
		t.Errorf("output missing unlabeled warning for #15; got:\n%s", out)
	}
	if strings.Contains(out, "[y/N]") {
		t.Errorf("preview must not prompt; got:\n%s", out)
	}
	if len(fc.TransitionStateCalls) != 0 {
		t.Errorf("previewIssues made TransitionState calls; want 0")
	}
}

func TestPreviewIssues_WithList_NoMutatingCalls(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.RepoSlug = "owner/repo"

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "first", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "second", Labels: []string{c.Label}})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, []string{"12", "15"}, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	if len(fc.TransitionStateCalls) != 0 {
		t.Errorf("previewIssues made %d TransitionState calls; want 0", len(fc.TransitionStateCalls))
	}
	if len(fc.CommentCalls) != 0 {
		t.Errorf("previewIssues made %d Comment calls; want 0", len(fc.CommentCalls))
	}
}

func TestEvictUnmetBlockers_EvictsExternalUnmet(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "15", Title: "needs 99", Labels: []string{}})
	// #99 is open and absent from the issues list below, so #15's edge stays unmet.
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Labels: []string{}})

	issues := []issue{{number: "15", title: "needs 99"}}
	edges := map[string][]string{"15": {"99"}}

	kept, notices := evictUnmetBlockers(fc, capsFor(fc, fc), "agent/issue-", waves.Readiness{Edges: edges}, issues)

	if len(kept) != 0 {
		t.Errorf("kept = %v, want empty (issue should be evicted)", kept)
	}
	if len(notices) != 1 {
		t.Fatalf("notices = %v, want 1 notice", notices)
	}
	if !strings.Contains(notices[0], "15") || !strings.Contains(notices[0], "99") {
		t.Errorf("notice should mention #15 and #99, got: %s", notices[0])
	}
}

// The eviction notice must name where the blocker ref came from (a native
// relationship or body text), mirroring preview's annotation, so an operator can
// tell a stale body section apart from native links using the notice alone.
func TestEvictUnmetBlockers_NoticeAnnotatesSource(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "15", Title: "needs 99", Labels: []string{}})
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Labels: []string{}})

	issues := []issue{{number: "15", title: "needs 99"}}
	edges := map[string][]string{"15": {"99"}}
	sources := waves.Sources{"15": {"99": forge.DepSourceNative}}

	_, notices := evictUnmetBlockers(fc, capsFor(fc, fc), "agent/issue-", waves.Readiness{Edges: edges, Sources: sources}, issues)

	if len(notices) != 1 {
		t.Fatalf("notices = %v, want 1 notice", notices)
	}
	if !strings.Contains(notices[0], "#99 (native)") {
		t.Errorf("notice missing native source annotation, got: %s", notices[0])
	}
}

func TestEvictUnmetBlockers_KeepsInListBlocker(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "10", Title: "blocker", Labels: []string{}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "depends on 10", Labels: []string{}})

	issues := []issue{
		{number: "10", title: "blocker"},
		{number: "15", title: "depends on 10"},
	}
	edges := map[string][]string{"15": {"10"}}

	kept, notices := evictUnmetBlockers(fc, capsFor(fc, fc), "agent/issue-", waves.Readiness{Edges: edges}, issues)

	if len(kept) != 2 {
		t.Errorf("kept = %v, want 2 issues (both should survive)", kept)
	}
	if len(notices) != 0 {
		t.Errorf("notices = %v, want none", notices)
	}
}

func TestEvictUnmetBlockers_KeepsMergedBlocker(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "15", Title: "needs 99", Labels: []string{}})
	// A closed #99 means it merged, so the edge holds even though it is not in the list.
	fc.SetIssue(forge.Issue{Number: "99", State: "CLOSED", Labels: []string{}})

	issues := []issue{{number: "15", title: "needs 99"}}
	edges := map[string][]string{"15": {"99"}}

	kept, notices := evictUnmetBlockers(fc, capsFor(fc, fc), "agent/issue-", waves.Readiness{Edges: edges}, issues)

	if len(kept) != 1 {
		t.Errorf("kept = %v, want [#15] (closed blocker satisfies edge)", kept)
	}
	if len(notices) != 0 {
		t.Errorf("notices = %v, want none", notices)
	}
}

// Regression test for #2130 over the real seed-branch wiring: under
// CODE_FORGE=local, evictUnmetBlockers resolves the dependent's own seed scope
// live via localloop.SeedScopeResolver, so an external blocker whose landing
// reached the dependent's integration/<parent> seed branch satisfies the edge.
func TestEvictUnmetBlockers_LocalForge_SameParentBlockerLandingReleases(t *testing.T) {
	fc := forge.NewFake()
	landing := "integration/999@shaXYZ"
	// #15 and the blocker share the parent whose seed branch the landing reached.
	fc.SetIssue(forge.Issue{Number: "15", Title: "needs 99", Parent: "shared-parent"})
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "shared-parent", true, nil)
	cf := fc.AsLocal()

	issues := []issue{{number: "15", title: "needs 99"}}
	edges := map[string][]string{"15": {"99"}}

	kept, notices := evictUnmetBlockers(fc, capsFor(fc, cf), "agent/issue-", waves.Readiness{Edges: edges}, issues)

	if len(kept) != 1 {
		t.Errorf("kept = %v, want [#15] (blocker's landing reached the dependent's own seed branch)", kept)
	}
	if len(notices) != 0 {
		t.Errorf("notices = %v, want none", notices)
	}
}

// The mirror of the test above: the blocker's landing reached a different
// parent's seed branch than the dependent's own, so the real wiring must still
// evict. The dependent's own containment check gates it, not any parent's.
func TestEvictUnmetBlockers_LocalForge_CrossParentBlockerLandingHolds(t *testing.T) {
	fc := forge.NewFake()
	landing := "integration/999@shaXYZ"
	fc.SetIssue(forge.Issue{Number: "15", Title: "needs 99", Parent: "dependents-own-parent"})
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "some-other-parent", true, nil)
	fc.SetLandingContained(landing, "dependents-own-parent", false, nil)
	cf := fc.AsLocal()

	issues := []issue{{number: "15", title: "needs 99"}}
	edges := map[string][]string{"15": {"99"}}

	kept, notices := evictUnmetBlockers(fc, capsFor(fc, cf), "agent/issue-", waves.Readiness{Edges: edges}, issues)

	if len(kept) != 0 {
		t.Errorf("kept = %v, want empty (blocker's landing never reached #15's own seed branch)", kept)
	}
	if len(notices) != 1 {
		t.Fatalf("notices = %v, want 1 notice", notices)
	}
	if !strings.Contains(notices[0], "15") || !strings.Contains(notices[0], "99") {
		t.Errorf("notice should mention #15 and #99, got: %s", notices[0])
	}
}

func TestEvictUnmetBlockers_CascadingEviction(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "10", Title: "depends on 99", Labels: []string{}})
	fc.SetIssue(forge.Issue{Number: "99", Title: "depends on 200", Labels: []string{}})
	// #200 is open and absent from the issues list, so nothing satisfies #99's edge.
	fc.SetIssue(forge.Issue{Number: "200", State: "OPEN", Labels: []string{}})

	issues := []issue{
		{number: "99", title: "depends on 200"},
		{number: "10", title: "depends on 99"},
	}
	edges := map[string][]string{
		"99": {"200"},
		"10": {"99"},
	}

	kept, notices := evictUnmetBlockers(fc, capsFor(fc, fc), "agent/issue-", waves.Readiness{Edges: edges}, issues)

	if len(kept) != 0 {
		t.Errorf("kept = %v, want empty (both should cascade-evict)", kept)
	}
	if len(notices) < 2 {
		t.Errorf("notices = %v, want at least 2 (one per evicted issue)", notices)
	}
}

// Regression test for #1103: an issue whose own DepsOf call errored is held
// for retry rather than dispatched or cascade-failed, while an unaffected
// sibling still dispatches.
func TestSelectiveListDispatch_DepsOfCheckFailure_HoldsIssueNotDispatched(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "deps-of-failed", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "clean", Labels: []string{c.Label}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	it := failDepsOf{Fake: fc, num: "12"}
	err := selectiveListDispatch(c, it, fc, capsFor(it, fc), dir, f, s, s.Registry(), []string{"12", "15"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}

	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "15" {
		t.Fatalf("RunCalls: got %v, want exactly issue 15", fr.RunCalls)
	}

	iss12, err := fc.Issue("12")
	if err != nil {
		t.Fatalf("Issue(12): %v", err)
	}
	if containsLabel(iss12.Labels, c.FailedLabel) {
		t.Errorf("issue 12 must NOT be cascade-failed on a DepsOf check failure; labels=%v", iss12.Labels)
	}
	if containsLabel(iss12.Labels, c.InProgressLabel) {
		t.Errorf("issue 12 must NOT be claimed on a DepsOf check failure; labels=%v", iss12.Labels)
	}
}

// failDepsOf wraps a *forge.Fake so forge.DepsOf errors for num, simulating a
// transient tracker failure. NoDeps makes core return NativeDepsOf's error
// as-is, leaving the raw Issue read that previewIssues also makes intact.
type failDepsOf struct {
	*forge.Fake
	num string
}

func (r failDepsOf) NativeDepsOf(num string) ([]string, error) {
	if num == r.num {
		return nil, errBoom
	}
	return r.Fake.NativeDepsOf(num)
}

func (failDepsOf) BodyGrammar() forge.BodyGrammar { return forge.BodyGrammarNativeDepsOnly }

// writeLocalReadyIssue writes a minimal local-tracker issue file at dir/slug.md
// with its frontmatter state set to label. toIssue folds the state marker into
// Labels, so containsLabel finds it the same way it would a real dispatch label.
func writeLocalReadyIssue(t *testing.T, dir, slug, label string) {
	t.Helper()
	data := "---\ntitle: " + slug + "\nstate: " + label + "\nlabels: []\ncreated: 2026-07-09T12:00:00Z\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, slug+".md"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Issue #3055 AC1: under a real local.LocalTracker a non-numeric slug ID
// resolves via LocalTracker.Issue and dispatches only that issue. A second
// ready-for-agent issue in the dir stays untouched, proving the selective path
// ran, not a full-queue drain.
func TestSelectiveListDispatch_LocalTrackerSlugID_ResolvesOnlyThatIssue(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.InProgressLabel = "agent-in-progress"
	c.MaxParallel = 4

	issuesDir := t.TempDir()
	writeLocalReadyIssue(t, issuesDir, "feature-x", c.Label)
	writeLocalReadyIssue(t, issuesDir, "unrelated-y", c.Label)

	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	cf := forge.NewFake()

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, it, testWired(it), cf)

	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, it, cf, capsFor(it, cf), dir, f, s, s.Registry(), []string{"feature-x"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}

	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "feature-x" {
		t.Fatalf("RunCalls: got %v, want exactly issue feature-x", fr.RunCalls)
	}

	iss, err := it.Issue("unrelated-y")
	if err != nil {
		t.Fatalf("Issue(unrelated-y): %v", err)
	}
	if containsLabel(iss.Labels, c.InProgressLabel) {
		t.Errorf("unrelated-y must not be touched by a selective dispatch that didn't name it; labels=%v", iss.Labels)
	}
}

// Issue #3055 AC2: an unresolvable ID exits non-zero naming it, and a valid ID
// earlier in the list is not dispatched either: fetchSelectiveIssues fails fast
// on the first Issue() error, before waves.Dispatch.
func TestSelectiveListDispatch_UnknownID_FailsFastDispatchesNothing(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "resolvable", Labels: []string{c.Label}})
	// SPIN-99 is never registered, so Issue("SPIN-99") errors.

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}

	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"12", "SPIN-99"}, false, true, stdin, stdout)
	if err == nil {
		t.Fatal("expected error for unresolvable ID, got nil")
	}
	if !strings.Contains(err.Error(), "issue SPIN-99") {
		t.Errorf("err = %q, want it to name the unresolved ID (issue SPIN-99: ...)", err.Error())
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls: got %d, want 0 (fail-fast must dispatch nothing, not even the earlier resolvable #12)", len(fr.RunCalls))
	}
}

// Issue #3055 AC3: fetchSelectiveIssues treats every ID as an opaque string,
// so a mixed numeric/slug list resolves in the exact order given.
func TestFetchSelectiveIssues_MixedNumericAndSlugIDs_PreservesOrder(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "numeric", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "SPIN-7", Title: "slug", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "numeric-again", Labels: []string{c.Label}})

	got, err := fetchSelectiveIssues(c, fc, capsFor(fc, fc), []string{"12", "SPIN-7", "15"})
	issues, unlabeled := got.issues, got.unlabeled
	if err != nil {
		t.Fatalf("fetchSelectiveIssues: %v", err)
	}
	if len(unlabeled) != 0 {
		t.Errorf("unlabeled = %v, want none", unlabeled)
	}

	want := []string{"12", "SPIN-7", "15"}
	if len(issues) != len(want) {
		t.Fatalf("issues = %v, want %d entries in order %v", issues, len(want), want)
	}
	for i, num := range want {
		if issues[i].number != num {
			t.Errorf("issues[%d].number = %q, want %q (order not preserved)", i, issues[i].number, num)
		}
	}
}

// normalizingTracker is a test fixture whose Issue strips leading zeros, so
// "012" resolves to issue 12.
type normalizingTracker struct{ forge.IssueTracker }

func (n normalizingTracker) Issue(num string) (forge.Issue, error) {
	return n.IssueTracker.Issue(strings.TrimLeft(num, "0"))
}

// Issue #6120: a repeated number would claim and run the issue twice.
func TestFetchSelectiveIssues_RepeatedUnlabeledCountedOnce(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "bare"})
	got, err := fetchSelectiveIssues(c, fc, capsFor(fc, fc), []string{"12", "12"})
	issues, unlabeled, repeated := got.issues, got.unlabeled, got.repeated
	if err != nil {
		t.Fatalf("fetchSelectiveIssues: %v", err)
	}
	if len(issues) != 1 || len(unlabeled) != 1 {
		t.Errorf("issues=%d unlabeled=%v, want 1 and 1", len(issues), unlabeled)
	}
	if len(repeated) != 1 || repeated[0] != "12" {
		t.Errorf("repeated = %v, want [12]", repeated)
	}
}

func TestFetchSelectiveIssues_RepeatedKeepsFirstOccurrenceOrder(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Labels: []string{c.Label}})
	got, err := fetchSelectiveIssues(c, fc, capsFor(fc, fc), []string{"12", "15", "12"})
	issues, repeated := got.issues, got.repeated
	if err != nil {
		t.Fatalf("fetchSelectiveIssues: %v", err)
	}
	if len(issues) != 2 || issues[0].number != "12" || issues[1].number != "15" {
		t.Errorf("issues = %v, want [12 15]", issues)
	}
	if len(repeated) != 1 || repeated[0] != "12" {
		t.Errorf("repeated = %v, want [12]", repeated)
	}
}

func TestFetchSelectiveIssues_TrackerNormalizedNumberCollapses(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Labels: []string{c.Label}})
	got, err := fetchSelectiveIssues(c, normalizingTracker{fc}, capsFor(normalizingTracker{fc}, fc), []string{"12", "012"})
	issues, repeated := got.issues, got.repeated
	if err != nil {
		t.Fatalf("fetchSelectiveIssues: %v", err)
	}
	if len(issues) != 1 {
		t.Errorf("issues = %v, want 1", issues)
	}
	if len(repeated) != 1 || repeated[0] != "12" {
		t.Errorf("repeated = %v, want the normalized [12]", repeated)
	}
}

// Issue #6120: end to end, a repeated number runs one Box, not two.
func TestSelectiveListDispatch_RepeatedNumberRunsOnce(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 1

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "first", Labels: []string{c.Label}})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdin := &bytes.Buffer{}
	stdout := &bytes.Buffer{}
	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"12", "12"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}
	if len(fr.RunCalls) != 1 {
		t.Errorf("RunCalls: got %d, want 1", len(fr.RunCalls))
	}
	if !strings.Contains(stdout.String(), "⚠ #12 listed more than once; dispatching once") {
		t.Errorf("expected repeated-issue notice, got: %s", stdout.String())
	}
}

func TestSelectiveListDispatch_RepeatedUnlabeledPromptsOnce(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 1

	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Title: "bare"})

	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)

	stdin := strings.NewReader("y\n")
	stdout := &bytes.Buffer{}
	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), []string{"12", "12"}, false, true, stdin, stdout)
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}
	out := stdout.String()
	if !strings.Contains(out, "Dispatch 1 unlabeled issue(s)?") || strings.Contains(out, "Dispatch 2") {
		t.Errorf("expected a single-issue prompt, got: %s", out)
	}
}

// routedSelectiveFixture is a tracker scoped to label=x with #12 on route,
// #15 off route (labelled but not x), and #18 both unlabelled and off route.
// c and the fake carry the same route, as the real wiring does.
func routedSelectiveFixture(t *testing.T) (config, *forge.Fake) {
	t.Helper()
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 4
	c.IssueRoute = "label=x"

	fc := forge.NewFake(dispatchLabels(c))
	fc.Route = forge.Route{{Kind: "label", Value: "x"}}
	fc.SetIssue(forge.Issue{Number: "12", Title: "on route", Labels: []string{c.Label, "x"}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "off route", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "18", Title: "unlabeled and off route", Labels: []string{}})
	fc.SetIssue(forge.Issue{Number: "21", Title: "unlabeled on route", Labels: []string{"x"}})
	return c, fc
}

func runRoutedSelective(t *testing.T, c config, fc *forge.Fake, nums []string, forceYes, interactive bool, stdin *strings.Reader) (*runner.Fake, string, error) {
	t.Helper()
	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)
	stdout := &bytes.Buffer{}
	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), nums, forceYes, interactive, stdin, stdout)
	return fr, stdout.String(), err
}

func TestSelectiveListDispatch_OffRoutePromptsOnceAndAbortsOnN(t *testing.T) {
	c, fc := routedSelectiveFixture(t)

	fr, out, err := runRoutedSelective(t, c, fc, []string{"12", "15"}, false, true, strings.NewReader("n\n"))
	if !errors.Is(err, errExplicitNotConfirmed) {
		t.Fatalf("err = %v, want errExplicitNotConfirmed", err)
	}
	if got := strings.Count(out, "[y/N]"); got != 1 {
		t.Errorf("prompts = %d, want 1; out:\n%s", got, out)
	}
	if !strings.Contains(out, "#15 outside the issue route (label=x)") {
		t.Errorf("missing off-route warning for #15; out:\n%s", out)
	}
	if !strings.Contains(out, "Dispatch 1 unlabeled or off-route issue(s) (off-route: #15)? [y/N] ") {
		t.Errorf("prompt does not name #15 as off-route; out:\n%s", out)
	}
	if strings.Contains(out, "#12 outside") {
		t.Errorf("on-route #12 flagged off route; out:\n%s", out)
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls = %d, want 0 after abort", len(fr.RunCalls))
	}
	if len(fc.TransitionStateCalls) != 0 {
		t.Errorf("TransitionState calls = %d, want 0 after abort", len(fc.TransitionStateCalls))
	}
}

func TestSelectiveListDispatch_OffRouteConfirmedDispatches(t *testing.T) {
	c, fc := routedSelectiveFixture(t)

	fr, _, err := runRoutedSelective(t, c, fc, []string{"12", "15"}, false, true, strings.NewReader("y\n"))
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}
	if len(fr.RunCalls) != 2 {
		t.Errorf("RunCalls = %d, want 2", len(fr.RunCalls))
	}
}

// One prompt covers off-route and unlabelled issues together; an issue that is
// both, and a repeated number, each count once.
func TestSelectiveListDispatch_OffRouteAndUnlabeledShareOnePrompt(t *testing.T) {
	c, fc := routedSelectiveFixture(t)

	fr, out, err := runRoutedSelective(t, c, fc, []string{"12", "15", "18", "21", "15"}, false, true, strings.NewReader("y\n"))
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}
	if got := strings.Count(out, "[y/N]"); got != 1 {
		t.Errorf("prompts = %d, want 1; out:\n%s", got, out)
	}
	// #15 off route, #18 both, #21 unlabelled: three distinct issues.
	if !strings.Contains(out, "Dispatch 3 unlabeled or off-route issue(s) (off-route: #15, #18)? [y/N] ") {
		t.Errorf("prompt count/naming wrong; out:\n%s", out)
	}
	if len(fr.RunCalls) != 4 {
		t.Errorf("RunCalls = %d, want 4", len(fr.RunCalls))
	}
}

func TestSelectiveListDispatch_OffRouteNonInteractiveRefusedWithoutYes(t *testing.T) {
	c, fc := routedSelectiveFixture(t)

	stdin := strings.NewReader("y\n")
	fr, out, err := runRoutedSelective(t, c, fc, []string{"15"}, false, false, stdin)
	if !errors.Is(err, errExplicitNotConfirmed) {
		t.Fatalf("err = %v, want errExplicitNotConfirmed", err)
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("refusal should point at --yes, got: %v", err)
	}
	if stdin.Len() != 2 {
		t.Errorf("stdin was read without a terminal: %d bytes left, want 2", stdin.Len())
	}
	if strings.Contains(out, "[y/N]") {
		t.Errorf("prompted without a terminal; out:\n%s", out)
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("RunCalls = %d, want 0", len(fr.RunCalls))
	}
}

func TestSelectiveListDispatch_OffRouteYesSkipsPrompt(t *testing.T) {
	for _, interactive := range []bool{true, false} {
		t.Run(fmt.Sprintf("interactive=%v", interactive), func(t *testing.T) {
			c, fc := routedSelectiveFixture(t)

			fr, out, err := runRoutedSelective(t, c, fc, []string{"15"}, true, interactive, strings.NewReader(""))
			if err != nil {
				t.Fatalf("selectiveListDispatch with --yes: %v", err)
			}
			if strings.Contains(out, "[y/N]") {
				t.Errorf("--yes still prompted; out:\n%s", out)
			}
			if len(fr.RunCalls) != 1 {
				t.Errorf("RunCalls = %d, want 1", len(fr.RunCalls))
			}
		})
	}
}

func TestSelectiveListDispatch_OnRouteOnlyNoPrompt(t *testing.T) {
	c, fc := routedSelectiveFixture(t)

	fr, out, err := runRoutedSelective(t, c, fc, []string{"12"}, false, false, strings.NewReader(""))
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}
	if strings.Contains(out, "outside the issue route") || strings.Contains(out, "[y/N]") {
		t.Errorf("on-route issue warned or prompted; out:\n%s", out)
	}
	if len(fr.RunCalls) != 1 {
		t.Errorf("RunCalls = %d, want 1", len(fr.RunCalls))
	}
}

// matchCountingTracker counts MatchesRoute calls so a test can prove none is
// made when no route is set.
type matchCountingTracker struct {
	*forge.Fake
	calls int
}

func (m *matchCountingTracker) MatchesRoute(num string) (bool, error) {
	m.calls++
	return m.Fake.MatchesRoute(num)
}

func TestFetchSelectiveIssues_NoRouteSkipsRouteCheck(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "12", Labels: []string{c.Label}})
	// A tracker with no RouteMatcher must not fail when no route is set.
	if got, err := fetchSelectiveIssues(c, bareTracker{fc}, capsFor(bareTracker{fc}, fc), []string{"12"}); err != nil || len(got.offRoute) != 0 {
		t.Fatalf("no route, bare tracker: offRoute=%v err=%v, want none", got.offRoute, err)
	}
	m := &matchCountingTracker{Fake: fc}
	if _, err := fetchSelectiveIssues(c, m, capsFor(m, fc), []string{"12"}); err != nil {
		t.Fatalf("fetchSelectiveIssues: %v", err)
	}
	if m.calls != 0 {
		t.Errorf("MatchesRoute calls = %d, want 0 with no route", m.calls)
	}
}

func TestFetchSelectiveIssues_RouteChecksEachDistinctIssueOnce(t *testing.T) {
	c, fc := routedSelectiveFixture(t)
	m := &matchCountingTracker{Fake: fc}
	got, err := fetchSelectiveIssues(c, m, capsFor(m, fc), []string{"12", "15", "15", "18"})
	repeated, offRoute := got.repeated, got.offRoute
	if err != nil {
		t.Fatalf("fetchSelectiveIssues: %v", err)
	}
	if want := []string{"15", "18"}; !reflect.DeepEqual(offRoute, want) {
		t.Errorf("offRoute = %v, want %v", offRoute, want)
	}
	if want := []string{"15"}; !reflect.DeepEqual(repeated, want) {
		t.Errorf("repeated = %v, want %v", repeated, want)
	}
	if m.calls != 3 {
		t.Errorf("MatchesRoute calls = %d, want 3 (repeat not rechecked)", m.calls)
	}
}

// bareTracker exposes only the IssueTracker interface, hiding every optional
// capability, RouteMatcher included.
type bareTracker struct{ forge.IssueTracker }

func TestFetchSelectiveIssues_RouteWithoutMatcherFailsClosed(t *testing.T) {
	c, fc := routedSelectiveFixture(t)
	_, err := fetchSelectiveIssues(c, bareTracker{fc}, capsFor(bareTracker{fc}, fc), []string{"12"})
	if err == nil || !strings.Contains(err.Error(), "ISSUE_ROUTE") {
		t.Fatalf("err = %v, want an ISSUE_ROUTE error", err)
	}
}

func TestPreviewIssues_WithList_ShowsOffRouteWarning(t *testing.T) {
	c, fc := routedSelectiveFixture(t)
	c.RepoSlug = "owner/repo"

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, []string{"12", "15"}, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "⚠ #15 outside the issue route (label=x)") {
		t.Errorf("missing off-route warning for #15; got:\n%s", out)
	}
	if strings.Contains(out, "#12 outside") || strings.Contains(out, "[y/N]") {
		t.Errorf("unexpected on-route warning or prompt; got:\n%s", out)
	}
}
