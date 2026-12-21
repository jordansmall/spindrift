package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/reconcile"
)

// testCapabilities resolves capabilities the same way newReadContext does in
// production, keyed to c.CodeForge and c.IssueTracker (issue #2946, issue #3064).
func testCapabilities(t *testing.T, c config, cf forge.CodeForge, it forge.IssueTracker) forge.Capabilities {
	t.Helper()
	return forge.ResolveCapabilities(cf, it, mustDescriptor(t, c.CodeForge), mustDescriptor(t, c.IssueTracker))
}

func mustDescriptor(t *testing.T, name string) backend.Descriptor {
	t.Helper()
	d, ok := backend.ByName(name)
	if !ok {
		t.Fatalf("backend.ByName(%q): not found", name)
	}
	return d
}

// The tests below force caps toward the local branch regardless of the
// config's own backend name (issue #3064).
func localDescriptor(t *testing.T) backend.Descriptor {
	t.Helper()
	return mustDescriptor(t, "local")
}

// fakeLiveness is a no-op reconcile.LivenessProbe by default (not stale, never
// live), so it never triggers a reset on its own.
type fakeLiveness struct {
	stale     map[string]bool
	reachable map[string]bool
}

func (f fakeLiveness) LogStale(num string) bool { return f.stale[num] }

func (f fakeLiveness) ContainerLive(num string) (live, reachable bool) {
	return false, f.reachable[num]
}

var _ reconcile.LivenessProbe = fakeLiveness{}

func TestRunReconcile_ClosesMergedLandingIssue(t *testing.T) {
	c := baseConfig()
	c.IssueTracker = "local"
	f := forge.NewFake()
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Landing: "https://github.com/o/r/pull/1"})
	f.SetPRState("https://github.com/o/r/pull/1", forge.PRMerged)

	var buf bytes.Buffer
	if err := runReconcile(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), "", &buf); err != nil {
		t.Fatalf("runReconcile: %v", err)
	}
	if !strings.Contains(buf.String(), "42") {
		t.Errorf("want output to mention closed issue 42, got %q", buf.String())
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if iss.State != forge.IssueClosed {
		t.Errorf("State = %v, want IssueClosed", iss.State)
	}
}

// runReconcile reports an issue whose landing PR closed without merging as
// abandoned, distinct from a closed issue (ADR 0029).
func TestRunReconcile_ReportsAbandonedIssue(t *testing.T) {
	c := baseConfig()
	c.IssueTracker = "local"
	f := forge.NewFake()
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Landing: "https://github.com/o/r/pull/1"})
	f.SetPRState("https://github.com/o/r/pull/1", forge.PRClosed)

	var buf bytes.Buffer
	if err := runReconcile(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), "", &buf); err != nil {
		t.Fatalf("runReconcile: %v", err)
	}
	if !strings.Contains(buf.String(), "abandoned") || !strings.Contains(buf.String(), "42") {
		t.Errorf("want output to mention abandoned issue 42, got %q", buf.String())
	}
}

// For github or jira the refusal is a plain message, not an error, and the
// fixture still holds a merged landing PR so an accidental sweep would show up.
func TestRunReconcile_NonLocalTrackerIsClearNoOp(t *testing.T) {
	c := baseConfig()
	c.IssueTracker = "github"
	f := forge.NewFake()
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Landing: "https://github.com/o/r/pull/1"})
	f.SetPRState("https://github.com/o/r/pull/1", forge.PRMerged)

	var buf bytes.Buffer
	if err := runReconcile(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), "", &buf); err != nil {
		t.Fatalf("runReconcile: %v", err)
	}
	if !strings.Contains(buf.String(), "no issues to close") {
		t.Errorf("want a clear no-op message, got %q", buf.String())
	}
	if len(f.CloseIssueCalls) != 0 {
		t.Errorf("CloseIssueCalls = %v, want none for a github tracker", f.CloseIssueCalls)
	}
}

func TestRunReconcile_ReportsResetIssue(t *testing.T) {
	c := baseConfig()
	c.IssueTracker = "local"
	labels := forge.DispatchLabels{Dispatchable: "dispatchable", InProgress: "in-progress"}
	f := forge.NewFake(labels)
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Labels: []string{"in-progress"}})
	lp := fakeLiveness{stale: map[string]bool{"42": true}, reachable: map[string]bool{"42": true}}

	var buf bytes.Buffer
	if err := runReconcile(c, f, f, lp, testCapabilities(t, c, f, f), "", &buf); err != nil {
		t.Fatalf("runReconcile: %v", err)
	}
	if !strings.Contains(buf.String(), "reset 1 issue(s): 42") {
		t.Errorf("want output to report reset issue 42, got %q", buf.String())
	}
}

func TestReconcileAfterDispatch_LocalTracker_ClosesMergedLanding(t *testing.T) {
	c := baseConfig()
	c.IssueTracker = "local"
	f := forge.NewFake()
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Landing: "https://github.com/o/r/pull/1"})
	f.SetPRState("https://github.com/o/r/pull/1", forge.PRMerged)

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), "", &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if iss.State != forge.IssueClosed {
		t.Errorf("State = %v, want IssueClosed", iss.State)
	}
}

