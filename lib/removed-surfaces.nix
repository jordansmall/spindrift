# Release bookkeeping for the rows that name a removed or deprecated surface
# (lib/removed-knobs.nix, lib/removed-fragment-vars.nix, lib/env-schema.nix's
# removedChoices). A removed row carries `removedIn`, the release the removal
# first shipped in; a deprecated one (severity "deprecated") carries
# `deprecatedIn`. Expiry is never stored per row: a removed row expires
# `expiryWindowMinors` minor releases after `removedIn`, and a deprecated row
# is removable one minor after `deprecatedIn`, by the versioning policy.
{ lib }:
let
  # No leading zeros, so the components convert with lib.toInt.
  releasePattern = "(0|[1-9][0-9]*)[.](0|[1-9][0-9]*)[.](0|[1-9][0-9]*)";
  parse = release: builtins.match releasePattern release;
  isRelease = value: builtins.isString value && parse value != null;

  expiryWindowMinors = 6;

  severities = {
    removed = {
      key = "removedIn";
      what = "removed row";
      span = expiryWindowMinors;
    };
    deprecated = {
      key = "deprecatedIn";
      what = "deprecated row";
      span = 1;
    };
  };
  severityOf = row: severities.${row.severity or "removed"};

  # null when the row is fine, else a message naming the row.
  rowError =
    name: row:
    let
      inherit (severityOf row) key what;
    in
    if !(row ? ${key}) then
      "${name}: ${what} has no `${key}` release"
    else if !(isRelease row.${key}) then
      "${name}: ${what} `${key}` is ${builtins.toJSON row.${key}}, not a MAJOR.MINOR.PATCH release"
    else
      null;

  # null when every row is fine, else one message, as a pure value so it is
  # checkable by equality, which tryEval cannot do.
  checkError =
    rows:
    let
      errors = lib.filter (e: e != null) (lib.mapAttrsToList rowError rows);
    in
    if errors == [ ] then null else "removed-surfaces: ${lib.concatStringsSep "; " errors}";

  # The first release at which a validated row may be deleted.
  expiryRelease =
    row:
    let
      parts = parse row.${(severityOf row).key};
      major = builtins.elemAt parts 0;
      minor = lib.toInt (builtins.elemAt parts 1);
      inherit (severityOf row) span;
    in
    "${major}.${toString (minor + span)}.0";

  # Names of the validated `rows` whose expiry is reached at `version`.
  expired =
    version: rows:
    assert lib.assertMsg (isRelease version)
      "removed-surfaces: ${builtins.toJSON version} is not a release";
    lib.sort lib.lessThan (
      lib.filter (name: builtins.compareVersions version (expiryRelease rows.${name}) >= 0) (
        builtins.attrNames rows
      )
    );
in
{
  inherit
    expiryWindowMinors
    rowError
    checkError
    expired
    ;
}
