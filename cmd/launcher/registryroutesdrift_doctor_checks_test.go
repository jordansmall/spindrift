package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/testutil"
)

// Every drift test runs on the synthetic Strategy, so none writes a real config
// path or declares a real ecosystem's route block.
var driftRows = []ecosystem.Strategy{synthetic.Strategy}

// checkoutDir is a fresh git checkout with no commits or remote, enough for the
// verbs that gate on a checkout before probing freshness.
func checkoutDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testutil.GitRun(t, dir, "init")
	return dir
}

func TestRegistryRouteDriftRepoDir_CheckoutTopIsItself(t *testing.T) {
	root := checkoutDir(t)
	t.Chdir(root)
	got, err := registryRouteDriftRepoDirFn()
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := os.Getwd(); got != want {
		t.Errorf("repo dir = %q, want %q", got, want)
	}
}

// Stopping at the working directory is the point: a subdirectory of a checkout
// is not the Target repo's top, so no drift check runs against the ancestor.
func TestRegistryRouteDriftRepoDir_SubdirOfCheckoutIsEmpty(t *testing.T) {
	root := checkoutDir(t)
	nested := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	if got, err := registryRouteDriftRepoDirFn(); err != nil || got != "" {
		t.Errorf("repo dir = %q, %v; want \"\", nil", got, err)
	}
}

func TestRegistryRouteDriftRepoDir_NonCheckoutIsEmpty(t *testing.T) {
	t.Chdir(t.TempDir())
	if got, err := registryRouteDriftRepoDirFn(); err != nil || got != "" {
		t.Errorf("repo dir = %q, %v; want \"\", nil", got, err)
	}
}

// Drift is only meaningful alongside a routes file, so an unset
// registryProxyRoutesFile excludes the row (issue #3144). The drift seams are
// stubbed to yield the row, so only the routes-file gate can suppress it.
func TestDoctorCheckSets_UnsetRoutesFileExcludesRegistryRouteDriftRow(t *testing.T) {
	withDriftRepoDir(t, t.TempDir())
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	_, report := doctorCheckSets(c)
	assertNoDriftRow(t, report, "when registryProxyRoutesFile is unset")
}

// The production seam behind registryRouteDriftRepoDirFn is os.Getwd.
func withDriftRepoDir(t *testing.T, dir string) {
	t.Helper()
	orig := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return dir, nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = orig })
}

// The stubbed remote matches minimalValidConfig's identity, so content tests
// get a matching checkout without shelling out to git.
func withDriftMatchingRemote(t *testing.T) {
	t.Helper()
	orig := registryRouteDriftOriginRemoteFn
	registryRouteDriftOriginRemoteFn = func(string) string { return "git@github.com:owner/repo.git" }
	t.Cleanup(func() { registryRouteDriftOriginRemoteFn = orig })
}

// assertNoDriftRow fails if report carries the registry-route-drift row.
// condition completes "want it excluded ...", so each caller carries its own
// leading preposition.
func assertNoDriftRow(t *testing.T, report []doctor.Check, condition string) {
	t.Helper()
	for _, ch := range report {
		if ch.Name == registryRouteDriftCheckName {
			t.Errorf("doctorCheckSets(c) report contains %q, want it excluded %s", ch.Name, condition)
		}
	}
}