// The dispatch auto-invoke prints nothing for a github or jira tracker, unlike
// the standalone `spindrift reconcile` verb's explicit refusal message.
func TestReconcileAfterDispatch_NonLocalTracker_SilentNoOp(t *testing.T) {
	c := baseConfig()
	c.IssueTracker = "github"
	f := forge.NewFake()
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Landing: "https://github.com/o/r/pull/1"})
	f.SetPRState("https://github.com/o/r/pull/1", forge.PRMerged)

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), "", &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("want no output for a non-local tracker, got %q", buf.String())
	}
	if len(f.CloseIssueCalls) != 0 {
		t.Errorf("CloseIssueCalls = %v, want none for a github tracker", f.CloseIssueCalls)
	}
}

// Pins issue #3064 for both reconcile entry points: the guard must read
// caps.TrackerDescriptor, not look c.IssueTracker up again. The fixture names
// a non-local tracker in c while forcing caps.TrackerDescriptor to "local", so
// a guard reading c would no-op and the sweep would not run.
func TestReconcileGuards_ReadTrackerDescriptorFromCaps(t *testing.T) {
	reconcileFuncs := []struct {
		name string
		fn   func(config, forge.IssueTracker, forge.CodeForge, reconcile.LivenessProbe, forge.Capabilities, string, io.Writer) error
	}{
		{"runReconcile", runReconcile},
		{"reconcileAfterDispatch", reconcileAfterDispatch},
	}
	for _, tt := range reconcileFuncs {
		t.Run(tt.name, func(t *testing.T) {
			c := baseConfig()
			c.IssueTracker = "github"
			f := forge.NewFake()
			f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Landing: "https://github.com/o/r/pull/1"})
			f.SetPRState("https://github.com/o/r/pull/1", forge.PRMerged)

			caps := forge.ResolveCapabilities(f, f, backend.Descriptor{}, localDescriptor(t))

			var buf bytes.Buffer
			if err := tt.fn(c, f, f, fakeLiveness{}, caps, "", &buf); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
			if !strings.Contains(buf.String(), "42") {
				t.Errorf("want the sweep to run and report closed issue 42 (caps.TrackerDescriptor says in-box-unreachable), got %q", buf.String())
			}
			iss, err := f.Issue("42")
			if err != nil {
				t.Fatalf("Issue: %v", err)
			}
			if iss.State != forge.IssueClosed {
				t.Errorf("State = %v, want IssueClosed", iss.State)
			}
		})
	}
}

// writeSeamIssue writes the minimal local issue file shape that
// surfaceAfterDispatch's SeamLister query reads: a parent and a closed
// frontmatter field.
func writeSeamIssue(t *testing.T, dir, slug, parent string, closed bool) {
	t.Helper()
	body := "---\ntitle: " + slug + "\nstate: agent-complete\nlabels: []\ncreated: 2026-07-09T12:00:00Z\nparent: " + parent + "\n"
	if closed {
		body += "closed: true\n"
	}
	body += "---\nbody\n"
	if err := os.WriteFile(filepath.Join(dir, slug+".md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setGitIdentityEnv gives forgetest.NewGitRepoFixture's own commits an
// identity, like the local package's bundle_test.go helper.
func setGitIdentityEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "Test Bot")
	t.Setenv("GIT_AUTHOR_EMAIL", "bot@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test Bot")
	t.Setenv("GIT_COMMITTER_EMAIL", "bot@example.com")
}

type surfaceFixture struct {
	repo              *forgetest.GitRepoFixture
	pwd               string
	c                 config
	it                forge.IssueTracker
	lw                *localloop.Wired
	integrationBranch string
}

// ResolveParent("", parent), not (parent, ""): parent stands in for the raw
// parent frontmatter value writeSeamIssue writes, so it is the rawParent arg.
func newSurfaceFixture(t *testing.T, parent, codeForge string) surfaceFixture {
	t.Helper()
	setGitIdentityEnv(t)
	sanitizedParent := local.ResolveParent("", parent)
	integrationBranch := local.IntegrationBranch(sanitizedParent)
	repo := forgetest.NewGitRepoFixture(t, integrationBranch)
	pwd := t.TempDir()
	mustInitCheckout(t, pwd, "main")

	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "seam-1", parent, true)
	writeSeamIssue(t, issuesDir, "seam-2", parent, true)

	c := baseConfig()
	c.CodeForge = codeForge
	c.IssueTracker = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repo.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloopConfig(c), it)
	return surfaceFixture{repo: repo, pwd: pwd, c: c, it: it, lw: lw, integrationBranch: integrationBranch}
}

// Issue #1730 AC1 and AC7: once every seam issue is closed, the Integration
// branch lands in pwd as a local branch named after the ticket.
func TestSurfaceAfterDispatch_AllSeamsClosed_SurfacesBranch(t *testing.T) {
	const parent = "1700"
	fx := newSurfaceFixture(t, parent, "local")

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(fx.c, fx.lw, testCapabilities(t, fx.c, nil, fx.it), fx.pwd, &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}
	if !strings.Contains(buf.String(), parent) {
		t.Errorf("want output to mention %s, got %q", parent, buf.String())
	}

	got := mustGitOutput(t, fx.pwd, "rev-parse", "refs/heads/"+parent)
	want := mustGitOutput(t, fx.repo.Bare, "rev-parse", "refs/heads/"+fx.integrationBranch)
	if got != want {
		t.Errorf("refs/heads/%s = %s, want %s (Integration branch tip)", parent, got, want)
	}
}

