# The opencode Connector as data: core turns it into the
# `spindrift.connectors.opencode` row. The Connector is opencode's only host
# half: the row (./row.nix) is core's own row plus `module` (the wasm), and is
# neither `shadow` nor `primary`. The Driver's in-box half, credential rules
# and knobs stay in core.
{ core }:
{
  name = "opencode";
  driver = lib: import ./row.nix { inherit core lib; };
}
