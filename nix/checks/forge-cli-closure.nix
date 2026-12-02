# Pins that the agent environment is the same whichever backend is selected,
# and that no backend's agent files reach a forge CLI or name a forge token
# (the latter in forge-cli-closure-linux.nix), without a per-backend OCI image
# (issue #7730, keeping #6902's guarantee).
{ pkgs, fixtures, ... }:
let
  inherit (pkgs.lib) assertMsg concatStringsSep filterAttrs;
  inherit (import ./helpers/backend-harnesses.nix fixtures) baseline backends;
  drifted = builtins.attrNames (
    filterAttrs (_: h: h.internals.agentEnv.drvPath != baseline.internals.agentEnv.drvPath) backends
  );
in
{
  box-agent-env-backend-independent =
    assert assertMsg (drifted == [ ])
      "the agent environment must not vary with backend selection (issue #6902); differs from the github default: ${concatStringsSep ", " drifted}";
    pkgs.runCommand "box-agent-env-backend-independent" { } "touch $out";

}
