package bindregistry

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryvocab"
)

// withGateDefaults fills a zero LookPath, Timeout and PollInterval with a found
// socat and the production timings. A nil SpawnTCP stays nil, so a test not
// expecting the TCP branch panics if it is reached.
func withGateDefaults(deps GateDeps) GateDeps {
	if deps.LookPath == nil {
		deps.LookPath = lookPathFound
	}
	if deps.Timeout == 0 {
		deps.Timeout = ForwarderReadyTimeout
	}
	if deps.PollInterval == 0 {
		deps.PollInterval = ForwarderPollInterval
	}
	return deps
}

// intreeRootRow is an in-tree Strategy whose config sits at the repo root, beside
// the synthetic Strategy's nested one.
var intreeRootRow = ecosystem.Strategy{Name: "stub-root", InTreeConfigPath: ".stub-registries"}

// intreeSecondRow is a second in-tree Strategy, so cross-Strategy tests see more than one
// sibling of the synthetic Strategy.
var intreeSecondRow = ecosystem.Strategy{Name: "stub-second", InTreeConfigPath: "stub-second.conf"}

// intreeUpstreamRoute has prefix "r0", so a rewritten URL carries a "/r0"
// segment (buildIntreeHostRewrites, issue #3142).
var intreeUpstreamRoute = registrymanifest.Route{Prefix: "r0", UpstreamHost: "upstream.example"}

// applyIntree mirrors box's in-process apply step: resolve the gate once, then
// ApplyInTree over it, capturing the published exports.
func applyIntree(dir string, rows []ecosystem.Strategy, deps GateDeps) bindOutcome {
	var out bytes.Buffer
	var res bindOutcome
	gate := ResolveGate(&out, withGateDefaults(deps))
	res.ok = ApplyInTree(&out, dir, rows, gate, func(exports []ecosystem.EnvExport) bool {
		res.published = true
		res.exports = exports
		return true
	})
	res.out = out.String()
	return res
}

// revertIntree mirrors box's in-process revert step: a pure git operation that
// never resolves a gate, reverting under the "box" prefix. It reports ok when
// nothing failed.
func revertIntree(dir string, rows []ecosystem.Strategy) bindOutcome {
	var out bytes.Buffer
	ok := !RevertInTreeBindings(dir, InTreeBindings(rows), "box", &out)
	return bindOutcome{ok: ok, out: out.String()}
}

// applyReady runs in-tree apply over Strategies against a Forwarder already reporting
// ready, so it never spawns.
func applyReady(dir string, rows []ecosystem.Strategy) bindOutcome {
	return applyIntree(dir, rows, GateDeps{Probe: probeReady, Spawn: spawnNoop})
}

// wantRewritten fails unless the file at relPath no longer names the upstream
// host and carries the local Forwarder URL.
func wantRewritten(t *testing.T, dir, relPath, when string) {
	t.Helper()
	got := readFileOrFail(t, filepath.Join(dir, relPath))
	if strings.Contains(got, "upstream.example") {
		t.Errorf("%s still mentions upstream.example %s: %s", relPath, when, got)
	}
	if !strings.Contains(got, "127.0.0.1:"+forwarderPortStr) {
		t.Errorf("%s missing rewritten local Forwarder URL %s: %s", relPath, when, got)
	}
}

// wantOnce fails unless out contains want exactly once.
func wantOnce(t *testing.T, out, want string) {
	t.Helper()
	if got := strings.Count(out, want); got != 1 {
		t.Errorf("out = %q, want it to contain %q exactly once, got %d", out, want, got)
	}
}

// AC5, the all-or-nothing gate (issue #2932): with the Forwarder dead, apply
// must leave the file byte-for-byte unchanged and the skip-worktree bit unset.
func TestApplyInTree_DeadForwarderLeavesFileUntouched(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	mountSocketManifest(t, intreeUpstreamRoute)

	res := applyIntree(dir, rowsWith(), GateDeps{
		Probe:        probeNever,
		Spawn:        spawnNoop,
		Timeout:      20 * time.Millisecond,
		PollInterval: 5 * time.Millisecond,
	})
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s changed, want byte-for-byte unchanged:\ngot:  %q\nwant: %q", rel, got, intreeRegistriesContent)
	}
	if skipWorktreeSet(t, dir, rel) {
		t.Error("skip-worktree bit set, want it unset when the Forwarder never became ready")
	}
}

