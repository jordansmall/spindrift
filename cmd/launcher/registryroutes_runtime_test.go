package main

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryroutes"
	"spindrift.dev/launcher/internal/registryvocab"
	"spindrift.dev/launcher/internal/runtimetrust"
	"spindrift.dev/launcher/internal/testutil"
)

var (
	runtimeRows = []ecosystem.Strategy{
		{Name: "nodeish", Runtime: runtimetrust.Node},
		{Name: "erlangish", Runtime: "Erlang"},
		{Name: "unsetish"},
	}
)

func routeOn(host string, ecosystems ...string) registryproxy.Route {
	r := registryproxy.Route{MatchHost: host, Upstream: "https://" + host}
	for _, e := range ecosystems {
		r.EnforcedSubtrees = append(r.EnforcedSubtrees, registryvocab.Subtree{Ecosystem: e, Path: "/" + e})
	}
	return r
}

func TestCheckBinding_InterceptRefusesUnsupportedRuntimeNamingRouteAndRuntime(t *testing.T) {
	routes := []registryproxy.Route{routeOn("ok.example.com", "nodeish"), routeOn("hex.example.com", "erlangish")}
	err := checkBinding(registryvocab.BindingIntercept, func() []registryproxy.Route { return routes }, runtimeRows)
	if err == nil {
		t.Fatal("checkBinding() = nil, want a refusal of the unsupported runtime")
	}
	for _, want := range []string{"hex.example.com", "Erlang", "erlangish"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("checkBinding() error = %q, want it to contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "ok.example.com") {
		t.Errorf("checkBinding() error = %q, want it not to name the supported route", err)
	}
}

func TestCheckBinding_InterceptRefusesEmptyRuntime(t *testing.T) {
	routes := []registryproxy.Route{routeOn("x.example.com", "unsetish")}
	err := checkBinding(registryvocab.BindingIntercept, func() []registryproxy.Route { return routes }, runtimeRows)
	if err == nil || !strings.Contains(err.Error(), "x.example.com") {
		t.Fatalf("checkBinding() error = %v, want a refusal naming x.example.com", err)
	}
}

func TestCheckBinding_InterceptRefusesEcosystemWithNoStrategy(t *testing.T) {
	routes := []registryproxy.Route{routeOn("a.example.com", "ghost")}
	err := checkBinding(registryvocab.BindingIntercept, func() []registryproxy.Route { return routes }, runtimeRows)
	if err == nil {
		t.Fatal("checkBinding() = nil, want a refusal of the ecosystem with no Strategy")
	}
	for _, want := range []string{"a.example.com", "ghost", "no Ecosystem Strategy"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("checkBinding() error = %q, want it to contain %q", err, want)
		}
	}
}

func TestCheckBinding_PassesWhereNothingIsRefused(t *testing.T) {
	declared := registryproxy.Route{MatchHost: "declared.example.com", Upstream: "https://declared.example.com"}
	tests := []struct {
		name    string
		binding registryvocab.Binding
		routes  []registryproxy.Route
	}{
		{"intercept supported runtime", registryvocab.BindingIntercept, []registryproxy.Route{routeOn("a.example.com", "nodeish")}},
		{"intercept declared-path route has no ecosystem", registryvocab.BindingIntercept, []registryproxy.Route{declared}},
		{"config unsupported runtime", registryvocab.BindingConfig, []registryproxy.Route{routeOn("hex.example.com", "erlangish")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkBinding(tt.binding, func() []registryproxy.Route { return tt.routes }, runtimeRows); err != nil {
				t.Fatalf("checkBinding() error = %v, want nil", err)
			}
		})
	}
}

func TestCheckBinding_ConfigBindingNeverDerivesRoutes(t *testing.T) {
	called := false
	if err := checkBinding(registryvocab.BindingConfig, func() []registryproxy.Route { called = true; return nil }, runtimeRows); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Error("checkBinding() derived routes under Config Binding, want it lazy")
	}
}

