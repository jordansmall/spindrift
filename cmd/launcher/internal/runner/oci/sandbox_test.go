package oci

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
	"spindrift.dev/launcher/internal/runner/runnertest/contract"
)

const (
	sandboxTag       = "spindrift-connector-sandbox:test"
	sandboxFlakeAttr = ".#packages.x86_64-linux.connector-sandbox-image"
	sandboxHex       = runnertest.SandboxImageHex
	sandboxID        = runnertest.SandboxImageID
)

// hostModeEnv makes the test binary serve the Connector host protocol instead
// of running tests (see TestMain), standing in for the sandbox image's
// connector-host entrypoint.
const hostModeEnv = "SPINDRIFT_TEST_CONNECTOR_HOST"

func sandboxArtifacts() inputdoc.OCIArtifacts {
	return inputdoc.OCIArtifacts{
		ImageTag:                     inputdoc.ValueOf("spindrift:test"),
		ConnectorSandboxImageTag:     inputdoc.ValueOf(sandboxTag),
		ConnectorSandboxImageArchive: inputdoc.ValueOf("/nix/store/sandbox-archive"),
		ConnectorSandboxImageDrv:     inputdoc.ValueOf("/nix/store/sandbox.drv"),
		ConnectorSandboxFlakeAttr:    inputdoc.ValueOf(sandboxFlakeAttr),
		NixBuilderImage:              inputdoc.ValueOf("docker.io/nixos/nix@sha256:abc"),
		NixVolume:                    inputdoc.ValueOf("spindrift-nix"),
		FlakeImageAttr:               inputdoc.ValueOf(".#packages.x86_64-linux.agent-image"),
	}
}

func sandboxAdapter(t *testing.T, runtime string) *ociAdapter {
	t.Helper()
	r, err := New(runner.Config{Runtime: runtime}, sandboxArtifacts(), runnertest.Lookup(nil), "")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return r.(*ociAdapter)
}

func TestSandboxRenderingContract(t *testing.T) {
	contract.SandboxRender(t, func(t *testing.T, rt string) []string {
		script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
			"image": {Stdout: sandboxID}, "run": {},
		})
		bin := t.TempDir()
		if err := os.Symlink(script, filepath.Join(bin, runner.BinaryFor(rt))); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		a := sandboxAdapter(t, rt)
		sb, err := a.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "render")
		if err != nil {
			t.Fatalf("StartConnectorSandbox: %v", err)
		}
		_ = sb.Stdin.Close()
		if err := sb.Wait(); err != nil {
			t.Fatalf("Wait: %v", err)
		}
		for i := 0; i < runnertest.CallCount(t, dir); i++ {
			if argv := runnertest.ReadCall(t, dir, i); argv[0] == "run" {
				if argv[len(argv)-1] != sandboxID || !slices.Contains(argv, "--pull=never") {
					t.Errorf("run argv does not pin image %q and never pull: %v", sandboxID, argv)
				}
				return argv
			}
		}
		t.Fatal("fake CLI recorded no run invocation")
		return nil
	})
}

// A Connector sandbox must never see the Box's network config.
func TestSandboxArgsIgnoreBoxNetwork(t *testing.T) {
	t.Setenv("PODMAN_NETWORK", "host")
	a := sandboxAdapter(t, "podman")
	a.network = runner.OCINetwork{Arg: "host"}
	a.pidsLimit, a.memoryLimit = "9999", "99g"
	args := a.buildSandboxArgs(runner.ConnectorSandboxPrefix+"x", sandboxID)
	if slices.Contains(args, "host") || slices.Contains(args, "--pids-limit=9999") || slices.Contains(args, "--memory=99g") {
		t.Errorf("sandbox argv took a Box knob: %v", args)
	}
}

// ociSandboxHarness runs the real connector-host as the fake CLI's `run`.
type ociSandboxHarness struct{ script string }

