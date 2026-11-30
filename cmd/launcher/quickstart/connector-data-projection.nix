# The JSON-safe part of a Connector's `connectorData` that the wizard reads
# (thirdparty.go's connectorProjection): `module`, `driver` and `fragments` are
# functions or paths, so `backend` stands for whether `module` is set.
# nix/checks/quickstart-golden.nix applies this same function to the fixture
# Connector and compares the result with testdata/fixture-connector-data.json.
d:
let
  knob = k: {
    env = k.env or "";
    secret = k.secret or false;
    default = k.default or null;
    doc = k.doc or "";
  };
in
{
  name = d.name;
  displayName = d.displayName or "";
  axes = d.axes or [ ];
  backend = d ? module;
  routes = d.routes or [ ];
  scheme = d.scheme or "bearer";
  identity = d.identity or "";
  base = d.base or "";
  gitRemote = d.gitRemote or "";
  knobs = builtins.mapAttrs (_: knob) (d.knobs or { });
}
