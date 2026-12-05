package bwrap

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

func TestRun_InterceptRefusesBeforeRendering(t *testing.T) {
	for _, tc := range []struct {
		name    string
		network runner.BwrapNetwork
		host    string
		want    string
	}{
		{"bad route host", runner.BwrapNetwork{Isolate: true, Pasta: true}, "a b", `route host "a b"`},
		{"host network", runner.BwrapNetwork{}, "api.example.com", "networkMode=host shares the host's network namespace"},
		{"none network", runner.BwrapNetwork{Isolate: true}, "api.example.com", "networkMode=none has no pasta wrapper"},
	} {
		a := &bwrapAdapter{network: tc.network}
		err := a.Run(runner.Box{Name: "b", Intercept: runner.Intercept{RouteHosts: []string{tc.host}, BoxCACert: runnertest.CertPEM(t)}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Run = %v, want error containing %q", tc.name, err, tc.want)
		}
	}
}

func TestInterceptHosts(t *testing.T) {
	got := interceptHosts(runner.Intercept{RouteHosts: []string{"a.example", "b.example"}})
	want := "127.0.0.1 localhost\n::1 localhost\n127.0.0.1 a.example\n127.0.0.1 b.example\n"
	if got != want {
		t.Errorf("interceptHosts = %q, want %q", got, want)
	}
}

func interceptArgs(t *testing.T, filterOpen bool) []string {
	t.Helper()
	a := &bwrapAdapter{
		network: testNet(""), agentFiles: "/fake/agent", agentEnv: "/fake/env", bakedPrefetch: "echo ok",
		syscallFilterPath: "/nix/store/fake-hash-seccomp/filter.bpf",
	}
	box := runner.Box{Env: map[string]string{}, Intercept: runner.Intercept{RouteHosts: []string{"api.example.com"}}}
	program, args, childExecsByName := a.execTarget("/tmp/fake-etc", box, a.snapshotDirFor(box), filterOpen)
	if program != "pasta" || !childExecsByName {
		t.Fatalf("program = %q, childExecsByName = %v, want pasta wrapping an sh by bare name", program, childExecsByName)
	}
	return args
}

// The write must precede bwrap's capability drop and the filter, so it lives
// in the wrapper pasta runs, with or without an open syscall filter.
func TestExecTarget_InterceptAlwaysWrapsPastaCommandInFloorScript(t *testing.T) {
	for _, filterOpen := range []bool{false, true} {
		args := interceptArgs(t, filterOpen)
		i := slices.Index(args, "--")
		want := []string{"sh", "-c", pastaFloorScript(interceptProcFloor, filterOpen), "_"}
		if filterOpen {
			want = append(want, "/nix/store/fake-hash-seccomp/filter.bpf")
		}
		want = append(want, "bwrap")
		if got := args[i+1 : i+1+len(want)]; !slices.Equal(got, want) {
			t.Errorf("filterOpen=%v: pasta command = %v, want prefix %v", filterOpen, got, want)
		}
	}
}

// Without Intercept the trampoline is byte-identical to before.
func TestPastaFloorScript_FilterOpenEndsInTheTrampoline(t *testing.T) {
	if s := pastaFloorScript(interceptProcFloor, true); !strings.HasSuffix(s, "; "+pastaFilterTrampoline) {
		t.Errorf("script %q does not end in the filter trampoline", s)
	}
}

func runFloorScript(t *testing.T, procPath string, filterOpen bool, cmd ...string) (string, error) {
	t.Helper()
	args := []string{"-c", pastaFloorScript(procPath, filterOpen), "_"}
	var out strings.Builder
	c := exec.Command("sh", append(args, cmd...)...)
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	return out.String(), err
}

func TestPastaFloorScript_WritesFloorThenRunsCommand(t *testing.T) {
	dir := t.TempDir()
	proc, marker := filepath.Join(dir, "floor"), filepath.Join(dir, "ran")
	if out, err := runFloorScript(t, proc, false, "touch", marker); err != nil {
		t.Fatalf("script: %v: %s", err, out)
	}
	b, err := os.ReadFile(proc)
	if err != nil {
		t.Fatal(err)
	}
	if want := strconv.Itoa(runner.InterceptPortFloor); strings.TrimSpace(string(b)) != want {
		t.Errorf("floor file = %q, want %s", b, want)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("wrapped command did not run: %v", err)
	}
}

func TestPastaFloorScript_FailedWriteNamesSettingAndNeverRunsCommand(t *testing.T) {
	dir := t.TempDir()
	proc, marker := filepath.Join(dir, "missing", "floor"), filepath.Join(dir, "ran")
	out, err := runFloorScript(t, proc, false, "touch", marker)
	if err == nil {
		t.Fatal("script succeeded on an unwritable floor file")
	}
	if !strings.Contains(out, runner.PortFloorSysctl) {
		t.Errorf("output %q does not name the setting", out)
	}
	if !strings.Contains(out, "missing") {
		t.Errorf("output %q does not carry the shell's own error", out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("wrapped command ran after the floor write failed")
	}
}

func TestPastaFloorScript_FilterOpenOpensFdAfterTheWrite(t *testing.T) {
	dir := t.TempDir()
	proc, filter := filepath.Join(dir, "floor"), filepath.Join(dir, "filter")
	if err := os.WriteFile(filter, []byte("bpf"), 0o644); err != nil {
		t.Fatal(err)
	}
	// "$@" is the command; fd 3 reads the filter.
	args := []string{"-c", pastaFloorScript(proc, true), "_", filter, "sh", "-c", "cat <&3"}
	out, err := exec.Command("sh", args...).CombinedOutput()
	if err != nil || string(out) != "bpf" {
		t.Errorf("out = %q, err = %v, want fd 3 to carry the filter", out, err)
	}
}

func seedRoots(t *testing.T, agentEnv, roots string) {
	t.Helper()
	p := filepath.Join(agentEnv, runner.ImageRootsPath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(roots), 0o644); err != nil {
		t.Fatal(err)
	}
}

func interceptBox(t *testing.T) runner.Box {
	return runner.Box{Name: "b", Intercept: runner.Intercept{RouteHosts: []string{"api.example.com"}, BoxCACert: runnertest.CertPEM(t)}}
}

func TestWriteTrustBundle_ComposesRootsAndCert(t *testing.T) {
	env, etc := t.TempDir(), t.TempDir()
	seedRoots(t, env, "roots-no-newline")
	a := &bwrapAdapter{agentEnv: env}
	box := interceptBox(t)
	if err := a.writeTrustBundle(etc, box); err != nil {
		t.Fatalf("writeTrustBundle: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(etc, runner.TrustBundleFile))
	if err != nil {
		t.Fatal(err)
	}
	// A root without a trailing newline gets one, so the cert's header never
	// fuses onto the last root line.
	if want := "roots-no-newline\n" + string(box.Intercept.BoxCACert); string(got) != want {
		t.Errorf("bundle = %q, want %q", got, want)
	}
	fi, err := os.Stat(filepath.Join(etc, runner.TrustBundleFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("bundle mode = %v, want 0644: the Box's uid must read it", fi.Mode().Perm())
	}
}

func TestWriteTrustBundle_ReadsTheGenerationAgentEnv(t *testing.T) {
	baked, swapped, etc := t.TempDir(), t.TempDir(), t.TempDir()
	seedRoots(t, baked, "baked-roots\n")
	seedRoots(t, swapped, "swapped-roots\n")
	a := &bwrapAdapter{agentEnv: baked}
	box := interceptBox(t)
	box.ClosureGeneration = &runner.AgentGeneration{AgentEnv: swapped}
	if err := a.writeTrustBundle(etc, box); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(etc, runner.TrustBundleFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), "swapped-roots\n") {
		t.Errorf("bundle = %q, want the swapped generation's roots", got)
	}
}

func TestRun_InterceptRefusesUnreadableImageRoots(t *testing.T) {
	env := t.TempDir() // no roots file under it
	a := &bwrapAdapter{network: runner.BwrapNetwork{Isolate: true, Pasta: true}, agentEnv: env}
	err := a.Run(interceptBox(t))
	want := filepath.Join(env, runner.ImageRootsPath)
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "trust bundle") {
		t.Errorf("Run = %v, want an error naming the trust bundle and %s", err, want)
	}
}

func TestBuildArgs_BindsTheTrustBundleReadOnlyOnlyUnderIntercept(t *testing.T) {
	a := &bwrapAdapter{network: testNet(""), agentFiles: "/fake/agent", agentEnv: "/fake/env", bakedPrefetch: "echo ok"}
	on := a.buildArgs("/tmp/etc", interceptBox(t), "")
	bind := []string{"--ro-bind", "/tmp/etc/" + runner.TrustBundleFile, runner.TrustBundleTarget}
	if i := slices.Index(on, runner.TrustBundleTarget); i < 2 || !slices.Equal(on[i-2:i+1], bind) {
		t.Errorf("args lack %v: %v", bind, on)
	}
	if off := a.buildArgs("/tmp/etc", runner.Box{Name: "b"}, ""); slices.Contains(off, runner.TrustBundleTarget) {
		t.Errorf("Config Binding args bind the trust bundle: %v", off)
	}
}