// Fresh is a second adapter over the same fake CLI, whose state files stand in
// for the container runtime's.
func (h *ociSandboxHarness) Fresh(t *testing.T) runner.Runner {
	t.Helper()
	r, err := New(runner.Config{Runtime: h.script}, sandboxArtifacts(), runnertest.Lookup(nil), "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (h *ociSandboxHarness) Sandbox(t *testing.T, name string) runner.Runner {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// $$ is the CLI's pid, which exec keeps for the host, so rm can end it and
	// the liveness probes can see it go.
	const live = `[ -e started ] && [ ! -e killed ] && kill -0 "$(cat pid)" 2>/dev/null`
	script, _ := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": {Stdout: sandboxID},
		"run":   {Shell: fmt.Sprintf("echo $$ > pid; touch started; exec env %s=1 %q", hostModeEnv, self)},
		"rm":    {Shell: `touch killed; kill -9 "$(cat pid)" 2>/dev/null; exit 0`},
		"inspect": {
			Stdout: inspectJSONStdout(t, "cid-1", "running", time.Now()),
			Shell:  live + ` || { echo 'Error: no such object: "` + name + `"' >&2; exit 1; }`,
		},
		"ps": {Stdout: name, Shell: live + " || exit 0"},
	})
	h.script = script
	return h.Fresh(t)
}

func TestOCI_ConnectorSandboxLifecycle(t *testing.T) {
	contract.SandboxLifecycle(t, &ociSandboxHarness{})
}

func TestOCI_ConnectorSandboxOrphan(t *testing.T) {
	contract.SandboxOrphan(t, &ociSandboxHarness{})
}

// serveHostMode is TestMain's branch that turns the test binary into the host.
func serveHostMode() {
	err := connectorhost.ServeSessions(context.Background(), os.Stdin, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connector-host:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// An absent sandbox image is realized and loaded the way the Box image is.
func TestStartConnectorSandbox_LoadsAbsentImage(t *testing.T) {
	redirectImageLockDir(t)
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": imageAfterLoad(), "load": {Shell: "touch loaded", Stdout: loadedStdout}, "tag": {}, "run": {},
	})
	nixScript, nixDir := runnertest.NewFakeCLI(t, runnertest.Call{})
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(_ string, args ...string) *exec.Cmd { return exec.Command(nixScript, args...) }

	r, err := New(runner.Config{Runtime: script}, sandboxArtifactsWithArchive(t), runnertest.Lookup(nil), "")
	if err != nil {
		t.Fatal(err)
	}
	sb, err := r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "load")
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	_ = sb.Stdin.Close()
	_ = sb.Wait()

	if got := runnertest.ReadCall(t, nixDir, 0); got[0] != "build" || !slices.Contains(got, "/nix/store/sandbox.drv^*") {
		t.Errorf("nix argv = %v, want a build of the sandbox drv", got)
	}
	var calls []string
	for i := 0; i < runnertest.CallCount(t, dir); i++ {
		calls = append(calls, strings.Join(runnertest.ReadCall(t, dir, i), " "))
	}
	want := []string{
		"image inspect --format {{.Id}} " + sandboxTag,
		"image inspect " + sandboxTag, // re-probe under the realize lock
		"load",
		"tag sha256:" + testConfigHex + " " + sandboxTag,
		"image inspect --format {{.Id}} " + sandboxTag,
	}
	for i, w := range want {
		if i >= len(calls) || calls[i] != w {
			t.Fatalf("runtime calls = %q, want prefix %q", calls, want)
		}
	}
}

func TestStartConnectorSandbox_NoImageInDocumentFailsClosed(t *testing.T) {
	r, err := New(runner.Config{Runtime: "podman"}, inputdoc.OCIArtifacts{}, runnertest.Lookup(nil), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "x"); err == nil {
		t.Fatal("StartConnectorSandbox with no sandbox image: got nil, want an error")
	}
}

// stubHostNix points the host `nix build` seam at a script that fails with
// stderr, returning the dir recording its calls.
func stubHostNix(t *testing.T, stderr string) string {
	t.Helper()
	script, dir := runnertest.NewFakeCLI(t, runnertest.Call{Exit: 1, Stderr: stderr})
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(_ string, args ...string) *exec.Cmd { return exec.Command(script, args...) }
	return dir
}

