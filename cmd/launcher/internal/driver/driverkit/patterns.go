package driverkit

import "strings"

// Pattern pairs a literal substring marker with the Reason it signals.
type Pattern struct {
	Substr string
	Reason Reason
}

// BaseTransientPatterns are the network-level transient markers every Driver
// shares, all Network, so checking them last reorders nothing. Keep them
// specific: a looser one would match issue or port numbers in ordinary logs.
var BaseTransientPatterns = []Pattern{
	{"connection refused", Network},
	{"connection reset", Network},
	{"dial tcp", Network},
	{"context deadline exceeded", Network},
	{"no such host", Network},
}

// MatchTransient checks the per-Driver extras, most specific first, before
// BaseTransientPatterns; first match wins. The API-error rows
// (rate_limit_error, overloaded_error, Overloaded) belong in each driver's
// extras: their order against its own markers differs per strategy.
func MatchTransient(line string, extras []Pattern) (Reason, bool) {
	if r, ok := MatchExtras(line, extras); ok {
		return r, true
	}
	return MatchExtras(line, BaseTransientPatterns)
}

// MatchExtras scans patterns in order, first match wins. It does not fall
// through to BaseTransientPatterns, so a caller matching a terminal pattern
// list never picks up a network Reason by accident.
func MatchExtras(line string, patterns []Pattern) (Reason, bool) {
	for _, p := range patterns {
		if strings.Contains(line, p.Substr) {
			return p.Reason, true
		}
	}
	return "", false
}
