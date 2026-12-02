# Trims leading and trailing whitespace; null when the input is all whitespace.
# Pure builtins, so a bare `nix eval` can import it. builtins.match's `.`
# matches a newline, so interior whitespace survives. [[:space:]] is ASCII
# only, whereas Go's strings.TrimSpace also strips Unicode spaces such as
# U+00A0, so Nix is the stricter side: it rejects input Go would trim.
s:
builtins.head (
  builtins.match "[[:space:]]*([^[:space:]]|[^[:space:]].*[^[:space:]])?[[:space:]]*" s
)
