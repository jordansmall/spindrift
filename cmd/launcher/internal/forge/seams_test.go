package forge_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// testLabels mirrors lib/env-schema.nix and is pinned against the agent
// workflows by nix/checks/dispatch-labels.nix (issue #460).
var testLabels = forge.DispatchLabels{
	Dispatchable: "ready-for-agent",
	InProgress:   "agent-in-progress",
	Complete:     "agent-complete",
	Failed:       "agent-failed",
}

func TestDispatchLabels_Label(t *testing.T) {
	d := testLabels
	if got := d.Label(forge.Dispatchable); got != "ready-for-agent" {
		t.Errorf("Label(Dispatchable) = %q", got)
	}
	if got := d.Label(forge.InProgress); got != "agent-in-progress" {
		t.Errorf("Label(InProgress) = %q", got)
	}
	if got := d.Label(forge.Complete); got != "agent-complete" {
		t.Errorf("Label(Complete) = %q", got)
	}
	if got := d.Label(forge.Failed); got != "agent-failed" {
		t.Errorf("Label(Failed) = %q", got)
	}
}

func TestDispatchLabels_AllLabels(t *testing.T) {
	d := testLabels
	all := d.AllLabels()
	if len(all) != 5 {
		t.Fatalf("AllLabels len = %d, want 5", len(all))
	}
}

func TestFake_ImplementsIssueTracker(t *testing.T) {
	var _ forge.IssueTracker = forge.NewFake()
}

func TestFake_ImplementsCodeForge(t *testing.T) {
	var _ forge.CodeForge = forge.NewFake()
}

// The Fake must offer optional PRForge because the github adapter does.
func TestFake_ImplementsPRForge(t *testing.T) {
	var _ forge.PRForge = forge.NewFake()
}

// AsPushOnly gives the Fake the git adapter's shape, which is how Settle
// detects push-only forges.
func TestFake_AsPushOnly_HidesPRForge(t *testing.T) {
	f := forge.NewFake()
	cf := f.AsPushOnly()
	if _, ok := cf.(forge.PRForge); ok {
		t.Error("AsPushOnly() satisfies PRForge, want it hidden")
	}
}

// The Fake must offer optional BranchProtectionForge because the
// github/forgejo adapters do (issue #2570).
func TestFake_ImplementsBranchProtectionForge(t *testing.T) {
	var _ forge.BranchProtectionForge = forge.NewFake()
}

// The push-only git adapter has no branch-protection API to query, so the
// AsPushOnly wrapper must hide it too.
func TestFake_AsPushOnly_HidesBranchProtectionForge(t *testing.T) {
	f := forge.NewFake()
	cf := f.AsPushOnly()
	if _, ok := cf.(forge.BranchProtectionForge); ok {
		t.Error("AsPushOnly() satisfies BranchProtectionForge, want it hidden")
	}
}

// CODE_FORGE=local has no branch-protection concept, so the AsLocal wrapper
// must hide it.
func TestFake_AsLocal_HidesBranchProtectionForge(t *testing.T) {
	f := forge.NewFake()
	cf := f.AsLocal()
	if _, ok := cf.(forge.BranchProtectionForge); ok {
		t.Error("AsLocal() satisfies BranchProtectionForge, want it hidden")
	}
}

// The github-shaped Fake must report the values SetBranchProtected scripts,
// which is the wiring the branch-protection doctor row needs (issue #2570).
func TestFake_AsGithub_ImplementsBranchProtectionForge(t *testing.T) {
	f := forge.NewFake()
	f.SetBranchProtected("main", true)
	cf := f.AsGithub()

	bp, ok := cf.(forge.BranchProtectionForge)
	if !ok {
		t.Fatal("AsGithub() does not satisfy BranchProtectionForge")
	}
	protected, err := bp.BranchProtected("main")
	if err != nil {
		t.Fatalf("BranchProtected: unexpected error %v", err)
	}
	if !protected {
		t.Error("BranchProtected(\"main\") = false, want true")
	}
}

// The Fake must offer optional LandingRecorder because the local adapter does.
func TestFake_ImplementsLandingRecorder(t *testing.T) {
	var _ forge.LandingRecorder = forge.NewFake()
}

// AsNoLandingRecorder gives the Fake the github/jira adapters' shape, which
// is how Settle decides to no-op RecordLanding for them.
func TestFake_AsNoLandingRecorder_HidesLandingRecorder(t *testing.T) {
	f := forge.NewFake()
	it := f.AsNoLandingRecorder()
	if _, ok := it.(forge.LandingRecorder); ok {
		t.Error("AsNoLandingRecorder() satisfies LandingRecorder, want it hidden")
	}
}

// The Fake must offer optional IssueCloser because the local adapter does.
func TestFake_ImplementsIssueCloser(t *testing.T) {
	var _ forge.IssueCloser = forge.NewFake()
}

// HostPostedCommenter (issue #1914/#1916) shares Comment's exact signature
// with the base IssueTracker, so every tracker satisfies it today and this
// assertion is trivially true.
func TestFake_ImplementsHostPostedCommenter(t *testing.T) {
	var _ forge.HostPostedCommenter = forge.NewFake()
}

// The Fake offers host-posted issue filing (issue #2018) only through its As*
// wrappers, so a bare Fake must not satisfy it.
func TestFake_DoesNotImplementHostPostedIssueFilerByDefault(t *testing.T) {
	f := forge.NewFake()
	if _, ok := any(f).(forge.HostPostedIssueFiler); ok {
		t.Fatal("bare *Fake unexpectedly satisfies HostPostedIssueFiler")
	}
}

