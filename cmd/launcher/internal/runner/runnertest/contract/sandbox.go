package contract

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/fixturebuild"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

// SandboxRuntimes are the operator-facing runtimes an OCI adapter renders a
// Connector sandbox for: the oci family's own runtime row.
var SandboxRuntimes = runner.OCI.Runtimes

// SandboxRender asserts the isolation of the argv an OCI adapter renders to
// start a Connector sandbox for each runtime in SandboxRuntimes. argvFor
// returns the argv after the CLI name.
func SandboxRender(t *testing.T, argvFor func(t *testing.T, runtime string) []string) {
	for _, rt := range SandboxRuntimes {
		t.Run(rt, func(t *testing.T) {
			argv := argvFor(t, rt)
			if len(argv) == 0 || argv[0] != "run" {
				t.Fatalf("argv = %v, want it to start with run", argv)
			}
			for _, v := range runner.SandboxViolations(argv) {
				t.Errorf("sandbox argv %v: %s", argv, v)
			}
		})
	}
}

// SandboxHarness builds the Runner SandboxLifecycle starts a Connector sandbox
// on.
type SandboxHarness interface {
	// Sandbox returns a Runner whose StartConnectorSandbox of name runs the real
	// connector-host with its stdio attached, and lists name as running until
	// Kill(name) or the host's exit.
	Sandbox(t *testing.T, name string) runner.Runner
}

// SandboxLifecycle runs the Connector sandbox's start, call and stop scenario
// against h: a Connector loaded into the sandboxed host answers a call, and
// stopping the sandbox ends the host and removes the name.
func SandboxLifecycle(t *testing.T, h SandboxHarness) {
	name := runner.ConnectorSandboxPrefix + "contract"
	r := h.Sandbox(t, name)
	assertSandboxListed(t, r, name, false)

	sb, err := r.StartConnectorSandbox(name)
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	runnertest.Eventually(t, settleTimeout, "sandbox listed as running", func() bool {
		names, err := r.ListRunning()
		return err == nil && slices.Contains(names, name)
	})

	hello, cancel := context.WithTimeout(context.Background(), runReturnTimeout)
	defer cancel()
	s, err := connectorhost.NewSessions(hello, sb.Stdout, sb.Stdin, func() { _ = r.Kill(name) }, sb.Wait)
	if err != nil {
		t.Fatalf("NewSessions over the sandbox: %v (stderr: %s)", err, sb.Stderr())
	}
	dir, err := fixturebuild.ConnectorDir()
	if err != nil {
		t.Fatal(err)
	}
	wasm, err := os.ReadFile(filepath.Join(dir, "call.wasm"))
	if err != nil {
		t.Fatal(err)
	}
	// Unbounded: the host interprets the module, which on a loaded CI runner
	// takes well past runReturnTimeout; go test's -timeout backstops a hang.
	ctx := context.Background()
	c, err := s.Load(ctx, wasm)
	if err != nil {
		t.Fatalf("Load into the sandbox: %v", err)
	}
	var out string
	if err := c.Call(ctx, "echo", "ping", &out); err != nil || out != "ping" {
		t.Errorf("echo through the sandbox = %q, %v, want ping", out, err)
	}

	if err := s.Close(ctx); err != nil {
		t.Errorf("Sessions Close = %v, want a sandbox that exits cleanly", err)
	}
	if err := r.Kill(name); err != nil {
		t.Errorf("Kill of a stopped sandbox: got %v, want nil", err)
	}
	runnertest.Eventually(t, settleTimeout, "sandbox gone from ListRunning", func() bool {
		names, err := r.ListRunning()
		return err == nil && !slices.Contains(names, name)
	})
}

// SandboxPrepareHarness builds the family's build-time Connector sandbox
// preparation (runner.Strategy.EnsureConnectorSandbox) over a sandbox that is
// not ready yet.
type SandboxPrepareHarness interface {
	// Unready returns prepare, the family's hook run against a document whose
	// Connector sandbox is absent, and ready, which reports whether the sandbox
	// can now start without realizing anything.
	Unready(t *testing.T) (prepare func() error, ready func() bool)
}

// SandboxPrepare asserts the hook makes an absent Connector sandbox ready, and
// stays a no-op once it is.
func SandboxPrepare(t *testing.T, h SandboxPrepareHarness) {
	prepare, ready := h.Unready(t)
	if ready() {
		t.Fatal("the harness's sandbox is ready before the hook ran")
	}
	if err := prepare(); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if !ready() {
		t.Fatal("the Connector sandbox is not ready after the hook ran")
	}
	if err := prepare(); err != nil {
		t.Errorf("prepare of a ready sandbox: %v, want nil", err)
	}
}

