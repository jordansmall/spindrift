package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/registrypathset"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryvocab"
	"spindrift.dev/launcher/internal/testutil"
)

// These tests drive route resolution over the synthetic Strategy and a twin so
// a host can declare two ecosystems at once; the real Strategies' declaration
// shapes are pinned by the corpora under internal/ecosystem.
var (
	twinRow     = synthetic.Twin("twin")
	otherRow    = synthetic.Twin("other")
	resolveRows = []ecosystem.Strategy{synthetic.Strategy, twinRow}
	threeRows   = []ecosystem.Strategy{synthetic.Strategy, twinRow, otherRow}
)

// Production reaches resolveRegistryRoutesFromFile's read-error wrapper only
// through buildRegistryProxyRoutes, which the checks.go registry-proxy-routes
// row's identical read always shadows by failing first, so this test calls it
// directly.
func TestResolveRegistryRoutesFromFile_MissingFile_WrapsReadError(t *testing.T) {
	missing := t.TempDir() + "/does-not-exist.toml"

	routes, _, err := resolveRegistryRoutesFromFile(missing, resolveRows)
	if err == nil {
		t.Fatal("resolveRegistryRoutesFromFile() = nil error, want an error: the file doesn't exist")
	}
	if routes != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() routes = %+v, want nil", routes)
	}
	if !strings.Contains(err.Error(), "reading REGISTRY_PROXY_ROUTES_FILE") {
		t.Errorf("resolveRegistryRoutesFromFile() error = %q, want it to contain %q", err.Error(), "reading REGISTRY_PROXY_ROUTES_FILE")
	}
	if !strings.Contains(err.Error(), missing) {
		t.Errorf("resolveRegistryRoutesFromFile() error = %q, want it to name the unreadable path %q", err.Error(), missing)
	}
}

// The Parse failure must come back as Parse's own error, not swallowed or
// re-wrapped.
func TestResolveRegistryRoutesFromFile_InvalidTOML_PropagatesParseError(t *testing.T) {
	invalid := writeRoutesFile(t, `not valid toml [[[`)

	routes, _, err := resolveRegistryRoutesFromFile(invalid, resolveRows)
	if err == nil {
		t.Fatal("resolveRegistryRoutesFromFile() = nil error, want an error: the file is not valid TOML")
	}
	if routes != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() routes = %+v, want nil", routes)
	}
	if !strings.Contains(err.Error(), "registryroutes:") {
		t.Errorf("resolveRegistryRoutesFromFile() error = %q, want registryroutes.Parse's own \"registryroutes: parsing routes file\" wrapper", err.Error())
	}
}

// The wrap under test is resolveRegistryRoutesFromFile's own; production
// reaches the checks.go Peek gate's wrap instead, and
// TestBootstrap_RegistryProxyRoutesFile_ResolveFailure_ChecksGateNamesRoute
// covers that gate.
func TestResolveRegistryRoutesFromFile_ResolveFailure_NamesRoute(t *testing.T) {
	path := writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_RESOLVE_CRED_DOES_NOT_EXIST" }
`)

	routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
	if err == nil {
		t.Fatal("resolveRegistryRoutesFromFile() = nil error, want an error: the route's env credential is unresolvable")
	}
	if routes != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() routes = %+v, want nil", routes)
	}
	if !strings.Contains(err.Error(), `resolving credential for route "registry.example.com"`) {
		t.Errorf(`resolveRegistryRoutesFromFile() error = %q, want it to contain %q`, err.Error(), `resolving credential for route "registry.example.com"`)
	}
}

func TestResolveRegistryRoutesFromFile_ValidFile_ResolvesCredential(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_ROUTES_HAPPY_CRED", "s3kr1t")
	path := writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
upstream-origin = "https://registry.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_HAPPY_CRED" }
`)

	routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
	if err != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("resolveRegistryRoutesFromFile() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	if got.MatchHost != "registry.example.com" {
		t.Errorf("routes[0].MatchHost = %q, want %q", got.MatchHost, "registry.example.com")
	}
	if got.UpstreamOrigin != "https://registry.example.com" {
		t.Errorf("routes[0].UpstreamOrigin = %q, want %q", got.UpstreamOrigin, "https://registry.example.com")
	}
	if got.AuthScheme != "bearer" {
		t.Errorf("routes[0].AuthScheme = %q, want %q", got.AuthScheme, "bearer")
	}
	if got.Credential != "s3kr1t" {
		t.Errorf("routes[0].Credential = %q, want %q", got.Credential, "s3kr1t")
	}
}

// A [routes.ecosystems.<name>] block (ADR 0048, issue #3405) is read onto the
// Route's Ecosystems block, the only place a per-ecosystem declaration travels
// (issues #3259, #3404); the fixture carries the generic path key and a
// Strategy-only key.
func TestResolveRegistryRoutesFromFile_RouteDeclarationBlockReadIntoEcosystems(t *testing.T) {
	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"

[routes.ecosystems.synthetic]
path = "/mirror"
mirror-path = "/other"
`)

	routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
	if err != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("resolveRegistryRoutesFromFile() = %d routes, want 1", len(routes))
	}
	if want := "/mirror"; routes[0].Ecosystems.Path(synthetic.Strategy.Name) != want {
		t.Errorf("routes[0].Ecosystems.Path(synthetic) = %q, want %q", routes[0].Ecosystems.Path(synthetic.Strategy.Name), want)
	}
	if got, want := routes[0].Ecosystems[synthetic.Strategy.Name]["mirror-path"], "/other"; got != want {
		t.Errorf("routes[0].Ecosystems[synthetic][mirror-path] = %v, want %q", got, want)
	}
}

// Every production route table must carry a Prefix (issue #3142), and only
// buildRegistryProxyRoutes runs registryproxy.AssignPrefixes.
func TestBuildRegistryProxyRoutes_FilePath_AssignsPrefixes(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_ROUTES_PREFIX_CRED", "s3kr1t")
	path := writeRoutesFile(t, `
[[routes]]
match-host = "crates.example.com"
upstream-origin = "https://crates.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_PREFIX_CRED" }

