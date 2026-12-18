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

// SecuritySourceClassesKnob is the env name of the per-source promotion
// allow-list LoadSources reads alongside SecuritySourcesKnob.
const SecuritySourceClassesKnob = "SECURITY_SOURCE_CLASSES"

// LoadSources resolves the SECURITY_SOURCES value into one alerts-scoped Chore
// per enabled Security source, in listed order (ADR 0083). A Consumer cannot
// declare a Security source, so any name outside the built-in catalog is an
// error, as is an invalid or repeated one; every problem is joined. An empty
// value enables nothing, and then classes is not parsed, as Load skips the
// knobs of a Chore list that enables none. Every is 0: an alerts source is due
// only when an alert needs a decision, never on a sweep interval.
//
// classes is SECURITY_SOURCE_CLASSES, each source's host-side promotion
// allow-list in BUTLER_CHORE_CLASSES's grammar, filled into PromotionClasses.
// An entry must name a built-in source (enabled or not, so a default for a
// source a Consumer has not opted into stays inert) and only classes on that
// source's class list, never one it declares never-promote.
func LoadSources(units, classes string) ([]Chore, error) {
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

	allowed, classErrs := parseSourceClasses(classes)
	errs = append(errs, classErrs...)
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	result := make([]Chore, len(names))
	for i, name := range names {
		result[i] = Chore{
			Name:             name,
			AlertKind:        builtinSecurityAlertKinds[name],
			ClassList:        slices.Clone(builtinSecurityClassLists[name]),
			PromotionClasses: allowed[name],
		}
	}
	return result, nil
}

// parseSourceClasses parses SECURITY_SOURCE_CLASSES and cross-checks each
// entry against the built-in catalog, reporting every offender.
func parseSourceClasses(classes string) (map[string][]string, []error) {
	parsed, err := parseClasses(classes)
	if err != nil {
		return nil, []error{fmt.Errorf("%s: %w", SecuritySourceClassesKnob, err)}
	}
	var errs []error
	// Re-split for token order (a map has none); it parsed, so this can't fail.
	for _, entry := range strings.Fields(classes) {
		source, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(builtinSecuritySources, source) {
			errs = append(errs, fmt.Errorf("%s: source %q is not a built-in Security source (%s)", SecuritySourceClassesKnob, source, strings.Join(builtinSecuritySources, ", ")))
			continue
		}
		for _, class := range parsed[source] {
			switch {
			case slices.Contains(builtinSecurityNeverPromote[source], class):
				errs = append(errs, fmt.Errorf("%s: source %q: class %q never promotes (ADR 0083)", SecuritySourceClassesKnob, source, class))
			case !slices.Contains(builtinSecurityClassLists[source], class):
				errs = append(errs, fmt.Errorf("%s: source %q: class %q is not on its classList (%s)", SecuritySourceClassesKnob, source, class, strings.Join(builtinSecurityClassLists[source], ", ")))
			}
		}
	}
	return parsed, errs
}