// SandboxNoBuildHarness builds a Connector sandbox start under --no-build over
// a sandbox that is not ready.
type SandboxNoBuildHarness interface {
	// Unbuilt returns start, StartConnectorSandbox on a Runner configured with
	// NoBuild whose Connector sandbox is absent, and built, which reports
	// whether anything has since been realized or loaded.
	Unbuilt(t *testing.T) (start func() error, built func() bool)
}

// SandboxNoBuild asserts a start under --no-build with the sandbox absent
// fails, naming --no-build and `spindrift build`, and realizes or loads nothing.
func SandboxNoBuild(t *testing.T, h SandboxNoBuildHarness) {
	start, built := h.Unbuilt(t)
	err := start()
	if err == nil {
		t.Fatal("StartConnectorSandbox under --no-build with the sandbox absent: got nil, want an error")
	}
	for _, want := range []string{"--no-build", "spindrift build"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if built() {
		t.Error("--no-build realized or loaded the Connector sandbox")
	}
}

// ReadinessHarness builds a Runner over a Box and a Connector sandbox that are
// each present or absent.
type ReadinessHarness interface {
	Runner(t *testing.T, boxPresent, sandboxPresent bool) runner.Runner
}

// Readiness asserts IsReady, which never builds, passes only when both the Box
// and the Connector sandbox are present.
func Readiness(t *testing.T, h ReadinessHarness) {
	for _, box := range []bool{true, false} {
		for _, sandbox := range []bool{true, false} {
			err := h.Runner(t, box, sandbox).IsReady()
			if want := box && sandbox; (err == nil) != want {
				t.Errorf("IsReady with box present=%v, sandbox present=%v: got %v, want ready=%v", box, sandbox, err, want)
			}
		}
	}
}

// OrphanHarness is a SandboxHarness that can also model a restarted Launcher.
type OrphanHarness interface {
	SandboxHarness
	// Fresh returns a Runner over the backend of the last Sandbox result but
	// holding none of its in-memory state.
	Fresh(t *testing.T) runner.Runner
}

// SandboxOrphan asserts a sandbox left running by a Launcher that died (its
// stdin never closed, its in-memory handle gone) is found by name through a
// fresh Runner's ListRunning and stopped by its Kill: what the orphan sweep
// relies on.
func SandboxOrphan(t *testing.T, h OrphanHarness) {
	name := runner.ConnectorSandboxPrefix + "orphan"
	sb, err := h.Sandbox(t, name).StartConnectorSandbox(name)
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	t.Cleanup(func() { _ = sb.Stdin.Close() })

	fresh := h.Fresh(t)
	runnertest.Eventually(t, settleTimeout, "orphan listed by a fresh runner", func() bool {
		names, err := fresh.ListRunning()
		return err == nil && slices.Contains(names, name)
	})
	if err := fresh.Kill(name); err != nil {
		t.Fatalf("Kill of an orphan from a fresh runner: got %v, want nil", err)
	}
	exited := make(chan struct{})
	go func() { _ = sb.Wait(); close(exited) }()
	select {
	case <-exited:
	case <-time.After(settleTimeout):
		t.Fatal("orphan's host process still running after Kill")
	}
	runnertest.Eventually(t, settleTimeout, "orphan gone from the fresh runner's ListRunning", func() bool {
		names, err := fresh.ListRunning()
		return err == nil && !slices.Contains(names, name)
	})
}

func assertSandboxListed(t *testing.T, r runner.Runner, name string, want bool) {
	t.Helper()
	names, err := r.ListRunning()
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if got := slices.Contains(names, name); got != want {
		t.Errorf("ListRunning = %v: contains %q = %v, want %v", names, name, got, want)
	}
}

// BwrapSandboxRender asserts the isolation of the argv a bwrap adapter renders
// to start a Connector sandbox whose connector-host package is host. argv is
// the whole argv after the bwrap binary.
func BwrapSandboxRender(t *testing.T, argv []string, host string) {
	t.Helper()
	for _, v := range runner.BwrapSandboxViolations(argv, host) {
		t.Errorf("sandbox argv %v: %s", argv, v)
	}
}
