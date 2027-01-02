package forge_test

import (
	"os/exec"
	"testing"

	"spindrift.dev/launcher/internal/fixturebuild"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
)

// trackingCodeForge wraps a forge.CodeForge, recording which refs Rebase
// landed successfully: Fake's own RebasedURLs records every attempt, including
// ones that error.
type trackingCodeForge struct {
	forge.CodeForge
	rebasedOK map[string]bool
}

func (w *trackingCodeForge) Rebase(ref string) error {
	err := w.CodeForge.Rebase(ref)
	if err == nil {
		w.rebasedOK[ref] = true
	}
	return err
}

// fakeCodeForgeHarness adapts forge.Fake to forgetest.CodeForgeHarness. The
// Fake has no real git content, so Landed/Rebased read back bookkeeping
// instead of inspecting a repo.
type fakeCodeForgeHarness struct {
	f  *forge.Fake
	cf *trackingCodeForge
}

func newFakeCodeForgeHarness() *fakeCodeForgeHarness {
	f := forge.NewFake(testLabels)
	f.ProbeRepo = "owner/repo"
	return &fakeCodeForgeHarness{f: f, cf: &trackingCodeForge{CodeForge: f, rebasedOK: map[string]bool{}}}
}

func (h *fakeCodeForgeHarness) Forge() forge.CodeForge { return h.cf }

func (h *fakeCodeForgeHarness) Unreachable() forge.CodeForge {
	f := forge.NewFake(testLabels)
	f.ProbeErr = forge.ErrRepoNotFound
	return f
}

func (h *fakeCodeForgeHarness) BranchPrefix() string { return "agent/issue-" }

func (h *fakeCodeForgeHarness) SeedLandable(num string) string {
	name := forge.AgentBranchName(h.BranchPrefix(), num)
	h.f.SetBranchExists(name, true)
	return name
}

// BranchForge returns the Fake itself: trackingCodeForge's interface embedding
// hides the Fake's DeleteBranch from a type assertion.
func (h *fakeCodeForgeHarness) BranchForge() forge.CodeForge { return h.f }

func (h *fakeCodeForgeHarness) KnownFailure(name string) string {
	if name == forgetest.DeleteMissingBranchCase {
		return "the Fake's DeleteBranch of a branch it does not know succeeds (CodeForgeFake.DeleteBranch doc); assert DeletedBranches instead"
	}
	return ""
}

func (h *fakeCodeForgeHarness) AdvanceBase() {}

func (h *fakeCodeForgeHarness) Landed(num string) bool {
	return h.f.Merged == forge.AgentBranchName(h.BranchPrefix(), num)
}

func (h *fakeCodeForgeHarness) Rebased(num string) bool {
	return h.cf.rebasedOK[forge.AgentBranchName(h.BranchPrefix(), num)]
}

// FailNextMerge/FailNextRebase queue a scripted conflict on the Fake's FIFO
// MergeErrs/RebaseErrs. The contract always acts on the ref right after
// failing it, so ref is not needed here.
func (h *fakeCodeForgeHarness) FailNextMerge(_ string) {
	h.f.MergeErrs = append(h.f.MergeErrs, forge.ErrMergeConflict)
}

func (h *fakeCodeForgeHarness) FailNextRebase(_ string) {
	h.f.RebaseErrs = append(h.f.RebaseErrs, forge.ErrMergeConflict)
}

// fakePushOnlyCodeForgeHarness wraps fakeCodeForgeHarness's Fake with
// AsPushOnly(), the git adapter's shape with no PRForge, and adds the
// IsPushOnly marker so the contract's MERGE_MODE mapping scenario runs on it.
type fakePushOnlyCodeForgeHarness struct {
	*fakeCodeForgeHarness
}

func newFakePushOnlyCodeForgeHarness() *fakePushOnlyCodeForgeHarness {
	h := newFakeCodeForgeHarness()
	h.cf = &trackingCodeForge{CodeForge: h.f.AsPushOnly(), rebasedOK: map[string]bool{}}
	return &fakePushOnlyCodeForgeHarness{fakeCodeForgeHarness: h}
}

func (h *fakePushOnlyCodeForgeHarness) Unreachable() forge.CodeForge {
	f := forge.NewFake(testLabels)
	f.ProbeErr = forge.ErrRepoNotFound
	return f.AsPushOnly()
}

func (h *fakePushOnlyCodeForgeHarness) IsPushOnly() {}

func TestFake_CodeForgeContract(t *testing.T) {
	forgetest.RunCodeForgeContract(t, newFakeCodeForgeHarness())
}

func TestFake_BranchContract(t *testing.T) {
	forgetest.RunBranchContract(t, newFakeCodeForgeHarness())
}

func TestFake_CodeForgeContract_PushOnly(t *testing.T) {
	forgetest.RunCodeForgeContract(t, newFakePushOnlyCodeForgeHarness())
}

