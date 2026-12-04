# Shell snippet spliced into a check (not a check itself): exports
# SPINDRIFT_<NAME>_CONNECTOR_WASM per connectorHosted Driver, the override of
# fixturebuild.HostedConnectorWasm. Without it a test would `nix build` the
# Connector from a cwd with no flake above it (the sandbox, or a copied tree).
{ pkgs }:
pkgs.lib.concatMapStringsSep "\n" (
  name:
  "export SPINDRIFT_${pkgs.lib.toUpper name}_CONNECTOR_WASM=${
    ((import (../../../connectors + "/${name}")).lib.connector { core = import ../../../core; }).package
      pkgs
  }/${name}.wasm"
) (import ../../../lib/drivers/default.nix { inherit (pkgs) lib; }).connectorHosted
