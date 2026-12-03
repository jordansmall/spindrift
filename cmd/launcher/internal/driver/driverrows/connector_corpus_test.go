package driverrows_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/driver/driverkit/conformance"
	"spindrift.dev/launcher/internal/driver/driverrows"
	"spindrift.dev/launcher/internal/fixturebuild"
	"spindrift.dev/launcher/internal/golden"
)

// A Connector-hosted Driver's Connector, built through the production path,
// passes the corpus and goldens that live beside it. The conformance runner is
// core's and internal, so this tree replays a corpus the Connector's module
// owns.
func TestCorpus(t *testing.T) {
	t.Parallel()
	// The Connector's conformance check owns this replay and requires its PASS
	// line; in core's go test it only adds CPU (issue #6799).
	if os.Getenv(connectorHostedEnv) == "" {
		t.Skipf("%s unset: the Driver is not Connector-hosted, or connector-<name>-conformance runs this corpus", connectorHostedEnv)
	}
	name := os.Getenv(connectorNameEnv)
	// conformance.Run would rewrite the goldens from the Connector's output.
	if golden.Update() {
		t.Fatal("refusing to update goldens from the Connector; unset UPDATE_GOLDENS")
	}
	// An unresolvable wasm is an error, never a skip (ADR 0067).
	wasm, err := fixturebuild.HostedConnectorWasm(name)
	if err != nil {
		t.Fatalf("%s Connector: %v", name, err)
	}
	raw, err := json.Marshal([]driverrows.Row{{Descriptor: generated(t, name), Module: wasm}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := hosted(t, raw).New(name)
	if err != nil {
		t.Fatal(err)
	}
	kd, ok := d.(driverkit.Driver)
	if !ok {
		t.Fatalf("New(%s) = %T, want a driverkit.Driver", name, d)
	}
	testdata := filepath.Join("..", "..", "..", "..", "..", "connectors", name, "testdata")
	conformance.Run(t, kd.Strategy(), filepath.Join(testdata, "corpus"))
	// Wrapped so its cases and credential guard do not share names with Run's.
	// A Connector that ships a stream filter must ship its goldens: a missing
	// directory fails rather than skips.
	if kd.Strategy().NewStreamFilter != nil {
		dir := filepath.Join(testdata, "streamfilter")
		if !hasDir(t, dir) {
			t.Fatalf("%s Connector ships a stream filter but %s is missing", name, dir)
		}
		t.Run("streamfilter", func(t *testing.T) { conformance.RunStreamFilter(t, kd.Strategy(), dir) })
	}
}
