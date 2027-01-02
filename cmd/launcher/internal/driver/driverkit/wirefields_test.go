package driverkit

import (
	"testing"

	"spindrift.dev/launcher/internal/connectorprotocol/wiretest"
)

// TestWireShapesAgree holds Event and Tokens to the protocol description's
// shapes, which the SDK's event package renders its copies from. HostOp is
// core's own payload, never emitted by a guest, so the description omits it.
func TestWireShapesAgree(t *testing.T) {
	wiretest.Agree(t, "event", Event{}, "HostOp")
	wiretest.Agree(t, "tokens", Tokens{})
}
