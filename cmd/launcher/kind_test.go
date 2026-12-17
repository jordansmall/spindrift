package main

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/dispatchkind"
)

// TestLedgerFor_RejectsIssueKeyedKind pins that an issue-keyed kind, whose row
// has no Ledger ref namespace, fails loudly instead of yielding a Ledger whose
// every ref is invalid (issue #8310).
func TestLedgerFor_RejectsIssueKeyedKind(t *testing.T) {
	c := config{dispatchKind: dispatchkind.Work}
	_, _, _, err := ledgerFor(c, backendkit.Strategy{})
	if err == nil || !strings.Contains(err.Error(), "Ledger") {
		t.Fatalf("ledgerFor err = %v, want a Ledger-ref-namespace error", err)
	}
}
