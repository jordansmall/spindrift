# Dev wrapper: `nix run .#connector-dev -- <connector> <nix-args>` runs nix in a
# Connector subflake with core overridden to this checkout. `nix` is
# deliberately not a runtimeInput, as in gate.nix: it drives the caller's own
# nix. new-connector is one so a Connector template is generated from this
# checkout's templates.
{ pkgs }:
pkgs.writeShellApplication {
  name = "connector-dev";
  runtimeInputs = [
    pkgs.git
    pkgs.coreutils
    (import ./new-connector.nix { inherit pkgs; })
  ];
  text = builtins.readFile ./connector-dev.sh;
}
