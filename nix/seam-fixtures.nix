# The rendered artifacts the Go seam tests read as fixtures: a pure copy of what
# the bats harness renders, plus the nix-checks skill and each Driver's baked
# agent-files tree. Store paths the fixtures name but do not carry are rewritten
# to the zero-hash sentinel: a Box sees the whole store and CI's sandbox does
# not, so a real path would pass in one and break in the other.
{
  pkgs,
  batsHarness,
  dockerHarness,
  bwrapHarness,
  butlerHarness,
  opencodeHarness,
}:
let
  inherit (batsHarness) internals;
  sentinelHash = "00000000000000000000000000000000";
  storePathRegex = "/nix/store/[0-9a-z]{32}-[0-9a-zA-Z+._?=-]+";
  files = import ./seam-fixture-files.nix {
    inherit
      pkgs
      internals
      dockerHarness
      bwrapHarness
      butlerHarness
      opencodeHarness
      ;
  };
in
pkgs.runCommand "seam-fixtures"
  {
    passthru = {
      inherit files sentinelHash storePathRegex;
    };
  }
  ''
    mkdir -p $out
    ${pkgs.lib.concatStringsSep "\n" (
      pkgs.lib.mapAttrsToList (name: path: "cp -r ${path} $out/${name}") files
    )}
    chmod -R u+w $out
    grep -rhoaE '${storePathRegex}' $out | sort -u \
      | { grep -vxFf ${
        pkgs.closureInfo { rootPaths = builtins.attrValues files; }
      }/store-paths || true; } \
      | sed -E 's|^/nix/store/([0-9a-z]{32})-.*|s#/nix/store/\1-#/nix/store/${sentinelHash}-#g|' \
      >rewrite.sed
    grep -rlaZE '/nix/store/[0-9a-z]{32}-' $out | xargs -0r sed -i -f rewrite.sed
  ''
