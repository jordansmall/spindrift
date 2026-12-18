package chore

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"spindrift.dev/launcher/internal/promptassembly"
)

// SecuritySourcesKnob is the env name of the knob LoadSources reads, which
// prefixes its errors.
const SecuritySourcesKnob = "SECURITY_SOURCES"

// LoadSources resolves the SECURITY_SOURCES value into one alerts-scoped Chore
// per enabled Security source, in listed order (ADR 0083). A Consumer cannot
// declare a Security source, so any name outside the built-in catalog is an
// error, as is an invalid or repeated one; every problem is joined. An empty
// value enables nothing. Every is 0: an alerts source is due only when an alert
// needs a decision, never on a sweep interval.
func LoadSources(units string) ([]Chore, error) {
	names := strings.Fields(units)
	if len(names) == 0 {
		return nil, nil
	}

	var errs []error
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		switch {
		case !promptassembly.ValidChoreName(name):
			if !seen[name] {
				errs = append(errs, fmt.Errorf("%s: source %q: invalid name format: %s", SecuritySourcesKnob, name, promptassembly.ChoreNameRule))
			}
		case seen[name]:
			errs = append(errs, fmt.Errorf("%s: duplicate source %q", SecuritySourcesKnob, name))
		case !slices.Contains(builtinSecuritySources, name):
			errs = append(errs, fmt.Errorf("%s: source %q: a Consumer cannot declare a Security source; the built-ins are %s", SecuritySourcesKnob, name, strings.Join(builtinSecuritySources, ", ")))
		}
		seen[name] = true
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	result := make([]Chore, len(names))
	for i, name := range names {
		result[i] = Chore{
			Name:      name,
			AlertKind: builtinSecurityAlertKinds[name],
			ClassList: slices.Clone(builtinSecurityClassLists[name]),
		}
	}
	return result, nil
}