[routes.ecosystems.synthetic]
mirror-path = "/other"
`)

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	if routes[0].Prefix == "" {
		t.Error("routes[0].Prefix is empty, want AssignPrefixes to have set it")
	}
	if got, want := routes[0].Ecosystems[synthetic.Strategy.Name]["mirror-path"], "/other"; got != want {
		t.Errorf("routes[0].Ecosystems[synthetic][mirror-path] = %v, want %q", got, want)
	}
}

// Issue #3145: with no routes file, dispatch behaves exactly as a proxy-less
// one; the scalar REGISTRY_PROXY_* knobs are retired (ADR 0044/0045).
func TestBuildRegistryProxyRoutes_NoRoutesFile_ReturnsNil(t *testing.T) {
	c := config{}

	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if routes != nil {
		t.Fatalf("buildRegistryProxyRoutes() = %+v, want nil", routes)
	}
}

// resolveRegistryRoutesFromFile does no derivation (buildRegistryProxyRoutes's
// job), so a caller needing only parse and credentials works with no Target-repo
// checkout.
func TestResolveRegistryRoutesFromFile_HostRooted_LeavesUpstreamEmpty(t *testing.T) {
	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
	if err != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("resolveRegistryRoutesFromFile() = %d routes, want 1", len(routes))
	}
	if routes[0].Upstream != "" {
		t.Errorf("routes[0].Upstream = %q, want empty (unresolved until buildRegistryProxyRoutes)", routes[0].Upstream)
	}
}

// When registryRouteDriftRepoDirFn resolves no checkout at all (repoDir == ""),
// the launch must fail naming the match-host rather than serve the route
// unenforced.
func TestBuildRegistryProxyRoutes_HostRooted_NoRepoCheckout_FailsClosed(t *testing.T) {
	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	orig := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return "", nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = orig })

	c := config{Knobs: inputdoc.Knobs{RegistryProxyRoutesFile: path}}
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: no Target-repo checkout is available")
	}
	if routes != nil {
		t.Fatalf("buildRegistryProxyRoutes() routes = %+v, want nil", routes)
	}
	if !strings.Contains(err.Error(), "host.example.com") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to name the host-rooted route %q", err.Error(), "host.example.com")
	}
}

// c.CodeForge is unset, so checkoutIsTargetRepo refuses to identify the
// checkout as the Target repo and the route must fail closed, as the doctor
// drift row does.
func TestBuildRegistryProxyRoutes_HostRooted_NotTargetRepo_FailsClosed(t *testing.T) {
	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	orig := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = orig })

	c := config{Knobs: inputdoc.Knobs{RegistryProxyRoutesFile: path}}
	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: the resolved checkout is not the Target repo")
	}
	if !strings.Contains(err.Error(), "host.example.com") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to name the host-rooted route %q", err.Error(), "host.example.com")
	}
}

// The Target repo checkout resolves fine but declares no registry on that host,
// so the derived path-set has no HostPathSet for it and the route must fail
// closed naming its own match-host.
func TestBuildRegistryProxyRoutes_HostRooted_NoMatchingHost_FailsClosed(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://other.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: the repo declares no registry on host.example.com")
	}
	if !strings.Contains(err.Error(), "host.example.com") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to name the host-rooted route %q", err.Error(), "host.example.com")
	}
}

func TestBuildRegistryProxyRoutes_HostRooted_DerivesUpstreamAndEnforcedPaths(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	if got.Upstream != "https://host.example.com" {
		t.Errorf("routes[0].Upstream = %q, want %q", got.Upstream, "https://host.example.com")
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index"}) {
		t.Errorf("routes[0].EnforcedPaths = %v, want %v", got.EnforcedPaths, []string{"/index"})
	}
}

// A third-party forge row inside a matching checkout derives from that
// checkout like a first-party one, rather than failing closed for want of a
// Target-repo checkout.
func TestBuildRegistryProxyRoutes_HostRooted_DerivesUpstream_ThirdPartyForgeRow(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")
	withDriftRepoDir(t, repoDir)
	withDriftOriginRemote(t, "https://git.example/o/r.git")

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := useThirdPartyForgeRow(t, fixtureModule(t, "forge-pr.wasm"))
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 || !reflect.DeepEqual(routes[0].EnforcedPaths, []string{"/index"}) {
		t.Errorf("buildRegistryProxyRoutes() = %+v, want one route enforcing /index", routes)
	}
}

// A checkout whose origin names a different repo on the third-party forge's
// host is not the Target repo, so the route still fails closed.
func TestBuildRegistryProxyRoutes_HostRooted_ThirdPartyForgeRow_MismatchedOrigin_FailsClosed(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")
	withDriftRepoDir(t, repoDir)
	withDriftOriginRemote(t, "https://git.example/o/other.git")

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := useThirdPartyForgeRow(t, fixtureModule(t, "forge-pr.wasm"))
	c.RegistryProxyRoutesFile = path
	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil || !strings.Contains(err.Error(), "need a Target-repo checkout") || !strings.Contains(err.Error(), "none is available here") {
		t.Errorf("buildRegistryProxyRoutes() error = %v, want the no-Target-repo-checkout error", err)
	}
}

// The production seam stops at the working directory, so a launch from a
// subdirectory of a matching checkout still fails closed, and the error says
// the top of the checkout is what is needed.
func TestBuildRegistryProxyRoutes_HostRooted_SubdirOfCheckout_FailsClosed(t *testing.T) {
	root := checkoutDir(t)
	testutil.WriteFixture(t, root, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")
	nested := filepath.Join(root, "sub", "dir")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	withDriftMatchingRemote(t)

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil || !strings.Contains(err.Error(), "none is available here") || !strings.Contains(err.Error(), "top of a checkout") {
		t.Errorf("buildRegistryProxyRoutes() error = %v, want the no-checkout error naming the top of a checkout", err)
	}
}

func withDriftOriginRemote(t *testing.T, remote string) {
	t.Helper()
	orig := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return remote }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = orig })
}

// checkoutIsTargetRepo follows GH_HOST (issue #3912), so a GitHub Enterprise
// origin must derive routes the same way a github.com one does, not fail
// closed as if the checkout weren't the Target repo.
func TestBuildRegistryProxyRoutes_HostRooted_DerivesUpstream_UnderGHHost(t *testing.T) {
	t.Setenv("GH_HOST", "ghe.example.com")

	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@ghe.example.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	if _, _, err := buildRegistryProxyRoutes(c, resolveRows); err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil: a GH_HOST-matching origin must derive routes", err)
	}
}

// Issue #3258 AC3: one "allow" line in the route TOML patches the derivation gap
// of a repo whose config only derives "/index", so EnforcedPaths ends up covering
// both the derived and the allow-declared path.
func TestBuildRegistryProxyRoutes_HostRooted_AllowExtendsDerivedPaths(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
allow = ["/dl"]
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index", "/dl"}) {
		t.Errorf("routes[0].EnforcedPaths = %v, want %v", got.EnforcedPaths, []string{"/index", "/dl"})
	}
}

// Issue #3258's acceptance demo: wired into registryproxy.New, a request under
// the allow-only "/dl" path forwards like one under the derived "/index" path,
// while a path under neither still 403s; allow never loosens host-rooted
// enforcement.
func TestBuildRegistryProxyRoutes_HostRooted_AllowPathForwardsLikeDerivedPath(t *testing.T) {
	var gotPaths []string
	var gotAuths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		gotAuths = append(gotAuths, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	repoDir := t.TempDir()
	upstreamHost := strings.TrimPrefix(strings.TrimPrefix(upstream.URL, "http://"), "https://")
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = http://"+upstreamHost+"/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	t.Setenv("SPINDRIFT_TEST_ALLOW_LOOP_CRED", "s3kr1t")
	path := writeRoutesFile(t, `
[[routes]]
match-host = "`+upstreamHost+`"
allow = ["/dl"]
credential = { env = "SPINDRIFT_TEST_ALLOW_LOOP_CRED" }
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}

	p, err := registryproxy.New(routes, nil)
	if err != nil {
		t.Fatalf("registryproxy.New() error = %v, want nil", err)
	}
	prefix := routes[0].Prefix

	for _, tc := range []string{"/" + prefix + "/index/pkg", "/" + prefix + "/dl/pkg"} {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc, nil)
		p.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want %d", tc, rr.Code, http.StatusOK)
		}
	}

	wantPaths := []string{"/index/pkg", "/dl/pkg"}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("upstream saw paths %v, want %v", gotPaths, wantPaths)
	}
	for i, auth := range gotAuths {
		if want := "Bearer s3kr1t"; auth != want {
			t.Errorf("request %d: upstream got Authorization %q, want %q", i, auth, want)
		}
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/"+prefix+"/other/pkg", nil)
	p.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("path outside derived and allow sets: status = %d, want %d", rr.Code, http.StatusForbidden)
	}
}

