package main

import (
	"bytes"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/freshness"
	"spindrift.dev/launcher/internal/testutil"
	"spindrift.dev/launcher/internal/waves"
)

// Preview is read-only, so it must make no mutating Forge calls.
func TestPreviewIssues_ListsIssuesAndRepo(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "10", Title: "first issue", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "20", Title: "second issue", Labels: []string{c.Label}})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "owner/repo") {
		t.Errorf("output missing repo slug; got:\n%s", out)
	}
	if !strings.Contains(out, "#10") {
		t.Errorf("output missing issue #10; got:\n%s", out)
	}
	if !strings.Contains(out, "#20") {
		t.Errorf("output missing issue #20; got:\n%s", out)
	}
	if len(fc.TransitionStateCalls) != 0 {
		t.Errorf("previewIssues made %d TransitionState calls; want 0", len(fc.TransitionStateCalls))
	}
	if len(fc.CommentCalls) != 0 {
		t.Errorf("previewIssues made %d Comment calls; want 0", len(fc.CommentCalls))
	}
}

// The operator needs to see which merge mode is armed before dispatching.
func TestPreviewIssues_PrintsMergeMode(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	c.MergeMode = "immediate"
	fc := forge.NewFake()

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "immediate") {
		t.Errorf("previewIssues output must include merge mode; got:\n%s", out)
	}
}

// A fully-local run has no repo slug, so the banner must not print a bare
// "repo: " line (issue #1895).
func TestPreviewIssues_FullyLocal_OmitsBareRepoLine(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = ""
	c.IssueTracker = "local"
	c.Label = "ready-for-agent"
	c.MergeMode = "immediate"
	fc := forge.NewFake()

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "repo: ") {
		t.Errorf("previewIssues output must not print a bare 'repo: ' with an empty slug; got:\n%s", out)
	}
	if !strings.Contains(out, "immediate") {
		t.Errorf("previewIssues output must still include merge mode; got:\n%s", out)
	}
}

// printPlan is the one blocker-annotation printer shared by the
// discovered-batch and selective preview paths.
func TestPrintPlan_AnnotatesBlockers(t *testing.T) {
	plan := waves.Plan{
		Batch: waves.Batch{
			Issues: []waves.Issue{
				{Number: "99", Title: "blocker issue"},
				{Number: "15", Title: "dependent"},
			},
			Edges:   map[string][]string{"15": {"99"}},
			Sources: waves.Sources{"15": {"99": forge.DepSourceNative}},
		},
	}

	var buf bytes.Buffer
	printPlan(&buf, plan)

	out := buf.String()
	if !strings.Contains(out, "2 issue(s) would be dispatched") {
		t.Errorf("output missing dispatch count; got:\n%s", out)
	}
	if !strings.Contains(out, "#15  dependent  (blocked by #99 (native))") {
		t.Errorf("output missing blocker annotation for #15; got:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "blocker issue") && strings.Contains(line, "blocked by") {
			t.Errorf("#99 line should not have blocker annotation; got: %s", line)
		}
	}
}

func TestPrintHelp_ShowsPreview(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf)
	if !strings.Contains(buf.String(), "preview") {
		t.Error("help output missing 'preview' subcommand")
	}
}

func TestPreviewIssues_EmptyQueue(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	fc := forge.NewFake()

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "owner/repo") {
		t.Errorf("output missing repo; got:\n%s", out)
	}
	if !strings.Contains(out, "nothing to dispatch") {
		t.Errorf("output should mention nothing to dispatch; got:\n%s", out)
	}
}

