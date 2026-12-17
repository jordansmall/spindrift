package dispatchkey

import (
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
)

var syntheticKind = &dispatchkind.Descriptor{
	Name:               "synthetic",
	Keying:             dispatchkind.ByChore,
	KeyPrefix:          "synthetic-",
	LedgerRefNamespace: "refs/spindrift/synthetic/",
	PatchRef:           "refs/synthetic/patch",
}

func TestLedgerChoreRendersKindPrefix(t *testing.T) {
	got := LedgerChore(syntheticKind, "tidy")
	if s := got.String(); s != "synthetic-tidy" {
		t.Errorf("String() = %q, want synthetic-tidy", s)
	}
	if got.String() == Chore("tidy").String() {
		t.Errorf("synthetic key collides with the default Ledger kind's key")
	}
	if !got.IsChore() {
		t.Errorf("IsChore() = false for a Ledger-keyed key")
	}
}

func TestIsChoreKeyOverRows(t *testing.T) {
	rows := []*dispatchkind.Descriptor{dispatchkind.DefaultLedger, syntheticKind}
	for _, s := range []string{"butler-x", "synthetic-x"} {
		if !isChoreKeyIn(rows, s) {
			t.Errorf("isChoreKeyIn(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"123", "", "other-x"} {
		if isChoreKeyIn(rows, s) {
			t.Errorf("isChoreKeyIn(%q) = true, want false", s)
		}
	}
	if isChoreKeyIn([]*dispatchkind.Descriptor{{}}, "123") {
		t.Errorf("a row with no KeyPrefix must not match every key")
	}
}

func TestKindOfOverRows(t *testing.T) {
	rows := []*dispatchkind.Descriptor{{}, dispatchkind.DefaultLedger, syntheticKind}
	if d, ok := kindOfIn(rows, "synthetic-x"); !ok || d != syntheticKind {
		t.Errorf("kindOfIn(synthetic-x) = %v, %v; want the synthetic row", d, ok)
	}
	if d, ok := kindOfIn(rows, "butler-x"); !ok || d != dispatchkind.DefaultLedger {
		t.Errorf("kindOfIn(butler-x) = %v, %v; want the default Ledger row", d, ok)
	}
	if d, ok := kindOfIn(rows, "123"); ok {
		t.Errorf("kindOfIn(123) = %v, true; want no match", d)
	}
	if d, ok := KindOf(Chore("x").String()); !ok || d != dispatchkind.DefaultLedger {
		t.Errorf("KindOf(%q) = %v, %v; want the default Ledger row", Chore("x"), d, ok)
	}
}

// A key keeps its kind across the wire: a synthetic Ledger kind's key must not
// come back as the default Ledger kind's key of the same chore name.
func TestFieldsParseRoundTripLedgerKind(t *testing.T) {
	rows := []*dispatchkind.Descriptor{dispatchkind.DefaultLedger, syntheticKind}
	syn := LedgerChore(syntheticKind, "tidy")
	issue, chore := syn.Fields()
	got, err := parseIn(rows, issue, chore, syn.Kind())
	if err != nil {
		t.Fatalf("parseIn: %v", err)
	}
	if got != syn {
		t.Errorf("round trip: got %+v, want %+v", got, syn)
	}
	if got == Chore("tidy") {
		t.Errorf("synthetic key equals the default Ledger kind's key of the same chore")
	}
	if (Set{syn: true})[Chore("tidy")] {
		t.Errorf("default Ledger key matched a synthetic key in a Set")
	}
}

func TestParseKind(t *testing.T) {
	rows := []*dispatchkind.Descriptor{dispatchkind.DefaultLedger, syntheticKind, {Name: "issuekeyed", Keying: dispatchkind.ByIssue}}
	if got, err := parseIn(rows, "", "x", ""); err != nil || got != Chore("x") {
		t.Errorf("empty kind: got %+v, %v; want the default Ledger key", got, err)
	}
	for _, tc := range []struct{ name, issue, chore, kind string }{
		{"unknown kind", "", "x", "nope"},
		{"issue-keyed kind", "", "x", "issuekeyed"},
		{"kind with issue", "42", "", dispatchkind.DefaultLedger.Name},
	} {
		if _, err := parseIn(rows, tc.issue, tc.chore, tc.kind); err == nil {
			t.Errorf("%s: parseIn(%q, %q, %q) = nil error, want error", tc.name, tc.issue, tc.chore, tc.kind)
		}
	}
	if got := Issue("42").Kind(); got != "" {
		t.Errorf("Issue.Kind() = %q, want empty", got)
	}
	if got := Chore("x").Kind(); got != "" {
		t.Errorf("default-kind Chore.Kind() = %q, want empty", got)
	}
}

// A nil kind reads as the default Ledger kind, so a caller with no Kind in hand
// gets a renderable key rather than a nil dereference in String.
func TestLedgerChoreNilKindIsDefaultLedger(t *testing.T) {
	got := LedgerChore(nil, "x")
	if got != Chore("x") {
		t.Errorf("LedgerChore(nil, x) = %+v, want the default Ledger key %+v", got, Chore("x"))
	}
	if s := got.String(); s != Chore("x").String() {
		t.Errorf("String() = %q, want %q", s, Chore("x").String())
	}
}
