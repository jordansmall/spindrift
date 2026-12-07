package main

import (
	"sync"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registryproxy"
)

// doctorStrategyRows is the Strategy table the route rows read. A test swaps in
// the synthetic Strategy so a real derivation needs no real ecosystem's config
// format.
var doctorStrategyRows = ecosystem.Registered

// doctorCheckSets builds the classify and report halves (issue #3144).
// memoizeCheckProbes shares one *sync.Once per row, so a credential Peeks at
// most once per set; readContext.validation() is the one caller running both
// halves over one set. classify leaves out the drift, profile, transport and
// Connector Route rows (issue #6806) and the runner's launch-gate
// prerequisites, which must never make validateConfig exit 2 (issues #2671,
// #3114, #3728, ADR 0045); per-route rows stay, so a bad credential still exits
// 2, and the runner's doctor-only prerequisites join classify (issue #3544).
func doctorCheckSets(c config) (classify, report []doctor.Check) {
	rows := doctorStrategyRows()
	extra := doctorExtraChecks(c)
	var perRoute, advisory []doctor.Check
	// A config that declares no routes gets no route rows at all, not an
	// empty-routes report (issue #3145).
	if c.RegistryProxyRoutesFile != "" {
		extra = replaceCheckByName(extra, registryProxyRoutesCheckName, registryProxyRoutesCheck(c, false))
		// One parse feeds both row families. A read or parse failure
		// yields nil for both, leaving the failure to registryProxyRoutesCheck.
		if file, err := loadRegistryRoutesFile(c.RegistryProxyRoutesFile, rows); err == nil {
			routes := file.Routes
			perRoute = routeChecksFor(routes)
			advisory = registryRouteDriftCheckForRoutes(c, routes, rows)
			advisory = append(advisory, registryRouteProfileCheckForRoutes(c, routes, rows)...)
			advisory = append(advisory, registryRouteRuntimeChecks(file.Binding, routes, func() ([]registryproxy.Route, map[string]error) {
				return resolvePreSeedUpstreams(c, file.ProxyRoutes(), rows)
			}, rows)...)
			advisory = append(advisory, registryRouteDeclaredChecksForRoutes(c, routes, rows)...)
		}
	}
	extra = memoizeCheckProbes(extra)
	perRoute = memoizeCheckProbes(perRoute)
	// Both halves share these memoized rows, so a probe such as `podman
	// machine inspect` runs once per doctorCheckSets(c) call.
	prereqClassify, prereqReport := prerequisiteChecks(c)

	classify = make([]doctor.Check, 0, len(extra)+len(prereqClassify)+len(perRoute))
	classify = append(classify, extra...)
	classify = append(classify, prereqClassify...)
	classify = append(classify, perRoute...)

	connectorRoutes := connectorRoutesChecks(c)
	signalSocket := signalSocketTransportChecks(c)
	report = make([]doctor.Check, 0, len(extra)+len(prereqReport)+len(perRoute)+len(advisory)+len(connectorRoutes)+len(signalSocket)+1)
	report = append(report, extra...)
	report = append(report, prereqReport...)
	report = append(report, perRoute...)
	report = append(report, advisory...)
	report = append(report, connectorRoutes...)
	report = append(report, registryProxyTransportCheck(c))
	report = append(report, signalSocket...)

	return classify, report
}

// memoizeCheckProbes returns copies whose Probe runs the original at most
// once and returns the cached (output, err) afterwards. It leaves a nil Probe
// unwrapped, since doctor.RunChecks and doctor.Run never call one.
func memoizeCheckProbes(checks []doctor.Check) []doctor.Check {
	out := make([]doctor.Check, len(checks))
	for i, ch := range checks {
		if ch.Probe == nil {
			out[i] = ch
			continue
		}
		probe := ch.Probe
		var once sync.Once
		var output any
		var err error
		ch.Probe = func() (any, error) {
			once.Do(func() {
				output, err = probe()
			})
			return output, err
		}
		out[i] = ch
	}
	return out
}

// replaceCheckByName returns a copy of checks with the row named name
// replaced, unchanged if no row matches. It copies rather than mutates so it
// never aliases doctorExtraChecks(c)'s array: that caller must keep getting
// the peeking variant.
func replaceCheckByName(checks []doctor.Check, name string, replacement doctor.Check) []doctor.Check {
	out := make([]doctor.Check, len(checks))
	copy(out, checks)
	for i, ch := range out {
		if ch.Name == name {
			out[i] = replacement
			break
		}
	}
	return out
}
