package dispatch

import (
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
)

// syntheticKind is a second Ledger-keyed kind: a Chore Dispatch's key (and so
// its Box name, lock and log path) must take its prefix from the row.
var syntheticKind = &dispatchkind.Descriptor{
	Name:               "synthetic",
	Keying:             dispatchkind.ByChore,
	KeyPrefix:          "synthetic-",
	LedgerRefNamespace: "refs/spindrift/synthetic/",
	PatchRef:           "refs/synthetic/patch",
}

func TestBuildBoxEnv_ChoreDispatchKeyUsesKindPrefix(t *testing.T) {
	env, err := buildBoxEnv(Config{}, choreSubject(syntheticKind, Chore{Name: "tidy", Branch: "b"}), 0, "", "")
	if err != nil {
		t.Fatalf("buildBoxEnv: %v", err)
	}
	if got := env["DISPATCH_KEY"]; got != "synthetic-tidy" {
		t.Errorf("DISPATCH_KEY = %q, want synthetic-tidy", got)
	}
}

func TestConfigLedgerKind(t *testing.T) {
	if got := (Config{}).ledgerKind(); got != dispatchkind.DefaultLedger {
		t.Errorf("zero Config ledgerKind = %v, want DefaultLedger", got.Name)
	}
	if got := (Config{Kind: dispatchkind.DefaultLedger.Name}).ledgerKind(); got != dispatchkind.DefaultLedger {
		t.Errorf("Config{Kind: default ledger} ledgerKind = %v, want DefaultLedger", got.Name)
	}
}
