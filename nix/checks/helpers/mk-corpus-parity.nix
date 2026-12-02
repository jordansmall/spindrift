# Shared machinery behind the Nix half of a case file shared with a Go test
# (awake-window, research-verdicts, issue-route, driverrows primary-cases).
# A row may omit `error` only when the call sets `errorOptional`; primary-cases
# does, since it rejects by rule id, not by a thrown error. tryEval exposes only
# success/failure, never a thrown message's text, so an error row's message is
# asserted Go-side only. A row marked goOnly needs something Nix cannot do and is
# skipped here.
{ lib }:
{
  # The check's attr name, used as the assert-message prefix.
  name,
  file,
  # How the assert message names the Nix function under test.
  subject,
  parse,
  want ? row: row.want,
  # Reads a row without `error` as an accepting row; off so a row that forgot it
  # still fails eval.
  errorOptional ? false,
}:
body:
let
  corpus = builtins.fromJSON (builtins.readFile file);
  rows = builtins.filter (row: !(row ? goOnly)) corpus;
  agrees =
    row:
    let
      out = builtins.tryEval (
        let
          v = parse row.input;
        in
        builtins.deepSeq v v
      );
    in
    if (if errorOptional then row.error or "" else row.error) == "" then
      out.success && out.value == want row
    else
      !out.success;
  mismatched = builtins.filter (row: !(agrees row)) rows;
in
assert lib.assertMsg (rows != [ ]) "${name}: the corpus is empty";
assert lib.assertMsg (mismatched == [ ])
  "${name}: ${subject} diverges from the shared corpus for row(s) ${
    builtins.concatStringsSep ", " (map (r: r.name) mismatched)
  }";
body
