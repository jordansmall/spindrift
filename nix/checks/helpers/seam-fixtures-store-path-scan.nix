# Usage: seam-fixtures-store-path-scan <dir> <closure store-paths file>.
# Store names are [0-9a-zA-Z+._?=-], so JSON quotes, commas and backslashes
# end a match. Shared by seam-fixtures-store-paths.nix and
# seam-fixtures-store-paths-linux.nix.
{ pkgs, fixtures }:
let
  inherit (fixtures.seamFixtures) sentinelHash storePathRegex;
in
pkgs.writeShellApplication {
  name = "seam-fixtures-store-path-scan";
  runtimeInputs = [
    pkgs.coreutils
    pkgs.gnugrep
    pkgs.findutils
  ];
  text = ''
    dir=$1
    closure=$2
    offenders=$(
      {
        grep -rhoaE '${storePathRegex}' "$dir" || true
        # The renderer never rewrites symlink targets, so a link to an
        # uncarried path fails here rather than being sentinelled.
        find "$dir" -type l -printf '%l\n' | grep -oE '${storePathRegex}' || true
      } | sort -u \
        | { grep -v '^/nix/store/${sentinelHash}-' || true; } \
        | { grep -vxFf "$closure" || true; }
    )
    if [ -n "$offenders" ]; then
      echo "seam fixtures name store paths their closure does not carry:" >&2
      echo "$offenders" >&2
      exit 1
    fi
  '';
}
