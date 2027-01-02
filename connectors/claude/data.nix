# The claude Connector as data: core turns it into the
# `spindrift.connectors.claude` row. The claude Driver's knobs stay in core.
{ core }:
{
  name = "claude";
  driver = lib: import ./row.nix { inherit core lib; };
}
