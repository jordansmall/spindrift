# The first-party Connectors' own knob declarations, read from their registered
# data so a generated artifact never restates a Connector's env name or doc.
# Only Connectors that declare a `backend` row are kept. The reader never
# applies `module` or forces a function `driver`, so it works against the stub
# `{ }` core.
{ lib }:
let
  stubCore = { };
  connectorData = import ../lib/connector-data.nix;
  # One entry per Connector: { <name> = { knobs; backend; ... }; }.
  connectorRows = map (
    dir: connectorData.rowsOf lib ((import dir).lib.connector { core = stubCore; })
  ) (import ./connector-dirs.nix);
  rows = lib.foldl' (acc: r: acc // r) { } connectorRows;
  backendRows = lib.filterAttrs (_: r: r ? backend) rows;
in
{
  # Connector name -> its module row (`{ knobs; backend; ... }`), backend Connectors only.
  rows = backendRows;
}
