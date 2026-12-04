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
    fixtureConnector
    fixtureRow
    withRows
    claudeConnector
    claudeRow
    piConnector
    opencodeConnector
    evaluates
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
      jq -e '[.drivers[].name] == ["fixture", "claude", "pi", "opencode"]' "$doc"
      touch $out
    '';

  # The retired Consumer switches `shadow`, `primary` and `shadowEvery` fail
  # evaluation on a hosted Driver's Connector, since no native Strategy
  # remains to shadow or replace.
  connector-driver-rows-retired-switches-refused =
    let
      consumerWith =
        modules:
        fixtures.connectorConsumerVia (
          [
            ../../lib/flakeModule.nix
            (fixtures.registerData claudeConnector.data)
            (fixtures.registerData piConnector.data)
            (fixtures.registerData opencodeConnector.data)
          ]
          ++ modules
        );
      evaluatesWith =
        modules:
        (builtins.tryEval (builtins.deepSeq (consumerWith modules).apps.${system}.default.program true))
        .success;
      switches = {
        shadow = true;
        primary = true;
        shadowEvery = 3;
      };
    in
    assert assertMsg (evaluatesWith [ ]) "control: the hosted Connectors with no switch must evaluate";
    assert builtins.all (x: x) (
      builtins.concatMap
        (
          name:
          map (
            switch:
            assert assertMsg (
              !(evaluatesWith [ { spindrift.connectors.${name}.${switch} = switches.${switch}; } ])
            ) "`${switch}` on the ${name} Connector must fail evaluation";
            true
          ) (builtins.attrNames switches)
        )
        [
          "claude"
          "pi"
          "opencode"
        ]
    );
    pkgs.runCommand "connector-driver-rows-retired-switches-refused" { } "touch $out";

  # Doctor's `connector-routes-widened[<name>]` reads each backend row's
  # `routes` against its `acceptedRoutes`. Only the forgejo row's place in
  # the dogfood document (routes == baseline, host from FORGEJO_BASE_URL) is
  # pinned here.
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
              and .credentialKnob == "forgejoToken")' "$doc"
        touch $out
      '';

  # Issue #7139: the github Connector registers its backend row whatever
  # a Consumer switch says. The document carries one row with its Route table
  # and the accepted baseline doctor diffs that table against.
  connector-driver-rows-github-row-unconditional =
    pkgs.runCommand "connector-driver-rows-github-row-unconditional"
      { nativeBuildInputs = [ pkgs.jq ]; }
      ''
        ${fixtures.runInputDocOf (githubProgramWith [ ])}
        jq -e --slurpfile b ${../../spindrift-connector-routes.json} '
          .backends | length == 1 and (.[0]
          | .credentialKnob == "ghToken"
            and (.routes | length) > 0
            and .acceptedRoutes == ($b[0].github | if type == "array" then . else .routes // [] end))' "$doc"
        touch $out
      '';
}