func TestApplyInTree_ReadyRewritesAndHidesFromGit(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	mountSocketManifest(t, intreeUpstreamRoute)

	spawnCalled := false
	res := applyIntree(dir, rowsWith(), GateDeps{
		Probe: probeReady,
		Spawn: func(string, int) (int, error) { spawnCalled = true; return 0, nil },
	})
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	if spawnCalled {
		t.Error("spawn was called, want it never called when probe already reports ready")
	}

	// Issue #3044: the already-ready short-circuit never spawns, so no PID line.
	if strings.Contains(res.out, "registry proxy Forwarder pid") {
		t.Errorf("out = %q, want no Forwarder pid line when probe already reports ready (nothing was spawned)", res.out)
	}

	wantRewritten(t, dir, rel, "after apply")
	if !skipWorktreeSet(t, dir, rel) {
		t.Error("skip-worktree bit not set, want it set after a successful apply")
	}
}

// Issue #3142's buildIntreeHostRewrites filter: an empty-UpstreamHost route
// beside a real one is skipped, never reaching ApplyInTreeBinding's own
// empty-entry error, and the valid route's rewrite still applies.
func TestApplyInTree_SkipsRouteWithEmptyUpstreamHost(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	mountSocketManifest(t, intreeUpstreamRoute, registrymanifest.Route{Prefix: "r1", UpstreamHost: ""})

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantRewritten(t, dir, rel, "after apply with the valid route")
}

// When every route's UpstreamHost is empty, the result reads as "no route
// upstream host at all".
func TestApplyInTree_AllRoutesEmptyUpstreamHostWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	mountSocketManifest(t, registrymanifest.Route{Prefix: "r0", UpstreamHost: ""})

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s changed, want untouched when every route's upstream host is empty", rel)
	}
	if want := "registry proxy manifest carries no route upstream host"; !strings.Contains(res.out, want) {
		t.Errorf("out = %q, want it to contain %q", res.out, want)
	}
}

// Routes sharing one upstream host warn, and the generic "carries no route
// upstream host" warning must be suppressed: the manifest does carry one, it
// is just unusable for host-based rewriting.
func TestApplyInTree_DuplicateUpstreamHostWarnsAndSuppressesGenericWarning(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	mountSocketManifest(t,
		registrymanifest.Route{Prefix: "r0", UpstreamHost: "upstream.example"},
		registrymanifest.Route{Prefix: "r1", UpstreamHost: "upstream.example"},
	)

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s changed, want untouched when every route's upstream host collides", rel)
	}

	want := "==> WARNING: registry proxy manifest routes r0, r1 share upstream host upstream.example — host-based in-tree rewriting cannot tell them apart, their in-tree registry rewrite is skipped, those ecosystems fall back to the public registry\n"
	if res.out != want {
		t.Errorf("out = %q, want exactly %q (generic no-upstream-host warning must be suppressed)", res.out, want)
	}
}

// Issue #3141: box's in-process apply takes the transport from the manifest alone, so an unset
// manifest silently no-ops apply mode.
func TestApplyInTree_ManifestAbsentIsNoOp(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	clearManifestEnv(t)

	res := applyIntree(dir, rowsWith(), GateDeps{
		Probe: func(int) bool {
			t.Fatal("probe should not be called when REGISTRY_PROXY_MANIFEST is absent")
			return false
		},
		Spawn: func(string, int) (int, error) {
			t.Fatal("spawn should not be called when REGISTRY_PROXY_MANIFEST is absent")
			return 0, nil
		},
	})
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s changed, want untouched when REGISTRY_PROXY_MANIFEST is absent", rel)
	}
	if res.out != "" {
		t.Errorf("out = %q, want empty when REGISTRY_PROXY_MANIFEST is absent (the one deliberate silence, per issue #3082)", res.out)
	}
}

