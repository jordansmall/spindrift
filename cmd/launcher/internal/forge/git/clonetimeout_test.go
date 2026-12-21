package git

import (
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
	h := newBundleRelayHarness(t)
	outbox := h.SeedBundle(ref)
	g := NewGitClient(h.repo.Bare, "main", "Test Bot", "bot@example.com",
		WithCloneTimeout(200*time.Millisecond)).(forge.BundleRelay)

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
	t.Cleanup(func() {
		if pid := testutil.RecordedPid(pidFile); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	done := make(chan error, 1)
	go func() { done <- g.RelayBundle(outbox, ref) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "git clone ") || !strings.Contains(err.Error(), "timed out after 200ms") {
			t.Fatalf("error = %v, want one naming the clone and the timeout's duration", err)
		}
	case <-time.After(20 * time.Second):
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
}
