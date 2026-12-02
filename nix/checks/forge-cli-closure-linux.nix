# Linux-only: closure-scans each backend's agentFiles, which mkHarness renders
# with the Linux twin's pkgs, so a darwin build demands a Linux builder (see
# linuxOnlyCheckNames in default.nix).
{ pkgs, fixtures, ... }:
let
  inherit (pkgs.lib) concatStringsSep mapAttrsToList;
  inherit (import ./helpers/forge-clis.nix pkgs.lib)
    forgeCLIs
    forgeCLIPackageRe
    forgeTokenRe
    ;
  inherit (import ./helpers/backend-harnesses.nix fixtures) backends;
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
  box-agent-files-have-no-forge-cli-or-token =
    pkgs.runCommand "box-agent-files-have-no-forge-cli-or-token" { }
      ''
        ${concatStringsSep "\n" (mapAttrsToList scan backends)}
        touch $out
      '';
}