// A present manifest means the registry proxy is genuinely configured, so a
// missing route upstream host warns rather than silently no-ops.
func TestApplyInTree_EmptyUpstreamHostWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	mountSocketManifest(t) // no routes at all

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s changed, want untouched when the manifest carries no route upstream host", rel)
	}
	if want := "registry proxy manifest carries no route upstream host"; !strings.Contains(res.out, want) {
		t.Errorf("out = %q, want it to contain %q (a present manifest means the proxy is genuinely configured, so a missing upstream host must warn)", res.out, want)
	}
}

// Issue #2932: the intree-apply path must print a socat-specific warning
// naming the endpoint rather than EnsureForwarderReady's generic "failed to
// start" one.
func TestApplyInTree_SocatMissingWarnsAndSkipsRewrite(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	socketPath := mountSocketManifest(t, intreeUpstreamRoute)

	probeCalled := false
	spawnCalled := false
	res := applyIntree(dir, rowsWith(), GateDeps{
		Probe:    func(int) bool { probeCalled = true; return false },
		Spawn:    func(string, int) (int, error) { spawnCalled = true; return 0, nil },
		LookPath: lookPathMissing,
	})
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy endpoint unix://" + socketPath + " is mounted but socat is not on PATH — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry\n" +
		"==> WARNING: registry proxy endpoint unix://" + socketPath + " is mounted but socat is not on PATH — the repo-aware registry binding is skipped, ecosystems fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}
	if !probeCalled {
		t.Error("probe was never called, want it called to check whether a Forwarder is already listening before gating on socat")
	}
	if spawnCalled {
		t.Error("spawn was called, want it never called when socat is missing from PATH")
	}

	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s changed, want byte-for-byte unchanged when socat is missing from PATH:\ngot:  %q\nwant: %q", rel, got, intreeRegistriesContent)
	}
	if skipWorktreeSet(t, dir, rel) {
		t.Error("skip-worktree bit set, want it unset when socat is missing from PATH")
	}
}

// Issue #3111's TCP-fallback transport in apply mode: apply must spawn via
// SpawnTCP, never the injected socket-shaped spawn.
func TestApplyInTree_TCPTransportRewritesFile(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "s3cr3t")
	setTCPManifestEnv(t, "registry.example", "9443", intreeUpstreamRoute)

	var gotHost, gotSecret string
	var gotUpstreamPort, gotListenPort int
	spawnTCP := func(upstreamHost string, upstreamPort int, secret string, listenPort int) (int, error) {
		gotHost, gotUpstreamPort, gotSecret, gotListenPort = upstreamHost, upstreamPort, secret, listenPort
		return 0, nil
	}

	// Not ready once, then ready: forces one spawn, then the apply proceeds.
	probeCalls := 0
	probe := func(int) bool {
		probeCalls++
		return probeCalls > 1
	}

	res := applyIntree(dir, rowsWith(), GateDeps{
		Probe: probe,
		Spawn: func(string, int) (int, error) {
			t.Fatal("the injected socket-shaped spawn must not be called on the TCP transport branch")
			return 0, nil
		},
		SpawnTCP: spawnTCP,
	})
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	if gotHost != "registry.example" || gotUpstreamPort != 9443 || gotSecret != "s3cr3t" || gotListenPort != ForwarderPort {
		t.Errorf("SpawnTCP called with (%q, %d, %q, %d), want (%q, %d, %q, %d)",
			gotHost, gotUpstreamPort, gotSecret, gotListenPort, "registry.example", 9443, "s3cr3t", ForwarderPort)
	}

	wantRewritten(t, dir, rel, "after apply")
	if !skipWorktreeSet(t, dir, rel) {
		t.Error("skip-worktree bit not set, want it set after a successful apply")
	}
}

