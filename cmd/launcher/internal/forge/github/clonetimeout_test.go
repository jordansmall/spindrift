package github

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/testutil"
)

// Serial: it puts a git shim on PATH via t.Setenv and shrinks a package var.
func TestHostCloneIsBoundedAndKillsTheWholeProcessGroup(t *testing.T) {
	const url = "https://github.com/o/r.git"
	cases := []struct {
		name   string
		wantOp string
		call   func(g *coreGit, dir string) error
	}{
		{"rebase", "github: rebase: git clone", func(g *coreGit, _ string) error { return g.Rebase("agent/issue-9004") }},
		{"seed mirror", "github: seed mirror: git clone", func(g *coreGit, dir string) error { return g.seedMirror(dir) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			old := cloneTimeout
			cloneTimeout = 200 * time.Millisecond
			t.Cleanup(func() { cloneTimeout = old })

			// The shim's clone leaves a transport-like child holding the output
			// pipe, then blocks, as a stalled ssh clone would. The mirror seed
			// puts -c pins before clone, so match it anywhere in the args.
			shimDir := t.TempDir()
			pidFile := filepath.Join(shimDir, "child.pid")
			script := "#!/bin/sh\n" +
				"case \"$*\" in *\" clone \"*|\"clone \"*)\n" +
				"  sleep 120 & echo $! > " + pidFile + "; wait;;\n" +
				"esac\n" +
				"exit 99\n"
			if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Cleanup(func() {
				if pid := testutil.RecordedPid(pidFile); pid > 0 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})

			g := &coreGit{e: &execClient{baseBranch: "main"}, cloneURL: url}
			done := make(chan error, 1)
			go func() { done <- tc.call(g, filepath.Join(t.TempDir(), "dest")) }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), tc.wantOp) || !strings.Contains(err.Error(), "timed out after 200ms") {
					t.Fatalf("error = %v, want one naming %q and the timeout's duration", err, tc.wantOp)
				}
				if errors.Is(err, forge.ErrTransientPushFailure) {
					t.Errorf("error = %v, want a plain failure settle reads as a failed sync", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("a stalled host clone was never bounded")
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
