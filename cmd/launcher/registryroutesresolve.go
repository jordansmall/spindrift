package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/credresolver"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrypathset"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryroutes"
	"spindrift.dev/launcher/internal/registryvocab"
)

// buildRegistryProxyRoutes resolves dispatch.Config's registry-proxy route
// table (issue #3139) from the routes file (ADR 0045). AssignPrefixes runs
// here, not in the parser, so every production table carries a Prefix (issue
// #3142) while the parser stays testable alone. rows is the Strategies to
// resolve over: ecosystem.Registered() in production.
//
// The returned Binding is the file's setting (ADR 0079), "" with no routes
// file. Intercept Binding has no end-to-end path yet, so it always errors here,
// before any Box or manifest exists, rather than falling back to Config.
func buildRegistryProxyRoutes(c config, rows []ecosystem.Strategy) ([]registryproxy.Route, registryvocab.Binding, error) {
	if c.RegistryProxyRoutesFile == "" {
		return nil, "", nil
	}
	routes, binding, err := resolveRegistryRoutesFromFile(c.RegistryProxyRoutesFile, rows)
	if err != nil {
		return nil, "", err
	}
	routes, err = resolveHostRootedUpstreams(c, routes, rows)
	if err != nil {
		return nil, "", err
	}
	if err := refuseUnavailableBinding(binding, routes); err != nil {
		return nil, "", err
	}
	return registryproxy.AssignPrefixes(routes), binding, nil
}

// refuseUnavailableBinding errors for a Binding with no end-to-end path yet.
// Under Intercept the port check runs first so a non-443 route is named rather
// than hidden behind the generic refusal.
func refuseUnavailableBinding(binding registryvocab.Binding, routes []registryproxy.Route) error {
	if binding == registryvocab.BindingIntercept {
		if err := checkInterceptPorts(routes); err != nil {
			return err
		}
	}
	if binding.Available() {
		return nil
	}
	return fmt.Errorf("binding = %q is selected but Intercept Binding is not yet available; remove it or set binding = \"config\" to launch under Config Binding", binding)
}

// checkInterceptPorts rejects any route not on port 443: Intercept Binding
// serves only 443 (ADR 0079). Both the match-host's explicit port and the
// upstream's effective port must be 443; the upstream defaults by scheme, so
// http://host is port 80. The match-host is checked first. The upstream is the
// derived Upstream, else the declared UpstreamOrigin, which is known even when
// derivation failed. A route with neither has no upstream to check, so only
// its match-host port is.
func checkInterceptPorts(routes []registryproxy.Route) error {
	for _, r := range routes {
		port, err := matchHostPort(r.MatchHost)
		if err != nil {
			return fmt.Errorf("route %q: %w", r.MatchHost, err)
		}
		if port != "" && port != "443" {
			return fmt.Errorf("route %q: match-host is on port %s: Intercept Binding serves only registries on port 443", r.MatchHost, port)
		}
		upstream := r.Upstream
		if upstream == "" {
			upstream = r.UpstreamOrigin
		}
		u, err := url.Parse(upstream)
		if err != nil {
			return fmt.Errorf("route %q: parsing upstream %q: %w", r.MatchHost, upstream, err)
		}
		upstreamPort := u.Port()
		if upstreamPort == "" && u.Scheme == "http" {
			upstreamPort = "80"
		}
		if upstreamPort != "" && upstreamPort != "443" {
			return fmt.Errorf("route %q: upstream %q is on port %s: Intercept Binding serves only registries on port 443", r.MatchHost, upstream, upstreamPort)
		}
	}
	return nil
}

// matchHostPort returns host's explicit port, "" when it has none, and an error
// when host is malformed (a bare IPv6 literal, say) rather than portless.
func matchHostPort(host string) (string, error) {
	if !strings.Contains(host, ":") || (strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]")) {
		return "", nil
	}
	_, port, err := net.SplitHostPort(host)
	if err != nil {
		return "", fmt.Errorf("malformed match-host: %w", err)
	}
	return port, nil
}

// resolveHostRootedUpstreams fills Upstream and EnforcedPaths for every route
// (all host-rooted since ADR 0047, issue #3261). Derivation runs even for a
// route declaring its own upstream-origin: that origin replaces the derived
// origin, never the derived subtrees, so what a route enforces never depends
// on whether a checkout was reachable. Every failure fails the launch closed.
func resolveHostRootedUpstreams(c config, routes []registryproxy.Route, rows []ecosystem.Strategy) ([]registryproxy.Route, error) {
	if len(routes) == 0 {
		return routes, nil
	}
	hosts := make([]string, len(routes))
	for i, r := range routes {
		hosts[i] = r.MatchHost
	}

	sets, err := deriveHostRootedPathSets(c, hosts, rows)
	if err != nil {
		return nil, err
	}
	return applyPathSets(routes, sets, rows)
}

// applyPathSets fills each route's Upstream and enforced paths from the
// derived sets.
func applyPathSets(routes []registryproxy.Route, sets []registrypathset.HostPathSet, rows []ecosystem.Strategy) ([]registryproxy.Route, error) {
	byHost := make(map[string]registrypathset.HostPathSet, len(sets))
	for _, s := range sets {
		byHost[s.Host] = s
	}

	resolved := make([]registryproxy.Route, len(routes))
	for i, r := range routes {
		route, err := registrypathset.ApplyToRoute(r, byHost, rows)
		if err != nil {
			return nil, err
		}
		resolved[i] = route
	}
	return resolved, nil
}