// RunURLFake is a wrapper precisely so the plain Fake stays a forge with no
// CIRunReporter capability, like forgejo.
func TestFake_DoesNotImplementCIRunReporter(t *testing.T) {
	f := forge.NewFake()
	if _, ok := any(f).(forge.CIRunReporter); ok {
		t.Fatal("bare *Fake unexpectedly satisfies CIRunReporter")
	}
}

// RerunFake is a wrapper precisely so the plain Fake stays a forge with no
// CIRerunner capability, like forgejo.
func TestFake_DoesNotImplementCIRerunner(t *testing.T) {
	f := forge.NewFake()
	if _, ok := any(f).(forge.CIRerunner); ok {
		t.Fatal("bare *Fake unexpectedly satisfies CIRerunner")
	}
}

// The read-only issue-filing relay (issue #2018) is reachable only through
// the AsIssueFiler wrapper, matching createDraftPR's AsGithub-only
// restriction.
func TestFake_AsIssueFiler_ImplementsHostPostedIssueFiler(t *testing.T) {
	f := forge.NewFake()
	it := f.AsIssueFiler()
	if _, ok := it.(forge.HostPostedIssueFiler); !ok {
		t.Fatal("AsIssueFiler() does not satisfy HostPostedIssueFiler")
	}
}

// PickIssue's double-box guard (#1742) uses LabeledTracker to skip a
// ListIssues round-trip for a state the tracker's label family leaves
// unmapped, so the Fake must offer it like the github/local adapters.
func TestFake_ImplementsLabeledTracker(t *testing.T) {
	var _ forge.LabeledTracker = forge.NewFake()
}

// Neither github nor jira implements either optional write, so the same
// wrapper hides IssueCloser as well, which is how reconcile no-ops for them.
func TestFake_AsNoLandingRecorder_HidesIssueCloser(t *testing.T) {
	f := forge.NewFake()
	it := f.AsNoLandingRecorder()
	if _, ok := it.(forge.IssueCloser); ok {
		t.Error("AsNoLandingRecorder() satisfies IssueCloser, want it hidden")
	}
}

