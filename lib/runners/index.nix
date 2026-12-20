# Derives the runtime enum and the runtime-to-row lookup from the runner rows
# (lib/runners/default.nix). `rows` is an argument only so
# nix/checks/schema-drift.nix and nix/checks/runner-unhonoured.nix can feed it
# a malformed row set. A runtime listed by two rows, an unknown artifact, or a
# network mode outside the NETWORK_MODE enum throws when `rows`, `runtimes`, or
# `forRuntime` is forced, so a bad family never reaches the enum, the harness,
# or the generated Go. A malformed `unhonoured` declaration throws only when
# `unhonoured` itself is forced.
{
  rows ? import ./default.nix,
}:
let
  artifacts = [
    "oci-image"
    "store-closure"
  ];
  networkModes = (import ../env-schema.nix).networkMode.choices;
  runtimes = builtins.concatMap (r: r.runtimes) rows;
  duplicates = builtins.filter (
    rt: builtins.length (builtins.filter (x: x == rt) runtimes) > 1
  ) runtimes;
  badArtifacts = builtins.filter (r: !(builtins.elem r.artifact artifacts)) rows;
  badNetworkModes = builtins.filter (
    r: !(builtins.all (m: builtins.elem m networkModes) r.networkModes)
  ) rows;
  knobKeys = r: builtins.attrNames (r.knobs or { });
  defaultsOf = map (k: "defaults.${k}");
  otherKnobs =
    row: defaultsOf (builtins.concatMap knobKeys (builtins.filter (o: o.name != row.name) rows));
  # Why a row's `unhonoured` declaration is malformed, or null.
  unhonouredProblem =
    row: others:
    let
      u = row.unhonoured;
      perRuntime = builtins.attrNames u.networkModes;
      badRuntime = builtins.filter (rt: !(builtins.elem rt row.runtimes)) perRuntime;
      badMode = builtins.concatMap (
        rt: builtins.filter (m: !(builtins.elem m row.networkModes)) u.networkModes.${rt}
      ) perRuntime;
      copied = builtins.filter (s: builtins.elem s others) u.settings;
      own = builtins.filter (s: builtins.elem s u.settings) (defaultsOf (knobKeys row));
    in
    if badRuntime != [ ] then
      "lists unhonoured network modes for runtime ${builtins.head badRuntime}, which the row does not run"
    else if badMode != [ ] then
      "marks network mode \"${builtins.head badMode}\" unhonoured, but does not list it in networkModes"
    else if copied != [ ] then
      "hand-declares ${builtins.head copied}, which is derived from the other rows' knobs"
    else if own != [ ] then
      "lists its own knob ${builtins.head own} as unhonoured, but the row honours it"
    else
      null;
  unhonoured = builtins.listToAttrs (
    map (row: {
      inherit (row) name;
      value =
        let
          others = otherKnobs row;
          problem = unhonouredProblem row others;
        in
        if problem != null then
          throw "lib/runners: runner row ${row.name} ${problem}"
        else
          {
            settings = row.unhonoured.settings ++ others;
            inherit (row.unhonoured) networkModes;
          };
    }) rows
  );
  checkedRows =
    if duplicates != [ ] then
      throw "lib/runners: runtime ${builtins.head duplicates} is listed by more than one runner row"
    else if badArtifacts != [ ] then
      let
        bad = builtins.head badArtifacts;
      in
      throw "lib/runners: runner row ${bad.name} has artifact \"${bad.artifact}\", expected one of: ${builtins.concatStringsSep ", " artifacts}"
    else if badNetworkModes != [ ] then
      let
        bad = builtins.head badNetworkModes;
        badMode = builtins.head (builtins.filter (m: !(builtins.elem m networkModes)) bad.networkModes);
      in
      throw "lib/runners: runner row ${bad.name} has network mode \"${badMode}\", expected one of: ${builtins.concatStringsSep ", " networkModes}"
    else
      rows;
  checkedRuntimes = builtins.seq checkedRows runtimes;
in
{
  # cmd/launcher/internal/runner/family.go's CheckNetworkMode builds the same
  # text for the launch gate, so change both together.
  unsupportedNetworkModeMessage =
    row: mode:
    "NETWORK_MODE=${mode} is unsupported on runner family ${row.name}, which supports: ${builtins.concatStringsSep ", " row.networkModes}";
  inherit networkModes;
  rows = checkedRows;
  # Per family: the settings it ignores (its own declaration plus every knob
  # another row owns) and the network modes a runtime accepts but renders
  # without effect.
  unhonoured = builtins.seq checkedRows unhonoured;
  runtimes = checkedRuntimes;
  # What mkHarness's `runtime` argument defaults to.
  defaultRuntime = builtins.head checkedRuntimes;
  forRuntime =
    runtime:
    let
      matches = builtins.filter (r: builtins.elem runtime r.runtimes) checkedRows;
    in
    if matches == [ ] then
      throw "lib/runners: no runner row lists runtime ${runtime}"
    else
      builtins.head matches;
}
