package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrypathset"
	"spindrift.dev/launcher/internal/registryroutes"
	"spindrift.dev/launcher/internal/registryvocab"
)

// registryRouteDeclaredChecksForRoutes derives from the Target repo's source,
// or passes a nil derive when it does not resolve.
func registryRouteDeclaredChecksForRoutes(c config, routes []registryroutes.Route, rows []ecosystem.Strategy) []doctor.Check {
	src, ok := resolveTargetRepoSource(c)
	if !ok {
		return registryRouteDeclaredChecks(routes, nil)
	}
	return registryRouteDeclaredChecks(routes, src.derive(rows))
}

// registryRouteDeclaredChecks builds one always-warning advisory row per
// Declared-path route (ADR 0079). A route on a host no Strategy derives has
// nothing for the drift row to read. A route pinning a Strategy-derived host
// enforces exactly its allow prefixes, so its row lists the derived subtrees
// the pin leaves out. derive may be nil, and a derive error falls back to the
// plain message: the row only ever warns.
func registryRouteDeclaredChecks(routes []registryroutes.Route, derive func() ([]registrypathset.HostPathSet, error)) []doctor.Check {
	var derived func() ([]registrypathset.HostPathSet, error)
	if derive != nil {
		derived = sync.OnceValues(derive)
	}
	var checks []doctor.Check
	for _, r := range routes {
		if !r.DeclaredPathSet {
			continue
		}
		checks = append(checks, doctor.Check{
			Name:   fmt.Sprintf("registry-route-declared[%s]", r.MatchHost),
			Tier:   doctor.Advisory,
			Remedy: "review the route's allow prefixes by hand when the registry's layout changes; add a left-out subtree to allow, or drop path-set so derivation tracks the repo's config",
			Probe: func() (any, error) {
				if derived != nil {
					if sets, err := derived(); err == nil {
						if msg, ok := pinnedDerivedHostMessage(r, sets); ok {
							return nil, errors.New(msg)
						}
					}
				}
				return nil, fmt.Errorf("route %q is a Declared-path route: its declared prefixes (%s) are not checked for drift, since no Ecosystem Strategy reads its ecosystem's config", r.MatchHost, strings.Join(r.Allow, ", "))
			},
		})
	}
	return checks
}

// pinnedDerivedHostMessage reports false when no derived set is on r's host.
func pinnedDerivedHostMessage(r registryroutes.Route, sets []registrypathset.HostPathSet) (string, bool) {
	key := registryvocab.HostKey(r.MatchHost)
	admitted := registryvocab.PathSet(r.Allow)
	var ecosystems, leftOut, partial []string
	seenEco, seenPath := map[string]bool{}, map[string]bool{}
	found := false
	for _, set := range sets {
		if set.Host != key {
			continue
		}
		found = true
		for _, sub := range set.Subtrees {
			if !seenEco[sub.Ecosystem] {
				seenEco[sub.Ecosystem] = true
				ecosystems = append(ecosystems, sub.Ecosystem)
			}
			if admitted.Admits(sub.Path) || seenPath[sub.Path] {
				continue
			}
			seenPath[sub.Path] = true
			// A prefix under the subtree admits part of it: not wholly left out.
			under := registryvocab.PathSet{sub.Path}
			if slices.ContainsFunc(r.Allow, under.Admits) {
				partial = append(partial, sub.Path)
			} else {
				leftOut = append(leftOut, sub.Path)
			}
		}
	}
	if !found {
		return "", false
	}
	slices.Sort(ecosystems)
	msg := fmt.Sprintf("route %q is a Declared-path route pinning a Strategy-derived host (%s): it enforces only its declared prefixes (%s), which are not checked for drift", r.MatchHost, strings.Join(ecosystems, ", "), strings.Join(r.Allow, ", "))
	if len(leftOut) == 0 {
		msg += "; the pin leaves out no derived subtree"
	} else {
		msg += "; the pin leaves out derived subtrees: " + strings.Join(leftOut, ", ")
	}
	if len(partial) > 0 {
		msg += "; it covers only part of derived subtrees: " + strings.Join(partial, ", ")
	}
	return msg, true
}
