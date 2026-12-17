package connectorforge

import (
	"testing"

	"spindrift.dev/launcher/internal/connectorprotocol/wiretest"
)

// TestWireShapesAgree holds core's forge wire structs to the shapes the
// protocol description gives them, which the SDK's twins are rendered from.
func TestWireShapesAgree(t *testing.T) {
	t.Parallel()
	for key, v := range map[string]any{
		"target":       Target{},
		"pr":           wirePR{},
		"check":        wireCheck{},
		"rollup":       wireRollup{},
		"grant":        wireGrant{},
		"reviewThread": wireReviewThread{},
		"review":       wireReview{},

		"securityAlert":   wireSecurityAlert{},
		"alertDependency": wireAlertDependency{},
		"alertFixPR":      wireAlertFixPR{},
	} {
		wiretest.Agree(t, key, v)
	}
}
