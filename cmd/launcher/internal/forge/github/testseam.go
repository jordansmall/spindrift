package github

import (
	"net/http"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/connectorhost"
)

// ConnectorClientForTest points the host-side Connector loads at c, for another
// package's tests against a loopback httptest backend. A runtime keeps the
// client its Connector first loaded with, so build a fresh one after this.
func ConnectorClientForTest(c *http.Client) (restore func()) {
	old := connectorOptions
	connectorOptions = backendrows.Options{Client: c, PublicForTest: connectorhost.LoopbackForTest}
	return func() { connectorOptions = old }
}
