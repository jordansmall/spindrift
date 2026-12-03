# One case per row of each removed-surface table, generated from the rows, so a
# row is its own case: deleting a row deletes its case and no check names a row.
# Each check collects every failing case, so one bad row does not hide another.
{
  pkgs,
  nixpkgs,
  system,
  flake-parts,
  ...
}:
let
  inherit (pkgs.lib)
    assertMsg
    concatLists
    concatMap
    concatStringsSep
    filterAttrs
    hasInfix
    hasSuffix
    init
    isOption
    last
    mapAttrsToList
    optional
    optionals
    recursiveUpdate
    setAttrByPath
    splitString
    ;
  schema = import ../../lib/env-schema.nix;
  removedKnobs = import ../../lib/removed-knobs.nix;
  resolveNixPath = import ../../lib/nixpath.nix;

  # Env names are [A-Z_]+, so a non-word character bounds the whole word. Only
  # a whole-line comment is skipped, so a trailing comment still counts as a
  # read. It matches the row's exact env: a computed gate built from a
  # fragment of the name is not caught.
  readsEnv =
    lines: env:
    builtins.any (l: builtins.match "(.*[^A-Za-z0-9_])?${env}([^A-Za-z0-9_].*)?" l != null) (
      builtins.filter (l: builtins.match "[[:space:]]*#.*" l == null) lines
    );
  entrypointReads = readsEnv (splitString "\n" (builtins.readFile ../../agent/entrypoint.sh));

  # One failing-case line, labelled with the case's id.
  failIn =
    id: cond: msg:
    optional cond "${id}: ${msg}";
  succeeds = value: (builtins.tryEval value).success;

  consumerWith =
    spindrift:
    flake-parts.lib.mkFlake
      {
        inputs = {
          inherit nixpkgs;
          self = {
            outPath = ../../.;
          };
        };
      }
      {
        systems = [ system ];
        imports = [ ../../lib/flakeModule.nix ];
        # Recursive, so a removed knob under infra is not shadowed by it.
        perSystem.spindrift = recursiveUpdate spindrift {
          infra.image.packages = p: [ p.hello ];
        };
      };
  evaluates = consumer: succeeds (consumer.packages.${system} ? spindrift);
  mkHarnessWith =
    defaults:
    import ../../lib/mkHarness.nix {
      inherit nixpkgs system defaults;
      packages = p: [ p.hello ];
    };
  mkHarnessEvaluates = defaults: succeeds ((mkHarnessWith defaults) ? spindrift);

  # A control is the same expression with the surface unset, so a rejection
  # cannot be an unrelated eval failure.
  controlFailures =
    optional (
      !(evaluates (consumerWith { }))
    ) "control: a consumer with no removed surface set must evaluate"
    ++ optional (!(mkHarnessEvaluates { })) "control: mkHarness with no defaults must evaluate";

  assertNoFailures =
    name: failures:
    assert assertMsg (failures == [ ])
      "${name}: ${toString (builtins.length failures)} failing case(s):\n${concatStringsSep "\n" failures}";
    pkgs.runCommand name { } "touch $out";

  # Pins the helper's message choice, not mkHarness's wiring of it.
  defaultsKeyError = import ../../lib/defaults-key-error.nix {
    lib = pkgs.lib;
    validKeys = [ ];
  };
  removedKnobHits = import ../../lib/removed-knob-hits.nix { inherit (pkgs) lib; };

  # The module's declared options, not an eval of a Consumer: tryEval cannot
  # tell the hidden removed-knob option from the module system's generic
  # "option does not exist", so deleting the declaration would stay green.
  spindriftOptions =
    (flake-parts.lib.evalFlakeModule
      {
        inputs = {
          inherit nixpkgs;
          self.outPath = ../../.;
        };
      }
      {
        systems = [ system ];
        imports = [ ../../lib/flakeModule.nix ];
      }
    ).options.perSystem.type.getSubOptions
      [ "perSystem" ];
  # Walks submodule option sets segment by segment; a nested option is not
  # reachable as a plain attr path on the parent set.
  declares =
    path:
    let
      step =
        acc: seg:
        if acc == null || !(acc ? ${seg}) then
          null
        # Only an option has a type to descend through; a plain nested set is walked as-is.
        else if isOption acc.${seg} then
          acc.${seg}.type.getSubOptions acc.${seg}.loc
        else
          acc.${seg};
      parent = builtins.foldl' step spindriftOptions.spindrift (init path);
    in
    parent != null && parent ? ${last path};

  # The failures of one removed-knob row. An env-only row (a Connector-declared
  # knob with no flake option) omits flakePath and legacySection.
  knobCase =
    key: row:
    let
      pathOf = concatStringsSep "." row.flakePath;
      hasFlake = row ? flakePath;
      # A knob that was legacySettingsExempt never had a settings alias.
      hasLegacy = row ? legacySection;
      single = removedKnobHits { ${key} = row; };
      messagesOf = hits: map (h: h.message) hits;
      fail = failIn key;
    in
    fail
      (
        !(
          builtins.match ".*was removed.*" row.message != null
          && builtins.match ".*${row.env}.*" row.message != null
          && hasSuffix "; delete the setting" row.message
        )
      )
      "lib/removed-knobs.nix message must name ${row.env}, say it was removed, and end in \"; delete the setting\""
    ++
      fail (hasFlake && !(declares row.flakePath))
        "lib/flakeModule.nix must declare the hidden removed-knob option perSystem.spindrift.${pathOf}, or setting it fails with a generic \"option does not exist\""
    ++
      fail
        (
          hasLegacy
          && !(declares [
            "settings"
            row.legacySection
            key
          ])
        )
        "lib/flakeModule.nix must declare the hidden removed-knob option perSystem.spindrift.settings.${row.legacySection}.${key}, or setting it fails with a generic \"option does not exist\""
    ++ fail (
      schema ? ${key}
    ) "${key} is in lib/env-schema.nix, so it is not removed: drop its lib/removed-knobs.nix row"
    ++ fail (
      hasFlake && evaluates (consumerWith (setAttrByPath row.flakePath true))
    ) "setting perSystem.spindrift.${pathOf} must fail eval"
    # By value, not tryEval: the module system's own unset-option errors also
    # fail eval, so a deleted removed-knob arm would otherwise stay green.
    ++ fail (
      hasFlake && messagesOf (single.hits (setAttrByPath row.flakePath true)) != [ row.message ]
    ) "setting perSystem.spindrift.${pathOf} must hit exactly the row's message"
    ++ fail (
      hasLegacy
      && evaluates (consumerWith {
        settings.${row.legacySection}.${key} = true;
      })
    ) "setting perSystem.spindrift.settings.${row.legacySection}.${key} must fail eval"
    ++
      fail
        (
          hasLegacy
          && messagesOf (single.hits { settings.${row.legacySection}.${key} = true; }) != [ row.message ]
        )
        "setting perSystem.spindrift.settings.${row.legacySection}.${key} must hit exactly the row's message"
    ++ fail (mkHarnessEvaluates { ${key} = true; }) "mkHarness defaults.${key} must fail eval"
    ++ fail (
      defaultsKeyError { ${key} = true; } != "mkHarness: defaults.${key}: ${row.message}"
    ) "mkHarness defaults.${key} must throw the row's message, not the generic unknown-key one"
    # A removed knob the entrypoint still reads means the fork it switched
    # crept back in.
    ++ fail (entrypointReads row.env) "agent/entrypoint.sh must not read the removed ${row.env}: a line outside a whole-line comment names it";

  flakeRows = filterAttrs (_: row: row ? flakePath) removedKnobs;
  firstRowName = builtins.head (builtins.attrNames removedKnobs);
  fixtureEnvOnly = {
    env = "FIXTURE_ENV_ONLY";
    message = "FIXTURE_ENV_ONLY was removed: a fixture; delete the setting";
  };
  fixtureFlag = {
    env = "FIXTURE_FLAG";
    flakePath = [
      "fixture"
      "flag"
    ];
    message = "FIXTURE_FLAG was removed: a fixture; delete the setting";
  };

  # The flake module reads the table through lib/removed-knob-hits.nix, so
  # fixture rows exercise its `flakePath` guards even when the real table has
  # no env-only row; an unguarded read would break every Consumer eval.
  fixtureFailures =
    let
      flake = removedKnobHits (
        removedKnobs
        // {
          inherit fixtureEnvOnly fixtureFlag;
        }
      );
    in
    optional (
      builtins.length (flake.treeEntries null) != builtins.length (builtins.attrNames flakeRows) + 1
    ) "fixture: an env-only row must add no removed-knob option tree entry"
    ++ optional (
      flake.hits { } != [ ]
    ) "fixture: an env-only row must not hit on an empty Consumer config"
    ++ optional (
      map (h: h.message) (flake.hits (setAttrByPath fixtureFlag.flakePath true))
      != [ fixtureFlag.message ]
    ) "fixture: a set flakePath must still hit its own row alongside an env-only row"
    ++ optional (
      !(readsEnv [ "if [ \"\$${fixtureFlag.env}\" = 1 ]" ] fixtureFlag.env)
    ) "fixture: an entrypoint line testing the env must count as a read"
    ++ optional (
      !(readsEnv [ "${fixtureFlag.env}=1" ] fixtureFlag.env)
    ) "fixture: an entrypoint line assigning the env must count as a read"
    ++ optional (readsEnv [
      "# ${fixtureFlag.env}"
      "  # ${fixtureFlag.env}=1"
    ] fixtureFlag.env) "fixture: a whole-line comment naming the env must not count as a read"
    ++ optional (readsEnv [
      "X_${fixtureFlag.env}=1"
      "${fixtureFlag.env}_X=1"
    ] fixtureFlag.env) "fixture: a longer name containing the env must not count as a read";

  # A real row stripped of its flake paths must still pass every other case.
  strippedFailures = optionals (removedKnobs != { }) (
    knobCase firstRowName (
      builtins.removeAttrs removedKnobs.${firstRowName} [
        "flakePath"
        "legacySection"
      ]
    )
  );

  # Every removed choice of every schema entry, as one case per (key, value).
  choiceCases = concatLists (
    mapAttrsToList (
      key: entry:
      mapAttrsToList (value: row: {
        inherit
          key
          value
          row
          entry
          ;
      }) (entry.removedChoices or { })
    ) schema
  );
  removedChoiceError = import ../../lib/removed-choice-error.nix { lib = pkgs.lib; };
  choiceCase =
    {
      key,
      value,
      row,
      entry,
    }:
    let
      id = "${entry.env}=${value}";
      fail = failIn id;
      flakePath = splitString "." (resolveNixPath key entry);
    in
    # By value, not tryEval: the generic choices error also fails the build.
    fail (
      removedChoiceError schema { ${key} = value; } != "mkHarness: ${row.message}"
    ) "the removed choice must produce the row's message"
    ++ fail (mkHarnessEvaluates {
      ${key} = value;
    }) "mkHarness defaults.${key} must fail eval"
    ++ optionals (entry.flakeOption or false) (
      fail (evaluates (consumerWith (setAttrByPath flakePath value))) "setting perSystem.spindrift.${concatStringsSep "." flakePath} must fail eval"
    );

  # Every live choice of a schema entry that also has removed ones: the
  # removed-choice guard must let each through.
  liveChoiceCase =
    {
      key,
      value,
      entry,
    }:
    let
      fail = failIn "${entry.env}=${value}";
    in
    fail (
      removedChoiceError schema { ${key} = value; } != null
    ) "a live choice must raise no removed-choice error"
    ++ fail (
      !(mkHarnessEvaluates {
        ${key} = value;
      })
    ) "mkHarness defaults.${key} must evaluate for a live choice";
  liveChoiceCases = concatLists (
    mapAttrsToList (
      key: entry:
      map (value: { inherit key value entry; }) (
        builtins.filter (v: !(entry.removedChoices ? ${v})) (entry.choices or [ ])
      )
    ) (filterAttrs (_: entry: entry ? removedChoices) schema)
  );

  # Removed fragment variables: one case per row of lib/removed-fragment-vars.nix.
  fragmentVarTable = import ../../lib/removed-fragment-vars.nix;
  fragmentVarHits = import ../../lib/removed-fragment-var-hits.nix {
    lib = pkgs.lib;
  } fragmentVarTable;
  promptCorpusScan = import ../../lib/prompt-corpus-scan.nix;
  defaultIssuePrompt = builtins.readFile ../../templates/default/prompts/issue-prompt.md;
  mkHarnessWithPrompt =
    prompt:
    import ../../lib/mkHarness.nix {
      inherit nixpkgs system prompt;
      packages = p: [ p.hello ];
    };
  # A prompt is the default plus tokens, so no other build-time check can be
  # the reason for a rejection.
  promptWith = names: defaultIssuePrompt + concatStringsSep "" (map (n: "\n\${${n}}\n") names);
  promptSource = text: { "prompt arg prompt" = promptCorpusScan.scan text; };
  severityOf = row: row.severity or "removed";
  fragmentVarRowsOf = severity: filterAttrs (_: row: severityOf row == severity) fragmentVarTable;
  deprecatedFragmentVars = fragmentVarRowsOf "deprecated";

  # The token is in a prompt, so the case runs text -> scan -> message, and
  # mkHarness must refuse it rather than render the literal.
  removedFragmentVarCase =
    name: row:
    let
      fail = failIn name;
      message = fragmentVarHits.removedError (promptSource (promptWith [ name ]));
    in
    fail (
      message == null
      || !(hasInfix "prompt arg prompt: \${${name}} (removed in issue #${toString row.issue})" message)
    ) "a prompt naming it must produce the removed-variable message with the row's issue"
    ++ fail (succeeds (
      mkHarnessWithPrompt (promptWith [ name ]) ? spindrift
    )) "mkHarness must fail eval on a prompt naming it";

  deprecatedHarness = mkHarnessWithPrompt (promptWith (builtins.attrNames deprecatedFragmentVars));
  deprecatedWarnings = concatStringsSep "\n" deprecatedHarness.internals.deprecatedFragmentVarWarnings;
  deprecatedFragmentVarCase =
    name: row:
    failIn name (
      !hasInfix "\${${name}} in prompt arg prompt (deprecated in issue #${toString row.issue}); use \${${row.replacement}} instead" deprecatedWarnings
    ) "a prompt naming it must warn, naming the issue and the replacement";
