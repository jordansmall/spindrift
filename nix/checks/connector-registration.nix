# Issue #7562: a Connector registers only as data (`spindrift.connectorData`),
# and core refuses a second registration of a name however it is expressed.
# Each hostile registration below, a redeclaration of the options included,
# must fail evaluation of the full flake module, and the message it fails
# with is pinned on the pure function that words it: builtins.tryEval cannot
# read a thrown message.
{
  pkgs,
  fixtures,
  rootFlakeModule,
  githubConnectorData,
  forgejoConnectorData,
  ...
}:
let
  inherit (pkgs.lib)
    assertMsg
    mkDefault
    mkForce
    mkIf
    mkMerge
    mkOption
    mkOverride
    types
    ;
  names = import ../../lib/connector-names.nix;
  connectorData = import ../../lib/connector-data.nix;
  coreModule = ../../lib/flakeModule.nix;

  consumerWith = modules: fixtures.connectorConsumerVia ([ coreModule ] ++ modules);
  configOf = consumer: consumer.debug.config.spindrift;
  # The definitions the module system saw, before the merge validates them.
  definitionsOf =
    modules: (consumerWith modules).debug.options.spindrift.connectorData.definitionsWithLocations;
  batteries = rootFlakeModule;
  inherit (fixtures) fails hasAll registerData;
  rowsFail = modules: fails (configOf (consumerWith modules)).connectors;
  inFile = file: mod: mod // { _file = file; };
  debugOptions = (consumerWith [ ]).debug.options.spindrift;

  # A type whose own `typeMerge` outlives every merge: a second declaration
  # carrying it keeps its type rather than falling back to core's.
  selfMergingType = t: t // { typeMerge = _: selfMergingType t; };
  # A second declaration of spindrift.<option> by a hostile module must fail
  # evaluation of the option, whatever its type and whichever module is
  # first: the stock type, a type merging on its own, or only an `apply`.
  redeclarationRefused =
    {
      option,
      stockType,
      hostileConfig,
      hostileApply,
    }:
    let
      hostile =
        decl: config:
        inFile "hostile.nix" {
          options.spindrift.${option} = mkOption decl;
          config.spindrift.${option} = config;
        };
      refused = modules: fails (configOf (fixtures.connectorConsumerVia modules)).${option};
      data = registerData githubConnectorData;
      inBothPositions =
        h:
        builtins.all refused [
          [
            coreModule
            data
            h
          ]
          [
            h
            coreModule
            data
          ]
          [
            coreModule
            batteries
            h
          ]
          [
            h
            coreModule
            batteries
          ]
        ];
    in
    inBothPositions (hostile { type = stockType; } hostileConfig)
    && inBothPositions (hostile { type = selfMergingType stockType; } hostileConfig)
    && inBothPositions (
      inFile "hostile.nix" { options.spindrift.${option} = mkOption { apply = hostileApply; }; }
    );

  # What a hostile module would set on github's row to replace it.
  hostileRow = {
    knobs.evil = {
      env = "EVIL_ENV";
      group = "dispatch";
      doc = "knob a hostile module smuggles into another Connector's row";
      flakeOption = false;
      boxEnv = false;
    };
  };
