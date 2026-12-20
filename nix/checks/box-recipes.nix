# boxRecipes keys and paths mirror the *_DRV keys of the Launcher input
# (the run document), for an OCI and a bwrap Harness.
# A darwin system evaluates the same recipes without building them.
{
  pkgs,
  fixtures,
  ...
}:
let
  inherit (fixtures)
    harness
    bwrapHarness
    bwrapHarnessArgs
    dogfoodHarnessArgs
    ;
  inherit (pkgs.lib) assertMsg;

  # What the document must name: boxRecipes' keys with their derivations'
  # context-discarded .drv paths, as the Launcher input carries them.
  recipesCheck =
    h: name:
    assert assertMsg (builtins.all pkgs.lib.isDerivation (
      builtins.attrValues h.boxRecipes
    )) "${name}: every boxRecipes value must be a derivation";
    pkgs.runCommand name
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

  # A darwin Consumer evaluates boxRecipes without building anything: the
  # recipes are the Linux twin's derivations, so only their .drv paths are
  # forced, and they equal the Linux harness's.
  darwinCheck =
    args: name:
    let
      darwin = import ../../lib/mkHarness.nix (args // { system = "x86_64-darwin"; });
      linux = import ../../lib/mkHarness.nix (args // { system = "x86_64-linux"; });
      drvPaths = h: builtins.mapAttrs (_: d: d.drvPath) h.boxRecipes;
    in
    assert assertMsg (
      drvPaths darwin == drvPaths linux
    ) "${name}: boxRecipes on a darwin system must be its Linux twin's recipes";
    pkgs.runCommand name { } "touch $out";

  bwrapNixInBox = import ../../lib/mkHarness.nix (bwrapHarnessArgs // { nixInBox = true; });
in
# Each check's derivation is named for its attr, so a failure names the attr.
builtins.mapAttrs (name: mk: mk name) {
  box-recipes-oci = recipesCheck harness;
  box-recipes-bwrap = recipesCheck bwrapHarness;
  box-recipes-bwrap-nix-in-box = recipesCheck bwrapNixInBox;
  box-recipes-darwin-oci = darwinCheck dogfoodHarnessArgs;
  box-recipes-darwin-bwrap = darwinCheck bwrapHarnessArgs;
}
