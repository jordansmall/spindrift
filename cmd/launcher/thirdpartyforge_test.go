package main

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend/backendrows"
)

func forgeRowConfig() config {
	c := minimalValidConfig()
	c.CodeForge, c.RepoSlug = "fixture", "owner/repo"
	return c
}

// A registered forge Connector row is a valid CODE_FORGE through validation and
// the registered-backend preflight.
func TestValidate_AcceptsThirdPartyForgeRow(t *testing.T) {
	withRows(t, backendrows.Row{Name: "fixture", DisplayName: "Fixture", Module: "m", Axes: []string{"forge"}})
	c := forgeRowConfig()
	if err := validate(c); err != nil {
		t.Errorf("validate() rejected a registered forge row: %v", err)
	}
	if err := checkBackendsRegistered(c); err != nil {
		t.Errorf("checkBackendsRegistered() rejected a registered forge row: %v", err)
	}
}

// An unregistered name, and a row that does not declare the forge axis, are
// refused; the message lists the registered forge rows beside the built-ins.
func TestValidate_RefusesNonForgeNames(t *testing.T) {
	withRows(t,
		backendrows.Row{Name: "fixture", Module: "m", Axes: []string{"forge"}},
		backendrows.Row{Name: "trackeronly", Module: "m", Axes: []string{"tracker"}},
	)
	for _, name := range []string{"nope", "trackeronly"} {
		c := forgeRowConfig()
		c.CodeForge = name
		for what, err := range map[string]error{"validate": validate(c), "checkBackendsRegistered": checkBackendsRegistered(c)} {
			if err == nil {
				t.Errorf("%s accepted CODE_FORGE=%q", what, name)
				continue
			}
			for _, want := range []string{"github", "fixture"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s error for %q = %q, want it to list %q", what, name, err, want)
				}
			}
			if strings.Contains(err.Error(), "trackeronly,") || strings.Contains(err.Error(), "or trackeronly") {
				t.Errorf("%s error for %q lists the tracker-only row as a valid forge: %q", what, name, err)
			}
		}
	}
}

// The read-only capability gate, the landed banner and the forge strategy see
// the third-party forge, so a Box can be launched against it and the run ends
// with a banner rather than a panic.
func TestThirdPartyForge_ReadOnlyGateBannerAndStrategy(t *testing.T) {
	withRows(t, backendrows.Row{Name: "fixture", Module: "m", Axes: []string{"forge"}})
	c := forgeRowConfig()
	if err := checkReadOnlyCapabilityGate(c); err != nil {
		t.Errorf("checkReadOnlyCapabilityGate() = %v, want nil", err)
	}
	if got, want := forgeLandedLine(c), "branches pushed and PRs opened on owner/repo"; !strings.Contains(got, want) {
		t.Errorf("forgeLandedLine() = %q, want it to contain %q", got, want)
	}
	if s, ok := forgeStrategy(c.CodeForge); !ok || !s.OutboxRelayCapable || s.ForgeBackend == "" {
		t.Errorf("forgeStrategy(%q) = %+v, %v, want the third-party forge's descriptor", c.CodeForge, s.Descriptor, ok)
	}
}
