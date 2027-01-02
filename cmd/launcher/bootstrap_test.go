package main

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/flock"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/lockeddir"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/bwrap"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/testutil"
)

// bootstrap surfaces a validation error without constructing a runner, forge
// client, or dispatch factory.
func TestBootstrap_PropagatesValidateError(t *testing.T) {
	setKnob(t, "REPO_SLUG", "")

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)

	if lc != nil {
		t.Errorf("bootstrap() launch context = %+v, want nil on validate error", lc)
	}
	if err == nil || !strings.Contains(err.Error(), "--repo-slug") {
		t.Fatalf("bootstrap() error = %v, want a --repo-slug validation error", err)
	}
}

// bootstrap() wraps a validate(c) failure so errors.Is(err, errConfigInvalid)
// holds (issue #2568 slice 1), letting a caller tell a config-validation
// failure from any other bootstrap failure. validate(c) itself is unchanged:
// TestBootstrap_PropagatesValidateError still asserts the raw REPO_SLUG text.
func TestBootstrap_ValidateError_WrapsErrConfigInvalid(t *testing.T) {
	setKnob(t, "REPO_SLUG", "")

	_, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)

	if !errors.Is(err, errConfigInvalid) {
		t.Fatalf("bootstrap() error = %v, want errors.Is(err, errConfigInvalid) = true", err)
	}
}

// bootstrap()'s wrapping of validate(seedConfig) preserves the Remedy text
// (issue #2886). This picks the driver-credentials row because its Remedy
// differs from its own Probe error text (see
// TestValidate_RequiredKnobFailure_IncludesRemedy in main_test.go).
func TestBootstrap_PropagatesRemedyText_WrapsErrConfigInvalid(t *testing.T) {
	setKnob(t, "REPO_SLUG", "owner/repo")
	t.Setenv("GH_TOKEN", "test-token")
	setKnob(t, "GIT_USER_NAME", "Test")
	setKnob(t, "GIT_USER_EMAIL", "test@example.com")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("DRIVER", "")

	_, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)

	if err == nil {
		t.Fatal("bootstrap() = nil error, want a driver-credentials validation error")
	}
	if !errors.Is(err, errConfigInvalid) {
		t.Fatalf("bootstrap() error = %v, want errors.Is(err, errConfigInvalid) = true", err)
	}
	// The row's Remedy is a fixed string, so minimalValidConfig() resolves the
	// same text the env above makes bootstrap() fail on.
	wantRemedy := checkByName(t, launcherRequiredKnobChecks(minimalValidConfig()), "driver-credentials").Remedy
	if !strings.Contains(err.Error(), wantRemedy) {
		t.Errorf("bootstrap() error = %q, want it to contain remedy line %q", err.Error(), wantRemedy)
	}
}

// The non-matching entries around the matching one prove that host-matching,
// not "first entry wins", resolves the credential. internal/credresolver's own
// tests define a separate copy because that package cannot import this
// test-only const.
const multiEntryNetrc = `machine other.example.com
login someone
password wrong-entry

machine registry.example.com
login someone
password s3cr3t

machine yet-another.example.com
login someone
password also-wrong
`

// The least env a bootstrap test needs to reach the registry-proxy
// resolution step: local tracker and forge, bwrap runtime, so no test makes a
// real network call. The two retirement-gate tests above each pin a distinct
// env shape and so spell theirs out in full instead.
func setMinimalLocalBootstrapEnv(t *testing.T, repoPath string) {
	t.Helper()
	setKnob(t, "REPO_SLUG", "owner/repo")
	t.Setenv("GH_TOKEN", "test-token")
	setKnob(t, "GIT_USER_NAME", "Test")
	setKnob(t, "GIT_USER_EMAIL", "test@example.com")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test-oauth-token")
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	setKnob(t, "BASE_BRANCH", "main")
	setKnob(t, "MERGE_MODE", "immediate")
	setRunner(t, "bwrap", "bwrap")
	setKnob(t, "ISSUE_TRACKER", "local")
	setKnob(t, "LOCAL_ISSUES_DIR", t.TempDir())
}

// buildRegistryProxyRoutes' routes-file branch runs a route's credential
// through the same destructive credresolver.New(...).Resolve() the retired
// scalar knobs used (issue #3139): the value lands on
// lc.config.registryProxyRoutes and the source env var is unset afterward.
func TestBootstrap_RegistryProxyRoutesFile_EnvCredential_ResolvesAndUnsets(t *testing.T) {
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))

	t.Setenv("SPINDRIFT_TEST_ROUTES_ENV_CRED", "s3cr3t")
	setKnob(t, "REGISTRY_PROXY_ROUTES_FILE", writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
upstream-origin = "https://registry.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_ENV_CRED" }
`))
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() = %v, want no error: a resolvable routes-file env credential must not be rejected", err)
	}
	t.Cleanup(lc.cleanup)

	if len(lc.config.registryProxyRoutes) != 1 {
		t.Fatalf("lc.config.registryProxyRoutes = %+v, want exactly 1 route", lc.config.registryProxyRoutes)
	}
	if got := lc.config.registryProxyRoutes[0].Credential; got != "s3cr3t" {
		t.Errorf("lc.config.registryProxyRoutes[0].Credential = %q, want %q", got, "s3cr3t")
	}
	if v := os.Getenv("SPINDRIFT_TEST_ROUTES_ENV_CRED"); v != "" {
		t.Errorf("source env var must be unset after resolution, still has value %q", v)
	}
}

// A route's auth-scheme and upstream-origin survive resolution onto
// lc.config.registryProxyRoutes, keeping the trailing-slash normalization
// registryroutes.Parse applies.
func TestBootstrap_RegistryProxyRoutesFile_AuthSchemeAndUpstreamOrigin_Preserved(t *testing.T) {
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))

	t.Setenv("SPINDRIFT_TEST_ROUTES_BASIC_CRED", "s3cr3t")
	setKnob(t, "REGISTRY_PROXY_ROUTES_FILE", writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
upstream-origin = "https://registry.example.com/"
auth-scheme = "basic"
credential = { env = "SPINDRIFT_TEST_ROUTES_BASIC_CRED" }
`))
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() = %v, want no error: an auth-scheme + upstream-origin route must resolve", err)
	}
	t.Cleanup(lc.cleanup)

	if len(lc.config.registryProxyRoutes) != 1 {
		t.Fatalf("lc.config.registryProxyRoutes = %+v, want exactly 1 route", lc.config.registryProxyRoutes)
	}
	route := lc.config.registryProxyRoutes[0]
	if route.AuthScheme != "basic" {
		t.Errorf("route.AuthScheme = %q, want %q", route.AuthScheme, "basic")
	}
	if want := "https://registry.example.com"; route.Upstream != want {
		t.Errorf("route.Upstream = %q, want %q (trailing slash normalized away)", route.Upstream, want)
	}
}

