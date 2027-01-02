# Linux-only: flake.nix exposes apps.regen-goldens only under isLinux (it pulls
# in fixtures.seamFixtures, rendered off the Linux-only batsHarness), so on
# darwin the wiring check's existence assert would throw.
{
  pkgs,
  fixtures,
  config,
  ...
}:
let
  # Shared with nix/checks/schema-drift.nix's regen-app-wiring so the two
  # app-wiring guards cannot fork hand-copied variants.
  mkAppWiringCheck = import ../../lib/app-wiring-check.nix { inherit pkgs; };
  regenGoldensApp = import ../regen-goldens.nix { inherit pkgs fixtures; };
in
{
  # flake.nix's apps.regen-goldens must resolve to the derivation built from
  # nix/regen-goldens.nix, not a lookalike. The check references the app's
  # output path so it is built, shellcheck pass included.
  regen-goldens-app-wiring = mkAppWiringCheck {
    name = "regen-goldens";
    apps = config.apps;
    package = regenGoldensApp;
    exposedReason = "flake.nix must expose apps.regen-goldens at the top level (issue #2951) so `nix run .#regen-goldens` actually resolves";
    sameEnvReason = "flake.nix's top-level apps.regen-goldens must be built from nix/regen-goldens.nix with the SAME pkgs/fixtures this check uses (issue #2951) -- otherwise `nix run .#regen-goldens` silently regenerates goldens against a foreign env";
  };

  # The app was only ever built, never run, so it rotted silently. It runs on a
  # git-initialised copy of the repo (it writes through symlinks into its
  # checkout); a file left different from the committed copy is a stale golden.
  regen-goldens-runs-clean =
    pkgs.runCommand "regen-goldens-runs-clean"
      {
        nativeBuildInputs = [ pkgs.git ];
      }
      ''
        cp -r ${../..} $TMPDIR/repo
        chmod -R u+w $TMPDIR/repo
        cd $TMPDIR/repo
        git init -q .
        git add -Af
        git -c user.email=t@example.com -c user.name=t commit -qm init

        if ! ${regenGoldensApp}/bin/regen-goldens; then
          echo "regen-goldens-runs-clean: the regen-goldens app exited non-zero (issue #8031)" >&2
          exit 1
        fi

        drift="$(git status --porcelain --ignored)"
        if [ -n "$drift" ]; then
          echo "regen-goldens-runs-clean: the regen-goldens app left these paths different from the committed copy:" >&2
          echo "$drift" >&2
          echo "Run \`nix run .#regen-goldens\` and commit the result." >&2
          exit 1
        fi
        touch $out
      '';
}
