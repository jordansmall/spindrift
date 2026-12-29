package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
)

// forgejoVersionConfig is a config under which the version floor applies: the
// forgejo code forge with PR review feedback on, over a runtime whose forgejo
// row reads through the Connector and whose ServerVersion hook is f.
func forgejoVersionConfig(t *testing.T, f backendkit.ServerVersionReader) config {
	t.Helper()
	row := backendrows.Row{Name: "forgejo", Module: "/x/forgejo.wasm", CredentialEnv: "FORGEJO_TOKEN", Routes: []connectorhost.Route{fixtureGetRepos}}
	t.Cleanup(backendkit.ReplaceRegistryForTest(withServerVersion(backendkit.Strategies(), "forgejo", f)))
	c := minimalValidConfig()
	c.CodeForge = "forgejo"
	c.PrReviewFeedback = true
	c.connectors = rowsRuntime(t, noKnobs, row)
	return c
}

func withServerVersion(ss []backendkit.Strategy, name string, f backendkit.ServerVersionReader) []backendkit.Strategy {
	out := append([]backendkit.Strategy{}, ss...)
	for i := range out {
		if out[i].Name == name {
			out[i].ServerVersion = f
		}
	}
	return out
}

func reportsVersion(v string, major int) backendkit.ServerVersionReader {
	return func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
		return forge.ServerVersion{Version: v, Major: major}, nil
	}
}

func walkForgejoVersionGate(c config) (string, error) {
	var buf bytes.Buffer
	err := walkGateRegistry([]launchGate{forgejoVersionGate}, c, forge.Capabilities{}, &buf, doctor.NewReporter(&buf, true), walkEnforce)
	return buf.String(), err
}

func TestForgejoVersionGate_RefusesBelowTheFloorNamingBoth(t *testing.T) {
	c := forgejoVersionConfig(t, reportsVersion("14.0.3", 14))
	_, err := walkForgejoVersionGate(c)
	if !errors.Is(err, errLaunchGateConfigInvalid) {
		t.Fatalf("err = %v, want errLaunchGateConfigInvalid", err)
	}
	for _, want := range []string{"v15", "14.0.3", "PR_REVIEW_FEEDBACK"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to name %q", err, want)
		}
	}
}

func TestForgejoVersionGate_AcceptsTheFloorAndAbove(t *testing.T) {
	for _, tc := range []struct {
		version string
		major   int
	}{{"15.0.0", 15}, {"18.0.0", 18}} {
		t.Run(tc.version, func(t *testing.T) {
			c := forgejoVersionConfig(t, reportsVersion(tc.version, tc.major))
			if out, err := walkForgejoVersionGate(c); err != nil {
				t.Fatalf("err = %v, output = %q, want a pass", err, out)
			}
		})
	}
}

func TestForgejoVersionGate_TransportFailureIsConnectivity(t *testing.T) {
	c := forgejoVersionConfig(t, func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
		return forge.ServerVersion{}, fmt.Errorf("%w: forge.serverVersion: %w", connectorhost.ErrCall, connectorhost.ErrBudget)
	})
	_, err := walkForgejoVersionGate(c)
	if !errors.Is(err, doctor.ErrConnectivity) {
		t.Fatalf("err = %v, want a connectivity error", err)
	}
}

func TestForgejoVersionGate_ContentRefusalIsNotConnectivity(t *testing.T) {
	cases := map[string]error{
		"permanent call error": &connectorhost.CallError{Class: connectorhost.Permanent, Message: "forge version is unreadable"},
		"refused answer":       fmt.Errorf("%w: forge.serverVersion named no version", connectorforge.ErrAnswer),
	}
	for name, readErr := range cases {
		t.Run(name, func(t *testing.T) {
			c := forgejoVersionConfig(t, func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
				return forge.ServerVersion{}, readErr
			})
			_, err := walkForgejoVersionGate(c)
			if !errors.Is(err, errLaunchGateConfigInvalid) || errors.Is(err, doctor.ErrConnectivity) || !strings.Contains(err.Error(), "v15") {
				t.Fatalf("err = %v, want a config refusal naming v15, not connectivity", err)
			}
		})
	}
}