func TestRegistryRouteDriftCheckForRoutes_UncoveredHostFailsNamingHostAndRemedy(t *testing.T) {
	repoDir := t.TempDir()
	writeSyntheticRegistries(t, repoDir, "reg = https://uncovered.example.com/\n")
	withDriftRepoDir(t, repoDir)
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_UNCOVERED" }
`)

	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)
	checks := registryRouteDriftCheckForRoutes(c, routes, driftRows)
	if len(checks) != 1 {
		t.Fatalf("registryRouteDriftCheckForRoutes() returned %d rows, want 1", len(checks))
	}
	ch := checks[0]
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("Probe() succeeded, want an error naming the uncovered host")
	}
	if !strings.Contains(err.Error(), "uncovered.example.com") {
		t.Errorf("Probe() error %q must name the uncovered host", err.Error())
	}
	if !strings.Contains(ch.Remedy, "spindrift registry discover") {
		t.Errorf("Remedy %q must name `spindrift registry discover`", ch.Remedy)
	}
	if !strings.Contains(ch.Remedy, "--force") {
		t.Errorf("Remedy %q must name `--force`", ch.Remedy)
	}
	if !strings.Contains(ch.Remedy, "discarding hand edits") {
		t.Errorf("Remedy %q must warn that --force discards hand edits", ch.Remedy)
	}
}

func TestRegistryRouteDriftCheckForRoutes_FullyCoveredRepoPasses(t *testing.T) {
	repoDir := t.TempDir()
	writeSyntheticRegistries(t, repoDir, "reg = https://covered.example.com/\n")
	withDriftRepoDir(t, repoDir)
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "covered.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_COVERED" }
`)

	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)
	checks := registryRouteDriftCheckForRoutes(c, routes, driftRows)
	if len(checks) != 1 {
		t.Fatalf("registryRouteDriftCheckForRoutes() returned %d rows, want 1", len(checks))
	}
	if _, err := checks[0].Probe(); err != nil {
		t.Errorf("Probe() unexpected error for a fully covered repo: %v", err)
	}

	results := doctor.RunChecks(checks)
	var buf bytes.Buffer
	doctor.NewReporter(&buf, true).Results(results)
	out := buf.String()
	if !strings.Contains(out, "ok: registry-route-drift (no drift)") {
		t.Errorf("want %q in Results() output, got:\n%s", "ok: registry-route-drift (no drift)", out)
	}
}

// Pins issue #3405: a route in ADR 0048 block grammar still parses. One check
// plus a passing Probe prove the grammar reached the drift check rather than
// the parse-error path, which returns zero rows.
func TestRegistryRouteDriftCheckForRoutes_BlockGrammarRouteParsesAndReportsNoDrift(t *testing.T) {
	repoDir := t.TempDir()
	writeSyntheticRegistries(t, repoDir, "reg = https://covered.example.com/\n")
	withDriftRepoDir(t, repoDir)
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "covered.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_BLOCK_GRAMMAR" }

[routes.ecosystems.synthetic]
mirror-path = "/synthetic-mirror"
`)

	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)
	checks := registryRouteDriftCheckForRoutes(c, routes, driftRows)
	if len(checks) != 1 {
		t.Fatalf("registryRouteDriftCheckForRoutes() returned %d rows, want 1", len(checks))
	}
	if _, err := checks[0].Probe(); err != nil {
		t.Errorf("Probe() unexpected error for a fully covered repo with a block-grammar route: %v", err)
	}

	results := doctor.RunChecks(checks)
	var buf bytes.Buffer
	doctor.NewReporter(&buf, true).Results(results)
	out := buf.String()
	if !strings.Contains(out, "ok: registry-route-drift (no drift)") {
		t.Errorf("want %q in Results() output, got:\n%s", "ok: registry-route-drift (no drift)", out)
	}
}

// With no checkout available, drift has nothing to compare the routes file
// against, so the row is skipped entirely rather than failing or passing.
func TestRegistryRouteDriftCheckForRoutes_NoCheckoutAvailable_ReturnsNil(t *testing.T) {
	orig := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return "", os.ErrNotExist }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = orig })

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_NO_CHECKOUT" }
`)
	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)

	if got := registryRouteDriftCheckForRoutes(c, routes, driftRows); got != nil {
		t.Errorf("registryRouteDriftCheckForRoutes() = %#v, want nil when no repo checkout is available", got)
	}
}

