package git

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

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/testutil"
)

// Serial: it puts a git shim on PATH via t.Setenv.
func TestRelayBundleCloneKillsTheWholeProcessGroup(t *testing.T) {
	const ref = "agent/issue-9004"
	const timeout = 200 * time.Millisecond
	h := newBundleRelayHarness(t)
	outbox := h.SeedBundle(ref)
	g := NewGitClient(h.repo.Bare, "main", "Test Bot", "bot@example.com",
		WithCloneTimeout(timeout)).(forge.BundleRelay)

	// The shim's clone leaves a transport-like child holding the output pipe,
	// then blocks, as a stalled ssh clone would.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	pidFile := filepath.Join(shimDir, "child.pid")
	script := "#!/bin/sh\n" +
		"case \"$*\" in *\" clone \"*|\"clone \"*)\n" +
		"  sleep 120 & echo $! > " + pidFile + "; wait;;\n" +
		"esac\n" +
		"exec " + realGit + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	assertGroupKilledOnDeadline(t, pidFile, timeout, context.DeadlineExceeded, func() error { return g.RelayBundle(outbox, ref) }, "git clone ")
}

// assertGroupKilledOnDeadline fails unless call returns within 20s an error
// wrapping wantIs and naming timeout (plus any wantSubstrings), and the shim's
// recorded child is gone within 5s afterwards.
func assertGroupKilledOnDeadline(t *testing.T, pidFile string, timeout time.Duration, wantIs error, call func() error, wantSubstrings ...string) {
	t.Helper()
	t.Cleanup(func() {
		if pid := testutil.RecordedPid(pidFile); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, wantIs) {
			t.Fatalf("error = %v, want one wrapping %v", err, wantIs)
		}
		for _, sub := range append([]string{"timed out after " + timeout.String()}, wantSubstrings...) {
			if !strings.Contains(err.Error(), sub) {
				t.Fatalf("error = %v, want it to contain %q", err, sub)
			}
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a stalled git call was never bounded")
	}
	pid := testutil.RecordedPid(pidFile)
	if pid == 0 {
		t.Fatal("the shim never recorded its child pid")
	}
	for deadline := time.Now().Add(5 * time.Second); !testutil.PidGone(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d outlived the call's deadline", pid)
		}
	}
}

// stallingGitClient returns a client bounded by timeout whose git shim stalls
// on sub with a recorded child, plus the file that child's pid lands in.
func stallingGitClient(t *testing.T, sub string, timeout time.Duration) (*gitClient, string) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	installGitShim(t, sub, "sleep 120 & echo $! > '"+pidFile+"'; wait")
	g := NewGitClient("/nonexistent/remote.git", "main", "Test Bot", "bot@example.com",
		WithOpTimeout(timeout)).(*gitClient)
	return g, pidFile
}

// Serial: it puts a git shim on PATH via t.Setenv.
func TestLsRemoteCallsKillTheWholeProcessGroup(t *testing.T) {
	const timeout = 200 * time.Millisecond
	// Probe maps every ls-remote failure to ErrRepoNotFound and does not wrap
	// the deadline error; BranchExists does.
	for _, tc := range []struct {
		name   string
		wantIs error
		call   func(g *gitClient) error
	}{
		{"Probe", forge.ErrRepoNotFound, func(g *gitClient) error { _, err := g.Probe(); return err }},
		{"BranchExists", context.DeadlineExceeded, func(g *gitClient) error {
			_, err := g.BranchExists("agent/issue-1")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, pidFile := stallingGitClient(t, "ls-remote", timeout)
			assertGroupKilledOnDeadline(t, pidFile, timeout, tc.wantIs, func() error { return tc.call(g) })
		})
	}
}

// Serial: it puts a git shim on PATH via t.Setenv.
func TestRunGitKillsTheWholeProcessGroup(t *testing.T) {
	const timeout = 200 * time.Millisecond
	g, pidFile := stallingGitClient(t, "fetch", timeout)
	gitIn := func(ctx context.Context, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "git", args...)
	}
	assertGroupKilledOnDeadline(t, pidFile, timeout, context.DeadlineExceeded, func() error { return g.runGit(gitIn, "fetch", "origin", "x") })
}
