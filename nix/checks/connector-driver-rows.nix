# Issue #6796: a Connector's Driver row (spindrift.connectors.<name>.driver)
# reaches mkHarness as `driverRows`. A row outside the core registry travels in
# the launcher input document and the Box's driver preamble; every row is held
# to the registry's own shape rules, and fails closed where a Go-side or
# generated list would silently disagree with it.
{
  pkgs,
  corpusParity,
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
    piConnector
    piRow
    shadowOn
    opencodeRow
    opencodeDefaults
    opencodeConnectorModule
    evaluates
    preambleEvaluates
    ;
  githubConnector = (import ../../connectors/github).lib.connector { inherit core; };
  githubProgramWith =
    modules:
    (fixtures.connectorConsumerVia (
      [
        ../../lib/flakeModule.nix
        (fixtures.registerData githubConnector.data)
      ]
      ++ modules
    )).apps.${system}.default.program;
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
      jq -e '[.drivers[].name] == ["fixture", "claude", "pi"]' "$doc"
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
  # The primary-row rules' truth table is
  # cmd/launcher/internal/driver/driverrows/testdata/primary-cases.json, shared
  # with the Go test TestPrimaryRowValidation. That table is handed facts
  # directly, so the body also pins how primaryError maps a row onto them.
  connector-driver-rows-primary-rules =
    let
      names = import ../../lib/connector-names.nix;
      sites = [
        "connector"
        "harness"
      ];
    in
    corpusParity
      {
        name = "connector-driver-rows-primary-rules";
        file = ../../cmd/launcher/internal/driver/driverrows/testdata/primary-cases.json;
        subject = "lib/connector-names.nix's primaryBroken";
        # Every site's check order must give the case file's one answer.
        parse = facts: map (site: names.primaryBroken site facts) sites;
        want = row: map (_: row.breaks) sites;
        errorOptional = true;
      }
      (
        let
          consumerWith =
            modules:
            fixtures.connectorConsumerVia (
              [
                ../../lib/flakeModule.nix
                (fixtures.registerData claudeConnector.data)
                (fixtures.registerData piConnector.data)
              ]
              ++ modules
            );
          evaluatesWith =
            modules:
            (builtins.tryEval (builtins.deepSeq (consumerWith modules).apps.${system}.default.program true))
            .success;
          errorFor =
            name: row:
            names.primaryError registry.nativeDriverNames name (
              {
                shadow = false;
                driver = null;
                backend = null;
              }
              // row
            );
          brokenAt =
            site: shadow: module: native:
            names.primaryBroken site { inherit shadow module native; };
          rankTies = builtins.filter (
            site:
            let
              ranks = map (r: r.rank.${site}) (builtins.attrValues names.primaryRules);
            in
            pkgs.lib.unique ranks != ranks
          ) sites;
          refusals = [
            {
              name = "opencode";
              got = errorFor "opencode" {
                shadow = true;
                driver = { };
              };
              rule = names.primaryRules.shadow;
            }
            {
              name = "opencode";
              got = errorFor "opencode" { };
              rule = names.primaryRules.module;
            }
            {
              name = "claude";
              got = errorFor "claude" { driver = { }; };
              rule = names.primaryRules.native;
            }
          ];
        in
        assert assertMsg (builtins.all (
          r: r.got == r.rule.connector r.name
        ) refusals) "primaryError must map a row onto the rule it breaks";
        assert assertMsg (builtins.all (
          r: pkgs.lib.hasInfix "Connector '${r.name}'" r.got
        ) refusals) "every `primary` refusal must name the row";
        assert assertMsg (rankTies == [ ])
          "each site's primary-rule ranks must be distinct (tied at: ${builtins.concatStringsSep ", " rankTies})";
        assert assertMsg (
          brokenAt "connector" true false false == "shadow" && brokenAt "harness" true false false == "native"
        ) "each site must refuse in its own rank order when a row breaks every rule";
        assert assertMsg (
          brokenAt "connector" false false false == "module"
          && brokenAt "harness" false false false == "native"
        ) "module ranks before native at the connector site, after it at the harness site";
        assert assertMsg (brokenAt "harness" true false true == "module")
          "the harness site must check shadow last: its fact forces shadowNames, whose checkShadow can throw";
        assert assertMsg (
          errorFor "claude" {
            shadow = true;
            driver = { };
          } == names.primaryRules.shadow.connector "claude"
        ) "primaryError must refuse a shadow row with no native Driver for its shadow";
        assert assertMsg (
          errorFor "opencode" { driver = { }; } == null
        ) "control: a Driver row with a native Strategy must be accepted";
        assert assertMsg (evaluatesWith [ ]) "control: the hosted Connectors with no switch must evaluate";
        assert builtins.all (x: x) (
          builtins.attrValues (
            builtins.mapAttrs
              (
                name: row:
                assert assertMsg (
                  !(evaluatesWith [ { spindrift.connectors.${name}.shadow = true; } ])
                ) "`shadow` on the ${name} Connector must fail evaluation";
                assert assertMsg (
                  !(evaluatesWith [ { spindrift.connectors.${name}.primary = true; } ])
                ) "`primary` on the ${name} Connector must fail evaluation";
                assert assertMsg (
                  !(preambleEvaluates (mkHarness {
                    driverRows.${name} = row;
                    shadowDrivers = [ name ];
                  }))
                ) "mkHarness must refuse `shadowDrivers = [ \"${name}\" ]`";
                assert assertMsg (
                  !(preambleEvaluates (mkHarness {
                    shadowDrivers = [ name ];
                  }))
                ) "mkHarness must refuse `shadowDrivers = [ \"${name}\" ]` with no row too";
                assert assertMsg (
                  !(evaluates (mkHarness {
                    driverRows.${name} = row;
                    primaryDrivers = [ name ];
                  }))
                ) "mkHarness must refuse `primaryDrivers = [ \"${name}\" ]`";
                assert assertMsg (
                  !(evaluates (mkHarness {
                    primaryDrivers = [ name ];
                  }))
                ) "mkHarness must refuse `primaryDrivers = [ \"${name}\" ]` with no row too";
                true
              )
              {
                claude = claudeRow;
                pi = piRow;
              }
          )
        );
        pkgs.runCommand "connector-driver-rows-primary-rules" { } "touch $out"
      );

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
}
