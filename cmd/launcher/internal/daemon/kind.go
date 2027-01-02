package daemon

import (
	"fmt"

	"spindrift.dev/launcher/internal/dispatchkind"
)

// Kind is the Dispatch kind the daemon drives, named by its verb. Every kind
// shares one exit-code interpretation (ADR 0022), which is why one loop drives
// them all.
type Kind string

// KindOf is d's daemon Kind: its Verb, the string the daemon's bookkeeping
// and Event JSON carry.
func KindOf(d *dispatchkind.Descriptor) Kind {
	return Kind(d.Verb)
}

// choreKeyed reports whether k's records key by Ledger Chore rather than
// tracker issue; false for a Kind that names no descriptor.
func (k Kind) choreKeyed() bool {
	d, ok := dispatchkind.ByVerb(string(k))
	if !ok {
		return false
	}
	switch d.Keying {
	case dispatchkind.ByChore:
		return true
	}
	return false
}

// ParseKind parses a CLI/config kind string. "" defaults to work dispatch so
// existing dispatch-only callers need not pass a kind at all.
func ParseKind(s string) (Kind, error) {
	if s == "" {
		return KindOf(dispatchkind.Default), nil
	}
	if d, ok := dispatchkind.ByVerb(s); ok {
		return KindOf(d), nil
	}
	return "", fmt.Errorf("unknown kind %q", s)
}

// ParseKinds parses the daemon's argv verb as the set of kinds one pool draws
// from. Unlike ParseKind, "" means every kind; cmd/launcher/daemon's gateKinds
// then drops each kind whose Enablement row is unmet.
func ParseKinds(s string) ([]Kind, error) {
	if s == "" {
		kinds := make([]Kind, 0, len(dispatchkind.All))
		for _, d := range dispatchkind.All {
			kinds = append(kinds, KindOf(d))
		}
		return kinds, nil
	}
	if d, ok := dispatchkind.ByVerb(s); ok {
		return []Kind{KindOf(d)}, nil
	}
	return nil, fmt.Errorf("unknown kind %q", s)
}