// Issue #3259: ApplyToRoute tags each derived path with its declaring ecosystem
// in EnforcedSubtrees, not just the flat EnforcedPaths. The fixture declares a
// synthetic and a twin registry on one host so each must get its own tag.
func TestBuildRegistryProxyRoutes_HostRooted_DerivesEnforcedSubtrees(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")
	testutil.WriteFixture(t, repoDir, twinRow.InTreeConfigPath, "main = https://host.example.com/two\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0].EnforcedSubtrees
	want := []registryvocab.Subtree{
		{Ecosystem: synthetic.Strategy.Name, Path: "/index"},
		{Ecosystem: twinRow.Name, Path: "/two"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("routes[0].EnforcedSubtrees = %+v, want %+v", got, want)
	}
}

// registryproxy.New rejects a host-rooted Upstream carrying any path, so the
// Upstream assignment trims a trailing "/" from HostPathSet.Origin.
// registrypathset.Derive never emits one; this pins the defensive trim directly.
func TestApplyToRoute_TrimsTrailingSlashFromOrigin(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com"}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com/",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	if got.Upstream != "https://host.example.com" {
		t.Errorf("registrypathset.ApplyToRoute() Upstream = %q, want %q (trailing slash trimmed)", got.Upstream, "https://host.example.com")
	}
}

// Scoped rides the derived subtree into the route's EnforcedSubtrees (the
// manifest's enforcedPaths) while EnforcedPaths stays flat, so enforcement is
// unchanged.
func TestApplyToRoute_CarriesScopedIntoEnforcedSubtrees(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com"}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:   "host.example.com",
			Origin: "https://host.example.com",
			Subtrees: []registryvocab.Subtree{
				{Ecosystem: synthetic.Strategy.Name, Path: "/scoped", Scoped: true},
				{Ecosystem: synthetic.Strategy.Name, Path: "/plain"},
			},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	want := []registryvocab.Subtree{
		{Ecosystem: synthetic.Strategy.Name, Path: "/scoped", Scoped: true},
		{Ecosystem: synthetic.Strategy.Name, Path: "/plain"},
	}
	if !reflect.DeepEqual(got.EnforcedSubtrees, want) {
		t.Errorf("EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, want)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/scoped", "/plain"}) {
		t.Errorf("EnforcedPaths = %v, want [/scoped /plain]", got.EnforcedPaths)
	}
}

func TestApplyToRoute_NoMatchingHost_NamesRoute(t *testing.T) {
	route := registryproxy.Route{MatchHost: "unknown.example.com"}

	_, err := registrypathset.ApplyToRoute(route, map[string]registrypathset.HostPathSet{}, resolveRows)
	if err == nil {
		t.Fatal("registrypathset.ApplyToRoute() = nil error, want an error: no HostPathSet for this host")
	}
	if !strings.Contains(err.Error(), "unknown.example.com") {
		t.Errorf("registrypathset.ApplyToRoute() error = %q, want it to name %q", err.Error(), "unknown.example.com")
	}
	if !strings.Contains(err.Error(), "upstream-origin") {
		t.Errorf("registrypathset.ApplyToRoute() error = %q, want it to offer the upstream-origin remedy", err.Error())
	}
	if strings.Contains(err.Error(), "upstream-base-url") {
		t.Errorf("registrypathset.ApplyToRoute() error = %q, want it to never name the retired upstream-base-url knob", err.Error())
	}
}

// Issue #3258's additive merge: route.Allow lands in EnforcedPaths after every
// derived subtree, in declaration order.
func TestApplyToRoute_AllowAppendsAfterDerivedPaths(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com", Allow: []string{"/extra"}}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index", "/extra"}) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedPaths = %v, want %v", got.EnforcedPaths, []string{"/index", "/extra"})
	}
}

// A duplicated path would appear twice in the 403 body's path-set listing. The
// second Allow entry names a genuinely new path, so the dedupe must drop only
// the exact duplicate.
func TestApplyToRoute_AllowDuplicatingDerivedPathIsNotRepeated(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com", Allow: []string{"/index", "/extra"}}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index", "/extra"}) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedPaths = %v, want %v (duplicate /index collapsed, /extra still appended)", got.EnforcedPaths, []string{"/index", "/extra"})
	}
}

// The pre-#3400 shape kept only one ecosystem's subtrees; on a host declaring
// two ecosystems, one ecosystem's filter must not drop the other's tag.
func TestApplyToRoute_EnforcedSubtreesKeepsEveryEcosystemTagFromMixedEcosystems(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com"}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:   "host.example.com",
			Origin: "https://host.example.com",
			Subtrees: []registryvocab.Subtree{
				{Ecosystem: synthetic.Strategy.Name, Path: "/index-a"},
				{Ecosystem: twinRow.Name, Path: "/index"},
			},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index-a", "/index"}) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedPaths = %v, want %v", got.EnforcedPaths, []string{"/index-a", "/index"})
	}
	wantSubtrees := []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index-a"}, {Ecosystem: twinRow.Name, Path: "/index"}}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedSubtrees = %v, want %v", got.EnforcedSubtrees, wantSubtrees)
	}
}

// Two registries of one ecosystem share one host; derivation order must
// survive the projection into EnforcedSubtrees.
func TestApplyToRoute_EnforcedSubtreesTwoSameEcosystemSubtreesInDerivationOrder(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com"}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:   "host.example.com",
			Origin: "https://host.example.com",
			Subtrees: []registryvocab.Subtree{
				{Ecosystem: synthetic.Strategy.Name, Path: "/index-a"},
				{Ecosystem: synthetic.Strategy.Name, Path: "/index-b"},
			},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	wantSubtrees := []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index-a"}, {Ecosystem: synthetic.Strategy.Name, Path: "/index-b"}}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedSubtrees = %v, want %v", got.EnforcedSubtrees, wantSubtrees)
	}
}

// A [routes.ecosystems.<name>] "path" key lands its own tagged subtree and,
// deduped, its own EnforcedPaths entry.
func TestApplyToRoute_EcosystemsBlockDeclaredPathLandsTaggedSubtree(t *testing.T) {
	route := registryproxy.Route{
		MatchHost:  "host.example.com",
		Ecosystems: registryvocab.RouteEcosystems{twinRow.Name: registryvocab.RouteDeclaration{"path": "/declared"}},
	}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	wantPaths := []string{"/index", "/declared"}
	if !reflect.DeepEqual(got.EnforcedPaths, wantPaths) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedPaths = %v, want %v", got.EnforcedPaths, wantPaths)
	}
	wantSubtrees := []registryvocab.Subtree{
		{Ecosystem: synthetic.Strategy.Name, Path: "/index"},
		{Ecosystem: twinRow.Name, Path: "/declared"},
	}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, wantSubtrees)
	}
}

// The paths dedupe must never suppress the subtree tag when a declared path
// duplicates an Allow entry, or a binding renderer finds no entry tagged for
// the declaring ecosystem and silently renders an inert binding even though
// the path itself is enforced.
func TestApplyToRoute_DeclaredPathCollidingWithAllowStillTagsSubtree(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com", Allow: []string{"/mirror"}, Ecosystems: registryvocab.RouteEcosystems{twinRow.Name: registryvocab.RouteDeclaration{"path": "/mirror"}}}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index", "/mirror"}) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedPaths = %v, want %v (duplicate /mirror collapsed to one entry)", got.EnforcedPaths, []string{"/index", "/mirror"})
	}
	wantSubtrees := []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}, {Ecosystem: twinRow.Name, Path: "/mirror"}}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedSubtrees = %v, want %v (declared path must still tag EnforcedSubtrees despite colliding with Allow)", got.EnforcedSubtrees, wantSubtrees)
	}
}

// Two ecosystems are both configured at "/index": the declaring one must
// still land its own tagged EnforcedSubtrees entry alongside the derived
// one, while EnforcedPaths dedupes to a single occurrence.
func TestApplyToRoute_DeclaredPathCollidingWithDerivedSubtreeStillTagsSubtree(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com", Ecosystems: registryvocab.RouteEcosystems{twinRow.Name: registryvocab.RouteDeclaration{"path": "/index"}}}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, resolveRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index"}) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedPaths = %v, want %v (duplicate /index collapsed to one entry)", got.EnforcedPaths, []string{"/index"})
	}
	wantSubtrees := []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}, {Ecosystem: twinRow.Name, Path: "/index"}}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedSubtrees = %v, want %v (declared path must still tag EnforcedSubtrees despite colliding with an already-derived path)", got.EnforcedSubtrees, wantSubtrees)
	}
}