// fakeLocalCodeForgeHarness adapts forge.Fake to forgetest.CodeForgeHarness
// via AsLocal(), CODE_FORGE=local's shape, plus forgetest.LandingHarness, so
// the contract's landing scenario drives the Fake as it does the real adapter.
type fakeLocalCodeForgeHarness struct {
	t      *testing.T
	f      *forge.Fake
	cf     *trackingCodeForge
	parent string
}

func newFakeLocalCodeForgeHarness(t *testing.T) *fakeLocalCodeForgeHarness {
	f := forge.NewFake(testLabels)
	f.ProbeRepo = "owner/repo"
	return &fakeLocalCodeForgeHarness{
		t:      t,
		f:      f,
		cf:     &trackingCodeForge{CodeForge: f.AsLocal(), rebasedOK: map[string]bool{}},
		parent: "1694",
	}
}

// localTrackingCodeForge forwards the local-shaped optional interfaces that
// trackingCodeForge's interface embedding hides. It stays local-only so the
// github-shaped wrapper claims no capability its Fake lacks.
type localTrackingCodeForge struct {
	*trackingCodeForge
}

func (w localTrackingCodeForge) LandingContained(landing forge.Landing, scope forge.SeedScope) (bool, error) {
	return w.CodeForge.(forge.LandingContainmentQuery).LandingContained(landing, scope)
}

func (w localTrackingCodeForge) IntegrationTip(parent string) (string, error) {
	return w.CodeForge.(forge.LandingRepair).IntegrationTip(parent)
}

func (h *fakeLocalCodeForgeHarness) Forge() forge.CodeForge { return localTrackingCodeForge{h.cf} }

func (h *fakeLocalCodeForgeHarness) Unreachable() forge.CodeForge {
	f := forge.NewFake(testLabels)
	f.ProbeErr = forge.ErrRepoNotFound
	return f.AsLocal()
}

func (h *fakeLocalCodeForgeHarness) BranchPrefix() string { return "agent/issue-" }

func (h *fakeLocalCodeForgeHarness) SeedLandable(num string) string {
	return forge.AgentBranchName(h.BranchPrefix(), num)
}

func (h *fakeLocalCodeForgeHarness) AdvanceBase() {}

func (h *fakeLocalCodeForgeHarness) Landed(num string) bool {
	return h.f.Merged == forge.AgentBranchName(h.BranchPrefix(), num)
}

func (h *fakeLocalCodeForgeHarness) Rebased(num string) bool {
	return h.cf.rebasedOK[forge.AgentBranchName(h.BranchPrefix(), num)]
}

func (h *fakeLocalCodeForgeHarness) FailNextMerge(_ string) {
	h.f.MergeErrs = append(h.f.MergeErrs, forge.ErrMergeConflict)
}

func (h *fakeLocalCodeForgeHarness) FailNextRebase(_ string) {
	h.f.RebaseErrs = append(h.f.RebaseErrs, forge.ErrMergeConflict)
}

func (h *fakeLocalCodeForgeHarness) Parent() string { return h.parent }

// Scope implements forgetest.LandingHarness: the harness's own parent paired
// with an Integration branch label for diagnostics.
func (h *fakeLocalCodeForgeHarness) Scope() forge.SeedScope {
	return forge.NewSeedScope(h.parent, "integration/"+h.parent)
}

// MarkLanded implements forgetest.LandingHarness: it merges num's branch as
// scripted bookkeeping and scripts the Fake's LandingContainmentQuery and
// LandingRepair to agree with the landing string it returns.
func (h *fakeLocalCodeForgeHarness) MarkLanded(num string) string {
	h.t.Helper()
	branch := forge.AgentBranchName(h.BranchPrefix(), num)
	if err := h.cf.Merge(branch); err != nil {
		h.t.Fatalf("Merge(%q): %v", branch, err)
	}
	landing := "integration/" + h.parent + "@" + num + "sha"
	h.f.SetLandingContained(landing, h.parent, true, nil)
	h.f.SetLandingContained(branch, h.parent, true, nil)
	h.f.SetIntegrationTip(h.parent, landing)
	return landing
}

func TestFake_LocalCodeForgeContract(t *testing.T) {
	forgetest.RunCodeForgeContract(t, newFakeLocalCodeForgeHarness(t))
}

// TestFake_CodeForgeContract_RemoteEngine runs the code-forge contract with the
// Fake's Connector in a child connector-host.
func TestFake_CodeForgeContract_RemoteEngine(t *testing.T) {
	forge.UseRemoteSeam(t, func() *exec.Cmd { return fixturebuild.ConnectorHostCmd(t) })
	forgetest.RunCodeForgeContract(t, newFakeCodeForgeHarness())
}
