package oci

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

func TestRun_InterceptRejectsBadRouteHostBeforeRendering(t *testing.T) {
	a := &ociAdapter{}
	err := a.Run(runner.Box{Name: "b", Intercept: runner.Intercept{RouteHosts: []string{"a:443"}}})
	if err == nil || !strings.Contains(err.Error(), `route host "a:443"`) {
		t.Errorf("Run = %v, want error naming the route host", err)
	}
}

const probedRoots = "fake-image-roots\n"

// findBundleShell sets f to the host path of the file the invocation binds at
// the trust bundle target.
const findBundleShell = `for a in "$@"; do case $a in *:` + runner.TrustBundleTarget + `:ro) f=${a%:` + runner.TrustBundleTarget + `:ro};; esac; done; `

// probeEchoShell is the probe container's `cat <roots> <bundle target>`: the
// image's roots, then the bound file.
func probeEchoShell(roots string) string {
	return findBundleShell + `printf '%s' '` + roots + `'; cat "$f"; exit 0`
}

// snapshotBundleShell keeps the bundle the real launch saw, which Run removes
// on return.
const snapshotBundleShell = findBundleShell + `[ -n "$f" ] && cp "$f" bundle.snapshot; true`

func interceptAdapter(t *testing.T, calls ...runnertest.Call) (*ociAdapter, string) {
	t.Helper()
	script, dir := runnertest.NewFakeCLI(t, calls...)
	return &ociAdapter{cli: script, boxImg: imageSpec{tag: "spindrift:test"}, roots: &rootsCache{}}, dir
}

func interceptBox(t *testing.T) runner.Box {
	return runner.Box{Name: "b", Intercept: runner.Intercept{RouteHosts: []string{"api.example.com"}, BoxCACert: runnertest.CertPEM(t)}}
}

func probeCalls(t *testing.T, dir string) (probes, runs int) {
	t.Helper()
	for i := 0; i < runnertest.CallCount(t, dir); i++ {
		argv := runnertest.ReadCall(t, dir, i)
		switch {
		case slices.Contains(argv, "--entrypoint"):
			probes++
		case argv[0] == "run":
			runs++
		}
	}
	return
}

func TestRun_InterceptMountsTheComposedBundleAfterAProbe(t *testing.T) {
	a, dir := interceptAdapter(t,
		runnertest.Call{Exit: 1},
		runnertest.Call{Shell: probeEchoShell(probedRoots)},
		runnertest.Call{Shell: snapshotBundleShell},
		runnertest.Call{Exit: 1},
	)
	box := interceptBox(t)
	if err := a.Run(box); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if probes, runs := probeCalls(t, dir); probes != 1 || runs != 1 {
		t.Fatalf("probes = %d, Box runs = %d, want 1 and 1", probes, runs)
	}
	probe, launch := runnertest.ReadCall(t, dir, 1), runnertest.ReadCall(t, dir, 2)
	if !slices.Contains(probe, "--rm") || !slices.Contains(probe, "--cap-drop=all") {
		t.Errorf("probe %v is not a hardened throwaway container", probe)
	}
	tail := []string{"spindrift:test", runner.ImageRootsPath, runner.TrustBundleTarget}
	if got := probe[len(probe)-3:]; !slices.Equal(got, tail) {
		t.Errorf("probe ends %v, want %v", got, tail)
	}
	if i := slices.Index(probe, "--entrypoint"); probe[i+1] != "cat" {
		t.Errorf("probe entrypoint = %q, want cat", probe[i+1])
	}
	if slices.Contains(probe, "--sysctl") || slices.Contains(probe, "--add-host") {
		t.Errorf("probe %v renders Intercept flags it does not need", probe)
	}
	var bind string
	for i, arg := range launch {
		if arg == "-v" && strings.HasSuffix(launch[i+1], ":"+runner.TrustBundleTarget+":ro") {
			bind = launch[i+1]
		}
	}
	if bind == "" {
		t.Fatalf("launch %v binds no trust bundle read-only", launch)
	}
	got, err := os.ReadFile(filepath.Join(dir, "bundle.snapshot"))
	if err != nil {
		t.Fatal(err)
	}
	if want := probedRoots + string(box.Intercept.BoxCACert); string(got) != want {
		t.Errorf("bundle the Box saw = %q, want %q", got, want)
	}
	if host := strings.TrimSuffix(bind, ":"+runner.TrustBundleTarget+":ro"); fileExists(host) || fileExists(filepath.Dir(host)) {
		t.Errorf("bundle %s outlives Run", host)
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestRun_InterceptFailedProbeFailsBeforeTheBoxStarts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		probe runnertest.Call
	}{
		{"runtime rejects the mount", runnertest.Call{Exit: 125, Stderr: "statfs: operation not permitted"}},
		{"bundle not visible in the container", runnertest.Call{Shell: `printf '%s' 'roots-only'; exit 0`}},
		{"empty image roots", runnertest.Call{Shell: findBundleShell + `cat "$f"; exit 0`}},
	} {
		a, dir := interceptAdapter(t, runnertest.Call{Exit: 1}, tc.probe)
		err := a.Run(interceptBox(t))
		if err == nil || !strings.Contains(err.Error(), "trust bundle") || !strings.Contains(err.Error(), a.cli) {
			t.Errorf("%s: Run = %v, want an error naming the runtime and the trust bundle", tc.name, err)
		}
		if probes, runs := probeCalls(t, dir); probes != 1 || runs != 0 {
			t.Errorf("%s: probes = %d, Box runs = %d, want only the probe", tc.name, probes, runs)
		}
	}
}

