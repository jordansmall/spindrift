# Shell snippet, not a check: exports SPINDRIFT_<NAME>_CONNECTOR_WASM per
# connectorHosted Driver, so a test does not `nix build` the Connector from a
# cwd with no flake above it (the sandbox, or a copied tree).
{ pkgs }:
pkgs.lib.concatMapStringsSep "\n" (
  name:
  "export SPINDRIFT_${pkgs.lib.toUpper name}_CONNECTOR_WASM=${
    ((import (../../../connectors + "/${name}")).lib.connector { core = import ../../../core; }).package
      pkgs
  }/${name}.wasm"
) (import ../../../lib/drivers/default.nix { inherit (pkgs) lib; }).connectorHosted