// With no Linux builder the sandbox image loads through the Nix builder
// container, as the Box image does, building the sandbox flake attr.
func TestStartConnectorSandbox_NoBuilderFallsBackToContainerBuild(t *testing.T) {
	redirectImageLockDir(t)
	checkout := gitCheckout(t)
	nixDir := stubHostNix(t, "error: a Linux system is required to build a Linux derivation")
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": imageAfterLoad(), "load": {Shell: "touch loaded", Stdout: loadedStdout}, "tag": {}, "run": {Shell: stageArchiveShell(t)},
	})
	r, err := New(runner.Config{Runtime: script}, sandboxArtifacts(), runnertest.Lookup(nil), checkout)
	if err != nil {
		t.Fatal(err)
	}

	sb, err := r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "nobuilder")
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	_ = sb.Stdin.Close()
	_ = sb.Wait()

	if got := runnertest.CallCount(t, nixDir); got != 1 {
		t.Errorf("host nix calls = %d, want 1", got)
	}
	var build, load, tag []string
	for i := 0; i < runnertest.CallCount(t, dir); i++ {
		argv := runnertest.ReadCall(t, dir, i)
		switch {
		case argv[0] == "run" && slices.Contains(argv, "spindrift-nix:/nix"):
			build = argv
		case argv[0] == "load":
			load = argv
		case argv[0] == "tag":
			tag = argv
		}
	}
	if build == nil {
		t.Fatal("no container build `run --rm -v spindrift-nix:/nix` recorded")
	}
	sh := build[len(build)-1]
	if !strings.Contains(sh, "build '"+sandboxFlakeAttr+"'") || strings.Contains(sh, "agent-image") {
		t.Errorf("container build command = %q, want a build of only %s", sh, sandboxFlakeAttr)
	}
	if !slices.Equal(load, []string{"load"}) {
		t.Errorf("load argv = %v, want a bare `load`", load)
	}
	if want := []string{"tag", "sha256:" + testConfigHex, sandboxTag}; !slices.Equal(tag, want) {
		t.Errorf("tag argv = %v, want %v", tag, want)
	}
}

// A genuine derivation error is not a missing builder: it fails the start
// without spending a container build.
func TestStartConnectorSandbox_GenuineNixFailureSkipsContainerBuild(t *testing.T) {
	redirectImageLockDir(t)
	stubHostNix(t, "error: builder for '/nix/store/x.drv' failed with exit code 1")
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{"image": {Exit: 1}})
	r, err := New(runner.Config{Runtime: script}, sandboxArtifacts(), runnertest.Lookup(nil), "/work")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "genuine")
	if err == nil {
		t.Fatal("StartConnectorSandbox: got nil, want the nix failure")
	}
	var exitErr *exec.ExitError
	if !strings.Contains(err.Error(), "Connector sandbox image") || !errors.As(err, &exitErr) {
		t.Errorf("error = %v, want it to name the Connector sandbox image and wrap the exit status", err)
	}
	for i := 0; i < runnertest.CallCount(t, dir); i++ {
		if argv := runnertest.ReadCall(t, dir, i); argv[0] != "image" {
			t.Errorf("runtime call %v after a genuine nix failure, want image inspects only", argv)
		}
	}
}

// A terminal Ctrl-C signals the Launcher's foreground process group; the
// sandbox client must sit in its own so it outlives that signal until the
// Launcher's own cleanup stops it (issue #7302).
func TestStartConnectorSandbox_OwnProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	script, _ := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": {Stdout: sandboxID},
		"run":   {Shell: fmt.Sprintf("echo $$ > %[1]s.tmp; mv %[1]s.tmp %[1]s; exec cat", pidFile)},
	})
	sb, err := sandboxAdapter(t, script).StartConnectorSandbox(runner.ConnectorSandboxPrefix + "pgrp")
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	t.Cleanup(func() { _ = sb.Stdin.Close(); _ = sb.Wait() })

	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if pid == 0 {
		t.Fatal("sandbox client never reported its pid")
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		t.Fatalf("Getpgid(%d): %v", pid, err)
	}
	if pgid == syscall.Getpgrp() {
		t.Errorf("sandbox client pgid %d is the Launcher's own; Ctrl-C would reach it before settle", pgid)
	}
}

// imageAfterLoad scripts `image`: absent until the fake `load` touches its
// marker, then reporting sandboxID.
func imageAfterLoad() runnertest.Call {
	return runnertest.Call{Shell: "[ -e loaded ] || exit 1", Stdout: sandboxID}
}