// The routes file is the only surviving netrc credential path now the scalar
// knobs are retired, and the credential resolves by the route's own
// match-host. multiEntryNetrc puts a non-matching machine entry ahead of the
// matching one, so "first entry wins" would fail this.
func TestBootstrap_RegistryProxyRoutesFile_NetrcCredential_ResolvesByRouteHost(t *testing.T) {
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))

	netrcPath := filepath.Join(t.TempDir(), "netrc")
	if err := os.WriteFile(netrcPath, []byte(multiEntryNetrc), 0o600); err != nil {
		t.Fatalf("failed to write temp netrc file: %v", err)
	}
	setKnob(t, "REGISTRY_PROXY_ROUTES_FILE", writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
upstream-origin = "https://registry.example.com"
credential = { netrc = "`+netrcPath+`" }
`))
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() = %v, want no error: a resolvable netrc-sourced route credential must not be rejected", err)
	}
	t.Cleanup(lc.cleanup)

	if len(lc.config.registryProxyRoutes) != 1 || lc.config.registryProxyRoutes[0].Credential != "s3cr3t" {
		t.Errorf("lc.config.registryProxyRoutes = %+v, want exactly 1 route with Credential %q", lc.config.registryProxyRoutes, "s3cr3t")
	}
}

// The cargo-credentials sibling of the netrc test above: the credential comes
// from the [registries.NAME] table matching the route's registry-name, not its
// match-host. An unrelated table sits ahead of the matching one so "first table
// wins" would fail, and the token differs from the netrc test's so a
// copy-paste between the two tests fails instead of passing silently.
func TestBootstrap_RegistryProxyRoutesFile_CargoCredential_ResolvesByRegistryName(t *testing.T) {
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))

	const cargoCredentials = `[registries.other]
token = "wrong-token"

[registries.myreg]
token = "cargos3cr3t"
`
	credentialsPath := filepath.Join(t.TempDir(), "credentials.toml")
	if err := os.WriteFile(credentialsPath, []byte(cargoCredentials), 0o600); err != nil {
		t.Fatalf("failed to write temp credentials.toml file: %v", err)
	}
	setKnob(t, "REGISTRY_PROXY_ROUTES_FILE", writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
upstream-origin = "https://registry.example.com"
credential = { cargo-credentials = "`+credentialsPath+`", registry-name = "myreg" }
`))
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() = %v, want no error: a resolvable cargo-credentials-sourced route credential must not be rejected", err)
	}
	t.Cleanup(lc.cleanup)

	if len(lc.config.registryProxyRoutes) != 1 || lc.config.registryProxyRoutes[0].Credential != "cargos3cr3t" {
		t.Errorf("lc.config.registryProxyRoutes = %+v, want exactly 1 route with Credential %q", lc.config.registryProxyRoutes, "cargos3cr3t")
	}
}

// The registry proxy's documented off state survives becoming a routes builder
// (issue #3139): with REGISTRY_PROXY_ROUTES_FILE unset, bootstrap() succeeds
// with an empty route table and never touches credresolver.
func TestBootstrap_NoRoutesFile_EmptyRoutes(t *testing.T) {
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() = %v, want no error with no routes file set", err)
	}
	t.Cleanup(lc.cleanup)

	if len(lc.config.registryProxyRoutes) != 0 {
		t.Errorf("lc.config.registryProxyRoutes = %+v, want empty", lc.config.registryProxyRoutes)
	}
}

// An unresolvable route credential aborts bootstrap() naming that route's
// match-host, wrapped in errConfigInvalid. It fails at the registry-proxy-routes
// row's Peek probe in checks.go, which validate(c) runs before
// buildRegistryProxyRoutes, so this asserts that Peek wrap, not
// resolveRegistryRoutesFromFile's Resolve wrap (covered in its own test).
func TestBootstrap_RegistryProxyRoutesFile_ResolveFailure_ChecksGateNamesRoute(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))

	setKnob(t, "REGISTRY_PROXY_ROUTES_FILE", writeRoutesFile(t, `
[[routes]]
match-host = "registry.example.com"
credential = { env = "SPINDRIFT_TEST_ROUTES_CRED_DOES_NOT_EXIST" }
`))
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err == nil {
		t.Fatal("bootstrap() = nil error, want an error: the route's env credential is unresolvable")
	}
	if lc != nil {
		t.Fatalf("bootstrap() on error = %+v, want nil launch context", lc)
	}
	if !errors.Is(err, errConfigInvalid) {
		t.Fatalf("bootstrap() error = %v, want errors.Is(err, errConfigInvalid) = true", err)
	}
	if !strings.Contains(err.Error(), "registry.example.com") {
		t.Errorf("bootstrap() error = %q, must name the offending route's match-host", err.Error())
	}
}

// A throwaway checkout with one commit on "main", for use as the pwd argument
// to seedAccumulationRepoIfHostSeeded.
func mustSeedableCheckout(t *testing.T) string {
	t.Helper()
	checkout := t.TempDir()
	mustInitCheckout(t, checkout, "main")
	return checkout
}

// Presence on disk is not enough: HEAD must resolve to a real ref with a
// commit, not the dangling ref git init --bare leaves behind (see
// SeedAccumulationRepo's symbolic-ref step), because cloning is what the
// acceptance criterion turns on.
func assertClonableAccumulationRepo(t *testing.T, repoPath, baseBranch string) {
	t.Helper()
	if _, err := os.Stat(repoPath); err != nil {
		t.Fatalf("Accumulation repo not created: %v", err)
	}
	if err := runGit(repoPath, "rev-parse", "--verify", "refs/heads/"+baseBranch); err != nil {
		t.Errorf("Accumulation repo has no %s ref: %v", baseBranch, err)
	}
	head, err := exec.Command("git", "-C", repoPath, "symbolic-ref", "HEAD").Output()
	if err != nil {
		t.Fatalf("symbolic-ref HEAD: %v", err)
	}
	if got := strings.TrimSpace(string(head)); got != "refs/heads/"+baseBranch {
		t.Errorf("Accumulation repo HEAD = %s, want refs/heads/%s", got, baseBranch)
	}
}

// seedAccumulationRepoIfHostSeeded wires local.SeedAccumulationRepo (ADR
// 0033) against the config's resolved codeForgeAccumulationRepoDir and
// baseBranch. Seeding must happen before any Box runs (issue #1726): a
// defaulted but nonexistent path makes the /repo mount silently skip.
func TestSeedAccumulationRepoIfHostSeeded_Local_SeedsFromPwd(t *testing.T) {
	checkout := mustSeedableCheckout(t)

	repoPath := filepath.Join(t.TempDir(), "accum.git")
	c := baseConfig()
	c.CodeForge = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	c.BaseBranch = "main"

	lock, err := seedAccumulationRepoIfHostSeeded(c, checkout)
	if err != nil {
		t.Fatalf("seedAccumulationRepoIfHostSeeded: %v", err)
	}
	if lock == nil {
		t.Fatal("seedAccumulationRepoIfHostSeeded lock = nil, want a held *local.AccumulationLock (issue #2441)")
	}
	t.Cleanup(func() { _ = lock.Release() })

	assertClonableAccumulationRepo(t, repoPath, "main")
}

// No seeding occurs for github/git (issue #1726). The nonexistent pwd would
// fail SeedAccumulationRepo's git push if it were invoked, so a nil error
// proves the no-op.
func TestSeedAccumulationRepoIfHostSeeded_NonLocal_NoOp(t *testing.T) {
	c := baseConfig()
	c.CodeForge = "github"

	lock, err := seedAccumulationRepoIfHostSeeded(c, "/nonexistent/pwd")
	if err != nil {
		t.Errorf("seedAccumulationRepoIfHostSeeded(CODE_FORGE=github) = %v, want nil (no-op)", err)
	}
	if lock != nil {
		t.Errorf("seedAccumulationRepoIfHostSeeded(CODE_FORGE=github) lock = %v, want nil (no-op)", lock)
	}
}

