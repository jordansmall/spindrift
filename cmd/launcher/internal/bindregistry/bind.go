package bindregistry

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryvocab"
)

// LookPathFunc is ResolveGate's seam for the socat-on-PATH check (issue
// #3141). Tests must stub it: the Nix go-test sandbox has no socat.
type LookPathFunc func(file string) (string, error)

// TCPSpawnFunc starts the TCP Forwarder (issue #3111) on 127.0.0.1:listenPort
// relaying to upstreamHost:upstreamPort and returns its pid. Injected because
// the real one re-execs a binary detached.
type TCPSpawnFunc func(upstreamHost string, upstreamPort int, secret string, listenPort int) (int, error)

// GateDeps are ResolveGate's injected dependencies.
type GateDeps struct {
	Probe        ProbeFunc
	Spawn        SpawnFunc
	SpawnTCP     TCPSpawnFunc
	LookPath     LookPathFunc
	Timeout      time.Duration
	PollInterval time.Duration
}

// PublishFunc receives the env exports a bind mode computed: BindHomes calls it
// before any home config is written, ApplyInTree after every write succeeded.
// It returns false, having printed why, to fail the mode. A nil PublishFunc is
// skipped.
type PublishFunc func([]ecosystem.EnvExport) bool

// gateOutcome classifies how ResolveGate settled (#3141).
type gateOutcome int

const (
	// gateAbsent is an unset REGISTRY_PROXY_MANIFEST: the proxy is off and
	// every gated mode stays silent (issue #3082).
	gateAbsent gateOutcome = iota
	// gateUnusable is a manifest that cannot yield a live Forwarder. Every
	// gated mode warns, then skips its rewrite entirely, never a partial one
	// (#3112).
	gateUnusable
	// gateReady is a confirmed-listening Forwarder at gate.port.
	gateReady
)

// Gate is ResolveGate's result: computed at most once per invocation and shared by
// BindHomes and ApplyInTree, so neither redoes the other's work or double-spawns the
// Forwarder. The zero Gate is the absent one.
type Gate struct {
	outcome  gateOutcome
	manifest registrymanifest.Manifest
	port     int
	// pid is nonzero only when gateReady was reached through a spawn.
	pid int
	// reason explains a gateUnusable outcome, naming the endpoint or the
	// parse error; callers append their own "...skipped" tail.
	reason string
}

// Ready reports whether the Forwarder is confirmed listening.
func (g Gate) Ready() bool { return g.outcome == gateReady }

// Reason explains an unusable gate; empty otherwise.
func (g Gate) Reason() string { return g.reason }

// Intercept reports whether the manifest selected Intercept Binding (ADR 0079).
func (g Gate) Intercept() bool { return g.manifest.Binding == registryvocab.BindingIntercept }

