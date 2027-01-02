package main

import (
	"encoding/json"
	"fmt"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/forge/github"
)

// The env vars nix/quickstart.nix's wrapper sets to the github Connector's
// compiled wasm and Route table (JSON): quickstart runs before any Consumer
// flake, so it has no input document to read them from.
const (
	connectorWasmEnv   = "SPINDRIFT_BACKEND_CONNECTOR_WASM"
	connectorRoutesEnv = "SPINDRIFT_BACKEND_CONNECTOR_ROUTES"
)

// decodeBakedGithubRow decodes the baked github backend row, so the wizard's
// identity probe and token audit go through the Connector and never reach gh.
// Unbaked, or under a non-default GH_HOST, it returns no row (ErrNoRoute).
func decodeBakedGithubRow(getenv func(string) string) (backendrows.Set, error) {
	wasm, routes := getenv(connectorWasmEnv), getenv(connectorRoutesEnv)
	if wasm == "" && routes == "" {
		return backendrows.Set{}, nil
	}
	for _, v := range []struct{ name, val string }{{connectorWasmEnv, wasm}, {connectorRoutesEnv, routes}} {
		if v.val == "" {
			return backendrows.Set{}, fmt.Errorf("%s is unset while the other baked-in Connector var is set", v.name)
		}
	}
	var table []connectorhost.Route
	if err := json.Unmarshal([]byte(routes), &table); err != nil {
		return backendrows.Set{}, fmt.Errorf("%s: %w", connectorRoutesEnv, err)
	}
	doc, err := json.Marshal([]backendrows.Row{{
		Name:          backend.GitHub.Name,
		Module:        wasm,
		Routes:        table,
		CredentialEnv: backend.GitHub.TokenEnvVar,
	}})
	if err != nil {
		return backendrows.Set{}, err
	}
	// The github gate drops the row under a non-default GH_HOST; the wiring
	// checks above run first, so a broken bake errors on every host.
	return backendrows.Decode(doc, getenv, map[string]backendrows.Gate{backend.GitHub.Name: github.Strategy.RowGate})
}