// The research dispatch kind seeds too under CODE_FORGE=local while
// c.selfContained is false (issue #2439): research still clones and explores
// the repo in-box via the box main's clone, so it needs /repo
// mounted like work does. Only the selfContained sub-mode stays a no-op.
func TestSeedAccumulationRepoIfHostSeeded_ResearchKind_SeedsFromPwd(t *testing.T) {
	checkout := mustSeedableCheckout(t)

	repoPath := filepath.Join(t.TempDir(), "accum.git")
	c := baseConfig()
	c.CodeForge = "local"
	c.dispatchKind = dispatchkind.Research
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	c.BaseBranch = "main"

	lock, err := seedAccumulationRepoIfHostSeeded(c, checkout)
	if err != nil {
		t.Fatalf("seedAccumulationRepoIfHostSeeded: %v", err)
	}
	if lock == nil {
		t.Fatal("seedAccumulationRepoIfHostSeeded lock = nil, want a held *local.AccumulationLock (issue #2441)")
	}
	t.Cleanup(func() { _ = lock.Release() })

	assertClonableAccumulationRepo(t, repoPath, "main")
}

// Self-contained research skips seeding even under CODE_FORGE=local: it never
// mounts /repo or clones anything, so seeding would only add a way to fail (a
// missing baseBranch in pwd) for a run that never uses the repo. The
// nonexistent pwd would fail SeedAccumulationRepo's git push if it were
// invoked, so a nil error proves the no-op.
func TestSeedAccumulationRepoIfHostSeeded_ResearchSelfContained_NoOp(t *testing.T) {
	c := baseConfig()
	c.CodeForge = "local"
	c.dispatchKind = dispatchkind.Research
	c.selfContained = true
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", filepath.Join(t.TempDir(), "accum.git"))
	c.BaseBranch = "main"

	lock, err := seedAccumulationRepoIfHostSeeded(c, "/nonexistent/pwd")
	if err != nil {
		t.Errorf("seedAccumulationRepoIfHostSeeded(research kind, selfContained) = %v, want nil (no-op)", err)
	}
	if lock != nil {
		t.Errorf("seedAccumulationRepoIfHostSeeded(research kind, selfContained) lock = %v, want nil (no-op)", lock)
	}
}

// The core regression test for issue #2441: a second call against the same
// repoPath, standing in for a concurrent spindrift process, must fail while
// the first call's lock is held rather than race SeedAccumulationRepo's
// seed+mount window. A third call after release succeeds, proving the lock is
// per-run and not permanent.
func TestSeedAccumulationRepoIfHostSeeded_ConcurrentCallSameRepo_FailsUntilReleased(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")
	c := baseConfig()
	c.CodeForge = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	c.BaseBranch = "main"

	firstLock, err := seedAccumulationRepoIfHostSeeded(c, checkout)
	if err != nil {
		t.Fatalf("first seedAccumulationRepoIfHostSeeded: %v", err)
	}
	if firstLock == nil {
		t.Fatal("first seedAccumulationRepoIfHostSeeded lock = nil, want a held *local.AccumulationLock")
	}

	secondLock, err := seedAccumulationRepoIfHostSeeded(c, checkout)
	if err == nil {
		t.Error("second seedAccumulationRepoIfHostSeeded while first lock held = nil error, want contention error (issue #2441)")
	}
	if secondLock != nil {
		t.Errorf("second seedAccumulationRepoIfHostSeeded while first lock held = %v, want nil lock on error", secondLock)
	}

	if err := firstLock.Release(); err != nil {
		t.Fatalf("firstLock.Release(): %v", err)
	}

	thirdLock, err := seedAccumulationRepoIfHostSeeded(c, checkout)
	if err != nil {
		t.Fatalf("third seedAccumulationRepoIfHostSeeded after release: %v", err)
	}
	if thirdLock == nil {
		t.Fatal("third seedAccumulationRepoIfHostSeeded after release lock = nil, want a held *local.AccumulationLock")
	}
	t.Cleanup(func() { _ = thirdLock.Release() })
}

// Regression test for the seed-failure path's `_ = lock.Release()` in
// bootstrap.go: a push that fails after the lock is held must release it, or
// the repo stays wedged for the rest of the process. A nil returned lock does
// not prove that (a caller could nil it out without releasing), so this
// reacquires the flock directly against the same repoPath.
func TestSeedAccumulationRepoIfHostSeeded_SeedFailure_ReleasesLock(t *testing.T) {
	checkout := t.TempDir()
	testutil.GitRun(t, checkout, "init", "-b", "main")
	// No commit: baseBranch has no ref yet, so SeedAccumulationRepo's push
	// fails after the lock is already acquired.

	repoPath := filepath.Join(t.TempDir(), "accum.git")
	c := baseConfig()
	c.CodeForge = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	c.BaseBranch = "main"

	lock, err := seedAccumulationRepoIfHostSeeded(c, checkout)
	if err == nil {
		t.Fatal("seedAccumulationRepoIfHostSeeded with an empty checkout = nil error, want a seed failure")
	}
	if lock != nil {
		t.Fatalf("seedAccumulationRepoIfHostSeeded on seed failure lock = %v, want nil", lock)
	}

	reacquired, err := local.AcquireAccumulationLock(repoPath)
	if err != nil {
		t.Fatalf("AcquireAccumulationLock after seed failure: %v, want the failed attempt's lock to have been released", err)
	}
	t.Cleanup(func() { _ = reacquired.Release() })
}

// Regression test for bootstrap's early-return window (issue #2441): every
// step after seedAccumulationRepoIfHostSeeded hands back a held lock used to
// leak it on `return nil, err`. RUNTIME=bwrap keeps EnsureReady() a no-op, so
// BOX_FORGE_AND_ISSUE_ACCESS=read-only against the github tracker fails
// checkReadOnlyCapabilityGate offline, exactly inside that window.
func TestBootstrap_EarlyErrorAfterAccumLockAcquired_ReleasesLock(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")

	setKnob(t, "REPO_SLUG", "owner/repo")
	t.Setenv("GH_TOKEN", "test-token")
	setKnob(t, "GIT_USER_NAME", "Test")
	setKnob(t, "GIT_USER_EMAIL", "test@example.com")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test-oauth-token")
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	setKnob(t, "BASE_BRANCH", "main")
	setKnob(t, "MERGE_MODE", "immediate")
	setRunner(t, "bwrap", "bwrap")
	setKnob(t, "BOX_FORGE_AND_ISSUE_ACCESS", "read-only")
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err == nil {
		t.Fatal("bootstrap() with BOX_FORGE_AND_ISSUE_ACCESS=read-only against the github tracker = nil error, want checkReadOnlyCapabilityGate to reject it")
	}
	if lc != nil {
		t.Fatalf("bootstrap() on early error = %+v, want nil launch context", lc)
	}

	reacquired, err := local.AcquireAccumulationLock(repoPath)
	if err != nil {
		t.Fatalf("AcquireAccumulationLock after bootstrap's early error: %v, want the held lock to have been released", err)
	}
	t.Cleanup(func() { _ = reacquired.Release() })
}