// The seam resolves no checkout without error (repoDir == ""), as when
// the working directory is not a checkout's top. That differs from a
// resolve error, but both must suppress the row.
func TestRegistryRouteDriftCheckForRoutes_EmptyRepoDirReturnsNil(t *testing.T) {
	orig := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) { return "", nil }
	t.Cleanup(func() { registryRouteDriftRepoDirFn = orig })

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_EMPTY_REPO_DIR" }
`)
	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)

	if got := registryRouteDriftCheckForRoutes(c, routes, driftRows); got != nil {
		t.Errorf("registryRouteDriftCheckForRoutes() = %#v, want nil when no checkout is resolved", got)
	}
}

// The registry-proxy-routes row (checks.go) already reports this read failure,
// so the drift row stays out rather than duplicate it. The drift seams are
// stubbed to yield the row, so only the read failure can suppress it.
func TestDoctorCheckSets_UnreadableRoutesFileExcludesRegistryRouteDriftRow(t *testing.T) {
	withDriftRepoDir(t, t.TempDir())
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = filepath.Join(t.TempDir(), "does-not-exist.toml")

	_, report := doctorCheckSets(c)
	assertNoDriftRow(t, report, "for an unreadable routes file")
}

// The parse-failure counterpart of the unreadable case above: the
// registry-proxy-routes row already reports it, so the drift row stays out.
// The drift seams are stubbed to yield the row, so only the parse failure can
// suppress it.
func TestDoctorCheckSets_UnparsableRoutesFileExcludesRegistryRouteDriftRow(t *testing.T) {
	withDriftRepoDir(t, t.TempDir())
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `not valid toml [[[`)

	_, report := doctorCheckSets(c)
	assertNoDriftRow(t, report, "for an unparsable routes file")
}

// An indeterminate probe is distinct from a genuine drift finding, so a
// registrydiscover.Extract error wraps doctor.ErrDegraded instead of reading
// as an ordinary "no route covers it" result.
func TestRegistryRouteDriftCheckFor_ExtractErrorDegradesProbe(t *testing.T) {
	repoDir := t.TempDir()
	writeSyntheticRegistries(t, repoDir, "reg = https://host.example.com/\n")
	// The synthetic parser never errors, so a copy of the Strategy stands in for a
	// config its parser cannot read.
	failing := synthetic.Strategy
	failing.ConfigParser = func(string) ([]ecosystem.Declaration, bool, error) {
		return nil, false, errors.New("unparsable config")
	}

	ch := registryRouteDriftCheckFor(repoDir, nil, []ecosystem.Strategy{failing})
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("Probe() succeeded, want an error for a config the row cannot parse")
	}
	if !errors.Is(err, doctor.ErrDegraded) {
		t.Errorf("Probe() error %v must wrap doctor.ErrDegraded", err)
	}
	if strings.Contains(err.Error(), "no route covers it") {
		t.Errorf("Probe() error %q must not read as an ordinary drift finding", err.Error())
	}
}

// AC2's counterpart to TestPrerequisites_RenderTiers (internal/runner/bwrap):
// the row's Advisory Tier drives the "advisory:" framing, so a genuine drift
// finding carries a bare Probe error, not a doctor.ErrDegraded wrap.
func TestRegistryRouteDriftCheckFor_UncoveredHostRendersAdvisoryNotMissing(t *testing.T) {
	repoDir := t.TempDir()
	writeSyntheticRegistries(t, repoDir, "reg = https://uncovered.example.com/\n")

	routesFile := writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_ADVISORY_RENDER" }
`)
	routes := mustLoadRoutes(t, routesFile, driftRows)

	ch := registryRouteDriftCheckFor(repoDir, routes, driftRows)
	_, probeErr := ch.Probe()
	if probeErr == nil {
		t.Fatal("Probe() succeeded, want an error for the uncovered host")
	}
	if errors.Is(probeErr, doctor.ErrDegraded) {
		t.Errorf("Probe() error %v must not wrap doctor.ErrDegraded for a genuine drift finding", probeErr)
	}

	results := doctor.RunChecks([]doctor.Check{ch})
	var buf bytes.Buffer
	doctor.NewReporter(&buf, true).Results(results)
	out := buf.String()
	if !strings.Contains(out, "advisory: registry-route-drift") {
		t.Errorf("want advisory: framing for a failing registry-route-drift row, got:\n%s", out)
	}
	if strings.Contains(out, "MISSING: registry-route-drift") {
		t.Errorf("want no MISSING: framing for registry-route-drift, got:\n%s", out)
	}
}

// Drift is host coverage only: two registries on one host at different index
// paths, covered by one path-less route, are not drift (ADR 0047, #3262).
func TestRegistryRouteDriftCheckFor_DifferingPathsOnCoveredHostIsNotDrift(t *testing.T) {
	repoDir := t.TempDir()
	writeTwoRegistrySameHostFixture(t, repoDir, "registry.example.com")

	routesFile := writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_PATH_NOT_CATEGORY" }
`)
	routes := mustLoadRoutes(t, routesFile, driftRows)

	ch := registryRouteDriftCheckFor(repoDir, routes, driftRows)
	if _, err := ch.Probe(); err != nil {
		t.Errorf("Probe() = %v, want no drift: the host is covered, so differing declared paths on it are not drift", err)
	}
}

// Companion to the differing-paths test above: the finding names the uncovered
// host but never a path.
func TestRegistryRouteDriftCheckFor_UncoveredHostFailureIsSilentAboutPath(t *testing.T) {
	repoDir := t.TempDir()
	writeSyntheticRegistries(t, repoDir, "reg = https://uncovered.example.com/some/path/\n")

	routesFile := writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_UNCOVERED_PATH_SILENT" }
`)
	routes := mustLoadRoutes(t, routesFile, driftRows)

	ch := registryRouteDriftCheckFor(repoDir, routes, driftRows)
	_, err := ch.Probe()
	if err == nil {
		t.Fatal("Probe() succeeded, want an error naming the uncovered host")
	}
	if !strings.Contains(err.Error(), "uncovered.example.com") {
		t.Errorf("Probe() error %q must name the uncovered host", err.Error())
	}
	if strings.Contains(err.Error(), "/some/path/") {
		t.Errorf("Probe() error %q must not name the declared path", err.Error())
	}
}

