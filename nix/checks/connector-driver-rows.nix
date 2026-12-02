# Issue #6796: a Connector's Driver row (spindrift.connectors.<name>.driver)
# reaches mkHarness as `driverRows`. A row outside the core registry travels in
# the launcher input document and the Box's driver preamble; every row is held
# to the registry's own shape rules, and fails closed where a Go-side or
# generated list would silently disagree with it.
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
    core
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
  githubConnector = (import ../../connectors/github).lib.connector { inherit core; };
  jiraConnector = (import ../../connectors/jira).lib.connector { inherit core; };
  githubProgramWith =
    modules:
    (fixtures.connectorConsumerVia (
      [
        ../../lib/flakeModule.nix
        (fixtures.registerData githubConnector.data)
      ]
      ++ modules
    )).apps.${system}.default.program;
  forgejoConnector = (import ../../connectors/forgejo).lib.connector { inherit core; };
  plainOpencode = mkHarness {
    driver = "opencode";
    defaults = opencodeDefaults;
  };
  shadowOff = mkHarness {
    driver = "opencode";
    defaults = opencodeDefaults;
    driverRows.opencode = opencodeRow;
  };
  noModule = removeAttrs fixtureRow [ "module" ];
  foreignEnv = fixtureRow // {
    credentials = [
      {
        env = [ "NOT_A_CORE_CREDENTIAL_ENV" ];
        remedy = "set it";
      }
    ];
  };
  driftedClaude = registry.entries.claude // {
    credentials = [
      {
        env = [ "ANTHROPIC_API_KEY" ];
        remedy = "drifted";
      }
    ];
  };