// The load-bearing half of issue #2441: the accum lock stays held across a
// successful bootstrap() return and is released only by lc.cleanup(). Deleting
// cleanup's accumLock.Release() leaves every other test green, since nothing
// else calls lc.cleanup() and then reacquires, so this checks contention
// before cleanup and a free lock after.
func TestBootstrap_Success_HoldsAccumLockUntilCleanup(t *testing.T) {
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")

	issuesDir := t.TempDir()
	issueFile := `---
title: Some issue
state: untriaged
labels: []
created: 2026-07-09T12:00:00Z
---
body
`
	if err := os.WriteFile(filepath.Join(issuesDir, "42.md"), []byte(issueFile), 0o644); err != nil {
		t.Fatal(err)
	}

	setKnob(t, "REPO_SLUG", "owner/repo")
	t.Setenv("GH_TOKEN", "test-token")
	setKnob(t, "GIT_USER_NAME", "Test")
	setKnob(t, "GIT_USER_EMAIL", "test@example.com")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test-oauth-token")
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	setKnob(t, "BASE_BRANCH", "main")
	setKnob(t, "MERGE_MODE", "immediate")
	setRunner(t, "bwrap", "bwrap")
	setKnob(t, "ISSUE_TRACKER", "local")
	setKnob(t, "LOCAL_ISSUES_DIR", issuesDir)
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() = %v, want a successful launch context", err)
	}
	if lc == nil {
		t.Fatal("bootstrap() launch context = nil, want a non-nil *launchContext on success")
	}

	if _, err := local.AcquireAccumulationLock(repoPath); err == nil {
		t.Error("AcquireAccumulationLock before lc.cleanup() = nil error, want contention (accum lock should still be held after a successful bootstrap())")
	}

	lc.cleanup()

	reacquired, err := local.AcquireAccumulationLock(repoPath)
	if err != nil {
		t.Fatalf("AcquireAccumulationLock after lc.cleanup(): %v, want the lock to have been released", err)
	}
	t.Cleanup(func() { _ = reacquired.Release() })
}

// Issue #3522: marks written to lc.terminated must reach the merge settler's
// checkpoints, so bootstrap() must hand the launch context the settler's own
// registry rather than a fresh one. TestNewSettlers_MergeSettlerSharesTheSessionRegistry
// covers newSettlers alone; only this catches the launchContext literal's
// terminated: being swapped for a fresh terminate.NewRegistry().
func TestBootstrap_Success_SharesTheSessionRegistry(t *testing.T) {
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() = %v, want a successful launch context", err)
	}
	if lc == nil {
		t.Fatal("bootstrap() launch context = nil, want a non-nil *launchContext on success")
	}
	t.Cleanup(lc.cleanup)

	s, ok := lc.merge.(*settle.Settle)
	if !ok {
		t.Fatalf("lc.merge = %T, want *settle.Settle", lc.merge)
	}
	if lc.terminated != s.Registry() {
		t.Error("lc.terminated is not the merge settler's registry, want the one shared instance")
	}
}

// A PATH that still resolves "git" (bootstrap's seeding shells out to it) and
// a stub "bwrap" (validate(c)'s runtime prerequisite LookPath probe runs even
// earlier), but excludes pasta, so the bwrap pasta launch gate's LookPath("pasta")
// fails whether or not the real test runner has pasta installed.
func pathWithoutPasta(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git not found on PATH: %v", err)
	}
	bwrapStubDir := t.TempDir()
	bwrapStub := filepath.Join(bwrapStubDir, "bwrap")
	if err := os.WriteFile(bwrapStub, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write stub bwrap: %v", err)
	}
	return bwrapStubDir + string(os.PathListSeparator) + filepath.Dir(git)
}

// The wiring test for issue #2666: internal/runner/bwrap/prerequisites_test.go covers
// the pasta gate directly, but every other RUNNER_KIND=bwrap bootstrap
// test stubs pasta onto PATH, so a bootstrap() that stopped calling the gate
// would leave them all green. Here pasta is absent, and bootstrap() itself
// must return an error naming pasta and PATH.
func TestBootstrap_BwrapDefaultNetworkModeMissingPasta_BlocksLaunch(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")

	issuesDir := t.TempDir()
	issueFile := `---
title: Some issue
state: untriaged
labels: []
created: 2026-07-09T12:00:00Z
---
body
`
	if err := os.WriteFile(filepath.Join(issuesDir, "42.md"), []byte(issueFile), 0o644); err != nil {
		t.Fatal(err)
	}

	setKnob(t, "REPO_SLUG", "owner/repo")
	t.Setenv("GH_TOKEN", "test-token")
	setKnob(t, "GIT_USER_NAME", "Test")
	setKnob(t, "GIT_USER_EMAIL", "test@example.com")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test-oauth-token")
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	setKnob(t, "BASE_BRANCH", "main")
	setKnob(t, "MERGE_MODE", "immediate")
	setRunner(t, "bwrap", "bwrap")
	setKnob(t, "ISSUE_TRACKER", "local")
	setKnob(t, "LOCAL_ISSUES_DIR", issuesDir)
	t.Chdir(checkout)
	// No stubPastaOnPath(t) here, unlike every other
	// RUNNER_KIND=bwrap test in this file: PATH holds only a stub bwrap and
	// git's directory, so pasta cannot resolve.
	t.Setenv("PATH", pathWithoutPasta(t))

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err == nil {
		t.Fatal("bootstrap() with RUNNER_KIND=bwrap, default NETWORK_MODE, and pasta absent from PATH = nil error, want the pasta launch gate to block the launch")
	}
	if lc != nil {
		t.Fatalf("bootstrap() on a pasta-gate error = %+v, want nil launch context", lc)
	}
	if !strings.Contains(err.Error(), "pasta") {
		t.Errorf("bootstrap() error = %q, want it to mention pasta", err.Error())
	}
	if !strings.Contains(err.Error(), "PATH") {
		t.Errorf("bootstrap() error = %q, want it to mention PATH", err.Error())
	}
}