func TestPreviewIssues_EmptyQueue_NamesCrossFamilyHeldIssue(t *testing.T) {
	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "42", Labels: []string{c.Label, "agent-research-in-progress"}})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if want := "no dispatchable 'ready-for-agent' issues — #42 held by agent-research-in-progress."; !strings.Contains(out, want) {
		t.Errorf("output missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "no open") {
		t.Errorf("output must not say \"no open\":\n%s", out)
	}
	banner := strings.Index(out, "repo: owner/repo")
	line := strings.Index(out, "==> #42 held by agent-research-in-progress — skipped")
	terminal := strings.Index(out, "no dispatchable")
	if !(0 <= banner && banner < line && line < terminal) {
		t.Errorf("want repo banner, then held line, then terminal line; got:\n%s", out)
	}
}

func TestPreviewIssues_NamesHeldIssueAlongsideDispatchable(t *testing.T) {
	c := applyDispatchKind(baseConfig(), dispatchkind.Work)
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "42", Labels: []string{c.Label, "agent-research-in-progress"}})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if want := "==> #42 held by agent-research-in-progress — skipped"; !strings.Contains(out, want) {
		t.Errorf("output missing %q:\n%s", want, out)
	}
}

// Probe does not branch on the runner family, so a store-closure and an OCI
// image artifact reach the same not-applicable path when pwd is a checkout
// with no origin remote. c.runtime is "podman" here but nothing in this path
// reads it.
func TestPreviewIssues_PrintsFreshnessLine(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	c.runtime = "podman"
	c.boxArtifact = "store-closure"
	fc := forge.NewFake()

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "freshness:") {
		t.Errorf("output missing freshness line; got:\n%s", out)
	}
	if !strings.Contains(out, "freshness cannot be checked here") {
		t.Errorf("output missing the not-applicable message; got:\n%s", out)
	}
}

// Preview must print a real fresh/stale verdict for bwrap, not only the
// not-applicable path (issue #2667 AC3): a real git clone with an origin
// remote and an injected Evaluator drive Probe to an outPath comparison.
func TestPreviewIssues_Bwrap_PrintsRealFreshnessLine(t *testing.T) {
	const staleHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const freshHash = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	c.boxArtifact = "store-closure"
	c.BaseBranch = "main"
	c.flakeImageAttr = ".#packages.x86_64-linux.agent-closure"
	c.imageTag = "/nix/store/" + staleHash + "-agent-closure"
	fc := forge.NewFake()

	pwd := testutil.NewCloneWithOrigin(t, "main")
	eval := &freshness.Fake{OutPath: "/nix/store/" + freshHash + "-agent-closure"}

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, pwd, eval); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "rebuild needed") {
		t.Errorf("output missing the rebuild-needed verdict for a diverging bwrap closure; got:\n%s", out)
	}
	if !strings.Contains(out, "loaded closure") {
		t.Errorf("output does not name the loaded closure; got:\n%s", out)
	}
}

// The launcher-currency line prints FLAKE_LAUNCHER_ATTR unconditionally from
// config (issue #2677). It is not a freshness verdict, despite sitting next to
// the freshness line.
func TestPreviewIssues_PrintsLauncherCurrencyLine(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	c.flakeLauncherAttr = ".#packages.x86_64-linux.launcher-currency"
	fc := forge.NewFake()

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "launcher-currency-attr:") {
		t.Errorf("output missing launcher-currency-attr line; got:\n%s", out)
	}
	if !strings.Contains(out, ".#packages.x86_64-linux.launcher-currency") {
		t.Errorf("output missing launcher-currency attribute value; got:\n%s", out)
	}
}

// FLAKE_LAUNCHER_ATTR is empty in the unwrapped `go run` case, so the line
// carries a placeholder instead of ending in a bare colon (issue #2677),
// matching the adjacent freshness line, which always carries a value.
func TestPreviewIssues_PrintsLauncherCurrencyPlaceholderWhenUnset(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	c.flakeLauncherAttr = ""
	fc := forge.NewFake()

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "launcher-currency-attr: \n") {
		t.Errorf("launcher-currency-attr line printed bare with no value; got:\n%s", out)
	}
	if !strings.Contains(out, "launcher-currency-attr: (unset)\n") {
		t.Errorf("output missing launcher-currency-attr placeholder for unset attr; got:\n%s", out)
	}
}

