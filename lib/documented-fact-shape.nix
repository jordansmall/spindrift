# documentedFactRow in nix/regen-artifacts.nix runs every row through checkRow,
# and nix/checks/regen-clean.nix drives its reject cases through that same
# function, so the marker-shape contract and its tests cannot drift (issue #2948).
# nix/regen.nix matches awk records, which carry no trailing newline, against
# the markers; documentedFactRow in nix/regen-artifacts.nix strips beginMarker's
# newline, so a wrong shape below truncates the doc to EOF.
let
  hasSuffix =
    suffix: s:
    let
      lenS = builtins.stringLength s;
      lenSuffix = builtins.stringLength suffix;
    in
    lenS >= lenSuffix && builtins.substring (lenS - lenSuffix) lenSuffix s == suffix;
  # Closed so a misspelled optional key (postSplise) fails evaluation instead
  # of reading as absent, which would skip gofmt and write unformatted Go.
  knownKeys = [
    "name"
    "docPath"
    "blockName"
    "sourceDesc"
    "beginMarker"
    "endMarker"
    "generated"
    "postSplice"
  ];
in
rec {
  assertKnownKeys =
    row:
    let
      unknown = builtins.filter (k: !(builtins.elem k knownKeys)) (builtins.attrNames row);
    in
    if unknown != [ ] then
      throw "documented-facts row '${row.name}': unknown key(s) ${builtins.concatStringsSep ", " unknown}; allowed: ${builtins.concatStringsSep ", " knownKeys}"
    else
      row;

  assertMarkerShape =
    row:
    if !(hasSuffix "\n" row.beginMarker) then
      throw "documented-facts row '${row.name}': beginMarker must end with a trailing newline, or nix/regen.nix's write_between silently truncates the doc after this marker"
    else if hasSuffix "\n" row.endMarker then
      throw "documented-facts row '${row.name}': endMarker must not end with a trailing newline, or nix/regen.nix's write_between silently truncates the doc after this marker"
    else if !(hasSuffix "\n" row.generated) then
      throw "documented-facts row '${row.name}': generated must end with a trailing newline, or nix/regen.nix's write_between glues the end marker onto generated's last line and silently truncates the doc after this marker"
    else
      row;

  checkRow = row: assertMarkerShape (assertKnownKeys row);
}