// Issue #3144: without checkoutIsTargetRepo's identity gate the row would
// report the enclosing checkout's (e.g. the Consumer flake's) drift as the
// Target repo's.
func TestRegistryRouteDriftCheckForRoutes_NonTargetCheckoutReturnsNil(t *testing.T) {
	repoDir := checkoutDir(t)
	testutil.GitRun(t, repoDir, "remote", "add", "origin", "git@github.com:other/elsewhere.git")
	writeSyntheticRegistries(t, repoDir, "reg = https://uncovered.example.com/\n")
	withDriftRepoDir(t, repoDir)

	c := minimalValidConfig() // codeForge: "github", repoSlug: "owner/repo"
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_NON_TARGET" }
`)
	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)

	if got := registryRouteDriftCheckForRoutes(c, routes, driftRows); got != nil {
		t.Errorf("registryRouteDriftCheckForRoutes() = %#v, want nil when the checkout's origin remote does not match the configured Target repo", got)
	}
}

// Under CODE_FORGE=local the drift row must come from the Accumulation repo's
// baseBranch snapshot, never the cwd checkout; the failing stub and the
// t.Chdir into an unrelated dir make any fallback fail loudly.
func TestRegistryRouteDriftCheckForRoutes_LocalForgeReadsFromAccumulationRepo(t *testing.T) {
	orig := registryRouteDriftRepoDirFn
	registryRouteDriftRepoDirFn = func() (string, error) {
		// t.Error, not t.Fatal: the subtests call this stub on their own
		// goroutines, where FailNow on the parent t is misuse. Returning an
		// error still starves the cwd-checkout path of a repo dir.
		t.Error("registryRouteDriftRepoDirFn called under CODE_FORGE=local; the local path must derive from the Accumulation repo, never a cwd checkout")
		return "", errors.New("registryRouteDriftRepoDirFn must not be called under CODE_FORGE=local")
	}
	t.Cleanup(func() { registryRouteDriftRepoDirFn = orig })
	t.Chdir(t.TempDir())

	t.Run("drift", func(t *testing.T) {
		accumRepo := mustLocalAccumulationRepo(t, synthetic.Strategy.InTreeConfigPath, "reg = https://uncovered.example.com/\n")
		c := minimalValidLocalConfigForRoutes(accumRepo)
		c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_LOCAL_UNCOVERED" }
`)
		routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)

		checks := registryRouteDriftCheckForRoutes(c, routes, driftRows)
		if len(checks) != 1 {
			t.Fatalf("registryRouteDriftCheckForRoutes() returned %d rows, want 1", len(checks))
		}
		_, err := checks[0].Probe()
		if err == nil {
			t.Fatal("Probe() succeeded, want an error naming the uncovered host")
		}
		if !strings.Contains(err.Error(), "uncovered.example.com") {
			t.Errorf("Probe() error %q must name the uncovered host", err.Error())
		}
	})

	t.Run("no drift", func(t *testing.T) {
		accumRepo := mustLocalAccumulationRepo(t, synthetic.Strategy.InTreeConfigPath, "reg = https://covered.example.com/\n")
		c := minimalValidLocalConfigForRoutes(accumRepo)
		c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "covered.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_LOCAL_COVERED" }
`)
		routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)

		checks := registryRouteDriftCheckForRoutes(c, routes, driftRows)
		if len(checks) != 1 {
			t.Fatalf("registryRouteDriftCheckForRoutes() returned %d rows, want 1", len(checks))
		}
		if _, err := checks[0].Probe(); err != nil {
			t.Errorf("Probe() unexpected error for a fully covered Accumulation repo: %v", err)
		}
	})
}

// AC2: a codeForgeAccumulationRepoDir that does not exist degrades to the
// same skipped row the cwd-checkout path produces with no checkout
// available, never a false "no drift".
func TestRegistryRouteDriftCheckForRoutes_LocalForgeMissingAccumulationRepo_ReturnsNil(t *testing.T) {
	c := minimalValidLocalConfigForRoutes(filepath.Join(t.TempDir(), "does-not-exist.git"))
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_LOCAL_MISSING_ACCUM" }
`)
	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)

	if got := registryRouteDriftCheckForRoutes(c, routes, driftRows); got != nil {
		t.Errorf("registryRouteDriftCheckForRoutes() = %#v, want nil when the Accumulation repo does not exist", got)
	}
}

