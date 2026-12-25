# The rendered artifacts the Go seam tests (issue #4280) read as fixtures: a
# pure copy of what the bats harness renders, plus the nix-checks skill (out
# of the Go check sandbox's relative reach) and each Driver's baked
# agent-files tree. regen renders the names from nix/seam-fixture-files.nix
# into cmd/launcher/internal/seamtest/fixtures.json. No "code-comments" fixture:
# that policy is inlined into the prompts (#3505).
# Store paths the fixtures name but do not carry (the run-input docs discard
# their artifacts' context) are rewritten to the zero-hash sentinel: a Box
# (sandbox=false) sees the whole store and CI's sandbox does not, so a real
# path passes in one and breaks in the other (issue #7082). A seam test
# needing an artifact supplies its own through its input document.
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