// The apply counterpart of the missing-secret bindings test.
func TestApplyInTree_TCPTransportMissingSecretWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "")
	setTCPManifestEnv(t, "registry.example", "9443", intreeUpstreamRoute)

	res := applyIntree(dir, rowsWith(), GateDeps{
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
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantWarning := "==> WARNING: registry proxy endpoint tcp://registry.example:9443 requires REGISTRY_PROXY_TCP_SECRET, which is not set — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry\n" +
		"==> WARNING: registry proxy endpoint tcp://registry.example:9443 requires REGISTRY_PROXY_TCP_SECRET, which is not set — the repo-aware registry binding is skipped, ecosystems fall back to the public registry\n"
	if res.out != wantWarning {
		t.Errorf("out = %q, want %q", res.out, wantWarning)
	}

	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s changed, want untouched when REGISTRY_PROXY_TCP_SECRET is unset", rel)
	}
}

// Revert runs with no manifest set: it is a pure git operation that never
// consults REGISTRY_PROXY_MANIFEST or a gate.
func TestRevertInTreeBindings_RestoresAppliedFile(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	clearManifestEnv(t)

	outcome, err := ApplyInTreeBinding(dir, synthetic.Strategy, []HostRewrite{{UpstreamHost: "upstream.example", LocalURL: "http://127.0.0.1:" + forwarderPortStr}})
	if err != nil || outcome != ApplyApplied {
		t.Fatalf("ApplyInTreeBinding (setup) = (%v, %v), want (%v, nil)", outcome, err, ApplyApplied)
	}

	res := revertIntree(dir, rowsWith())
	if !res.ok {
		t.Fatalf("RevertInTreeBindings failed (out=%q)", res.out)
	}

	if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
		t.Errorf("%s = %q, want restored to %q", rel, got, intreeRegistriesContent)
	}
	if skipWorktreeSet(t, dir, rel) {
		t.Error("skip-worktree bit still set, want it cleared after revert")
	}
}

// The multi-Strategy happy path; the other happy-path tests exercise the
// synthetic Strategy only. A tracked repo-aware Strategy's config sits beside
// three in-tree Strategies and no pass may touch it: a repo-aware Strategy is
// not in InTreeBindings at all (issue #3201).
func TestApplyInTree_AndRevertAcrossRows(t *testing.T) {
	hermeticHome(t)
	dir := newEmptyTestRepo(t)
	rows := rowsWith(intreeRootRow, intreeSecondRow, intreeRepoAwareRow)
	repoAwareRel := intreeRepoAwareRow.InTreeConfigPath
	writeConfig(t, dir, repoAwareRel, intreeRegistriesContent, true)
	relPaths := []string{synthetic.Strategy.InTreeConfigPath, intreeRootRow.InTreeConfigPath, intreeSecondRow.InTreeConfigPath}
	for _, rel := range relPaths {
		writeConfig(t, dir, rel, intreeRegistriesContent, true)
	}
	mountSocketManifest(t, intreeUpstreamRoute)

	assertRepoAwareUntouched := func() {
		t.Helper()
		if got := readFileOrFail(t, filepath.Join(dir, repoAwareRel)); got != intreeRegistriesContent {
			t.Errorf("%s = %q, want byte-for-byte unchanged (a repo-aware row binds via its home config, not the in-tree rewrite)", repoAwareRel, got)
		}
		if skipWorktreeSet(t, dir, repoAwareRel) {
			t.Errorf("%s skip-worktree bit set, want it never tagged", repoAwareRel)
		}
	}
	assertApplied := func(when string) {
		t.Helper()
		for _, rel := range relPaths {
			wantRewritten(t, dir, rel, when)
			if !skipWorktreeSet(t, dir, rel) {
				t.Errorf("%s skip-worktree bit not set %s", rel, when)
			}
		}
		assertRepoAwareUntouched()
	}

	res := applyReady(dir, rows)
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	assertApplied("after apply")

	res = revertIntree(dir, rows)
	if !res.ok {
		t.Fatalf("RevertInTreeBindings failed (out=%q)", res.out)
	}
	for _, rel := range relPaths {
		if got := readFileOrFail(t, filepath.Join(dir, rel)); got != intreeRegistriesContent {
			t.Errorf("%s = %q after revert, want restored to %q", rel, got, intreeRegistriesContent)
		}
		if skipWorktreeSet(t, dir, rel) {
			t.Errorf("%s skip-worktree bit still set after revert", rel)
		}
	}
	assertRepoAwareUntouched()

	// Re-apply (AC4): the revert/re-apply around branch recovery must rewrite
	// and re-tag every Strategy.
	res = applyReady(dir, rows)
	if !res.ok {
		t.Fatalf("re-apply: ApplyInTree = false, want true (out=%q)", res.out)
	}
	assertApplied("after re-apply")
}