// isMountedSocket confirms a manifest's unix endpoint is actually reachable in
// this Box before ResolveGate probes or spawns against it.
func isMountedSocket(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

// ResolveGate parses REGISTRY_PROXY_MANIFEST (ADR 0045) exactly once
// and ensures the Forwarder it describes is listening, spawning only if probe finds
// none, so an invocation running both gated modes still probes and spawns once.
func ResolveGate(w io.Writer, deps GateDeps) Gate {
	g := resolveGate(deps)

	if g.outcome == gateReady && g.pid != 0 {
		fmt.Fprintln(w, "==> registry proxy Forwarder pid "+strconv.Itoa(g.pid))
	}
	return g
}

func resolveGate(deps GateDeps) Gate {
	probe, lookPath, timeout := deps.Probe, deps.LookPath, deps.Timeout
	manifest, err := registrymanifest.Parse(os.Getenv(registrymanifest.EnvVar))
	if err != nil {
		if errors.Is(err, registrymanifest.ErrAbsent) {
			return Gate{outcome: gateAbsent}
		}
		return Gate{outcome: gateUnusable, reason: "REGISTRY_PROXY_MANIFEST is malformed: " + err.Error()}
	}

	intercept := manifest.Binding == registryvocab.BindingIntercept
	port := ForwarderPort
	if intercept {
		port = InterceptForwarderPort
	}
	endpointName := manifest.Endpoint.String()
	forwarderSocketArg := ""
	effectiveSpawn := deps.Spawn

	switch {
	case manifest.Endpoint.IsUnix():
		socketPath := manifest.Endpoint.SocketPath()
		if !isMountedSocket(socketPath) {
			return Gate{outcome: gateUnusable, manifest: manifest, reason: "registry proxy endpoint " + endpointName + " is not mounted"}
		}
		forwarderSocketArg = socketPath
		// Only the spawn path needs socat; an already-up Forwarder must not be
		// skipped for lacking it.
		if !probe(port) {
			if _, err := lookPath("socat"); err != nil {
				return Gate{outcome: gateUnusable, manifest: manifest, reason: "registry proxy endpoint " + endpointName + " is mounted but socat is not on PATH"}
			}
		}
	case manifest.Endpoint.IsTCP():
		if intercept {
			// The launcher refuses this pairing too: the TLS entry is served on
			// the unix socket only.
			return Gate{outcome: gateUnusable, manifest: manifest, reason: "registry proxy endpoint " + endpointName + " is a TCP endpoint, which Intercept Binding does not support"}
		}
		// The launcher decided the unix socket cannot cross into this Box
		// (issue #3111). SpawnTCP re-execs a binary, so no PATH check: a missing
		// binary surfaces as an EnsureForwarderReady failure. The launcher always
		// mints REGISTRY_PROXY_TCP_SECRET with a TCP endpoint.
		secret := os.Getenv("REGISTRY_PROXY_TCP_SECRET")
		if secret == "" {
			return Gate{outcome: gateUnusable, manifest: manifest, reason: "registry proxy endpoint " + endpointName + " requires REGISTRY_PROXY_TCP_SECRET, which is not set"}
		}
		host := manifest.Endpoint.Host()
		upstreamPort, err := strconv.Atoi(manifest.Endpoint.Port())
		if err != nil {
			return Gate{outcome: gateUnusable, manifest: manifest, reason: "registry proxy endpoint " + endpointName + " has a non-numeric port"}
		}
		effectiveSpawn = func(_ string, listenPort int) (int, error) {
			return deps.SpawnTCP(host, upstreamPort, secret, listenPort)
		}
	default:
		// The zero Endpoint: Parse accepts valid JSON with no "endpoint" field.
		return Gate{outcome: gateUnusable, manifest: manifest, reason: "REGISTRY_PROXY_MANIFEST has no usable endpoint"}
	}

	ready, pid, err := EnsureForwarderReady(forwarderSocketArg, port, probe, effectiveSpawn, timeout, deps.PollInterval)
	if err != nil {
		return Gate{outcome: gateUnusable, manifest: manifest, reason: "registry proxy Forwarder for endpoint " + endpointName + " failed to start: " + err.Error()}
	}
	if !ready {
		return Gate{outcome: gateUnusable, manifest: manifest, reason: "registry proxy Forwarder for endpoint " + endpointName + " did not start listening on 127.0.0.1:" + strconv.Itoa(port) + " within " + timeout.String()}
	}

	return Gate{outcome: gateReady, manifest: manifest, port: port, pid: pid}
}

// resolveHomeConfigPath resolves row's HomeConfig to an on-disk path and creates
// its parent directory, shared by BindHomes and applyRepoAwareHomeConfigs so
// the two writes cannot drift (issue #3201). It returns false, having printed
// why, when both the home var and $HOME are unset: the path would otherwise
// land under the cwd, or at "/.gradle", which MkdirAll creates as root.
func resolveHomeConfigPath(stdout io.Writer, row ecosystem.Strategy, getenv func(string) string) (string, bool) {
	hc := row.HomeConfig
	home := getenv(hc.HomeEnvVar)
	if home == "" {
		home = getenv("HOME")
		if home == "" {
			fmt.Fprintf(stdout, "registry binding: %s and HOME are both unset, cannot resolve a %s home\n", hc.HomeEnvVar, row.Name)
			return "", false
		}
		home = filepath.Join(home, hc.HomeRelativeDefault)
	}
	path := filepath.Join(home, hc.ConfigPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintf(stdout, "registry binding: create %s home directory: %v\n", row.Name, err)
		return "", false
	}
	return path, true
}

// ReadyGate is the ready gate a replay drives BindHomes through without probing
// or spawning a Forwarder (the ecosystemtest kit).
func ReadyGate(manifest registrymanifest.Manifest) Gate {
	return ReadyGateAt(manifest, ForwarderPort)
}

// ReadyGateAt is ReadyGate for a Forwarder on port, so a test can run a real
// one on an ephemeral port instead of contending for the fixed ForwarderPort.
func ReadyGateAt(manifest registrymanifest.Manifest, port int) Gate {
	return Gate{outcome: gateReady, manifest: manifest, port: port}
}

// BindHomes is bindings mode: it computes each Strategy's env exports from
// gate.port, hands them to publish, then writes each HomeConfig Strategy's home
// config. publish runs first, but box discards the exports when a later write
// fails; publish is not called when the gate is closed or the manifest has no
// route prefix. It returns false on a failed publish or write. Everything downstream
// of a ready gate is transport-blind (issue #3141). getenv lets a replay supply
// its own environment.
func BindHomes(stdout io.Writer, rows []ecosystem.Strategy, gate Gate, publish PublishFunc, getenv func(string) string) bool {
	switch gate.outcome {
	case gateAbsent:
		return true
	case gateUnusable:
		fmt.Fprintln(stdout, "==> WARNING: "+gate.reason+" — "+ecosystemFallbackNames(rows)+" will fall back to the public registry")
		return true
	}
	port := gate.port

	// A GOPROXY value, a cargo config.toml and a gradle init script can each
	// name only ONE upstream, so all bind to the first route's prefix (issue
	// #3142). A no-prefix manifest leaves a spawned Forwarder idle and the env
	// file empty, both harmless.
	prefix, ok := firstRoutePrefix(stdout, gate.manifest, rows)
	if !ok {
		return true
	}

	var exports []ecosystem.EnvExport
	var warnings []string
	for _, row := range ecosystem.EnvExportRows(rows) {
		rowExports, rowWarnings := row.EnvExports(port, prefix, getenv, gate.manifest.Routes)
		exports = append(exports, rowExports...)
		warnings = append(warnings, rowWarnings...)
	}

	if publish != nil && !publish(exports) {
		return false
	}

	// An inert render still writes its file (overwriting a stale redirect) but
	// is left out of homeConfigPaths so the summary does not advertise it.
	homeConfigPaths := make(map[string]string)
	for _, row := range ecosystem.HomeConfigRows(rows) {
		path, ok := resolveHomeConfigPath(stdout, row, getenv)
		if !ok {
			return false
		}
		content, bound := row.HomeConfig.Render(port, prefix, gate.manifest.Routes)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			fmt.Fprintf(stdout, "registry binding: write %s home config: %v\n", row.Name, err)
			return false
		}
		if bound {
			homeConfigPaths[row.Name] = path
		}
	}

	// Printed only after every write succeeded, or a later failed write would
	// leave a claimed binding on a run the caller treats as "nothing applied"
	// (issue #2931). The announce line reads the computed export rather than
	// re-deriving the URL, which a host-rooted route makes wrong or absent
	// (issue #3260).
	for _, w := range warnings {
		fmt.Fprintln(stdout, w)
	}
	forwarderLine := "==> registry proxy Forwarder up on 127.0.0.1:" + strconv.Itoa(port)
	if summary := bindingSummaryProse(rows, exports, homeConfigPaths); summary != "" {
		forwarderLine += " — " + summary
	}
	fmt.Fprintln(stdout, forwarderLine)
	for _, row := range rows {
		if !row.AnnounceBindingValue {
			continue
		}
		if value, ok := ecosystem.ExportValue(exports, row.BindingEnvVar); ok {
			fmt.Fprintln(stdout, "==> "+row.Name+" bound to it via "+row.BindingEnvVar+"="+value)
		}
	}

	return true
}

