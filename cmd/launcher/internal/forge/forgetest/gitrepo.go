package forgetest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/gitexec"
)

// GitRepoFixture backs CodeForgeHarness implementations with a real bare git
// repo, so the git and github adapters share the same plumbing.
type GitRepoFixture struct {
	t *testing.T
	// Bare is the bare repo's filesystem path, the remote every clone in this
	// fixture and the adapter under test push to and pull from.
	Bare string
	base string
}

// NewGitRepoFixture creates a bare repo with a single base branch (one
// commit, "base.txt").
func NewGitRepoFixture(t *testing.T, base string) *GitRepoFixture {
	t.Helper()
	dir := t.TempDir()
	bare := filepath.Join(dir, "origin.git")
	work := filepath.Join(dir, "work")

	g := &GitRepoFixture{t: t, Bare: bare, base: base}
	g.run("", "init", "--bare", bare)
	// A detached `git gc --auto` can still be repacking when t.TempDir()'s
	// RemoveAll runs ("directory not empty"). Pushes gc via git-receive-pack,
	// which obeys receive.autogc rather than gc.auto, so disable both.
	g.run(bare, "config", "gc.auto", "0")
	g.run(bare, "config", "receive.autogc", "false")
	g.clone(work)
	g.run(work, "checkout", "-B", base)
	g.writeFile(filepath.Join(work, "base.txt"), "base\n")
	g.run(work, "add", "base.txt")
	g.run(work, "commit", "-m", "base")
	g.run(work, "push", "-u", "origin", base)
	return g
}

// clone disables auto-gc in the clone's config for the same RemoveAll race
// NewGitRepoFixture guards on the bare side. The knobs differ: a clone
// receives no pushes, but commit and fetch trigger `git maintenance`'s
// auto-run, which gc.auto alone does not cover.
func (g *GitRepoFixture) clone(work string) {
	g.t.Helper()
	g.run("", append(append([]string{"clone"}, gitexec.NoAutoMaintenance("--config")...), g.Bare, work)...)
}

func (g *GitRepoFixture) run(dir string, args ...string) {
	g.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		g.t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func (g *GitRepoFixture) writeFile(path, contents string) {
	g.t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

// SeedBranch creates branch off the base tip, one commit ahead, carrying a
// marker file unique to num, and pushes it.
func (g *GitRepoFixture) SeedBranch(branch, num string) {
	g.t.Helper()
	work := g.t.TempDir()
	g.clone(work)
	g.run(work, "checkout", g.base)
	g.run(work, "checkout", "-b", branch)
	g.writeFile(filepath.Join(work, "feature-"+num+".txt"), "feature\n")
	g.run(work, "add", "feature-"+num+".txt")
	g.run(work, "commit", "-m", "feature "+num)
	g.run(work, "push", "-u", "origin", branch)
}

// SeedRebaseOnlyConflict creates branch with two commits that rewrite
// base.txt (base -> middle -> final), then moves the base branch to the same
// final content. The branch's tree merges cleanly with base, but its first
// commit conflicts when replayed onto it, so a rebase fails where a merge
// does not.
func (g *GitRepoFixture) SeedRebaseOnlyConflict(branch string) {
	g.t.Helper()
	work := g.t.TempDir()
	g.clone(work)
	file := filepath.Join(work, "base.txt")
	g.run(work, "checkout", g.base)
	g.run(work, "checkout", "-b", branch)
	for _, content := range []string{"middle\n", "final\n"} {
		g.writeFile(file, content)
		g.run(work, "commit", "-am", "rewrite to "+strings.TrimSpace(content))
	}
	g.run(work, "push", "-u", "origin", branch)
	g.run(work, "checkout", g.base)
	g.writeFile(file, "final\n")
	g.run(work, "commit", "-am", "base rewrites to final")
	g.run(work, "push", "origin", g.base)
}

// AdvanceBranch commits onto branch's own tip and pushes it, as a fix pass
// does. AdvanceBase instead advances the base branch underneath it.
func (g *GitRepoFixture) AdvanceBranch(branch, marker string) {
	g.t.Helper()
	work := g.t.TempDir()
	g.clone(work)
	g.run(work, "checkout", branch)
	g.writeFile(filepath.Join(work, "advance-"+marker+".txt"), "advance\n")
	g.run(work, "add", "advance-"+marker+".txt")
	g.run(work, "commit", "-m", "advance "+marker)
	g.run(work, "push", "origin", branch)
}

// BranchSHA returns the commit SHA branch points to in the bare repo, the
// independent ground truth a HeadCommitSHA result is checked against.
func (g *GitRepoFixture) BranchSHA(branch string) string {
	g.t.Helper()
	out, err := exec.Command("git", "-C", g.Bare, "rev-parse", branch).Output()
	if err != nil {
		g.t.Fatalf("git -C %s rev-parse %s: %v", g.Bare, branch, err)
	}
	return strings.TrimSpace(string(out))
}

// AdvanceBase adds a new commit to the base branch, so every already-seeded
// branch is now behind it.
func (g *GitRepoFixture) AdvanceBase() {
	g.t.Helper()
	work := g.t.TempDir()
	g.clone(work)
	g.run(work, "checkout", g.base)
	g.writeFile(filepath.Join(work, "later.txt"), "later\n")
	g.run(work, "add", "later.txt")
	g.run(work, "commit", "-m", "advance base")
	g.run(work, "push", "origin", g.base)
}

// Landed reports whether num's marker file reached the base branch with the
// feature branch's own content. ConflictBase writes a same-named file onto
// base, so an existence check alone would mistake that for a merge.
func (g *GitRepoFixture) Landed(num string) bool {
	g.t.Helper()
	work := g.t.TempDir()
	g.clone(work)
	g.run(work, "checkout", g.base)
	got, err := os.ReadFile(filepath.Join(work, "feature-"+num+".txt"))
	return err == nil && string(got) == "feature\n"
}

// Rebased reports whether the base branch is an ancestor of ref, proving ref
// has incorporated the base branch's latest commit.
func (g *GitRepoFixture) Rebased(ref string) bool {
	g.t.Helper()
	work := g.t.TempDir()
	g.clone(work)
	cmd := exec.Command("git", "-C", work, "merge-base", "--is-ancestor", "origin/"+g.base, "origin/"+ref)
	return cmd.Run() == nil
}

// ConflictBase commits to base's copy of feature-<num>.txt so that a real
// merge or rebase with the seeded branch fails instead of succeeding.
func (g *GitRepoFixture) ConflictBase(num string) {
	g.t.Helper()
	work := g.t.TempDir()
	g.clone(work)
	g.run(work, "checkout", g.base)
	g.writeFile(filepath.Join(work, "feature-"+num+".txt"), "conflicting base change\n")
	g.run(work, "add", "feature-"+num+".txt")
	g.run(work, "commit", "-m", "conflicting base change")
	g.run(work, "push", "origin", g.base)
}
