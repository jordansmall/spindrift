package main

import (
	"errors"
	"fmt"
	"strings"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/registryroutes"
)

// registryRouteDeclaredChecks builds one always-warning advisory row per
// Declared-path route (ADR 0079). Such a route serves an ecosystem with no
// Ecosystem Strategy, so the drift row has nothing to read for its host.
func registryRouteDeclaredChecks(routes []registryroutes.Route) []doctor.Check {
	var checks []doctor.Check
	for _, r := range routes {
		if !r.DeclaredPathSet {
			continue
		}
		name := fmt.Sprintf("registry-route-declared[%s]", r.MatchHost)
		msg := fmt.Sprintf("route %q is a Declared-path route: its declared prefixes (%s) are not checked for drift, since no Ecosystem Strategy reads its ecosystem's config", r.MatchHost, strings.Join(r.Allow, ", "))
		checks = append(checks, doctor.Check{
			Name:   name,
			Tier:   doctor.Advisory,
			Remedy: "review the route's allow prefixes by hand when the registry's layout changes",
			Probe: func() (any, error) {
				return nil, errors.New(msg)
			},
		})
	}
	return checks
}