// applyEachRow calls fn for every Strategy, continuing past a per-Strategy error so one Strategy's
// failure never blocks its siblings, and reports whether any Strategy failed.
func applyEachRow(rows []ecosystem.Strategy, fn func(ecosystem.Strategy) error) bool {
	failed := false
	for _, row := range rows {
		if err := fn(row); err != nil {
			failed = true
		}
	}
	return failed
}

// hostRewriteCollision names one upstream host that two or more manifest routes
// claim (issue #3142): ApplyInTreeBinding matches candidates by bare host text, so
// it cannot tell which colliding route's prefix a matched line belongs to.
type hostRewriteCollision struct {
	Host     string
	Prefixes []string
}

// buildIntreeHostRewrites projects every manifest route carrying both an
// upstream host and a prefix into a HostRewrite (issue #3142). When two routes
// share an upstream host (one Artifactory host fronting npm and cargo prefixes),
// every rewrite for that host is dropped, since keeping either rewrites the
// other wrongly.
func buildIntreeHostRewrites(routes []registrymanifest.Route, port int) ([]HostRewrite, []hostRewriteCollision) {
	// Keys fold case to match ApplyInTreeBinding's own duplicate guard (issue
	// #3706); the collision report uses each group's first-seen spelling.
	var keyOrder []string
	byHost := make(map[string][]registrymanifest.Route)
	for _, route := range routes {
		if route.UpstreamHost == "" || route.Prefix == "" {
			continue
		}
		key := FoldHost(route.UpstreamHost)
		if _, seen := byHost[key]; !seen {
			keyOrder = append(keyOrder, key)
		}
		byHost[key] = append(byHost[key], route)
	}

	var rewrites []HostRewrite
	var collisions []hostRewriteCollision
	for _, key := range keyOrder {
		group := byHost[key]
		if len(group) > 1 {
			prefixes := make([]string, len(group))
			for i, route := range group {
				prefixes[i] = route.Prefix
			}
			collisions = append(collisions, hostRewriteCollision{Host: group[0].UpstreamHost, Prefixes: prefixes})
			continue
		}
		route := group[0]
		rewrites = append(rewrites, HostRewrite{
			UpstreamHost: route.UpstreamHost,
			LocalURL:     ecosystem.RouteLocalURL(route.Prefix, port),
		})
	}
	return rewrites, collisions
}

