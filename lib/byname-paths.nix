# Maps each flat byName knob name to its domain-tree path segments. The rendered
# structural-options docs and templates derive from it, and
# flake-nixpath-exhaustive-disjoint (nix/checks/schema-drift.nix) guards it.
{
  byName = [
    "agents"
    "models"
    "byName"
  ];
}