func TestFake_CloseIssue_SetsIssueClosed(t *testing.T) {
	f := forge.NewFake()
	f.SetIssue(forge.Issue{Number: "42", State: forge.IssueOpen})

	if err := f.CloseIssue("42"); err != nil {
		t.Fatalf("CloseIssue: %v", err)
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if iss.State != forge.IssueClosed {
		t.Errorf("State = %v, want IssueClosed", iss.State)
	}
	if len(f.CloseIssueCalls) != 1 || f.CloseIssueCalls[0] != "42" {
		t.Errorf("CloseIssueCalls = %v, want [42]", f.CloseIssueCalls)
	}
}

func TestFake_TransitionState_RefusesEmptyTargetLabel(t *testing.T) {
	f := forge.NewFake(forge.DispatchLabels{Dispatchable: "ready-for-agent"})
	f.SetIssue(forge.Issue{Number: "42", Labels: []string{"ready-for-agent"}})

	err := f.TransitionState("42", forge.Dispatchable, forge.InProgress)
	if err == nil || !strings.Contains(err.Error(), "no status mapping or fallback label configured for state") {
		t.Fatalf("TransitionState err = %v, want no-mapping refusal", err)
	}

	iss, ierr := f.Issue("42")
	if ierr != nil {
		t.Fatalf("Issue: %v", ierr)
	}
	if len(iss.Labels) != 1 || iss.Labels[0] != "ready-for-agent" {
		t.Errorf("Labels = %v, want unchanged [ready-for-agent]", iss.Labels)
	}
}

func TestFake_TransitionState_DispatchableToInProgress(t *testing.T) {
	f := forge.NewFake(testLabels)
	f.SetIssue(forge.Issue{Number: "42", Labels: []string{"ready-for-agent"}})

	if err := f.TransitionState("42", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState: %v", err)
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !containsLabel(iss.Labels, "agent-in-progress") {
		t.Error("want agent-in-progress label, not present")
	}
	if containsLabel(iss.Labels, "ready-for-agent") {
		t.Error("want ready-for-agent removed, still present")
	}
	if len(f.TransitionStateCalls) != 1 {
		t.Fatalf("want 1 TransitionStateCall, got %d", len(f.TransitionStateCalls))
	}
	call := f.TransitionStateCalls[0]
	if call.Num != "42" || call.From != forge.Dispatchable || call.To != forge.InProgress {
		t.Errorf("unexpected call: %+v", call)
	}
}

func TestFake_TransitionState_InProgressToComplete(t *testing.T) {
	f := forge.NewFake(testLabels)
	f.SetIssue(forge.Issue{Number: "7", Labels: []string{"agent-in-progress"}})

	if err := f.TransitionState("7", forge.InProgress, forge.Complete); err != nil {
		t.Fatalf("TransitionState: %v", err)
	}

	iss, err := f.Issue("7")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !containsLabel(iss.Labels, "agent-complete") {
		t.Error("want agent-complete label after Complete transition")
	}
	if containsLabel(iss.Labels, "agent-in-progress") {
		t.Error("want agent-in-progress removed after Complete transition")
	}
}

// A claim strips stale terminal labels left by a prior run, not just the
// from-state label, mirroring connectortracker. If the Fake diverges here, a
// launcher-level test can pass while the real backend misbehaves (#1985).
func TestFake_TransitionState_ClaimStripsStaleTerminalLabels(t *testing.T) {
	f := forge.NewFake(testLabels)
	f.SetIssue(forge.Issue{Number: "42", Labels: []string{"ready-for-agent", "agent-failed"}})

	if err := f.TransitionState("42", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState: %v", err)
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !containsLabel(iss.Labels, "agent-in-progress") {
		t.Error("want agent-in-progress label, not present")
	}
	if containsLabel(iss.Labels, "ready-for-agent") {
		t.Error("want ready-for-agent removed, still present")
	}
	if containsLabel(iss.Labels, "agent-failed") {
		t.Error("want stale agent-failed removed on claim, still present")
	}
}

// testLabels omits Ambiguous, so this uses a local fixture.
func TestFake_TransitionState_ClaimStripsStaleAmbiguousLabel(t *testing.T) {
	labels := testLabels
	labels.Ambiguous = "agent-ambiguous-spec"
	f := forge.NewFake(labels)
	f.SetIssue(forge.Issue{Number: "7", Labels: []string{"agent-ambiguous-spec", "ready-for-agent"}})

	if err := f.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState: %v", err)
	}

	iss, err := f.Issue("7")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if want := []string{"agent-in-progress"}; !slices.Equal(iss.Labels, want) {
		t.Errorf("labels = %v, want %v", iss.Labels, want)
	}
}

func TestFake_TransitionState_MissingIssueIsNoOp(t *testing.T) {
	f := forge.NewFake()
	// Transitions are best-effort, so an unknown issue number must not error.
	if err := f.TransitionState("999", forge.InProgress, forge.Failed); err != nil {
		t.Fatalf("TransitionState on missing issue: %v", err)
	}
}

func TestFake_TransitionState_Err(t *testing.T) {
	f := forge.NewFake()
	f.TransitionStateErr = forge.ErrAuthFailure

	err := f.TransitionState("1", forge.Dispatchable, forge.InProgress)
	if err == nil {
		t.Fatal("want error, got nil")
	}
}

var researchLabels = forge.ResearchDispatchLabels()
var researchVerdictLabels = forge.ResearchVerdictLabels()

func TestFake_CompleteVerdict_SwapsInProgressForVerdictLabel(t *testing.T) {
	f := forge.NewFake(researchLabels)
	f.VerdictLabels = researchVerdictLabels
	f.SetIssue(forge.Issue{Number: "42", Labels: []string{"agent-research-in-progress"}})

	if err := f.CompleteVerdict("42", forge.Recommend); err != nil {
		t.Fatalf("CompleteVerdict: %v", err)
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !containsLabel(iss.Labels, "agent-research-recommend") {
		t.Error("want agent-research-recommend label, not present")
	}
	if containsLabel(iss.Labels, "agent-research-in-progress") {
		t.Error("want agent-research-in-progress removed, still present")
	}
	if len(f.CompleteVerdictCalls) != 1 {
		t.Fatalf("want 1 CompleteVerdictCall, got %d", len(f.CompleteVerdictCalls))
	}
	call := f.CompleteVerdictCalls[0]
	if call.Num != "42" || call.Verdict != forge.Recommend {
		t.Errorf("unexpected call: %+v", call)
	}
}

func TestFake_CompleteVerdict_MissingInProgressErrors(t *testing.T) {
	f := forge.NewFake(researchLabels)
	f.VerdictLabels = researchVerdictLabels
	f.SetIssue(forge.Issue{Number: "42", Labels: []string{"unrelated-label"}})

	if err := f.CompleteVerdict("42", forge.Recommend); err == nil {
		t.Fatal("want error when issue lacks InProgress label, got nil")
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if want := []string{"unrelated-label"}; !slices.Equal(iss.Labels, want) {
		t.Errorf("want labels untouched at %v, got %v (verdict label must not be appended on error)", want, iss.Labels)
	}
	if len(f.CompleteVerdictCalls) != 1 {
		t.Fatalf("want 1 CompleteVerdictCall recorded even on error, got %d", len(f.CompleteVerdictCalls))
	}
}

// With InProgress unconfigured, no label can ever satisfy the precondition,
// so CompleteVerdict skips the check rather than always erroring. This
// mirrors the `if remove != ""` guard in connectortracker/writes.go.
func TestFake_CompleteVerdict_UnconfiguredInProgressSkipsCheck(t *testing.T) {
	f := forge.NewFake(forge.DispatchLabels{})
	f.VerdictLabels = researchVerdictLabels
	f.SetIssue(forge.Issue{Number: "42", Labels: []string{"unrelated-label"}})

	if err := f.CompleteVerdict("42", forge.Recommend); err != nil {
		t.Fatalf("CompleteVerdict: %v", err)
	}
}

// An unconfigured verdict label must error rather than append an empty
// label, mirroring the add == "" guard in connectortracker/writes.go.
func TestFake_CompleteVerdict_UnconfiguredVerdictLabelErrors(t *testing.T) {
	f := forge.NewFake(researchLabels)
	f.SetIssue(forge.Issue{Number: "42", Labels: []string{"agent-research-in-progress"}})

	if err := f.CompleteVerdict("42", forge.Recommend); err == nil {
		t.Fatal("want error when verdict has no configured label, got nil")
	}

	iss, err := f.Issue("42")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if want := []string{"agent-research-in-progress"}; !slices.Equal(iss.Labels, want) {
		t.Errorf("want labels untouched at %v, got %v (empty label must not be appended on error)", want, iss.Labels)
	}
}

func TestFake_ListIssues_ByDispatchState(t *testing.T) {
	f := forge.NewFake(testLabels)
	f.SetIssue(forge.Issue{Number: "1", State: "OPEN", Labels: []string{"ready-for-agent"}})
	f.SetIssue(forge.Issue{Number: "2", State: "OPEN", Labels: []string{"agent-in-progress"}})
	f.SetIssue(forge.Issue{Number: "3", State: "OPEN", Labels: []string{"ready-for-agent"}})

	dispatchable, err := f.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatalf("ListIssues(Dispatchable): %v", err)
	}
	if len(dispatchable) != 2 {
		t.Fatalf("want 2 Dispatchable issues, got %d: %+v", len(dispatchable), dispatchable)
	}
	// ListIssues returns issues in ascending number order.
	if dispatchable[0].Number != "1" || dispatchable[1].Number != "3" {
		t.Errorf("wrong order: %v", dispatchable)
	}

	inProg, err := f.ListIssues(forge.InProgress)
	if err != nil {
		t.Fatalf("ListIssues(InProgress): %v", err)
	}
	if len(inProg) != 1 || inProg[0].Number != "2" {
		t.Fatalf("want [#2] for InProgress, got %+v", inProg)
	}
}

// For a state with no configured label (research's Complete, ADR 0022) both
// real adapters match every open issue: `gh` ignores `--label ""`, and Local
// treats `frontmatter.State == ""` as untriaged. A Fake matching only a
// literal empty-string label masked the false-match bug #1742 fixed, because
// the #1709 fixture had no labels and never exercised the guard.
func TestFake_ListIssues_UnmappedStateMatchesEveryOpenIssue(t *testing.T) {
	f := forge.NewFake(researchLabels)                           // Complete has no label
	f.SetIssue(forge.Issue{Number: "1", State: forge.IssueOpen}) // untriaged, no labels
	f.SetIssue(forge.Issue{Number: "2", State: forge.IssueOpen, Labels: []string{"agent-research-in-progress"}})
	f.SetIssue(forge.Issue{Number: "9", State: forge.IssueClosed})

	matched, err := f.ListIssues(forge.Complete)
	if err != nil {
		t.Fatalf("ListIssues(Complete): %v", err)
	}
	if len(matched) != 2 || matched[0].Number != "1" || matched[1].Number != "2" {
		t.Fatalf("ListIssues(Complete) with unmapped label = %+v, want every open issue (#1, #2)", matched)
	}
}

// ListOpenIssues returns the full backlog, so it ignores dispatch labels
// entirely, unlike ListIssues which filters to one state.
func TestFake_ListOpenIssues_AllStatesAscendingExcludesClosed(t *testing.T) {
	f := forge.NewFake(testLabels)
	f.SetIssue(forge.Issue{Number: "3", State: forge.IssueOpen, Labels: []string{"ready-for-agent"}})
	f.SetIssue(forge.Issue{Number: "1", State: forge.IssueOpen, Labels: []string{"agent-in-progress"}})
	f.SetIssue(forge.Issue{Number: "2", State: forge.IssueOpen}) // untriaged: no dispatch label
	f.SetIssue(forge.Issue{Number: "9", State: forge.IssueClosed, Labels: []string{"agent-complete"}})

	issues, err := f.ListOpenIssues()
	if err != nil {
		t.Fatalf("ListOpenIssues: %v", err)
	}
	if len(issues) != 3 {
		t.Fatalf("want 3 open issues, got %d: %+v", len(issues), issues)
	}
	if issues[0].Number != "1" || issues[1].Number != "2" || issues[2].Number != "3" {
		t.Errorf("wrong order: %v", issues)
	}
}

func TestFake_DepsOf_ParsesBody(t *testing.T) {
	f := forge.NewFake()
	f.SetIssue(forge.Issue{
		Number: "10",
		Body:   "This issue depends on #3 and #5.",
	})

	deps, err := forge.DepsOf(f, "10")
	if err != nil {
		t.Fatalf("DepsOf: %v", err)
	}
	if len(deps) != 2 {
		t.Fatalf("want 2 deps, got %d: %v", len(deps), deps)
	}
	found3, found5 := false, false
	for _, d := range deps {
		if d.Source != forge.DepSourceBody {
			t.Errorf("want DepSourceBody for %v, got %v", d, d.Source)
		}
		if d.ID == "3" {
			found3 = true
		}
		if d.ID == "5" {
			found5 = true
		}
	}
	if !found3 || !found5 {
		t.Errorf("want [3 5], got %v", deps)
	}
}

func TestFake_DepsOf_EmptyBody(t *testing.T) {
	f := forge.NewFake()
	f.SetIssue(forge.Issue{Number: "11", Body: "No deps here."})

	deps, err := forge.DepsOf(f, "11")
	if err != nil {
		t.Fatalf("DepsOf: %v", err)
	}
	if len(deps) != 0 {
		t.Fatalf("want no deps, got %v", deps)
	}
}

func TestFake_DepsOf_MissingIssue(t *testing.T) {
	f := forge.NewFake()
	_, err := forge.DepsOf(f, "999")
	if err == nil {
		t.Fatal("want error for unknown issue, got nil")
	}
}

// A detail-render caller (issue #1744) uses BlockersLister to resolve one
// ticket's Blocks section without scanning the whole backlog, so the Fake
// must offer it like the github/jira adapters.
func TestFake_ImplementsBlockersLister(t *testing.T) {
	var _ forge.BlockersLister = forge.NewFake()
}

// BlocksOf is the reverse of DepsOf, resolved from the same scripted native
// relationships (issue #1744).
func TestFake_BlocksOf_ReturnsReverseOfNativeDeps(t *testing.T) {
	f := forge.NewFake()
	f.NativeDeps = map[string][]string{"42": {"7"}, "43": {"7"}, "44": {"9"}}

	blocks, err := f.BlocksOf("7")
	if err != nil {
		t.Fatalf("BlocksOf: %v", err)
	}
	want := []forge.Dependency{{ID: "42", Source: forge.DepSourceNative}, {ID: "43", Source: forge.DepSourceNative}}
	if !equalDeps(blocks, want) {
		t.Fatalf("BlocksOf(7) = %v, want %v", blocks, want)
	}
}

func TestFake_BlocksOf_NoneDeclareIt(t *testing.T) {
	f := forge.NewFake()
	f.NativeDeps = map[string][]string{"42": {"7"}}

	blocks, err := f.BlocksOf("99")
	if err != nil {
		t.Fatalf("BlocksOf: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("BlocksOf(99) = %v, want none", blocks)
	}
}

func equalDeps(a, b []forge.Dependency) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestFake_TouchesOf_ParsesBody(t *testing.T) {
	f := forge.NewFake()
	f.SetIssue(forge.Issue{
		Number: "10",
		Body:   "## Touches\n- lib/env-schema.nix\n- cmd/launcher/*.go",
	})

	touches, err := forge.TouchesOf(f, "10")
	if err != nil {
		t.Fatalf("TouchesOf: %v", err)
	}
	want := []string{"lib/env-schema.nix", "cmd/launcher/*.go"}
	if len(touches) != len(want) || touches[0] != want[0] || touches[1] != want[1] {
		t.Errorf("TouchesOf = %v, want %v", touches, want)
	}
}

// The Fake must offer optional PriorClaimStateReader (issue #2477).
func TestFake_ImplementsPriorClaimStateReader(t *testing.T) {
	var _ forge.PriorClaimStateReader = forge.NewFake()
}

// No entry means a fresh dispatch that was never terminal, so PriorClaimState
// reports ok=false with a nil error.
func TestFake_PriorClaimState_UnscriptedReturnsNotFound(t *testing.T) {
	f := forge.NewFake()

	_, ok, err := f.PriorClaimState("42")
	if err != nil {
		t.Fatalf("PriorClaimState: %v", err)
	}
	if ok {
		t.Error("want ok=false for unscripted issue, got true")
	}
}

func TestFake_PriorClaimState_ScriptedReturnsState(t *testing.T) {
	f := forge.NewFake()
	f.PriorClaimStates = map[string]forge.DispatchState{"42": forge.Complete}

	state, ok, err := f.PriorClaimState("42")
	if err != nil {
		t.Fatalf("PriorClaimState: %v", err)
	}
	if !ok {
		t.Fatal("want ok=true for scripted issue, got false")
	}
	if state != forge.Complete {
		t.Errorf("state = %v, want Complete", state)
	}
}

func TestFake_PriorClaimState_Err(t *testing.T) {
	f := forge.NewFake()
	f.PriorClaimStateErr = forge.ErrAuthFailure

	_, _, err := f.PriorClaimState("42")
	if err == nil {
		t.Fatal("want error, got nil")
	}
}

// blockerRefs is ParseBlockerRefs for a body with no Target repo, keeping only
// the resolved refs.
func blockerRefs(body string) []string {
	refs, _ := forge.ParseBlockerRefs(body, "", "")
	return refs
}

func TestParseBlockerRefs_QualifiedBulletRefs(t *testing.T) {
	foreignBody := "## Blocked by\n\n* codymikol/multiverse#100 - the engine\n* codymikol/nvim#42\n* codymikol/nvim#42 again\n"
	tests := []struct {
		name        string
		body        string
		repo        string
		wantRefs    []string
		wantForeign []string
	}{
		{"foreign refs never yield a bare number", foreignBody, "o/r", nil, []string{"codymikol/multiverse#100", "codymikol/nvim#42"}},
		{"same-repo ref resolves, compared case-insensitively", "## Blocked by\n\n* o/r#7\n", "O/R", []string{"7"}, nil},
		{"no Target repo makes every qualified ref foreign", "## Blocked by\n\n* o/r#7\n", "", nil, []string{"o/r#7"}},
		{"bare and qualified refs mix", "## Blocked by\n\n- #3\n- other/x#9\n- o/r#4\n", "o/r", []string{"3", "4"}, []string{"other/x#9"}},
		{"inline qualified ref is not a blocker", "depends on other/repo#7", "o/r", nil, nil},
		{"foreign issue URL bullet", "## Blocked by\n\n* https://github.com/other/repo/issues/100\n", "o/r", nil, []string{"other/repo#100"}},
		{"foreign Markdown link is judged by its URL, not its text", "## Blocked by\n\n* [#100](https://github.com/other/repo/issues/100)\n", "o/r", nil, []string{"other/repo#100"}},
		{"same-repo issue URL resolves", "## Blocked by\n\n* https://github.com/O/R/issues/7\n", "o/r", []string{"7"}, nil},
		{"same-repo Markdown link resolves once", "## Blocked by\n\n* [#7](https://github.com/o/r/issues/7)\n", "o/r", []string{"7"}, nil},
		{"link text number does not leak beside a foreign URL", "## Blocked by\n\n* [see #5](https://github.com/other/repo/issues/9) and #6\n", "o/r", []string{"6"}, []string{"other/repo#9"}},
		{"nested qualifier is compared whole", "## Blocked by\n\n* x/o/r#9\n* group/sub/repo#8\n", "o/r", nil, []string{"x/o/r#9", "group/sub/repo#8"}},
		{"nested qualifier equal to repo resolves", "## Blocked by\n\n* group/sub/repo#8\n", "group/sub/repo", []string{"8"}, nil},
		{"control character in a URL repo path yields no ref", "## Blocked by\n\n* https://github.com/o\x1b[2J/r/issues/5\n", "o/r", nil, nil},
		{"control character in a URL host yields no ref", "## Blocked by\n\n* https://gh\x1b]0;x\x07.com/o/r/issues/7\n", "o/r", nil, nil},
		{"fragment character in a URL host yields no ref", "## Blocked by\n\n* https://h#/o/r/issues/8\n", "o/r", nil, nil},
		{"foreign PR link is judged by its URL, not its text", "## Blocked by\n\n* [#100](https://github.com/other/repo/pull/100)\n", "o/r", nil, []string{"other/repo#100"}},
		{"same-repo PR URL resolves", "## Blocked by\n\n* https://github.com/o/r/pull/7\n", "o/r", []string{"7"}, nil},
		{"own-host URL matches case-insensitively", "## Blocked by\n\n* https://GitHub.com/other/repo/issues/100\n", "o/r", nil, []string{"other/repo#100"}},
		{"malformed double-slash qualifier stays foreign", "## Blocked by\n\n* a//b#9\n", "o/r", nil, []string{"a//b#9"}},
		{"non-issue link keeps its text ref", "## Blocked by\n\n* [#4](https://example.com/page)\n", "o/r", []string{"4"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			refs, foreign := forge.ParseBlockerRefs(tc.body, tc.repo, "github.com")
			if !reflect.DeepEqual(refs, tc.wantRefs) || !reflect.DeepEqual(foreign, tc.wantForeign) {
				t.Errorf("refs, foreign = %v, %v; want %v, %v", refs, foreign, tc.wantRefs, tc.wantForeign)
			}
		})
	}
}

func TestParseBlockerRefs_URLHostIsJudgedAgainstTheTrackers(t *testing.T) {
	section := func(bullets ...string) string { return "## Blocked by\n\n" + strings.Join(bullets, "\n") + "\n" }
	tests := []struct {
		name        string
		body        string
		repo        string
		host        string
		wantRefs    []string
		wantForeign []string
	}{
		{"other-host URL with the target's path never collapses to a local number", section("* https://gitlab.com/o/r/issues/7"), "o/r", "github.com", nil, []string{"https://gitlab.com/o/r#7"}},
		{"no tracker host makes a target-path URL foreign", section("* https://github.com/o/r/issues/7"), "o/r", "", nil, []string{"https://github.com/o/r#7"}},
		{"own-host URL to the target is local", section("* https://github.com/o/r/issues/7"), "o/r", "github.com", []string{"7"}, nil},
		{"own-host URL to another repo reads like the short form and dedups with it", section("* https://github.com/other/repo/issues/100", "* other/repo#100"), "o/r", "github.com", nil, []string{"other/repo#100"}},
		{"own host with the default port named", section("* https://github.com:443/o/r/issues/7"), "o/r", "github.com", []string{"7"}, nil},
		{"own host on a non-default port", section("* https://ghe.corp:8443/o/r/issues/7"), "o/r", "ghe.corp:8443", []string{"7"}, nil},
		{"other port is another host", section("* https://ghe.corp:9000/o/r/issues/7"), "o/r", "ghe.corp:8443", nil, []string{"https://ghe.corp:9000/o/r#7"}},
		{"other-host URL keeps its lowercased host", section("* https://GHE.corp:8443/acme/lib/issues/3"), "o/r", "github.com", nil, []string{"https://ghe.corp:8443/acme/lib#3"}},
		{"GitLab nested URL strips the /- separator", section("* https://gitlab.com/group/sub/repo/-/issues/12", "* [#13](https://gitlab.com/group/sub/repo/-/issues/13)"), "group/sub/repo", "gitlab.com", []string{"12", "13"}, nil},
		{"GitLab foreign nested URL", section("* https://gitlab.com/group/sub/other/-/issues/12"), "group/sub/repo", "gitlab.com", nil, []string{"group/sub/other#12"}},
		{"GitLab foreign merge request URL", section("* [!5](https://gitlab.com/group/sub/other/-/merge_requests/5)"), "group/sub/repo", "gitlab.com", nil, []string{"group/sub/other#5"}},
		{"other-host GitLab URL strips /- and keeps its host", section("* https://gitlab.com/acme/lib/-/issues/3"), "o/r", "github.com", nil, []string{"https://gitlab.com/acme/lib#3"}},
		{"Codeberg URL on a GitHub tracker keeps its host", section("* https://codeberg.org/x/y/issues/4"), "o/r", "github.com", nil, []string{"https://codeberg.org/x/y#4"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			refs, foreign := forge.ParseBlockerRefs(tc.body, tc.repo, tc.host)
			if !reflect.DeepEqual(refs, tc.wantRefs) || !reflect.DeepEqual(foreign, tc.wantForeign) {
				t.Errorf("refs, foreign = %v, %v; want %v, %v", refs, foreign, tc.wantRefs, tc.wantForeign)
			}
		})
	}
}

func TestParseBlockerRefs_Empty(t *testing.T) {
	refs := blockerRefs("")
	if len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

func TestParseBlockerRefs_NoRefs(t *testing.T) {
	refs := blockerRefs("This is just a regular issue body with no blockers.")
	if len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

func TestParseBlockerRefs_DependsOn(t *testing.T) {
	refs := blockerRefs("This issue depends on #12 to work correctly.")
	if len(refs) != 1 || refs[0] != "12" {
		t.Errorf("expected [12], got %v", refs)
	}
}

func TestParseBlockerRefs_BlockedBy(t *testing.T) {
	refs := blockerRefs("blocked by #1")
	if len(refs) != 1 || refs[0] != "1" {
		t.Errorf("expected [1], got %v", refs)
	}
}

func TestParseBlockerRefs_CaseInsensitive(t *testing.T) {
	refs := blockerRefs("DEPENDS ON #5")
	if len(refs) != 1 || refs[0] != "5" {
		t.Errorf("expected [5], got %v", refs)
	}

	refs2 := blockerRefs("Blocked By #7")
	if len(refs2) != 1 || refs2[0] != "7" {
		t.Errorf("expected [7], got %v", refs2)
	}
}

func TestParseBlockerRefs_MultipleRefsOnOneLine(t *testing.T) {
	refs := blockerRefs("blocked by #12 and #13")
	if len(refs) != 2 {
		t.Fatalf("want 2 refs, got %v", refs)
	}
	found12, found13 := false, false
	for _, r := range refs {
		if r == "12" {
			found12 = true
		}
		if r == "13" {
			found13 = true
		}
	}
	if !found12 || !found13 {
		t.Errorf("expected [12 13], got %v", refs)
	}
}

func TestParseBlockerRefs_HeaderListFormat(t *testing.T) {
	body := "## Blocked by\n- #56 (some issue)\n- #57"
	refs := blockerRefs(body)
	if len(refs) != 2 {
		t.Fatalf("want 2 refs, got %v", refs)
	}
	found56, found57 := false, false
	for _, r := range refs {
		if r == "56" {
			found56 = true
		}
		if r == "57" {
			found57 = true
		}
	}
	if !found56 || !found57 {
		t.Errorf("expected [56 57], got %v", refs)
	}
}

func TestParseBlockerRefs_HeaderListWithColon(t *testing.T) {
	body := "## Blocked by:\n- #3\n- #4"
	refs := blockerRefs(body)
	if len(refs) != 2 {
		t.Fatalf("want 2 refs, got %v", refs)
	}
	found3, found4 := false, false
	for _, r := range refs {
		if r == "3" {
			found3 = true
		}
		if r == "4" {
			found4 = true
		}
	}
	if !found3 || !found4 {
		t.Errorf("expected [3 4], got %v", refs)
	}
}

func TestParseBlockerRefs_HeaderSectionEndsOnNextHeading(t *testing.T) {
	body := "## Blocked by\n- #1\n## Other section\n- #2"
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "1" {
		t.Errorf("expected [1], got %v", refs)
	}
}

func TestParseBlockerRefs_IssueRefLineDoesNotEndSection(t *testing.T) {
	body := "## Blocked by\n- #5\n#6 is related\n- #7\n"
	refs := blockerRefs(body)
	if !slices.Equal(refs, []string{"5", "7"}) {
		t.Errorf("expected [5 7], got %v", refs)
	}
}

func TestParseBlockerRefs_NoDuplicates(t *testing.T) {
	refs := blockerRefs("depends on #5 and blocked by #5")
	if len(refs) != 1 || refs[0] != "5" {
		t.Errorf("expected [5] (deduplicated), got %v", refs)
	}
}

func TestParseBlockerRefs_SeeAlsoDoesNotBleed(t *testing.T) {
	refs := blockerRefs("depends on #12. See also #99")
	if len(refs) != 1 || refs[0] != "12" {
		t.Errorf("expected [12] only (not #99), got %v", refs)
	}
}

func TestParseBlockerRefs_IgnoresTriggerInFencedBlock(t *testing.T) {
	body := "```\nblocked by #99\n```"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

func TestParseBlockerRefs_IgnoresHeaderSectionInFencedBlock(t *testing.T) {
	body := "```\n## Blocked by\n- #1\n```\n## Blocked by\n- #2"
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "2" {
		t.Errorf("expected [2] only, got %v", refs)
	}
}

func TestParseBlockerRefs_CRLFBody(t *testing.T) {
	body := "```\r\n## Blocked by\r\n- #1\r\n```\r\n## Blocked by\r\n- #2\r\n"
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "2" {
		t.Errorf("expected [2] only, got %v", refs)
	}
}

func TestParseBlockerRefs_UnclosedFenceDropsRest(t *testing.T) {
	body := "```\n## Blocked by\n- #1"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

func TestParseBlockerRefs_IgnoresTriggerInTildeFencedBlock(t *testing.T) {
	body := "~~~\nblocked by #99\n~~~"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

func TestParseBlockerRefs_IgnoresTriggerInInlineCodeSpan(t *testing.T) {
	body := "This quotes `blocked by #99` mid-sentence, but depends on #12 is real."
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "12" {
		t.Errorf("expected [12] only, got %v", refs)
	}
}

func TestParseBlockerRefs_MultipleInlineSpansOnOneLine(t *testing.T) {
	body := "depends on #12, not `blocked by #98` nor `blocked by #97`, see also #99"
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "12" {
		t.Errorf("expected [12] only, got %v", refs)
	}
}

// The #847 leak: a real "## Blocked by" section reads None, but a fenced
// example of the dispatch log format quotes "blocked by #N" lines that the
// inline keyword matcher used to capture as real refs.
func TestParseBlockerRefs_Issue847FencedExampleDoesNotWedge(t *testing.T) {
	body := "## Blocked by\nNone\n\nExample dispatch log:\n```\n~~ #12 blocked by #13; skipping\n~~ #12 blocked by #14; skipping\n```\n"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

// Issue #1278's body: a "- None" sentinel bullet that mentions a #N ref only
// as explanatory prose must not yield that ref.
func TestParseBlockerRefs_SentinelNoneBulletIgnoresInlineRef(t *testing.T) {
	body := "## Blocked by\n\n- None — can start immediately. Follow-up cleanup to #1277 (merged).\n"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

// A "- None" sentinel bullet cancels only itself, so a genuine blocker in
// another bullet of the same section still counts.
func TestParseBlockerRefs_SentinelBulletDoesNotSuppressOtherBullets(t *testing.T) {
	body := "## Blocked by\n\n- None\n- #42\n"
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "42" {
		t.Errorf("expected [42], got %v", refs)
	}
}

// The sentinel check is scoped to the section-bullet path, so an inline
// "depends on #N" elsewhere in the body still counts even when the
// "## Blocked by" section is a sentinel.
func TestParseBlockerRefs_SentinelBulletDoesNotAffectInlineFormat(t *testing.T) {
	body := "## Blocked by\n\n- None\n\nUnrelated prose that depends on #99 for context.\n"
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "99" {
		t.Errorf("expected [99], got %v", refs)
	}
}

// The sentinel also accepts the "N/A" spelling, case-insensitively.
func TestParseBlockerRefs_SentinelBulletNA(t *testing.T) {
	body := "## Blocked by\n\n- n/a\n"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

// The sentinel's dash-continuation tolerance covers a genuine em-dash or a
// spaced hyphen, not word-internal punctuation, so a bullet starting with
// "none" hyphen-joined into a longer word is not a sentinel.
func TestParseBlockerRefs_HyphenatedWordIsNotSentinel(t *testing.T) {
	body := "## Blocked by\n\n- None-existent blocker, see #42\n"
	refs := blockerRefs(body)
	if len(refs) != 1 || refs[0] != "42" {
		t.Errorf("expected [42], got %v", refs)
	}
}

// A sentinel bullet suppresses a #N ref even when the ref arrives via an
// inline trigger phrase on the same line, not just via bare prose.
func TestParseBlockerRefs_SentinelBulletIgnoresSameLineInlineKeyword(t *testing.T) {
	body := "## Blocked by\n\n- None — blocked by #7\n"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

// Authors substitute an en-dash (U+2013) as often as the em-dash the issue
// names, so the sentinel's dash continuation must tolerate it.
func TestParseBlockerRefs_SentinelBulletEnDashContinuation(t *testing.T) {
	body := "## Blocked by\n\n- None – see #5\n"
	if refs := blockerRefs(body); len(refs) != 0 {
		t.Errorf("expected [], got %v", refs)
	}
}

func containsLabel(labels []string, target string) bool {
	for _, l := range labels {
		if l == target {
			return true
		}
	}
	return false
}

func TestFake_DepsOf_NativeThroughShapeWrappers(t *testing.T) {
	shapes := map[string]func(*forge.Fake) forge.IssueTracker{
		"bare":                func(f *forge.Fake) forge.IssueTracker { return f },
		"AsIssueFiler":        (*forge.Fake).AsIssueFiler,
		"AsNoLandingRecorder": (*forge.Fake).AsNoLandingRecorder,
		"AsLocalShaped":       (*forge.Fake).AsLocalShaped,
		"AsLocalIssueFiler":   (*forge.Fake).AsLocalIssueFiler,
		"AsForgejoShaped":     (*forge.Fake).AsForgejoShaped,
		"AsSeamListed":        (*forge.Fake).AsSeamListed,
		"AsFullyPaginated":    (*forge.Fake).AsFullyPaginated,
	}
	for name, wrap := range shapes {
		t.Run(name, func(t *testing.T) {
			f := forge.NewFake()
			f.SetIssue(forge.Issue{Number: "1", Body: "Blocked by #9"})
			f.NativeDeps = map[string][]string{"1": {"7"}}

			deps, err := forge.DepsOf(wrap(f), "1")
			if err != nil {
				t.Fatalf("DepsOf: %v", err)
			}
			if len(deps) != 1 || deps[0].ID != "7" || deps[0].Source != forge.DepSourceNative {
				t.Errorf("want native dep 7, got %v", deps)
			}
		})
	}
}

func TestRerunFake_NeverStartedChecksReadsWhatPRForgeFakeScripted(t *testing.T) {
	f := forge.NewRerunFake()
	if got, err := f.NeverStartedChecks("u"); err != nil || len(got) != 0 {
		t.Fatalf("unscripted NeverStartedChecks = (%q, %v), want none", got, err)
	}
	f.SetNeverStarted("u", "build", "unit")
	if got, _ := f.NeverStartedChecks("u"); !slices.Equal(got, []string{"build", "unit"}) {
		t.Errorf("NeverStartedChecks = %q, want [build unit]", got)
	}
	f.SetNeverStarted("u")
	if got, _ := f.NeverStartedChecks("u"); len(got) != 0 {
		t.Errorf("after clearing, NeverStartedChecks = %q, want none", got)
	}
}