// rewriteHostNames renders every rewrite's UpstreamHost, deduped and
// comma-joined, for the ApplyNoopContent warning (issue #3142).
func rewriteHostNames(rewrites []HostRewrite) string {
	seen := make(map[string]bool, len(rewrites))
	var hosts []string
	for _, rw := range rewrites {
		if seen[rw.UpstreamHost] {
			continue
		}
		seen[rw.UpstreamHost] = true
		hosts = append(hosts, rw.UpstreamHost)
	}
	return strings.Join(hosts, ", ")
}

// dropCollidedRoutes removes every route whose UpstreamHost collided before a Strategy's
// placeholder deriver sees it: buildIntreeHostRewrites already dropped that route's
// rewrite, so nothing in the config points at its LocalURL.
func dropCollidedRoutes(routes []registrymanifest.Route, collisions []hostRewriteCollision) []registrymanifest.Route {
	collidedHosts := make(map[string]bool, len(collisions))
	for _, c := range collisions {
		collidedHosts[FoldHost(c.Host)] = true
	}

	var filtered []registrymanifest.Route
	for _, route := range routes {
		if collidedHosts[FoldHost(route.UpstreamHost)] {
			continue
		}
		filtered = append(filtered, route)
	}
	return filtered
}

// InTreeRoutes is in-tree apply mode's route handling: the host rewrites
// ApplyInTreeBinding takes, the routes left once every colliding upstream host
// is dropped (which the repo-aware home configs render against), and one
// warning per collision, worded as applyInTree prints it after "==> WARNING: ".
func InTreeRoutes(routes []registrymanifest.Route, port int) (rewrites []HostRewrite, kept []registrymanifest.Route, collisionWarnings []string) {
	rewrites, collisions := buildIntreeHostRewrites(routes, port)
	for _, c := range collisions {
		collisionWarnings = append(collisionWarnings, "registry proxy manifest routes "+strings.Join(c.Prefixes, ", ")+" share upstream host "+c.Host+" — host-based in-tree rewriting cannot tell them apart, their in-tree registry rewrite is skipped, those ecosystems fall back to the public registry")
	}
	return rewrites, dropCollidedRoutes(routes, collisions), collisionWarnings
}

