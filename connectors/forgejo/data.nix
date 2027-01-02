# The forgejo Connector as data: core turns it into the
# `spindrift.connectors.forgejo` row, confined to ./routes.nix. It is both the
# Code Forge and the issue tracker, so the row refuses `primary`.
{ core }:
{
  name = "forgejo";
  module = pkgs: "${import ./package.nix { inherit pkgs core; }}/forgejo.wasm";
  routes = import ./routes.nix;
  # Core's FORGEJO_TOKEN, which a row may name for its own backend: the host
  # attaches it, so the untrusted wasm never holds it.
  credential = "forgejoToken";
  # The instance URL is the core FORGEJO_BASE_URL knob; the base is not a
  # secret, so a core knob may carry it.
  base = "forgejoBaseURL";
  # Core derives the clone URL from the same instance URL.
  gitRemote = "forgejoBaseURL";
  # The tracker- and forge-axis prompt fragments.
  fragments = import ./fragments.nix;
}