func TestRun_InterceptProbeVerdictIsCachedOnlyOnSuccess(t *testing.T) {
	a, dir := interceptAdapter(t,
		runnertest.Call{Exit: 1},
		runnertest.Call{Exit: 125}, // first probe fails
		runnertest.Call{Exit: 1},
		runnertest.Call{Shell: probeEchoShell(probedRoots)},
		runnertest.Call{Shell: snapshotBundleShell},
		runnertest.Call{Exit: 1}, // reap
		runnertest.Call{Exit: 1}, // inspect of the second Box
		runnertest.Call{Shell: snapshotBundleShell},
	)
	box := interceptBox(t)
	if err := a.Run(box); err == nil {
		t.Fatal("first Run: want the probe failure")
	}
	if err := a.Run(box); err != nil {
		t.Fatalf("second Run: %v (a failed probe must not be cached)", err)
	}
	if err := a.Run(box); err != nil {
		t.Fatalf("third Run: %v", err)
	}
	if probes, _ := probeCalls(t, dir); probes != 2 {
		t.Errorf("probes = %d, want 2: one failure, one success, and none for the third Run", probes)
	}
}

func TestRun_ConfigBindingNeverProbesOrBinds(t *testing.T) {
	a, dir := interceptAdapter(t, runnertest.Call{Exit: 1}, runnertest.Call{}, runnertest.Call{Exit: 1})
	if err := a.Run(runner.Box{Name: "b"}); err != nil {
		t.Fatal(err)
	}
	if probes, _ := probeCalls(t, dir); probes != 0 {
		t.Errorf("probes = %d, want none under Config Binding", probes)
	}
	if run := runnertest.ReadCall(t, dir, 1); slices.ContainsFunc(run, func(s string) bool { return strings.Contains(s, runner.TrustBundleTarget) }) {
		t.Errorf("Config Binding launch %v binds a trust bundle", run)
	}
}

func TestRun_InterceptRefusesANetworkThatSharesAnotherNamespace(t *testing.T) {
	for _, arg := range []string{"host", "container:abc123"} {
		a, dir := interceptAdapter(t, runnertest.Call{Exit: 1})
		a.network = runner.OCINetwork{Arg: arg}
		err := a.Run(interceptBox(t))
		if err == nil || !strings.HasPrefix(err.Error(), "intercept: ") || !strings.Contains(err.Error(), "--network "+arg) {
			t.Errorf("--network %s: Run = %v, want an intercept: error naming the network", arg, err)
		}
		if n := runnertest.CallCount(t, dir); n != 0 {
			t.Errorf("--network %s: %d runtime calls, want the refusal before any", arg, n)
		}
	}
}

func TestRun_ConfigBindingAcceptsAHostNetwork(t *testing.T) {
	a, _ := interceptAdapter(t, runnertest.Call{Exit: 1}, runnertest.Call{}, runnertest.Call{Exit: 1})
	a.network = runner.OCINetwork{Arg: "host"}
	if err := a.Run(runner.Box{Name: "b"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// The runtime rejected the host's default temp dir on Rancher Desktop, so the
// bundle must land wherever the socket dirs do: under /tmp once TMPDIR is too
// long for a socket path.
func TestRun_InterceptBundleFollowsTheSocketDirBase(t *testing.T) {
	longBase := filepath.Join(t.TempDir(), strings.Repeat("x", 200))
	if err := os.MkdirAll(longBase, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", longBase)
	a, dir := interceptAdapter(t,
		runnertest.Call{Exit: 1},
		runnertest.Call{Shell: probeEchoShell(probedRoots)},
		runnertest.Call{Shell: snapshotBundleShell},
		runnertest.Call{Exit: 1},
	)
	if err := a.Run(interceptBox(t)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, i := range []int{1, 2} {
		argv := runnertest.ReadCall(t, dir, i)
		if !slices.ContainsFunc(argv, func(s string) bool {
			return strings.HasPrefix(s, "/tmp/spindrift-trust-") && strings.HasSuffix(s, ":"+runner.TrustBundleTarget+":ro")
		}) {
			t.Errorf("call %d %v does not bind a bundle from under /tmp", i, argv)
		}
	}
}
