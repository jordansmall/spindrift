# Shared machinery behind the Nix half of a case file shared with a Go test.
# Every row carries `error`, but tryEval exposes only success or failure, so
# an error row's message is asserted Go-side only. A goOnly row is skipped.
{ lib }:
{
  # The check's attr name, used as the assert-message prefix.
  name,
  file,
  # How the assert message names the Nix function under test.
  subject,
  parse,
  want ? row: row.want,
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
    if row.error == "" then out.success && out.value == want row else !out.success;
  mismatched = builtins.filter (row: !(agrees row)) rows;
in
assert lib.assertMsg (rows != [ ]) "${name}: the corpus is empty";
assert lib.assertMsg (mismatched == [ ])
  "${name}: ${subject} diverges from the shared corpus for row(s) ${
    builtins.concatStringsSep ", " (map (r: r.name) mismatched)
  }";
body
