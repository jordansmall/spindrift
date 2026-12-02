Look for documentation that has drifted from the code it describes: a
stale reference (a doc naming a file, function, flag, environment
variable, or command that no longer exists or was renamed), a wrong
example or command, a documented default or behaviour the code now
contradicts, or a code comment the code beside it contradicts.

A finding must be concrete and cited with both the doc line and the code
line it contradicts, and worth a human's time to read and fix. Prefer
filing nothing over a speculative finding — this is not a style or
completeness sweep, and a doc that is merely thin rather than wrong is
out of scope.

Key each finding by both its sites: the code site in the usual
`path/to/file.go:Symbol` form, and the doc site by the Markdown rule below:
${MARKDOWN_SITE_KEY}
The doc-site key goes alongside the code-site key, never instead of it, so
every sweep keys the same finding the same way. A `wrong-code-comment`
finding has no separate doc site: key it on the commented symbol alone,
`path/to/file.go:Symbol`, never on the files it cites as evidence of the
contradiction. A comment that documents no symbol, such as a package doc
comment or a file header, keys on the bare path `path/to/file.go`.