in
{
  connector-driver-rows-outside-row-needs-module =
    assert assertMsg (evaluates (withRows {
      fixture = fixtureRow;
    })) "control: a well-formed outside row with a module must evaluate";
    assert assertMsg (
      !(evaluates (withRows {
        fixture = noModule;
      }))
    ) "an outside Driver row without a module must fail closed";
    pkgs.runCommand "connector-driver-rows-outside-row-needs-module" { } "touch $out";

  connector-driver-rows-core-name-must-match-core =
    assert assertMsg (evaluates (withRows {
      claude = claudeRow;
    })) "control: a Connector row equal to core's claude row must evaluate";
    assert assertMsg (
      !(evaluates (withRows {
        claude = claudeRow // {
          inherit (driftedClaude) credentials;
        };
      }))
    ) "a Connector row naming a core Driver with different facts must fail closed";
    pkgs.runCommand "connector-driver-rows-core-name-must-match-core" { } "touch $out";

  connector-driver-rows-credential-env-in-core-set =
    assert assertMsg (evaluates (withRows {
      fixture = fixtureRow;
    })) "control: an outside row using a core credential env must evaluate";
    assert assertMsg (
      !(evaluates (withRows {
        fixture = foreignEnv;
      }))
    ) "an outside row naming a credential env outside core's generated set must fail closed";
    pkgs.runCommand "connector-driver-rows-credential-env-in-core-set" { } "touch $out";

  # The flake module hands the Connector row's `driver` to mkHarness, and only
  # when some Connector declares one.
  connector-driver-rows-data-forwards-row =
    let
      consumerWith = modules: fixtures.connectorConsumerVia ([ ../../lib/flakeModule.nix ] ++ modules);
      withRow = consumerWith [ (fixtures.registerData fixtureConnector.data) ];
      without = consumerWith [ ];
      programOf = c: c.apps.${system}.default.program;
    in
    assert assertMsg (
      programOf without == fixtures.moduleConsumer.apps.${system}.default.program
    ) "with no Connector Driver row the module's app must be unchanged";
    pkgs.runCommand "connector-driver-rows-data-forwards-row" { nativeBuildInputs = [ pkgs.jq ]; } ''
      ${fixtures.runInputDocOf withRow.apps.${system}.connectors-accept.program}
      jq -e '[.drivers[].name] == ["fixture", "claude"]' "$doc"
      touch $out
    '';

  connector-driver-rows-shadow-off-is-unchanged =
    assert assertMsg (
      shadowOff.internals.driverPreambleFile.drvPath == plainOpencode.internals.driverPreambleFile.drvPath
    ) "a Connector row without `shadow` must leave the Box preamble unchanged";
    assert assertMsg (
      shadowOff.internals.runInputDocumentFile.drvPath
      == plainOpencode.internals.runInputDocumentFile.drvPath
    ) "a Connector row without `shadow` must leave the input document unchanged";
    pkgs.runCommand "connector-driver-rows-shadow-off-is-unchanged" { } "touch $out";

  connector-driver-rows-shadow-needs-core-driver-with-module =
    assert assertMsg (preambleEvaluates shadowOn) "control: a core row with a module must shadow";
    assert assertMsg (
      !(preambleEvaluates (mkHarness {
        shadowDrivers = [ "opencode" ];
        driverRows.opencode = registry.entries.opencode;
      }))
    ) "a shadow row without a module must fail closed";
    assert assertMsg (
      !(preambleEvaluates (mkHarness {
        shadowDrivers = [ "fixture" ];
        driverRows.fixture = fixtureRow;
      }))
    ) "a shadow row outside the core registry has no native Strategy and must fail closed";
    assert assertMsg (
      !(preambleEvaluates (mkHarness {
        shadowDrivers = [ "opencode" ];
      }))
    ) "shadowing a Connector with no row must fail closed";
    pkgs.runCommand "connector-driver-rows-shadow-needs-core-driver-with-module" { } "touch $out";

  # The flake option is the switch; mkHarness only hears of it when on, and the
  # Connector's own module may be the only other writer of its row.
  connector-driver-rows-flake-module-shadow-option =
    let
      consumerWith = modules: fixtures.connectorConsumerVia ([ ../../lib/flakeModule.nix ] ++ modules);
      shadowed = consumerWith [ (opencodeConnectorModule { shadow = true; }) ];
      programOf = c: c.apps.${system}.default.program;
    in
    assert assertMsg (
      programOf shadowed != programOf (consumerWith [ (opencodeConnectorModule { }) ])
    ) "`shadow` on a native Driver's Connector must reach mkHarness";
    pkgs.runCommand "connector-driver-rows-flake-module-shadow-option" { } "touch $out";

  # claude's host half is its Connector (issue #6799): the Consumer switches
  # `shadow` and `primary` have no native Strategy to compare against or
  # replace, so each fails evaluation, in mkHarness and through the module.
  connector-driver-rows-claude-refuses-shadow-and-primary =
    let
      consumerWith =
        modules:
        fixtures.connectorConsumerVia (
          [
            ../../lib/flakeModule.nix
            (fixtures.registerData claudeConnector.data)
          ]
          ++ modules
        );
      evaluatesWith =
        modules:
        (builtins.tryEval (builtins.deepSeq (consumerWith modules).apps.${system}.default.program true))
        .success;
    in
    assert assertMsg (evaluatesWith [ ]) "control: the claude Connector with no switch must evaluate";
    assert assertMsg (
      !(evaluatesWith [ { spindrift.connectors.claude.shadow = true; } ])
    ) "`shadow` on the claude Connector must fail evaluation";
    assert assertMsg (
      !(evaluatesWith [ { spindrift.connectors.claude.primary = true; } ])
    ) "`primary` on the claude Connector must fail evaluation";
    assert assertMsg (
      !(preambleEvaluates (mkHarness {
        driverRows.claude = claudeRow;
        shadowDrivers = [ "claude" ];
      }))
    ) "mkHarness must refuse `shadowDrivers = [ \"claude\" ]`";
    assert assertMsg (
      !(preambleEvaluates (mkHarness {
        shadowDrivers = [ "claude" ];
      }))
    ) "mkHarness must refuse `shadowDrivers = [ \"claude\" ]` with no row too";
    assert assertMsg (
      !(evaluates (mkHarness {
        driverRows.claude = claudeRow;
        primaryDrivers = [ "claude" ];
      }))
    ) "mkHarness must refuse `primaryDrivers = [ \"claude\" ]`";
    assert assertMsg (
      !(evaluates (mkHarness {
        primaryDrivers = [ "claude" ];
      }))
    ) "mkHarness must refuse `primaryDrivers = [ \"claude\" ]` with no row too";
    pkgs.runCommand "connector-driver-rows-claude-refuses-shadow-and-primary" { } "touch $out";

  # Doctor's `connector-routes-widened[<name>]` reads each backend row's
  # `routes` against its `acceptedRoutes`. The forgejo row is registered but
  # neither primary nor shadowed, so only its place in the dogfood document
  # (routes == baseline, host from FORGEJO_BASE_URL) is pinned here.
  connector-driver-rows-dogfood-forgejo-route-table =
    pkgs.runCommand "connector-driver-rows-dogfood-forgejo-route-table"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        ${fixtures.runInputDocOf config.apps.default.program}
        jq -e --arg n forgejo '[.backends[] | select(.name == $n)]
          | length == 1 and (.[0]
            | (.routes | length) > 0
              and .routes == .acceptedRoutes
              and all(.routes[]; .host == "{base}")
              and .baseEnv == "FORGEJO_BASE_URL"
              and .credentialKnob == "forgejoToken"
              and (has("primary") | not) and (has("shadow") | not))' "$doc"
        touch $out
      '';

  # Issue #7139: the github Connector registers its backend row whatever
  # `primary` says. The document carries one row with its Route table and the
  # accepted baseline doctor diffs that table against, and neither flag.
  connector-driver-rows-github-row-unconditional =
    pkgs.runCommand "connector-driver-rows-github-row-unconditional"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        ${fixtures.runInputDocOf (githubProgramWith [ ])}
        jq -e --slurpfile b ${../../spindrift-connector-routes.json} '
          .backends | length == 1 and (.[0]
          | .credentialKnob == "ghToken"
            and (has("primary") | not) and (has("shadow") | not)
            and (.routes | length) > 0
            and .acceptedRoutes == ($b[0].github | if type == "array" then . else .routes // [] end))' "$doc"
        touch $out
      '';

  # Every refusal names the row; tryEval cannot read a thrown message, so the
  # text is pinned on lib/connector-names.nix's primaryError and the module
  # path is pinned to fail.
  connector-driver-rows-primary-refusals =
    let
      names = import ../../lib/connector-names.nix;
      consumerWith =
        modules:
        fixtures.connectorConsumerVia (
          [
            ../../lib/flakeModule.nix
            (fixtures.registerData githubConnector.data)
            (fixtures.registerData claudeConnector.data)
          ]
          ++ modules
        );
      evaluatesWith =
        modules:
        (builtins.tryEval (
          builtins.deepSeq (consumerWith modules).apps.${system}.connectors-accept.program true
        )).success;
      # A backend row whose name has no native backend to replace. `primary` is
      # set only when true: a backend row refuses even `primary = false`.
      nativeless = primary: {
        imports = [
          (fixtures.rowAsData "nativeless" {
            knobs.nativelessToken = {
              env = "NATIVELESS_TOKEN";
              group = "dispatch";
              secret = true;
              doc = "test knob";
              flakeOption = false;
              boxEnv = false;
            };
            backend = {
              module = _: "/nativeless.wasm";
              axes = [ "tracker" ];
              displayName = "Nativeless";
              routes = [
                {
                  method = "GET";
                  host = "example.invalid";
                  path = "/api";
                }
              ];
            };
          })
        ];
        spindrift.connectors.nativeless = pkgs.lib.optionalAttrs primary { primary = true; };
      };
      errorFor =
        row:
        names.primaryError registry.nativeDriverNames "row1" (
          {
            shadow = false;
            driver = null;
            backend = null;
          }
          // row
        );
      messages = map errorFor [
        { shadow = true; }
        { driver = { }; }
        { }
      ];
    in
    assert assertMsg (builtins.all (
      e: e != null && pkgs.lib.hasInfix "Connector 'row1'" e
    ) messages) "every `primary` refusal must name the row";
    assert assertMsg (evaluatesWith [
      (nativeless false)
    ]) "control: the native-less row evaluates without `primary`";
    assert assertMsg (
      !(evaluatesWith [ (nativeless true) ])
    ) "`primary` on a row with no native backend must fail evaluation";
    assert assertMsg (evaluatesWith [ ]) "control: the github backend row evaluates without `primary`";
    assert assertMsg (
      !(evaluatesWith [ { spindrift.connectors.github.primary = true; } ])
    ) "`primary` on the github backend row must fail evaluation: no native backend remains";
    assert assertMsg (
      !(evaluatesWith [
        {
          spindrift.connectors.github = {
            primary = true;
            shadow = true;
          };
        }
      ])
    ) "`primary` with `shadow` must fail evaluation";
    # jira has no native adapter (connectorOnly), so its Connector row is
    # refused `primary` with the "no native backend" message.
    assert assertMsg (evaluatesWith [
      (fixtures.registerData jiraConnector.data)
    ]) "control: the jira Connector row evaluates without `primary`";
    assert assertMsg (
      !(evaluatesWith [
        (fixtures.registerData jiraConnector.data)
        { spindrift.connectors.jira.primary = true; }
      ])
    ) "`primary` on the jira row must fail evaluation: no native backend remains";
    # forgejo's native tracker is gone (issue #7122): like github and jira it
    # is connectorOnly, so its row is refused `primary`.
    assert assertMsg (evaluatesWith [
      (fixtures.registerData forgejoConnector.data)
    ]) "control: the forgejo Connector row evaluates without `primary`";
    assert assertMsg (
      !(evaluatesWith [
        (fixtures.registerData forgejoConnector.data)
        { spindrift.connectors.forgejo.primary = true; }
      ])
    ) "`primary` on the forgejo row must fail evaluation: no native backend remains";
    assert assertMsg (
      !(evaluatesWith [ { spindrift.connectors.claude.primary = true; } ])
    ) "`primary` on the claude driver row must fail evaluation: it has no native Strategy";
    assert assertMsg (
      names.primaryError registry.nativeDriverNames "claude" {
        shadow = false;
        driver = { };
        backend = null;
      } != null
    ) "a Driver row with no native Strategy of its name must be refused";
    assert assertMsg (
      names.primaryError registry.nativeDriverNames "opencode" {
        shadow = false;
        driver = { };
        backend = null;
      } == null
    ) "control: a Driver row with a native Strategy must be accepted";
    pkgs.runCommand "connector-driver-rows-primary-refusals" { } "touch $out";
}
