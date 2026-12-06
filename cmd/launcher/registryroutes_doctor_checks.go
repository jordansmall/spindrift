package main

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"spindrift.dev/launcher/internal/credresolver"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryroutes"
	"spindrift.dev/launcher/internal/registryvocab"
)

// loadRegistryRoutesFile reads and parses file so doctorCheckSets and
// registryProxyRoutesCheck word a read failure the same way. A
// registryroutes.ParseFile failure passes through unwrapped: its own
// "registryroutes: ..." message already names what is wrong.
func loadRegistryRoutesFile(file string, rows []ecosystem.Strategy) (registryroutes.File, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return registryroutes.File{}, fmt.Errorf("reading REGISTRY_PROXY_ROUTES_FILE %q: %w", file, err)
	}
	return registryroutes.ParseFile(data, rows)
}

// routeChecksFor takes an already-parsed route slice so a test can pass a route
// carrying an invalid upstream-origin, which registryroutes.Parse rejects and
// so no real routes file can produce.
func routeChecksFor(routes []registryroutes.Route) []doctor.Check {
	checks := make([]doctor.Check, 0, len(routes)*2)
	for _, route := range routes {
		checks = append(checks, routeCredentialCheck(route), routeUpstreamCheck(route))
	}
	return checks
}

// routeCredentialCheck reports whether route's credential resolves. It is the
// only credential peek in the doctor report: doctorCheckSets passes
// registryProxyRoutesCheck(c, false) whenever a routes file is configured.
func routeCredentialCheck(route registryroutes.Route) doctor.Check {
	return doctor.Check{
		Name:   fmt.Sprintf("registry-route-credential[%s]", route.MatchHost),
		Tier:   doctor.Required,
		Remedy: fmt.Sprintf("fix the credential source for route %q in the routes file (ADR 0045)", route.MatchHost),
		Probe: func() (any, error) {
			// Peek, never Resolve: the env adapter's Resolve unsets its source
			// var on success, and that must happen exactly once, at
			// resolveRegistryRoutesFromFile's later real resolution.
			if _, err := credresolver.New(route.Credential).Peek(); err != nil {
				return nil, fmt.Errorf("route %q: credential: %w", route.MatchHost, err)
			}
			if route.Credential.NamesNoSource() {
				return "unauthenticated pass-through (no credential key)", nil
			}
			return "resolves", nil
		},
	}
}

// routeUpstreamCheck validates a declared upstream-origin with
// registryroutes.ValidateUpstreamOrigin, the validator Parse runs, so this row
// cannot drift from what Parse accepts. An empty origin is not an error: the
// route derives one from the Target repo's committed config (ADR 0047, issue #3261).
func routeUpstreamCheck(route registryroutes.Route) doctor.Check {
	return doctor.Check{
		Name:   fmt.Sprintf("registry-route-origin[%s]", route.MatchHost),
		Tier:   doctor.Required,
		Remedy: fmt.Sprintf("set route %q's upstream-origin to a bare http(s) origin -- scheme://host[:port], no path and no userinfo -- or omit it and let the Target repo's committed config supply one (ADR 0047)", route.MatchHost),
		Probe: func() (any, error) {
			if route.UpstreamOrigin == "" {
				return "derived from the Target repo's committed config", nil
			}
			if err := registryroutes.ValidateUpstreamOrigin(route.UpstreamOrigin); err != nil {
				return nil, fmt.Errorf("route %q: %w", route.MatchHost, err)
			}
			return route.UpstreamOrigin, nil
		},
	}
}

// registryRouteRuntimeChecks builds one report-only row per route listing each
// derived ecosystem's runtime and whether Runtime trust has a row for it. The
// rows are Advisory: the registry-proxy-routes row already blocks an
// unsupported runtime under Intercept through checkBinding. A route's
// ecosystems exist only after derivation, which may touch a checkout, so derive
// runs lazily and once across these rows; the registry-proxy-routes row
// derives separately. Under Config Binding an unsupported runtime is only
// reported. A row reports degraded (doctor.ErrDegraded) when that route's
// derivation failed.
func registryRouteRuntimeChecks(binding registryvocab.Binding, routes []registryroutes.Route, derive func() ([]registryproxy.Route, map[string]error), rows []ecosystem.Strategy) []doctor.Check {
	var once sync.Once
	var derived []registryproxy.Route
	var deriveErrs map[string]error
	derivedRoute := func(host string) (registryproxy.Route, error) {
		once.Do(func() { derived, deriveErrs = derive() })
		for _, r := range derived {
			if r.MatchHost == host {
				return r, deriveErrs[host]
			}
		}
		return registryproxy.Route{MatchHost: host}, deriveErrs[host]
	}
	checks := make([]doctor.Check, 0, len(routes))
	for _, route := range routes {
		host := route.MatchHost
		checks = append(checks, doctor.Check{
			Name:   registryRouteRuntimeCheckName(host),
			Tier:   doctor.Advisory,
			Remedy: fmt.Sprintf("route %q has an ecosystem whose runtime has no Runtime trust table row, so Intercept Binding cannot serve it; use binding = \"config\" or drop that ecosystem from the route", host),
			Probe: func() (any, error) {
				dr, deriveErr := derivedRoute(host)
				ers := routeEcosystemRuntimes(dr, rows)
				// A failed derivation leaves ers empty, which must not read as
				// the exemption a Declared-path route legitimately gets. That
				// route never derives ecosystems, so even a per-route rejection
				// stays exempt here (launch reports the rejection itself).
				if deriveErr != nil && !route.DeclaredPathSet {
					return nil, fmt.Errorf("%w: %w", deriveErr, doctor.ErrDegraded)
				}
				if len(ers) == 0 {
					return "no derived ecosystem, exempt from Runtime trust", nil
				}
				parts := make([]string, len(ers))
				refused := false
				for i, er := range ers {
					state := "supported"
					if !er.Supported {
						state = "unsupported"
						refused = true
					}
					runtime := er.Runtime
					if runtime == "" {
						runtime = "no Strategy"
					}
					parts[i] = fmt.Sprintf("%s: %s (%s)", er.Ecosystem, runtime, state)
				}
				out := strings.Join(parts, ", ")
				if refused && binding == registryvocab.BindingIntercept {
					return nil, fmt.Errorf("route %q: %s", host, out)
				}
				return out, nil
			},
		})
	}
	return checks
}

func registryRouteRuntimeCheckName(host string) string {
	return fmt.Sprintf("registry-route-runtime[%s]", host)
}
