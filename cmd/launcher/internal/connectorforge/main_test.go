package connectorforge_test

import (
	"os"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
)

// The fixture Connectors run in the interpreter alongside the package's
// parallel tests and the rest of the check build. On a loaded runner the 5 s
// production budget cut off a call well under it when idle, and a cut-off call
// closes the Connector under every later case on the same harness.
func TestMain(m *testing.M) {
	connectorhost.CallBudgetForTest(time.Minute)
	os.Exit(m.Run())
}
