package bindregistry

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryvocab"
)

// hermeticHome points $HOME at a fresh directory and empties the synthetic and
// stub Strategies' home-directory env vars (issue #3201): a run reaching a
// home-config write would otherwise land in the real ambient one.
func hermeticHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	for _, v := range []string{
		synthetic.Strategy.HomeConfig.HomeEnvVar,
		"STUB_ECOSYSTEM_HOME", "STUB_HOME_ECOSYSTEM_HOME", "STUB_REPO_AWARE_HOME", "STUB_HOME_HOME",
	} {
		t.Setenv(v, "")
	}
}

// lookPathFound stubs ResolveGate's LookPath dep to report socat found without
// touching PATH (issue #3141): the Nix test sandbox has no socat. Callers
// always inject a fake SpawnFunc, so the path is never run.
func lookPathFound(string) (string, error) { return "/fake/bin/socat", nil }

// lookPathMissing deterministically reports socat absent, rather than
// emptying $PATH, which depended on no other test having widened it.
func lookPathMissing(string) (string, error) { return "", exec.ErrNotFound }

// shortUnixSocketPath avoids t.TempDir(), whose path embeds the full subtest
// name and regularly blows AF_UNIX's 108-byte sun_path cap, failing
// net.Listen("unix", ...) with EINVAL.
func shortUnixSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "brsock")
	if err != nil {
		t.Fatalf("os.MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "registry-proxy.sock")
}

// listenOnFakeSocket opens and immediately closes, without unlinking, a real
// unix-socket file: the ModeSocket fixture isMountedSocket's check needs.
func listenOnFakeSocket(t *testing.T, socketPath string) {
	t.Helper()
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("net.Listen(unix): %v", err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
}

// setUnixManifestEnv sets REGISTRY_PROXY_MANIFEST (ADR 0045) to a manifest
// naming a unix endpoint (issue #3141).
func setUnixManifestEnv(t *testing.T, socketPath string, routes ...registrymanifest.Route) {
	t.Helper()
	m := registrymanifest.Manifest{Endpoint: registrymanifest.NewUnixEndpoint(socketPath), Binding: registryvocab.BindingConfig, Routes: routes}
	encoded, err := registrymanifest.Encode(m)
	if err != nil {
		t.Fatalf("registrymanifest.Encode: %v", err)
	}
	t.Setenv(registrymanifest.EnvVar, encoded)
}

// setTCPManifestEnv is the TCP-endpoint counterpart (issue #3111's
// TCP-fallback transport).
func setTCPManifestEnv(t *testing.T, host, port string, routes ...registrymanifest.Route) {
	t.Helper()
	m := registrymanifest.Manifest{Endpoint: registrymanifest.NewTCPEndpoint(host, port), Binding: registryvocab.BindingConfig, Routes: routes}
	encoded, err := registrymanifest.Encode(m)
	if err != nil {
		t.Fatalf("registrymanifest.Encode: %v", err)
	}
	t.Setenv(registrymanifest.EnvVar, encoded)
}

// clearManifestEnv sets REGISTRY_PROXY_MANIFEST explicitly empty,
// registrymanifest.Parse's ErrAbsent shape, rather than trusting the ambient
// environment to lack it.
func clearManifestEnv(t *testing.T) {
	t.Helper()
	t.Setenv(registrymanifest.EnvVar, "")
}

// forwarderPortStr is ForwarderPort (issue #3141's single port declaration)
// rendered once for the exact-wording assertions below.
var forwarderPortStr = strconv.Itoa(ForwarderPort)

// bindOutcome is what one in-process bindings-mode run produced.
type bindOutcome struct {
	ok bool
	// out is everything the run wrote to its output writer.
	out string
	// published reports whether BindHomes handed its exports to the PublishFunc
	// at all.
	published bool
	exports   []ecosystem.EnvExport
}

// runBindings mirrors the production in-process sequencing: ResolveGate once,
// then BindHomes over the same gate, capturing the published exports. Zero
// timing and LookPath deps default to the production timings and a found
// socat; a nil SpawnTCP is left nil, so a test not expecting the TCP branch
// panics if it is reached.
func runBindings(rows []ecosystem.Strategy, deps GateDeps) bindOutcome {
	var out bytes.Buffer
	var res bindOutcome
	gate := ResolveGate(&out, withGateDefaults(deps))
	res.ok = BindHomes(&out, rows, gate, func(exports []ecosystem.EnvExport) bool {
		res.published = true
		res.exports = exports
		return true
	}, os.Getenv)
	res.out = out.String()
	return res
}

func probeReady(int) bool                { return true }
func spawnNoop(string, int) (int, error) { return 0, nil }
func probeNever(int) bool                { return false }
func exportValue(o bindOutcome, name string) (string, bool) {
	return ecosystem.ExportValue(o.exports, name)
}

// rowsWith returns the synthetic Strategy followed by the stub Strategies, in that order.
func rowsWith(extra ...ecosystem.Strategy) []ecosystem.Strategy {
	return append([]ecosystem.Strategy{synthetic.Strategy}, extra...)
}

// exportStubRow is a Strategy exporting each named var, valued at the route's local
// URL.
func exportStubRow(name string, vars ...string) ecosystem.Strategy {
	return ecosystem.Strategy{
		Name: name,
		EnvExports: func(port int, prefix string, _ func(string) string, _ []registrymanifest.Route) ([]ecosystem.EnvExport, []string) {
			exports := make([]ecosystem.EnvExport, len(vars))
			for i, v := range vars {
				exports[i] = ecosystem.EnvExport{Name: v, Value: ecosystem.RouteLocalURL(prefix, port)}
			}
			return exports, nil
		},
	}
}

// syntheticHome points the synthetic Strategy's home-directory var at a fresh
// directory and returns it.
func syntheticHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(synthetic.Strategy.HomeConfig.HomeEnvVar, dir)
	return dir
}

// syntheticHomeConfigPath is where the synthetic Strategy's home config lands under home.
func syntheticHomeConfigPath(home string) string {
	return filepath.Join(home, synthetic.Strategy.HomeConfig.ConfigPath)
}

// syntheticHomeConfig is the synthetic Strategy's home config for a route prefix at
// the Forwarder's port, from the Strategy's own renderer.
func syntheticHomeConfig(prefix string) string {
	content, _ := synthetic.Strategy.HomeConfig.Render(ForwarderPort, prefix, nil)
	return content
}

// syntheticExport is the export the synthetic Strategy renders for a route prefix.
func syntheticExport(prefix string) ecosystem.EnvExport {
	return ecosystem.EnvExport{Name: "SYNTHETIC_REGISTRY", Value: ecosystem.RouteLocalURL(prefix, ForwarderPort)}
}

// wantExport fails unless o published want.
func wantExport(t *testing.T, o bindOutcome, want ecosystem.EnvExport) {
	t.Helper()
	got, ok := exportValue(o, want.Name)
	if !ok || got != want.Value {
		t.Errorf("published exports = %v, want %s=%q", o.exports, want.Name, want.Value)
	}
}

// mountSocketManifest mounts a fake unix socket and points the manifest at it,
// returning the socket path.
func mountSocketManifest(t *testing.T, routes ...registrymanifest.Route) string {
	t.Helper()
	socketPath := shortUnixSocketPath(t)
	listenOnFakeSocket(t, socketPath)
	setUnixManifestEnv(t, socketPath, routes...)
	return socketPath
}

// bindReady runs bindings mode over rows against a mounted socket whose probe
// reports ready.
func bindReady(t *testing.T, rows []ecosystem.Strategy, routes ...registrymanifest.Route) bindOutcome {
	t.Helper()
	mountSocketManifest(t, routes...)
	return runBindings(rows, GateDeps{Probe: probeReady, Spawn: spawnNoop})
}

// forwarderLineOf returns the success summary's "Forwarder up" line, or "".
func forwarderLineOf(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "==> registry proxy Forwarder up on ") {
			return line
		}
	}
	return ""
}