// The sandbox is started by image ID with pulling off; podman's bare-hex ID is
// normalised to the sha256: form the policy checks.
func TestStartConnectorSandbox_PinsTheImageIDAndNeverPulls(t *testing.T) {
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": {Stdout: sandboxHex}, "run": {},
	})
	sb, err := sandboxAdapter(t, script).StartConnectorSandbox(runner.ConnectorSandboxPrefix + "pin")
	if err != nil {
		t.Fatalf("StartConnectorSandbox: %v", err)
	}
	_ = sb.Stdin.Close()
	_ = sb.Wait()
	var run []string
	for i := 0; i < runnertest.CallCount(t, dir); i++ {
		if argv := runnertest.ReadCall(t, dir, i); argv[0] == "run" {
			run = argv
		}
	}
	if run == nil || run[len(run)-1] != sandboxID || !slices.Contains(run, "--pull=never") {
		t.Errorf("run argv = %v, want --pull=never and the image %s", run, sandboxID)
	}
}

// The reference the sandbox runs by must be one the runtime's own `run`
// resolves: nerdctl's {{.Id}} is the config digest, which `run` cannot find, so
// it is asked for the containerd target digest instead.
func TestStartConnectorSandbox_InspectsTheReferenceRunResolves(t *testing.T) {
	for _, tc := range []struct {
		runtime string
		inspect []string
	}{
		{"podman", []string{"--format", "{{.Id}}"}},
		{"docker", []string{"--format", "{{.Id}}"}},
		{"rancher", []string{"--mode=native", "--format", "{{.Image.Target.Digest}}"}},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
				"image": {Stdout: sandboxID}, "run": {},
			})
			bin := t.TempDir()
			if err := os.Symlink(script, filepath.Join(bin, runner.BinaryFor(tc.runtime))); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			sb, err := sandboxAdapter(t, tc.runtime).StartConnectorSandbox(runner.ConnectorSandboxPrefix + "ref")
			if err != nil {
				t.Fatalf("StartConnectorSandbox: %v", err)
			}
			_ = sb.Stdin.Close()
			_ = sb.Wait()
			var inspect, run []string
			for i := 0; i < runnertest.CallCount(t, dir); i++ {
				switch argv := runnertest.ReadCall(t, dir, i); argv[0] {
				case "image":
					inspect = argv
				case "run":
					run = argv
				}
			}
			want := append(append([]string{"image", "inspect"}, tc.inspect...), sandboxTag)
			if !slices.Equal(inspect, want) {
				t.Errorf("inspect argv = %v, want %v", inspect, want)
			}
			if run == nil || run[len(run)-1] != sandboxID {
				t.Errorf("run argv = %v, want it to end with %s", run, sandboxID)
			}
		})
	}
}

// A sandbox image still absent after realizing it fails the start naming the
// image; the runtime is never left to pull it.
func TestStartConnectorSandbox_ImageMissingAfterRealizeFails(t *testing.T) {
	redirectImageLockDir(t)
	nixScript, _ := runnertest.NewFakeCLI(t, runnertest.Call{})
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(_ string, args ...string) *exec.Cmd { return exec.Command(nixScript, args...) }
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": {Exit: 1}, "load": {Stdout: loadedStdout}, "tag": {}, "run": {},
	})
	r, err := New(runner.Config{Runtime: script}, sandboxArtifactsWithArchive(t), runnertest.Lookup(nil), "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "missing")
	if err == nil || !strings.Contains(err.Error(), sandboxTag) {
		t.Fatalf("StartConnectorSandbox error = %v, want one naming %s", err, sandboxTag)
	}
	for i := 0; i < runnertest.CallCount(t, dir); i++ {
		if argv := runnertest.ReadCall(t, dir, i); argv[0] == "run" {
			t.Errorf("runtime ran %v with the image absent", argv)
		}
	}
}

