# The check families docs-edit-isolation pins to keep their drvPaths under a
# docs-only edit, and the stale-prefix finder docs-edit-isolation-families runs
# on them. One list, read by both, so they cannot drift.
{ lib }:
{
  families = {
    "bats-shard-*" = lib.hasPrefix "bats-shard-";
    # checksAt passes the outer flake's `config` through un-re-rooted, so a
    # docs leak reaching flakemodule-equivalence or flakemodule-dogfood-drivers
    # only via config.packages.spindrift / config.apps is invisible to
    # docs-edit-isolation.
    "flakemodule-*" = lib.hasPrefix "flakemodule-";
  };

  # Families in `fams` that match none of `names`.
  staleFamilies = fams: names: lib.filter (f: !(lib.any fams.${f} names)) (lib.attrNames fams);
}
