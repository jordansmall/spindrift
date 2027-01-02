# The check families docs-edit-isolation pins to keep their drvPaths under a
# docs-only edit, and the stale-prefix finder docs-edit-isolation-families runs
# on them. One list, read by both, so they cannot drift.
{ lib }:
{
  families = {
    "bats-shard-*" = lib.hasPrefix "bats-shard-";
    # checksAt passes the outer flake's `config` through un-re-rooted, so
    # docs-edit-isolation cannot see a docs leak that reaches these checks only
    # via config.packages.spindrift / config.apps.
    "flakemodule-*" = lib.hasPrefix "flakemodule-";
  };

  # Families in `fams` that match none of `names`.
  staleFamilies = fams: names: lib.filter (f: !(lib.any fams.${f} names)) (lib.attrNames fams);
}