// With BUILDER_FALLBACK off, a missing Linux builder returns Nix's own error
// for the Box image and the Connector sandbox image alike, and the runtime
// sees only the image inspects realizeImage runs before deciding to build: no
// builder container starts and no "building the image inside" line prints.
func TestRealizeImage_FallbackOffMissingBuilder_ReturnsNixError(t *testing.T) {
	const noBuilder = "error: a Linux system is required to build a Linux derivation"
	cases := []struct {
		name    string
		label   string
		realize func(r runner.Runner) error
		capture func(*testing.T, func()) string
	}{
		{"box", "spindrift image", func(r runner.Runner) error { return r.EnsureReady() }, runnertest.CaptureStdoutDuring},
		{"sandbox", "Connector sandbox image", func(r runner.Runner) error {
			_, err := r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "off")
			return err
		}, runnertest.CaptureStderrDuring},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			redirectImageLockDir(t)
			nixDir := stubHostNix(t, noBuilder)
			script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{"image": {Exit: 1}})
			art := sandboxArtifacts()
			art.BuilderFallback = inputdoc.FlagOf(false)
			r, err := New(runner.Config{Runtime: script}, art, runnertest.Lookup(nil), "/work")
			if err != nil {
				t.Fatal(err)
			}

			var got error
			out := tc.capture(t, func() { got = tc.realize(r) })

			var exitErr *exec.ExitError
			if got == nil || !errors.As(got, &exitErr) || !strings.Contains(got.Error(), tc.label) || !strings.Contains(got.Error(), "builderFallback") {
				t.Fatalf("error = %v, want one naming the %s and builderFallback, wrapping nix's exit status", got, tc.label)
			}
			if n := runnertest.CallCount(t, nixDir); n != 1 {
				t.Errorf("host nix calls = %d, want 1", n)
			}
			n := runnertest.CallCount(t, dir)
			if n == 0 {
				t.Error("runtime saw no calls, want the up-front image inspect")
			}
			for i := 0; i < n; i++ {
				if argv := runnertest.ReadCall(t, dir, i); len(argv) < 2 || argv[0] != "image" || argv[1] != "inspect" {
					t.Errorf("runtime call %v with the fallback off, want image inspects only", argv)
				}
			}
			if strings.Contains(out, "building the image inside") {
				t.Errorf("output %q announces a builder container with the fallback off", out)
			}
		})
	}
}

// A host without git cannot tell whether the working directory is a checkout,
// and the refusal must still carry Nix's own failure text.
func TestStartConnectorSandbox_NoBuilderGitMissingKeepsNixError(t *testing.T) {
	redirectImageLockDir(t)
	checkout := gitCheckout(t)
	stubHostNix(t, "error: a Linux system is required to build a Linux derivation")
	script, _ := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{"image": {Exit: 1}})
	r, err := New(runner.Config{Runtime: script}, sandboxArtifacts(), runnertest.Lookup(nil), checkout)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())

	_, err = r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "nogit")

	if err == nil || !strings.Contains(err.Error(), "could not check the working directory") || !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("error = %v, want the probe failure wrapping exec.ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("error = %v, want it to carry the nix build failure", err)
	}
}

// The builder container mounts the working directory and builds from its
// flake, so outside a checkout the fallback refuses and names why rather than
// mounting an arbitrary directory.
func TestStartConnectorSandbox_NoBuilderOutsideCheckoutRefusesContainerBuild(t *testing.T) {
	redirectImageLockDir(t)
	stubHostNix(t, "error: a Linux system is required to build a Linux derivation")
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{"image": {Exit: 1}})
	r, err := New(runner.Config{Runtime: script}, sandboxArtifacts(), runnertest.Lookup(nil), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	_, err = r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "plaindir")

	if err == nil || !strings.Contains(err.Error(), "not a git checkout") {
		t.Fatalf("error = %v, want one saying the working directory is not a git checkout", err)
	}
	for i := 0; i < runnertest.CallCount(t, dir); i++ {
		if argv := runnertest.ReadCall(t, dir, i); argv[0] == "run" {
			t.Errorf("runtime call %v, want no builder container outside a checkout", argv)
		}
	}
}

// sandboxArtifactsWithArchive is sandboxArtifacts with a loadable image archive,
// for tests where the sandbox image really reaches `load`.
func sandboxArtifactsWithArchive(t *testing.T) inputdoc.OCIArtifacts {
	art := sandboxArtifacts()
	art.ConnectorSandboxImageArchive = inputdoc.ValueOf(writeImageArchive(t, testConfigHex))
	return art
}

