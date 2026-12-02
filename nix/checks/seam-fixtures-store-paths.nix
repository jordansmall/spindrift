# Issue #7082: a Box (sandbox=false) sees the whole /nix/store while CI's
# sandboxed build sees only the closure (ADR 0008), so every /nix/store path
# in the seam fixtures must be in their own closure or be the never-realised
# zero-hash sentinel (/nix/store/00000000000000000000000000000000-<name>).
{ pkgs, fixtures, ... }:
let
  inherit (fixtures.seamFixtures) sentinelHash;
  scan = import ./helpers/seam-fixtures-store-path-scan.nix { inherit pkgs fixtures; };
  # A leaky fixture dir: a carried path, the sentinel, and (when leak) a real
  # store path whose context is discarded, so nothing depends on it.
  toyFixture =
    leak:
    pkgs.writeTextDir "run-input.json" ''
      {"carried": "${pkgs.coreutils}", "sentinel": "/nix/store/${sentinelHash}-image.tar"${pkgs.lib.optionalString leak ", \"leak\": \"${builtins.unsafeDiscardStringContext "${pkgs.hello}"}\""}}
    '';
  toyClosure =
    fixture:
    pkgs.closureInfo {
      rootPaths = [
        fixture
        pkgs.coreutils
      ];
    };
in
{

  seam-fixtures-store-path-scan-detects-leak =
    let
      clean = toyFixture false;
      leaky = toyFixture true;
    in
    pkgs.runCommand "seam-fixtures-store-path-scan-detects-leak" { } ''
      ${scan}/bin/seam-fixtures-store-path-scan ${clean} ${toyClosure clean}/store-paths
      if ${scan}/bin/seam-fixtures-store-path-scan ${leaky} ${toyClosure leaky}/store-paths 2>err; then
        echo "scan passed a fixture naming an uncarried store path" >&2
        exit 1
      fi
      grep -qF '${builtins.unsafeDiscardStringContext "${pkgs.hello}"}' err
      touch $out
    '';
}
