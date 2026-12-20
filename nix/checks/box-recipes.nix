# boxRecipes keys and paths mirror the *_DRV keys of the Launcher input
# (the run document), for an OCI and a bwrap Harness.
{
  pkgs,
  fixtures,
  ...
}:
let
  inherit (fixtures) harness bwrapHarness bwrapHarnessArgs;
  inherit (pkgs.lib) assertMsg;

  # What the document must name: boxRecipes' keys with their derivations'
  # context-discarded .drv paths, as the Launcher input carries them.
  recipesCheck =
    name: h:
    assert assertMsg (builtins.all (d: builtins.hasContext d.drvPath) (
      builtins.attrValues h.boxRecipes
    )) "${name}: boxRecipes must keep the derivations' string context";
    pkgs.runCommand "box-recipes-${name}"
      {
        nativeBuildInputs = [ pkgs.jq ];
        runDoc = h.internals.runInputDocumentFile;
        expected = builtins.toJSON (
          builtins.mapAttrs (_: d: builtins.unsafeDiscardStringContext d.drvPath) h.boxRecipes
        );
      }
      ''
        jq -S '.artifacts | with_entries(select((.key | endswith("_DRV")) and .value != ""))' "$runDoc" >actual
        echo "$expected" | jq -S . >want
        diff -u want actual || { echo "${name}: boxRecipes disagrees with the run document's non-empty *_DRV keys" >&2; exit 1; }
        touch $out
      '';

  bwrapNixInBox = import ../../lib/mkHarness.nix (bwrapHarnessArgs // { nixInBox = true; });
in
{
  box-recipes-oci = recipesCheck "oci-image" harness;
  box-recipes-bwrap = recipesCheck "store-closure" bwrapHarness;
  box-recipes-bwrap-nix-in-box = recipesCheck "store-closure-nix-in-box" bwrapNixInBox;
}