// Issue #3259: a declared path alone never establishes a host-rooted route's
// upstream origin, but it rides along once another ecosystem has
// established one, landing in both EnforcedPaths and EnforcedSubtrees.
func TestBuildRegistryProxyRoutes_HostRooted_DeclaredPathRidesAlongWithDerivedSubtree(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"

[routes.ecosystems.twin]
path = "/mirror"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	wantPaths := []string{"/index", "/mirror"}
	if !reflect.DeepEqual(got.EnforcedPaths, wantPaths) {
		t.Errorf("routes[0].EnforcedPaths = %v, want %v", got.EnforcedPaths, wantPaths)
	}
	wantSubtrees := []registryvocab.Subtree{
		{Ecosystem: synthetic.Strategy.Name, Path: "/index"},
		{Ecosystem: twinRow.Name, Path: "/mirror"},
	}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("routes[0].EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, wantSubtrees)
	}
}

// A declared path alone resolves no upstream origin, so the "declares no
// registry on that host" error must still fire, extended to name the
// declaration's own limitation by its [routes.ecosystems.twin] spelling.
func TestBuildRegistryProxyRoutes_HostRooted_DeclaredPathAlone_NoOriginFailsClosed(t *testing.T) {
	repoDir := t.TempDir()

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"

[routes.ecosystems.twin]
path = "/mirror"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: no other ecosystem's config is discoverable on this host")
	}
	if !strings.Contains(err.Error(), "host.example.com") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to name the host-rooted route %q", err.Error(), "host.example.com")
	}
	if !strings.Contains(err.Error(), "ecosystems.twin.path") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to mention ecosystems.twin.path's limitation", err.Error())
	}
	wantAdvice := "declare a discoverable " + synthetic.Strategy.Name + "/" + twinRow.Name + " registry"
	if !strings.Contains(err.Error(), wantAdvice) {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to contain %q", err.Error(), wantAdvice)
	}
}

// A route declaring no path for a Strategy must leave EnforcedSubtrees free of
// any entry tagged for it, even with another Strategy's declared path present:
// a stray tag would make that Strategy's binding renderer bind a registry the
// operator never asked for, aimed at another ecosystem's subtree.
func TestApplyToRoute_UndeclaredRowTagsNoSubtree(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com", Ecosystems: registryvocab.RouteEcosystems{twinRow.Name: registryvocab.RouteDeclaration{"path": "/declared"}}}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, threeRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	for _, sub := range got.EnforcedSubtrees {
		if sub.Ecosystem == otherRow.Name {
			t.Errorf("registrypathset.ApplyToRoute() EnforcedSubtrees = %+v, want no %q-tagged entry (the route declares no path for it)", got.EnforcedSubtrees, otherRow.Name)
		}
	}
}

// Two Strategies' declared paths coexist. Their blocks land in Strategy order,
// not declaration order, because declaredPaths walks the rows slice in its own
// load-bearing order.
func TestApplyToRoute_TwoDeclaredPathsCoexistBothTaggedInRowOrder(t *testing.T) {
	route := registryproxy.Route{MatchHost: "host.example.com", Ecosystems: registryvocab.RouteEcosystems{otherRow.Name: registryvocab.RouteDeclaration{"path": "/other-mirror"}, twinRow.Name: registryvocab.RouteDeclaration{"path": "/declared"}}}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:     "host.example.com",
			Origin:   "https://host.example.com",
			Subtrees: []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, threeRows)
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	wantPaths := []string{"/index", "/declared", "/other-mirror"}
	if !reflect.DeepEqual(got.EnforcedPaths, wantPaths) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedPaths = %v, want %v", got.EnforcedPaths, wantPaths)
	}
	wantSubtrees := []registryvocab.Subtree{
		{Ecosystem: synthetic.Strategy.Name, Path: "/index"},
		{Ecosystem: twinRow.Name, Path: "/declared"},
		{Ecosystem: otherRow.Name, Path: "/other-mirror"},
	}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("registrypathset.ApplyToRoute() EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, wantSubtrees)
	}
}

// Issue #3403: one host-rooted route may declare several Strategies' blocks,
// applied in Strategy order. A block with no path, only a Strategy-specific
// key, adds nothing to EnforcedPaths or EnforcedSubtrees and needs no origin,
// but the key must survive resolution.
func TestBuildRegistryProxyRoutes_HostRooted_DeclarationBlocksCoexist(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"

[routes.ecosystems.twin]
path = "/declared"

[routes.ecosystems.other]
path = "/other-mirror"

[routes.ecosystems.synthetic]
mirror-path = "/keyed"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, threeRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]

	wantPaths := []string{"/index", "/declared", "/other-mirror"}
	if !reflect.DeepEqual(got.EnforcedPaths, wantPaths) {
		t.Errorf("routes[0].EnforcedPaths = %v, want %v", got.EnforcedPaths, wantPaths)
	}
	wantSubtrees := []registryvocab.Subtree{
		{Ecosystem: synthetic.Strategy.Name, Path: "/index"},
		{Ecosystem: twinRow.Name, Path: "/declared"},
		{Ecosystem: otherRow.Name, Path: "/other-mirror"},
	}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("routes[0].EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, wantSubtrees)
	}

	if want := "/declared"; got.Ecosystems.Path(twinRow.Name) != want {
		t.Errorf("routes[0].Ecosystems.Path(twin) = %q, want %q", got.Ecosystems.Path(twinRow.Name), want)
	}
	if want := "/other-mirror"; got.Ecosystems.Path(otherRow.Name) != want {
		t.Errorf("routes[0].Ecosystems.Path(other) = %q, want %q", got.Ecosystems.Path(otherRow.Name), want)
	}
	if gotKey, want := got.Ecosystems[synthetic.Strategy.Name]["mirror-path"], "/keyed"; gotKey != want {
		t.Errorf("routes[0].Ecosystems[synthetic][mirror-path] = %v, want %q", gotKey, want)
	}
}

// Issue #3140: exercises the real Resolve path, not doctor's Peek, across the
// exec, npmrc, gradle-properties and env sources, pairing each credential with
// its route by match-host.
func TestResolveRegistryRoutesFromFile_MixedSources_ResolvesEachRouteCredential(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_ROUTES_MIXED_ENV_CRED", "tok-env")

	dir := t.TempDir()
	npmrcPath := filepath.Join(dir, "npmrc-creds")
	if err := os.WriteFile(npmrcPath, []byte("//npmrc.example.com/:_authToken=tok-npmrc\n"), 0o600); err != nil {
		t.Fatalf("writing npmrc fixture: %v", err)
	}
	propsPath := filepath.Join(dir, "props-creds")
	if err := os.WriteFile(propsPath, []byte("registryToken=tok-gradle\n"), 0o600); err != nil {
		t.Fatalf("writing gradle-properties fixture: %v", err)
	}

	path := writeRoutesFile(t, `
[[routes]]
match-host = "env.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_MIXED_ENV_CRED" }

[[routes]]
match-host = "exec.example.com"
credential = { exec = ["/bin/sh", "-c", "echo tok-exec"] }

[[routes]]
match-host = "npmrc.example.com"
credential = { npmrc = "`+npmrcPath+`" }

[[routes]]
match-host = "gradle.example.com"
credential = { gradle-properties = "`+propsPath+`", key = "registryToken" }
`)

	routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
	if err != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() error = %v, want nil", err)
	}
	want := map[string]string{
		"env.example.com":    "tok-env",
		"exec.example.com":   "tok-exec",
		"npmrc.example.com":  "tok-npmrc",
		"gradle.example.com": "tok-gradle",
	}
	if len(routes) != len(want) {
		t.Fatalf("resolveRegistryRoutesFromFile() = %d routes, want %d", len(routes), len(want))
	}
	for _, r := range routes {
		wantCred, ok := want[r.MatchHost]
		if !ok {
			t.Errorf("unexpected route with MatchHost %q", r.MatchHost)
			continue
		}
		if r.Credential != wantCred {
			t.Errorf("route %q Credential = %q, want %q", r.MatchHost, r.Credential, wantCred)
		}
	}
}

