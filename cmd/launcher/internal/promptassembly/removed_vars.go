package promptassembly

import (
	"fmt"
	"strings"
)

const (
	severityRemoved    = "removed"
	severityDeprecated = "deprecated"
)

// removedFragmentVar is one row of the generated removedFragmentVars. Naming
// the element type once here lets the compiler check this shape against the
// generated table for the test seam and the tests.
type removedFragmentVar = struct {
	name        string
	issue       int
	severity    string
	replacement string
}

// chorePromptVar names the var that embeds the Consumer-overridable chore
// prompt; operatorAuthored must trust exactly the var assemble.go sets.
const chorePromptVar = "CHORE_PROMPT"

// choreInputVar names the var carrying the host-rendered Chore input section.
const choreInputVar = "CHORE_INPUT"

// operatorAuthored reports whether a segment's bytes come from text an
// operator controls: a template, fragment, or contract file, or the
// Consumer-overridable chore prompt. Every other var value (issue title and
// text, CI failure summary, ...) is untrusted input that may legitimately
// quote a removed token, so it must never fail the run.
func operatorAuthored(src Source) bool {
	switch src.Kind {
	case SourceTemplate, SourceFragment, SourceContract:
		return true
	case SourceVar:
		return src.Name == chorePromptVar
	}
	return false
}

// removedVarScan records the first removed fragment variable found in a
// rendered output, so Validate can report it ahead of the marker matrix, and
// one warning per deprecated variable.
type removedVarScan struct {
	err        error
	warnings   []string
	warnedVars map[string]bool
}

// isDeprecatedFragmentVar reports whether name is a deprecated row of
// removedFragmentVars.
func isDeprecatedFragmentVar(name string) bool {
	for _, r := range removedFragmentVars {
		if r.name == name {
			return r.severity == severityDeprecated
		}
	}
	return false
}

// check scans b's operator-authored segments, labelling a hit with label. Only
// the first removed hit across all calls is kept, and a deprecated variable
// warns once however many segments or outputs reference it.
func (s *removedVarScan) check(label string, b body) {
	for _, seg := range b {
		if !operatorAuthored(seg.src) {
			continue
		}
		if s.err == nil {
			s.err = CheckRemovedVars(label, seg.text)
		}
		for _, r := range removedFragmentVars {
			if r.severity != severityDeprecated || s.warnedVars[r.name] {
				continue
			}
			if seg.deprecatedRef != r.name && !strings.Contains(seg.text, "${"+r.name+"}") {
				continue
			}
			if s.warnedVars == nil {
				s.warnedVars = map[string]bool{}
			}
			s.warnedVars[r.name] = true
			s.warnings = append(s.warnings, fmt.Sprintf("%s still references ${%s}, a fragment variable deprecated in issue #%d and slated for removal; use ${%s} instead (see MIGRATING.md)", label, r.name, r.issue, r.replacement))
		}
	}
}

// CheckRemovedVars errors when operator-authored text references a removed
// (not merely deprecated) fragment variable as a braced ${NAME}. Callers must
// pass only template, fragment, or contract bytes, never a substituted value.
// The removed-fragment-var-registry check scans the shipped templates clean,
// so a hit always means an override.
func CheckRemovedVars(label, text string) error {
	for _, r := range removedFragmentVars {
		if r.severity != severityRemoved {
			continue
		}
		if strings.Contains(text, "${"+r.name+"}") {
			return fmt.Errorf("%s still references ${%s}, a fragment variable removed in issue #%d that would render as literal text; delete the reference from the prompt override (see MIGRATING.md)", label, r.name, r.issue)
		}
	}
	return nil
}
