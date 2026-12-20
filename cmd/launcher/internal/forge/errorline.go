package forge

// nix/regen.nix copies this file whole into sdk/forge/errorline_gen.go:
// keep it self-contained and standard-library only.

import (
	"regexp"
	"strings"
)

// errorLineRE matches a log line that names a failure: a go test or nix check
// FAIL, a panic, or an "error:" report. It is unanchored because GitHub
// prefixes every line with a timestamp and nix -L with a "name> " tag. The
// decisive error often sits well before the log's end, behind more output
// than the tail keeps. A new alternative here needs a matching prefilter
// clause in isErrorLine, or it never matches.
var errorLineRE = regexp.MustCompile(`\bFAIL\b|\bpanic:|(?i:\berror:)`)

// isErrorLine reports whether errorLineRE matches line. The regexp gets no
// literal-prefix speedup on this alternation, so the substring checks in front
// keep a multi-MiB scan cheap, most of all in the wasm interpreter. They must
// stay a superset of the regexp; EqualFold is exact for "error" (e, r, o have
// no non-ASCII simple folds).
func isErrorLine(line string) bool {
	if !strings.Contains(line, "FAIL") && !strings.Contains(line, "panic:") && !hasErrorColon(line) {
		return false
	}
	return errorLineRE.MatchString(line)
}

// hasErrorColon reports whether some ':' in line follows an ASCII
// case-insensitive "error".
func hasErrorColon(line string) bool {
	for i := 0; i < len(line); {
		j := strings.IndexByte(line[i:], ':')
		if j < 0 {
			return false
		}
		i += j
		if i >= 5 && strings.EqualFold(line[i-5:i], "error") {
			return true
		}
		i++
	}
	return false
}