in
{
  # A removed knob set by a Consumer fails evaluation with the row's message,
  # whether through the flake option, the legacy settings alias or `defaults`.
  removed-knob-rejected = assertNoFailures "removed-knob-rejected" (
    controlFailures
    ++ optional (defaultsKeyError { } != null) "control: no defaults keys must raise no error"
    ++ concatLists (mapAttrsToList knobCase removedKnobs)
    ++ strippedFailures
    ++ fixtureFailures
  );

  # A knob set to a removed choice fails evaluation with the choice's message.
  removed-choice-rejected = assertNoFailures "removed-choice-rejected" (
    controlFailures
    ++ optional (
      removedChoiceError schema { } != null
    ) "control: an unset knob must raise no removed-choice error"
    ++ concatMap choiceCase choiceCases
    ++ concatMap liveChoiceCase liveChoiceCases
  );

  # A removed fragment variable in a prompt fails evaluation with the removed
  # message; a deprecated one still evaluates and warns, naming its replacement.
  removed-fragment-var-rejected = assertNoFailures "removed-fragment-var-rejected" (
    optional (
      fragmentVarHits.removedError (promptSource defaultIssuePrompt) != null
    ) "control: a prompt naming no removed variable must raise no removed-variable error"
    ++ optional (
      !(succeeds (mkHarnessWithPrompt defaultIssuePrompt ? spindrift))
    ) "control: mkHarness with the default prompt must evaluate"
    ++ concatLists (mapAttrsToList removedFragmentVarCase (fragmentVarRowsOf "removed"))
    ++ optionals (deprecatedFragmentVars != { }) (
      optional (
        !(succeeds (deprecatedHarness ? spindrift))
      ) "mkHarness must still evaluate a prompt naming every deprecated variable"
      ++ concatLists (mapAttrsToList deprecatedFragmentVarCase deprecatedFragmentVars)
    )
  );
}