// Issue #1833: surfaceAfterDispatch must surface through the *localloop.Wired
// it is handed. c's AccumulationRepoDir points at a decoy repo and only lw at
// the repo carrying the Integration branch, so minting its own Wired surfaces
// the decoy's tip and fails.
func TestSurfaceAfterDispatch_UsesPassedWiredInstance(t *testing.T) {
	setGitIdentityEnv(t)
	const parent = "1700"
	sanitizedParent := local.ResolveParent("", parent)
	integrationBranch := local.IntegrationBranch(sanitizedParent)
	decoy := forgetest.NewGitRepoFixture(t, integrationBranch)
	real := forgetest.NewGitRepoFixture(t, integrationBranch)
	real.AdvanceBase()
	pwd := t.TempDir()
	mustInitCheckout(t, pwd, "main")

	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "seam-1", parent, true)

	c := baseConfig()
	c.CodeForge = "local"
	c.IssueTracker = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", decoy.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloop.Config{AccumulationRepoDir: real.Bare}, it)

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(c, lw, testCapabilities(t, c, nil, it), pwd, &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}

	got := mustGitOutput(t, pwd, "rev-parse", "refs/heads/"+parent)
	want := mustGitOutput(t, real.Bare, "rev-parse", "refs/heads/"+integrationBranch)
	if got != want {
		t.Errorf("refs/heads/%s = %s, want %s (the passed *Wired's own Integration branch tip)", parent, got, want)
	}
	decoyTip := mustGitOutput(t, decoy.Bare, "rev-parse", "refs/heads/"+integrationBranch)
	if got == decoyTip {
		t.Errorf("refs/heads/%s = decoy repo's tip %s, want surfaceAfterDispatch to ignore c's AccumulationRepoDir and use the passed *Wired's", parent, decoyTip)
	}
}

// Issue #1730 AC3: no branch surfaces while any seam is still open, and issue
// #1811 requires a held verdict naming that seam.
func TestSurfaceAfterDispatch_OpenSeamRemains_PrintsHeldVerdict(t *testing.T) {
	setGitIdentityEnv(t)
	const parent = "1700"
	repo := forgetest.NewGitRepoFixture(t, local.IntegrationBranch(local.ResolveParent("", parent)))
	pwd := t.TempDir()
	mustInitCheckout(t, pwd, "main")

	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "seam-1", parent, true)
	writeSeamIssue(t, issuesDir, "seam-2", parent, false)

	c := baseConfig()
	c.CodeForge = "local"
	c.IssueTracker = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repo.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloopConfig(c), it)

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(c, lw, testCapabilities(t, c, nil, it), pwd, &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}
	want := "surface: 1700 held — open seam #seam-2\n"
	if buf.String() != want {
		t.Errorf("surfaceAfterDispatch output = %q, want %q", buf.String(), want)
	}
	if err := runGit(pwd, "rev-parse", "--verify", "--quiet", "refs/heads/"+parent); err == nil {
		t.Errorf("refs/heads/%s exists, want no branch surfaced", parent)
	}
}

// CODE_FORGE=local's Accumulation repo does not exist under any other
// codeForge, so there is nothing to surface from even with a local tracker and
// a configured parent.
func TestSurfaceAfterDispatch_NonLocalCodeForge_NoOp(t *testing.T) {
	const parent = "1700"
	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "seam-1", parent, true)

	c := baseConfig()
	c.CodeForge = "github"
	c.IssueTracker = "local"
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloopConfig(c), it)

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(c, lw, testCapabilities(t, c, nil, it), "/nonexistent/pwd", &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("want no output for a non-local codeForge, got %q", buf.String())
	}
}

// Pins issue #3064: the auto-surface guard must read caps.ForgeDescriptor, not
// c.CodeForge. c names a non-local codeForge while caps.ForgeDescriptor is
// forced to "local", so a guard reading c would no-op instead of surfacing.
func TestSurfaceAfterDispatch_ReadsForgeDescriptorFromCaps(t *testing.T) {
	const parent = "1700"
	fx := newSurfaceFixture(t, parent, "github")

	// The Accumulation repo path comes from c.CodeForge's Strategy, so
	// wire the loop from a local-forge copy; the guard still sees github in c.
	localC := fx.c
	localC.CodeForge = "local"
	fx.lw = localloop.Wire(localloopConfig(localC), fx.it)

	caps := forge.ResolveCapabilities(nil, fx.it, localDescriptor(t), backend.Descriptor{})

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(fx.c, fx.lw, caps, fx.pwd, &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}
	if !strings.Contains(buf.String(), parent) {
		t.Errorf("want the sweep to run and report %s (caps.ForgeDescriptor says host-mediated), got %q", parent, buf.String())
	}
	got := mustGitOutput(t, fx.pwd, "rev-parse", "refs/heads/"+parent)
	want := mustGitOutput(t, fx.repo.Bare, "rev-parse", "refs/heads/"+fx.integrationBranch)
	if got != want {
		t.Errorf("refs/heads/%s = %s, want %s (Integration branch tip)", parent, got, want)
	}
}