// runner.ValidateRuntime only probes presence with exec.LookPath, so any
// executable file satisfies it. The stub exits nonzero on every invocation,
// mimicking an OCI CLI failing `image inspect` against a missing image: the
// bwrap branch never runs it, so a selection wrongly routed to the OCI branch
// shows up as a readiness failure instead of passing either way.
func stubExecutableOnPath(t *testing.T, name string) {
	t.Helper()
	bin := t.TempDir()
	script := filepath.Join(bin, name)
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// stubPastaScript is a pasta stub that passes bwrap.ValidatePasta's usability
// probe, which requires pasta's output to carry a marker line. The literal
// mirrors the unexported netnsProbeOK in internal/runner/bwrap.
const stubPastaScript = "#!/bin/sh\necho 'spindrift-netns-probe: ok'\n"

// stubPastaOnPath puts stubPastaScript on PATH as pasta.
func stubPastaOnPath(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := filepath.Join(bin, "pasta")
	if err := os.WriteFile(script, []byte(stubPastaScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Runner selection keys off RUNNER_KIND, not a runtime-name comparison (issue
// #2538). RUNTIME=podman is what the old `c.runtime == "bwrap"` check read as
// "select OCI". bwrapAdapter's IsReady() never shells out, so a successful
// bootstrap() proves the bwrap branch was taken; the old comparison would run
// `podman image inspect` and fail. The stub podman only satisfies LookPath.
func TestBootstrap_RunnerKindBwrap_OverridesMismatchedRuntime(t *testing.T) {
	stubExecutableOnPath(t, "podman")
	stubPastaOnPath(t)
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")

	issuesDir := t.TempDir()
	issueFile := `---
title: Some issue
state: untriaged
labels: []
created: 2026-07-09T12:00:00Z
---
body
`
	if err := os.WriteFile(filepath.Join(issuesDir, "42.md"), []byte(issueFile), 0o644); err != nil {
		t.Fatal(err)
	}

	setKnob(t, "REPO_SLUG", "owner/repo")
	t.Setenv("GH_TOKEN", "test-token")
	setKnob(t, "GIT_USER_NAME", "Test")
	setKnob(t, "GIT_USER_EMAIL", "test@example.com")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test-oauth-token")
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	setKnob(t, "BASE_BRANCH", "main")
	setKnob(t, "MERGE_MODE", "immediate")
	setRunner(t, "podman", "bwrap")
	setKnob(t, "ISSUE_TRACKER", "local")
	setKnob(t, "LOCAL_ISSUES_DIR", issuesDir)
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, false, dispatchkind.Work, false)
	if err != nil {
		t.Fatalf("bootstrap() with RUNNER_KIND=bwrap and RUNTIME=podman = %v, want success (bwrap selected)", err)
	}
	if lc == nil {
		t.Fatal("bootstrap() launch context = nil, want a non-nil *launchContext on success")
	}
	t.Cleanup(lc.cleanup)
}

// The mirror of the test above: RUNNER_KIND=oci routes to the OCI adapter even
// with RUNTIME=bwrap. The stub bwrap keeps ValidateRuntime's LookPath (keyed
// off RUNTIME) from short-circuiting before selection runs, which would make
// this pass whichever branch was taken. Asserting the adapter's own "image
// absent" message, not just err != nil, is what pins the OCI branch.
func TestBootstrap_RunnerKindOCI_OverridesMatchingRuntime(t *testing.T) {
	stubExecutableOnPath(t, "bwrap")
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")

	issuesDir := t.TempDir()
	issueFile := `---
title: Some issue
state: untriaged
labels: []
created: 2026-07-09T12:00:00Z
---
body
`
	if err := os.WriteFile(filepath.Join(issuesDir, "42.md"), []byte(issueFile), 0o644); err != nil {
		t.Fatal(err)
	}

	setKnob(t, "REPO_SLUG", "owner/repo")
	t.Setenv("GH_TOKEN", "test-token")
	setKnob(t, "GIT_USER_NAME", "Test")
	setKnob(t, "GIT_USER_EMAIL", "test@example.com")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test-oauth-token")
	setKnob(t, "CODE_FORGE", "local")
	setKnob(t, "CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	setKnob(t, "BASE_BRANCH", "main")
	setKnob(t, "MERGE_MODE", "immediate")
	setRunner(t, "bwrap", "oci")
	setKnob(t, "ISSUE_TRACKER", "local")
	setKnob(t, "LOCAL_ISSUES_DIR", issuesDir)
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, false, dispatchkind.Work, false)
	if err == nil || !strings.Contains(err.Error(), "image absent") {
		t.Fatalf("bootstrap() with RUNNER_KIND=oci and RUNTIME=bwrap = %v, want the OCI adapter's \"image absent\" readiness error", err)
	}
	if lc != nil {
		t.Fatalf("bootstrap() on readiness error = %+v, want nil launch context", lc)
	}
}

// `dispatch --no-build` with the image absent exits non-zero naming
// `spindrift build`, never building and never starting a Box (issue #4284).
// RUNNER_KIND=oci with a stub bwrap runtime makes the OCI adapter's
// readiness check hit "image absent" with no real podman or network; the
// stubs record their argv so a build or a `run` would show up.
func TestMainRun_DispatchNoBuild_ImageAbsentFailsFastNamingBuild(t *testing.T) {
	bin, logs := t.TempDir(), t.TempDir()
	for _, name := range []string{"bwrap", "nix"} {
		script := "#!/bin/sh\necho \"$*\" >>" + filepath.Join(logs, name) + "\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	checkout := mustSeedableCheckout(t)

	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	setArtifact(t, "RUNNER_KIND", "oci")
	t.Chdir(checkout)

	trackerBuilt := 0
	beforeLocalTracker(t, func() { trackerBuilt++ })

	var stdout, stderr bytes.Buffer
	code := mainRunKnobsAsFlags(t, []string{"dispatch", "--no-build"}, &stdout, &stderr)
	if code != int(exitcode.BoxAbsent) {
		t.Errorf("exit code = %d, want %d (box-absent)", code, int(exitcode.BoxAbsent))
	}
	if trackerBuilt != 0 {
		t.Errorf("tracker built %d times before the readiness check, want 0", trackerBuilt)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "spindrift build") {
		t.Errorf("stderr = %q, want it to name `spindrift build`", stderr.String())
	}
	if nixLog, err := os.ReadFile(filepath.Join(logs, "nix")); err == nil {
		t.Errorf("nix invoked under --no-build: %q", nixLog)
	}
	runtimeLog, _ := os.ReadFile(filepath.Join(logs, "bwrap"))
	for _, line := range strings.Split(string(runtimeLog), "\n") {
		if strings.HasPrefix(line, "run ") {
			t.Errorf("runtime started a Box under --no-build: %q", line)
		}
	}
}

// An EnsureReady failure aborts bootstrap before any launch context (and so
// any Box) exists. The stub podman fails every call, so the image is absent;
// the stub nix fails with a genuine derivation error, so no container
// fallback masks it.
func TestBootstrap_EnsureReadyError_AbortsBeforeLaunch(t *testing.T) {
	stubExecutableOnPath(t, "podman")
	nixBin := t.TempDir()
	nixStub := "#!/bin/sh\necho \"error: undefined variable 'frobnicate'\" >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(nixBin, "nix"), []byte(nixStub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", nixBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMPDIR", t.TempDir()) // the image realize lock lives under os.TempDir
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")

	setMinimalLocalBootstrapEnv(t, repoPath)
	setRunner(t, "podman", "oci")
	t.Chdir(checkout)

	lc, err := bootstrap(driverRuntime(t), io.Discard, true, dispatchkind.Work, false)
	if err == nil || !strings.Contains(err.Error(), "nix build of the spindrift image failed") {
		t.Fatalf("bootstrap(ensureReady) = %v, want the EnsureReady \"nix build of the spindrift image failed\" error", err)
	}
	if lc != nil {
		t.Fatalf("bootstrap() on EnsureReady error = %+v, want nil launch context", lc)
	}
}

// The mirror is re-seeded for every Pass (issue #6896): a commit the operator
// lands on the base branch between two Passes must be in the mirror the second
// Pass mounts, not just the one bootstrap seeded at launch.
func TestSeedMirrorHook_Local_ReseedsBaseAdvanceBetweenPasses(t *testing.T) {
	checkout := mustSeedableCheckout(t)
	repoPath := filepath.Join(t.TempDir(), "accum.git")
	c := baseConfig()
	c.CodeForge = "local"
	c.setRowKnob("CODE_FORGE_ACCUMULATION_REPO_DIR", repoPath)
	c.BaseBranch = "main"

	hook := seedMirrorHook(c, checkout, nil)
	if hook == nil {
		t.Fatal("seedMirrorHook(CODE_FORGE=local) = nil, want a per-Pass seed")
	}
	dir, _, err := hook()
	if err != nil {
		t.Fatalf("first seed: %v", err)
	}
	if dir != repoPath {
		t.Errorf("seed dir = %q, want %q", dir, repoPath)
	}
	first := testutil.GitOutput(t, repoPath, "rev-parse", "refs/heads/main")

	testutil.WriteFixture(t, checkout, "later.txt", "later")
	testutil.GitRun(t, checkout, "add", "later.txt")
	testutil.GitRun(t, checkout, "commit", "-m", "later")
	advanced := testutil.GitOutput(t, checkout, "rev-parse", "HEAD")

	if _, _, err := hook(); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	got := testutil.GitOutput(t, repoPath, "rev-parse", "refs/heads/main")
	if got == first || got != advanced {
		t.Errorf("mirror refs/heads/main = %s, want the advanced base %s (was %s)", got, advanced, first)
	}
}

// With no MirrorSeeder handed in, a backend row that does not host-seed a
// mirror gets no hook, and self-contained research never gets one. No
// registered forge reaches the nil-seeder input in production; see
// seedMirrorHook's doc.
func TestSeedMirrorHook_NoMirror_Nil(t *testing.T) {
	cases := map[string]func(*config){
		"self-contained research": func(c *config) { c.CodeForge = "local"; c.selfContained = true },
	}
	for _, d := range backend.Registry {
		if !d.HostSeededMirror {
			cases[d.Name] = func(c *config) { c.CodeForge = d.Name }
		}
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := baseConfig()
			mutate(&c)
			if hook := seedMirrorHook(c, "/nonexistent/pwd", nil); hook != nil {
				t.Errorf("seedMirrorHook = non-nil, want nil (no host-seeded mirror)")
			}
		})
	}
}

// git hosts a mirror only under a read-only Box (issue #6898): the Box holds
// no credential for the remote, so the launcher seeds a per-Pass mirror with
// the host's and the Box clones from it. Every head lands in it, so an agent
// branch already on the remote is there for branch recovery.
func TestSeedMirrorHook_Git_ReadOnlySeedsFromRemote(t *testing.T) {
	gitIdentity(t)
	fx := forgetest.NewGitRepoFixture(t, "main")
	fx.SeedBranch("agent/issue-3", "3")
	pwd := t.TempDir()
	t.Cleanup(removeScratchMirrors)
	c := baseConfig()
	c.CodeForge = "git"
	c.BoxForgeAndIssueAccess = "read-only"
	c.BaseBranch = "main"
	c.setRowKnob("CODE_FORGE_REMOTE_URL", fx.Bare)

	hook := seedMirrorHook(c, pwd, nil)
	if hook == nil {
		t.Fatal("seedMirrorHook(CODE_FORGE=git, read-only) = nil, want a per-Pass seed")
	}
	dir, _, err := hook()
	if err != nil {
		t.Fatalf("first seed: %v", err)
	}
	if !strings.HasPrefix(dir, filepath.Join(pwd, ".spindrift")+string(filepath.Separator)) {
		t.Errorf("mirror dir %q is not under <pwd>/.spindrift", dir)
	}
	for _, b := range []string{"main", "agent/issue-3"} {
		if got, want := testutil.GitOutput(t, dir, "rev-parse", "refs/heads/"+b), fx.BranchSHA(b); got != want {
			t.Errorf("mirror %s = %s, want %s", b, got, want)
		}
	}

	fx.AdvanceBase()
	dir2, _, err := hook()
	if err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if dir2 != dir {
		t.Errorf("second seed dir = %q, want the same mirror %q", dir2, dir)
	}
	if got, want := testutil.GitOutput(t, dir, "rev-parse", "refs/heads/main"), fx.BranchSHA("main"); got != want {
		t.Errorf("mirror main = %s, want the advanced base %s", got, want)
	}

	removeScratchMirrors()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("mirror dir survives removeScratchMirrors: stat err = %v", err)
	}
}

// git has no Accumulation repo to seed at launch even when it hosts a mirror.
func TestSeedAccumulationRepoIfHostSeeded_GitReadOnly_NoOp(t *testing.T) {
	c := baseConfig()
	c.CodeForge = "git"
	c.BoxForgeAndIssueAccess = "read-only"
	lock, err := seedAccumulationRepoIfHostSeeded(c, "/nonexistent/pwd")
	if err != nil || lock != nil {
		t.Errorf("seedAccumulationRepoIfHostSeeded(git, read-only) = (%v, %v), want (nil, nil)", lock, err)
	}
}

// Every forge whose mirror the Box can clone from carries a SeedMirror hook.
func TestHostSeededMirrorRowsHaveSeedMirror(t *testing.T) {
	for _, d := range backend.Registry {
		row, _ := backendkit.ByName(d.Name)
		if got := row.SeedMirror != nil; got != d.HostSeededMirror {
			t.Errorf("%s: SeedMirror non-nil = %v, want %v (HostSeededMirror)", d.Name, got, d.HostSeededMirror)
		}
	}
}

func gitIdentity(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "Test Bot")
	t.Setenv("GIT_AUTHOR_EMAIL", "bot@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test Bot")
	t.Setenv("GIT_COMMITTER_EMAIL", "bot@example.com")
}

// stubSeeder fails with err and writes nothing, for the failure paths; success
// paths use refreshSeeder over a real fixture.
type stubSeeder struct{ err error }

func (s stubSeeder) SeedMirror(string) error { return s.err }

// refreshSeeder refreshes a real mirror of src to HEAD at main through
// gitexec.Remote, as the github and Connector seeders do.
type refreshSeeder struct{ src string }

func (s refreshSeeder) SeedMirror(dir string) error {
	return gitexec.NewRemote("test", s.src, gitexec.Credential{}, time.Minute).RefreshMirror(dir, "main")
}

func hostFetchConfig(access string) config { return hostFetchConfigFor("github", access) }

func hostFetchConfigFor(codeForge, access string) config {
	c := baseConfig()
	c.CodeForge = codeForge
	c.BoxForgeAndIssueAccess = access
	c.BaseBranch = "main"
	return c
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Each Pass fetches into a dir of its own under the operator's tree (a podman
// machine on macOS shares it, unlike /tmp), and the release removes it, so
// parallel Passes never share a mirror and none outlives its Box. The
// pass-*.lock beside each dir is what lets the startup sweep reclaim one a
// killed launcher left behind, so the release removes it too.
func TestSeedMirrorHook_HostFetch_FreshDirPerPassRemovedOnRelease(t *testing.T) {
	gitIdentity(t)
	fx := forgetest.NewGitRepoFixture(t, "main")
	pwd := t.TempDir()
	hook := seedMirrorHook(hostFetchConfig("read-only"), pwd, refreshSeeder{src: fx.Bare})
	if hook == nil {
		t.Fatal("seedMirrorHook(github, read-only) = nil, want a per-Pass host-side fetch")
	}

	dir1, release1, err := hook()
	if err != nil {
		t.Fatalf("first Pass: %v", err)
	}
	dir2, release2, err := hook()
	if err != nil {
		t.Fatalf("second Pass: %v", err)
	}
	if dir1 == dir2 {
		t.Fatalf("both Passes got %q, want distinct mirror dirs", dir1)
	}
	root := hostpaths.MirrorRoot(pwd)
	for _, d := range []string{dir1, dir2} {
		if !strings.HasPrefix(d, root+string(filepath.Separator)) || filepath.Base(d) != "repo.git" {
			t.Errorf("mirror dir %q, want <pwd>/.spindrift/mirror/<pass>/repo.git", d)
		}
		if !dirExists(d) {
			t.Errorf("mirror dir %q does not exist before its release", d)
		}
	}

	if _, err := os.Stat(lockeddir.LockPath(filepath.Dir(dir1))); err != nil {
		t.Errorf("no lock beside the first Pass's mirror: %v", err)
	}
	release1()
	if dirExists(dir1) || dirExists(filepath.Dir(dir1)) {
		t.Errorf("first Pass's mirror survives its release: %s", dir1)
	}
	if _, err := os.Stat(lockeddir.LockPath(filepath.Dir(dir1))); !os.IsNotExist(err) {
		t.Errorf("first Pass's lock survives its release: stat err = %v", err)
	}
	if !dirExists(dir2) {
		t.Errorf("releasing the first Pass removed the second's mirror %s", dir2)
	}
	release2()
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("%d mirror entries left under %s after both releases", len(entries), root)
	}
}

// The host-fetched dir mounts read-only at /repo; the adapters' rendering of
// that spec is covered by TestMirrorAndOutboxMounts_RenderedByBwrap and its OCI
// twin.
func TestSeedMirrorHook_HostFetch_DirMountsReadOnlyAtRepo(t *testing.T) {
	for _, codeForge := range []string{"github", "forgejo"} {
		t.Run(codeForge, func(t *testing.T) {
			gitIdentity(t)
			fx := forgetest.NewGitRepoFixture(t, "main")
			hook := seedMirrorHook(hostFetchConfigFor(codeForge, "read-only"), t.TempDir(), refreshSeeder{src: fx.Bare})
			if hook == nil {
				t.Fatalf("seedMirrorHook(%s, read-only) = nil, want a per-Pass host-side fetch", codeForge)
			}
			dir, release, err := hook()
			if err != nil {
				t.Fatalf("seed: %v", err)
			}
			defer release()

			var found bool
			for _, spec := range runner.BuildMountSpecs(runner.MountParams{}, runner.Box{MirrorDir: dir}) {
				if spec.Target != runner.MirrorTarget {
					continue
				}
				found = true
				if spec.Source != dir || !spec.ReadOnly {
					t.Errorf("/repo mount = %+v, want read-only from %s", spec, dir)
				}
			}
			if !found {
				t.Errorf("no %s mount for MirrorDir %s", runner.MirrorTarget, dir)
			}
		})
	}
}

// A failed host-side fetch is the Pass's error, raised before any Box starts
// (dispatch's TestRun_SeedMirrorErrorFailsPassBeforeBox), and leaves no
// half-seeded dir behind.
func TestSeedMirrorHook_HostFetch_FailureNamesFetchAndLeavesNoDir(t *testing.T) {
	pwd := t.TempDir()
	cause := errors.New("git clone: exit status 128")
	hook := seedMirrorHook(hostFetchConfig("read-only"), pwd, stubSeeder{err: cause})

	dir, release, err := hook()
	if err == nil {
		release()
		t.Fatalf("seed = %q, want an error", dir)
	}
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "host-side fetch") {
		t.Errorf("error = %v, want it to name the host-side fetch and wrap %v", err, cause)
	}
	if entries, _ := os.ReadDir(hostpaths.MirrorRoot(pwd)); len(entries) != 0 {
		t.Errorf("%d entries left under .spindrift/mirror after a failed fetch", len(entries))
	}
}

