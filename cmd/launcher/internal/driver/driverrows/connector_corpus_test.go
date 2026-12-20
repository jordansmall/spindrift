package driverrows_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/driver/driverkit/conformance"
	"spindrift.dev/launcher/internal/driver/driverrows"
	"spindrift.dev/launcher/internal/fixturebuild"
	"spindrift.dev/launcher/internal/golden"
)

const (
	// connectorNameEnv names the Driver whose Connector TestCorpus replays;
	// lib/connector-checks.nix sets it alongside connectorHostedEnv.
	connectorNameEnv = "SPINDRIFT_DRIVER_CONNECTOR_NAME"
	// connectorHostedEnv is set (non-empty) when that Driver is Connector-hosted,
	// so TestCorpus runs its Connector.
	connectorHostedEnv = "SPINDRIFT_DRIVER_CONNECTOR_HOSTED"
)

// A Connector-hosted Driver's Connector, built through the production path and
// replayed under wazero's compiler, passes the corpus and goldens that live
// beside it. The conformance runner is core's and internal, so this tree
// replays a corpus the Connector's module owns.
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
	rows, err := driverrows.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	// The corpus pushes many lines through one Connector, so the compiler's
	// cheaper guest calls beat the interpreter; the launcher itself stays on
	// Load (ADR 0073, amendment for #6798).
	compiled := func(ctx context.Context, wasm []byte) (*connectorhost.Connector, error) {
		return connectorhost.LoadCompiled(ctx, wasm, fixturebuild.WazeroCacheDir())
	}
	d, err := rows.Hosted(compiled).New(name)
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

// hasDir reports whether p is a directory. Only a missing one means "absent";
// any other stat error would otherwise skip a Driver's stream-filter goldens unseen.
func hasDir(t *testing.T, p string) bool {
	t.Helper()
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return fi.IsDir()
}
