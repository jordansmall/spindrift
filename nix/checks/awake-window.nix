# Eval-level pins for lib/awake-window.nix (issue #3542), mirroring
# cmd/launcher/internal/daemon/awake.go's ParseWindow. The cases live in
# cmd/launcher/internal/daemon/testdata/awake-window-cases.json, shared with
# the Go test TestParseWindow_Corpus (see helpers/mk-corpus-parity.nix).
{ pkgs, corpusParity, ... }:
let
  aw = import ../../lib/awake-window.nix;
in
{
  awake-window-parse-cases = corpusParity {
    name = "awake-window-parse-cases";
    file = ../../cmd/launcher/internal/daemon/testdata/awake-window-cases.json;
    subject = "lib/awake-window.nix's parse";
    parse = aw.parse;
  } (pkgs.runCommand "awake-window-parse-cases" { } "touch $out");
}