// The hook wraps a missing-base refresh failure with the forge, so the Pass
// fails host-side rather than as a checkout inside the Box; the error still
// carries the base and the remote's default branch.
func TestSeedMirrorHook_HostFetch_MissingBaseNamesBaseAndDefaultAndLeavesNoDir(t *testing.T) {
	gitIdentity(t)
	fx := forgetest.NewGitRepoFixture(t, "master")
	// The fixture bare's HEAD follows init.defaultBranch, not the pushed branch.
	testutil.GitRun(t, fx.Bare, "symbolic-ref", "HEAD", "refs/heads/master")
	pwd := t.TempDir()
	hook := seedMirrorHook(hostFetchConfig("read-only"), pwd, refreshSeeder{src: fx.Bare})

	dir, release, err := hook()
	if err == nil {
		release()
		t.Fatalf("seed = %q, want an error for a missing base branch", dir)
	}
	for _, want := range []string{`"main"`, `"master"`, "github"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %s", err, want)
		}
	}
	if entries, _ := os.ReadDir(hostpaths.MirrorRoot(pwd)); len(entries) != 0 {
		t.Errorf("%d entries left under .spindrift/mirror after a missing base", len(entries))
	}
}

func TestSeedMirrorHook_HostFetch_BaseOnRemoteSeeds(t *testing.T) {
	gitIdentity(t)
	fx := forgetest.NewGitRepoFixture(t, "main")
	hook := seedMirrorHook(hostFetchConfig("read-only"), t.TempDir(), refreshSeeder{src: fx.Bare})

	dir, release, err := hook()
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	defer release()
	if ok, err := gitexec.HasBranch(dir, "main"); err != nil || !ok {
		t.Errorf("HasBranch(%s, main) = %v, %v, want true, nil", dir, ok, err)
	}
}
func TestNewScratchMirrorDir_LocksBesideDirAndRemoveDropsBoth(t *testing.T) {
	pwd := t.TempDir()
	t.Cleanup(removeScratchMirrors)
	seedMirrorMu.Lock()
	repo, err := newScratchMirrorDir(pwd)
	seedMirrorMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(repo)
	if _, err := os.Stat(lockeddir.LockPath(dir)); err != nil {
		t.Fatalf("no lock beside %s: %v", dir, err)
	}
	removeScratchMirrors()
	for _, p := range []string{dir, lockeddir.LockPath(dir)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s survives removeScratchMirrors: stat err = %v", p, err)
		}
	}
}