// AC2's other half: a reachable Accumulation repo whose baseBranch names a
// ref it does not have also skips the row, rather than failing with a git
// error where a checkout-availability skip belongs.
func TestRegistryRouteDriftCheckForRoutes_LocalForgeUnresolvableRef_ReturnsNil(t *testing.T) {
	accumRepo := mustLocalAccumulationRepo(t, synthetic.Strategy.InTreeConfigPath, "reg = https://uncovered.example.com/\n")
	c := minimalValidLocalConfigForRoutes(accumRepo)
	c.BaseBranch = "does-not-exist"
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_LOCAL_BAD_REF" }
`)
	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)

	if got := registryRouteDriftCheckForRoutes(c, routes, driftRows); got != nil {
		t.Errorf("registryRouteDriftCheckForRoutes() = %#v, want nil when baseBranch names a ref the Accumulation repo does not have", got)
	}
}

func TestDoctorCheckSets_WiresRegistryRouteDriftRow(t *testing.T) {
	withDriftRepoDir(t, t.TempDir())
	withDriftMatchingRemote(t)

	c := minimalValidConfig()
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_WIRING" }
`)
	_, checks := doctorCheckSets(c)
	checkByName(t, checks, registryRouteDriftCheckName)
}

// A real checkout, not a stub, so checkoutIsTargetRepo's tests exercise the
// actual `git remote get-url origin` seam.
func newGitCheckoutWithRemote(t *testing.T, remoteURL string) string {
	t.Helper()
	dir := checkoutDir(t)
	if remoteURL != "" {
		testutil.GitRun(t, dir, "remote", "add", "origin", remoteURL)
	}
	return dir
}

func TestCheckoutIsTargetRepo_GithubMatch(t *testing.T) {
	c := minimalValidConfig() // codeForge: "github", repoSlug: "owner/repo"

	for _, remoteURL := range []string{
		"git@github.com:owner/repo.git",
		"https://github.com/owner/repo.git",
	} {
		t.Run(remoteURL, func(t *testing.T) {
			dir := newGitCheckoutWithRemote(t, remoteURL)
			if !checkoutIsTargetRepo(dir, c) {
				t.Errorf("checkoutIsTargetRepo(%q, c) = false, want true for matching remote %q", dir, remoteURL)
			}
		})
	}
}

// GitHub owner/repo slugs are case-insensitive.
func TestCheckoutIsTargetRepo_GithubMatch_CaseInsensitiveSlug(t *testing.T) {
	c := minimalValidConfig() // repoSlug: "owner/repo"
	dir := newGitCheckoutWithRemote(t, "git@github.com:Owner/Repo.git")
	if !checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = false, want true for a slug differing only in case", dir)
	}
}

func TestCheckoutIsTargetRepo_GithubMismatch(t *testing.T) {
	c := minimalValidConfig() // repoSlug: "owner/repo"
	dir := newGitCheckoutWithRemote(t, "git@github.com:other/elsewhere.git")
	if checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = true, want false for a remote naming a different repo", dir)
	}
}

// The github case follows GH_HOST like the butler Ledger remote (issue
// #3912): a GitHub Enterprise checkout matches on its own host, compared
// case-insensitively, and github.com stops matching once GH_HOST names
// another host.
func TestCheckoutIsTargetRepo_Github_FollowsGHHost(t *testing.T) {
	c := minimalValidConfig() // repoSlug: "owner/repo"

	for _, tc := range []struct {
		ghHost, remoteURL string
		want              bool
	}{
		{"ghe.example.com", "git@ghe.example.com:owner/repo.git", true},
		{"ghe.example.com", "https://ghe.example.com/owner/repo.git", true},
		{"GHE.Example.com", "git@ghe.example.com:owner/repo.git", true},
		{"ghe.example.com", "git@github.com:owner/repo.git", false},
	} {
		t.Run(tc.ghHost+" "+tc.remoteURL, func(t *testing.T) {
			t.Setenv("GH_HOST", tc.ghHost)
			dir := newGitCheckoutWithRemote(t, tc.remoteURL)
			if got := checkoutIsTargetRepo(dir, c); got != tc.want {
				t.Errorf("checkoutIsTargetRepo(%q, c) = %v, want %v for GH_HOST=%q, remote %q", dir, got, tc.want, tc.ghHost, tc.remoteURL)
			}
		})
	}
}