// ApplyInTree is in-tree apply mode (issue #2932) followed by the repo-aware home
// configs (issue #3201): it rewrites every tracked in-tree registry config the
// manifest names, then, if that succeeded, re-renders each repo-aware home
// config, adds the inert placeholders for unset env vars a tracked config
// references (issue #7964), and hands all their env exports to publish in one
// call once every write succeeded (publish is not called when the gate is
// closed or there are no exports). It returns false on any failure.
// RevertInTreeBindings reverts it without the manifest or a Forwarder.
func ApplyInTree(stdout io.Writer, workDir string, rows []ecosystem.Strategy, gate Gate, publish PublishFunc) bool {
	if !applyInTree(stdout, workDir, rows, gate) {
		return false
	}
	exports, ok := applyRepoAwareHomeConfigs(stdout, workDir, rows, gate)
	if !ok {
		return false
	}
	placeholders, ok := PlaceholderExports(stdout, workDir, rows, gate)
	if !ok {
		return false
	}
	exports = append(exports, placeholders...)
	return publishExports(exports, publish)
}

// publishExports hands exports to publish, skipping it when there is nothing
// to export or no publisher; it returns false only on a failed publish.
func publishExports(exports []ecosystem.EnvExport, publish PublishFunc) bool {
	return len(exports) == 0 || publish == nil || publish(exports)
}

// PlaceholderExports is the inert placeholders for unset env vars a tracked
// config references (issue #7964), without any in-tree rewrite: Intercept
// Binding leaves config alone but still needs them. The placeholder is inert
// only while the proxy strips the client's Authorization header, so it
// exports under a ready gate only.
func PlaceholderExports(stdout io.Writer, workDir string, rows []ecosystem.Strategy, gate Gate) ([]ecosystem.EnvExport, bool) {
	if gate.outcome != gateReady {
		return nil, true
	}
	return envRefPlaceholderExportsForRows(stdout, workDir, rows)
}

