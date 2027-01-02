package main

import (
	"fmt"
	"os"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/registrymanifest"
)

// registryProxyTransportFn is a var because doctor must never start a
// container, so tests script a runner.Fake's answer instead. The discarded
// second return, tcpAddHost, steers a dispatch's --add-host wiring only.
var registryProxyTransportFn = func(c config) (registrymanifest.Endpoint, error) {
	pwd, err := os.Getwd()
	if err != nil {
		return registrymanifest.Endpoint{}, err
	}
	r, err := runnerForKind(c, runnerConfig(c), pwd)
	if err != nil {
		return registrymanifest.Endpoint{}, err
	}
	defer closeRunner(r)
	endpoint, _, err := r.RegistryProxyTransport()
	return endpoint, err
}

// registryProxyTransportCheckName keeps the row's Name field and its
// SuccessMsg closure from drifting apart on a rename (issue #2853).
const registryProxyTransportCheckName = "registry-proxy-transport"

// runtimeReachableRemedy is the fix for an indeterminate transport probe, shared
// by the registry-proxy-transport and signal-socket-transport rows since both
// consume the same probe and render adjacent in one report.
const runtimeReachableRemedy = "confirm the configured container runtime is running and reachable, then re-run `spindrift doctor`"

// registryProxyTransportCheck calls the same RegistryProxyTransport a dispatch
// calls, so the report cannot drift from real behaviour. A unix socket and a
// TCP answer are both working outcomes (ADR 0044/0045), so the row never
// affects doctor's exit-2 classification.
func registryProxyTransportCheck(c config) doctor.Check {
	return doctor.Check{
		Name:   registryProxyTransportCheckName,
		Tier:   doctor.Advisory,
		Remedy: runtimeReachableRemedy + " -- only an indeterminate probe needs action here, since both a unix socket and a TCP transport are working outcomes",
		Probe: func() (any, error) {
			if c.RegistryProxyRoutesFile == "" {
				return "not configured", nil
			}
			endpoint, err := registryProxyTransportFn(c)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", err, doctor.ErrDegraded)
			}
			switch {
			case endpoint.IsUnix():
				return "unix socket", nil
			case endpoint.IsTCP():
				return "tcp", nil
			default:
				// A zero Endpoint is an indeterminate probe answer, not a
				// socket-vs-TCP finding, so report it rather than print a
				// blank transport.
				return nil, fmt.Errorf("registry proxy transport probe returned neither a unix nor a TCP endpoint: %w", doctor.ErrDegraded)
			}
		},
		SuccessMsg: func(output any) string {
			return fmt.Sprintf("%s (%s)", registryProxyTransportCheckName, output)
		},
	}
}
