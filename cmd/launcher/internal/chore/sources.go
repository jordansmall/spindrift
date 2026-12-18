package chore

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"spindrift.dev/launcher/internal/alertsdigest"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/promptassembly"
)

// securityKnobs names the env knobs LoadSources reads, taken from the kind
// whose units are Security sources, so its errors cite the names a Consumer
// sets.
var securityKnobs = func() dispatchkind.LedgerKnobs {
	for _, d := range dispatchkind.All {
		if d.Enablement.UnitsFromSources() {
			return d.Knobs
		}
	}
	panic("chore: no dispatch kind enables by sources")
}()

// LoadSources resolves the SECURITY_SOURCES value into one alerts-scoped Chore
// per enabled Security source, in listed order (ADR 0083). A Consumer cannot
// declare a Security source, so any name outside the built-in catalog is an
// error, as is an invalid or repeated one; every problem is joined. An empty
// value enables nothing, and then no other knob is parsed, as Load skips the
// knobs of a Chore list that enables none. Every is 0: an alerts source is due
// only when an alert needs a decision, never on a sweep interval.
//
// k.Chores is SECURITY_SOURCES. k.Classes is SECURITY_SOURCE_CLASSES, each
// source's host-side promotion allow-list in BUTLER_CHORE_CLASSES's grammar,
// filled into PromotionClasses.
// An entry must name a built-in source (enabled or not, so a default for a
// source a Consumer has not opted into stays inert) and only classes on that
// source's class list, never one it declares never-promote.
//
// The severity floor and priority map are kind-wide, so every source carries
// the same: a severity floor ("" is every severity) and a severity-to-label
// map (nil files no priority label).
func LoadSources(k Knobs) ([]Chore, error) {
	names := strings.Fields(k.Chores)
	if len(names) == 0 {
		return nil, nil
	}

	var errs []error
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		switch {
		case !promptassembly.ValidChoreName(name):
			if !seen[name] {
				errs = append(errs, fmt.Errorf("%s: source %q: invalid name format: %s", securityKnobs.Units, name, promptassembly.ChoreNameRule))
			}
		case seen[name]:
			errs = append(errs, fmt.Errorf("%s: duplicate source %q", securityKnobs.Units, name))
		case !slices.Contains(builtinSecuritySources, name):
			errs = append(errs, fmt.Errorf("%s: source %q: a Consumer cannot declare a Security source; the built-ins are %s", securityKnobs.Units, name, strings.Join(builtinSecuritySources, ", ")))
		}
		seen[name] = true
	}

	allowed, classErrs := parseSourceClasses(k.Classes)
	errs = append(errs, classErrs...)
	if k.SeverityFloor != "" && !slices.Contains(alertsdigest.Severities(), k.SeverityFloor) {
		errs = append(errs, fmt.Errorf("%s: %q is not a severity (%s) or empty", securityKnobs.SeverityFloor, k.SeverityFloor, strings.Join(alertsdigest.Severities(), ", ")))
	}
	priorities, priorityErrs := parseSeverityPriorities(k.SeverityPriorities)
	errs = append(errs, priorityErrs...)
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	result := make([]Chore, len(names))
	for i, name := range names {
		result[i] = Chore{
			Name:               name,
			AlertKind:          builtinSecurityAlertKinds[name],
			ClassList:          slices.Clone(builtinSecurityClassLists[name]),
			PromotionClasses:   allowed[name],
			SeverityFloor:      k.SeverityFloor,
			SeverityPriorities: maps.Clone(priorities),
		}
	}
	return result, nil
}

// parseSeverityPriorities parses SECURITY_SEVERITY_PRIORITIES into its
// severity-to-label map, nil for no entry, reporting every offender.
func parseSeverityPriorities(s string) (map[string]string, []error) {
	var out map[string]string
	var errs []error
	for _, entry := range strings.Fields(s) {
		severity, label, ok := strings.Cut(entry, "=")
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("%s: invalid entry %q: missing '='", securityKnobs.SeverityPriorities, entry))
			continue
		case !slices.Contains(alertsdigest.Severities(), severity):
			errs = append(errs, fmt.Errorf("%s: %q is not a severity (%s)", securityKnobs.SeverityPriorities, severity, strings.Join(alertsdigest.Severities(), ", ")))
			continue
		case !slices.Contains(forge.PriorityLabelNames(), label):
			errs = append(errs, fmt.Errorf("%s: severity %q: %q is not a priority label (%s)", securityKnobs.SeverityPriorities, severity, label, strings.Join(forge.PriorityLabelNames(), ", ")))
			continue
		}
		if _, dup := out[severity]; dup {
			errs = append(errs, fmt.Errorf("%s: duplicate severity %q", securityKnobs.SeverityPriorities, severity))
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[severity] = label
	}
	return out, errs
}

// parseSourceClasses parses SECURITY_SOURCE_CLASSES and cross-checks each
// entry against the built-in catalog, reporting every offender.
func parseSourceClasses(classes string) (map[string][]string, []error) {
	parsed, err := parseClasses(classes)
	if err != nil {
		return nil, []error{fmt.Errorf("%s: %w", securityKnobs.Classes, err)}
	}
	var errs []error
	for _, source := range slices.Sorted(maps.Keys(parsed)) {
		if !slices.Contains(builtinSecuritySources, source) {
			errs = append(errs, fmt.Errorf("%s: source %q is not a built-in Security source (%s)", securityKnobs.Classes, source, strings.Join(builtinSecuritySources, ", ")))
			continue
		}
		for _, class := range parsed[source] {
			switch {
			case slices.Contains(builtinSecurityNeverPromote[source], class):
				errs = append(errs, fmt.Errorf("%s: source %q: class %q never promotes (ADR 0083)", securityKnobs.Classes, source, class))
			case !slices.Contains(builtinSecurityClassLists[source], class):
				errs = append(errs, fmt.Errorf("%s: source %q: class %q is not on its classList (%s)", securityKnobs.Classes, source, class, strings.Join(builtinSecurityClassLists[source], ", ")))
			}
		}
	}
	return parsed, errs
}