// applyInTree loops over every InTreeBindings(rows) Strategy; cargo binds
// through applyRepoAwareHomeConfigs instead (issue #3201).
func applyInTree(stdout io.Writer, workDir string, rows []ecosystem.Strategy, gate Gate) bool {
	switch gate.outcome {
	case gateAbsent:
		return true
	case gateUnusable:
		fmt.Fprintln(stdout, "==> WARNING: "+gate.reason+" — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry")
		return true
	}

	port := gate.port
	rewrites, _, collisionWarnings := InTreeRoutes(gate.manifest.Routes, port)
	for _, w := range collisionWarnings {
		fmt.Fprintln(stdout, "==> WARNING: "+w)
	}
	if len(rewrites) == 0 {
		// After a collision warning, "carries no route upstream host" would
		// mislead: the manifest carries one, just an unusable one.
		if len(collisionWarnings) == 0 {
			fmt.Fprintln(stdout, "==> WARNING: registry proxy manifest carries no route upstream host — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry")
		}
		return true
	}

	failed := applyEachRow(InTreeBindings(rows), func(row ecosystem.Strategy) error {
		bound, err := BoundInTreeRows(workDir, row)
		if err != nil {
			fmt.Fprintln(stdout, "registry binding: apply in-tree "+row.Name+" config:", err)
			return err
		}
		var firstErr error
		for _, b := range bound {
			outcome, err := ApplyInTreeBinding(workDir, b, rewrites)
			if err != nil {
				fmt.Fprintln(stdout, "registry binding: apply in-tree "+b.InTreeConfigPath+":", err)
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			switch outcome {
			case ApplyMissing:
				fmt.Fprintln(stdout, "==> "+b.Name+" config "+b.InTreeConfigPath+" not found — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry")
			case ApplyNotRegular:
				fmt.Fprintln(stdout, "==> WARNING: "+b.Name+" config "+b.InTreeConfigPath+" exists but is not a regular file — the in-tree registry rewrite is skipped, ecosystems fall back to the public registry")
			case ApplyUntracked:
				fmt.Fprintln(stdout, "==> WARNING: "+b.Name+" config "+b.InTreeConfigPath+" exists but is not tracked by git — skipping the in-tree registry rewrite for it")
			case ApplySkipWorktreeSet:
				fmt.Fprintln(stdout, "==> WARNING: "+b.Name+" config "+b.InTreeConfigPath+" already has the skip-worktree bit set — its content was not re-checked, so if a prior run crashed between tagging the bit and rewriting the content, it may still point at the real upstream while hidden from git status")
			case ApplyNoopContent:
				fmt.Fprintln(stdout, "==> WARNING: "+b.Name+" config "+b.InTreeConfigPath+" no longer references upstream host "+rewriteHostNames(rewrites)+" — the in-tree registry rewrite is skipped, verify the registry proxy manifest's route upstream host is set correctly")
			case ApplyApplied:
				fmt.Fprintln(stdout, "==> in-tree "+row.Name+" config "+row.InTreeConfigPath+" rewritten to point at the local registry proxy Forwarder (127.0.0.1:"+strconv.Itoa(port)+") and hidden from git via skip-worktree")
			}
		}
		return firstErr
	})

	return !failed
}

// exportNames names the export vars for applyRepoAwareHomeConfigs' success line.
func exportNames(exports []ecosystem.EnvExport) string {
	names := make([]string, len(exports))
	for i, e := range exports {
		names[i] = e.Name
	}
	return strings.Join(names, ", ")
}

// joinProse renders names as an English list with an Oxford comma.
func joinProse(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
	}
}

func rowNames(rows []ecosystem.Strategy) []string {
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	return names
}

// ecosystemFallbackNames renders the Name of each Strategy in rows, in Strategies
// order, for a warning that those ecosystems fall back to the public registry.
func ecosystemFallbackNames(rows []ecosystem.Strategy) string {
	return joinProse(rowNames(rows))
}

// firstRoutePrefix returns the manifest's first route prefix. A missing route
// or empty prefix warns that rows fall back to the public registry and returns
// false rather than bind them to a URL that 404s; the caller must not warn
// again.
func firstRoutePrefix(stdout io.Writer, m registrymanifest.Manifest, rows []ecosystem.Strategy) (string, bool) {
	if len(m.Routes) == 0 || m.Routes[0].Prefix == "" {
		fmt.Fprintln(stdout, "==> WARNING: registry proxy manifest carries no route prefix — "+ecosystemFallbackNames(rows)+" will fall back to the public registry")
		return "", false
	}
	return m.Routes[0].Prefix, true
}

// bindingSummaryProse renders the success summary's "<name> bound to it via <where>"
// clauses in Strategies order. A Strategy is named only when exports carries
// its BindingEnvVar or homeConfigPaths its path: a host-rooted route can render
// no export (issues #3259, #3260) and an inert render no home config (issue
// #6338), and naming either would advertise a binding the child lacks.
func bindingSummaryProse(rows []ecosystem.Strategy, exports []ecosystem.EnvExport, homeConfigPaths map[string]string) string {
	var fragments []string
	for _, row := range rows {
		switch {
		case row.BindingEnvVar != "":
			if _, ok := ecosystem.ExportValue(exports, row.BindingEnvVar); !ok {
				continue
			}
			fragments = append(fragments, row.Name+" bound to it via "+row.BindingEnvVar)
		case row.HomeConfig != nil:
			path, ok := homeConfigPaths[row.Name]
			if !ok {
				continue
			}
			fragments = append(fragments, row.Name+" bound to it via "+path)
		}
	}
	return joinProse(fragments)
}

