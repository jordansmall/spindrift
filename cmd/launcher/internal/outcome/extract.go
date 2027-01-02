package outcome

import (
	"regexp"
	"strings"
)

// Per-line markdown strippers. POSIX leftmost-longest, so a trailing "** "
// peels whole rather than leaving the "**" behind.
var (
	leadingMarkdown  = regexp.MustCompilePOSIX("^[[:space:]]*(\\*\\*|`)?")
	trailingMarkdown = regexp.MustCompilePOSIX("(\\*\\*|`)?[[:space:]]*$")
)

// StripResultText strips the surrounding whitespace and one layer of markdown
// bold/code wrapping from every line of a Driver's result text, so a line the
// agent wrote as "**SPINDRIFT_OUTCOME ...**" reaches ExtractOutcomeLine bare.
// A trailing newline, or its absence, is preserved.
func StripResultText(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		l = leadingMarkdown.ReplaceAllString(l, "")
		lines[i] = trailingMarkdown.ReplaceAllString(l, "")
	}
	return strings.Join(lines, "\n")
}

// ExtractOutcomeLine returns the last line of strippedText that leads with the
// SPINDRIFT_OUTCOME token and carries landing= and status= fields, or "". Keys
// inside the trailing note do not count: each must follow a literal space.
func ExtractOutcomeLine(strippedText string) string {
	var last string
	for _, line := range strings.Split(strippedText, "\n") {
		rest, ok := stripToken(line, Token)
		if !ok {
			continue
		}
		if !strings.HasPrefix(line, Token+" ") {
			rest = strings.TrimLeft(rest, " \t\n\v\f\r")
			line = Token + " " + rest
		}
		fields := fieldsPart(rest)
		if strings.Contains(fields, " landing=") && strings.Contains(fields, " status=") {
			last = line
		}
	}
	return last
}
