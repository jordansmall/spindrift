package promptassembly

import (
	"fmt"
	"path/filepath"
	"regexp"

	"spindrift.dev/launcher/internal/dispatchkind"
)

var choreNameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// ChoreNameRule describes choreNameRe for error messages; keep the two in step.
const ChoreNameRule = "must contain only letters, digits, '-', and '_', not starting with '-'"

// ValidChoreName reports whether s matches choreNameRe: no path separator or
// ".." can reach choreSection's filepath.Join (ADR 0056), and --chore can
// never mistake it for a flag (issue #4095). internal/chore bounds
// BUTLER_CHORE_CLASSES names with it too.
func ValidChoreName(s string) bool {
	return choreNameRe.MatchString(s)
}

// choreSection renders ${CHORE_PROMPT} from PromptsDir/<UnitPromptDir>/<name>.md
// through vars (chores/ for the butler, security/ for the Security kind), or
// an empty body for a kind not keyed ByChore. The body is attributed to
// CHORE_PROMPT, the var it splices into. Unlike issueTextSection, a bad or
// missing ChoreName fails assembly: a ByChore Box always names exactly one
// unit, so a missing prompt file is a configuration error.
func choreSection(e Env, vars map[string]body) (body, error) {
	d := e.descriptor()
	switch d.Keying {
	case dispatchkind.ByChore:
	default:
		return nil, nil
	}
	if !ValidChoreName(e.ChoreName) {
		return nil, fmt.Errorf("promptassembly: invalid CHORE_NAME %q: %s", e.ChoreName, ChoreNameRule)
	}
	path := filepath.Join(e.PromptsDir, d.UnitPromptDir, e.ChoreName+".md")
	rendered, err := renderFileSegments(path, Source{Kind: SourceVar, Name: chorePromptVar}, vars)
	if err != nil {
		return nil, fmt.Errorf("promptassembly: unknown chore %q (%s): %w", e.ChoreName, path, err)
	}
	return rendered, nil
}