// Regression: the apply loop once returned on the first Strategy error. A
// failing Strategy (the unmerged first one) must not stop the loop, and the
// overall apply must still report failure.
func TestApplyInTree_PartialFailureDoesNotBlockSiblingRows(t *testing.T) {
	siblings := []ecosystem.Strategy{intreeRootRow, intreeSecondRow}
	dir := newEmptyTestRepo(t)
	for _, row := range siblings {
		writeConfig(t, dir, row.InTreeConfigPath, intreeRegistriesContent, true)
	}
	failingRel := synthetic.Strategy.InTreeConfigPath
	makeUnmerged(t, dir, failingRel)
	mountSocketManifest(t, intreeUpstreamRoute)

	res := applyReady(dir, rowsWith(siblings...))
	if res.ok {
		t.Fatalf("ApplyInTree = true, want false when one row genuinely fails (out=%q)", res.out)
	}

	if got := readFileOrFail(t, filepath.Join(dir, failingRel)); !strings.Contains(got, "upstream.example") {
		t.Errorf("%s rewritten despite the failing skip-worktree call: %s", failingRel, got)
	}
	if skipWorktreeSet(t, dir, failingRel) {
		t.Errorf("%s skip-worktree bit set, want it unset since the row genuinely failed", failingRel)
	}

	for _, row := range siblings {
		rel := row.InTreeConfigPath
		wantRewritten(t, dir, rel, "despite the first row failing")
		if !skipWorktreeSet(t, dir, rel) {
			t.Errorf("%s skip-worktree bit not set, want the first row's failure not to block its siblings", rel)
		}
	}
}

// Issue #3082: ApplyMissing must read differently from ApplyNoopContent; the
// two point an operator at different fixes (registry pinned outside the repo
// vs. wrong upstream host).
func TestApplyInTree_MissingConfigWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	mountSocketManifest(t, intreeUpstreamRoute)

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantOnce(t, res.out, "==> synthetic config .synthetic/registries not found — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry")
}

// Issue #2933's `[ -f ]` parity guard gets an operator-facing message (#3082).
func TestApplyInTree_NotRegularConfigWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, synthetic.Strategy.InTreeConfigPath), 0o755); err != nil {
		t.Fatalf("mkdir the config path as a directory: %v", err)
	}
	mountSocketManifest(t, intreeUpstreamRoute)

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantOnce(t, res.out, "==> WARNING: synthetic config .synthetic/registries exists but is not a regular file — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry")
}

// The ApplyUntracked warning survives the bool-to-ApplyOutcome change (#3082)
// unchanged.
func TestApplyInTree_UntrackedConfigWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	writeConfig(t, dir, synthetic.Strategy.InTreeConfigPath, intreeRegistriesContent, false)
	mountSocketManifest(t, intreeUpstreamRoute)

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantOnce(t, res.out, "==> WARNING: synthetic config .synthetic/registries exists but is not tracked by git — skipping the in-tree registry rewrite for it")
}

