package main

import (
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/bundle"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/driver/drivertest"
	"spindrift.dev/launcher/internal/seamtest"
)

// loadDrivers is built once per test binary: claude's Connector compiles on
// its first load, and nothing here writes to the Set.
var loadDrivers = sync.OnceValues(func() (*driver.Set, error) { return drivertest.NewDrivers(bundle.Drivers()) })

// testDrivers is the Driver set driver-exec runs with: the bundled natives plus
// the hosted Connectors.
func testDrivers(t testing.TB) *driver.Set {
	t.Helper()
	s, err := loadDrivers()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fakeOpencode is the fake Driver standing in for a native Driver named
// opencode, since the bundle ships none: the shadow and primary plumbing needs
// one to run against. Tests install it with useNativeDrivers; the rest see the
// real, empty native set.
func fakeOpencode() driverkit.Strategy {
	s := seamtest.Strategy()
	s.Name = "opencode"
	return s
}

// useNativeDrivers makes mainRun see the given native Drivers for the test.
func useNativeDrivers(t *testing.T, strategies ...driverkit.Strategy) {
	t.Helper()
	prev := nativeDrivers
	nativeDrivers = func() []driverkit.Strategy { return strategies }
	t.Cleanup(func() { nativeDrivers = prev })
}
