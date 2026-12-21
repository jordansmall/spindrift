package connectorforge_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorforge/connectorforgetest"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/testutil"
)

// Serial: it puts a git shim on PATH via t.Setenv and shrinks a package var.
func TestHostCloneIsBoundedAndKillsTheWholeProcessGroup(t *testing.T) {
	const ref = "agent/issue-9004"
	cases := []struct {
		name string
		// prep runs before the git shim goes on PATH and returns the call to bound.
		prep func(t *testing.T, h *connectorforgetest.HostMediationHarness) func() error
	}{
		{"relay bundle", func(t *testing.T, h *connectorforgetest.HostMediationHarness) func() error {
			outbox := h.SeedBundle(ref)
			return func() error { return h.Capabilities().BundleRelay.RelayBundle(outbox, ref) }
		}},
		{"commit subjects", func(t *testing.T, h *connectorforgetest.HostMediationHarness) func() error {
			outbox := h.SeedBundle(ref)
			return func() error {
				_, err := h.Capabilities().BundleCommitSubjects.CommitSubjects(outbox, "main", ref)
				return err
			}
		}},
		{"push branch", func(t *testing.T, h *connectorforgetest.HostMediationHarness) func() error {
			src := t.TempDir()
			forgetest.Run(t, "", "clone", h.Repo.Bare, src)
			forgetest.Run(t, src, "checkout", "-b", "work")
			forgetest.WriteFile(t, filepath.Join(src, "feature.txt"), "feature\n")
			forgetest.Run(t, src, "add", "feature.txt")
			forgetest.Run(t, src, "commit", "-m", "feature")
			return func() error {
				return h.Capabilities().BranchPusher.PushBranch(src, "work", "agent/issue-9005", "main")
			}
		}},
		{"seed mirror", func(t *testing.T, h *connectorforgetest.HostMediationHarness) func() error {
			return func() error {
				return h.Capabilities().MirrorSeeder.SeedMirror(filepath.Join(t.TempDir(), "mirror"))
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer connectorforge.SetCloneTimeout(200 * time.Millisecond)()
			h := connectorforgetest.NewHostMediation(t)
			call := tc.prep(t, h)

			// The shim's clone leaves a transport-like child holding the output
			// pipe, then blocks, as a stalled ssh clone would.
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
			start := time.Now()
			go func() { done <- call() }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "timed out after 200ms") || !strings.Contains(err.Error(), tc.name) {
					t.Fatalf("error = %v, want one naming %q and the timeout's duration", err, tc.name)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("a stalled host clone was never bounded")
			}
			if d := time.Since(start); d > 15*time.Second {
				t.Errorf("clone took %s to fail, want it cut off near its deadline", d)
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