func TestForgejoVersionGate_TransientCallErrorIsConnectivity(t *testing.T) {
	c := forgejoVersionConfig(t, func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
		return forge.ServerVersion{}, fmt.Errorf("%w: forge.serverVersion: %w", connectorhost.ErrCall, &connectorhost.CallError{Class: connectorhost.Transient, Message: "timeout"})
	})
	if _, err := walkForgejoVersionGate(c); !errors.Is(err, doctor.ErrConnectivity) {
		t.Fatalf("err = %v, want a connectivity error", err)
	}
}

func TestForgejoVersionGate_NoForgejoRowRefuses(t *testing.T) {
	called := false
	c := forgejoVersionConfig(t, func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
		called = true
		return forge.ServerVersion{}, nil
	})
	c.connectors = rowsRuntime(t, noKnobs)
	_, err := walkForgejoVersionGate(c)
	if !errors.Is(err, errLaunchGateConfigInvalid) || !strings.Contains(err.Error(), "v15") || called {
		t.Fatalf("err = %v, called = %v, want a config refusal naming v15 and no version call", err, called)
	}
}

func TestForgejoVersionGate_UndeclaredReadRefuses(t *testing.T) {
	c := forgejoVersionConfig(t, func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
		return forge.ServerVersion{}, connectorforge.ErrNoServerVersion
	})
	_, err := walkForgejoVersionGate(c)
	if !errors.Is(err, errLaunchGateConfigInvalid) || !strings.Contains(err.Error(), "v15") {
		t.Fatalf("err = %v, want a config refusal naming v15", err)
	}
}

func TestForgejoVersionGate_SetupFailureRefusesNotConnectivity(t *testing.T) {
	cases := map[string]error{
		"knob read":      errors.New("FORGEJO_URL is unset"),
		"no runtime":     fmt.Errorf("forgejo: %w", connectorruntime.ErrNoRuntime),
		"connector load": fmt.Errorf("%w: module will not load", connectorhost.ErrHandshake),
	}
	for name, setupErr := range cases {
		t.Run(name, func(t *testing.T) {
			c := forgejoVersionConfig(t, func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
				return forge.ServerVersion{}, setupErr
			})
			_, err := walkForgejoVersionGate(c)
			if !errors.Is(err, errLaunchGateConfigInvalid) || errors.Is(err, doctor.ErrConnectivity) || !strings.Contains(err.Error(), "v15") {
				t.Fatalf("err = %v, want a config refusal naming v15, not connectivity", err)
			}
		})
	}
}

func TestForgejoVersionGate_NoServerVersionHookRefuses(t *testing.T) {
	c := forgejoVersionConfig(t, nil)
	_, err := walkForgejoVersionGate(c)
	if !errors.Is(err, errLaunchGateConfigInvalid) || !strings.Contains(err.Error(), "cannot report its server's version") {
		t.Fatalf("err = %v, want a config refusal that the backend cannot report a version", err)
	}
}

func TestForgejoVersionGate_NotApplicable(t *testing.T) {
	cases := map[string]func(*testing.T, *config){
		"knob off":     func(_ *testing.T, c *config) { c.PrReviewFeedback = false },
		"github forge": func(_ *testing.T, c *config) { c.CodeForge = "github" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			called := false
			c := forgejoVersionConfig(t, func(backendkit.Shared, backendkit.Lookup) (forge.ServerVersion, error) {
				called = true
				return forge.ServerVersion{}, nil
			})
			mutate(t, &c)
			out, err := walkForgejoVersionGate(c)
			if err != nil || called || out != "" {
				t.Errorf("err = %v, called = %v, output = %q, want the gate skipped", err, called, out)
			}
		})
	}
}
