package forge

import (
	"regexp"
	"strings"
)

var touchesHeader = regexp.MustCompile(`(?i)^#+\s*touches\s*:?\s*$`)

// ParseTouchPaths extracts the path globs bulleted under a "## Touches"
// section, in order and deduplicated. Unlike blockers, touches have no inline
// form.
func ParseTouchPaths(body string) []string {
	seen := map[string]bool{}
	var paths []string
	addPath := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}

	inSection := false
	for line := range UnfencedLines(body) {
		line = StripInlineCode(line)

		// Trims before matching, unlike IsAnyHeading below (IsBulletItem's
		// own regex tolerates leading whitespace) — same trim/no-trim
		// split as IsBlockedByHeader in blockers.go.
		if touchesHeader.MatchString(strings.TrimSpace(line)) {
			inSection = true
			continue
		}
		if IsAnyHeading(line) {
			inSection = false
		}

		if inSection && IsBulletItem(line) {
			addPath(ExtractBulletContent(line))
		}
	}
	return paths
}