// repoAwareHomeConfigRows filters HomeConfigRows(rows): the renderer
// re-renders the Strategy's own HomeConfig file.
func repoAwareHomeConfigRows(rows []ecosystem.Strategy) []ecosystem.Strategy {
	var out []ecosystem.Strategy
	for _, row := range ecosystem.HomeConfigRows(rows) {
		if row.RepoAwareHomeConfig != nil {
			out = append(out, row)
		}
	}
	return out
}

// applyRepoAwareHomeConfigs is the post-clone half of in-tree apply mode
// (issue #3201): a RepoAwareHomeConfig Strategy (cargo) re-renders its whole
// home config against the repo's own un-rewritten in-tree config, which
// bindings mode cannot read pre-clone. Collided routes are dropped silently;
// applyInTree already warned. It returns the env exports for ApplyInTree to
// publish, since box keeps only the last publish call's exports.
func applyRepoAwareHomeConfigs(stdout io.Writer, workDir string, rows []ecosystem.Strategy, gate Gate) ([]ecosystem.EnvExport, bool) {
	switch gate.outcome {
	case gateAbsent:
		return nil, true
	case gateUnusable:
		fmt.Fprintln(stdout, "==> WARNING: "+gate.reason+" — the repo-aware registry binding is skipped, ecosystems fall back to the public registry")
		return nil, true
	}
	port := gate.port

	repoAwareRows := repoAwareHomeConfigRows(rows)
	if len(repoAwareRows) == 0 {
		return nil, true
	}

	prefix, ok := firstRoutePrefix(stdout, gate.manifest, repoAwareRows)
	if !ok {
		return nil, true
	}

	_, routes, _ := InTreeRoutes(gate.manifest.Routes, port)

	var exports []ecosystem.EnvExport
	failed := false
	for _, row := range repoAwareRows {
		raw, err := os.ReadFile(filepath.Join(workDir, row.InTreeConfigPath))
		var repoConfig string
		switch {
		case err == nil:
			repoConfig = string(raw)
		case os.IsNotExist(err):
			// No in-tree config: no named registry, the common case.
		default:
			fmt.Fprintf(stdout, "registry binding: read %s repo config: %v\n", row.Name, err)
			failed = true
			continue
		}

		content, rowExports, warnings := row.RepoAwareHomeConfig(port, prefix, routes, repoConfig)
		for _, w := range warnings {
			fmt.Fprintln(stdout, w)
		}

		path, ok := resolveHomeConfigPath(stdout, row, os.Getenv)
		if !ok {
			failed = true
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			fmt.Fprintf(stdout, "registry binding: write %s home config: %v\n", row.Name, err)
			failed = true
			continue
		}

		if len(rowExports) > 0 {
			fmt.Fprintln(stdout, "==> "+row.Name+" home config "+path+" re-rendered from the repo's own "+row.InTreeConfigPath+" to bind its named registries to the local registry proxy Forwarder (127.0.0.1:"+strconv.Itoa(port)+"), exporting "+exportNames(rowExports))
		}
		exports = append(exports, rowExports...)
	}

	if failed {
		return nil, false
	}

	return exports, true
}

// PublishPlaceholders is PlaceholderExports handed to publish the way
// ApplyInTree hands its exports over. It returns false on a failure.
func PublishPlaceholders(stdout io.Writer, workDir string, rows []ecosystem.Strategy, gate Gate, publish PublishFunc) bool {
	exports, ok := PlaceholderExports(stdout, workDir, rows, gate)
	return ok && publishExports(exports, publish)
}