// Bare preview here means preview with no positional issue numbers.
func TestPreviewIssues_BareAnnotatesBlockers(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "99", Title: "blocker issue", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "dependent", Labels: []string{c.Label},
		Body: "## Blocked by\n- #99\n"})

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "#15") {
		t.Errorf("output missing #15; got:\n%s", out)
	}
	// The ref comes from #15's "## Blocked by" body section, not NativeDeps, so
	// the annotation must name the body source.
	if !strings.Contains(out, "blocked by #99 (body)") {
		t.Errorf("output missing body-sourced blocker annotation for #15; got:\n%s", out)
	}
	// The #99 line is located by its "blocker issue" title. #99 has no blockers,
	// so that line must carry no "blocked by" suffix.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "blocker issue") && strings.Contains(line, "blocked by") {
			t.Errorf("#99 line should not have blocker annotation; got: %s", line)
		}
	}
}

// Each dependent's blocker carries the source that specific ref resolved from,
// so a native ref on one issue must not bleed into a body-sourced ref on
// another.
func TestPreviewIssues_MixedBatchAnnotatesEachSource(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "50", Title: "native blocker", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "60", Title: "body blocker", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "10", Title: "native dependent", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "20", Title: "body dependent", Labels: []string{c.Label},
		Body: "## Blocked by\n- #60\n"})
	fc.NativeDeps = map[string][]string{"10": {"50"}}

	var buf bytes.Buffer
	if err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil); err != nil {
		t.Fatalf("previewIssues: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "#10  native dependent  (blocked by #50 (native))") {
		t.Errorf("output missing native-sourced annotation for #10; got:\n%s", out)
	}
	if !strings.Contains(out, "#20  body dependent  (blocked by #60 (body))") {
		t.Errorf("output missing body-sourced annotation for #20; got:\n%s", out)
	}
}

// A DepsOf call failure (#752, #1103) must read distinctly from both a
// zero-blocker issue and a blocked-by annotation.
func TestPreviewIssues_DepsOfCheckFailure_AnnotatesDistinctly(t *testing.T) {
	c := baseConfig()
	c.RepoSlug = "owner/repo"
	c.Label = "ready-for-agent"
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: "12", Title: "deps-of-failed", Labels: []string{c.Label}})
	fc.SetIssue(forge.Issue{Number: "15", Title: "clean", Labels: []string{c.Label}})

	it := failDepsOf{Fake: fc, num: "12"}

	var buf bytes.Buffer
	if err := previewIssues(c, it, it, capsFor(it, it), &buf, nil, checkoutDir(t), nil); err != nil {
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

// An unknown BOX_ARTIFACT must fail preview loudly rather than fall back to
// the OCI comparison and print a misleading verdict.
func TestPreviewIssues_UnknownBoxArtifactIsAnError(t *testing.T) {
	c := baseConfig()
	c.boxArtifact = "bogus"
	fc := forge.NewFake()

	var buf bytes.Buffer
	err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, checkoutDir(t), nil)
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("previewIssues err = %v, want an error naming the unknown artifact", err)
	}
}

func TestPreviewIssues_NonCheckoutErrors(t *testing.T) {
	c := baseConfig()
	fc := forge.NewFake(testDispatchLabels)
	dir := t.TempDir()

	var buf bytes.Buffer
	err := previewIssues(c, fc, fc, capsFor(fc, fc), &buf, nil, dir, nil)
	if err == nil {
		t.Fatal("previewIssues in a non-checkout returned nil; want an error")
	}
	if !strings.Contains(err.Error(), "preview needs a git checkout") || !strings.Contains(err.Error(), dir) {
		t.Errorf("error = %q; want it to say preview needs a git checkout and name %q", err, dir)
	}
	if buf.Len() != 0 {
		t.Errorf("previewIssues wrote output before the gate: %q", buf.String())
	}
}
