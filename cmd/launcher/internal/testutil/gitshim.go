package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// InstallGitShim puts a "git" shim ahead of the real one on PATH. On a
// non-abort `git ... <subcommand> ...` it runs action, a shell snippet, then
// passes through to the real git; every other subcommand passes straight
// through, so a test can stall any one step, even a local one, deterministically.
// It uses t.Setenv, so the test is serial; shims stack, the latest installed
// running first.
func InstallGitShim(t *testing.T, subcommand, action string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up real git: %v", err)
	}
	shimDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"sub=; skip=0\n" +
		"for a; do\n" +
		"  if [ $skip = 1 ]; then skip=0; continue; fi\n" +
		"  case $a in -C|-c) skip=1;; *) sub=$a; break;; esac\n" +
		"done\n" +
		"case \" $*\" in *\" --abort\"*) sub=;; esac\n" +
		"if [ \"$sub\" = \"" + subcommand + "\" ]; then\n" +
		"  " + action + "\n" +
		"fi\n" +
		"exec " + realGit + " \"$@\"\n"
	shim := filepath.Join(shimDir, "git")
	WriteFixture(t, shimDir, "git", script)
	if err := os.Chmod(shim, 0o755); err != nil {
		t.Fatalf("chmod git shim: %v", err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// InstallStalledGitShim makes `git <subcommand>` leave a transport-like child
// holding the output pipe and then block, as a stalled ssh operation would. It
// returns the file the child's pid lands in, and SIGKILLs that child at
// cleanup so a missed group kill cannot leak a sleeper.
func InstallStalledGitShim(t *testing.T, subcommand string) (pidFile string) {
	t.Helper()
	pidFile = filepath.Join(t.TempDir(), "child.pid")
	InstallGitShim(t, subcommand, "sleep 120 & echo $! > '"+pidFile+"'; wait")
	t.Cleanup(func() {
		if pid := RecordedPid(pidFile); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return pidFile
}

// RunBounded runs call and returns its error, failing the test if call has not
// returned within ceiling: a ceiling well above the timeout under test, so a
// missing bound fails fast instead of hanging until the suite times out.
func RunBounded(t *testing.T, ceiling time.Duration, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(ceiling):
		t.Fatalf("a stalled git step was not bounded within %v", ceiling)
		return nil
	}
}

// RequireChildKilled fails the test unless the child a stalled shim recorded
// in pidFile is gone: the deadline must kill the whole process group, not only
// git.
func RequireChildKilled(t *testing.T, pidFile string) {
	t.Helper()
	pid := RecordedPid(pidFile)
	if pid == 0 {
		t.Fatal("the shim's child never recorded its pid")
	}
	for deadline := time.Now().Add(5 * time.Second); !PidGone(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d outlived the operation's deadline", pid)
		}
	}
}
