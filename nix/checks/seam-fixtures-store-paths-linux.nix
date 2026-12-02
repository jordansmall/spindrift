# Linux-only: scans fixtures.seamFixtures, rendered off the Linux-only
# batsHarness (see linuxOnlyCheckNames in default.nix).
{ pkgs, fixtures, ... }:
let
  scan = import ./helpers/seam-fixtures-store-path-scan.nix { inherit pkgs fixtures; };
in
{
  seam-fixtures-names-no-uncarried-store-path =
    pkgs.runCommand "seam-fixtures-names-no-uncarried-store-path" { }
      ''
        ${scan}/bin/seam-fixtures-store-path-scan ${fixtures.seamFixtures} ${
          pkgs.closureInfo { rootPaths = [ fixtures.seamFixtures ]; }
        }/store-paths
        touch $out
      '';
}