// ADR 0033 and issue #1734: the sweep iterates every distinct resolved parent
// rather than a single env-wide parent. The batch mixes a fully closed ticket
// with one that still has an open seam so both outcomes appear in one run.
func TestSurfaceAfterDispatch_MixedParentBatch_SurfacesOnlyCompletedTickets(t *testing.T) {
	setGitIdentityEnv(t)
	repo := forgetest.NewGitRepoFixture(t, local.IntegrationBranch(local.ResolveParent("", "broad-a")))
	repo.SeedBranch(local.IntegrationBranch(local.ResolveParent("", "broad-b")), "1")
	pwd := t.TempDir()
	mustInitCheckout(t, pwd, "main")

	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "seam-a1", "broad-a", true)
	writeSeamIssue(t, issuesDir, "seam-a2", "broad-a", true)
	writeSeamIssue(t, issuesDir, "seam-b1", "broad-b", true)
	writeSeamIssue(t, issuesDir, "seam-b2", "broad-b", false)

	c := baseConfig()
	c.CodeForge = "local"
	c.IssueTracker = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repo.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloopConfig(c), it)

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(c, lw, testCapabilities(t, c, nil, it), pwd, &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}
	if !strings.Contains(buf.String(), "surface: broad-a surfaced") {
		t.Errorf("want output to mention completed ticket broad-a, got %q", buf.String())
	}
	if !strings.Contains(buf.String(), "surface: broad-b held — open seam #seam-b2") {
		t.Errorf("want a held verdict naming still-open ticket broad-b, got %q", buf.String())
	}
	if err := runGit(pwd, "rev-parse", "--verify", "--quiet", "refs/heads/broad-a"); err != nil {
		t.Errorf("refs/heads/broad-a missing, want it surfaced: %v", err)
	}
	if err := runGit(pwd, "rev-parse", "--verify", "--quiet", "refs/heads/broad-b"); err == nil {
		t.Error("refs/heads/broad-b exists, want no branch surfaced for the still-open ticket")
	}
}

// Issue #1734: one parent's SurfaceIntegrationBranch error must not abort the
// sweep. An un-inited pwd fails every parent's branch resolution the same way,
// so both names must appear in the combined error.
func TestSurfaceAfterDispatch_OneParentErrors_StillAttemptsTheOthers(t *testing.T) {
	setGitIdentityEnv(t)
	repo := forgetest.NewGitRepoFixture(t, local.IntegrationBranch(local.ResolveParent("", "broad-a")))
	repo.SeedBranch(local.IntegrationBranch(local.ResolveParent("", "broad-b")), "1")
	pwd := t.TempDir() // deliberately never git-inited

	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "seam-a1", "broad-a", true)
	writeSeamIssue(t, issuesDir, "seam-b1", "broad-b", true)

	c := baseConfig()
	c.CodeForge = "local"
	c.IssueTracker = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repo.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloopConfig(c), it)

	var buf bytes.Buffer
	err := surfaceAfterDispatch(c, lw, testCapabilities(t, c, nil, it), pwd, &buf, nil)
	if err == nil {
		t.Fatal("surfaceAfterDispatch: want an error since pwd is not a git repo, got nil")
	}
	if !strings.Contains(err.Error(), "broad-a") {
		t.Errorf("want the combined error to mention broad-a, got %q", err)
	}
	if !strings.Contains(err.Error(), "broad-b") {
		t.Errorf("want the combined error to mention broad-b too — the sweep must not stop after the first parent's error, got %q", err)
	}
}

// Issue #1730 AC1 end to end: the ticket's last seam closes during this very
// sweep, rather than arriving already fully closed, and the Integration branch
// still reaches pwd in the same call.
func TestRunReconcile_ClosingLastSeamSurfacesIntegrationBranch(t *testing.T) {
	setGitIdentityEnv(t)
	const parent = "1700"
	sanitizedParent := local.ResolveParent("", parent)
	repo := forgetest.NewGitRepoFixture(t, local.IntegrationBranch(sanitizedParent))
	repo.SeedBranch("agent/issue-42", "42")

	cf := local.NewLocalCodeForge(repo.Bare, local.IntegrationBranch(sanitizedParent), sanitizedParent, "Test Bot", "bot@example.com")
	if err := cf.Merge("agent/issue-42"); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	landing, err := cf.(forge.LandingRef).LandingRef()
	if err != nil {
		t.Fatalf("LandingRef: %v", err)
	}

	issuesDir := t.TempDir()
	body := "---\ntitle: seam\nstate: agent-complete\nlabels: []\ncreated: 2026-07-09T12:00:00Z\nparent: " + parent + "\nlanding: " + landing + "\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(issuesDir, "42.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	pwd := t.TempDir()
	mustInitCheckout(t, pwd, "main")

	c := baseConfig()
	c.IssueTracker = "local"
	c.CodeForge = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repo.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))

	var buf bytes.Buffer
	if err := runReconcile(c, it, cf, fakeLiveness{}, testCapabilities(t, c, cf, it), pwd, &buf); err != nil {
		t.Fatalf("runReconcile: %v", err)
	}
	if !strings.Contains(buf.String(), "42") {
		t.Errorf("want output to report closed issue 42, got %q", buf.String())
	}
	if !strings.Contains(buf.String(), parent) {
		t.Errorf("want output to report surfaced ticket %s, got %q", parent, buf.String())
	}

	got := mustGitOutput(t, pwd, "rev-parse", "refs/heads/"+parent)
	want := mustGitOutput(t, repo.Bare, "rev-parse", "refs/heads/"+local.IntegrationBranch(sanitizedParent))
	if got != want {
		t.Errorf("refs/heads/%s = %s, want %s (Integration branch tip)", parent, got, want)
	}
}

