package local

import (
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
)

// localCodeForgeHarness runs the CodeForge contract against a real bare git repo
// standing in for the Accumulation repo, the local adapter's production shape, so
// Merge and Rebase exercise real git plumbing, including real merge and rebase
// conflicts.
type localCodeForgeHarness struct {
	t      *testing.T
	repo   *forgetest.GitRepoFixture
	parent SanitizedParent
	cf     forge.CodeForge
}

func newLocalCodeForgeHarness(t *testing.T) *localCodeForgeHarness {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "Test Bot")
	t.Setenv("GIT_AUTHOR_EMAIL", "bot@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test Bot")
	t.Setenv("GIT_COMMITTER_EMAIL", "bot@example.com")

	parent := ResolveParent("1694", "")
	repo := forgetest.NewGitRepoFixture(t, IntegrationBranch(parent))
	return &localCodeForgeHarness{
		t:      t,
		repo:   repo,
		parent: parent,
		cf:     NewLocalCodeForge(repo.Bare, IntegrationBranch(parent), parent, "Test Bot", "bot@example.com"),
	}
}

func (h *localCodeForgeHarness) Forge() forge.CodeForge { return h.cf }

func (h *localCodeForgeHarness) Unreachable() forge.CodeForge {
	return NewLocalCodeForge(filepath.Join(h.t.TempDir(), "does-not-exist.git"), IntegrationBranch(h.parent), h.parent, "Test Bot", "bot@example.com")
}

func (h *localCodeForgeHarness) BranchForge() forge.CodeForge { return h.cf }

func (h *localCodeForgeHarness) LacksBranchDeleter() {}

func (h *localCodeForgeHarness) BranchPrefix() string { return "agent/issue-" }

func (h *localCodeForgeHarness) IsPushOnly() {}

func (h *localCodeForgeHarness) branchName(num string) string { return h.BranchPrefix() + num }

func (h *localCodeForgeHarness) SeedLandable(num string) string {
	branch := h.branchName(num)
	h.repo.SeedBranch(branch, num)
	return branch
}

func (h *localCodeForgeHarness) AdvanceBase() { h.repo.AdvanceBase() }

func (h *localCodeForgeHarness) Landed(num string) bool { return h.repo.Landed(num) }

func (h *localCodeForgeHarness) Rebased(num string) bool { return h.repo.Rebased(h.branchName(num)) }

func (h *localCodeForgeHarness) FailNextMerge(ref string) {
	h.repo.ConflictBase(strings.TrimPrefix(ref, h.BranchPrefix()))
}

func (h *localCodeForgeHarness) FailNextRebase(ref string) {
	h.repo.ConflictBase(strings.TrimPrefix(ref, h.BranchPrefix()))
}

func (h *localCodeForgeHarness) Parent() string { return h.parent.String() }

// Scope implements forgetest.LandingHarness (issue #2151). It pairs the
// harness's parent with the Integration branch the local adapter renders, so
// LandingContained checks containment against the branch MarkLanded merged onto.
func (h *localCodeForgeHarness) Scope() forge.SeedScope {
	return forge.NewSeedScope(h.parent.String(), IntegrationBranch(h.parent))
}

// MarkLanded implements forgetest.LandingHarness (issue #1809). It merges num's
// seeded branch for real and resolves the landed IntegrationRef through the same
// forge.LandingRef path production's post-merge upgrade uses.
func (h *localCodeForgeHarness) MarkLanded(num string) string {
	h.t.Helper()
	branch := h.branchName(num)
	if err := h.cf.Merge(branch); err != nil {
		h.t.Fatalf("Merge(%q): %v", branch, err)
	}
	landing, err := h.cf.(forge.LandingRef).LandingRef()
	if err != nil {
		h.t.Fatalf("LandingRef: %v", err)
	}
	return landing
}

func TestLocalCodeForge_CodeForgeContract(t *testing.T) {
	forgetest.RunCodeForgeContract(t, newLocalCodeForgeHarness(t))
}

func TestLocalCodeForge_BranchContract(t *testing.T) {
	forgetest.RunBranchContract(t, newLocalCodeForgeHarness(t))
}
