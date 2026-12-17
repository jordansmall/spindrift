package main

import (
	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

// securityAlerts answers not-enabled for every kind: Forgejo has no alert API,
// so core reads "this forge has none" rather than an empty list.
func securityAlerts(_ forge.Target, kind string) ([]forge.SecurityAlert, error) {
	return nil, connector.Errorf(connector.NotEnabled, "forgejo has no %s security alerts", kind)
}
