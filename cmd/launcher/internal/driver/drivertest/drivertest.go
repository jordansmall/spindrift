// Package drivertest holds the assertion a binary's test runs to prove it
// links the Driver bundle, and builders of the Driver sets and rows documents a
// test needs when it has no runtime of its own: a Connector-hosted Driver is one
// the bundle does not link, so they supply it from its row.
package drivertest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/connectorsandbox/connectorsandboxtest"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/driver/driverrows"
	"spindrift.dev/launcher/internal/fixturebuild"
)

// RequireBundled fails t unless drivers, the Set a binary's runtime offers, holds
// exactly the Drivers the Nix registry declares and refuses any other name: the
// bundle's native Drivers plus the Connector-hosted ones, from their rows.
func RequireBundled(t testing.TB, drivers *driver.Set) {
	t.Helper()
	if got, want := drivers.Names(), driver.DescriptorNames(); !slices.Equal(got, want) {
		t.Errorf("Drivers = %v, want %v: the binary must give its runtime internal/driver/bundle's Drivers", got, want)
	}
	if _, err := drivers.New("no-such-driver"); err == nil {
		t.Error(`New("no-such-driver") succeeded, want an unknown-DRIVER error`)
	}
}

// hostedRows is a Driver row for each Descriptor that natives, the Strategies
// the binary links, has no Strategy for: the Connector-hosted Drivers.
// firstParty marks them as Nix renders them into the Box's rows file.
func hostedRows(natives []driverkit.Strategy, firstParty bool) ([]driverrows.Row, error) {
	set := driver.NewSet(natives...)
	var rows []driverrows.Row
	for _, name := range driver.DescriptorNames() {
		if set.HasNative(name) {
			continue
		}
		wasm, err := fixturebuild.HostedConnectorWasm(name)
		if err != nil {
			return nil, fmt.Errorf("%s Connector: %w", name, err)
		}
		desc, ok := set.DescriptorFor(name)
		if !ok {
			return nil, fmt.Errorf("%s has no Descriptor", name)
		}
		rows = append(rows, driverrows.Row{Descriptor: desc, Module: wasm, FirstParty: firstParty})
	}
	return rows, nil
}

// WithHostedRows is raw, a Driver rows document, with a row added for each
// Connector-hosted Driver (one natives has no Strategy for) that raw has none
// for: the rows Nix renders into the document of any real Launcher, which a
// test document leaves out. Parse the result for the runtime under test
// (connectorsetup.Input.Drivers).
func WithHostedRows(raw json.RawMessage, natives []driverkit.Strategy) (json.RawMessage, error) {
	var rows []driverrows.Row
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, fmt.Errorf("driver rows: %w", err)
		}
	}
	hosted, err := hostedRows(natives, false)
	if err != nil {
		return nil, err
	}
	added := false
	for _, h := range hosted {
		if !slices.ContainsFunc(rows, func(r driverrows.Row) bool { return r.Name == h.Name }) {
			rows = append(rows, h)
			added = true
		}
	}
	if !added {
		return raw, nil
	}
	return json.Marshal(rows)
}

// HostedRowsFile writes the first-party rows the Nix renders into the Box's
// rows file, one per Connector-hosted Driver, and returns its path, for a test
// that runs a built binary, which builds its Drivers from this file.
func HostedRowsFile(t testing.TB, natives []driverkit.Strategy) string {
	t.Helper()
	rows, err := hostedRows(natives, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "driver-rows.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Drivers is the Driver set a Launcher built from the Connector-hosted rows
// plus natives offers, with Connectors loaded in-process: for a test that reads
// a log stamped with a real Driver and has no runtime of its own.
func Drivers(t testing.TB, natives []driverkit.Strategy) *driver.Set {
	t.Helper()
	s, err := NewDrivers(natives)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// NewDrivers is Drivers for a TestMain, which has no testing.TB: the error is
// the caller's to report.
func NewDrivers(natives []driverkit.Strategy) (*driver.Set, error) {
	raw, err := WithHostedRows(nil, natives)
	if err != nil {
		return nil, err
	}
	rows, err := driverrows.Parse(raw, natives)
	if err != nil {
		return nil, err
	}
	return rows.Hosted(connectorsandboxtest.InProcess().Load), nil
}