// assertRouteCredentials checks routes against want, keyed by MatchHost, in
// both directions.
func assertRouteCredentials(t *testing.T, routes []registryproxy.Route, want map[string]string) {
	t.Helper()
	if len(routes) != len(want) {
		t.Fatalf("got %d routes, want %d", len(routes), len(want))
	}
	seen := make(map[string]bool, len(routes))
	for _, r := range routes {
		wantCred, ok := want[r.MatchHost]
		if !ok {
			t.Errorf("got unexpected route %q", r.MatchHost)
			continue
		}
		seen[r.MatchHost] = true
		if r.Credential != wantCred {
			t.Errorf("route %q Credential = %q, want %q", r.MatchHost, r.Credential, wantCred)
		}
	}
	for host := range want {
		if !seen[host] {
			t.Errorf("want route %q, got none", host)
		}
	}
}

// execEchoOrAbsentArgv is the TOML `exec` array for a credential helper that
// echoes envVar's value if set in the child, or ABSENT if unset. It tests
// `${VAR+set}` rather than `[ -z "$VAR" ]` because only the former tells unset
// from set-but-empty, the distinction execCredentialEnv's os.LookupEnv uses.
func execEchoOrAbsentArgv(envVar string) string {
	return fmt.Sprintf(`["/bin/sh", "-c", "if [ -z \"${%s+set}\" ]; then echo ABSENT; else echo \"$%s\"; fi"]`, envVar, envVar)
}

// Issue #3151 regression: an exec route listed before an env route must never
// see the env route's credential var. A non-allowlisted name exercises the
// child-process boundary (execCredentialEnv's allowlist), not the pass order;
// TestResolveRegistryRoutesFromFile_OrderOfSourcesDoesNotAffectResult pins that.
func TestResolveRegistryRoutesFromFile_ExecBeforeEnv_ExecNeverSeesEnvRouteCredential(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_ROUTES_ORDER_ENV_CRED", "should-not-leak")

	path := writeRoutesFile(t, fmt.Sprintf(`
[[routes]]
match-host = "exec.example.com"
credential = { exec = %s }

[[routes]]
match-host = "env.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_ORDER_ENV_CRED" }
`, execEchoOrAbsentArgv("SPINDRIFT_TEST_ROUTES_ORDER_ENV_CRED")))

	routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
	if err != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() error = %v, want nil", err)
	}
	assertRouteCredentials(t, routes, map[string]string{
		"exec.example.com": "ABSENT",
		"env.example.com":  "should-not-leak",
	})
}

// This pins the two-pass ordering itself: SSH_AUTH_SOCK is on
// execCredentialEnv's allowlist, so the exec route could see it unless the env
// route's Resolve (and its Unsetenv) ran first. A non-allowlisted name would
// pass under either order for the wrong reason. Pass 1 unsets every env source
// before any exec source runs in pass 2.
func TestResolveRegistryRoutesFromFile_OrderOfSourcesDoesNotAffectResult(t *testing.T) {
	argv := execEchoOrAbsentArgv("SSH_AUTH_SOCK")
	envThenExec := fmt.Sprintf(`
[[routes]]
match-host = "env.example.com"
credential = { env = "SSH_AUTH_SOCK" }

[[routes]]
match-host = "exec.example.com"
credential = { exec = %s }
`, argv)
	execThenEnv := fmt.Sprintf(`
[[routes]]
match-host = "exec.example.com"
credential = { exec = %s }

[[routes]]
match-host = "env.example.com"
credential = { env = "SSH_AUTH_SOCK" }
`, argv)
	for name, doc := range map[string]string{"env-then-exec": envThenExec, "exec-then-env": execThenEnv} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SSH_AUTH_SOCK", "permute-secret")
			path := writeRoutesFile(t, doc)

			routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
			if err != nil {
				t.Fatalf("resolveRegistryRoutesFromFile() error = %v, want nil", err)
			}
			assertRouteCredentials(t, routes, map[string]string{
				"exec.example.com": "ABSENT",
				"env.example.com":  "permute-secret",
			})
			if v, ok := os.LookupEnv("SSH_AUTH_SOCK"); ok {
				t.Errorf("os.LookupEnv(SSH_AUTH_SOCK) after resolveRegistryRoutesFromFile() = %q, want unset", v)
			}
		})
	}
}

// When both an exec and an env route would fail, the env failure surfaces
// first whatever the file order, because pass 1 (env sources) completes before
// pass 2 starts (see resolveRegistryRoutesFromFile's doc comment).
func TestResolveRegistryRoutesFromFile_BothFail_EnvErrorSurfacesFirst(t *testing.T) {
	path := writeRoutesFile(t, `
[[routes]]
match-host = "exec.example.com"
credential = { exec = ["/bin/sh", "-c", "exit 1"] }

[[routes]]
match-host = "env.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_BOTH_FAIL_ENV_DOES_NOT_EXIST" }
`)

	routes, _, err := resolveRegistryRoutesFromFile(path, resolveRows)
	if err == nil {
		t.Fatal("resolveRegistryRoutesFromFile() = nil error, want an error: both routes fail to resolve")
	}
	if routes != nil {
		t.Fatalf("resolveRegistryRoutesFromFile() routes = %+v, want nil", routes)
	}
	if !strings.Contains(err.Error(), `resolving credential for route "env.example.com"`) {
		t.Errorf(`resolveRegistryRoutesFromFile() error = %q, want it to name "env.example.com" (pass 1), not "exec.example.com"`, err.Error())
	}
}

// mustLocalAccumulationRepo seeds a bare Accumulation repo through
// local.SeedAccumulationRepo, the seed path bootstrap()'s
// seedAccumulationRepoIfHostSeeded runs. An empty registryConfig leaves the
// checkout declaring no registry.
func mustLocalAccumulationRepo(t *testing.T, relPath, registryConfig string) string {
	t.Helper()
	checkout := mustSeedableCheckout(t)
	if registryConfig != "" {
		testutil.WriteFixture(t, checkout, relPath, registryConfig)
		testutil.GitRun(t, checkout, "add", relPath)
		testutil.GitRun(t, checkout, "commit", "-m", "add registry config")
	}
	accumRepo := filepath.Join(t.TempDir(), "accum.git")
	if err := local.SeedAccumulationRepo(accumRepo, checkout, "main"); err != nil {
		t.Fatalf("SeedAccumulationRepo() error = %v, want nil", err)
	}
	return accumRepo
}

// minimalValidLocalConfigForRoutes returns minimalValidConfig() switched to
// CODE_FORGE=local with accumRepo wired in, the config shape
// resolveHostRootedUpstreams' host-mediated branch reads from.
func minimalValidLocalConfigForRoutes(accumRepo string) config {
	c := minimalValidConfig()
	c.CodeForge = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", accumRepo)
	c.BaseBranch = "main"
	return c
}

// Issue #3310 AC1 and AC2's positive half: under CODE_FORGE=local the route
// derives from the Accumulation repo's baseBranch snapshot. t.Chdir to an
// unrelated dir and a t.Fatal registryRouteDriftRepoDirFn make any fallback to
// the cwd checkout fail loudly.
func TestBuildRegistryProxyRoutes_HostRooted_Local_DerivesFromAccumulationRepo(t *testing.T) {
	accumRepo := mustLocalAccumulationRepo(t, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	orig := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) {
		t.Fatal("registryRouteDriftRepoDirFn called under CODE_FORGE=local; the local path must derive from the Accumulation repo, never a cwd checkout")
		return "", nil
	}
	t.Cleanup(func() { registryRouteDriftRepoDirFn = orig })
	t.Chdir(t.TempDir())

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)
	c := minimalValidLocalConfigForRoutes(accumRepo)
	c.RegistryProxyRoutesFile = path

	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	if got.Upstream != "https://host.example.com" {
		t.Errorf("routes[0].Upstream = %q, want %q", got.Upstream, "https://host.example.com")
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index"}) {
		t.Errorf("routes[0].EnforcedPaths = %v, want %v", got.EnforcedPaths, []string{"/index"})
	}
}

