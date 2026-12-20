# Eval-level pins that a mistyped key in mkHarness.nix's `byName` fails
# evaluation whether or not an explicit `roster` is set. An explicit `roster`
# wins over `byName`, so defaultRoster (where the validation used to live)
# never ran on that path and a typo evaluated clean.
{
  pkgs,
  nixpkgs,
  system,
  ...
}:
let
  inherit (pkgs.lib) assertMsg;
  roster = [
    {
      name = "worker";
      model = "m";
    }
  ];
  mkHarnessWith =
    args:
    (import ../../lib/mkHarness.nix (
      {
        inherit nixpkgs system;
        packages = p: [ p.hello ];
      }
      // args
    )).spindrift.drvPath;
  evaluates = args: (builtins.tryEval (builtins.seq (mkHarnessWith args) "reached")).success;
  typoAgent.typo-agent.model = "m";
  typoField.worker.mode = "primary";
in
{
  unknown-names-by-name-typo-agent-without-roster-throws =
    assert assertMsg (
      !evaluates {
        byName = typoAgent;
      }
    ) "mkHarness.nix must throw when byName names an unknown agent";
    pkgs.runCommand "unknown-names-by-name-typo-agent-without-roster-throws" { } "touch $out";

  unknown-names-by-name-typo-agent-with-roster-throws =
    assert assertMsg (
      !evaluates {
        inherit roster;
        byName = typoAgent;
      }
    ) "mkHarness.nix must throw when byName names an unknown agent, even with an explicit roster";
    pkgs.runCommand "unknown-names-by-name-typo-agent-with-roster-throws" { } "touch $out";

  unknown-names-by-name-unknown-field-with-roster-throws =
    assert assertMsg (
      !evaluates {
        inherit roster;
        byName = typoField;
      }
    ) "mkHarness.nix must throw when byName has an unknown field, even with an explicit roster";
    pkgs.runCommand "unknown-names-by-name-unknown-field-with-roster-throws" { } "touch $out";

  unknown-names-valid-by-name-with-roster-evaluates =
    assert assertMsg (evaluates {
      inherit roster;
      byName.worker.model = "m";
    }) "mkHarness.nix must still evaluate a valid byName alongside an explicit roster";
    pkgs.runCommand "unknown-names-valid-by-name-with-roster-evaluates" { } "touch $out";
}