func TestSweepOrphanedLockedDirs_RemovesOrphansKeepsLive(t *testing.T) {
	pwd := t.TempDir()
	mk := func(root, name string) string {
		d := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(d, "repo.git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lockeddir.LockPath(d), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return d
	}
	roots := map[string]string{
		scratchMirrorPrefix: hostpaths.ScratchMirrorRoot(pwd),
		passMirrorPrefix:    hostpaths.MirrorRoot(pwd),
	}
	var orphans, lives []string
	for prefix, root := range roots {
		orphans = append(orphans, mk(root, prefix+"orphan"))
		live := mk(root, prefix+"live")
		lives = append(lives, live)
		f, err := os.Open(lockeddir.LockPath(live))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := flock.TryExclusive(f); err != nil {
			t.Fatal(err)
		}
	}

	sweepOrphanedLockedDirs(pwd, io.Discard)

	for _, orphan := range orphans {
		for _, p := range []string{orphan, lockeddir.LockPath(orphan)} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("orphan %s survives the sweep: stat err = %v", p, err)
			}
		}
	}
	for _, live := range lives {
		for _, p := range []string{live, lockeddir.LockPath(live)} {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("live %s was swept: %v", p, err)
			}
		}
	}
}

func TestMigrateLegacyLogsInCheckout(t *testing.T) {
	seed := func(t *testing.T, dir string) string {
		t.Helper()
		legacy := filepath.Join(dir, "logs")
		if err := os.Mkdir(legacy, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(legacy, "a.log"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return legacy
	}

	t.Run("checkout top moves logs", func(t *testing.T) {
		repo := t.TempDir()
		testutil.GitRun(t, repo, "init")
		legacy := seed(t, repo)
		if err := migrateLegacyLogsInCheckout(repo); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dispatch.HostLogDirFor(repo), "a.log")); err != nil {
			t.Errorf("log not moved: %v", err)
		}
		if _, err := os.Stat(filepath.Join(legacy, "a.log")); !os.IsNotExist(err) {
			t.Errorf("legacy log still present: %v", err)
		}
	})

	t.Run("plain directory leaves logs", func(t *testing.T) {
		dir := t.TempDir()
		legacy := seed(t, dir)
		if err := migrateLegacyLogsInCheckout(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(legacy, "a.log")); err != nil {
			t.Errorf("logs touched: %v", err)
		}
		if _, err := os.Stat(dispatch.HostLogDirFor(dir)); !os.IsNotExist(err) {
			t.Errorf("destination created: %v", err)
		}
	})
}

