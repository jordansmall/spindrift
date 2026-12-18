# The Dispatch kind descriptor rows (ADR 0056, 2026-10-18 amendment; issue
# #5668): one row per kind, each in its own sibling file and listed in order
# below. lib/renderers.nix's renderDispatchKindsGo writes them into
# cmd/launcher/internal/dispatchkind/kinds_gen.go on `nix run .#regen`.

# Adding a field is one entry in renderDispatchKindsGo's rowFields table, which
# renders the Descriptor struct in kinds_gen.go too.

# Attributes are camelCase mirrors of the Descriptor fields; enum-valued ones
# hold the Go constant name verbatim. An omitted bool, string, prompts member,
# or statuses list renders as its Go zero value. preflight is
# { when = "none"; } or { when = "named" | "drawn"; flag = ...; }; the
# renderer throws on an unknown `when` or a missing flag. goVar names the
# exported Go variable. Exactly one row sets `default = true`
# (dispatchkind.Default). A ByChore row sets ledgerRefNamespace and keyPrefix
# (prefix-free across ByChore rows) and may set patchRef, and exactly one sets
# `defaultLedger = true` (dispatchkind.DefaultLedger); an issue-keyed row sets
# none of them.

# A plain list with no `{ lib }:` wrapper, matching lib/backends/default.nix.
# Order is load-bearing: it is dispatchkind.All's order, the daemon's default
# pool order. Keep it an explicit list: builtins.readDir would sort the files
# by name and silently reorder the pool.
[
  (import ./work.nix)
  (import ./research.nix)
  (import ./butler.nix)
  (import ./recover.nix)
  (import ./security.nix)
]
