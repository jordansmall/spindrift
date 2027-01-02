package chore

import (
	"fmt"
	"strings"

	"spindrift.dev/launcher/internal/promptassembly"
	"spindrift.dev/launcher/internal/signalwire"
)

// parseClasses parses BUTLER_CHORE_CLASSES (ADR 0056) or BUTLER_PATCH_CLASSES
// (ADR 0057): space-separated "<chore>=<class>[,<class>...]" entries. Neither
// reaches the Box as-is.
func parseClasses(s string) (map[string][]string, error) {
	out := map[string][]string{}
	for _, entry := range strings.Fields(s) {
		chore, classesPart, ok := strings.Cut(entry, "=")
		if !ok {
			return nil, fmt.Errorf("invalid entry %q: missing '='", entry)
		}
		if !promptassembly.ValidChoreName(chore) {
			return nil, fmt.Errorf("invalid chore name %q: %s", chore, promptassembly.ChoreNameRule)
		}
		if _, dup := out[chore]; dup {
			return nil, fmt.Errorf("duplicate chore %q", chore)
		}
		classes := strings.Split(classesPart, ",")
		seen := map[string]bool{}
		for _, class := range classes {
			if !signalwire.ValidClass(class) {
				return nil, fmt.Errorf("invalid class %q for chore %q: %s", class, chore, signalwire.ClassRule)
			}
			if seen[class] {
				return nil, fmt.Errorf("duplicate class %q for chore %q", class, chore)
			}
			seen[class] = true
		}
		out[chore] = classes
	}
	return out, nil
}