// Issue #3310 AC2's negative half: the registry config is committed after
// SeedAccumulationRepo ran and never re-seeded, so the snapshot declares
// nothing and the route fails closed.
func TestBuildRegistryProxyRoutes_HostRooted_Local_CheckoutOnlyConfigIgnored(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	accumRepo := filepath.Join(t.TempDir(), "accum.git")
	if err := local.SeedAccumulationRepo(accumRepo, checkout, "main"); err != nil {
		t.Fatalf("SeedAccumulationRepo() error = %v, want nil", err)
	}

	testutil.WriteFixture(t, checkout, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")
	testutil.GitRun(t, checkout, "add", synthetic.Strategy.InTreeConfigPath)
	testutil.GitRun(t, checkout, "commit", "-m", "add registry config, never pushed to accum")

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)
	c := minimalValidLocalConfigForRoutes(accumRepo)
	c.RegistryProxyRoutesFile = path

	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: the Accumulation repo's main branch never received the config commit")
	}
	if !strings.Contains(err.Error(), "host.example.com") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to name the host-rooted route %q", err.Error(), "host.example.com")
	}
}

// Issue #3310 AC3: a codeForgeAccumulationRepoDir that doesn't exist, or isn't a
// git repo, fails the launch closed naming the route's match-host rather than
// falling back to an unenforced route.
func TestBuildRegistryProxyRoutes_HostRooted_Local_MissingAccumulationRepo_FailsClosed(t *testing.T) {
	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)
	c := minimalValidLocalConfigForRoutes(filepath.Join(t.TempDir(), "does-not-exist.git"))
	c.RegistryProxyRoutesFile = path

	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: the Accumulation repo does not exist")
	}
	if !strings.Contains(err.Error(), "host.example.com") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to name the host-rooted route %q", err.Error(), "host.example.com")
	}
}

// Issue #3310 AC3's other half: a reachable Accumulation repo whose baseBranch
// snapshot declares no registry still fails the route closed, the same way the
// pre-#3310 cwd-checkout path does for an unmatched host.
func TestBuildRegistryProxyRoutes_HostRooted_Local_NoMatchingHost_FailsClosed(t *testing.T) {
	accumRepo := mustLocalAccumulationRepo(t, "", "")

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)
	c := minimalValidLocalConfigForRoutes(accumRepo)
	c.RegistryProxyRoutesFile = path

	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: the Accumulation repo declares no registry on host.example.com")
	}
	if !strings.Contains(err.Error(), "host.example.com") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to name the host-rooted route %q", err.Error(), "host.example.com")
	}
}

// ADR 0047's optional upstream-origin, non-default scheme and port half: a
// repo's committed config names the paths but its URL cannot always name the
// origin the launcher must dial (here a non-default port), so the declared
// origin wins while the derived subtrees stay as they were.
func TestBuildRegistryProxyRoutes_UpstreamOrigin_OverridesDerivedOrigin(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://host.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
upstream-origin = "https://host.example.com:8443"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	if want := "https://host.example.com:8443"; got.Upstream != want {
		t.Errorf("routes[0].Upstream = %q, want the declared origin %q", got.Upstream, want)
	}
	if !reflect.DeepEqual(got.EnforcedPaths, []string{"/index"}) {
		t.Errorf("routes[0].EnforcedPaths = %v, want the derived %v", got.EnforcedPaths, []string{"/index"})
	}
	wantSubtrees := []registryvocab.Subtree{{Ecosystem: synthetic.Strategy.Name, Path: "/index"}}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("routes[0].EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, wantSubtrees)
	}
}

// ADR 0047's other upstream-origin case: on a host no committed config names,
// the declared origin alone establishes the route and the enforced set is empty,
// which registryproxy reads as "refuse everything", the correct default-deny
// outcome for a route that declares no path to admit.
func TestBuildRegistryProxyRoutes_UpstreamOrigin_UndeclaredHost_ResolvesEmpty(t *testing.T) {
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://other.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
upstream-origin = "http://host.example.com:8081"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil: upstream-origin alone establishes the route", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	if want := "http://host.example.com:8081"; got.Upstream != want {
		t.Errorf("routes[0].Upstream = %q, want the declared origin %q", got.Upstream, want)
	}
	if len(got.EnforcedPaths) != 0 {
		t.Errorf("routes[0].EnforcedPaths = %v, want empty: the route declares no path to admit", got.EnforcedPaths)
	}
}

