# The pi Connector as data: core turns it into the `spindrift.connectors.pi`
# row. The pi Driver's knobs stay in core.
{ core }:
{
  name = "pi";
  driver = lib: import ./row.nix { inherit core lib; };
}
