# The connectorname Connector as data. Core turns this into the
# `spindrift.connectors.connectorname` row, confined to the Route table in
# ./routes.nix. The row authorizes with a Bearer token, the default `scheme`.
{ core }:
{
  name = "connectorname";
  module = pkgs: "${import ./package.nix { inherit pkgs core; }}/connectorname.wasm";
  routes = import ./routes.nix;
  axes = [ "forge" ];
  displayName = "connectorname";
  # The base is not a secret, so any env-schema knob may carry it; the
  # Connector's own keeps it beside its token.
  base = "connectornameConnectorBaseURL";
  # Core derives the clone URL from the forge's base URL; a forge on a fixed
  # host declares a literal `https://host` origin instead.
  gitRemote = "connectornameConnectorBaseURL";
  # Dedicated knobs, not a core token: the Connector is untrusted wasm, so a
  # core secret must never reach it. The row names no `credential`: core
  # derives CONNECTORNAME_TOKEN from the row name.
  knobs = {
    connectornameConnectorToken = {
      env = "CONNECTORNAME_TOKEN";
      group = "dispatch";
      secret = true;
      doc = "API token the connectorname Connector's backend row authorizes its calls with, the credential core derives from the row name; host-only, never reaches the Box; read on every run whose CODE_FORGE is connectorname";
      flakeOption = false;
      boxEnv = false;
    };
    connectornameConnectorBaseURL = {
      env = "SPINDRIFT_CONNECTORNAME_CONNECTOR_BASE_URL";
      group = "dispatch";
      doc = "https base URL of the forge the connectorname Connector talks to; the `{base}` host of its Routes resolves from it; host-only, never reaches the Box; read on every run whose CODE_FORGE is connectorname";
      flakeOption = false;
      boxEnv = false;
    };
  };
  # The forge-axis prompt fragments.
  fragments = import ./fragments.nix;
}
