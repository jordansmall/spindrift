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
    shadowOn
    opencodeRow
    opencodeDefaults
    opencodeConnectorModule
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
  # The dogfood's primary Connectors are Drivers, named in mkHarness's
  # `primaryDrivers`; a backend row carries no `primary` (issue #7456).
  driverPrimaries = fixtures.dogfoodDriverPrimaries;
  shadowOther = mkHarness {
    driver = "fixture";
    driverRows = {
      opencode = opencodeRow;
      fixture = fixtureRow;
    };
    shadowDrivers = [ "opencode" ];
  };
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

  # Issue #6797: shadow mode. A Connector row naming a core Driver and carrying
  # a `module` can ask for its wasm to replay each Pass log beside the native
  # Strategy, which stays authoritative. Only the Box sees the shadow row.
  connector-driver-rows-shadow-reaches-box-only =
    let
      on = shadowOn.internals;
      facts = pkgs.writeText "opencode-facts.json" (
        builtins.toJSON (registry.descriptorFacts registry.entries.opencode)
      );
    in
    pkgs.runCommand "connector-driver-rows-shadow-reaches-box-only" { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        line=$(grep '^DRIVER_ROWS_FILE=' ${on.driverPreambleFile})
        eval "$line"
        # claude's and pi's always-rendered rows precede the shadow row.
        jq -e --slurpfile facts ${facts} '
          [.[].name] == ["claude", "pi", "opencode"]
          and (.[2] | .shadow == true
            and (.module | endswith("/driver.wasm"))
            and (has("firstParty") | not)
            and (del(.module, .shadow)) == $facts[0])
          and (.[0] | has("shadow") | not)
        ' "$DRIVER_ROWS_FILE"
        test -f "$(jq -r '.[2].module' "$DRIVER_ROWS_FILE")"

        # The host never runs the shadow, so its document carries the hosted rows
        # only.
        jq -e '[.drivers[].name] == ${hostedJson}' ${on.runInputDocumentFile}
        touch $out
      '';

  # opencode is shadowed but the Harness runs the fixture Driver: its rows file
  # carries no shadow row, so the image never bakes the shadowed wasm.
  connector-driver-rows-shadow-only-for-selected-driver =
    pkgs.runCommand "connector-driver-rows-shadow-only-for-selected-driver"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        jq -e '[.[].name] == ${withFixtureJson} and all(.[]; has("shadow") | not)' \
          ${shadowOther.internals.driverRowsFile}
        touch $out
      '';

  # Issue #6799: claude's Connector row is rendered for every Consumer, with no
  # `driverRows` at all and whichever Driver is selected. The row is the
  # batteries wasm, marked first-party, and neither shadow nor primary, in both
  # the launcher input document and the Box's rows file.
  connector-driver-rows-claude-row-always-rendered =
    let
      row = pkgs.lib.removeSuffix "\n" ''
        jq -e --arg w '${builtins.unsafeDiscardStringContext (claudeRow.module pkgs)}' '
          [.[] | select(.name == "claude")]
          | length == 1
            and (.[0] | .module == $w and .firstParty == true
              and (has("shadow") | not) and (has("primary") | not))'
      '';
      docRow = pkgs.lib.removeSuffix "\n" ''
        jq -e --arg w '${builtins.unsafeDiscardStringContext (claudeRow.module pkgs)}' '
          [.drivers[] | select(.name == "claude")]
          | length == 1
            and (.[0] | .module == $w and .firstParty == true
              and (has("shadow") | not) and (has("primary") | not))'
      '';
      other = mkHarness {
        driver = "opencode";
        defaults = opencodeDefaults;
      };
    in
    pkgs.runCommand "connector-driver-rows-claude-row-always-rendered"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        ${row} ${plain.internals.driverRowsFile}
        ${docRow} ${plain.internals.runInputDocumentFile}
        ${row} ${other.internals.driverRowsFile}
        ${docRow} ${other.internals.runInputDocumentFile}
        jq -e '[.[].name] | sort == ["claude", "pi"]' ${plain.internals.driverRowsFile}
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

  # Issues #6797, #6799, #6810, #6874, #6876, #6888, #6998, #6999, #7000,
  # #7001, #6878: the dogfood runs no backend as primary (github has no native adapter
  # left), shadows nothing and runs opencode as primary; claude's and pi's
  # Connector rows are always rendered but, with no native Strategy, are neither
  # shadow nor primary. The real flake's default app (flake.nix's
  # `spindrift.connectors` through the module) must equal the direct mirror's,
  # whose Box rows file and input document carry `primary` on the primaries
  # only; the default Harness carries no `shadow`, and the opencode
  # Harness carries `primary` on its own row. The app program embeds both,
  # so dropping flake.nix's wiring changes it. The mirror alone would not
  # notice: it reads the nix/dogfood-*.nix lists itself.
  connector-driver-rows-dogfood-pins =
    assert assertMsg (config.apps.default.program == fixtures.harness.apps.default.program)
      "flake.nix must wire the nix/dogfood-shadow.nix and nix/dogfood-primary.nix Connectors: the dogfood app differs from the mirror (fixtures.harness)";
    pkgs.runCommand "connector-driver-rows-dogfood-pins" { nativeBuildInputs = [ pkgs.jq ]; } ''
      jq -e --argjson names '${builtins.toJSON driverPrimaries}' '
        all(.[]; has("shadow") | not)
          and ([.[] | select(.name as $n | $names | index($n))] as $rows
            | ($rows | length) == ($names | length)
              and all($rows[]; .primary == true and .firstParty == true and has("module")))
      ' ${fixtures.harness.internals.driverRowsFile}
      jq -e '[.[] | select(.name == "claude")]
        | length == 1 and (.[0] | .firstParty == true and has("module")
          and (has("shadow") | not) and (has("primary") | not))' ${fixtures.harness.internals.driverRowsFile}
      jq -e '[.[] | select(.name == "opencode")]
        | length == 1 and (.[0] | .primary == true and .firstParty == true and has("module")
          and (has("shadow") | not))' \
        ${fixtures.dogfoodOpencodeHarness.internals.driverRowsFile}
      jq -e '[.[] | select(.name == "pi")]
        | length == 1 and (.[0] | .firstParty == true and has("module")
          and (has("shadow") | not) and (has("primary") | not))' \
        ${fixtures.dogfoodPiHarness.internals.driverRowsFile}
      ${fixtures.runInputDocOf config.apps.default.program}
      jq -e --argjson names '${builtins.toJSON driverPrimaries}' '
        ([.drivers[]? | select(.name as $n | $names | index($n))] as $rows
          | ($rows | length) == ($names | length)
            and all($rows[]; .primary == true and has("module")))
          and all((.drivers // [])[]; has("shadow") | not)
      ' "$doc"
      jq -e '[.drivers[] | select(.name == "claude" or .name == "pi")]
        | length == 2 and all(.[]; has("module") and (has("shadow") | not) and (has("primary") | not))' "$doc"
      jq -e 'all(.backends[]; has("shadow") or has("shadowEvery") or has("primary") | not)' "$doc"
      touch $out
    '';

  # Issue #6999: `primary` on a `driver` row reaches both sides. The launcher
  # input document (host) and the Box's rows file each carry the opencode row
  # with `primary` and its module (never the first-party mark: the fixture's
  # wasm is not the batteries build). Off, no `primary` key appears anywhere,
  # so the Consumer's outputs are unchanged. claude is not eligible
  # (connector-driver-rows-primary-rules).
  connector-driver-rows-primary-driver =
    let
      consumerWith = modules: fixtures.connectorConsumerVia ([ ../../lib/flakeModule.nix ] ++ modules);
      programOf = c: c.apps.${system}.default.program;
      primaryBox = mkHarness {
        driverRows.opencode = opencodeRow;
        primaryDrivers = [ "opencode" ];
      };
      plainBox = mkHarness { driverRows.opencode = opencodeRow; };
      bothBox = mkHarness {
        driverRows.opencode = opencodeRow;
        shadowDrivers = [ "opencode" ];
        primaryDrivers = [ "opencode" ];
      };
      outsideBox = mkHarness {
        driverRows.fixture = fixtureRow;
        primaryDrivers = [ "fixture" ];
      };
      moduleless = mkHarness {
        driverRows.opencode = registry.entries.opencode;
        primaryDrivers = [ "opencode" ];
      };
    in
    assert assertMsg (evaluates primaryBox) "control: a primary opencode row must evaluate";
    assert assertMsg (
      !(evaluates bothBox)
    ) "a row both shadowed and primary must fail closed in mkHarness";
    assert assertMsg (
      !(evaluates outsideBox)
    ) "`primary` on a Driver outside the core registry must fail closed";
    assert assertMsg (!(evaluates moduleless)) "`primary` on a row without a module must fail closed";
    pkgs.runCommand "connector-driver-rows-primary-driver" { nativeBuildInputs = [ pkgs.jq ]; } ''
      ${fixtures.runInputDocOf (
        programOf (consumerWith [ (opencodeConnectorModule { primary = true; }) ])
      )}
      jq -e '[.drivers[] | select(.name == "opencode")]
        | length == 1 and all(.[]; .primary == true and has("module") and (has("shadow") | not))' "$doc"
      jq -e '[.drivers[] | select(.name == "claude")] | length == 1 and (.[0] | has("primary") | not)' "$doc"
      jq -e '[.[] | select(.name == "opencode")]
        | length == 1 and all(.[]; .primary == true and has("module") and (has("firstParty") | not) and (has("shadow") | not))' \
        ${primaryBox.internals.driverRowsFile}
      ${fixtures.runInputDocOf (programOf (consumerWith [ (opencodeConnectorModule { }) ]))}
      jq -e 'all((.drivers // [])[]; has("primary") | not)' "$doc"
      jq -e 'all(.[]; has("primary") | not)' ${plainBox.internals.driverRowsFile}
      touch $out
    '';
}