func TestRegistryRouteRuntimeChecks_ReportEachRoutesRuntimes(t *testing.T) {
	file := []registryroutes.Route{{MatchHost: "a.example.com"}, {MatchHost: "declared.example.com"}}
	derive := func() ([]registryproxy.Route, map[string]error) {
		return []registryproxy.Route{routeOn("a.example.com", "nodeish", "erlangish"), {MatchHost: "declared.example.com"}}, nil
	}
	checks := registryRouteRuntimeChecks(registryvocab.BindingConfig, file, derive, runtimeRows)
	out, err := checkByName(t, checks, registryRouteRuntimeCheckName("a.example.com")).Probe()
	if err != nil {
		t.Fatalf("Probe() under Config Binding error = %v, want nil", err)
	}
	for _, want := range []string{"nodeish: Node (supported)", "erlangish: Erlang (unsupported)"} {
		if !strings.Contains(out.(string), want) {
			t.Errorf("output = %q, want it to contain %q", out, want)
		}
	}
	out, err = checkByName(t, checks, registryRouteRuntimeCheckName("declared.example.com")).Probe()
	if err != nil || !strings.Contains(out.(string), "exempt") {
		t.Errorf("declared-path Probe() = %v, %v, want an exempt note and no error", out, err)
	}
}

func TestRegistryRouteRuntimeChecks_InterceptFailsOnUnsupportedRuntime(t *testing.T) {
	file := []registryroutes.Route{{MatchHost: "hex.example.com"}}
	derive := func() ([]registryproxy.Route, map[string]error) {
		return []registryproxy.Route{routeOn("hex.example.com", "erlangish")}, nil
	}
	checks := registryRouteRuntimeChecks(registryvocab.BindingIntercept, file, derive, runtimeRows)
	_, err := checkByName(t, checks, registryRouteRuntimeCheckName("hex.example.com")).Probe()
	if err == nil || !strings.Contains(err.Error(), "Erlang") {
		t.Fatalf("Probe() error = %v, want a refusal naming Erlang", err)
	}
}

func TestRegistryRouteRuntimeChecks_EcosystemWithNoStrategyIsUnsupported(t *testing.T) {
	file := []registryroutes.Route{{MatchHost: "a.example.com"}}
	derive := func() ([]registryproxy.Route, map[string]error) {
		return []registryproxy.Route{routeOn("a.example.com", "ghost")}, nil
	}
	const want = "ghost: no Strategy (unsupported)"

	config := registryRouteRuntimeChecks(registryvocab.BindingConfig, file, derive, runtimeRows)
	out, err := checkByName(t, config, registryRouteRuntimeCheckName("a.example.com")).Probe()
	if err != nil || !strings.Contains(out.(string), want) {
		t.Errorf("Config Probe() = %v, %v, want %q and no error", out, err, want)
	}

	intercept := registryRouteRuntimeChecks(registryvocab.BindingIntercept, file, derive, runtimeRows)
	_, err = checkByName(t, intercept, registryRouteRuntimeCheckName("a.example.com")).Probe()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Intercept Probe() error = %v, want a refusal containing %q", err, want)
	}
}

