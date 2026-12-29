package gitexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/testutil"
)

type fixedToken string

func (f fixedToken) Value() string { return string(f) }

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// bareWithTwoBranches returns a bare repository holding main, other and a tag.
func bareWithTwoBranches(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	runGit(t, work, "init", "-q", "-b", "main")
	runGit(t, work, "commit", "-q", "--allow-empty", "-m", "base")
	runGit(t, work, "tag", "v1")
	runGit(t, work, "checkout", "-q", "-b", "other")
	runGit(t, work, "commit", "-q", "--allow-empty", "-m", "other")
	runGit(t, work, "checkout", "-q", "main")
	bare := filepath.Join(t.TempDir(), "src.git")
	runGit(t, work, "clone", "-q", "--bare", work, bare)
	return bare
}

func TestRemoteCloneShapes(t *testing.T) {
	src := bareWithTwoBranches(t)
	// Without --depth both shapes fetch every branch, so they leave the same refs.
	for name, shape := range map[string]CloneShape{"plain": ClonePlain, "all branches": CloneAllBranches} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "clone")
			if err := NewRemote("test", src, Credential{}, time.Minute).Clone("clone it", dir, shape); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
				t.Errorf("no worktree checkout: %v", err)
			}
			if got := runGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
				t.Errorf("HEAD = %q, want main", got)
			}
			for _, ref := range []string{"refs/remotes/origin/main", "refs/remotes/origin/other", "refs/tags/v1"} {
				runGit(t, dir, "rev-parse", "--verify", "--quiet", ref)
			}
			// Persisted so a later fetch in the clone cannot start a detached gc.
			for _, kv := range NoAutoMaintenanceConfig() {
				if got := runGit(t, dir, "config", "--local", "--get", kv[0]); got != kv[1] {
					t.Errorf("config %s = %q, want %q", kv[0], got, kv[1])
				}
			}
		})
	}
}

func TestRemoteBareCloneLeavesNoPinsInConfig(t *testing.T) {
	src := bareWithTwoBranches(t)
	dir := filepath.Join(t.TempDir(), "mirror.git")
	if err := NewRemote("test", src, Credential{}, time.Minute).BareClone("seed mirror", dir); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "config", "--get", "core.bare"); got != "true" {
		t.Errorf("core.bare = %q, want true", got)
	}
	for _, br := range []string{"main", "other"} {
		runGit(t, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+br)
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range NoAutoMaintenanceConfig() {
		if strings.Contains(string(cfg), kv[0]) {
			t.Errorf("mirror config persists %s:\n%s", kv[0], cfg)
		}
	}
}

func TestRemoteFailureNamesOpAndRedactsCredentials(t *testing.T) {
	const secret = "s3cr3t-token"
	url := "https://oauth2:" + secret + "@127.0.0.1:1/none.git"
	r := NewRemote("test", url, TokenCredential("oauth2", fixedToken(secret)), time.Minute)
	for name, call := range map[string]func() error{
		"clone": func() error { return r.Clone("fetch base", filepath.Join(t.TempDir(), "c"), ClonePlain) },
		"bare":  func() error { return r.BareClone("fetch base", filepath.Join(t.TempDir(), "b")) },
	} {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil || !strings.HasPrefix(err.Error(), "test: fetch base: git clone ") {
				t.Fatalf("error = %v, want one naming the caller and op", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaks the token: %v", err)
			}
		})
	}
}

// Serial: a git shim goes on PATH via t.Setenv.
func TestRemoteCloneIsBoundedAndKillsTheWholeProcessGroup(t *testing.T) {
	const secret = "s3cr3t-token"
	r := NewRemote("test", "https://oauth2:"+secret+"@example.invalid/r.git", TokenCredential("oauth2", fixedToken(secret)), 200*time.Millisecond)
	cases := map[string]func(dir string) error{
		"clone":      func(dir string) error { return r.Clone("stalled clone", dir, ClonePlain) },
		"all":        func(dir string) error { return r.Clone("stalled clone", dir, CloneAllBranches) },
		"bare clone": func(dir string) error { return r.BareClone("stalled clone", dir) },
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			// The shim leaves a transport-like child holding the output pipe,
			// then blocks, as a stalled ssh clone would.
			shimDir := t.TempDir()
			pidFile := filepath.Join(shimDir, "child.pid")
			script := "#!/bin/sh\nsleep 120 & echo $! > " + pidFile + "; wait\n"
			if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Cleanup(func() {
				if pid := testutil.RecordedPid(pidFile); pid > 0 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})

			done := make(chan error, 1)
			go func() { done <- call(filepath.Join(t.TempDir(), "dest")) }()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "stalled clone") {
					t.Fatalf("error = %v, want a deadline error naming the op", err)
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks the token: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("a stalled clone was never bounded")
			}
			pid := testutil.RecordedPid(pidFile)
			if pid == 0 {
				t.Fatal("the shim's clone child never recorded its pid")
			}
			for deadline := time.Now().Add(5 * time.Second); !testutil.PidGone(pid); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("clone child %d outlived the clone's deadline", pid)
				}
			}
		})
	}
}
