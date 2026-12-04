package bundle_test

import (
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/drivertest"
)

var loadDrivers = sync.OnceValues(func() (*driver.Set, error) {
	return drivertest.NewDrivers()
})

// bundledDrivers is the Set a binary linking the bundle offers: every Driver
// from its row. It is built once, as loading a Connector compiles its wasm.
func bundledDrivers(t testing.TB) *driver.Set {
	// from its row. It is built once, as loading a Connector compiles its wasm.
	t.Helper()
	s, err := loadDrivers()
	if err != nil {
		t.Fatal(err)
	}
	return s
}
