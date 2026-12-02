A Markdown site has no symbol: key it `path/to/file.md:<anchor>`, the anchor
of the nearest heading above it (lowercased, punctuation dropped but hyphens
and underscores kept, then each run of spaces and hyphens folded to one
hyphen, a repeated heading taking a `-1`, `-2` suffix: `#### The pi Driver` is
`the-pi-driver`), never a line number or a free word. Text above a file's
first heading keys on the bare path `path/to/file.md`.