func TestBuildRegistryProxyRoutes_InterceptRefusesUnsupportedRuntimeNamingRouteAndRuntime(t *testing.T) {
	stubRouteDriftCheckout(t)
	repoDir := t.TempDir()
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	erlang := synthetic.Strategy
	erlang.Runtime = "Erlang"
	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, "binding = \"intercept\"\n[[routes]]\nmatch-host = \"host.example.com\"\n")
	routes, binding, err := buildRegistryProxyRoutes(c, []ecosystem.Strategy{erlang})
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want the unsupported runtime refused at launch")
	}
	if routes != nil || binding != "" {
		t.Errorf("buildRegistryProxyRoutes() = %+v, %q on error, want nil routes and no binding", routes, binding)
	}
	for _, want := range []string{"host.example.com", "Erlang"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestBuildRegistryProxyRoutes_InterceptRefusesUnsupportedRuntimeOnDeclaredPathPin(t *testing.T) {
	stubRouteDriftCheckout(t)
	repoDir := t.TempDir()
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	erlang := synthetic.Strategy
	erlang.Runtime = "Erlang"
	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, "binding = \"intercept\"\n[[routes]]\nmatch-host = \"host.example.com\"\npath-set = \"declared\"\nallow = [\"/index\"]\n")
	_, _, err := buildRegistryProxyRoutes(c, []ecosystem.Strategy{erlang})
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want the pinned host's unsupported runtime refused at launch")
	}
	for _, want := range []string{"host.example.com", "Erlang", "has no Runtime trust table row"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

func TestRegistryRouteRuntimeChecks_DerivesOncePerReportNotAtConstruction(t *testing.T) {
	file := []registryroutes.Route{{MatchHost: "a.example.com"}, {MatchHost: "b.example.com"}}
	calls := 0
	derive := func() ([]registryproxy.Route, map[string]error) {
		calls++
		return []registryproxy.Route{routeOn("a.example.com", "nodeish"), routeOn("b.example.com", "nodeish")}, nil
	}
	checks := registryRouteRuntimeChecks(registryvocab.BindingConfig, file, derive, runtimeRows)
	if calls != 0 {
		t.Fatalf("derive ran %d times at construction, want 0", calls)
	}
	for _, ch := range checks {
		if _, err := ch.Probe(); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Errorf("derive ran %d times across these rows, want 1", calls)
	}
}

// The rows are report-only: classify decides doctor's exit status, so these
// rows never change it. The registry-proxy-routes row owns the Intercept
// refusal of an unsupported runtime, through checkBinding.
func TestDoctorCheckSets_WiresRegistryRouteRuntimeRowIntoReportOnly(t *testing.T) {
	// Only because doctorCheckSets also builds the drift and profile rows; the
	// runtime row needs no checkout.
	withDriftRepoDir(t, t.TempDir())
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_RUNTIME_WIRING" }
`)
	name := registryRouteRuntimeCheckName("registry.example.com")
	classify, report := doctorCheckSets(c)
	ch := checkByName(t, report, name)
	if ch.Tier != doctor.Advisory {
		t.Errorf("Tier = %v, want Advisory", ch.Tier)
	}
	for _, cc := range classify {
		if cc.Name == name {
			t.Errorf("classify contains %q, want it report-only", cc.Name)
		}
	}
}

func TestRegistryRouteRuntimeChecks_DeriveFailureDegradesOnlyThatRoute(t *testing.T) {
	file := []registryroutes.Route{{MatchHost: "bad.example.com"}, {MatchHost: "ok.example.com"}}
	derive := func() ([]registryproxy.Route, map[string]error) {
		return []registryproxy.Route{{MatchHost: "bad.example.com"}, routeOn("ok.example.com", "nodeish")},
			map[string]error{"bad.example.com": errors.New("boom")}
	}
	checks := registryRouteRuntimeChecks(registryvocab.BindingConfig, file, derive, runtimeRows)

	_, err := checkByName(t, checks, registryRouteRuntimeCheckName("bad.example.com")).Probe()
	if !errors.Is(err, doctor.ErrDegraded) {
		t.Fatalf("bad Probe() error = %v, want ErrDegraded", err)
	}
	for _, want := range []string{"boom"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
	out, err := checkByName(t, checks, registryRouteRuntimeCheckName("ok.example.com")).Probe()
	if err != nil || !strings.Contains(out.(string), "nodeish: Node (supported)") {
		t.Errorf("sibling Probe() = %v, %v, want its runtime report and no error", out, err)
	}
}

// A failed derivation cannot tell a pin on a derived host from one on an
// underived host, so the exempt note would be unfounded for a Declared-path
// route.
func TestRegistryRouteRuntimeChecks_DeclaredPathRouteIsDegradedOnDeriveFailure(t *testing.T) {
	file := []registryroutes.Route{{MatchHost: "declared.example.com", DeclaredPathSet: true}}
	derive := func() ([]registryproxy.Route, map[string]error) {
		return []registryproxy.Route{{MatchHost: "declared.example.com"}},
			map[string]error{"declared.example.com": errors.New("boom")}
	}
	checks := registryRouteRuntimeChecks(registryvocab.BindingIntercept, file, derive, runtimeRows)
	_, err := checkByName(t, checks, registryRouteRuntimeCheckName("declared.example.com")).Probe()
	if !errors.Is(err, doctor.ErrDegraded) || !strings.Contains(err.Error(), "boom") {
		t.Errorf("Probe() error = %v, want ErrDegraded containing %q", err, "boom")
	}
}

func TestDoctorCheckSets_RuntimeRowIsDegradedWhenDeriveFails(t *testing.T) {
	withDriftRepoDir(t, "")
	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_RUNTIME_DEGRADED" }
`)
	_, report := doctorCheckSets(c)
	_, err := checkByName(t, report, registryRouteRuntimeCheckName("registry.example.com")).Probe()
	if !errors.Is(err, doctor.ErrDegraded) {
		t.Fatalf("Probe() error = %v, want ErrDegraded", err)
	}
	if n := strings.Count(err.Error(), `"registry.example.com"`); n != 1 {
		t.Errorf("error = %q names the host %d times, want once", err, n)
	}
}

