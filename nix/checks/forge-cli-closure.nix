# Pins that the agent environment is the same whichever backend is selected,
# and that no backend's agent files reach a forge CLI or name a forge token,
# without a per-backend OCI image (issue #7730, keeping #6902's guarantee).
{ pkgs, fixtures, ... }:
let
  inherit (pkgs.lib)
    assertMsg
    concatStringsSep
    filterAttrs
    mapAttrsToList
    ;
  inherit (import ./helpers/forge-clis.nix pkgs.lib)
    forgeCLIs
    forgeCLIPackageRe
    forgeTokenRe
    ;
  # nonRustHarness is the github-default baseline; it also differs from the
  # backend fixtures in model defaults and imageCompressor, neither of which
  # reaches agentEnv (the compressor only reaches the image).
  baseline = fixtures.nonRustHarness;
  backends = {
    github-default = baseline;
    forgejo-tracker = fixtures.forgejoHarness;
    forgejo-forge = fixtures.forgejoForgeHarness;
    forgejo-both-axes = fixtures.forgejoBothHarness;
    jira-tracker = fixtures.jiraHarness;
  };
  drifted = builtins.attrNames (
    filterAttrs (_: h: h.internals.agentEnv.drvPath != baseline.internals.agentEnv.drvPath) backends
  );
  cliNames = concatStringsSep " -o -name " (map (n: "'${n}'") forgeCLIs);
  scan =
    label: h:
    let
      closure = pkgs.closureInfo { rootPaths = [ h.internals.agentFiles ]; };
    in
    ''
      # A scan that sees no agentFiles proves nothing.
      grep -q -- '-spindrift-agent-files$' ${closure}/store-paths || {
        echo "${label}: agentFiles is absent from its own closure; the scan is blind" >&2
        exit 1
      }
      ! grep -E -- '${forgeCLIPackageRe}' ${closure}/store-paths || {
        echo "${label}: a forge CLI package is in the agent files closure" >&2
        exit 1
      }
      for p in $(cat ${closure}/store-paths); do
        ! find "$p" -path '*/bin/*' \( -name ${cliNames} \) | grep . || {
          echo "${label}: a forge CLI binary is in the agent files closure" >&2
          exit 1
        }
      done
      # The tree itself, not its closure: dependencies may name anything.
      # Catches a CLI copied outside bin/, which the scan above misses.
      ! find ${h.internals.agentFiles} \( -type f -o -type l \) \( -name ${cliNames} \) | grep . || { echo "${label}: a forge CLI binary is in the agent files tree" >&2; exit 1; }
      ! grep -rIlwE '${forgeTokenRe}' ${h.internals.agentFiles} || {
        echo "${label}: the agent files name a forge token variable" >&2
        exit 1
      }
    '';
in
{
  box-agent-env-backend-independent =
    assert assertMsg (drifted == [ ])
      "the agent environment must not vary with backend selection (issue #6902); differs from the github default: ${concatStringsSep ", " drifted}";
    pkgs.runCommand "box-agent-env-backend-independent" { } "touch $out";

  box-agent-files-have-no-forge-cli-or-token =
    pkgs.runCommand "box-agent-files-have-no-forge-cli-or-token" { }
      ''
        ${concatStringsSep "\n" (mapAttrsToList scan backends)}
        touch $out
      '';
}