// Issue #1739: each closed parentless issue is its own singleton broad ticket
// (ADR 0033), so a tracker of standalone issues would print one identical
// never-landed skip line per issue every sweep; they collapse into one line.
func TestSurfaceAfterDispatch_ManyNeverLandedParents_CollapsesIntoOneSummaryLine(t *testing.T) {
	setGitIdentityEnv(t)
	repo := forgetest.NewGitRepoFixture(t, "main")
	pwd := t.TempDir()
	mustInitCheckout(t, pwd, "main")

	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "9001", "", true)
	writeSeamIssue(t, issuesDir, "9002", "", true)
	writeSeamIssue(t, issuesDir, "9003", "", true)

	c := baseConfig()
	c.CodeForge = "local"
	c.IssueTracker = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repo.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloopConfig(c), it)

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(c, lw, testCapabilities(t, c, nil, it), pwd, &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}
	if got := strings.Count(buf.String(), "skipped"); got != 1 {
		t.Errorf("want exactly one summary line mentioning skipped parents, got %d occurrences in %q", got, buf.String())
	}
	want := "surface: 3 broad ticket(s) skipped — no seam has landed yet\n"
	if buf.String() != want {
		t.Errorf("surfaceAfterDispatch output = %q, want %q", buf.String(), want)
	}
}

// Issue #1739: the collapse is specific to the permanent never-landed skip. A
// parent skipped because it is currently checked out in pwd is transient and
// the operator can act on it, so it keeps its own line.
func TestSurfaceAfterDispatch_NeverLandedAndCheckedOut_OnlyNeverLandedCollapses(t *testing.T) {
	setGitIdentityEnv(t)
	repo := forgetest.NewGitRepoFixture(t, local.IntegrationBranch(local.ResolveParent("9010", "")))
	pwd := t.TempDir()
	mustInitCheckout(t, pwd, "9010")

	issuesDir := t.TempDir()
	writeSeamIssue(t, issuesDir, "9001", "", true)
	writeSeamIssue(t, issuesDir, "9002", "", true)
	writeSeamIssue(t, issuesDir, "9010", "", true)

	c := baseConfig()
	c.CodeForge = "local"
	c.IssueTracker = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repo.Bare)
	it := local.NewLocalTracker(issuesDir, dispatchLabels(c))
	lw := localloop.Wire(localloopConfig(c), it)

	var buf bytes.Buffer
	if err := surfaceAfterDispatch(c, lw, testCapabilities(t, c, nil, it), pwd, &buf, nil); err != nil {
		t.Fatalf("surfaceAfterDispatch: %v", err)
	}
	if !strings.Contains(buf.String(), "surface: 9010 held — 9010 is currently checked out\n") {
		t.Errorf("want 9010's checked-out held verdict reported on its own line, got %q", buf.String())
	}
	if !strings.Contains(buf.String(), "surface: 2 broad ticket(s) skipped — no seam has landed yet\n") {
		t.Errorf("want the two never-landed parents collapsed into one summary line, got %q", buf.String())
	}
	if got := strings.Count(buf.String(), "\n"); got != 2 {
		t.Errorf("want exactly two lines total (one checked-out, one summary), got %d in %q", got, buf.String())
	}
}

