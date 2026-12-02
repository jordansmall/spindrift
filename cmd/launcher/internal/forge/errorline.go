package forge

// nix/regen.nix copies this file whole into sdk/forge/errorline_gen.go:
// keep it self-contained and standard-library only.

import "regexp"

// errorLineRE matches a log line that names a failure: a go test or nix check
// FAIL, a panic, or an "error:" report. It is unanchored because GitHub
// prefixes every line with a timestamp and nix -L with a "name> " tag. The
// decisive error often sits well before the log's end, behind more output
// than the tail keeps.
var errorLineRE = regexp.MustCompile(`\bFAIL\b|\bpanic:|(?i:\berror:)`)
