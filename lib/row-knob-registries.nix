# The registries lib/env-schema.nix folds row-owned knobs from, each with the
# repo directory holding its `<row.name>.nix` files and `goPackageDir`, the Go
# package lib/row-knob-readers.nix generates a row's reader into.
[
  {
    source = "lib/backends";
    rows = import ./backends/default.nix;
    goPackageDir = name: "cmd/launcher/internal/forge/${name}";
  }
  {
    source = "lib/chores";
    rows = (import ./chore-catalog.nix).chores;
    # A knob-bearing Chore's Go package is named after it, so its name must
    # not collide with an unrelated internal package; nix/checks/row-knobs.nix
    # fails eval on an existing dir its ownedChorePackages does not pin, so a
    # new knob-bearing Chore pins its name there once regen creates the dir.
    goPackageDir = name: "cmd/launcher/internal/${name}";
  }
  {
    source = "lib/runners";
    rows = import ./runners/default.nix;
    goPackageDir = name: "cmd/launcher/internal/runner/${name}";
  }
]