// lateMergeFixture writes two stamped work logs settled complete with their PR
// left open (A auto-merge-enqueued at $1.50, B manual at $2.50) and a fake
// forge where only A's PR has since merged.
func lateMergeFixture(t *testing.T) (root, idA string, f *forge.Fake, c config) {
	t.Helper()
	root = t.TempDir()
	dir := hostpaths.LogDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const prA, prB = "https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"
	write := func(key, reason, pr string, cost float64) string {
		id := "work:" + key + "@x"
		ts := time.Now().Add(-time.Hour).UTC() // inside settle.LateMergeWindow
		body := statsOp(hostop.SpindriftOp{Op: hostop.OpDispatchStart, Start: &hostop.DispatchStart{
			RecordID: id, Kind: "work", DispatchKey: key, ClaimTime: ts, Started: ts,
		}}) +
			statsAssistant("m-"+key) +
			statsResult("2026-05-01T09:00:00Z", cost, 1, 1000, 900, "m") +
			statsOp(hostop.SpindriftOp{Op: hostop.OpDispatchSettled, Settled: &hostop.DispatchSettled{
				RecordID: id, State: "complete", Reason: reason, PRURL: pr,
			}})
		if err := os.WriteFile(filepath.Join(dir, "issue-"+key+".log"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return id
	}
	idA = write("1", dispatchrecord.ReasonAutoMergeEnqueued, prA, 1.5)
	write("2", dispatchrecord.ReasonManual, prB, 2.5)

	f = forge.NewFake()
	f.SetPR("a", forge.PR{URL: prA})
	f.SetPR("b", forge.PR{URL: prB})
	f.SetPRState(prA, forge.PRMerged)
	f.SetPRState(prB, forge.PRClosed)
	c = baseConfig()
	c.connectors = driverRuntime(t)
	c.IssueTracker = "github"
	return root, idA, f, c
}

func logSizes(t *testing.T, root string) map[string]int64 {
	t.Helper()
	entries, err := os.ReadDir(hostpaths.LogDir(root))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = fi.Size()
	}
	return out
}

// A PR left open at settle and merged later counts as a landing in `stats`
// once the end-of-dispatch sweep records it, and only once.
func TestReconcileAfterDispatch_RecordsLateMergeInStats(t *testing.T) {
	root, idA, f, c := lateMergeFixture(t)
	caps := testCapabilities(t, c, f, f)

	before, _ := runStats(t, root)
	if !strings.Contains(before, "Landed keys: 0  USD per landed key: -") {
		t.Fatalf("before: want no landed keys, got:\n%s", before)
	}

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if !strings.Contains(buf.String(), "recorded 1 late merge(s): "+idA) {
		t.Fatalf("output = %q, want one late merge naming %s", buf.String(), idA)
	}
	after, _ := runStats(t, root)
	if !strings.Contains(after, "Landed keys: 1  USD per landed key: $4.00") {
		t.Fatalf("after: want 1 landed key at $4.00, got:\n%s", after)
	}

	sizes := logSizes(t, root)
	buf.Reset()
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("second reconcileAfterDispatch: %v", err)
	}
	again, _ := runStats(t, root)
	if buf.Len() != 0 || again != after || !reflect.DeepEqual(logSizes(t, root), sizes) {
		t.Fatalf("second sweep not a no-op: output %q, logs %v -> %v", buf.String(), sizes, logSizes(t, root))
	}
}

// askedPRForge counts PRState calls reaching the wrapped forge.
type askedPRForge struct {
	forge.PRForge
	calls int
}

func (a *askedPRForge) PRState(u string) (forge.PRState, error) {
	a.calls++
	return a.PRForge.PRState(u)
}

// Standalone dispatch runs (no daemon) each end in reconcileAfterDispatch; the
// throttle keeps all but the first inside the interval off the forge, while the
// standalone verb still sweeps every time.
func TestReconcileAfterDispatch_ThrottlesSweepButReconcileVerbDoesNot(t *testing.T) {
	root, _, f, c := lateMergeFixture(t)
	caps := testCapabilities(t, c, f, f)
	counter := &askedPRForge{PRForge: f}
	caps.PRForge = counter

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if counter.calls == 0 {
		t.Fatal("first reconcileAfterDispatch asked the forge nothing, want a sweep")
	}
	swept := counter.calls
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("second reconcileAfterDispatch: %v", err)
	}
	if counter.calls != swept {
		t.Fatalf("second reconcileAfterDispatch made %d PRState call(s), want 0", counter.calls-swept)
	}
	if err := runReconcile(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("runReconcile: %v", err)
	}
	if counter.calls == swept {
		t.Fatal("runReconcile made no PRState call after a dispatch sweep, want it unthrottled")
	}
}

// A daemon pool child leaves the sweep to the daemon (issue #7342): it makes no
// PRState call and writes no sweep stamp, yet still closes local issues.
func TestReconcileAfterDispatch_PoolChildSkipsSweepButKeepsIssueBookkeeping(t *testing.T) {
	t.Setenv(daemon.PoolChildEnv, "1")
	root, f, c := brokenStatsFixture(t)
	counter := &askedPRForge{PRForge: f}
	caps := testCapabilities(t, c, f, f)
	caps.PRForge = counter

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if strings.Contains(buf.String(), "late merges") {
		t.Errorf("pool child ran the sweep: %q", buf.String())
	}
	if _, err := os.Stat(hostpaths.LateMergeSweepLock(root)); !os.IsNotExist(err) {
		t.Errorf("sweep stamp written by a pool child (stat err = %v)", err)
	}
	assertIssueClosed(t, f, "42")
}

// A caller that sweeps on its own schedule (via `spindrift late-merges`) sets
// the skip variable to keep the run's end-of-run sweep off the forge; only the
// value "1" counts.
func TestReconcileAfterDispatch_SkipVarSkipsSweepButKeepsIssueBookkeeping(t *testing.T) {
	t.Setenv(skipLateMergeSweepEnv, "1")
	root, f, c := brokenStatsFixture(t)
	caps := testCapabilities(t, c, f, f)

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if strings.Contains(buf.String(), "late merges") {
		t.Errorf("skip variable ran the sweep: %q", buf.String())
	}
	if _, err := os.Stat(hostpaths.LateMergeSweepLock(root)); !os.IsNotExist(err) {
		t.Errorf("sweep stamp written despite the skip variable (stat err = %v)", err)
	}
	assertIssueClosed(t, f, "42")
}