// A Declared-path route pinning a host the Target repo names is accepted, and
// its allow replaces the derived set, but the pin's client side is still bound
// to the Ecosystem Strategy, so its Runtime-trust row reports that runtime.
func TestRegistryRouteRuntimeChecks_DeclaredPathRouteOnDerivedHostReportsEcosystemStrategyRuntime(t *testing.T) {
	out, err := declaredPathRuntimeProbe(t, "registry.example.com")
	if want := synthetic.Strategy.Name + ": Node (supported)"; err != nil || !strings.Contains(out.(string), want) {
		t.Errorf("Probe() = %v, %v, want a supported runtime row containing %q and no error", out, err, want)
	}
}

// A Declared-path route on a host no Ecosystem Strategy derives has nothing
// bound to a runtime, so it stays exempt.
func TestRegistryRouteRuntimeChecks_DeclaredPathRouteOnUnderivedHostStaysExempt(t *testing.T) {
	out, err := declaredPathRuntimeProbe(t, "other.example.com")
	if err != nil || out != "no derived ecosystem, exempt from Runtime trust" {
		t.Errorf("Probe() = %v, %v, want the exempt note and no error", out, err)
	}
}

// declaredPathRuntimeProbe probes the Runtime-trust row of a Declared-path
// route on host, against a Target repo whose only registry is on
// registry.example.com.
func declaredPathRuntimeProbe(t *testing.T, host string) (any, error) {
	t.Helper()
	checkout := mustSeedableCheckout(t)
	testutil.WriteFixture(t, checkout, synthetic.Strategy.InTreeConfigPath, "main = https://registry.example.com/index\n")
	testutil.GitRun(t, checkout, "add", synthetic.Strategy.InTreeConfigPath)
	testutil.GitRun(t, checkout, "commit", "-m", "add registry config")
	withDriftRepoDir(t, checkout)
	c := minimalValidLocalConfigForRoutes(filepath.Join(t.TempDir(), "missing.git"))
	file := []registryroutes.Route{{MatchHost: host, DeclaredPathSet: true, Allow: []string{"/index"}}}
	derive := func() ([]registryproxy.Route, map[string]error) {
		return resolvePreSeedUpstreams(c, []registryproxy.Route{{MatchHost: host, DeclaredPathSet: true, Allow: []string{"/index"}}}, resolveRows)
	}
	if _, errs := derive(); errs[host] != nil {
		t.Fatal("setup: want ApplyToRoute to accept the Declared-path route")
	}
	nodeSynthetic := synthetic.Strategy
	nodeSynthetic.Runtime = runtimetrust.Node
	checks := registryRouteRuntimeChecks(registryvocab.BindingIntercept, file, derive, []ecosystem.Strategy{nodeSynthetic})
	return checkByName(t, checks, registryRouteRuntimeCheckName(host)).Probe()
}

// routeEcosystemRuntimes de-duplicates the repeats PinnedEcosystems carries
// and the ecosystems EnforcedSubtrees shares with it.
func TestRouteEcosystemRuntimes_DeduplicatesPinnedAndEnforcedEcosystems(t *testing.T) {
	r := routeOn("host.example.com", "erlangish", "nodeish")
	r.PinnedEcosystems = []string{"nodeish", "nodeish", "erlangish"}

	var got []string
	for _, er := range routeEcosystemRuntimes(r, runtimeRows) {
		got = append(got, er.Ecosystem)
	}
	if want := []string{"nodeish", "erlangish"}; !slices.Equal(got, want) {
		t.Errorf("ecosystems = %v, want %v", got, want)
	}
}
