package main

import "testing"

// TestDocsDriftChoreSiteKeys pins the docs-drift Chore's doc-site key rule
// (issue #6395): the doc-site key rides alongside the code-site key, never
// instead of it. A `wrong-code-comment` finding keys on the commented symbol
// alone (issue #6483), since an evidence-file term varied by sweep and refiled
// the finding as a partial overlap; a symbol-less comment keys on the bare
// path, and a stale code comment counts as drift. The Markdown anchor recipe
// itself is pinned on the markdown-site-key.md fragment.
func TestDocsDriftChoreSiteKeys(t *testing.T) {
	assertPromptClauses(t, "chores/docs-drift.md", []promptClause{
		{
			name:   "keys the doc site alongside the code site, never instead of it",
			clause: "doc-site key goes alongside the code-site key, never instead of it",
		},
		{
			name:   "keys a wrong-code-comment on the commented symbol alone",
			clause: "A `wrong-code-comment` finding has no separate doc site: key it on the commented symbol alone, `path/to/file.go:Symbol`, never on the files it cites as evidence of the contradiction.",
		},
		{
			name:   "keys a symbol-less comment on the bare path",
			clause: "A comment that documents no symbol, such as a package doc comment or a file header, keys on the bare path `path/to/file.go`.",
		},
		{
			name:   "counts a stale code comment as drifted documentation",
			clause: "or a code comment the code beside it contradicts.",
		},
	})
}