func TestReconcileAfterDispatch_SkipVarMakesNoPRStateCall(t *testing.T) {
	t.Setenv(skipLateMergeSweepEnv, "1")
	root, _, f, c := lateMergeFixture(t)
	counter := &askedPRForge{PRForge: f}
	caps := testCapabilities(t, c, f, f)
	caps.PRForge = counter

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if counter.calls != 0 {
		t.Errorf("skip variable set: %d PRState call(s), want 0", counter.calls)
	}
}

func TestReconcileAfterDispatch_SkipVarOtherValueStillSweeps(t *testing.T) {
	t.Setenv(skipLateMergeSweepEnv, "0")
	root, _, f, c := lateMergeFixture(t)
	counter := &askedPRForge{PRForge: f}
	caps := testCapabilities(t, c, f, f)
	caps.PRForge = counter

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if counter.calls == 0 {
		t.Error("skip variable \"0\" suppressed the sweep, want only \"1\" to")
	}
}

// The hidden __late-merge-sweep verb shares this helper: the first call inside
// the interval sweeps, the next is throttled off the forge.
func TestSweepLateMergesThrottled_ClaimsOncePerInterval(t *testing.T) {
	root, _, f, c := lateMergeFixture(t)
	caps := testCapabilities(t, c, f, f)
	counter := &askedPRForge{PRForge: f}
	caps.PRForge = counter

	var buf bytes.Buffer
	if err := sweepLateMergesThrottled(caps, c.connectors.Drivers(), root, &buf); err != nil {
		t.Fatalf("sweepLateMergesThrottled: %v", err)
	}
	swept := counter.calls
	if swept == 0 {
		t.Fatal("first sweep asked the forge nothing")
	}
	if err := sweepLateMergesThrottled(caps, c.connectors.Drivers(), root, &buf); err != nil {
		t.Fatalf("second sweepLateMergesThrottled: %v", err)
	}
	if counter.calls != swept {
		t.Fatalf("second sweep made %d PRState call(s), want 0", counter.calls-swept)
	}
}

func TestRunReconcile_RecordsLateMergeForGithubTracker(t *testing.T) {
	root, idA, f, c := lateMergeFixture(t)

	var buf bytes.Buffer
	if err := runReconcile(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), root, &buf); err != nil {
		t.Fatalf("runReconcile: %v", err)
	}
	if !strings.Contains(buf.String(), "recorded 1 late merge(s): "+idA) {
		t.Fatalf("output = %q, want one late merge naming %s", buf.String(), idA)
	}
	if out, _ := runStats(t, root); !strings.Contains(out, "Landed keys: 1") {
		t.Fatalf("stats after runReconcile:\n%s", out)
	}
}

// brokenStatsFixture is a local tracker with a PR-capable forge holding an
// open issue whose landing PR merged, and a pwd whose dispatch-record store
// cannot open (a directory sits where the database belongs), so
// settle.LateMerges fails.
func brokenStatsFixture(t *testing.T) (root string, f *forge.Fake, c config) {
	t.Helper()
	root = t.TempDir()
	if err := os.MkdirAll(hostpaths.LogDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hostpaths.DispatchRecordsDB(root), 0o755); err != nil {
		t.Fatal(err)
	}
	f = forge.NewFake()
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen, Landing: "https://github.com/o/r/pull/1"})
	f.SetPRState("https://github.com/o/r/pull/1", forge.PRMerged)
	c = baseConfig()
	c.IssueTracker = "local"
	return root, f, c
}

func assertIssueClosed(t *testing.T, f *forge.Fake, num string) {
	t.Helper()
	iss, err := f.Issue(num)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if iss.State != forge.IssueClosed {
		t.Errorf("issue %s State = %v, want IssueClosed", num, iss.State)
	}
}

// A late-merge failure never fails a dispatch run nor skips closing local
// issues whose landing PR merged.
func TestReconcileAfterDispatch_LocalTracker_LateMergeFailureWarnsAndStillCloses(t *testing.T) {
	root, f, c := brokenStatsFixture(t)

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v, want nil", err)
	}
	if !strings.Contains(buf.String(), "?? late merges:") {
		t.Errorf("want a late-merges warning, got %q", buf.String())
	}
	assertIssueClosed(t, f, "42")
}

func TestReconcileAfterDispatch_NonLocalTracker_LateMergeFailureWarnsOnly(t *testing.T) {
	root, f, c := brokenStatsFixture(t)
	c.IssueTracker = "github"

	var buf bytes.Buffer
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v, want nil", err)
	}
	if !strings.Contains(buf.String(), "?? late merges:") {
		t.Errorf("want a late-merges warning, got %q", buf.String())
	}
}

// The standalone verb still exits non-zero on a late-merge failure, but only
// after the issue bookkeeping ran.
func TestRunReconcile_LocalTracker_LateMergeFailureErrorsAfterClosing(t *testing.T) {
	root, f, c := brokenStatsFixture(t)

	var buf bytes.Buffer
	err := runReconcile(c, f, f, fakeLiveness{}, testCapabilities(t, c, f, f), root, &buf)
	if err == nil {
		t.Fatal("runReconcile: nil, want the late-merge error")
	}
	assertIssueClosed(t, f, "42")
}