type closableRunner struct {
	runner.Runner
	closed int
}

func (c *closableRunner) Close() error { c.closed++; return nil }

func TestCloseRunner_ClosesAnIoCloserRunnerAndToleratesOthers(t *testing.T) {
	cr := &closableRunner{}
	closeRunner(cr)
	if cr.closed != 1 {
		t.Errorf("Close calls = %d, want 1", cr.closed)
	}
	closeRunner(struct{ runner.Runner }{}) // no io.Closer: must not panic
}

// `build` realizes the Connector sandbox image as well as the Box image
// (issue #8464): with the Box image present and the sandbox image absent, it
// loads the sandbox archive and exits 0.
func TestMainRun_Build_LoadsAbsentConnectorSandboxImage(t *testing.T) {
	bin, logs := t.TempDir(), t.TempDir()
	configHex := strings.Repeat("c", 64)
	podman := `#!/bin/sh
echo "$*" >>` + filepath.Join(logs, "podman") + `
case "$1 $2" in
"image inspect")
	case "$*" in
	*connector-sandbox*)
		[ -e ` + filepath.Join(logs, "loaded") + ` ] && { echo sha256:abc; exit 0; }
		exit 1;;
	esac;;
esac
[ "$1" = load ] && { cat >/dev/null; touch ` + filepath.Join(logs, "loaded") + `; echo "Loaded image ID: sha256:` + configHex + `"; }
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(podman), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "nix"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMPDIR", t.TempDir()) // the image realize lock lives under os.TempDir
	checkout := mustSeedableCheckout(t)

	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	setRunner(t, "podman", "oci")
	setArtifact(t, "CONNECTOR_SANDBOX_IMAGE_TAG", "spindrift-connector-sandbox:test")
	setArtifact(t, "CONNECTOR_SANDBOX_IMAGE_ARCHIVE", writeSandboxArchive(t, configHex))
	t.Chdir(checkout)

	var stdout, stderr bytes.Buffer
	code := mainRunKnobsAsFlags(t, []string{"build"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", code, stderr.String())
	}
	log, _ := os.ReadFile(filepath.Join(logs, "podman"))
	var loaded bool
	for _, line := range strings.Split(string(log), "\n") {
		loaded = loaded || line == "load"
	}
	if !loaded {
		t.Errorf("podman argv = %q, want a `load` of the sandbox image", log)
	}
}

// writeSandboxArchive writes a minimal docker-archive image whose config
// digest is configHex, enough for the loader to strip its tags.
func writeSandboxArchive(t *testing.T, configHex string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sandbox.tar")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for _, e := range []struct{ name, body string }{
		{configHex + ".json", `{"architecture":"amd64"}`},
		{"manifest.json", `[{"Config":"` + configHex + `.json","RepoTags":["spindrift-connector-sandbox:latest"],"Layers":[]}]`},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// Under --no-build the readiness probe's generation lock outlives it until the
// real runner is built, so a concurrent build cannot reclaim the checked
// snapshot while the Connectors load and the network gates run.
func TestBootstrap_NoBuild_HoldsGenerationLockAcrossGates(t *testing.T) {
	baked := t.TempDir()
	host := filepath.Join(baked, "bin", "connector-host")
	if err := os.MkdirAll(filepath.Dir(host), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(host, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	setMinimalLocalBootstrapEnv(t, filepath.Join(t.TempDir(), "accum.git"))
	setArtifact(t, "CONNECTOR_HOST", baked)
	setArtifact(t, "IMAGE_TAG", "gen-held")
	for key, p := range writeBakedArtifacts(t, baked) {
		setArtifact(t, key, p)
	}
	t.Chdir(mustSeedableCheckout(t))
	pwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bwrap.NixVarSnapshotRoot(pwd), 0o755); err != nil {
		t.Fatal(err)
	}
	lockPath := bwrap.SnapshotLockPath(bwrap.NixVarSnapshotDir(pwd, "gen-held"))

	var lockErr error
	probed := false
	beforeLocalTracker(t, func() {
		probed = true
		lf, err := os.OpenFile(lockPath, os.O_RDWR, 0)
		if err != nil {
			lockErr = err
			return
		}
		defer lf.Close()
		lockErr = syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	})

	lc, err := bootstrap(driverRuntime(t), io.Discard, false, dispatchkind.Work, false)
	if lc != nil && lc.cleanup != nil {
		lc.cleanup()
	}
	if !probed {
		t.Fatalf("tracker never built; bootstrap() = %v", err)
	}
	if !errors.Is(lockErr, syscall.EWOULDBLOCK) {
		t.Errorf("exclusive lock attempt during newGatedContext = %v, want EWOULDBLOCK (probe lock held)", lockErr)
	}
}

// beforeLocalTracker runs hook each time the local backend builds its issue
// tracker, for the test's lifetime.
func beforeLocalTracker(t *testing.T, hook func()) {
	t.Helper()
	ss := backendkit.Strategies()
	for i := range ss {
		if ss[i].Name == "local" && ss[i].NewIssueTracker != nil {
			build := ss[i].NewIssueTracker
			ss[i].NewIssueTracker = func(sh backendkit.Shared, l backendkit.Lookup) (forge.IssueTracker, error) {
				hook()
				return build(sh, l)
			}
		}
	}
	t.Cleanup(backendkit.ReplaceRegistryForTest(ss))
}

// writeBakedArtifacts writes the empty baked-artifact files a bwrap Box's
// readiness check stats under dir and returns their artifact key to path.
func writeBakedArtifacts(t *testing.T, dir string) map[string]string {
	t.Helper()
	artifacts := map[string]string{}
	for key, name := range map[string]string{"SYSCALL_FILTER": "syscall-filter.bpf", "AGENT_FILES": "agent-files", "AGENT_ENV": "agent-env", "PASSWD_FILE": "passwd", "GROUP_FILE": "group"} {
		artifacts[key] = filepath.Join(dir, name)
		if err := os.WriteFile(artifacts[key], nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return artifacts
}
