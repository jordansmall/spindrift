# Linux-only: flake.nix only exposes apps.regen-goldens under isLinux, because
# it pulls in fixtures.seamFixtures, rendered off the Linux-only batsHarness. On
# darwin it is absent from config.apps, so this check's own existence assert
# would throw (see linuxOnlyCheckNames in default.nix).
{
  pkgs,
  fixtures,
  config,
  ...
}:
let
  # Shared with nix/checks/schema-drift.nix's regen-app-wiring so the two
  # app-wiring guards cannot fork hand-copied variants (issue #3192).
  mkAppWiringCheck = import ../../lib/app-wiring-check.nix { inherit pkgs; };
in
{
  # Wiring guard (issue #2951): flake.nix's apps.regen-goldens must resolve to
  # the same derivation this check builds from nix/regen-goldens.nix, not a
  # lookalike a fixtures refactor swapped in. The build script references
  # regenGoldensApp's own output path so the app really gets built, including
  # writeShellApplication's shellcheck pass.
  regen-goldens-app-wiring =
    let
      regenGoldensApp = import ../regen-goldens.nix { inherit pkgs fixtures; };
    in
    mkAppWiringCheck {
      name = "regen-goldens";
      apps = config.apps;
      package = regenGoldensApp;
      exposedReason = "flake.nix must expose apps.regen-goldens at the top level (issue #2951) so `nix run .#regen-goldens` actually resolves";
      sameEnvReason = "flake.nix's top-level apps.regen-goldens must be built from nix/regen-goldens.nix with the SAME pkgs/fixtures this check uses (issue #2951) -- otherwise `nix run .#regen-goldens` silently regenerates goldens against a foreign env";
    };
}
