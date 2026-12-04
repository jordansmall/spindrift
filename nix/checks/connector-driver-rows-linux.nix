# Linux-only connector-driver-rows checks: they read the Box's Driver rows file,
# which mkHarness renders with the Linux twin's pkgs, so its Connector wasm is
# an aarch64-linux build (its Check row's linuxOnly).
{
  pkgs,
  config,
  fixtures,
  nixpkgs,
  system,
  ...
}:
let
  inherit (pkgs.lib) assertMsg;
  inherit
    (import ./helpers/connector-driver-rows.nix {
      inherit
        pkgs
        fixtures
        nixpkgs
        system
        ;
    })
    registry
    mkHarness
    fixtureConnector
    fixtureRow
    withRows
    claudeConnector
    claudeRow
    evaluates
    preambleEvaluates
    ;
  withFixture = mkHarness {
    driver = "fixture";
    driverRows.fixture = fixtureRow;
  };
  plain = mkHarness { };
  # The batteries rows every Harness renders, as jq array literals.
  hostedJson = builtins.toJSON registry.connectorHosted;
  withFixtureJson = builtins.toJSON ([ "fixture" ] ++ registry.connectorHosted);
in
{
  # The Box loads a Driver Connector in-process only when its wire row carries
  # the first-party mark, and mkHarness alone derives it: a row renders it iff
  # its module is the wasm the batteries flake builds under that name. A row
  # setting the attribute fails closed (tryEval cannot read the message, so the
  # unmarked controls pin that the same rows evaluate without it).
  connector-driver-rows-first-party-mark =
    let
      markedWith =
        mark:
        withRows {
          fixture = fixtureRow // {
            firstParty = mark;
          };
        };
      # The batteries row's own wasm swapped for another build, and the
      # batteries row under a name of the Consumer's choosing.
      swapped = mkHarness {
        driverRows.claude = claudeRow // {
          module = fixtureRow.module;
        };
      };
      renamed = withRows {
        renamed = claudeRow // {
          name = "renamed";
        };
      };
      claudeWasmDir = builtins.unsafeDiscardStringContext (builtins.dirOf (claudeRow.module pkgs));
      # A Connector registered as data reaches mkHarness through
      # `spindrift.connectorData`, so a claim made there meets the same row
      # validation (issue #7559). Forcing the app program's length reaches it.
      dataEvaluates =
        data:
        let
          program =
            (fixtures.connectorConsumerVia [
              ../../lib/flakeModule.nix
              (fixtures.registerData data)
            ]).apps.${system}.connectors-accept.program;
        in
        (builtins.tryEval (builtins.stringLength program)).success;
      # Handles the fixture's attrset `driver` and claude's lib-taking function
      # `driver`, as resolveDriver in lib/connector-data.nix does.
      claiming =
        data:
        data
        // {
          driver =
            lib:
            (if builtins.isFunction data.driver then data.driver lib else data.driver)
            // {
              firstParty = true;
            };
        };
    in
    assert assertMsg (evaluates (withRows {
      fixture = fixtureRow;
    })) "control: the unmarked outside row must evaluate";
    assert assertMsg (
      !(evaluates (markedWith true))
    ) "a Consumer row claiming `firstParty = true` must fail closed";
    assert assertMsg (
      !(evaluates (markedWith ../fixtures/connector))
    ) "a Consumer row claiming a path as `firstParty` must fail closed";
    assert assertMsg (
      !(evaluates (markedWith claudeWasmDir))
    ) "a Consumer row claiming a string as `firstParty` must fail closed";
    assert assertMsg (
      !(evaluates (mkHarness {
        driverRows.claude = claudeRow // {
          firstParty = true;
        };
      }))
    ) "the batteries row carrying `firstParty` must fail closed: the mark is derived, never claimed";
    assert assertMsg (dataEvaluates claudeConnector.data)
      "control: the batteries Connector registered as data must evaluate";
    assert assertMsg (
      !(dataEvaluates (claiming claudeConnector.data))
    ) "a batteries Connector registered as data claiming `firstParty` must fail closed";
    assert assertMsg (dataEvaluates fixtureConnector.data)
      "control: a third-party Connector registered as data must evaluate";
    assert assertMsg (
      !(dataEvaluates (claiming fixtureConnector.data))
    ) "a third-party Connector registered as data claiming `firstParty` must fail closed";
    assert assertMsg (preambleEvaluates (mkHarness {
      driverRows.claude = claudeRow;
    })) "control: the batteries claude row must evaluate";
    assert assertMsg (preambleEvaluates swapped)
      "control: a batteries row with another module must evaluate";
    assert assertMsg (evaluates renamed) "control: a renamed batteries row must evaluate";
    pkgs.runCommand "connector-driver-rows-first-party-mark" { nativeBuildInputs = [ pkgs.jq ]; } ''
      # The batteries claude and pi rows, which every Harness renders, are the
      # first-party rows.
      jq -e '[.[].name] == ${hostedJson} and all(.[]; .firstParty == true)' ${plain.internals.driverRowsFile}

      # The batteries row's name with a Consumer's wasm, and the batteries wasm
      # under a Consumer's name, are not first-party.
      jq -e '[.[] | select(.name == "claude")] | length == 1 and (.[0] | has("firstParty") | not)' ${swapped.internals.driverRowsFile}
      jq -e '[.[] | select(.name == "renamed")] | length == 1 and (.[0] | has("firstParty") | not)' ${renamed.internals.driverRowsFile}
      jq -e '[.drivers[] | select(.name == "renamed") | has("firstParty")] | any | not' ${renamed.internals.runInputDocumentFile}

      # A third-party Connector's row stays unmarked, in the document too.
      jq -e '[.[] | select(.name == "fixture")] | length == 1 and (.[0] | has("firstParty") | not)' ${withFixture.internals.driverRowsFile}
      jq -e '[.drivers[] | select(.name == "fixture") | has("firstParty")] | any | not' ${withFixture.internals.runInputDocumentFile}
      touch $out
    '';

  connector-driver-rows-outside-row-reaches-document-and-box =
    let
      h = withFixture.internals;
    in
    assert assertMsg (
      h.driverEntry.name == "fixture"
    ) "the Harness's own Driver must resolve through the Connector row";
    pkgs.runCommand "connector-driver-rows-outside-row-reaches-document-and-box"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        doc=${h.runInputDocumentFile}
        jq -e '[.drivers[].name] == ${withFixtureJson}' "$doc"
        wasm=$(jq -r '.drivers[0].module' "$doc")
        test -f "$wasm"
        case "$wasm" in */driver.wasm) ;; *) echo "unexpected module $wasm" >&2; exit 1 ;; esac

        line=$(grep '^DRIVER_ROWS_FILE=' ${h.driverPreambleFile})
        eval "$line"
        jq -e --arg w "$wasm" '.[0] == {name: "fixture", credentials: [{env: ["ANTHROPIC_API_KEY"], remedy: "set ANTHROPIC_API_KEY"}], sessionFlags: ["--session-id"], module: $w}
          and [.[].name] == ${withFixtureJson}' "$DRIVER_ROWS_FILE"
        touch $out
      '';

  # Issue #6799: claude's Connector row is rendered for every Consumer, with no
  # batteries wasm, marked first-party, in both the launcher input document
  # and the Box's rows file.
  # the launcher input document and the Box's rows file.
  connector-driver-rows-claude-row-always-rendered =
    let
      row = pkgs.lib.removeSuffix "\n" ''
        jq -e --arg w '${builtins.unsafeDiscardStringContext (claudeRow.module pkgs)}' '
          [.[] | select(.name == "claude")]
          | length == 1
            and (.[0] | .module == $w and .firstParty == true)'
      '';
      docRow = pkgs.lib.removeSuffix "\n" ''
        jq -e --arg w '${builtins.unsafeDiscardStringContext (claudeRow.module pkgs)}' '
          [.drivers[] | select(.name == "claude")]
          | length == 1
            and (.[0] | .module == $w and .firstParty == true)'
      '';
      other = mkHarness {
        driver = "opencode";
        defaults = fixtures.opencodeNamespacedDefaults;
      };
    in
    pkgs.runCommand "connector-driver-rows-claude-row-always-rendered"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        ${row} ${plain.internals.driverRowsFile}
        ${docRow} ${plain.internals.runInputDocumentFile}
        ${row} ${other.internals.driverRowsFile}
        ${docRow} ${other.internals.runInputDocumentFile}
        jq -e '[.[].name] == ${hostedJson}' ${plain.internals.driverRowsFile}
        grep -q '^DRIVER_ROWS_FILE=' ${plain.internals.driverPreambleFile}
        grep -q '^DRIVER_ROWS_FILE=' ${other.internals.driverPreambleFile}
        touch $out
      '';

  # Issue #6799: claude's host half is its Connector, so mkHarness needs a row
  # for it with a module that evaluates for the host, from the Consumer's
  # `driverRows` or else the batteries flake. checkConnectorRow admits a
  # core-named row without `module` (its facts equal core's) and `module` is
  # lazy, so each guard in `hostedRowOf` is reached and must still throw.
  connector-driver-rows-claude-hosted-row-needs-evaluating-module =
    let
      overridden = claudeRow // {
        module = _: "/nix/store/consumer-override-claude.wasm";
      };
    in
    assert assertMsg (evaluates (withRows {
      claude = claudeRow;
    })) "control: a claude row with a module must evaluate";
    assert assertMsg (evaluates plain)
      "control: no driverRows must fall back to the batteries flake's claude row";
    assert assertMsg (
      !(evaluates (withRows {
        claude = registry.entries.claude;
      }))
    ) "a claude row with no module must fail evaluation";
    assert assertMsg (
      !(evaluates (withRows {
        claude = claudeRow // {
          module = _: throw "claude module does not evaluate";
        };
      }))
    ) "a claude row whose module does not evaluate must fail evaluation";
    pkgs.runCommand "connector-driver-rows-claude-hosted-row-needs-evaluating-module"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        jq -e '[.[] | select(.name == "claude")]
          | length == 1 and .[0].module == "/nix/store/consumer-override-claude.wasm"' \
          ${(withRows { claude = overridden; }).internals.driverRowsFile}
        touch $out
      '';

  # Issues #6799, #6878, #6877: claude's, pi's and opencode's Connector rows
  # are always rendered, first-party, in every Harness's Box rows file and in
  # the input document. The real flake's default app (flake.nix through the
  # module) must equal the direct mirror's, which carries the same rows: the
  # app program embeds both, so dropping flake.nix's wiring changes it.
  connector-driver-rows-dogfood-pins =
    assert assertMsg (config.apps.default.program == fixtures.harness.apps.default.program)
      "flake.nix must wire the same Connector rows as the mirror: the dogfood app differs from the mirror (fixtures.harness)";
    pkgs.runCommand "connector-driver-rows-dogfood-pins" { nativeBuildInputs = [ pkgs.jq ]; } ''
      jq -e '[.[] | select(.name == "claude")]
        | length == 1 and (.[0] | .firstParty == true and has("module"))' ${fixtures.harness.internals.driverRowsFile}
      jq -e '[.[] | select(.name == "opencode")]
        | length == 1 and (.[0] | .firstParty == true and has("module"))' \
        ${fixtures.dogfoodOpencodeHarness.internals.driverRowsFile}
      jq -e '[.[] | select(.name == "pi")]
        | length == 1 and (.[0] | .firstParty == true and has("module"))' \
        ${fixtures.dogfoodPiHarness.internals.driverRowsFile}
      ${fixtures.runInputDocOf config.apps.default.program}
      jq -e '[.drivers[] | select(.name == "claude" or .name == "pi" or .name == "opencode")]
        | length == 3 and all(.[]; has("module"))' "$doc"
      touch $out
    '';
}
