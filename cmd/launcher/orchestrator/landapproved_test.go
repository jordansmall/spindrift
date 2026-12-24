package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// landApprovedFixture builds a repo where the reviewed anchor is one commit on
// top of the original base, the base then advanced, and the land pass reset onto
// the advanced base and added a land commit. Tests re-apply the anchor as needed.
type landApprovedFixture struct {
	dir, anchor, landHead, landBase string
}

func writeCommit(t *testing.T, dir, name, content, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutputT(t, dir, "add", name)
	gitOutputT(t, dir, "commit", "-m", msg)
}

func newLandApprovedFixture(t *testing.T, conflict bool) landApprovedFixture {
	t.Helper()
	dir := t.TempDir()
	gitOutputT(t, dir, "init", "-b", "main")
	gitOutputT(t, dir, "config", "user.email", "orchestrator-test@example.com")
	gitOutputT(t, dir, "config", "user.name", "Orchestrator Test")
	writeCommit(t, dir, "shared.txt", "one\n", "init")

	gitOutputT(t, dir, "checkout", "-b", "work")
	writeCommit(t, dir, "other-anchor.txt", "approved\n", "approved work")
	if conflict {
		writeCommit(t, dir, "shared.txt", "approved\n", "approved edit")
	}
	anchor := gitOutputT(t, dir, "rev-parse", "HEAD")

	// Base advances; the land pass rebases onto it and adds a land commit.
	gitOutputT(t, dir, "checkout", "main")
	if conflict {
		writeCommit(t, dir, "shared.txt", "base\n", "base edit")
	} else {
		writeCommit(t, dir, "base-new.txt", "base\n", "base advance")
	}
	gitOutputT(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitOutputT(t, dir, "checkout", "work")
	gitOutputT(t, dir, "reset", "--hard", "origin/main")
	writeCommit(t, dir, "land.txt", "land\n", "land delta")
	return landApprovedFixture{
		dir:      dir,
		anchor:   anchor,
		landHead: gitOutputT(t, dir, "rev-parse", "HEAD"),
		landBase: gitOutputT(t, dir, "rev-parse", "origin/main"),
	}
}

func TestLandApprovedCommitDropsLandDelta(t *testing.T) {
	f := newLandApprovedFixture(t, false)
	// The land pass re-applied the anchor's work onto base before its own commit.
	gitOutputT(t, f.dir, "reset", "--hard", "origin/main")
	gitOutputT(t, f.dir, "cherry-pick", f.anchor)
	writeCommit(t, f.dir, "land.txt", "land\n", "land delta")
	landHead := gitOutputT(t, f.dir, "rev-parse", "HEAD")

	head, reason := landApprovedCommit(f.dir, f.anchor, "main")
	if reason != "" {
		t.Fatalf("reason = %q, want empty", reason)
	}
	if got := gitOutputT(t, f.dir, "rev-parse", "HEAD"); got != head || head == landHead {
		t.Fatalf("HEAD = %s, returned %s, landHead %s", got, head, landHead)
	}
	if got := gitOutputT(t, f.dir, "merge-base", "HEAD", "origin/main"); got != f.landBase {
		t.Errorf("merge-base = %s, want land base %s", got, f.landBase)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "land.txt")); err == nil {
		t.Error("land.txt survived; the land commit should be dropped")
	}
	for _, name := range []string{"other-anchor.txt", "base-new.txt"} {
		if _, err := os.Stat(filepath.Join(f.dir, name)); err != nil {
			t.Errorf("%s missing after landing the approved commit: %v", name, err)
		}
	}
}

func TestLandApprovedCommitConflictRestoresLandHead(t *testing.T) {
	f := newLandApprovedFixture(t, true)

	_, reason := landApprovedCommit(f.dir, f.anchor, "main")
	if !strings.Contains(reason, "rebasing the approved commit") {
		t.Fatalf("reason = %q, want a rebase-failure reason", reason)
	}
	if got := gitOutputT(t, f.dir, "rev-parse", "HEAD"); got != f.landHead {
		t.Errorf("HEAD = %s, want land head %s", got, f.landHead)
	}
	if _, err := os.Stat(filepath.Join(f.dir, ".git", "rebase-merge")); err == nil {
		t.Error("rebase left in progress")
	}
	if st := gitOutputT(t, f.dir, "status", "--porcelain"); st != "" {
		t.Errorf("worktree dirty after restore: %q", st)
	}
}

func TestLandApprovedCommitAnchorEqualsHead(t *testing.T) {
	f := newLandApprovedFixture(t, false)
	head, reason := landApprovedCommit(f.dir, f.landHead, "main")
	if head != "" || !strings.Contains(reason, "equals the land head") {
		t.Fatalf("head=%q reason=%q", head, reason)
	}
}

func TestLandApprovedCommitBadAnchor(t *testing.T) {
	f := newLandApprovedFixture(t, false)
	missing := strings.Repeat("a", 40)
	for _, anchor := range []string{"", "not-a-sha", missing} {
		head, reason := landApprovedCommit(f.dir, anchor, "main")
		if head != "" || !strings.Contains(reason, "anchor") {
			t.Errorf("anchor %q: head=%q reason=%q", anchor, head, reason)
		}
		if got := gitOutputT(t, f.dir, "rev-parse", "HEAD"); got != f.landHead {
			t.Errorf("anchor %q moved HEAD to %s", anchor, got)
		}
	}
}

func TestLandApprovedCommitUnresolvableBase(t *testing.T) {
	f := newLandApprovedFixture(t, false)
	gitOutputT(t, f.dir, "update-ref", "-d", "refs/remotes/origin/main")
	head, reason := landApprovedCommit(f.dir, f.anchor, "nosuch")
	if head != "" || !strings.Contains(reason, "resolve the base branch") {
		t.Fatalf("head=%q reason=%q", head, reason)
	}
}
