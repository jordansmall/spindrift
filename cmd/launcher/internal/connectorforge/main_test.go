package connectorforge_test

import (
	"os"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
)

// The fixture Connectors run in the interpreter alongside parallel tests, and on
// a loaded runner the 5 s production budget cuts off a call, which closes the
// Connector under every later case on the same harness.
func TestMain(m *testing.M) {
	connectorhost.CallBudgetForTest(time.Minute)
	os.Exit(m.Run())
}
