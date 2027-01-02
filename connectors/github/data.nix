# The github Connector as data (ADR 0073): core turns it into the
# `spindrift.connectors.github` row, confined to ./routes.nix. It is github's
# only tracker and forge, so the row refuses `shadow` and `primary`.
{ core }:
{
  name = "github";
  module = pkgs: "${import ./package.nix { inherit pkgs core; }}/github.wasm";
  routes = import ./routes.nix;
  # Core's GH_TOKEN, which the row's own backend may name
  # (lib/connector-names.nix): the host attaches it, so the untrusted wasm
  # never holds it.
  credential = "ghToken";
  # Git and the web live on github.com while the Routes name api.github.com;
  # the GH_HOST rule still refuses any other host.
  gitRemote = "https://github.com";
}
