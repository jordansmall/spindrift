# The removed-fragment-var hits of a set of scanned sources, and the error
# mkHarness throws for the removed ones (null when none). A pure value so the
# migration message is checkable by value, which tryEval cannot do. `table`
# is lib/removed-fragment-vars.nix; `sources` maps a label ("prompt arg prompt")
# to a lib/prompt-corpus-scan.nix scan result, of which only `vars` is read.
{ lib }:
table:
let
  hits =
    sources:
    lib.concatMap (
      source:
      map (name: {
        inherit source name;
        inherit (table.${name}) issue;
        severity = table.${name}.severity or "removed";
        replacement = table.${name}.replacement or null;
      }) (lib.attrNames (builtins.intersectAttrs sources.${source}.vars table))
    ) (lib.attrNames sources);
in
{
  inherit hits;
  removedError =
    sources:
    let
      violations = builtins.filter (v: v.severity == "removed") (hits sources);
    in
    if violations == [ ] then
      null
    else
      "mkHarness: a prompt arg, fragment file or chore file references a removed fragment variable, which would render as literal text (see MIGRATING.md):\n${
        lib.concatMapStringsSep "\n" (
          v: "  ${v.source}: \${${v.name}} (removed in issue #${toString v.issue})"
        ) violations
      }";
}
