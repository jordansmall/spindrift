# True iff every needle sits on one comment line or across two adjacent ones:
# a rewrap splits a pointer comment across at most two lines. Matching the
# joined block let the names sit in unrelated sentences and still pass.
{ lib }:
needles: lines:
let
  n = builtins.length lines;
  windows =
    if n == 0 then
      [ ]
    else if n == 1 then
      [ lines ]
    else
      builtins.genList (i: [
        (builtins.elemAt lines i)
        (builtins.elemAt lines (i + 1))
      ]) (n - 1);
  hasAll =
    w:
    let
      text = lib.concatStringsSep "\n" w;
    in
    builtins.all (needle: lib.hasInfix needle text) needles;
in
builtins.any hasAll windows