// A declared-origin route on an underived host enforces exactly what it declares
// itself: allow entries, then each declared path, with no derived subtree mixed
// in.
func TestBuildRegistryProxyRoutes_UpstreamOrigin_UndeclaredHost_AllowIsTheSet(t *testing.T) {
	repoDir := t.TempDir()

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
upstream-origin = "https://host.example.com"
allow = ["/dl"]

[routes.ecosystems.twin]
path = "/declared"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if len(routes) != 1 {
		t.Fatalf("buildRegistryProxyRoutes() = %d routes, want 1", len(routes))
	}
	got := routes[0]
	if want := []string{"/dl", "/declared"}; !reflect.DeepEqual(got.EnforcedPaths, want) {
		t.Errorf("routes[0].EnforcedPaths = %v, want %v", got.EnforcedPaths, want)
	}
	wantSubtrees := []registryvocab.Subtree{{Ecosystem: twinRow.Name, Path: "/declared"}}
	if !reflect.DeepEqual(got.EnforcedSubtrees, wantSubtrees) {
		t.Errorf("routes[0].EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, wantSubtrees)
	}
}

// Without a declared origin, a route on a host nothing derives for still fails
// the launch, naming the route and both real remedies, never the retired
// upstream-base-url knob.
func TestBuildRegistryProxyRoutes_NoUpstreamOrigin_UndeclaredHost_FailsClosed(t *testing.T) {
	repoDir := t.TempDir()

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
[[routes]]
match-host = "host.example.com"
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	_, _, err := buildRegistryProxyRoutes(c, resolveRows)
	if err == nil {
		t.Fatal("buildRegistryProxyRoutes() = nil error, want an error: nothing establishes this route's upstream origin")
	}
	for _, want := range []string{"host.example.com", "committed config", "upstream-origin"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("buildRegistryProxyRoutes() error = %q, want it to contain %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "upstream-base-url") {
		t.Errorf("buildRegistryProxyRoutes() error = %q, want it to never name the retired upstream-base-url knob", err.Error())
	}
}

// An operator-declared [routes.ecosystems.<name>] path is never scoped, even
// when it duplicates a derived scoped path: EnforcedPaths dedupes it, but
// EnforcedSubtrees keeps a separate unscoped entry, so the npm-family binding
// still counts the declared path.
func TestApplyToRoute_DeclaredPathLandsUnscopedEvenBesideDerivedScopedDuplicate(t *testing.T) {
	route := registryproxy.Route{
		MatchHost: "host.example.com",
		Ecosystems: registryvocab.RouteEcosystems{
			twinRow.Name:  registryvocab.RouteDeclaration{"path": "/dup"},
			otherRow.Name: registryvocab.RouteDeclaration{"path": "/only"},
		},
	}
	sets := map[string]registrypathset.HostPathSet{
		"host.example.com": {
			Host:   "host.example.com",
			Origin: "https://host.example.com",
			Subtrees: []registryvocab.Subtree{
				{Ecosystem: twinRow.Name, Path: "/dup", Scoped: true},
			},
		},
	}

	got, err := registrypathset.ApplyToRoute(route, sets, []ecosystem.Strategy{synthetic.Strategy, twinRow, otherRow})
	if err != nil {
		t.Fatalf("registrypathset.ApplyToRoute() error = %v, want nil", err)
	}
	want := []registryvocab.Subtree{
		{Ecosystem: twinRow.Name, Path: "/dup", Scoped: true},
		{Ecosystem: twinRow.Name, Path: "/dup"},
		{Ecosystem: otherRow.Name, Path: "/only"},
	}
	if !reflect.DeepEqual(got.EnforcedSubtrees, want) {
		t.Errorf("EnforcedSubtrees = %+v, want %+v", got.EnforcedSubtrees, want)
	}
	if wantPaths := []string{"/dup", "/only"}; !reflect.DeepEqual(got.EnforcedPaths, wantPaths) {
		t.Errorf("EnforcedPaths = %v, want %v", got.EnforcedPaths, wantPaths)
	}
}

func TestCheckInterceptPorts(t *testing.T) {
	tests := []struct {
		name     string
		route    registryproxy.Route
		wantPort string // "" means accepted
		wantSide string // the offending side the error names
	}{
		{"https no port", registryproxy.Route{MatchHost: "a.example.com", Upstream: "https://a.example.com"}, "", ""},
		{"https 443", registryproxy.Route{MatchHost: "a.example.com", Upstream: "https://a.example.com:443"}, "", ""},
		{"https 8443", registryproxy.Route{MatchHost: "a.example.com", Upstream: "https://a.example.com:8443"}, "8443", "upstream"},
		{"http default 80", registryproxy.Route{MatchHost: "a.example.com", Upstream: "http://a.example.com"}, "80", "upstream"},
		{"match-host port", registryproxy.Route{MatchHost: "a.example.com:8443", Upstream: "https://a.example.com"}, "8443", "match-host"},
		{"match-host 443 hides http upstream port", registryproxy.Route{MatchHost: "a.example.com:443", Upstream: "http://a.example.com:8080"}, "8080", "upstream"},
		{"match-host 443 http default 80", registryproxy.Route{MatchHost: "a.example.com:443", Upstream: "http://a.example.com"}, "80", "upstream"},
		{"match-host 443 https upstream", registryproxy.Route{MatchHost: "a.example.com:443", Upstream: "https://a.example.com"}, "", ""},
		{"bracketed IPv6 is portless", registryproxy.Route{MatchHost: "[::1]", Upstream: "https://a.example.com"}, "", ""},
		{"declared origin 8443 when upstream not derived", registryproxy.Route{MatchHost: "a.example.com", UpstreamOrigin: "https://a.example.com:8443"}, "8443", "upstream"},
		{"declared http origin when upstream not derived", registryproxy.Route{MatchHost: "a.example.com", UpstreamOrigin: "http://a.example.com"}, "80", "upstream"},
		{"declared origin 443 when upstream not derived", registryproxy.Route{MatchHost: "a.example.com", UpstreamOrigin: "https://a.example.com"}, "", ""},
		// Derivation failed and no origin was declared: only the match-host
		// port is left to check.
		{"no upstream and no declared origin", registryproxy.Route{MatchHost: "a.example.com"}, "", ""},
		{"empty match-host port falls through to upstream", registryproxy.Route{MatchHost: "a.example.com:", Upstream: "https://a.example.com"}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkInterceptPorts([]registryproxy.Route{tt.route})
			if tt.wantPort == "" {
				if err != nil {
					t.Fatalf("checkInterceptPorts() error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatal("checkInterceptPorts() = nil, want a port error")
			}
			for _, want := range []string{tt.route.MatchHost, tt.wantSide, "port " + tt.wantPort, "port 443"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", err.Error(), want)
				}
			}
		})
	}
}

func stubRouteDriftCheckout(t *testing.T) {
	t.Helper()
	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })
}

func TestBuildRegistryProxyRoutes_Binding(t *testing.T) {
	const route = `
[[routes]]
match-host = "host.example.com"
upstream-origin = "%s"
`
	tests := []struct {
		name        string
		doc         string
		wantBinding registryvocab.Binding
		wantErr     []string // nil means success
	}{
		{"absent is config", fmt.Sprintf(route, "https://host.example.com"), registryvocab.BindingConfig, nil},
		{"explicit config", "binding = \"config\"\n" + fmt.Sprintf(route, "https://host.example.com:8443"), registryvocab.BindingConfig, nil},
		{"intercept at 443", "binding = \"intercept\"\n" + fmt.Sprintf(route, "https://host.example.com"), registryvocab.BindingIntercept, nil},
		{"intercept non-443 names route", "binding = \"intercept\"\n" + fmt.Sprintf(route, "https://host.example.com:8443"), "", []string{`"host.example.com"`, "port 8443", "port 443"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubRouteDriftCheckout(t)
			c := minimalValidConfig()
			c.RegistryProxyRoutesFile = writeRoutesFile(t, tt.doc)
			routes, binding, err := buildRegistryProxyRoutes(c, resolveRows)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
				}
				if len(routes) != 1 || binding != tt.wantBinding {
					t.Fatalf("buildRegistryProxyRoutes() = %d routes, binding %q; want 1 route, %q", len(routes), binding, tt.wantBinding)
				}
				return
			}
			if err == nil {
				t.Fatal("buildRegistryProxyRoutes() = nil error, want a refusal")
			}
			if routes != nil || binding != "" {
				t.Errorf("buildRegistryProxyRoutes() = %+v, %q on error, want nil routes and no binding", routes, binding)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", err.Error(), want)
				}
			}
		})
	}
}

func TestCheckInterceptPorts_MalformedMatchHost(t *testing.T) {
	err := checkInterceptPorts([]registryproxy.Route{{MatchHost: "::1", Upstream: "https://a.example.com"}})
	if err == nil {
		t.Fatal("checkInterceptPorts() = nil, want a malformed match-host error")
	}
	for _, want := range []string{`"::1"`, "malformed match-host"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err.Error(), want)
		}
	}
}

// validate() runs before buildRegistryProxyRoutes, so the doctor row, not the
// build, is what a user hits first under Intercept Binding.
func TestValidate_InterceptNonDefaultPortNamesRoute(t *testing.T) {
	const host = "match-host = \"registry.example.com\"\n"
	tests := []struct {
		name        string
		route       string
		deriveFails bool
		want        []string
	}{
		{"match-host port", "match-host = \"registry.example.com:8443\"\n", false, []string{`"registry.example.com:8443"`, "port 8443"}},
		{"upstream port", host + "upstream-origin = \"https://registry.example.com:8443\"\n", false, []string{`"registry.example.com"`, "port 8443"}},
		// Without a checkout the upstream cannot be derived, so only the
		// declared upstream-origin is left to name the route.
		{"upstream port, derivation fails", host + "upstream-origin = \"https://registry.example.com:8443\"\n", true, []string{`"registry.example.com"`, "port 8443"}},
		{"http upstream, derivation fails", host + "upstream-origin = \"http://registry.example.com\"\n", true, []string{`"registry.example.com"`, "port 80"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubRouteDriftCheckout(t)
			if tt.deriveFails {
				registryRouteDriftRepoDirFn = func() (string, error) { return "", errors.New("no checkout") }
			}
			c := minimalValidConfig()
			c.RegistryProxyRoutesFile = writeRoutesFile(t, "binding = \"intercept\"\n[[routes]]\n"+tt.route)
			err := validate(c)
			if err == nil {
				t.Fatal("validate() = nil, want Intercept Binding refused")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("validate() error = %q, want it to contain %q", err.Error(), want)
				}
			}
		})
	}
}

// The pre-seed derivation is refusal-only, so one sibling route that cannot
// derive (no registry in the checkout, no upstream-origin) must not hide the
// 8443 port another route's derivation found.
func TestValidate_InterceptPortNamesRoute_PreSeedSiblingRouteUnderivable(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	testutil.WriteFixture(t, checkout, ".npmrc", "registry=https://registry.example.com:8443/\n")
	testutil.GitRun(t, checkout, "add", ".npmrc")
	testutil.GitRun(t, checkout, "commit", "-m", "add registry config")
	t.Chdir(checkout)

	c := minimalValidLocalConfigForRoutes(filepath.Join(t.TempDir(), "missing.git"))
	c.MergeMode = "immediate"
	c.RegistryProxyRoutesFile = writeRoutesFile(t, "binding = \"intercept\"\n"+
		"[[routes]]\nmatch-host = \"registry.example.com\"\n"+
		"[[routes]]\nmatch-host = \"other.example.com\"\n")
	err := validate(c)
	if err == nil {
		t.Fatal("validate() = nil, want Intercept Binding refused")
	}
	for _, want := range []string{`"registry.example.com"`, "port 8443"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("validate() error = %q, want it to contain %q", err.Error(), want)
		}
	}
}