// Issue #2932's crash window: the bit can be tagged before content is
// rewritten, so "bit set" never proves convergence, and the warning must read
// differently from ApplyNoopContent's "nothing to do".
func TestApplyInTree_SkipWorktreeAlreadySetWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	rel := synthetic.Strategy.InTreeConfigPath
	writeConfig(t, dir, rel, intreeRegistriesContent, true)
	runGit(t, dir, "update-index", "--skip-worktree", "--", rel)
	mountSocketManifest(t, intreeUpstreamRoute)

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantOnce(t, res.out, "==> WARNING: synthetic config .synthetic/registries already has the skip-worktree bit set — its content was not re-checked, so if a prior run crashed between tagging the bit and rewriting the content, it may still point at the real upstream while hidden from git status")
}

// ApplyNoopContent points at a different fix than ApplyMissing: the manifest's
// route upstream host is wrong.
func TestApplyInTree_NoopContentWarns(t *testing.T) {
	dir := newEmptyTestRepo(t)
	writeConfig(t, dir, synthetic.Strategy.InTreeConfigPath, "main = https://other.example/\n", true)
	mountSocketManifest(t, intreeUpstreamRoute)

	res := applyReady(dir, rowsWith())
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}
	wantOnce(t, res.out, "==> WARNING: synthetic config .synthetic/registries no longer references upstream host upstream.example — the in-tree registry rewrite is skipped, verify the registry proxy manifest's route upstream host is set correctly")
}

// repoAwareSetup builds a repo (repoConfig tracked at the repo-aware
// Strategy's in-tree path unless empty), a ready manifest naming routes, and a
// home directory, returning the repo and the home.
func repoAwareSetup(t *testing.T, repoConfig string, routes ...registrymanifest.Route) (dir, home string) {
	t.Helper()
	dir = newEmptyTestRepo(t)
	if repoConfig != "" {
		writeConfig(t, dir, intreeRepoAwareRow.InTreeConfigPath, repoConfig, true)
	}
	mountSocketManifest(t, routes...)
	home = t.TempDir()
	t.Setenv(intreeRepoAwareRow.HomeConfig.HomeEnvVar, home)
	return dir, home
}

// applyRepoAware runs in-tree apply over the repo-aware Strategy alone against a
// Forwarder already reporting ready.
func applyRepoAware(dir string) bindOutcome {
	return applyReady(dir, []ecosystem.Strategy{intreeRepoAwareRow})
}

// The end-to-end proof apply reaches a Strategy's RepoAwareHomeConfig: the
// home config must match that renderer's own output for the same inputs.
func TestApplyInTree_WritesRepoAwareHomeConfig(t *testing.T) {
	dir, home := repoAwareSetup(t, intreeRegistriesContent, intreeUpstreamRoute)

	res := applyRepoAware(dir)
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	got := readFileOrFail(t, filepath.Join(home, intreeRepoAwareRow.HomeConfig.ConfigPath))
	want, _, _ := renderRepoAware(ForwarderPort, "r0", []registrymanifest.Route{intreeUpstreamRoute}, intreeRegistriesContent)
	if got != want {
		t.Errorf("home config = %q, want %q", got, want)
	}

	// A repo-aware Strategy binds through its home config, so the tracked
	// repo file stays untouched.
	if repoConfig := readFileOrFail(t, filepath.Join(dir, intreeRepoAwareRow.InTreeConfigPath)); repoConfig != intreeRegistriesContent {
		t.Errorf("%s = %q, want byte-for-byte unchanged", intreeRepoAwareRow.InTreeConfigPath, repoConfig)
	}
}