// A PR-less code forge has no PR state to read, so recording late merges is a
// silent no-op even when the pwd holds logs.
func TestRecordLateMerges_PRLessForgeIsNoOp(t *testing.T) {
	root, _, _, c := lateMergeFixture(t)

	var buf bytes.Buffer
	if err := recordLateMerges(forge.Capabilities{}, c.connectors.Drivers(), root, &buf); err != nil {
		t.Fatalf("recordLateMerges: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("want no output, got %q", buf.String())
	}
	if _, err := os.Stat(hostpaths.DispatchRecordsDB(root)); err == nil {
		t.Error("dispatch-record store was opened for a PR-less forge")
	}
}

// The daemon execs the late-merge sweep as a hidden verb that the verb table
// does not list; it must dispatch rather than fall to "unknown subcommand", and
// a failing read context must fail the run (issue #7342).
func TestMainRun_LateMergeSweepVerbDispatchesAndFailsOnBadConfig(t *testing.T) {
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	t.Chdir(t.TempDir())

	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"--issue-tracker", "no-such-tracker", daemon.LateMergeSweepVerb}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("mainRun code = %d, want 1; stderr=%s", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "unknown subcommand") {
		t.Errorf("stderr = %q, want the hidden verb dispatched", stderr.String())
	}
	if !strings.Contains(stderr.String(), "no-such-tracker") {
		t.Errorf("stderr = %q, want the bad tracker named", stderr.String())
	}
}

// The public late-merges verb is a verbHandlers row, not the hidden daemon
// verb's pre-table dispatch, and shares its read-context failure mapping.
func TestMainRun_LateMergesVerbDispatchesAndFailsOnBadConfig(t *testing.T) {
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	t.Chdir(t.TempDir())

	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"--issue-tracker", "no-such-tracker", "late-merges"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("mainRun code = %d, want 1; stderr=%s", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "unknown subcommand") {
		t.Errorf("stderr = %q, want the verb dispatched", stderr.String())
	}
	if !strings.Contains(stderr.String(), "no-such-tracker") {
		t.Errorf("stderr = %q, want the bad tracker named", stderr.String())
	}
}

// With a log directory the verb claims the shared stamp and exits 0 when
// nothing needs upgrading; a repeat inside the interval is a throttled no-op
// that also exits 0.
func TestMainRun_LateMergesVerbClaimsStampAndExitsZero(t *testing.T) {
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	root := t.TempDir()
	if err := os.MkdirAll(hostpaths.LogDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	for i := range 2 {
		var stdout, stderr bytes.Buffer
		if code := mainRunT(t, []string{"late-merges"}, &stdout, &stderr); code != 0 {
			t.Fatalf("run %d: mainRun code = %d, want 0; stderr=%s", i, code, stderr.String())
		}
	}
	if _, err := os.Stat(hostpaths.LateMergeSweepLock(root)); err != nil {
		t.Errorf("sweep stamp: %v, want the verb to claim it", err)
	}
}

// The verb exits non-zero when the sweep could not run, here an unreadable
// dispatch-record store.
func TestMainRun_LateMergesVerbExitsNonZeroOnUnreadableStore(t *testing.T) {
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	root := t.TempDir()
	if err := os.MkdirAll(hostpaths.LogDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hostpaths.DispatchRecordsDB(root), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	var stdout, stderr bytes.Buffer
	if code := mainRunT(t, []string{"late-merges"}, &stdout, &stderr); code == 0 {
		t.Fatalf("mainRun code = 0, want non-zero; stderr=%s", stderr.String())
	}
}

// The verb's sweep upgrades a late-merged Record and claims the shared stamp,
// so the next dispatch's end-of-run sweep is a no-op.
func TestSweepLateMergesThrottled_UpgradesLateMergeAndSharesStamp(t *testing.T) {
	root, idA, f, c := lateMergeFixture(t)
	counter := &askedPRForge{PRForge: f}
	caps := testCapabilities(t, c, f, f)
	caps.PRForge = counter

	var buf bytes.Buffer
	if err := sweepLateMergesThrottled(caps, c.connectors.Drivers(), root, &buf); err != nil {
		t.Fatalf("sweepLateMergesThrottled: %v", err)
	}
	if !strings.Contains(buf.String(), "recorded 1 late merge(s): "+idA) {
		t.Fatalf("output = %q, want one late merge naming %s", buf.String(), idA)
	}
	swept := counter.calls
	if err := reconcileAfterDispatch(c, f, f, fakeLiveness{}, caps, root, &buf); err != nil {
		t.Fatalf("reconcileAfterDispatch: %v", err)
	}
	if counter.calls != swept {
		t.Errorf("end-of-run sweep made %d PRState call(s) after the verb's, want 0", counter.calls-swept)
	}
}

func TestInPoolChild(t *testing.T) {
	t.Setenv(daemon.PoolChildEnv, "")
	if daemon.InPoolChild() {
		t.Error("InPoolChild() = true with the marker empty")
	}
	t.Setenv(daemon.PoolChildEnv, "1")
	if !daemon.InPoolChild() {
		t.Error("InPoolChild() = false with the marker set")
	}
}