// ociSandboxPrepareHarness runs the Strategy hook over a fake runtime whose
// image store gains the sandbox image once `load` has run.
type ociSandboxPrepareHarness struct{}

func (ociSandboxPrepareHarness) Unready(t *testing.T) (func() error, func() bool) {
	redirectImageLockDir(t)
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": imageAfterLoad(), "load": {Shell: "touch loaded", Stdout: loadedStdout}, "tag": {},
	})
	nixScript, _ := runnertest.NewFakeCLI(t, runnertest.Call{})
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(_ string, args ...string) *exec.Cmd { return exec.Command(nixScript, args...) }
	art := sandboxArtifactsWithArchive(t)
	prepare := func() error {
		return Strategy.EnsureConnectorSandbox(runner.Config{Runtime: script}, inputdoc.Artifacts{OCI: &art}, runnertest.Lookup(nil), "")
	}
	ready := func() bool { _, err := os.Stat(filepath.Join(dir, "loaded")); return err == nil }
	return prepare, ready
}

func TestOCI_EnsureConnectorSandbox(t *testing.T) {
	contract.SandboxPrepare(t, ociSandboxPrepareHarness{})
}

func TestEnsureConnectorSandbox_NoImageInDocumentFailsClosed(t *testing.T) {
	err := Strategy.EnsureConnectorSandbox(runner.Config{Runtime: "podman"}, inputdoc.Artifacts{}, runnertest.Lookup(nil), "")
	if err == nil {
		t.Fatal("EnsureConnectorSandbox with no sandbox image: got nil, want an error")
	}
}

// ociSandboxNoBuildHarness starts the sandbox with NoBuild over a fake runtime
// whose image store never holds it; any `load`, or a host `nix build` realize,
// leaves a marker.
type ociSandboxNoBuildHarness struct{}

func (ociSandboxNoBuildHarness) Unbuilt(t *testing.T) (func() error, func() bool) {
	redirectImageLockDir(t)
	script, dir := runnertest.NewFakeCLIBySubcommand(t, map[string]runnertest.Call{
		"image": imageAfterLoad(), "load": {Shell: "touch loaded"}, "tag": {},
	})
	nixScript, nixDir := runnertest.NewFakeCLI(t, runnertest.Call{Shell: "touch realized"})
	orig := execCommand
	t.Cleanup(func() { execCommand = orig })
	execCommand = func(_ string, args ...string) *exec.Cmd { return exec.Command(nixScript, args...) }
	art := sandboxArtifacts()
	start := func() error {
		r, err := New(runner.Config{Runtime: script, NoBuild: true}, art, runnertest.Lookup(nil), "")
		if err != nil {
			return err
		}
		_, err = r.StartConnectorSandbox(runner.ConnectorSandboxPrefix + "nobuild")
		return err
	}
	built := func() bool {
		for _, marker := range []string{filepath.Join(dir, "loaded"), filepath.Join(nixDir, "realized")} {
			if _, err := os.Stat(marker); err == nil {
				return true
			}
		}
		return false
	}
	return start, built
}

func TestOCI_SandboxNoBuild(t *testing.T) {
	contract.SandboxNoBuild(t, ociSandboxNoBuildHarness{})
}

// ociReadinessHarness answers `image inspect` by whether the inspected tag
// (the last argument) is one of the present images.
type ociReadinessHarness struct{}

func (ociReadinessHarness) Runner(t *testing.T, boxPresent, sandboxPresent bool) runner.Runner {
	var shell strings.Builder
	shell.WriteString("for a; do tag=$a; done\n")
	for tag, present := range map[string]bool{"spindrift:test": boxPresent, sandboxTag: sandboxPresent} {
		if present {
			fmt.Fprintf(&shell, "[ \"$tag\" = %q ] && exit 0\n", tag)
		}
	}
	shell.WriteString("exit 1")
	script, _ := runnertest.NewFakeCLI(t, runnertest.Call{Shell: shell.String()})
	r, err := New(runner.Config{Runtime: script, NoBuild: true}, sandboxArtifacts(), runnertest.Lookup(nil), "")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return r
}

func TestOCI_Readiness(t *testing.T) {
	contract.Readiness(t, ociReadinessHarness{})
}