func readFileOrFail(t *testing.T, path string) string {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

// The other half of the same apply: the Strategy's exports reach publish.
func TestApplyInTree_PublishesRepoAwareExports(t *testing.T) {
	dir, _ := repoAwareSetup(t, intreeRegistriesContent, intreeUpstreamRoute)

	res := applyRepoAware(dir)
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	want := []ecosystem.EnvExport{{Name: "STUB_REPO_AWARE_R0_TOKEN", Value: "placeholder"}}
	if !res.published || !slices.Equal(res.exports, want) {
		t.Errorf("published = %v, exports = %v, want exports %v", res.published, res.exports, want)
	}
}

// The common case: a repo with no tracked config for the Strategy still gets its home
// config rendered from empty content, and exports nothing.
func TestApplyInTree_NoRepoConfigWritesBaseConfigAndExportsNothing(t *testing.T) {
	dir, home := repoAwareSetup(t, "", intreeUpstreamRoute)

	res := applyRepoAware(dir)
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	got := readFileOrFail(t, filepath.Join(home, intreeRepoAwareRow.HomeConfig.ConfigPath))
	want, _, _ := renderRepoAware(ForwarderPort, "r0", []registrymanifest.Route{intreeUpstreamRoute}, "")
	if got != want {
		t.Errorf("home config = %q, want the empty-content render %q", got, want)
	}
	if len(res.exports) != 0 {
		t.Errorf("published exports = %v, want none (no repo config)", res.exports)
	}
}

// Every route in the manifest reaches the renderer, and each route's exports
// reach publish.
func TestApplyInTree_PassesEveryRouteToRepoAwareRenderer(t *testing.T) {
	route1 := registrymanifest.Route{Prefix: "r1", UpstreamHost: "other.example"}
	dir, home := repoAwareSetup(t, intreeRegistriesContent, intreeUpstreamRoute, route1)

	res := applyRepoAware(dir)
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	got := readFileOrFail(t, filepath.Join(home, intreeRepoAwareRow.HomeConfig.ConfigPath))
	want, _, _ := renderRepoAware(ForwarderPort, "r0", []registrymanifest.Route{intreeUpstreamRoute, route1}, intreeRegistriesContent)
	if got != want {
		t.Errorf("home config = %q, want %q", got, want)
	}

	for _, name := range []string{"STUB_REPO_AWARE_R0_TOKEN", "STUB_REPO_AWARE_R1_TOKEN"} {
		if v, ok := exportValue(res, name); !ok || v != "placeholder" {
			t.Errorf("published exports = %v, want %s=placeholder", res.exports, name)
		}
	}
}

// Without this end-to-end assertion, the repo-aware warning print loop in
// ApplyInTree could be deleted and nothing would fail.
func TestApplyInTree_PrintsRepoAwareWarningsToStdout(t *testing.T) {
	dir, _ := repoAwareSetup(t, intreeRegistriesContent, intreeUpstreamRoute)

	res := applyRepoAware(dir)
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	want := "==> WARNING: stub-repo-aware read its repo config for prefix r0"
	if !strings.Contains(res.out, want) {
		t.Errorf("out = %q, want it to contain %q", res.out, want)
	}
}

// multiBlockRoute carries a declaration block for each Strategy below plus one
// no Strategy knows. Every assertion using it is exact, so the unknown block
// must change neither the outcome nor a rendered byte.
func multiBlockRoute() registrymanifest.Route {
	return registrymanifest.Route{
		Prefix:       "r0",
		UpstreamHost: "upstream.example",
		Ecosystems: registryvocab.RouteEcosystems{
			"synthetic":       registryvocab.RouteDeclaration{"mirror-path": "/artifactory/synthetic-remote"},
			"stub-env":        registryvocab.RouteDeclaration{registryvocab.RouteDeclarationPathKey: "/artifactory/env-remote"},
			"stub-home":       registryvocab.RouteDeclaration{registryvocab.RouteDeclarationPathKey: "/artifactory/home-remote"},
			"stub-repo-aware": registryvocab.RouteDeclaration{registryvocab.RouteDeclarationPathKey: "/artifactory/repo-aware-remote"},
			"stub-unknown":    registryvocab.RouteDeclaration{registryvocab.RouteDeclarationPathKey: "/artifactory/unknown-remote"},
		},
	}
}

// pathEnvRow exports a var valued at the route's local URL plus the path its own
// block declares.
var pathEnvRow = ecosystem.Strategy{
	Name: "stub-env",
	EnvExports: func(port int, prefix string, _ func(string) string, routes []registrymanifest.Route) ([]ecosystem.EnvExport, []string) {
		return []ecosystem.EnvExport{{Name: "STUB_ENV_REGISTRY", Value: ecosystem.RouteLocalURL(prefix, port) + routes[0].Ecosystems.Path("stub-env")}}, nil
	},
}

// pathHomeRow renders a home config naming the path its own block declares.
var pathHomeRow = ecosystem.Strategy{
	Name: "stub-home",
	HomeConfig: &ecosystem.HomeConfig{
		HomeEnvVar:          "STUB_HOME_HOME",
		HomeRelativeDefault: ".stub-home",
		ConfigPath:          "stub.conf",
		Render: func(port int, prefix string, routes []registrymanifest.Route) (string, bool) {
			return "url = " + ecosystem.RouteLocalURL(prefix, port) + routes[0].Ecosystems.Path("stub-home") + "/\n", true
		},
	},
}

// The pre-clone half: each renderer binds to its own block's declared path. A
// shared source would give both the same path, or one of them none.
func TestBindHomes_OneRouteBindsEachRowFromItsOwnBlock(t *testing.T) {
	syntheticHome(t)
	stubHome := t.TempDir()
	t.Setenv(pathHomeRow.HomeConfig.HomeEnvVar, stubHome)

	res := bindReady(t, rowsWith(pathEnvRow, pathHomeRow), multiBlockRoute())
	if !res.ok {
		t.Fatalf("BindHomes = false, want true (out=%q)", res.out)
	}

	wantEnv := []ecosystem.EnvExport{
		syntheticExport("r0"),
		{Name: "STUB_ENV_REGISTRY", Value: ecosystem.RouteLocalURL("r0", ForwarderPort) + "/artifactory/env-remote"},
	}
	if !slices.Equal(res.exports, wantEnv) {
		t.Errorf("published exports = %v, want %v", res.exports, wantEnv)
	}

	gotHome := readFileOrFail(t, filepath.Join(stubHome, pathHomeRow.HomeConfig.ConfigPath))
	wantHome := "url = " + ecosystem.RouteLocalURL("r0", ForwarderPort) + "/artifactory/home-remote/\n"
	if gotHome != wantHome {
		t.Errorf("stub home config = %q, want %q", gotHome, wantHome)
	}
}

// The repo-aware half over the same route: the renderer reads its own block
// among the others.
func TestApplyInTree_RepoAwareRowReadsItsOwnBlock(t *testing.T) {
	dir, home := repoAwareSetup(t, intreeRegistriesContent, multiBlockRoute())

	res := applyRepoAware(dir)
	if !res.ok {
		t.Fatalf("ApplyInTree = false, want true (out=%q)", res.out)
	}

	got := readFileOrFail(t, filepath.Join(home, intreeRepoAwareRow.HomeConfig.ConfigPath))
	want := "port=" + forwarderPortStr + " prefix=r0 repo=" + strconv.Quote(intreeRegistriesContent) + "\n" +
		"route=r0 path=/artifactory/repo-aware-remote\n"
	if got != want {
		t.Errorf("home config = %q, want %q", got, want)
	}
}

// A missing config means "this repo declares nothing", but an unreadable one
// must fail the run. The unreadable file is a directory, so os.ReadFile
// returns EISDIR without depending on a non-root user, which a Box does not
// guarantee.
func TestApplyInTree_UnreadableRepoConfigFails(t *testing.T) {
	dir, _ := repoAwareSetup(t, "", intreeUpstreamRoute)
	if err := os.MkdirAll(filepath.Join(dir, intreeRepoAwareRow.InTreeConfigPath), 0o755); err != nil {
		t.Fatal(err)
	}

	res := applyRepoAware(dir)
	if res.ok {
		t.Fatalf("ApplyInTree = true, want false when a repo config is unreadable (out=%q)", res.out)
	}

	if want := "registry binding: read stub-repo-aware repo config:"; !strings.Contains(res.out, want) {
		t.Errorf("out = %q, want it to contain %q", res.out, want)
	}
	if res.published {
		t.Errorf("published exports %v, want publish never called on a failed run", res.exports)
	}
}
