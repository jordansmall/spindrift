// Package dispatchkey declares the Dispatch key sum type: exactly one of a
// tracker issue number or a butler Chore name (ADR 0056). It is a leaf because
// report and daemon both need it without importing dispatch.
package dispatchkey

import (
	"fmt"
	"strings"

	"spindrift.dev/launcher/internal/dispatchkind"
)

// Key identifies a Dispatch: either a tracker issue number or a Ledger Chore
// name under one Ledger-keyed kind. Fields are unexported so no caller can
// construct a value with both set, or with neither.
type Key struct {
	issue string
	chore string
	// kind is the Ledger-keyed kind owning chore, set with it. Pointer identity
	// keeps two kinds' keys of the same chore name distinct in a Set.
	kind *dispatchkind.Descriptor
}

// Set is the keys a live daemon child holds. It is shared read-only with
// whoever receives it: the receiver must not mutate or retain it. A nil Set
// is empty.
type Set map[Key]bool

// Issue builds a Key for a tracker-issue-keyed Dispatch.
func Issue(number string) Key { return Key{issue: number} }

// Chore builds a Key for a Chore-keyed Dispatch of the default Ledger kind
// (ADR 0056).
func Chore(name string) Key { return LedgerChore(dispatchkind.DefaultLedger, name) }

// LedgerChore builds a Key for a Dispatch of the given Ledger-keyed kind,
// rendering with that row's KeyPrefix. A nil kind is the default Ledger kind.
func LedgerChore(kind *dispatchkind.Descriptor, name string) Key {
	if kind == nil {
		kind = dispatchkind.DefaultLedger
	}
	return Key{chore: name, kind: kind}
}

// ChorePrefix leads the rendered form of every default-Ledger-kind Key.
var ChorePrefix = dispatchkind.DefaultLedger.KeyPrefix

// IsChoreKey reports whether s is a rendered Ledger-keyed Key of any kind, as
// opposed to a bare issue number.
func IsChoreKey(s string) bool { return isChoreKeyIn(dispatchkind.All, s) }

// KindOf is the Ledger-keyed kind whose KeyPrefix leads the rendered key s.
func KindOf(s string) (*dispatchkind.Descriptor, bool) { return kindOfIn(dispatchkind.All, s) }

func isChoreKeyIn(rows []*dispatchkind.Descriptor, s string) bool {
	_, ok := kindOfIn(rows, s)
	return ok
}

// kindOfIn skips rows with an empty KeyPrefix (issue-keyed kinds), which would
// otherwise match every string. The first match is the only one: the renderer
// keeps KeyPrefix values prefix-free across ByChore rows.
func kindOfIn(rows []*dispatchkind.Descriptor, s string) (*dispatchkind.Descriptor, bool) {
	for _, d := range rows {
		if d.KeyPrefix != "" && strings.HasPrefix(s, d.KeyPrefix) {
			return d, true
		}
	}
	return nil, false
}

// String renders the key: the bare issue number, or the kind's KeyPrefix + chore name.
// buildBoxEnv forwards it to the Box as DISPATCH_KEY, which the box program
// (cmd/launcher/box) and butler-prompt.md's OUTCOME line both read.
func (k Key) String() string {
	if k.chore != "" {
		return k.kind.KeyPrefix + k.chore
	}
	return k.issue
}

// IsChore reports whether this Key names a Ledger Chore, of any kind.
func (k Key) IsChore() bool { return k.chore != "" }

// IsZero reports whether this Key has neither field set.
func (k Key) IsZero() bool { return k.issue == "" && k.chore == "" }

// Fields returns the one set field and "" for the other, for wire encoding.
// A chore's owning kind travels separately, as Kind.
func (k Key) Fields() (issue, chore string) { return k.issue, k.chore }

// Kind is the wire name of the Ledger-keyed kind owning a chore key. It is ""
// for the default Ledger kind too, which keeps that kind's dashboard-pinned
// wire unchanged.
func (k Key) Kind() string {
	if k.kind == nil || k.kind == dispatchkind.DefaultLedger {
		return ""
	}
	return k.kind.Name
}

// Parse rebuilds the Key that Fields and Kind encoded. An empty kind means the
// default Ledger kind. It checks structure only; content validation stays with
// callers.
func Parse(issue, chore, kind string) (Key, error) {
	return parseIn(dispatchkind.All, issue, chore, kind)
}

func parseIn(rows []*dispatchkind.Descriptor, issue, chore, kind string) (Key, error) {
	switch {
	case issue != "" && chore != "":
		return Key{}, fmt.Errorf("dispatchkey: both issue %q and chore %q set", issue, chore)
	case issue == "" && chore == "":
		return Key{}, fmt.Errorf("dispatchkey: neither issue nor chore set")
	case issue != "":
		if kind != "" {
			return Key{}, fmt.Errorf("dispatchkey: kind %q set with issue %q", kind, issue)
		}
		return Issue(issue), nil
	case kind == "":
		return Chore(chore), nil
	}
	for _, d := range rows {
		if d.Name == kind {
			if d.KeyPrefix == "" {
				return Key{}, fmt.Errorf("dispatchkey: kind %q is not Ledger-keyed", kind)
			}
			return LedgerChore(d, chore), nil
		}
	}
	return Key{}, fmt.Errorf("dispatchkey: unknown kind %q", kind)
}