func TestCheckoutIsTargetRepo_GitMatch(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "git"
	c.setRowKnob("CODE_FORGE_REMOTE_URL", "https://git.example.com/team/proj.git")

	for _, remoteURL := range []string{
		"https://git.example.com/team/proj.git",
		"https://git.example.com/team/proj", // no trailing ".git", must still match
	} {
		t.Run(remoteURL, func(t *testing.T) {
			dir := newGitCheckoutWithRemote(t, remoteURL)
			if !checkoutIsTargetRepo(dir, c) {
				t.Errorf("checkoutIsTargetRepo(%q, c) = false, want true for matching remote %q", dir, remoteURL)
			}
		})
	}
}

func TestCheckoutIsTargetRepo_GitMismatch(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "git"
	c.setRowKnob("CODE_FORGE_REMOTE_URL", "https://git.example.com/team/proj.git")
	dir := newGitCheckoutWithRemote(t, "https://git.example.com/team/other.git")
	if checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = true, want false for a mismatched codeForge=git remote", dir)
	}
}

// The two remotes name the same repo in different URL forms (scp-like ssh
// versus ssh://), so the raw-normalized compare fails and the match must
// come from the gitremote.ParseHostSlug fallback.
func TestCheckoutIsTargetRepo_GitMatch_DifferentRemoteForms(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "git"
	c.setRowKnob("CODE_FORGE_REMOTE_URL", "ssh://git@host/owner/repo.git")
	dir := newGitCheckoutWithRemote(t, "git@host:owner/repo.git")
	if !checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = false, want true for equivalent scp-like/ssh:// remote forms", dir)
	}
}

// Pins the non-empty-parse guard on the ParseHostSlug fallback. Two
// different local-path remotes both parse to ("", ""), and without the guard
// an EqualFold("", "") && EqualFold("", "") comparison falsely matches them.
func TestCheckoutIsTargetRepo_GitLocalPathMismatch(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "git"
	c.setRowKnob("CODE_FORGE_REMOTE_URL", "/srv/git/target.git")
	dir := newGitCheckoutWithRemote(t, "/srv/git/consumer.git")
	if checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = true, want false for two different local-path remotes that both parse to (\"\", \"\")", dir)
	}
}

func TestCheckoutIsTargetRepo_ForgejoMatch(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "forgejo"
	c.setRowKnob("FORGEJO_BASE_URL", "https://codeberg.org")
	c.RepoSlug = "owner/repo"
	dir := newGitCheckoutWithRemote(t, "git@codeberg.org:owner/repo.git")
	if !checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = false, want true for a matching forgejo host+slug", dir)
	}
}

// The forgejo branch compares both host and slug case-insensitively.
func TestCheckoutIsTargetRepo_ForgejoMatch_CaseInsensitive(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "forgejo"
	c.setRowKnob("FORGEJO_BASE_URL", "https://codeberg.org")
	c.RepoSlug = "owner/repo"
	dir := newGitCheckoutWithRemote(t, "git@CODEBERG.ORG:Owner/Repo.git")
	if !checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = false, want true for a forgejo host+slug differing only in case", dir)
	}
}

// The slug matches here, so only the host difference can reject.
func TestCheckoutIsTargetRepo_ForgejoHostMismatch(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "forgejo"
	c.setRowKnob("FORGEJO_BASE_URL", "https://codeberg.org")
	c.RepoSlug = "owner/repo"
	dir := newGitCheckoutWithRemote(t, "git@git.example.com:owner/repo.git")
	if checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = true, want false for a remote on a different forgejo host", dir)
	}
}

