# Which packages get a generated typed knob reader (ADR 0068 decision 3).
# `present` lists a reader per registry row that declares knobs, `fixture` is
# the test-only target, and `generated` is both. `absent` lists the reader paths
# of rows that declare none, which regen deletes so a row losing its knobs
# leaves no stale file.
let
  registries = import ./row-knob-registries.nix;
  readerFile = "knobs_gen.go";
  entries = builtins.concatMap (
    registry:
    map (row: {
      dir = registry.goPackageDir row.name;
      inherit row;
      source = "${registry.source}/${row.name}.nix";
    }) registry.rows
  );
  hasKnobs = entry: (entry.row.knobs or { }) != { };
  present = map (entry: {
    path = "${entry.dir}/${readerFile}";
    package = baseNameOf entry.dir;
    inherit (entry) source;
    knobs = entry.row.knobs;
  }) (builtins.filter hasKnobs (entries registries));
  fixture = {
    path = "cmd/launcher/internal/rowknobs/fixture/${readerFile}";
    package = "fixture";
    source = "lib/row-knob-fixture.nix";
    knobs = (import ./row-knob-fixture.nix).knobs;
  };
in
{
  inherit present fixture;
  generated = present ++ [ fixture ];
  absent = map (entry: "${entry.dir}/${readerFile}") (
    builtins.filter (entry: !hasKnobs entry) (entries registries)
  );
}