// Issue #3141: the launcher sets the manifest only when the registry proxy is
// genuinely enabled, so its absence is the "feature off" signal.
func TestBindHomes_ManifestAbsentIsNoOp(t *testing.T) {
	clearManifestEnv(t)

	spawnCalled := false
	probeCalled := false
	res := runBindings(rowsWith(), GateDeps{
		Probe: func(int) bool { probeCalled = true; return true },
		Spawn: func(string, int) (int, error) { spawnCalled = true; return 0, nil },
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	if res.out != "" {
		t.Errorf("out = %q, want empty", res.out)
	}
	if probeCalled {
		t.Error("probe was called, want it never called when REGISTRY_PROXY_MANIFEST is absent")
	}
	if spawnCalled {
		t.Error("spawn was called, want it never called when REGISTRY_PROXY_MANIFEST is absent")
	}
	if res.published {
		t.Error("exports were published, want them untouched when REGISTRY_PROXY_MANIFEST is absent")
	}
}

// A manifest present but broken is distinct from ErrAbsent's empty string, so
// issue #3141's "present but unusable" branch warns rather than silently
// no-opping, and never reaches probe/spawn.
func TestBindHomes_ManifestMalformedJSONWarnsAndSkipsBindings(t *testing.T) {
	t.Setenv(registrymanifest.EnvVar, "{not valid json")

	res := runBindings(rowsWith(), GateDeps{
		Probe: func(int) bool {
			t.Fatal("probe should not be called when REGISTRY_PROXY_MANIFEST is malformed")
			return false
		},
		Spawn: func(string, int) (int, error) {
			t.Fatal("spawn should not be called when REGISTRY_PROXY_MANIFEST is malformed")
			return 0, nil
		},
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	// The parse error text is reproduced rather than hardcoded, since err.Error()
	// is registrymanifest's own to define.
	_, parseErr := registrymanifest.Parse("{not valid json")
	wantWarning := "==> WARNING: REGISTRY_PROXY_MANIFEST is malformed: " + parseErr.Error() + " — synthetic will fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
	if res.published {
		t.Error("exports were published, want them untouched when REGISTRY_PROXY_MANIFEST is malformed")
	}
}

// Issue #2931: every other bindings-mode test injects lookPathFound, leaving
// this branch uncovered. The lookPath check only gates the spawn path, so it must run
// after probe, not before.
func TestBindHomes_SocatMissingWarnsAndSkipsBindings(t *testing.T) {
	socketPath := mountSocketManifest(t)

	probeCalled := false
	spawnCalled := false
	res := runBindings(rowsWith(), GateDeps{
		Probe:    func(int) bool { probeCalled = true; return false },
		Spawn:    func(string, int) (int, error) { spawnCalled = true; return 0, nil },
		LookPath: lookPathMissing,
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy endpoint unix://" + socketPath + " is mounted but socat is not on PATH — synthetic will fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
	if !probeCalled {
		t.Error("probe was never called, want it called to check whether a Forwarder is already listening before gating on socat")
	}
	if spawnCalled {
		t.Error("spawn was called, want it never called when socat is missing from PATH")
	}
	if res.published {
		t.Error("exports were published, want them untouched when socat is missing from PATH")
	}
}

// The double-spawn-prevention path: with probe reporting "already listening",
// spawn is never called and the ready path still publishes the exports and
// writes the home config.
func TestBindHomes_AlreadyListeningWritesBindings(t *testing.T) {
	mountSocketManifest(t, registrymanifest.Route{Prefix: "r0"})
	home := syntheticHome(t)

	spawnCalled := false
	res := runBindings(rowsWith(), GateDeps{
		Probe: probeReady,
		Spawn: func(string, int) (int, error) { spawnCalled = true; return 0, nil },
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	if spawnCalled {
		t.Error("spawn was called, want it never called when probe already reports ready")
	}

	wantExport(t, res, syntheticExport("r0"))
	if _, ok := exportValue(res, "FORWARDER_READY"); ok {
		t.Errorf("published exports = %v, want no FORWARDER_READY (dead sentinel, nothing reads it)", res.exports)
	}

	homeConfig, err := os.ReadFile(syntheticHomeConfigPath(home))
	if err != nil {
		t.Fatalf("read home config: %v", err)
	}
	if want := syntheticHomeConfig("r0"); string(homeConfig) != want {
		t.Errorf("home config = %q, want %q", homeConfig, want)
	}
}

// Issue #3181: bindings mode collects exports by walking the Strategies; a
// stub Strategy's export reaching the published set proves the walk, which a
// by-name call site would never see.
func TestBindHomes_ExportsComeFromRowsWalk(t *testing.T) {
	syntheticHome(t)
	res := bindReady(t, rowsWith(exportStubRow("stub-ecosystem", "STUB_ECOSYSTEM_URL")), registrymanifest.Route{Prefix: "r0"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	wantExport(t, res, ecosystem.EnvExport{Name: "STUB_ECOSYSTEM_URL", Value: ecosystem.RouteLocalURL("r0", ForwarderPort)})
}

// Issue #3182, the same Strategy-generic contract for home-level config
// writes.
func TestBindHomes_HomeConfigsComeFromRowsWalk(t *testing.T) {
	stubHome := t.TempDir()
	t.Setenv("STUB_ECOSYSTEM_HOME", stubHome)
	syntheticHome(t)
	rows := rowsWith(ecosystem.Strategy{
		Name: "stub-ecosystem",
		HomeConfig: &ecosystem.HomeConfig{
			HomeEnvVar:          "STUB_ECOSYSTEM_HOME",
			HomeRelativeDefault: ".stub-ecosystem",
			ConfigPath:          "stub.conf",
			Render: func(port int, prefix string, _ []registrymanifest.Route) (string, bool) {
				return "stub=" + strconv.Itoa(port) + "/" + prefix, true
			},
		},
	})

	res := bindReady(t, rows, registrymanifest.Route{Prefix: "r0"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	got, err := os.ReadFile(filepath.Join(stubHome, "stub.conf"))
	if err != nil {
		t.Fatalf("read stub home config: %v", err)
	}
	want := "stub=" + forwarderPortStr + "/r0"
	if string(got) != want {
		t.Errorf("stub home config = %q, want %q", got, want)
	}
}

// Issue #3185, for the success summary's "bound to it via ..." fragments. One
// stub has a BindingEnvVar and one only a HomeConfig, covering both halves of
// the precedence.
func TestBindHomes_SuccessSummaryFragmentsComeFromRowsWalk(t *testing.T) {
	stubHome := t.TempDir()
	t.Setenv("STUB_HOME_ECOSYSTEM_HOME", stubHome)
	syntheticHome(t)
	envStub := exportStubRow("stub-env-ecosystem", "STUB_ENV_REGISTRY")
	// The summary skips a BindingEnvVar Strategy whose var went unexported, so the
	// stub needs a renderer or it proves nothing about the walk.
	envStub.BindingEnvVar = "STUB_ENV_REGISTRY"
	rows := rowsWith(
		envStub,
		ecosystem.Strategy{
			Name: "stub-home-ecosystem",
			HomeConfig: &ecosystem.HomeConfig{
				HomeEnvVar:          "STUB_HOME_ECOSYSTEM_HOME",
				HomeRelativeDefault: ".stub-home-ecosystem",
				ConfigPath:          "stub.conf",
				Render: func(port int, prefix string, _ []registrymanifest.Route) (string, bool) {
					return "stub=" + strconv.Itoa(port) + "/" + prefix, true
				},
			},
		},
	)

	res := bindReady(t, rows, registrymanifest.Route{Prefix: "r0"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	wantEnvFragment := "stub-env-ecosystem bound to it via STUB_ENV_REGISTRY"
	if !strings.Contains(res.out, wantEnvFragment) {
		t.Errorf("out = %q, want it to contain %q (a stub row's BindingEnvVar reaching the summary proves a table walk)", res.out, wantEnvFragment)
	}
	wantHomeFragment := "stub-home-ecosystem bound to it via " + filepath.Join(stubHome, "stub.conf")
	if !strings.Contains(res.out, wantHomeFragment) {
		t.Errorf("out = %q, want it to contain %q (a stub row's resolved HomeConfig path reaching the summary proves the fallback branch of the walk)", res.out, wantHomeFragment)
	}
}

// Issue #3185, for the gate-unusable fallback warning: the ecosystem list must
// come from the walk, not a literal a new Strategy could be left out of.
func TestBindHomes_UnusableGateFallbackNamesComeFromRowsWalk(t *testing.T) {
	rows := rowsWith(ecosystem.Strategy{Name: "stub-ecosystem"})

	t.Setenv(registrymanifest.EnvVar, "{not valid json")

	res := runBindings(rows, GateDeps{
		Probe: func(int) bool {
			t.Fatal("probe should not be called when REGISTRY_PROXY_MANIFEST is malformed")
			return false
		},
		Spawn: func(string, int) (int, error) {
			t.Fatal("spawn should not be called when REGISTRY_PROXY_MANIFEST is malformed")
			return 0, nil
		},
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	if want := "synthetic and stub-ecosystem will fall back to the public registry"; !strings.Contains(res.out, want) {
		t.Errorf("out = %q, want it to contain %q (a stub row's name reaching the fallback warning proves a table walk)", res.out, want)
	}
}

// Mirrors the above for the sibling no-route-prefix fallback warning.
func TestBindHomes_NoRoutePrefixFallbackNamesComeFromRowsWalk(t *testing.T) {
	rows := rowsWith(ecosystem.Strategy{Name: "stub-ecosystem"})

	res := bindReady(t, rows) // no routes at all
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	if want := "synthetic and stub-ecosystem will fall back to the public registry"; !strings.Contains(res.out, want) {
		t.Errorf("out = %q, want it to contain %q (a stub row's name reaching the fallback warning proves a table walk)", res.out, want)
	}
}

// The published export order is the Strategies' order, each Strategy's exports
// contiguous; the stub names sort opposite to their position so a sorted set
// fails here.
func TestBindHomes_ExportOrderFollowsRows(t *testing.T) {
	syntheticHome(t)
	rows := []ecosystem.Strategy{
		exportStubRow("stub-z", "STUB_Z_FIRST", "STUB_Z_SECOND"),
		synthetic.Strategy,
		exportStubRow("stub-a", "STUB_A_ONLY"),
	}

	res := bindReady(t, rows, registrymanifest.Route{Prefix: "r0"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	var gotNames []string
	for _, e := range res.exports {
		gotNames = append(gotNames, e.Name)
	}
	wantNames := []string{"STUB_Z_FIRST", "STUB_Z_SECOND", "SYNTHETIC_REGISTRY", "STUB_A_ONLY"}
	if len(gotNames) != len(wantNames) {
		t.Fatalf("published exports = %v, want %v", gotNames, wantNames)
	}
	for i, want := range wantNames {
		if gotNames[i] != want {
			t.Errorf("export %d = %q, want %q (full order got %v, want %v)", i, gotNames[i], want, gotNames, wantNames)
		}
	}
}

// Issue #3142: bindings mode has no per-ecosystem route mapping, so it binds
// everything to gate.manifest.Routes[0]. The distinctive non-"r0" prefix
// proves propagation from the manifest rather than a hardcoded default.
func TestBindHomes_BindsToFirstRoutePrefixNotSecond(t *testing.T) {
	home := syntheticHome(t)

	res := bindReady(t, rowsWith(),
		registrymanifest.Route{Prefix: "first-route"},
		registrymanifest.Route{Prefix: "second-route"},
	)
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	wantExport(t, res, syntheticExport("first-route"))
	for _, e := range res.exports {
		if strings.Contains(e.Value, "second-route") {
			t.Errorf("published exports = %v, want none to mention the second route's prefix", res.exports)
		}
	}

	homeConfig, err := os.ReadFile(syntheticHomeConfigPath(home))
	if err != nil {
		t.Fatalf("read home config: %v", err)
	}
	if want := syntheticHomeConfig("first-route"); string(homeConfig) != want {
		t.Errorf("home config = %q, want %q", homeConfig, want)
	}
}

// Issue #3142: a live Forwarder with zero routes has no prefix to bind to, so
// it warns and skips rather than binding to the bare, 404ing
// "http://127.0.0.1:<port>/" URL. Defensive: the launcher always mints a route
// when it sets REGISTRY_PROXY_MANIFEST.
func TestBindHomes_NoRoutesWarnsAndSkipsBindings(t *testing.T) {
	res := bindReady(t, rowsWith()) // no routes at all
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy manifest carries no route prefix — synthetic will fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
	if res.published {
		t.Error("exports were published, want them untouched when the manifest carries no route prefix")
	}
}

// The no-route-prefix guard's other defensive shape: a route whose Prefix is
// empty.
func TestBindHomes_EmptyRoutePrefixWarnsAndSkipsBindings(t *testing.T) {
	res := bindReady(t, rowsWith(), registrymanifest.Route{UpstreamHost: "upstream.example"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy manifest carries no route prefix — synthetic will fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
	if res.published {
		t.Error("exports were published, want them untouched when routes[0].Prefix is empty")
	}
}

// Issue #2931: the Go port once dropped entrypoint.sh's success log line,
// leaving the success path printing nothing.
func TestBindHomes_AlreadyListeningPrintsSuccessLines(t *testing.T) {
	home := syntheticHome(t)
	envStub := exportStubRow("stub-env-ecosystem", "STUB_ENV_REGISTRY")
	envStub.BindingEnvVar = "STUB_ENV_REGISTRY"

	res := bindReady(t, rowsWith(envStub), registrymanifest.Route{Prefix: "r0"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	wantForwarderLine := "==> registry proxy Forwarder up on 127.0.0.1:" + forwarderPortStr + " — synthetic bound to it via " + syntheticHomeConfigPath(home) + " and stub-env-ecosystem bound to it via STUB_ENV_REGISTRY"
	if got := forwarderLineOf(res.out); got != wantForwarderLine {
		t.Errorf("Forwarder line = %q, want %q (out=%q)", got, wantForwarderLine, res.out)
	}
}

// Issues #3259 and #3260: a BindingEnvVar Strategy whose var the route leaves
// unexported must not appear in the summary, which would claim a binding that
// does not exist.
func TestBindHomes_SummaryOmitsUnexportedBindingVars(t *testing.T) {
	home := syntheticHome(t)
	unexported := ecosystem.Strategy{
		Name:          "stub-unexported",
		BindingEnvVar: "STUB_UNEXPORTED_REGISTRY",
		EnvExports: func(int, string, func(string) string, []registrymanifest.Route) ([]ecosystem.EnvExport, []string) {
			return nil, nil
		},
	}

	res := bindReady(t, rowsWith(unexported), registrymanifest.Route{Prefix: "r0"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	wantForwarderLine := "==> registry proxy Forwarder up on 127.0.0.1:" + forwarderPortStr + " — synthetic bound to it via " + syntheticHomeConfigPath(home)
	if got := forwarderLineOf(res.out); got != wantForwarderLine {
		t.Errorf("Forwarder line = %q, want %q (out=%q)", got, wantForwarderLine, res.out)
	}
}

// Covers the $HOME/<HomeRelativeDefault> fallback branch itself: every other
// home-config test pins the Strategy's home var or empties both, so none runs
// the one branch every real deployment takes.
func TestBindHomes_EmptyHomeEnvVarFallsBackToHomeRelativeDefault(t *testing.T) {
	t.Setenv(synthetic.Strategy.HomeConfig.HomeEnvVar, "")
	home := t.TempDir()
	t.Setenv("HOME", home)

	res := bindReady(t, rowsWith(), registrymanifest.Route{Prefix: "r0"})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	got, err := os.ReadFile(syntheticHomeConfigPath(filepath.Join(home, synthetic.Strategy.HomeConfig.HomeRelativeDefault)))
	if err != nil {
		t.Fatalf("read home config: %v", err)
	}
	if want := syntheticHomeConfig("r0"); string(got) != want {
		t.Errorf("home config = %q, want %q", got, want)
	}
}

// The home config write shares the env export write's all-or-nothing readiness
// gate: a Forwarder that never becomes ready must leave the Strategy's home
// directory untouched, not just the published exports.
func TestBindHomes_TimeoutSkipsHomeConfig(t *testing.T) {
	mountSocketManifest(t)
	home := syntheticHome(t)

	res := runBindings(rowsWith(), GateDeps{
		Probe:        probeNever,
		Spawn:        spawnNoop,
		Timeout:      20 * time.Millisecond,
		PollInterval: 5 * time.Millisecond,
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	if _, err := os.Stat(syntheticHomeConfigPath(home)); !os.IsNotExist(err) {
		t.Errorf("os.Stat(home config) err = %v, want a not-exist error when the Forwarder never becomes ready", err)
	}
}

// With a Strategy's home var and $HOME both unset, bindings mode must fail
// loud rather than resolve the home under the cwd or "/", which
// MkdirAll/WriteFile happily create as root while binding nothing anyone
// reads. Nor may it print a line claiming a binding or a live Forwarder when
// that later write failed (issue #2931).
func TestBindHomes_EmptyHomeEnvVarAndHomeFailsLoud(t *testing.T) {
	t.Setenv(synthetic.Strategy.HomeConfig.HomeEnvVar, "")
	t.Setenv("HOME", "")

	envStub := exportStubRow("stub-env-ecosystem", "STUB_ENV_REGISTRY")
	envStub.BindingEnvVar = "STUB_ENV_REGISTRY"
	res := bindReady(t, rowsWith(envStub), registrymanifest.Route{Prefix: "r0"})
	if res.ok {
		t.Fatalf("BindHomes = true, want false when the home var and HOME are both empty (out=%q)", res.out)
	}
	if !strings.Contains(res.out, synthetic.Strategy.HomeConfig.HomeEnvVar) {
		t.Errorf("out = %q, want it to mention %s", res.out, synthetic.Strategy.HomeConfig.HomeEnvVar)
	}
	if strings.Contains(res.out, "bound to it via") {
		t.Errorf("out = %q, want it NOT to claim a binding when a later write (home resolve) failed", res.out)
	}
	if strings.Contains(res.out, "registry proxy Forwarder up on") {
		t.Errorf("out = %q, want it NOT to claim the registry proxy Forwarder is up when a later write (home resolve) failed", res.out)
	}
}

// Issue #2931: a Strategy's EnvExports warnings must not print before the
// fallible writes, or the output claims an override that was never applied.
func TestBindHomes_HomeResolveFailureOmitsRowWarnings(t *testing.T) {
	t.Setenv(synthetic.Strategy.HomeConfig.HomeEnvVar, "")
	t.Setenv("HOME", "")
	warnStub := exportStubRow("stub-warn-ecosystem", "STUB_WARN_REGISTRY")
	inner := warnStub.EnvExports
	warnStub.EnvExports = func(port int, prefix string, getenv func(string) string, routes []registrymanifest.Route) ([]ecosystem.EnvExport, []string) {
		exports, _ := inner(port, prefix, getenv, routes)
		return exports, []string{"==> WARNING: overriding STUB_WARN_SETTING"}
	}

	res := bindReady(t, rowsWith(warnStub), registrymanifest.Route{Prefix: "r0"})
	if res.ok {
		t.Fatalf("BindHomes = true, want false when the home var and HOME are both empty (out=%q)", res.out)
	}
	if strings.Contains(res.out, "WARNING: overriding") {
		t.Errorf("out = %q, want it NOT to claim an override was applied when a later write (home resolve) failed", res.out)
	}
}

// Issue #3141's timeout warning names the manifest's endpoint. The small
// timeout/pollInterval keep this well under a second instead of the real 5s.
func TestBindHomes_TimeoutWarnsAndSkipsBindings(t *testing.T) {
	socketPath := mountSocketManifest(t)

	spawnCalled := false
	res := runBindings(rowsWith(), GateDeps{
		Probe:        probeNever,
		Spawn:        func(string, int) (int, error) { spawnCalled = true; return 0, nil },
		Timeout:      20 * time.Millisecond,
		PollInterval: 5 * time.Millisecond,
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	if !spawnCalled {
		t.Error("spawn was never called, want it called once probe reports not-yet-ready")
	}
	wantWarning := "registry proxy Forwarder for endpoint unix://" + socketPath + " did not start listening on 127.0.0.1:" + forwarderPortStr
	if !strings.Contains(res.out, wantWarning) {
		t.Errorf("out = %q, want it to contain %q", res.out, wantWarning)
	}
	if res.published {
		t.Error("exports were published, want them untouched on timeout")
	}
}

// Spawn returning an error, rather than a readiness timeout, also warns naming
// both the endpoint and the error (issue #3141).
func TestBindHomes_ForwarderSpawnErrorWarnsNamingEndpoint(t *testing.T) {
	socketPath := mountSocketManifest(t)

	res := runBindings(rowsWith(), GateDeps{
		Probe: probeNever,
		Spawn: func(string, int) (int, error) { return 0, errors.New("boom") },
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy Forwarder for endpoint unix://" + socketPath + " failed to start: boom — synthetic will fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
	if res.published {
		t.Error("exports were published, want them untouched when spawn fails")
	}
}

// Issue #2931: an already-ready Forwarder must not fail bindings mode because
// socat has since left PATH. LookPath is wired to t.Fatal to prove it is never
// reached.
func TestBindHomes_AlreadyListeningSkipsSocatCheck(t *testing.T) {
	mountSocketManifest(t, registrymanifest.Route{Prefix: "r0"})
	syntheticHome(t)

	probeCalled := false
	spawnCalled := false
	res := runBindings(rowsWith(), GateDeps{
		Probe: func(int) bool { probeCalled = true; return true },
		Spawn: func(string, int) (int, error) { spawnCalled = true; return 0, nil },
		LookPath: func(string) (string, error) {
			t.Fatal("lookPath should not be called when probe already reports ready")
			return "", nil
		},
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	if !probeCalled {
		t.Error("probe was never called")
	}
	if spawnCalled {
		t.Error("spawn was called, want it never called when probe already reports ready")
	}
	if strings.Contains(res.out, "socat is not on PATH") {
		t.Errorf("out = %q, want no socat-missing warning when the Forwarder is already ready", res.out)
	}
	if !res.published {
		t.Error("exports were not published")
	}
}

// Bindings mode's TCP-fallback transport (issue #3111, manifest-driven since
// #3141) must spawn via GateDeps.SpawnTCP, never the injected socket-shaped
// Spawn, and publish the same bindings and home config as socket mode,
// proving the downstream computation is transport-blind.
func TestBindHomes_TCPTransportWritesBindings(t *testing.T) {
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "s3cr3t")
	setTCPManifestEnv(t, "registry.example", "9443", registrymanifest.Route{Prefix: "r0"})
	home := syntheticHome(t)

	var gotHost, gotSecret string
	var gotUpstreamPort, gotListenPort int
	spawnTCP := func(upstreamHost string, upstreamPort int, secret string, listenPort int) (int, error) {
		gotHost, gotUpstreamPort, gotSecret, gotListenPort = upstreamHost, upstreamPort, secret, listenPort
		return 4242, nil
	}

	// Not ready once forces a spawn, then ready lets the write proceed,
	// covering both paths in one test.
	probeCalls := 0
	probe := func(int) bool {
		probeCalls++
		return probeCalls > 1
	}

	res := runBindings(rowsWith(), GateDeps{
		Probe: probe,
		Spawn: func(string, int) (int, error) {
			t.Fatal("the injected socket-shaped spawn must not be called on the TCP transport branch")
			return 0, nil
		},
		SpawnTCP: spawnTCP,
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	if gotHost != "registry.example" || gotUpstreamPort != 9443 || gotSecret != "s3cr3t" || gotListenPort != ForwarderPort {
		t.Errorf("SpawnTCP called with (%q, %d, %q, %d), want (%q, %d, %q, %d)",
			gotHost, gotUpstreamPort, gotSecret, gotListenPort, "registry.example", 9443, "s3cr3t", ForwarderPort)
	}

	// Issue #3044: a spawned Forwarder's PID (4242 above) must reach the output
	// so a bats teardown can kill the Setsid-detached child directly.
	if want := "==> registry proxy Forwarder pid 4242"; !strings.Contains(res.out, want) {
		t.Errorf("out = %q, want it to contain %q", res.out, want)
	}

	wantExport(t, res, syntheticExport("r0"))

	homeConfig, err := os.ReadFile(syntheticHomeConfigPath(home))
	if err != nil {
		t.Fatalf("read home config: %v", err)
	}
	if want := syntheticHomeConfig("r0"); string(homeConfig) != want {
		t.Errorf("home config = %q, want %q", homeConfig, want)
	}
}

// A TCP endpoint with REGISTRY_PROXY_TCP_SECRET unset warns and skips (the gate
// is unusable, BindHomes still returns true) rather than failing: the launcher
// always mints the secret with the endpoint, so a missing one is a real
// misconfiguration.
func TestBindHomes_TCPTransportMissingSecretWarnsAndSkipsBindings(t *testing.T) {
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "")
	setTCPManifestEnv(t, "registry.example", "9443")

	res := runBindings(rowsWith(), GateDeps{
		Probe: func(int) bool {
			t.Fatal("probe should not be called when REGISTRY_PROXY_TCP_SECRET is unset")
			return false
		},
		Spawn: func(string, int) (int, error) {
			t.Fatal("spawn should not be called when REGISTRY_PROXY_TCP_SECRET is unset")
			return 0, nil
		},
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy endpoint tcp://registry.example:9443 requires REGISTRY_PROXY_TCP_SECRET, which is not set — synthetic will fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
	if res.published {
		t.Error("exports were published, want them untouched when REGISTRY_PROXY_TCP_SECRET is unset")
	}
}

// The TCP branch never reaches LookPath at all, unlike the unix branch, which
// gates it on the spawn path.
func TestBindHomes_TCPTransportNeverChecksSocat(t *testing.T) {
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "s3cr3t")
	setTCPManifestEnv(t, "registry.example", "9443", registrymanifest.Route{Prefix: "r0"})
	syntheticHome(t)

	probeCalls := 0
	probe := func(int) bool {
		probeCalls++
		return probeCalls > 1
	}

	res := runBindings(rowsWith(), GateDeps{
		Probe: probe,
		Spawn: func(string, int) (int, error) {
			t.Fatal("the injected socket-shaped spawn must not be called on the TCP transport branch")
			return 0, nil
		},
		SpawnTCP: func(string, int, string, int) (int, error) { return 0, nil },
		LookPath: func(string) (string, error) {
			t.Fatal("lookPath should not be called on the TCP transport branch")
			return "", nil
		},
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	if strings.Contains(res.out, "socat") {
		t.Errorf("out = %q, want no socat-related warning on the TCP transport branch", res.out)
	}
	if !res.published {
		t.Error("exports were not published")
	}
}

// ParseEndpoint does not check that port is numeric, so a non-numeric port
// must warn rather than panic on the strconv.Atoi this guard exists for.
func TestBindHomes_TCPManifestNonNumericPortWarns(t *testing.T) {
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "s3cr3t")
	setTCPManifestEnv(t, "registry.example", "https")

	res := runBindings(rowsWith(), GateDeps{
		Probe: func(int) bool { t.Fatal("probe should not be called with a non-numeric manifest port"); return false },
		Spawn: func(string, int) (int, error) {
			t.Fatal("spawn should not be called with a non-numeric manifest port")
			return 0, nil
		},
	})
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy endpoint tcp://registry.example:https has a non-numeric port — synthetic will fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
}

// intreeRegistriesContent names upstream.example in the synthetic Strategy's
// `name = <url>` shape. ApplyInTreeBinding only string-replaces the upstream
// host, so one line covers every in-tree Strategy.
const intreeRegistriesContent = "main = https://upstream.example/\n"

// intreeRepoAwareRow binds through a repo-aware home config, which excludes it
// from the in-tree rewrite loop even though it names an InTreeConfigPath.
var intreeRepoAwareRow = ecosystem.Strategy{
	Name:             "stub-repo-aware",
	InTreeConfigPath: ".stub-repo-aware/registries",
	HomeConfig: &ecosystem.HomeConfig{
		HomeEnvVar:          "STUB_REPO_AWARE_HOME",
		HomeRelativeDefault: ".stub-repo-aware",
		ConfigPath:          "config",
		Render:              func(int, string, []registrymanifest.Route) (string, bool) { return "", false },
	},
	RepoAwareHomeConfig: renderRepoAware,
}

// renderRepoAware is intreeRepoAwareRow's renderer: it echoes what the engine
// hands a repo-aware renderer into the home config, exports one placeholder
// per route and warns once, both only when the repo's own config is non-empty.
func renderRepoAware(port int, prefix string, routes []registrymanifest.Route, repoConfig string) (string, []ecosystem.EnvExport, []string) {
	var b strings.Builder
	b.WriteString("port=" + strconv.Itoa(port) + " prefix=" + prefix + " repo=" + strconv.Quote(repoConfig) + "\n")
	var exports []ecosystem.EnvExport
	for _, r := range routes {
		b.WriteString("route=" + r.Prefix + " path=" + r.Ecosystems.Path("stub-repo-aware") + "\n")
		if repoConfig != "" {
			exports = append(exports, ecosystem.EnvExport{Name: "STUB_REPO_AWARE_" + strings.ToUpper(r.Prefix) + "_TOKEN", Value: "placeholder"})
		}
	}
	var warnings []string
	if repoConfig != "" {
		warnings = []string{"==> WARNING: stub-repo-aware read its repo config for prefix " + prefix}
	}
	return b.String(), exports, warnings
}

// AC1 for issue #3141: one in-tree apply runs both in-tree apply modes off one
// ResolveGate result and must probe/spawn the Forwarder exactly once. probe
// always reports "not ready", so a gate resolved per mode would spawn twice.
// The repo-aware Strategy is a stub: the synthetic Strategy has no repo-aware
// home config, and one carrying it is excluded from the in-tree rewrite.
func TestApplyInTree_SharedGateSpawnsForwarderAtMostOnceAcrossBothModes(t *testing.T) {
	dir := newEmptyTestRepo(t)
	writeConfig(t, dir, synthetic.Strategy.InTreeConfigPath, intreeRegistriesContent, true)

	socketPath := shortUnixSocketPath(t)
	listenOnFakeSocket(t, socketPath)
	setUnixManifestEnv(t, socketPath, registrymanifest.Route{Prefix: "r0", UpstreamHost: "upstream.example"})

	spawnCalls := 0
	var out bytes.Buffer
	gate := ResolveGate(&out, GateDeps{
		Probe:        probeNever, // never ready
		Spawn:        func(string, int) (int, error) { spawnCalls++; return 0, nil },
		LookPath:     lookPathFound,
		Timeout:      20 * time.Millisecond,
		PollInterval: 5 * time.Millisecond,
	})
	if !ApplyInTree(&out, dir, rowsWith(intreeRepoAwareRow), gate, nil) {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", out.String())
	}
	if spawnCalls != 1 {
		t.Errorf("spawn called %d times across one ApplyInTree running both in-tree apply modes, want exactly 1 (issue #3141's shared gate)", spawnCalls)
	}
	if got := strings.Count(out.String(), "did not start listening"); got != 2 {
		t.Errorf("out = %q, want the timeout warning exactly twice (once per mode -- in-tree rewrite, repo-aware home config -- from the one shared gate result), got %d", out.String(), got)
	}

	got, err := os.ReadFile(filepath.Join(dir, synthetic.Strategy.InTreeConfigPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != intreeRegistriesContent {
		t.Errorf("in-tree config changed, want byte-for-byte unchanged when the Forwarder never becomes ready")
	}
}
