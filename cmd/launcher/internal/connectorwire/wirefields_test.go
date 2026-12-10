package connectorwire

import (
	"testing"

	"spindrift.dev/launcher/internal/connectorprotocol/wiretest"
)

// TestWireShapesAgree holds the shared comment structs to the shapes the
// protocol description gives them.
func TestWireShapesAgree(t *testing.T) {
	t.Parallel()
	for key, v := range map[string]any{
		"comment":       Comment{},
		"reviewComment": ReviewComment{},
	} {
		wiretest.Agree(t, key, v)
	}
}
