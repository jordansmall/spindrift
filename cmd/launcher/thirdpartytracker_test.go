package main

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend/backendrows"
)

func withRows(t *testing.T, rows ...backendrows.Row) {
	t.Helper()
	restoreLauncherInput(t)
	launcherBackendRows = backendrows.NewSet(rows...)
}

// A registered tracker Connector row is a valid ISSUE_TRACKER through
// validation and the registered-backend preflight.
func TestValidate_AcceptsThirdPartyTrackerRow(t *testing.T) {
	withRows(t, backendrows.Row{Name: "fixture", DisplayName: "Fixture", Module: "m", Axes: []string{"tracker"}})
	c := minimalValidConfig()
	c.IssueTracker = "fixture"
	if err := validate(c); err != nil {
		t.Errorf("validate() rejected a registered tracker row: %v", err)
	}
	if err := checkBackendsRegistered(c); err != nil {
		t.Errorf("checkBackendsRegistered() rejected a registered tracker row: %v", err)
	}
}

// An ISSUE_ROUTE has no route kinds to resolve against on a third-party
// tracker, matching the Nix assert.
func TestValidate_ThirdPartyTrackerRefusesIssueRoute(t *testing.T) {
	withRows(t, backendrows.Row{Name: "fixture", Module: "m", Axes: []string{"tracker"}})
	c := minimalValidConfig()
	c.IssueTracker, c.IssueRoute = "fixture", "github=owner/repo"
	if err := validateIssueRoute(c); err == nil {
		t.Error("validateIssueRoute accepted an ISSUE_ROUTE on a third-party tracker")
	}
}

// An unregistered name, and a row that does not declare the tracker axis, are
// refused; the message lists the registered tracker rows beside the built-ins.
func TestValidate_RefusesNonTrackerNames(t *testing.T) {
	withRows(t,
		backendrows.Row{Name: "fixture", Module: "m", Axes: []string{"tracker"}},
		backendrows.Row{Name: "forgeonly", Module: "m", Axes: []string{"forge"}},
	)
	for _, name := range []string{"nope", "forgeonly"} {
		c := minimalValidConfig()
		c.IssueTracker = name
		for what, err := range map[string]error{"validate": validate(c), "checkBackendsRegistered": checkBackendsRegistered(c)} {
			if err == nil {
				t.Errorf("%s accepted ISSUE_TRACKER=%q", what, name)
				continue
			}
			for _, want := range []string{"github", "fixture"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s error for %q = %q, want it to list %q", what, name, err, want)
				}
			}
			if strings.Contains(err.Error(), "forgeonly,") || strings.Contains(err.Error(), "or forgeonly") {
				t.Errorf("%s error for %q lists the forge-only row as a valid tracker: %q", what, name, err)
			}
		}
	}
}

// The read-only capability gate and the read context see the third-party
// tracker's descriptor, so a Box can be launched against it.
func TestCheckReadOnlyCapabilityGate_AcceptsThirdPartyTracker(t *testing.T) {
	withRows(t, backendrows.Row{Name: "fixture", Module: "m", Axes: []string{"tracker"}})
	c := minimalValidConfig()
	c.IssueTracker = "fixture"
	if err := checkReadOnlyCapabilityGate(c); err != nil {
		t.Errorf("checkReadOnlyCapabilityGate() = %v, want nil", err)
	}
}