// resolvePreSeedUpstreams is resolveHostRootedUpstreams for validate(), which
// runs before the seed pushes pwd's baseBranch into the Accumulation repo. A
// host-mediated forge derives from that same pwd snapshot, since the
// Accumulation repo may not exist yet or may hold the previous launch's copy.
//
// It serves only the Intercept refusal, so it is best-effort: a derivation
// failure, or a route registrypathset.ApplyToRoute rejects, leaves that route
// un-derived rather than discarding its siblings' upstreams.
func resolvePreSeedUpstreams(c config, routes []registryproxy.Route, rows []ecosystem.Strategy) []registryproxy.Route {
	var sets []registrypathset.HostPathSet
	var err error
	if row, _ := backendkit.ByName(c.CodeForge); row.HostMediatedRemote {
		var repoDir string
		if repoDir, err = registryRouteDriftRepoDirFn(); err != nil || repoDir == "" {
			return routes
		}
		// The seed pushes refs/heads/<base>, so a same-named tag must not win.
		sets, err = registrypathset.DeriveFromGitRef(repoDir, "refs/heads/"+c.BaseBranch, rows)
	} else {
		hosts := make([]string, len(routes))
		for i, r := range routes {
			hosts[i] = r.MatchHost
		}
		sets, err = deriveHostRootedPathSets(c, hosts, rows)
	}
	if err != nil {
		return routes
	}
	resolved := make([]registryproxy.Route, len(routes))
	for i, r := range routes {
		resolved[i] = r
		if one, err := applyPathSets([]registryproxy.Route{r}, sets, rows); err == nil {
			resolved[i] = one[0]
		}
	}
	return resolved
}

// deriveHostRootedPathSets keys on c.CodeForge's HostMediatedRemote row rather
// than comparing c.CodeForge against "local", which a future host-mediated
// backend would miss. Such a forge derives from the Accumulation repo's
// baseBranch ref (issue #3310), the one snapshot no in-Box agent can widen, and
// skips checkoutIsTargetRepo, whose contract is remote-based identity.
func deriveHostRootedPathSets(c config, hostRootedHosts []string, rows []ecosystem.Strategy) ([]registrypathset.HostPathSet, error) {
	row, _ := backendkit.ByName(c.CodeForge)
	if row.HostMediatedRemote {
		accumDir := c.hostRepoDir()
		sets, err := registrypathset.DeriveFromGitRef(accumDir, c.BaseBranch, rows)
		if err != nil {
			return nil, fmt.Errorf("registry proxy: host-rooted route(s) %s need the Accumulation repo's %q branch to derive their enforced path-set, and deriving it from %q failed: %w", strings.Join(hostRootedHosts, ", "), c.BaseBranch, accumDir, err)
		}
		return sets, nil
	}

	repoDir, err := registryRouteDriftRepoDirFn()
	if err != nil || repoDir == "" || !checkoutIsTargetRepo(repoDir, c) {
		return nil, fmt.Errorf("registry proxy: host-rooted route(s) %s need a Target-repo checkout to derive their enforced path-set, and none is available here; run inside a checkout of the Target repo", strings.Join(hostRootedHosts, ", "))
	}

	sets, err := registrypathset.Derive(repoDir, rows)
	if err != nil {
		return nil, fmt.Errorf("registry proxy: deriving enforced path-set from %q: %w", repoDir, err)
	}
	return sets, nil
}

// resolveRegistryRoutesFromFile parses routesFile (ADR 0045) and resolves each
// route's credential exactly once: resolving an env-var source unsets it, so a
// second resolve would find nothing. A failure names the route's match-host.
//
// Resolution runs in two file-order passes (issue #3151): pass 1 resolves, and
// so unsets, every route whose credential consumes a process env var
// (credresolver.ResolveUnsetsEnv); pass 2 resolves the rest, exec sources
// included. Every env var the file names is thus gone before any exec helper
// runs, whatever the route order. As a consequence, when an env-sourced and a
// non-env route would both fail, the env failure always surfaces first.
func resolveRegistryRoutesFromFile(routesFile string, rows []ecosystem.Strategy) ([]registryproxy.Route, registryvocab.Binding, error) {
	data, err := os.ReadFile(routesFile)
	if err != nil {
		return nil, "", fmt.Errorf("reading REGISTRY_PROXY_ROUTES_FILE %q: %w", routesFile, err)
	}
	file, err := registryroutes.ParseFile(data, rows)
	if err != nil {
		return nil, "", err
	}

	parsed := file.Routes
	routes := file.ProxyRoutes()

	// resolvePass resolves every route whose credresolver.ResolveUnsetsEnv
	// matches unsetsEnv, skipping the rest.
	resolvePass := func(unsetsEnv bool) error {
		for i, r := range parsed {
			if credresolver.ResolveUnsetsEnv(r.Credential) != unsetsEnv {
				continue
			}
			cred, err := credresolver.New(r.Credential).Resolve()
			if err != nil {
				return fmt.Errorf("resolving credential for route %q: %w", r.MatchHost, err)
			}
			routes[i].Credential = cred
		}
		return nil
	}
	if err := resolvePass(true); err != nil {
		return nil, "", err
	}
	if err := resolvePass(false); err != nil {
		return nil, "", err
	}
	return routes, file.Binding, nil
}
