# BOX_FORGE_AND_ISSUE_ACCESS is single-valued read-only (issue #6901): an
# explicit read-only builds, and so does the default. Its removed choices are
# covered by removed-surfaces.nix.
{
  pkgs,
  fixtures,
  nixpkgs,
  system,
  flake-parts,
  ...
}:
let
  inherit (pkgs.lib) assertMsg;
  knob = "BOX_FORGE_AND_ISSUE_ACCESS";
  mkHarnessWith =
    access:
    import ../../lib/mkHarness.nix {
      inherit nixpkgs system;
      packages = p: [ p.hello ];
      defaults.boxForgeAndIssueAccess = access;
    };
  defaulted = fixtures.minimalDirect.internals;

  # The flake outputs expose no `internals`, so read the run input document
  # the published `spindrift` wrapper points at.
  consumerWith =
    spindrift:
    (flake-parts.lib.mkFlake
      {
        inputs = {
          inherit nixpkgs;
          self.outPath = ../../.;
        };
      }
      {
        systems = [ system ];
        imports = [ ../../lib/flakeModule.nix ];
        perSystem.spindrift = {
          infra.image.packages = p: [ p.hello ];
        }
        // spindrift;
      }
    ).packages.${system}.spindrift;

  # Every forge, with the knob unset and a tracker its read-only capability
  # gate accepts (issue #6899).
  unsetPairs = {
    github = {
      codeForge = "github";
      issueTracker = "github";
    };
    forgejo = {
      codeForge = "forgejo";
      issueTracker = "forgejo";
    };
    local = {
      codeForge = "local";
      issueTracker = "local";
    };
    git = {
      codeForge = "git";
      issueTracker = "github";
    };
  };
  unsetInternals = builtins.mapAttrs (
    _: defaults:
    (import ../../lib/mkHarness.nix {
      inherit nixpkgs system defaults;
      packages = p: [ p.hello ];
    }).internals
  ) unsetPairs;

  # The run input document the published wrapper points at, as a store path.
  flakeDocument =
    spindrift:
    pkgs.runCommand "box-access-flake-option-document"
      {
        spindriftPkg = consumerWith spindrift;
      }
      ''
        grep -o '/nix/store/[^ ]*launcher-run-input.json' "$spindriftPkg/bin/spindrift" > $out
      '';
in
{
  box-access-default-is-read-only =
    assert assertMsg (
      (mkHarnessWith "read-only") ? spindrift
    ) "an explicit read-only must build, since it is the one valid value";
    pkgs.runCommand "box-access-default-is-read-only" { nativeBuildInputs = [ pkgs.jq ]; } ''
      jq -e --arg k ${knob} '.settings[$k] == "read-only"' ${defaulted.runInputDocumentFile}
      touch $out
    '';

  box-access-unset-is-read-only-on-every-forge =
    let
      names = builtins.attrNames unsetPairs;
    in
    pkgs.runCommand "box-access-unset-is-read-only-on-every-forge" { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        ${builtins.concatStringsSep "\n" (
          map (n: ''
            jq -e --arg k ${knob} --arg f ${unsetPairs.${n}.codeForge} \
              '.settings[$k] == "read-only" and .settings.CODE_FORGE == $f' \
              ${unsetInternals.${n}.runInputDocumentFile}
          '') names
        )}
        touch $out
      '';

  # The flake option reaches the document.
  box-access-flake-option-reaches-document =
    let
      unset = flakeDocument { };
      explicit = flakeDocument { forge.boxAccess = "read-only"; };
    in
    pkgs.runCommand "box-access-flake-option-reaches-document" { nativeBuildInputs = [ pkgs.jq ]; } ''
      jq -e --arg k ${knob} '.settings[$k] == "read-only"' "$(cat ${unset})"
      jq -e --arg k ${knob} '.settings[$k] == "read-only"' "$(cat ${explicit})"
      touch $out
    '';
}
