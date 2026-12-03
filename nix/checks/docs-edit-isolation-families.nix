# Issue #7865: every family docs-edit-isolation pins must still match a check,
# or its drvPath comparison silently covers nothing. Split out of
# docs-edit-isolation so the assert runs in PR CI, not just on main pushes. It
# reads attr names only: the check is itself a member of baselineChecks, so
# forcing a value would evaluate itself.
{ pkgs, baselineChecks, ... }:
let
  inherit (pkgs) lib;
  inherit (import ./helpers/docs-edit-families.nix { inherit lib; }) families staleFamilies;

  assertNoStale =
    fams: names:
    let
      stale = staleFamilies fams names;
    in
    assert lib.assertMsg (stale == [ ])
      "docs-edit-isolation-families: no check matches ${lib.concatStringsSep ", " stale} -- the prefixes in nix/checks/helpers/docs-edit-families.nix are stale";
    true;

  # Proves staleFamilies flags exactly the family matching nothing, and that
  # assertNoStale fails on it.
  fixture = {
    "a-*" = lib.hasPrefix "a-";
    "no-such-family-*" = lib.hasPrefix "no-such-family-";
  };
  rejectsStale =
    staleFamilies fixture [ "a-1" ] == [ "no-such-family-*" ]
    && !(builtins.tryEval (assertNoStale fixture [ "a-1" ])).success;
in
{
  docs-edit-isolation-families =
    assert lib.assertMsg rejectsStale
      "docs-edit-isolation-families: a family with no match must be flagged and fail";
    assert assertNoStale families (builtins.attrNames baselineChecks);
    pkgs.runCommand "docs-edit-isolation-families" { } "touch $out";
}
