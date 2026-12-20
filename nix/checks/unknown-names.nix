# Eval-level pins that a mistyped key in mkHarness.nix's `byName` fails
# evaluation whether or not an explicit `roster` is set. An explicit `roster`
# wins over `byName`, so defaultRoster (where the validation used to live)
# never ran on that path and a typo evaluated clean. The same holds for a
# mistyped key in `defaults` and, once the document forces it, in a
# `backendRows` row (its message is pinned in connector-backend-rows).
{
  pkgs,
  fixtures,
  nixpkgs,
  system,
  ...
}:
let
  inherit (pkgs.lib) assertMsg hasInfix;
  rosterLib = import ../../lib/roster.nix { inherit (pkgs) lib; };
  defaultsKeyError = import ../../lib/defaults-key-error.nix {
    inherit (pkgs) lib;
    validKeys = [ "baseBranch" ];
  };
  roster = [
    {
      name = "worker";
      model = "m";
    }
  ];
  mkHarness =
    args:
    import ../../lib/mkHarness.nix (
      {
        inherit nixpkgs system;
        packages = p: [ p.hello ];
      }
      // args
    );
  evaluates =
    args: (builtins.tryEval (builtins.seq (mkHarness args).spindrift.drvPath "reached")).success;
  # Backend rows are only forced by the document that carries them.
  evaluatesRows =
    rows:
    (builtins.tryEval (
      builtins.seq
        (mkHarness {
          backendRows = rows;
          connectorFragments = [
            (import ../fixtures/connector-fragments-rows.nix {
              name = "fixture";
              inherit (backendRow) axes;
            })
          ];
        }).internals.runInputDocumentFile.drvPath
        true
    )).success;
  typoAgent.typo-agent.model = "m";
  typoField.worker.mode = "primary";
  backendRow = {
    module = _: "${fixtures.connectorWasm}/network.wasm";
    axes = [ "tracker" ];
    displayName = "Fixture";
    routes = [
      {
        method = "GET";
        host = "api.fixture.test";
        path = "/repos";
      }
    ];
  };
in
{
  unknown-names-by-name-typo-agent-without-roster-throws =
    assert assertMsg (
      !evaluates {
        byName = typoAgent;
      }
    ) "mkHarness.nix must throw when byName names an unknown agent";
    assert assertMsg (hasInfix "unknown agent(s) [\"typo-agent\"]" (
      rosterLib.byNameProblem typoAgent
    )) "the byName problem must name the stray agent";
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
    assert assertMsg (hasInfix "worker: [\"mode\"]" (
      rosterLib.byNameProblem typoField
    )) "the byName problem must name the stray field and its agent";
    pkgs.runCommand "unknown-names-by-name-unknown-field-with-roster-throws" { } "touch $out";

  unknown-names-valid-by-name-with-roster-evaluates =
    assert assertMsg (evaluates {
      inherit roster;
      byName.worker.model = "m";
    }) "mkHarness.nix must still evaluate a valid byName alongside an explicit roster";
    pkgs.runCommand "unknown-names-valid-by-name-with-roster-evaluates" { } "touch $out";

  unknown-names-backend-row-typo-key-throws =
    assert assertMsg (evaluatesRows {
      fixture = backendRow;
    }) "control: a well-formed backend row must evaluate";
    assert assertMsg (
      !evaluatesRows {
        fixture = backendRow // {
          credentialKnobb = "fixtureToken";
        };
      }
    ) "mkHarness.nix must throw when a backend row has an unknown key";
    pkgs.runCommand "unknown-names-backend-row-typo-key-throws" { } "touch $out";

  unknown-names-defaults-typo-key-throws =
    assert assertMsg (evaluates {
      defaults.baseBranch = "main";
    }) "control: a known defaults key must evaluate";
    assert assertMsg (
      !evaluates {
        defaults.basebranch = "main";
      }
    ) "mkHarness.nix must throw when defaults has an unknown key";
    assert assertMsg (hasInfix "basebranch" (defaultsKeyError {
      basebranch = "main";
    })) "the defaults problem must name the stray key";
    pkgs.runCommand "unknown-names-defaults-typo-key-throws" { } "touch $out";
}