// Under a host-mediated forge validate() runs before the seed creates (or
// refreshes) the Accumulation repo, so the doctor row derives from the
// checkout's base branch, the snapshot the seed is about to push. The route
// declares no upstream-origin, so only the derivation can name its 8443 port.
func TestValidate_InterceptPortNamesRoute_HostMediatedPreSeed(t *testing.T) {
	tests := []struct {
		name  string
		accum func(t *testing.T) string
	}{
		{"no Accumulation repo yet", func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "missing.git")
		}},
		{"stale Accumulation repo", func(t *testing.T) string {
			return mustLocalAccumulationRepo(t, ".gitkeep", "")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkout := mustSeedableCheckout(t)
			testutil.WriteFixture(t, checkout, ".npmrc", "registry=https://registry.example.com:8443/\n")
			testutil.GitRun(t, checkout, "add", ".npmrc")
			testutil.GitRun(t, checkout, "commit", "-m", "add registry config")
			t.Chdir(checkout)

			c := minimalValidLocalConfigForRoutes(tt.accum(t))
			c.MergeMode = "immediate"
			c.RegistryProxyRoutesFile = writeRoutesFile(t, "binding = \"intercept\"\n[[routes]]\nmatch-host = \"registry.example.com\"\n")
			err := validate(c)
			if err == nil {
				t.Fatal("validate() = nil, want Intercept Binding refused")
			}
			for _, want := range []string{`"registry.example.com"`, "port 8443"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("validate() error = %q, want it to contain %q", err.Error(), want)
				}
			}
		})
	}
}

// ADR 0079: a Declared-path route resolves without a Target-repo registry on
// its host, enforcing its declared prefixes against its own host.
func TestBuildRegistryProxyRoutes_DeclaredPaths_NeedsNoTargetRepoRegistry(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_ROUTES_DECLARED_CRED", "tok")
	repoDir := t.TempDir()
	testutil.WriteFixture(t, repoDir, synthetic.Strategy.InTreeConfigPath, "main = https://other.example.com/index\n")

	origDir := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return repoDir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = origDir })
	origRemote := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = origRemote })

	path := writeRoutesFile(t, `
binding = "intercept"

[[routes]]
match-host = "host.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_DECLARED_CRED" }
path-set = "declared"
allow = ["/api/pkgs", "/v2"]
`)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = path
	routes, binding, err := buildRegistryProxyRoutes(c, resolveRows)
	if err != nil {
		t.Fatalf("buildRegistryProxyRoutes() error = %v, want nil", err)
	}
	if binding != registryvocab.BindingIntercept || len(routes) != 1 {
		t.Fatalf("binding = %q, %d routes, want intercept with 1", binding, len(routes))
	}
	if got := routes[0]; got.Upstream != "https://host.example.com" || !reflect.DeepEqual(got.EnforcedPaths, []string{"/api/pkgs", "/v2"}) {
		t.Errorf("route = upstream %q paths %v, want https://host.example.com with the declared prefixes", got.Upstream, got.EnforcedPaths)
	}
}

func TestCheckBinding_InterceptExemptsDeclaredPathRouteOnUnderivedHost(t *testing.T) {
	declared := registryproxy.Route{
		MatchHost:       "declared.example.com",
		Upstream:        "https://declared.example.com",
		EnforcedPaths:   []string{"/artifactory/api"},
		DeclaredPathSet: true,
	}
	check := func(routes ...registryproxy.Route) error {
		return checkBinding(registryvocab.BindingIntercept, func() []registryproxy.Route { return routes }, runtimeRows)
	}
	if err := check(declared); err != nil {
		t.Fatalf("checkBinding(declared) = %v, want nil", err)
	}
	err := check(declared, routeOn("ghost.example.com", "ghost"))
	if err == nil || !strings.Contains(err.Error(), "ghost.example.com") {
		t.Fatalf("checkBinding(declared, ghost) = %v, want a refusal naming ghost.example.com", err)
	}
	if strings.Contains(err.Error(), "declared.example.com") {
		t.Errorf("checkBinding() error = %q, want it not to name the Declared-path route", err)
	}
}

// The pre-seed derivation stays best-effort for the Intercept refusal, but it
// hands the doctor row the reason a route stayed un-derived.
func TestResolvePreSeedUpstreams_NoCheckoutReportsEveryHost(t *testing.T) {
	withDriftRepoDir(t, "")
	c := minimalValidLocalConfigForRoutes(filepath.Join(t.TempDir(), "missing.git"))
	routes := []registryproxy.Route{{MatchHost: "a.example.com"}, {MatchHost: "b.example.com"}}

	got, errs := resolvePreSeedUpstreams(c, routes, resolveRows)

	if !reflect.DeepEqual(got, routes) {
		t.Errorf("routes = %#v, want the input routes unchanged", got)
	}
	for _, r := range routes {
		if errs[r.MatchHost] == nil {
			t.Errorf("errs[%q] = nil, want a no-checkout error", r.MatchHost)
		} else if !strings.Contains(errs[r.MatchHost].Error(), fmt.Sprintf("%q", r.MatchHost)) {
			t.Errorf("errs[%q] = %q, want it to name the route", r.MatchHost, errs[r.MatchHost])
		}
	}
}

func TestResolvePreSeedUpstreams_RejectedRouteReportsOnlyItsHost(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	testutil.WriteFixture(t, checkout, synthetic.Strategy.InTreeConfigPath, "main = https://registry.example.com/index\n")
	testutil.GitRun(t, checkout, "add", synthetic.Strategy.InTreeConfigPath)
	testutil.GitRun(t, checkout, "commit", "-m", "add registry config")
	withDriftRepoDir(t, checkout)
	c := minimalValidLocalConfigForRoutes(filepath.Join(t.TempDir(), "missing.git"))
	routes := []registryproxy.Route{{MatchHost: "registry.example.com"}, {MatchHost: "other.example.com"}}

	got, errs := resolvePreSeedUpstreams(c, routes, resolveRows)

	if len(errs) != 1 || errs["other.example.com"] == nil {
		t.Fatalf("errs = %v, want only other.example.com rejected", errs)
	}
	if n := strings.Count(errs["other.example.com"].Error(), `"other.example.com"`); n != 1 {
		t.Errorf("errs[other.example.com] = %q names the host %d times, want once", errs["other.example.com"], n)
	}
	if got[0].Upstream == routes[0].Upstream {
		t.Errorf("sibling route not derived: %#v", got[0])
	}
	if !reflect.DeepEqual(got[1], routes[1]) {
		t.Errorf("rejected route = %#v, want it left un-derived", got[1])
	}
}

// With no checkout the pre-seed derivation leaves a port-443 route un-derived,
// and an un-derived route has no port to refuse, so Intercept Binding passes.
func TestRegistryProxyRoutesCheck_InterceptNoCheckoutPasses(t *testing.T) {
	withDriftRepoDir(t, "")
	c := minimalValidLocalConfigForRoutes(filepath.Join(t.TempDir(), "missing.git"))
	c.RegistryProxyRoutesFile = writeRoutesFile(t, "binding = \"intercept\"\n[[routes]]\nmatch-host = \"registry.example.com\"\n")

	if _, err := registryProxyRoutesCheck(c, false).Probe(); err != nil {
		t.Errorf("Probe() error = %v, want nil", err)
	}
}