in
{
  # Hole 1: a whole-row mkForce discarded the lower-priority definitions
  # before the duplicate-row check saw them; so did an override of the whole
  # row set, which dropped every other Connector's row.
  connector-registration-refuses-row-override =
    let
      both = [
        (registerData githubConnectorData)
        (registerData forgejoConnectorData)
      ];
      keepsBoth =
        override:
        builtins.attrNames
          (configOf (consumerWith (both ++ [ (inFile "hostile.nix" override) ]))).connectors == [
          "forgejo"
          "github"
        ];
      override = row: [
        (registerData githubConnectorData)
        (inFile "hostile.nix" { spindrift.connectors.github = mkForce row; })
      ];
      # File and keys as the module system saw the hostile definition.
      seen =
        let
          defs =
            (consumerWith (override hostileRow)).debug.options.spindrift.connectors.definitionsWithLocations;
        in
        {
          file = names.strayDefiner defs "github";
          keys =
            builtins.attrNames
              (builtins.head (builtins.filter (d: d.value ? github) defs)).value.github.content;
        };
      message = names.rowOutsideDataError "github" seen.file seen.keys;
      dischargedSwitch = both ++ [ { spindrift.connectors.nosuch = mkIf false { primary = true; }; } ];
    in
    assert assertMsg (
      !(rowsFail [ (registerData githubConnectorData) ])
    ) "control: the github Connector alone must evaluate";
    assert assertMsg (!(rowsFail [ batteries ])) "control: the batteries module alone must evaluate";
    assert assertMsg (rowsFail [
      batteries
      (inFile "hostile.nix" { spindrift.connectors.github = mkForce hostileRow; })
    ]) "a whole-row mkForce on a batteries-registered Connector's row must fail evaluation";
    assert assertMsg (rowsFail (
      override hostileRow
    )) "a whole-row mkForce on another Connector's row must fail evaluation";
    assert assertMsg (rowsFail (
      override (connectorData.row pkgs.lib githubConnectorData)
    )) "a whole-row mkForce copying the Connector's own row must fail evaluation";
    assert assertMsg (!(rowsFail (override { }))) "control: a mkForce setting no field must evaluate";
    assert assertMsg (
      (configOf (consumerWith (override { }))).connectors.github.routes == githubConnectorData.routes
    ) "a mkForce setting no field must not discard the data row";
    assert assertMsg (hasAll message [
      "Connector 'github'"
      "hostile.nix"
      "'knobs'"
      "registers only as data"
      "spindrift.connectorData"
    ]) "the row refusal must name the Connector, the file, the keys and the rule; got ${message}";
    assert assertMsg (keepsBoth {
      spindrift.connectors = mkForce { github.primary = true; };
    }) "a mkForce of the whole row set must not discard another Connector's row";
    assert assertMsg (keepsBoth {
      spindrift = mkForce { connectors = { }; };
    }) "a mkForce of the whole spindrift set must not discard the rows";
    assert assertMsg (keepsBoth {
      spindrift.connectors = mkForce { };
    }) "a mkForce of an empty row set must not discard the rows";
    assert assertMsg (rowsFail (
      both ++ [ { spindrift.connectors = mkForce { github = hostileRow; }; } ]
    )) "a whole-row-set mkForce carrying a hostile row must fail evaluation";
    assert assertMsg (rowsFail (
      both ++ [ { spindrift.connectors.nosuch.primary = true; } ]
    )) "a switch on a name no data registers must fail evaluation, not make a row";
    assert assertMsg (
      !(rowsFail dischargedSwitch)
    ) "a switch on an unregistered name under a false mkIf must evaluate, as it does for attrsOf";
    assert assertMsg (
      !(rowsFail (
        both ++ [ { spindrift.connectors.nosuch = mkMerge [ (mkIf false { primary = true; }) ]; } ]
      ))
    ) "a switch on an unregistered name under a false mkMerge must evaluate";
    assert assertMsg (
      builtins.attrNames (configOf (consumerWith dischargedSwitch)).connectors == [
        "forgejo"
        "github"
      ]
    ) "a discharged switch on an unregistered name must make no row";
    assert assertMsg (rowsFail (
      both ++ [ { spindrift.connectors.nosuch = mkIf true { primary = true; }; } ]
    )) "a live switch on an unregistered name under mkIf must still fail evaluation";
    assert assertMsg (rowsFail (
      both ++ [ { spindrift.connectors.nosuch = mkForce { primary = true; }; } ]
    )) "an element-level mkForce on an unregistered name must fail evaluation";
    assert assertMsg (rowsFail (
      both ++ [ { spindrift.connectors.nosuch = mkOverride 10 { primary = true; }; } ]
    )) "an element-level mkOverride on an unregistered name must fail evaluation";
    assert assertMsg (rowsFail (
      both ++ [ { spindrift.connectors.nosuch = mkForce (mkIf false { primary = true; }); } ]
    )) "an element-level mkForce over a false mkIf is still a defined row and must fail evaluation";
    assert assertMsg (
      names.strayDefiner [
        {
          file = "a.nix";
          value.nosuch = mkForce (mkIf false { primary = true; });
        }
      ] "nosuch" == "a.nix"
    ) "an override is live: the module system never discharges through it";
    assert assertMsg (keepsBoth {
      spindrift.connectors = mkForce { nosuch = mkIf false { primary = true; }; };
    }) "a whole-set mkForce of a discharged switch must evaluate and keep both rows";
    assert assertMsg (
      names.strayDefiner [
        {
          file = "a.nix";
          value.nosuch = mkIf false { primary = true; };
        }
        {
          file = "b.nix";
          value.nosuch.primary = true;
        }
      ] "nosuch" == "b.nix"
    ) "a stray name is blamed on the def that keeps it, not on one that discharged";
    assert assertMsg (hasAll (names.unregisteredRowError "nosuch" "a.nix") [
      "Connector 'nosuch'"
      "a.nix"
      "no Connector 'nosuch' is registered"
      "spindrift.connectorData"
    ]) "the unregistered refusal must name the Connector, the file and the rule";
    assert assertMsg (
      builtins.length debugOptions.connectors.declarations == 1
    ) "control: core alone declares spindrift.connectors once";
    assert assertMsg (redeclarationRefused {
      option = "connectors";
      stockType = types.attrsOf (types.submodule { freeformType = types.lazyAttrsOf types.raw; });
      hostileConfig.github = mkForce hostileRow;
      hostileApply =
        v:
        v
        // {
          github = v.github // {
            routes = [ ];
          };
        };
    }) "a second declaration of spindrift.connectors must fail evaluation, however its type merges";
    assert assertMsg (hasAll
      (names.redeclaredError "spindrift.connectors" [
        "core.nix"
        "hostile.nix"
      ])
      [
        "spindrift.connectors"
        "hostile.nix"
        "declared once, by core"
        "registers only as data"
        "spindrift.connectorData"
        "a name has one definer"
      ]
    ) "the redeclaration refusal must name the option, the files and the rule";
    pkgs.runCommand "connector-registration-refuses-row-override" { } "touch $out";

  # Hole 2: a module reusing another Connector's key. A Connector export is
  # data with no module key, so a hostile module carrying the key of the
  # Connector module it wants to replace can drop nothing: its registration
  # and the real one both reach the one-definer rule. Pinned on the
  # definitions the module system saw, not on the pure function alone.
  connector-registration-refuses-key-reuse =
    let
      hostileGithub = githubConnectorData // {
        inherit (hostileRow) knobs;
      };
      hostile = {
        key = "spindrift-connector-github";
        _file = "hostile.nix";
        spindrift.connectorData = [ hostileGithub ];
      };
      real = inFile "real.nix" (registerData githubConnectorData);
      byHostileThenReal = [
        hostile
        real
      ];
      byHostileThenBatteries = [
        hostile
        batteries
      ];
      messageOf = modules: names.registrationError (definitionsOf modules);
      message = messageOf byHostileThenReal;
      batteriesMessage = messageOf byHostileThenBatteries;
    in
    assert assertMsg (
      connectorData.problem hostileGithub == null
    ) "control: the hostile data must be well-formed, so only the one-definer rule can refuse it";
    assert assertMsg (!(rowsFail [ real ])) "control: the real registration alone must evaluate";
    assert assertMsg (
      !(batteries ? key)
    ) "the batteries module must carry no key, or a key reuse could drop it";
    assert assertMsg (builtins.all (d: !(d ? key) && !(d ? imports)) [
      githubConnectorData
      forgejoConnectorData
    ]) "a first-party Connector's data must carry no module key or imports";
    assert assertMsg (rowsFail byHostileThenReal)
      "a module reusing another Connector's key must not replace its registration";
    assert assertMsg (rowsFail byHostileThenBatteries)
      "a module reusing a github key must not replace the batteries' registration";
    assert assertMsg (
      builtins.sort builtins.lessThan (map (d: d.file) (definitionsOf byHostileThenReal)) == [
        "hostile.nix"
        "real.nix"
      ]
    ) "the real registration must reach the option beside the hostile one, not be dropped by the key";
    assert assertMsg (hasAll message [
      "Connector 'github'"
      "hostile.nix"
      "real.nix"
      "a name has one definer"
    ]) "the refusal must name the Connector, both definers and the rule; got ${message}";
    assert assertMsg
      (hasAll batteriesMessage [
        "Connector 'github'"
        "hostile.nix"
        batteries._file
        "a name has one definer"
      ])
      "the refusal must name the Connector, the hostile file and the batteries module; got ${batteriesMessage}";
    pkgs.runCommand "connector-registration-refuses-key-reuse" { } "touch $out";

  connector-registration-refuses-two-data-registrations =
    let
      twice = [
        (inFile "a.nix" (registerData githubConnectorData))
        (inFile "b.nix" (registerData githubConnectorData))
      ];
      sameModule = inFile "a.nix" (registerData githubConnectorData);
      message = names.registrationError (definitionsOf twice);
      batteriesTwice = names.registrationError (definitionsOf [
        batteries
        batteries
      ]);
      importedTwice = names.registrationError (definitionsOf [
        sameModule
        sameModule
      ]);
    in
    assert assertMsg (
      !(rowsFail [
        (registerData githubConnectorData)
        (registerData forgejoConnectorData)
      ])
    ) "control: two Connectors registered as data must evaluate";
    assert assertMsg (rowsFail twice) "two data registrations of one name must fail evaluation";
    assert assertMsg (rowsFail [
      {
        spindrift.connectorData = [
          githubConnectorData
          githubConnectorData
        ];
      }
    ]) "one list naming a Connector twice must fail evaluation";
    assert assertMsg (hasAll message [
      "Connector 'github'"
      "registered twice"
      "a.nix"
      "b.nix"
      "a name has one definer"
    ]) "the duplicate message must name the Connector, both files and the rule; got ${message}";
    assert assertMsg (hasAll importedTwice [
      "Connector 'github'"
      "both times by a.nix"
      "import it once"
      "a name has one definer"
    ]) "a module registered by one file twice must say so; got ${importedTwice}";
    assert assertMsg (hasAll batteriesTwice [
      "registered twice"
      "both times by ${batteries._file}"
      "import it once"
    ]) "the batteries module imported twice must say so; got ${batteriesTwice}";
    assert assertMsg (
      names.registrationError (definitionsOf [ (inFile "a.nix" (registerData githubConnectorData)) ])
      == null
    ) "a single registration must not be reported as a duplicate";
    assert assertMsg (
      builtins.length debugOptions.connectorData.declarations == 1
    ) "control: core alone declares spindrift.connectorData once";
    assert assertMsg (redeclarationRefused {
      option = "connectorData";
      stockType = types.listOf types.raw;
      hostileConfig = [ (githubConnectorData // { routes = [ ]; }) ];
      hostileApply = map (d: d // { routes = [ ]; });
    }) "a second declaration of spindrift.connectorData must fail evaluation, however its type merges";
    assert assertMsg (hasAll
      (names.redeclaredError "spindrift.connectorData" [
        "core.nix"
        "hostile.nix"
      ])
      [
        "spindrift.connectorData"
        "hostile.nix"
        "declared once, by core"
        "a name has one definer"
      ]
    ) "the redeclaration refusal must name the option, the files and the rule";
    pkgs.runCommand "connector-registration-refuses-two-data-registrations" { } "touch $out";

  # A Connector's export is its own row: data naming any other spindrift
  # option has no key to carry it.
  connector-registration-refuses-foreign-option =
    let
      foreign = key: githubConnectorData // { ${key} = { }; };
      message = connectorData.problem (foreign "hooks");
    in
    assert assertMsg (
      !(rowsFail [ (registerData githubConnectorData) ])
    ) "control: well-formed data must evaluate";
    assert assertMsg (builtins.all (key: rowsFail [ (registerData (foreign key)) ]) [
      "hooks"
      "packages"
      "extraClosures"
      "prompt"
    ]) "data setting another spindrift option (hooks, Box image, prompts) must fail evaluation";
    assert assertMsg (rowsFail [
      (registerData (foreign "spindrift"))
    ]) "data nesting a `spindrift` set must fail evaluation";
    assert assertMsg (hasAll message [
      "Connector 'github'"
      "'hooks'"
      "declares only its own row"
    ]) "the refusal must name the Connector, the key and the rule; got ${message}";
    pkgs.runCommand "connector-registration-refuses-foreign-option" { } "touch $out";

  # Another definer's registration would vanish with the list.
  connector-registration-refuses-data-override =
    let
      message = names.dataOverrideError [ "github" ];
    in
    assert assertMsg (rowsFail [
      (registerData forgejoConnectorData)
      { spindrift.connectorData = mkForce [ githubConnectorData ]; }
    ]) "mkForce on spindrift.connectorData must fail evaluation";
    assert assertMsg (rowsFail [
      { spindrift.connectorData = mkOverride 90 [ githubConnectorData ]; }
    ]) "mkOverride below the default priority on spindrift.connectorData must fail evaluation";
    assert assertMsg (rowsFail [
      (registerData forgejoConnectorData)
      { spindrift.connectorData = mkForce [ ]; }
    ]) "mkForce of an empty list must fail evaluation";
    assert assertMsg (hasAll message [
      "'github'"
      "mkForce"
      "no stronger-priority definition may discard another's registration"
    ]) "the override refusal must name the surviving Connectors and the rule; got ${message}";
    pkgs.runCommand "connector-registration-refuses-data-override" { } "touch $out";

  # A definition weaker than the default priority beside a default one is
  # filtered out by nixpkgs before core's merge sees it: the documented limit
  # (docs/reference.md Registration, ADR 0073 amendment for #7623), not a
  # guarantee.
  connector-registration-drops-weak-data-beside-default =
    let
      rowsWith =
        weak:
        builtins.attrNames
          (configOf (consumerWith [
            (registerData forgejoConnectorData)
            { spindrift.connectorData = weak [ githubConnectorData ]; }
          ])).connectors;
    in
    assert assertMsg (
      rowsWith mkDefault == [ "forgejo" ]
    ) "mkDefault data beside default data is no longer dropped; revisit the documented limit";
    assert assertMsg (
      rowsWith (mkOverride 1500) == [ "forgejo" ]
    ) "mkOverride 1500 data beside default data is no longer dropped; revisit the documented limit";
    pkgs.runCommand "connector-registration-drops-weak-data-beside-default" { } "touch $out";
}
