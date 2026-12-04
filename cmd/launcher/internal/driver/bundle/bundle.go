// Package bundle names every natively linked Driver's Strategy for a binary to
// hand its Connector runtime (none: claude, opencode and pi are all
// Connectors, supplied by their Driver rows), and in sibling files registers
// the bundled backends (backends.go, ADR 0068 decision 1), ecosystems
// (ecosystems.go) and runner families (runners.go). Only binaries import it
// (ADR 0066 decision 8); the registries and their readers import no Driver or
// concrete adapter. Each sibling file says which in-box binaries carry it.
package bundle

import "spindrift.dev/launcher/internal/driver/driverkit"

// Drivers returns the Strategies a binary links in, for driver.NewSet. No
// Driver is native any more; the signature stays for the callers that thread
// it through until the native plumbing is removed.
func Drivers() []driverkit.Strategy {
	return nil
}