// A third-party forge row has no first-party backend, so the match resolves
// through its Connector's GitRemote and the config's RepoSlug.
func TestCheckoutIsTargetRepo_ThirdPartyForgeRow(t *testing.T) {
	for _, tc := range []struct {
		name, gitRemote, remoteURL string
		want                       bool
	}{
		{"https", "https://git.example", "https://git.example/o/r.git", true},
		{"scp", "https://git.example", "git@git.example:o/r.git", true},
		{"slug case", "https://git.example", "https://git.example/O/R.git", true},
		{"different slug", "https://git.example", "https://git.example/o/other.git", false},
		{"different host", "https://git.example", "https://other.example/o/r.git", false},
		{"subpath", "https://git.example/gitea", "https://git.example/gitea/o/r.git", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := thirdPartyForgeRow(fixtureModule(t, "forge-pr.wasm"))
			row.GitRemote = tc.gitRemote
			c := useForgeRow(t, row)
			dir := newGitCheckoutWithRemote(t, tc.remoteURL)
			if got := checkoutIsTargetRepo(dir, c); got != tc.want {
				t.Errorf("checkoutIsTargetRepo = %v, want %v for GitRemote %q, origin %q", got, tc.want, tc.gitRemote, tc.remoteURL)
			}
		})
	}
}

// A third-party forge row inside a matching checkout keeps its drift row
// rather than dropping it for want of a Target-repo checkout.
func TestRegistryRouteDriftCheckForRoutes_ThirdPartyForgeRowKeepsRow(t *testing.T) {
	repoDir := t.TempDir()
	writeSyntheticRegistries(t, repoDir, "reg = https://uncovered.example.com/\n")
	withDriftRepoDir(t, repoDir)
	withDriftOriginRemote(t, "https://git.example/o/r.git")

	c := useThirdPartyForgeRow(t, fixtureModule(t, "forge-pr.wasm"))
	c.RegistryProxyRoutesFile = writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_REGISTRY_ROUTE_DRIFT_UNCOVERED" }
`)

	routes := mustLoadRoutes(t, c.RegistryProxyRoutesFile, driftRows)
	if checks := registryRouteDriftCheckForRoutes(c, routes, driftRows); len(checks) != 1 {
		t.Errorf("registryRouteDriftCheckForRoutes() returned %d rows, want 1", len(checks))
	}
}

func TestCheckoutIsTargetRepo_NoOriginRemote(t *testing.T) {
	c := minimalValidConfig()
	dir := newGitCheckoutWithRemote(t, "")
	if checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = true, want false with no origin remote", dir)
	}
}

// A codeForge with no remote-based Target identity never matches, even when
// the checkout does have an origin remote.
func TestCheckoutIsTargetRepo_LocalCodeForgeNeverMatches(t *testing.T) {
	c := minimalValidConfig()
	c.CodeForge = "local"
	dir := newGitCheckoutWithRemote(t, "git@github.com:owner/repo.git")
	if checkoutIsTargetRepo(dir, c) {
		t.Errorf("checkoutIsTargetRepo(%q, c) = true, want false for codeForge=local", dir)
	}
}

// The remedy takes its synopsis from the registry, so a placeholder rename in
// lib/subcommands.nix reaches it, yet it still says --force is mandatory
// though the synopsis brackets it as optional.
func TestRegistryRouteDriftRow_RemedyDerivesDiscoverSynopsis(t *testing.T) {
	synopsis := subcommandSynopsis("registry")
	drift := registryRouteDriftRow(nil, nil)
	if !strings.Contains(drift.Remedy, synopsis) {
		t.Errorf("drift Remedy %q must contain the registry synopsis %q", drift.Remedy, synopsis)
	}
	if !strings.Contains(drift.Remedy, "with --force (required") {
		t.Errorf("drift Remedy %q must say --force is required", drift.Remedy)
	}
}

// writeSyntheticRegistries writes content to the synthetic Strategy's in-tree
// config path under dir.
func writeSyntheticRegistries(t *testing.T, dir, content string) {
	t.Helper()
	testutil.WriteFixture(t, dir, synthetic.Strategy.InTreeConfigPath, content)
}

// writeTwoRegistrySameHostFixture writes a synthetic config declaring two
// registries on the same host at different paths (ADR 0047 / spec #3253's
// field shape: one host fronting both an internal repo and a proxied remote).
func writeTwoRegistrySameHostFixture(t *testing.T, dir, host string) {
	t.Helper()
	writeSyntheticRegistries(t, dir,
		"internal = https://"+host+"/repos/internal/index\n"+
			"proxied = https://"+host+"/repos/proxied/index\n")
}
