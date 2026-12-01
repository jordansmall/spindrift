# Every committed generated artifact must stay in sync with its schema source.
# These guards share their renderers with `nix run .#regen` via
# lib/renderers.nix (the connector-protocol checks, via
# lib/connector-protocol/render.nix), so a guard and the regenerator cannot
# drift (issue #402).
{
  pkgs,
  fixtures,
  nixpkgs,
  system,
  config,
  ...
}:
let
  inherit (fixtures) harness;
  renderers = import ../../lib/renderers.nix;
  connectorProtocol = import ../../lib/connector-protocol;
  connectorProtocolRender = import ../../lib/connector-protocol/render.nix;
  sdkBinding = import ../../lib/connector-protocol/sdk.nix;
  driverRegistry = import ../../lib/drivers/default.nix { inherit (pkgs) lib; };
  inherit (import ../../lib/driver-map.nix) placedPath exampleDriver;
  schema = import ../../lib/env-schema.nix;
  # Shared with nix/regen.nix's marker-splice loop so a block's marker
  # literals and renderer call are typed exactly once (issue #2948).
  documentedFacts = import ../../lib/documented-facts.nix { inherit (pkgs) lib; };
  # Also imported by nix/checks/baked-skills.nix, so the two files never fork
  # hand-mirrored copies of the marker splice (issue #2949).
  documentedFactChecker = import ../../lib/documented-fact-checker.nix { inherit pkgs; };
  # regen-postsplice-dispatch-guard below exercises the exact per-row
  # postSplice dispatch `nix run .#regen` uses (issue #2949).
  regen = import ../regen.nix { inherit pkgs; };
  # Shared with nix/checks/promptassembly.nix's regen-goldens-app-wiring so
  # the two app-wiring guards cannot fork hand-copied variants (issue #3192).
  mkAppWiringCheck = import ../../lib/app-wiring-check.nix { inherit pkgs; };
  # One import shared by all three consumers of the byName and roster worked
  # examples instead of three copies (issue #2572 round 2).
  structuralTemplateExamples = import ../../lib/structural-template-examples.nix {
    inherit (pkgs) lib;
  };
  rosterLib = import ../../lib/roster.nix { inherit (pkgs) lib; };
  # Parses an example's rendered `lines` back as Nix. That rendered text is
  # what a Consumer pastes, and a renderer bug can desync it from the backing
  # `.example` value. builtins.toFile writes at eval time with no derivation
  # build, so this is not import-from-derivation. Gotcha: a genuine syntax
  # error in `lines` crashes eval before tryEval below can catch it.
  evalExampleLines =
    entry:
    let
      key = builtins.elemAt entry.path (builtins.length entry.path - 1);
      src = "{ ${builtins.concatStringsSep "\n" entry.lines} }";
    in
    (import (builtins.toFile "structural-example-${key}.nix" src)).${key};
  defaultModelFixture = import ../../lib/default-model-fixture.nix;
  legacySettingsSection = import ../../lib/legacy-settings-section.nix;

  # Defined once so schema-secret-choices-guard and schema-choices-default-guard
  # can exercise the predicate against an injected schema, not only the real
  # one (issue #872).
  schemaChoiceIssues =
    schema:
    let
      inherit (pkgs.lib) filter;
      withChoices = filter (e: e ? choices) (builtins.attrValues schema);
    in
    {
      badShape = filter (
        e: !(builtins.isList e.choices) || e.choices == [ ] || !(builtins.all builtins.isString e.choices)
      ) withChoices;
      badDefault = filter (e: (e ? default) && !(builtins.elem e.default e.choices)) withChoices;
      badSecret = filter (e: e.secret or false) withChoices;
      # A choices knob must declare a default: mkHarness's choiceViolations
      # resolves a missing one to "", never a choice, and throws for every
      # Consumer (issue #2619).
      missingDefault = filter (e: !(e ? default)) withChoices;
    };

  # Throws on a bad schema, else returns it unchanged. The guards below run
  # this exact path, so dropping the badSecret or missingDefault assert here
  # turns schema-secret-choices-guard or schema-choices-default-guard red
  # rather than leaving it silently green.
  assertSchemaChoicesOk =
    schema:
    let
      inherit (pkgs.lib) assertMsg concatStringsSep;
      issues = schemaChoiceIssues schema;
    in
    assert assertMsg (issues.badShape == [ ])
      "lib/env-schema.nix: choices must be a non-empty list of strings for: ${
        concatStringsSep ", " (map (e: e.env) issues.badShape)
      }";
    assert assertMsg (issues.badDefault == [ ])
      "lib/env-schema.nix: default is not a member of choices for: ${
        concatStringsSep ", " (map (e: e.env) issues.badDefault)
      }";
    assert assertMsg (issues.missingDefault == [ ])
      "lib/env-schema.nix: choices requires a default (mkHarness would reject every Consumer) for: ${
        concatStringsSep ", " (map (e: e.env) issues.missingDefault)
      }";
    assert assertMsg (issues.badSecret == [ ])
      "lib/env-schema.nix: choices is not supported on secret knobs — renderers only ever honor choices on nonSecret knobs (secrets get a --*-file flag, never a value-taking one): ${
        concatStringsSep ", " (map (e: e.env) issues.badSecret)
      }";
    schema;

  # Throws if the choices-bearing knob set differs from the set pinned here,
  # else returns the schema unchanged. schema-choices and
  # schema-choices-knobset-guard both run this path, so dropping the assert
  # turns the guard red (issue #2519).
  assertChoiceKnobSetOk =
    schema:
    let
      inherit (pkgs.lib)
        assertMsg
        attrNames
        concatStringsSep
        filter
        sort
        ;
      choiceKnobNames = sort builtins.lessThan (filter (n: schema.${n} ? choices) (attrNames schema));
      expectedChoiceKnobNames = sort builtins.lessThan [
        "mergeMode"
        "codeForge"
        "issueTracker"
        "overlapGate"
        "mergeMethod"
        "syncMethod"
        "jiraDeployment"
        "boxForgeAndIssueAccess"
        "networkMode"
        "signalCarrier"
      ];
    in
    assert assertMsg (choiceKnobNames == expectedChoiceKnobNames)
      "lib/env-schema.nix: choices-bearing knob set changed — expected exactly [ ${concatStringsSep " " expectedChoiceKnobNames} ], got [ ${concatStringsSep " " choiceKnobNames} ]; pin the new/removed knob's exact choices list in nix/checks/schema-drift.nix's schema-choices check (issue #2519)";
    schema;

  # Marker consistency for lib/env-schema.nix's intKind/hostConfig/hostDerived
  # fields (issue #2363). Factored out so the guard can exercise this exact
  # predicate against an injected schema. "Int member" means an int-typed knob
  # (flagKind) carrying neither of the schema's two non-membership signals,
  # secret and boxEnvOnly.
  markerConsistencyIssues =
    schema:
    let
      inherit (pkgs.lib) filter attrValues elem;
      entries = attrValues schema;
      # flagKind, the same answer typeClass in lib/renderers.nix reads, so a
      # kind = "int" member needs intKind just like an int-defaulted one.
      isIntTyped = e: renderers.flagKind e == "int";
      isFloatTyped = e: builtins.isFloat (e.default or null);
      isIntMember = e: isIntTyped e && !(e.secret or false) && !(e.boxEnvOnly or false);
    in
    {
      # Every int-typed, non-secret, non-boxEnvOnly (host-config) member must
      # declare intKind so loadConfig() knows which parser (PositiveInt vs
      # NonnegInt) it takes.
      missingIntKind = filter (e: isIntMember e && !(e ? intKind)) entries;
      intKindOnNonInt = filter (e: (e ? intKind) && !(isIntTyped e)) entries;
      # An explicit kind types a knob with no default (e.g. a Box-only int knob
      # unset by default); with a default, flagKind lets kind win over it, so an
      # int default and kind must agree in both directions.
      kindDefaultMismatch = filter (
        e: (e ? kind) && (e ? default) && ((e.kind == "int") != builtins.isInt e.default)
      ) entries;
      # A typo like "positve" would otherwise pass the presence and
      # int-typedness checks silently.
      badIntKindValue = filter (
        e:
        (e ? intKind)
        && !(elem e.intKind [
          "positive"
          "nonneg"
        ])
      ) entries;
      # hostDerived implies host-config membership, so it must not also carry
      # a non-membership signal (secret, boxEnvOnly).
      hostDerivedExcluded = filter (
        e: (e.hostDerived or false) && ((e.secret or false) || (e.boxEnvOnly or false))
      ) entries;
      # hostGitConfigKey names the host git config key a knob falls back to,
      # which only a knob the Box also receives (hostDerived and boxEnv) has;
      # such a knob must declare it, and no other knob may carry it.
      hostGitConfigKeyMismatch = filter (
        e: ((e.hostDerived or false) && (e.boxEnv or false)) != (e ? hostGitConfigKey)
      ) entries;
      # emptyDisables is string-knobs-only and nothing else enforces that: on a
      # bool knob it is redundant with the bool rule, and on an
      # int/float/secret/hostDerived knob flagEmptyDisables still emits it, so
      # FlagEntry.EmptyIsSetting would drive the deprecation warning and
      # resolveBoxEnvVar while LoadKnobs' loaderLine cascade (lib/renderers.nix)
      # ignores an empty value.
      emptyDisablesOnNonString = filter (
        e:
        (e.emptyDisables or false)
        && (
          renderers.flagKind e == "bool"
          || isIntTyped e
          || isFloatTyped e
          || (e.secret or false)
          || (e.hostDerived or false)
        )
      ) entries;
    };

  # Throws on a bad schema, else returns it unchanged. The guard below runs
  # this exact path, so dropping any of its asserts makes that guard fail
  # rather than stay silently green.
  assertMarkerConsistencyOk =
    schema:
    let
      inherit (pkgs.lib) assertMsg concatStringsSep;
      issues = markerConsistencyIssues schema;
    in
    assert assertMsg (issues.missingIntKind == [ ])
      "lib/env-schema.nix: every int-typed, non-secret, non-boxEnvOnly member must declare intKind: ${
        concatStringsSep ", " (map (e: e.env) issues.missingIntKind)
      }";
    assert assertMsg (issues.intKindOnNonInt == [ ])
      "lib/env-schema.nix: intKind must only appear on int-typed members: ${
        concatStringsSep ", " (map (e: e.env) issues.intKindOnNonInt)
      }";
    assert assertMsg (issues.kindDefaultMismatch == [ ])
      "lib/env-schema.nix: an explicit kind must be \"int\" exactly when the default is an int: ${
        concatStringsSep ", " (map (e: e.env) issues.kindDefaultMismatch)
      }";
    assert assertMsg (issues.badIntKindValue == [ ])
      "lib/env-schema.nix: intKind must be exactly \"positive\" or \"nonneg\": ${
        concatStringsSep ", " (map (e: e.env) issues.badIntKindValue)
      }";
    assert assertMsg (issues.hostDerivedExcluded == [ ])
      "lib/env-schema.nix: hostDerived implies host-config membership — must not also be secret or boxEnvOnly: ${
        concatStringsSep ", " (map (e: e.env) issues.hostDerivedExcluded)
      }";
    assert assertMsg (issues.hostGitConfigKeyMismatch == [ ])
      "lib/env-schema.nix: hostGitConfigKey must be declared on exactly the hostDerived members that are also boxEnv: ${
        concatStringsSep ", " (map (e: e.env) issues.hostGitConfigKeyMismatch)
      }";
    assert assertMsg (issues.emptyDisablesOnNonString == [ ])
      "lib/env-schema.nix: emptyDisables must only appear on string-typed members: ${
        concatStringsSep ", " (map (e: e.env) issues.emptyDisablesOnNonString)
      }";
    schema;

  structuralPaths = import ../../lib/structural-paths.nix;
  byNamePaths = import ../../lib/byname-paths.nix;
  extraOptionPaths = import ../../lib/extra-option-paths.nix;
  resolveNixPath = import ../../lib/nixpath.nix;
  # Renders each segment-list value of a paths attrset as its dotted string,
  # so allNixPaths below does not repeat the same map once per source.
  dotted = attrs: map (pkgs.lib.concatStringsSep ".") (pkgs.lib.attrValues attrs);

  # Computed once rather than inside each collision guard, so a regression in
  # this fold-in, such as dropping the extraOptionPaths splice, is visible to every
  # consumer instead of one guard recomputing its own copy (issue #2731).
  allNixPaths =
    let
      inherit (pkgs.lib)
        attrNames
        filter
        ;
      flakeOptionNames = filter (n: schema.${n}.flakeOption or false) (attrNames schema);
    in
    (map (n: resolveNixPath n schema.${n}) flakeOptionNames)
    ++ (dotted structuralPaths)
    ++ (dotted extraOptionPaths);

  # Frozen ground truth, in its own file so it is not a fourth hand-copy of a
  # knob list living only in this check (issue #2522).
  preFreezeFlakeOptionNames = import ../../lib/pre-freeze-flake-options.nix;

  # Every flakeOption knob needs a lib/legacy-settings-section.nix row or an
  # explicit legacySettingsExempt (a knob added after the ADR 0037 Pass 2
  # freeze, which never had a settings.<section> alias to preserve), and every
  # row must still name a live flakeOption knob: checking key existence alone
  # would miss a knob demoted to flakeOption = false; (issue #2522).
  legacySettingsSectionIssues =
    { legacySettingsSection, schema }:
    let
      inherit (pkgs.lib) filter attrNames elem;
      flakeOptionNames = filter (n: schema.${n}.flakeOption or false) (attrNames schema);
    in
    {
      missing = filter (
        n: !(schema.${n}.legacySettingsExempt or false) && !(legacySettingsSection ? ${n})
      ) flakeOptionNames;
      stale = filter (n: !(schema.${n}.flakeOption or false)) (attrNames legacySettingsSection);
      # A knob marked legacySettingsExempt that still appears in the frozen
      # pre-freeze list predates the freeze, so it had a real old alias: the
      # exemption is wrong and it needs a real row instead.
      wronglyExempt = filter (
        n: (schema.${n}.legacySettingsExempt or false) && elem n preFreezeFlakeOptionNames
      ) flakeOptionNames;
    };

  # Throws on a bad map/schema pair, else returns legacySettingsSection
  # unchanged. The coverage guard runs this exact path, so dropping any of the
  # three asserts makes that guard fail rather than stay silently green.
  assertLegacySettingsSectionOk =
    { legacySettingsSection, schema }:
    let
      inherit (pkgs.lib) assertMsg concatStringsSep;
      issues = legacySettingsSectionIssues { inherit legacySettingsSection schema; };
    in
    assert assertMsg (issues.missing == [ ])
      "lib/legacy-settings-section.nix: every flakeOption knob must have a row here or be lib/env-schema.nix legacySettingsExempt = true;: ${concatStringsSep ", " issues.missing}";
    assert assertMsg (issues.stale == [ ])
      "lib/legacy-settings-section.nix: entry has no matching lib/env-schema.nix knob (stale alias) -- remove it: ${concatStringsSep ", " issues.stale}";
    assert assertMsg (issues.wronglyExempt == [ ])
      "lib/env-schema.nix: legacySettingsExempt = true; but the knob appears in the frozen list in lib/pre-freeze-flake-options.nix (imported as preFreezeFlakeOptionNames), i.e. it predates the ADR 0037 Pass 2 freeze and had a real old settings.<section> alias -- give it a real lib/legacy-settings-section.nix row instead of an exemption: ${concatStringsSep ", " issues.wronglyExempt}";
    legacySettingsSection;

  # Uniqueness and prefix-disjointness over a flat list of dotted nixPath
  # strings, factored out so a guard can inject a synthetic path set.
  nixPathIssues =
    nixPaths:
    let
      inherit (pkgs.lib) filter splitString;
      segmentsOf = p: splitString "." p;
      isPrefixOf =
        a: b:
        let
          la = builtins.length a;
        in
        la <= builtins.length b && a == (builtins.genList (i: builtins.elemAt b i) la);
      pairs = builtins.concatMap (
        i:
        map (j: {
          a = builtins.elemAt nixPaths i;
          b = builtins.elemAt nixPaths j;
        }) (filter (j: j != i) (builtins.genList (x: x) (builtins.length nixPaths)))
      ) (builtins.genList (x: x) (builtins.length nixPaths));
    in
    {
      collidingPairs = filter (p: isPrefixOf (segmentsOf p.a) (segmentsOf p.b)) (
        filter (p: p.a != p.b) pairs
      );
      duplicatePaths = filter (p: p.a == p.b) pairs;
    };

  # Throws on a non-disjoint or non-unique path set, else returns it
  # unchanged. The messages name no source file on purpose: the colliding path
  # may be a flakeOption knob or a structural domain-tree leaf.
  assertNixPathsOk =
    nixPaths:
    let
      inherit (pkgs.lib) assertMsg concatStringsSep;
      issues = nixPathIssues nixPaths;
    in
    assert assertMsg (issues.duplicatePaths == [ ])
      "flake nixPath values must be unique — duplicate: ${
        concatStringsSep ", " (map (p: p.a) issues.duplicatePaths)
      }";
    assert assertMsg (issues.collidingPairs == [ ])
      "flake nixPath values must be prefix-disjoint (no leaf may be an ancestor of another) — colliding pair: ${
        concatStringsSep ", " (map (p: "${p.a} vs ${p.b}") issues.collidingPairs)
      }";
    nixPaths;

  # Injects a synthetic path nesting under `leaf` into the real allNixPaths,
  # runs it through assertNixPathsOk (the function the real check calls), and
  # asserts eval failed, so the collision was rejected and not accepted.
  mkNixPathCollisionGuard =
    { name, leaf }:
    let
      inherit (pkgs.lib) assertMsg;
      badPaths = allNixPaths ++ [ "${leaf}.injected" ];
      result = builtins.tryEval (assertNixPathsOk badPaths);
    in
    assert assertMsg (!result.success)
      "${name}: expected assertNixPathsOk to reject a synthetic path nesting under the leaf ${leaf}, but it evaluated successfully";
    pkgs.runCommand name { } "touch $out";

  # One gofmt-then-diff body for each single-file, gofmt-normalized Go codegen
  # drift check (issue #5710): gofmt the raw renderer output the way `nix run .#regen` does, then diff it
  # against the committed file.
  mkGofmtDriftCheck =
    {
      name,
      rendered,
      committedPath,
      source,
    }:
    pkgs.runCommand name
      {
        nativeBuildInputs = [ pkgs.go ];
        raw = pkgs.writeText "${baseNameOf committedPath}.raw" rendered;
        committed = ../../. + "/${committedPath}";
      }
      ''
        gofmt "$raw" > generated.go
        diff generated.go "$committed" \
          || { echo ${pkgs.lib.escapeShellArg "${committedPath} is out of sync with ${source} — regenerate it with `nix run .#regen`"} >&2; exit 1; }
        touch $out
      '';

  # Anti-vacuity check for lib/default-model-fixture.nix (issue #2514): a
  # schema default bump with the fixture left un-updated must fail here. The
  # other direction matters too, so every model-shaped schema key (named
  # "model" or ending in "Model") must be present in the fixture, or the
  # fixture-side filterAttrs would silently never look at a new one.
  assertFixtureMatchesSchemaOk =
    { schema, fixtureSchemaDefaults }:
    let
      inherit (pkgs.lib)
        assertMsg
        filterAttrs
        concatStringsSep
        attrNames
        hasSuffix
        filter
        ;
      mismatches = filterAttrs (
        schemaKey: expected: (schema.${schemaKey}.default or null) != expected
      ) fixtureSchemaDefaults;
      isModelShaped = name: name == "model" || hasSuffix "Model" name;
      missingFromFixture = filter (name: isModelShaped name && !(fixtureSchemaDefaults ? ${name})) (
        attrNames schema
      );
    in
    assert assertMsg (missingFromFixture == [ ])
      "lib/default-model-fixture.nix: schemaDefaults is missing model-shaped lib/env-schema.nix keys -- a new *Model schema default was added but the fixture was never updated to mirror it -- missing keys: ${concatStringsSep ", " missingFromFixture} -- update the fixture (issue #2514)";
    assert assertMsg (mismatches == { })
      "lib/default-model-fixture.nix: schemaDefaults has drifted from lib/env-schema.nix's own .default values -- mismatched keys: ${concatStringsSep ", " (attrNames mismatches)} -- update the fixture (issue #2514)";
    fixtureSchemaDefaults;

  # Checks MIGRATING.md's generated legacy-settings-to-domain-tree mapping
  # table against `generated` (issue #2558). Built on assertMarkedBlockOk so
  # the guard below can run this exact path against a synthetic doc.
  assertLegacySettingsMappingDocOk =
    { docSrc, generated }:
    assertMarkedBlockOk {
      blockName = "LEGACY SETTINGS MAPPING";
      sourceDesc = "lib/legacy-settings-section.nix";
      docPath = "MIGRATING.md";
      beginMarker = "<!-- BEGIN GENERATED LEGACY SETTINGS MAPPING -- nix run .#regen -- DO NOT EDIT -->\n";
      endMarker = "<!-- END GENERATED LEGACY SETTINGS MAPPING -->";
      inherit docSrc generated;
    };

  # Each marker-delimited sub-block lives in its own host file (a doc example
  # per ADR 0037, or a template, bash script, or Go source) and is checked the
  # same way: split docSrc on the markers and compare the committed slice
  # against generated, naming the blockName and sourceDesc that drifted.
  inherit (documentedFactChecker) assertMarkedBlockOk;

  # Every key in `keys` must appear in `generated` as a line whose left-hand
  # path is exactly placedPath's output. The expected path is re-derived
  # through placedPath rather than by calling the renderer again, so this
  # catches a renderer reverting to a hand-typed literal (issue #2557 review).
  assertRendererPathsResolveOk =
    { generated, keys }:
    let
      inherit (pkgs.lib)
        concatStringsSep
        filter
        splitString
        trim
        ;
      # The renderers right-pad each path to the block's widest before " = ",
      # and a substring check would also accept a wrong-but-prefix path such
      # as "git.merge" inside "git.merge.policy", so take the exact left side.
      lines = filter (l: l != "") (splitString "\n" generated);
      linePath = line: trim (builtins.head (splitString "=" line));
      actualPaths = map linePath lines;
      # A Driver-valued key's example renders under agents.drivers.claude
      # (ADR 0064), so the expected path moves with it.
      expectedPath = key: placedPath exampleDriver key schema.${key};
      missing = filter (key: !(builtins.elem (expectedPath key) actualPaths)) keys;
    in
    if missing == [ ] then
      true
    else
      throw "assertRendererPathsResolveOk: generated output is missing the placedPath-derived path for env-schema key(s): ${concatStringsSep ", " missing}";

  # The env-schema keys each settings-example renderer emits, shared between
  # settings-example-paths-resolve-nix-path and its guard sibling below.
  settingsExampleModelsKeys = [
    "model"
    "scoutModel"
    "reviewModel"
    "filerModel"
  ];
  settingsExampleLabelsKeys = [
    "label"
    "inProgressLabel"
    "failedLabel"
    "completeLabel"
  ];
  settingsExampleConfigKeys = [
    "baseBranch"
    "branchPrefix"
    "mergeMode"
    "mergeGuardPaths"
    "mergePollInterval"
    "mergePollTimeout"
    "maxParallel"
    "maxJobs"
  ];

  # builtins.listToAttrs silently keeps only the first of two rows sharing a
  # `name`, so a copy-pasted row name would delete that row's drift check from
  # the build with no warning. checkedMerge below guards the `//` case.
  duplicateNames =
    names:
    builtins.attrNames (
      pkgs.lib.filterAttrs (_: occurrences: builtins.length occurrences > 1) (
        builtins.groupBy (n: n) names
      )
    );

  # Returns `rows` unchanged, or throws if two share a `name`. The assert sits
  # at the head of the body so forcing the result to WHNF trips it, which is
  # all documentedFactChecks' listToAttrs and the guard's tryEval need.
  assertNoDuplicateRowNames =
    rows:
    let
      inherit (pkgs.lib) assertMsg concatStringsSep;
      dupes = duplicateNames (map (row: row.name) rows);
    in
    assert assertMsg (dupes == [ ])
      "documented-facts registry (lib/documented-facts.nix) has duplicate row name(s), which builtins.listToAttrs would silently collapse to the first one: ${concatStringsSep ", " dupes}";
    rows;

  # One named drift check per documentedFacts row (issue #2948). docPath is
  # read through `../../. + "/<docPath>"` because row.docPath is a runtime
  # string and Nix path interpolation needs a literal path prefix.
  documentedFactChecks = builtins.listToAttrs (
    map (row: {
      name = row.name;
      value =
        if (row.postSplice or null) == "gofmt" then
          documentedFactChecker.assertSplicedSpanOk {
            inherit (row)
              name
              blockName
              sourceDesc
              beginMarker
              endMarker
              generated
              ;
            file = ../../. + "/${row.docPath}";
            gofmt = true;
          }
        else
          let
            docSrc = builtins.readFile (../../. + "/${row.docPath}");
          in
          assert
            (assertMarkedBlockOk {
              inherit (row)
                blockName
                sourceDesc
                beginMarker
                endMarker
                docPath
                generated
                ;
              inherit docSrc;
            }) == docSrc;
          pkgs.runCommand row.name { } "touch $out";
    }) (assertNoDuplicateRowNames documentedFacts)
  );

  # `//`'s right-hand side silently wins on a key collision, unlike a literal
  # attrset with a duplicate key, which is a hard eval error. This restores
  # that safety, so a documentedFacts row named after an existing hand-written
  # check throws instead of silently replacing it (issue #2948).
  checkedMerge =
    a: b:
    let
      inherit (pkgs.lib) assertMsg concatStringsSep filter;
      collisions = filter (n: builtins.hasAttr n a) (builtins.attrNames b);
    in
    assert assertMsg (collisions == [ ])
      "checkedMerge: right-hand attrset name(s) collide with the left-hand attrset and would silently overwrite it: ${concatStringsSep ", " collisions}";
    a // b;
in
checkedMerge {
  # Regenerate with `nix run .#regen` when lib/drivers/*.nix changes (issues
  # #436, #5338, #5503).
  driver-descriptors-gen = mkGofmtDriftCheck {
    name = "driver-descriptors-gen";
    rendered = renderers.renderDriverDescriptorsGo driverRegistry.descriptorRows;
    committedPath = "cmd/launcher/internal/driver/descriptor_gen.go";
    source = "lib/drivers/*.nix";
  };

  # Regenerate with `nix run .#regen` when lib/dispatch-kinds/*.nix or
  # lib/prompt-contract.nix's outcomeStatusSets changes (issues #5668, #5670).
  dispatch-kinds-gen = mkGofmtDriftCheck {
    name = "dispatch-kinds-gen";
    rendered = renderers.renderDispatchKindsGo (import ../../lib/dispatch-kinds);
    committedPath = "cmd/launcher/internal/dispatchkind/kinds_gen.go";
    source = "lib/dispatch-kinds/*.nix or lib/prompt-contract.nix";
  };

  # dispatchkind.Default is rendered from the one row that sets `default =
  # true` (issue #5668), so the renderer must throw on zero or several. The
  # control proves the real rows render, so the negatives are not vacuous. Also
  # covers the unknown-attribute guards (misspelled attr, unknown prompts key,
  # row-set passRoles).
  dispatch-kinds-default-count =
    let
      inherit (pkgs.lib) assertMsg imap0;
      rows = import ../../lib/dispatch-kinds;
      render = rs: builtins.tryEval (renderers.renderDispatchKindsGo rs);
      noDefault = map (r: removeAttrs r [ "default" ]) rows;
      twoDefaults = imap0 (i: r: if i == 1 then r // { default = true; } else r) rows;
      tweakFirst = f: imap0 (i: r: if i == 0 then f r else r) rows;
      misspelledAttr = tweakFirst (r: r // { findinglabel = "x"; });
      unknownPrompt = tweakFirst (
        r:
        r
        // {
          prompts = (r.prompts or { }) // {
            reveiwer = "x.md";
          };
        }
      );
      setsPassRoles = tweakFirst (r: r // { passRoles = { }; });
    in
    assert assertMsg (render rows).success
      "dispatch-kinds-default-count (issue #5668): the real lib/dispatch-kinds rows must render successfully, but they failed -- the guard would be vacuous";
    assert assertMsg (!(render noDefault).success)
      "dispatch-kinds-default-count (issue #5668): renderDispatchKindsGo must reject rows where none sets `default = true`, but it rendered successfully";
    assert assertMsg (!(render twoDefaults).success)
      "dispatch-kinds-default-count (issue #5668): renderDispatchKindsGo must reject rows where two set `default = true`, but it rendered successfully";
    assert assertMsg (!(render misspelledAttr).success)
      "dispatch-kinds-default-count (issue #5668): renderDispatchKindsGo must reject a row with a misspelled attribute, but it rendered successfully";
    assert assertMsg (!(render unknownPrompt).success)
      "dispatch-kinds-default-count (issue #5668): renderDispatchKindsGo must reject a row with an unknown prompts key, but it rendered successfully";
    assert assertMsg (!(render setsPassRoles).success)
      "dispatch-kinds-default-count (issue #5668): renderDispatchKindsGo must reject a row that sets the renderer-supplied passRoles, but it rendered successfully";
    pkgs.runCommand "dispatch-kinds-default-count" { } "touch $out";

  # Regenerate with `nix run .#regen` when lib/connector-protocol/*.nix changes
  # (issue #7504).
  connector-protocol-gen = mkGofmtDriftCheck {
    name = "connector-protocol-gen";
    rendered = connectorProtocolRender.renderGo connectorProtocol;
    committedPath = "cmd/launcher/internal/connectorprotocol/protocol_gen.go";
    source = "lib/connector-protocol/*.nix";
  };

  # The SDK's protocol_gen.go files, one per package (issue #7505). regen
  # gofmts each, so the check does too.
  connector-protocol-sdk-gen =
    let
      files = connectorProtocolRender.renderSDK connectorProtocol sdkBinding;
    in
    pkgs.runCommand "connector-protocol-sdk-gen" { nativeBuildInputs = [ pkgs.go ]; } ''
      ${pkgs.lib.concatMapStrings (path: ''
        gofmt ${pkgs.writeText "protocol_gen.go" files.${path}} > generated.go
        diff generated.go ${../../. + "/${path}"} \
          || { echo ${pkgs.lib.escapeShellArg "${path} is out of sync with lib/connector-protocol/*.nix — regenerate it with `nix run .#regen`"} >&2; exit 1; }
      '') (builtins.attrNames files)}
      touch $out
    '';

  # The generated admit-case tests for core's Network host and the SDK fake
  # host (issue #7569). regen gofmts each, so the check does too.
  connector-protocol-admit-cases-gen =
    let
      files = connectorProtocolRender.renderAdmitCases connectorProtocol;
    in
    pkgs.runCommand "connector-protocol-admit-cases-gen" { nativeBuildInputs = [ pkgs.go ]; } ''
      ${pkgs.lib.concatMapStrings (path: ''
        gofmt ${pkgs.writeText "admitcases_gen_test.go" files.${path}} > generated.go
        diff generated.go ${../../. + "/${path}"} \
          || { echo ${pkgs.lib.escapeShellArg "${path} is out of sync with lib/connector-protocol/default.nix — regenerate it with `nix run .#regen`"} >&2; exit 1; }
      '') (builtins.attrNames files)}
      touch $out
    '';

  # regen writes the schema verbatim, so a byte diff is the exact freshness test.
  connector-protocol-schema-gen =
    pkgs.runCommand "connector-protocol-schema-gen"
      {
        rendered = pkgs.writeText "protocol.schema.json" (
          connectorProtocolRender.renderSchema connectorProtocol
        );
        committed = ../../cmd/launcher/internal/connectorprotocol/protocol.schema.json;
      }
      ''
        diff -u "$committed" "$rendered" \
          || { echo "cmd/launcher/internal/connectorprotocol/protocol.schema.json is out of sync with lib/connector-protocol/*.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  # The renderers validate the description (issue #7504), so each rejection
  # needs a real description that renders first, else a negative is vacuous.
  # deepSeq forces both rendered strings inside tryEval: a throw hidden in a
  # lazy part would otherwise escape it.
  connector-protocol-rows =
    let
      inherit (pkgs.lib) assertMsg imap0 splitString;
      render =
        d:
        builtins.tryEval (
          builtins.deepSeq [
            (connectorProtocolRender.renderGo d)
            (connectorProtocolRender.renderSchema d)
            (connectorProtocolRender.renderSDK d sdkBinding)
            (connectorProtocolRender.renderAdmitCases d)
          ] true
        );
      tweakFirst =
        f:
        connectorProtocol
        // {
          methods = imap0 (i: m: if i == 0 then f m else m) connectorProtocol.methods;
        };
      rejects =
        what: d:
        assertMsg (!(render d).success)
          "connector-protocol-rows (issue #7504): the renderers must reject ${what}, but they rendered it successfully";
      rejectsBinding =
        what: b:
        assertMsg
          (
            !(builtins.tryEval (builtins.deepSeq (connectorProtocolRender.renderSDK connectorProtocol b) true))
            .success
          )
          "connector-protocol-rows (issue #7505): renderSDK must reject ${what}, but it rendered successfully";
      first = builtins.head connectorProtocol.methods;
      axis = builtins.head (splitString "." first.name);
      targetBinding.forge.structs = [
        {
          name = "Target";
          type = "target";
          fields = [
            "api"
            "repo"
          ];
        }
      ];
    in
    assert assertMsg (render connectorProtocol).success
      "connector-protocol-rows (issue #7504): the real lib/connector-protocol description must render with both renderers, but it failed -- the guard would be vacuous";
    assert
      let
        tweakFirstRule =
          f:
          connectorProtocol
          // {
            admitCases = connectorProtocol.admitCases // {
              rules = imap0 (i: r: if i == 0 then f r else r) connectorProtocol.admitCases.rules;
            };
          };
        tweakFirstCase =
          f: tweakFirstRule (r: r // { cases = imap0 (i: c: if i == 0 then f c else c) r.cases; });
        firstCase = builtins.head (builtins.head connectorProtocol.admitCases.rules).cases;
      in
      rejects "an admit case with both admit and refuse" (tweakFirstCase (c: c // { admit = true; }))
      && rejects "an admit case with neither admit nor refuse" (
        tweakFirstCase (c: removeAttrs c [ "refuse" ])
      )
      && rejects "an admit case with an unknown field" (tweakFirstCase (c: c // { reason = "x"; }))
      && rejects "an admit case with an empty refuse" (tweakFirstCase (c: c // { refuse = ""; }))
      && rejects "a duplicate admit case name in a rule" (
        tweakFirstRule (r: r // { cases = r.cases ++ [ firstCase ]; })
      )
      && rejects "a duplicate admit rule name" (
        connectorProtocol
        // {
          admitCases = connectorProtocol.admitCases // {
            rules = connectorProtocol.admitCases.rules ++ [
              (builtins.head connectorProtocol.admitCases.rules)
            ];
          };
        }
      )
      && rejects "an admit route missing path" (
        connectorProtocol
        // {
          admitCases = connectorProtocol.admitCases // {
            routes = [ (removeAttrs (builtins.head connectorProtocol.admitCases.routes) [ "path" ]) ];
          };
        }
      );
    assert rejects "a method missing resultCheck" (tweakFirst (m: removeAttrs m [ "resultCheck" ]));
    assert rejects "a method missing retry" (tweakFirst (m: removeAttrs m [ "retry" ]));
    assert rejects "a method missing capability" (tweakFirst (m: removeAttrs m [ "capability" ]));
    assert rejects "a method with a misspelled field" (
      tweakFirst (m: m // { resultcheck = "decode"; })
    );
    assert rejects "a method naming an undeclared capability" (
      tweakFirst (m: m // { capability = "${axis}.nonesuch"; })
    );
    assert rejects "a method with an unknown resultCheck" (
      tweakFirst (m: m // { resultCheck = "nonesuch"; })
    );
    assert rejects "a method whose doneOn names an unknown class" (
      tweakFirst (
        m:
        m
        // {
          retry = {
            safe = true;
            doneOn = [ "nonesuch" ];
          };
        }
      )
    );
    assert rejects "a doneOn on a method that is not retry-safe" (
      tweakFirst (
        m:
        m
        // {
          retry = {
            safe = false;
            doneOn = [ "not-found" ];
          };
        }
      )
    );
    assert rejects "a duplicate method name" (
      connectorProtocol // { methods = connectorProtocol.methods ++ [ first ]; }
    );
    assert rejects "a duplicate reason" (
      connectorProtocol
      // {
        reasons = connectorProtocol.reasons ++ [ (builtins.head connectorProtocol.reasons) ];
      }
    );
    assert rejects "a passRole naming an undeclared role" (
      connectorProtocol
      // {
        hostLine = connectorProtocol.hostLine // {
          passRoles = connectorProtocol.hostLine.passRoles // {
            review = "nonesuch";
          };
        };
      }
    );
    # The SDK binding spells description values; it must name real ones.
    assert rejectsBinding "an SDK binding keyed by a capability the forge axis lacks" {
      forge.caps."forge.nonesuch" = "CapNonesuch";
    };
    assert rejectsBinding "an SDK binding keyed by a method the tracker axis lacks" {
      tracker.methods."tracker.nonesuch" = "CapNonesuch";
    };
    assert rejectsBinding "an SDK binding keyed by an unknown limit" {
      connector.limits = [ "nonesuch" ];
    };
    assert rejectsBinding "an SDK binding naming a role the host line lacks" {
      driver.roles.nonesuch = "NonesuchRole";
    };
    assert rejectsBinding "an SDK binding name that is not an exported Go identifier" {
      forge.caps."forge.prs" = "capPRs";
    };
    assert rejectsBinding "an SDK binding for an unknown package" {
      nonesuch = { };
    };
    assert rejectsBinding "an SDK binding with an unknown field" {
      forge.nonesuch = { };
    };
    assert rejectsBinding "an SDK binding that names two constants alike" {
      forge.caps = {
        "forge.prs" = "CapProbe";
        "forge.probe" = "CapProbe";
      };
    };
    # A bound struct's field set is the description's: the controls differ from
    # this accepted binding in one field only.
    assert assertMsg
      (builtins.tryEval (
        builtins.deepSeq (connectorProtocolRender.renderSDK connectorProtocol targetBinding) true
      )).success
      "connector-protocol-rows (issue #7505): renderSDK must render a struct bound to every field of its shape, but it failed -- the struct controls would be vacuous";
    assert rejectsBinding "an SDK struct with a field its description shape lacks" {
      forge.structs = [
        (
          builtins.head targetBinding.forge.structs
          // {
            fields = [
              "api"
              "repo"
              "nonesuch"
            ];
          }
        )
      ];
    };
    assert rejectsBinding "an SDK struct that leaves out a field of its description shape" {
      forge.structs = [ ((builtins.head targetBinding.forge.structs) // { fields = [ "api" ]; }) ];
    };
    assert rejectsBinding "an SDK struct bound to a type the description lacks" {
      forge.structs = [ ((builtins.head targetBinding.forge.structs) // { type = "nonesuch"; }) ];
    };
    assert rejectsBinding "an SDK struct bound to a method that is not in the description" {
      forge.structs = [
        (
          (removeAttrs (builtins.head targetBinding.forge.structs) [ "type" ])
          // {
            params = "forge.nonesuch";
          }
        )
      ];
    };
    # An enum binding's value set is the description's: each control differs
    # from the committed binding (which the render above accepts) in one place.
    assert
      let
        totals = builtins.head sdkBinding.driver.enums;
        enumBinding = e: { driver.enums = [ (totals // e) ]; };
      in
      rejectsBinding "an SDK enum binding that names no Go value for an enum value" (enumBinding {
        names = removeAttrs totals.names [ "session" ];
      })
      && rejectsBinding "an SDK enum binding with a value the description's enum lacks" (enumBinding {
        names = totals.names // {
          nonesuch = "NoneSuch";
        };
      })
      && rejectsBinding "an SDK enum binding at a path that names no enum" (enumBinding {
        path = "driver.describe.result.name";
      });
    # No wire enum may sit in a list or map item: WireEnums does not reach it.
    # The control renders the same enum outside one, so the negatives are not vacuous.
    assert
      let
        t = import ../../lib/connector-protocol/t.nix;
        mode = t.enum [ "a" ];
        withType =
          ty:
          connectorProtocol
          // {
            types = connectorProtocol.types // {
              probe = t.object { mode = ty; };
            };
          };
      in
      assertMsg (render (withType mode)).success "connector-protocol-rows (issue #7505): a description with a plain enum field must render, but it failed -- the list and map controls would be vacuous"
      && rejects "an enum inside a list item" (withType (t.list mode))
      && rejects "an enum inside a map item" (withType (t.map mode));
    pkgs.runCommand "connector-protocol-rows" { } "touch $out";

  # A family row carries its own run-document keys (ADR 0069 decision 7), so a
  # stub row with a made-up key must reach both the rendered artifacts and the
  # artifact keys regen derives without any preamble naming its family.
  runners-stub-row-run-artifacts =
    let
      inherit (pkgs.lib) assertMsg;
      preambles = import ../../lib/preambles.nix;
      stub = import ../fixtures/stub-runner-row.nix;
      rows = (import ../../lib/runners/index.nix { rows = [ stub ]; }).rows;
      out = preambles.runArtifacts (
        preambles.dummyRunArtifactArgs
        // {
          row = builtins.head rows;
          runtime = builtins.head (builtins.head rows).runtimes;
        }
      );
      keys =
        builtins.attrNames preambles.sharedArtifactsStub ++ preambles.rowArtifactKeys (builtins.head rows);
    in
    assert assertMsg
      (out.STUB_ONLY_KEY == "x" && out.RUNNER_KIND == "stub" && out.BOX_ARTIFACT == "oci-image")
      "runners-stub-row-run-artifacts (ADR 0069): a stub row's runArtifacts must render with RUNNER_KIND/BOX_ARTIFACT from the row, got: ${builtins.toJSON out}";
    assert assertMsg (out.FLAKE_IMAGE_ATTR == "stub:.#packages.dummy.dummy")
      "runners-stub-row-run-artifacts (ADR 0069): FLAKE_IMAGE_ATTR is the row's to render, got: ${builtins.toJSON out}";
    assert assertMsg (builtins.elem "STUB_ONLY_KEY" keys && builtins.elem "RUNNER_KIND" keys)
      "runners-stub-row-run-artifacts (ADR 0069): the keys regen derives (sharedArtifactsStub plus rowArtifactKeys) must include the stub row's key and the shared keys, got: ${builtins.toJSON keys}";
    assert assertMsg (!(builtins.elem "IMAGE_ARCHIVE" keys))
      "runners-stub-row-run-artifacts (ADR 0069): the keys regen derives (sharedArtifactsStub plus rowArtifactKeys) must come from the given row only, got: ${builtins.toJSON keys}";
    pkgs.runCommand "runners-stub-row-run-artifacts" { } "touch $out";

  # Each kind row's `filerRelayGate` is the env var the Box tests to decide
  # whether to file relayed findings (issue #5669); a typo there silently turns
  # the Filer relay off for that kind. Every row sets one, so an empty or
  # absent gate is rejected too. The control proves the real rows pass, so the
  # negatives are not vacuous.
  dispatch-kinds-filer-relay-gate =
    let
      inherit (pkgs.lib) assertMsg imap0;
      rows = import ../../lib/dispatch-kinds;
      registryGates = map (r: r.gate) (import ../../lib/fragments.nix);
      valid = builtins.all (
        r:
        (r.filerRelayGate or "" != "" && builtins.elem r.filerRelayGate registryGates)
        || throw "dispatch-kinds-filer-relay-gate (issue #5669): kind ${r.name} names filerRelayGate `${r.filerRelayGate or ""}`, which is no gate in lib/fragments.nix"
      );
      rejects = rs: !(builtins.tryEval (valid rs)).success;
      tweakFirst = f: imap0 (i: r: if i == 0 then f r else r) rows;
      bogusGate = tweakFirst (r: r // { filerRelayGate = "FILER_FILE_RELAY_BOGUS"; });
      emptyGate = tweakFirst (r: r // { filerRelayGate = ""; });
      absentGate = tweakFirst (r: removeAttrs r [ "filerRelayGate" ]);
    in
    assert valid rows;
    assert assertMsg (rejects bogusGate)
      "dispatch-kinds-filer-relay-gate (issue #5669): a row naming a filerRelayGate absent from lib/fragments.nix must be rejected, but it passed";
    assert assertMsg (rejects emptyGate)
      "dispatch-kinds-filer-relay-gate (issue #5669): a row with an empty filerRelayGate must be rejected, but it passed";
    assert assertMsg (rejects absentGate)
      "dispatch-kinds-filer-relay-gate (issue #5669): a row with no filerRelayGate must be rejected, but it passed";
    pkgs.runCommand "dispatch-kinds-filer-relay-gate" { } "touch $out";

  # Regenerate with `nix run .#regen` when lib/chore-catalog.nix changes
  # (issue #3991).
  chore-builtins-gen =
    let
      choreCatalog = import ../../lib/chore-catalog.nix;
      generated = pkgs.writeText "builtins_gen.go.generated" (
        renderers.renderChoreBuiltinsGo choreCatalog
      );
    in
    pkgs.runCommand "chore-builtins-gen"
      {
        inherit generated;
        committed = ../../cmd/launcher/internal/chore/builtins_gen.go;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "cmd/launcher/internal/chore/builtins_gen.go is out of sync with lib/chore-catalog.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  # Regenerate with `nix run .#regen` when lib/agent-paths.nix changes.
  # runner/mount.go's SPINDRIFT_PROMPT_DIR target reads agentpaths.PromptsDir
  # rather than its own literal, so renaming a baked /agent/* path fails here
  # instead of silently mounting onto a dead in-box path (issue #2531).
  agent-paths-gen =
    let
      agentPaths = import ../../lib/agent-paths.nix;
      generated = pkgs.writeText "agentpaths_gen.go.generated" (renderers.renderAgentPathsGo agentPaths);
    in
    pkgs.runCommand "agent-paths-gen"
      {
        inherit generated;
        committed = ../../cmd/launcher/internal/agentpaths/agentpaths_gen.go;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "cmd/launcher/internal/agentpaths/agentpaths_gen.go is out of sync with lib/agent-paths.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  # Regenerate with `nix run .#regen` when lib/backends/default.nix changes
  # (issue #2521).
  backend-registry-gen =
    let
      backends = import ../../lib/backends/default.nix;
    in
    mkGofmtDriftCheck {
      name = "backend-registry-gen";
      rendered = renderers.renderBackendRegistryGo backends;
      committedPath = "cmd/launcher/internal/backend/registry_gen.go";
      source = "lib/backends/default.nix";
    };

  # Each row that declares knobs owns a generated typed reader; a row without
  # knobs must have none (ADR 0068 decision 3, issue #5636). Regen writes and
  # deletes these, so a row edit without `nix run .#regen` fails here.
  row-knob-readers-gen =
    let
      inherit (pkgs.lib) escapeShellArg;
      readers = import ../../lib/row-knob-readers.nix;
      repo = ../..;
      regenHint = "regenerate with `nix run .#regen`";
      presentScript =
        target:
        let
          raw = pkgs.writeText "knobs_gen.go.raw" (renderers.renderRowKnobsGo target);
          committed = "${repo + "/${target.path}"}";
          say = msg: "echo ${escapeShellArg msg} >&2";
        in
        if builtins.pathExists (repo + "/${target.path}") then
          ''
            gofmt ${raw} > generated.go
            diff generated.go ${escapeShellArg committed} \
              || { ${say "${target.path} is out of sync with ${target.source} — ${regenHint}"}; failed=1; }
          ''
        else
          ''
            ${say "${target.path} is missing, but ${target.source} declares knobs — ${regenHint}"}
            failed=1
          '';
      absentScript =
        path:
        pkgs.lib.optionalString (builtins.pathExists (repo + "/${path}")) ''
          echo ${escapeShellArg "${path} exists, but its row declares no knobs — ${regenHint}"} >&2
          failed=1
        '';
    in
    pkgs.runCommand "row-knob-readers-gen" { nativeBuildInputs = [ pkgs.go ]; } ''
      failed=0
      ${builtins.concatStringsSep "\n" (map presentScript readers.generated)}
      ${builtins.concatStringsSep "\n" (map absentScript readers.absent)}
      [ "$failed" = 0 ] || exit 1
      touch $out
    '';

  # checkRow must reject an explicit "" on each forbidden string field, yet
  # still accept one on trackerAxisWrite (issue #3487). It iterates the
  # renderer's own list, so it proves the guard fires for every listed field
  # but does not pin which fields are listed.
  backend-registry-explicit-empty-guard =
    let
      inherit (pkgs.lib) assertMsg;
      controlRow = {
        name = "synthetic";
        goVar = "Synthetic";
        displayName = "Synthetic";
        trackerAxisRead = "LOCAL";
        trackerAxisWrite = "FORGEJO";
      };
      controlResult = builtins.tryEval (renderers.renderBackendRegistryGo [ controlRow ]);
      inherit (renderers) backendRegistryForbiddenEmptyFields;
      wronglySucceeded = builtins.filter (
        field:
        (builtins.tryEval (renderers.renderBackendRegistryGo [ (controlRow // { ${field} = ""; }) ]))
        .success
      ) backendRegistryForbiddenEmptyFields;
      exemptResult = builtins.tryEval (
        renderers.renderBackendRegistryGo [ (controlRow // { trackerAxisWrite = ""; }) ]
      );
    in
    assert assertMsg controlResult.success
      "backend-registry-explicit-empty-guard (issue #3487): the synthetic control row (no explicit empty fields) must render successfully, but it failed -- the guard would be vacuous";
    assert assertMsg (wronglySucceeded == [ ])
      "backend-registry-explicit-empty-guard (issue #3487): renderBackendRegistryGo's checkRow must reject an explicit \"\" on every backendRegistryForbiddenEmptyFields entry (omit the field instead to request its default) -- field(s) that wrongly rendered successfully: ${builtins.concatStringsSep ", " wronglySucceeded}";
    assert assertMsg exemptResult.success
      "backend-registry-explicit-empty-guard (issue #3487): trackerAxisWrite = \"\" must still render successfully (local's exemption: Go reads trackerAxisWrite as-is with no == \"\" default), but it failed";
    pkgs.runCommand "backend-registry-explicit-empty-guard" { } "touch $out";

  # checkRow must reject trackerAxisWrite or trackerAxisFiler without
  # trackerAxisRead, since backend.TrackerAxisSignals drops both on such a row
  # (issue #4183); the full-axes row keeps the negatives non-vacuous. It also
  # rejects trackerAxisRead without trackerAxisWrite, since mkHarness.nix
  # would default the omitted write to "GITHUB" while cmd/launcher reads it
  # as-is (issue #2673); a local-shaped row with an explicit "" is the
  # control.
  backend-registry-axis-read-guard =
    let
      inherit (pkgs.lib) assertMsg;
      bareRow = {
        name = "synthetic";
        goVar = "Synthetic";
        displayName = "Synthetic";
      };
      render = row: builtins.tryEval (renderers.renderBackendRegistryGo [ row ]);
      writeOnly = render (bareRow // { trackerAxisWrite = "FORGEJO"; });
      filerOnly = render (bareRow // { trackerAxisFiler = "FORGEJO"; });
      readOnly = render (bareRow // { trackerAxisRead = "LOCAL"; });
      readWithEmptyWrite = render (
        bareRow
        // {
          trackerAxisRead = "LOCAL";
          trackerAxisWrite = "";
        }
      );
      fullAxes = render (
        bareRow
        // {
          trackerAxisRead = "LOCAL";
          trackerAxisWrite = "FORGEJO";
          trackerAxisFiler = "FORGEJO";
        }
      );
    in
    assert assertMsg (!writeOnly.success && !filerOnly.success)
      "backend-registry-axis-read-guard (issue #4183): renderBackendRegistryGo must reject a row that sets trackerAxisWrite or trackerAxisFiler without trackerAxisRead (write-only rendered: ${builtins.toJSON writeOnly.success}, filer-only rendered: ${builtins.toJSON filerOnly.success})";
    assert assertMsg (!readOnly.success)
      "backend-registry-axis-read-guard (issue #2673): renderBackendRegistryGo must reject a row that sets trackerAxisRead without trackerAxisWrite (read-only rendered: ${builtins.toJSON readOnly.success})";
    assert assertMsg readWithEmptyWrite.success
      "backend-registry-axis-read-guard (issue #2673): a row setting trackerAxisRead with an explicit trackerAxisWrite = \"\" (local's shape) must still render successfully, but it failed";
    assert assertMsg fullAxes.success
      "backend-registry-axis-read-guard (issue #4183): a row setting trackerAxisRead, trackerAxisWrite, and trackerAxisFiler must still render successfully, but it failed";
    pkgs.runCommand "backend-registry-axis-read-guard" { } "touch $out";

  # checkRow must reject a malformed `quickstart` block (ADR 0068 decision 8):
  # empty hosts or axes, an unknown axis, no "tracker" axis, an axis the row
  # cannot serve. The valid row is the control that keeps the rejections
  # from being vacuous.
  backend-registry-quickstart-guard =
    let
      inherit (pkgs.lib) assertMsg;
      baseRow = {
        name = "synthetic";
        goVar = "Synthetic";
        displayName = "Synthetic";
        validAsTracker = true;
        validAsCodeForge = true;
      };
      block = {
        hosts = [ "example.org" ];
        axes = [
          "tracker"
          "forge"
        ];
      };
      render = row: builtins.tryEval (renderers.renderBackendRegistryGo [ row ]);
      withBlock = b: render (baseRow // { quickstart = b; });
      rejected = {
        emptyHosts = withBlock (block // { hosts = [ ]; });
        emptyAxes = withBlock (block // { axes = [ ]; });
        unknownAxis = withBlock (
          block
          // {
            axes = [
              "tracker"
              "bogus"
            ];
          }
        );
        noTracker = withBlock (block // { axes = [ "forge" ]; });
        notTracker = render (
          baseRow
          // {
            validAsTracker = false;
            quickstart = block;
          }
        );
        notForge = render (
          baseRow
          // {
            validAsCodeForge = false;
            quickstart = block;
          }
        );
      };
      wronglyAccepted = builtins.attrNames (pkgs.lib.filterAttrs (_: r: r.success) rejected);
    in
    assert assertMsg (withBlock block).success
      "backend-registry-quickstart-guard: a valid quickstart block must render, but it failed -- the guard would be vacuous";
    assert assertMsg (wronglyAccepted == [ ])
      "backend-registry-quickstart-guard: renderBackendRegistryGo must reject these malformed quickstart blocks: ${builtins.concatStringsSep ", " wronglyAccepted}";
    pkgs.runCommand "backend-registry-quickstart-guard" { } "touch $out";

  # Regenerate with `nix run .#regen` when lib/labels.nix changes (issue
  # #2528).
  label-registry-gen =
    let
      labels = import ../../lib/labels.nix;
    in
    mkGofmtDriftCheck {
      name = "label-registry-gen";
      rendered = renderers.renderLabelRegistryGo labels;
      committedPath = "cmd/launcher/internal/doctor/labelmeta_gen.go";
      source = "lib/labels.nix";
    };

  # Regenerate with `nix run .#regen` when lib/backends changes (ADR 0068).
  dashboard-backend-names-gen = mkGofmtDriftCheck {
    name = "dashboard-backend-names-gen";
    rendered = renderers.renderDashboardBackendNamesGo (import ../../lib/backends/default.nix);
    committedPath = "dashboard/backendnames_gen_test.go";
    source = "lib/backends";
  };

  # Regenerate with `nix run .#regen` when lib/runners/*.nix changes (ADR 0069).
  runners-gen = mkGofmtDriftCheck {
    name = "runners-gen";
    rendered = renderers.renderRunnerFamiliesGo (import ../../lib/runners/index.nix { }).rows;
    committedPath = "cmd/launcher/internal/runner/families_gen.go";
    source = "lib/runners/*.nix";
  };

  # Regenerate with `nix run .#regen` when lib/runners/*.nix or the artifacts
  # lib/preambles.nix renders change (issue #6612).
  launcher-artifacts-gen = mkGofmtDriftCheck {
    name = "launcher-artifacts-gen";
    rendered = renderers.renderLauncherArtifactsGo (import ../../lib/preambles.nix)
      .launcherArtifactsInput;
    committedPath = "cmd/launcher/internal/inputdoc/artifacts_gen.go";
    source = "lib/runners/*.nix and lib/preambles.nix";
  };

  # renderRunnerFamiliesGo throws on a row with an unknown or missing field, so
  # a new row attr cannot be silently dropped from the Go Descriptor. The
  # control proves the real rows render, so the negatives are not vacuous.
  runners-gen-row-guard =
    let
      inherit (pkgs.lib) assertMsg imap0;
      rows = import ../../lib/runners;
      render = rs: builtins.tryEval (renderers.renderRunnerFamiliesGo rs);
      tweakFirst = f: imap0 (i: r: if i == 0 then f r else r) rows;
      unknownField = tweakFirst (r: r // { bogusField = [ ]; });
      noGoName = tweakFirst (r: removeAttrs r [ "goName" ]);
      noArtifact = tweakFirst (r: removeAttrs r [ "artifact" ]);
      noName = tweakFirst (r: removeAttrs r [ "name" ]);
      noRuntimes = tweakFirst (r: removeAttrs r [ "runtimes" ]);
      noNetworkModes = tweakFirst (r: removeAttrs r [ "networkModes" ]);
    in
    assert assertMsg (render rows).success
      "runners-gen-row-guard (ADR 0069): the real lib/runners rows must render successfully, but they failed -- the guard would be vacuous";
    assert assertMsg (!(render unknownField).success)
      "runners-gen-row-guard (ADR 0069): renderRunnerFamiliesGo must reject a row with an unknown field, but it rendered successfully";
    assert assertMsg (!(render noGoName).success)
      "runners-gen-row-guard (ADR 0069): renderRunnerFamiliesGo must reject a row missing goName, but it rendered successfully";
    assert assertMsg (!(render noArtifact).success)
      "runners-gen-row-guard (ADR 0069): renderRunnerFamiliesGo must reject a row missing artifact, but it rendered successfully";
    assert assertMsg (!(render noName).success)
      "runners-gen-row-guard (ADR 0069): renderRunnerFamiliesGo must reject a row missing name, but it rendered successfully";
    assert assertMsg (!(render noRuntimes).success)
      "runners-gen-row-guard (ADR 0069): renderRunnerFamiliesGo must reject a row missing runtimes, but it rendered successfully";
    assert assertMsg (!(render noNetworkModes).success)
      "runners-gen-row-guard (ADR 0069): renderRunnerFamiliesGo must reject a row missing networkModes, but it rendered successfully";
    pkgs.runCommand "runners-gen-row-guard" { } "touch $out";

  # Regenerate with `nix run .#regen` when a Driver's credential rules change
  # (ADR 0066 decision 7). One check per output: the scrub list is read only
  # by bash, the off-argv set only by Go.
  credential-vars-gen =
    let
      generated = pkgs.writeText "credential-vars.generated" (
        renderers.renderCredentialVarsFile driverRegistry.credentialEnv
      );
    in
    pkgs.runCommand "credential-vars-gen"
      {
        inherit generated;
        committed = ../../agent/credential-vars;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "agent/credential-vars is out of sync with the credential rules in lib/drivers/*.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  credential-env-gen =
    let
      generated = pkgs.writeText "credentialenv_gen.go.generated" (
        renderers.renderDriverCredentialEnvGo driverRegistry.credentialEnv
      );
    in
    pkgs.runCommand "credential-env-gen"
      {
        inherit generated;
        committed = ../../cmd/launcher/internal/runner/credentialenv_gen.go;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "cmd/launcher/internal/runner/credentialenv_gen.go is out of sync with the credential rules in lib/drivers/*.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  # Pins the empty-list throw in renderCredentialVarsFile (lib/renderers.nix).
  credential-vars-empty-throws =
    assert pkgs.lib.assertMsg (
      !(builtins.tryEval (renderers.renderCredentialVarsFile [ ])).success
    ) "renderCredentialVarsFile must throw on an empty credential list";
    pkgs.runCommand "credential-vars-empty-throws" { } "touch $out";

  # Regenerate with `nix run .#regen` when a quickstart knob's nix option path
  # changes, that is, lib/nixpath.nix over lib/env-schema.nix's
  # group/nixSubPath (issue #2556).
  quickstart-paths-gen =
    let
      quickstartPathTable = import ../../lib/quickstart-path-table.nix;
      generated = pkgs.writeText "quickstart_paths_gen.go.generated" (
        renderers.renderQuickstartPathsGo quickstartPathTable
      );
    in
    pkgs.runCommand "quickstart-paths-gen"
      {
        inherit generated;
        committed = ../../cmd/launcher/quickstart/quickstart_paths_gen.go;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "cmd/launcher/quickstart/quickstart_paths_gen.go is out of sync with lib/quickstart-path-table.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  # Regenerate with `nix run .#regen` when a backend row's Consumer stanza or a
  # Connector's knobs change (issue #7415).
  consumer-stanzas-gen = mkGofmtDriftCheck {
    name = "consumer-stanzas-gen";
    rendered =
      renderers.renderConsumerStanzasGo
        (import ../consumer-stanzas.nix { inherit (pkgs) lib; }).stanzas;
    committedPath = "cmd/launcher/quickstart/consumer_stanzas_gen.go";
    source = "nix/consumer-stanzas.nix";
  };

  # Regenerate with `nix run .#regen` when lib/subcommands.nix changes
  # (issue #1575).
  subcommands-gen =
    let
      subcommands = import ../../lib/subcommands.nix;
      generated = pkgs.writeText "subcommands_gen.go.generated" (
        renderers.renderSubcommandsGo subcommands
      );
    in
    pkgs.runCommand "subcommands-gen"
      {
        inherit generated;
        committed = ../../cmd/launcher/subcommands_gen.go;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "cmd/launcher/subcommands_gen.go is out of sync with lib/subcommands.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  # Regenerate with `nix run .#regen` when lib/cli-flags.nix changes
  # (issue #3795).
  cli-flags-gen =
    let
      cliFlags = import ../../lib/cli-flags.nix;
      generated = pkgs.writeText "cliflags_gen.go.generated" (renderers.renderCliFlagsGo cliFlags);
    in
    pkgs.runCommand "cli-flags-gen"
      {
        inherit generated;
        committed = ../../cmd/launcher/cliflags_gen.go;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "cmd/launcher/cliflags_gen.go is out of sync with lib/cli-flags.nix — regenerate it with \`nix run .#regen\`" >&2; exit 1; }
        touch $out
      '';

  # Regenerate with `nix run .#regen` when lib/prompt-contract.nix's
  # outcomeStatusSets changes. The raw renderer output is intentionally
  # unaligned: gofmt owns the const block's column alignment (issue #2504).
  outcome-status-gen =
    let
      promptContract = import ../../lib/prompt-contract.nix;
    in
    mkGofmtDriftCheck {
      name = "outcome-status-gen";
      rendered = renderers.renderOutcomeStatusGo promptContract.outcomeStatusSets;
      committedPath = "cmd/launcher/internal/outcome/status_gen.go";
      source = "lib/prompt-contract.nix";
    };

  # Regenerate with `nix run .#regen` when lib/prompt-contract.nix's
  # markerChannels changes (issue #2974, parent #2972).
  marker-channels-gen =
    let
      promptContract = import ../../lib/prompt-contract.nix;
    in
    mkGofmtDriftCheck {
      name = "marker-channels-gen";
      rendered = renderers.renderMarkerChannelsGo promptContract.markerChannels;
      committedPath = "cmd/launcher/internal/outcome/markerchannels_gen.go";
      source = "lib/prompt-contract.nix";
    };

  # Regenerate with `nix run .#regen` when lib/env-schema.nix gains a knob
  # (issue #109).
  harness-env-example =
    let
      consumerStanzas = (import ../consumer-stanzas.nix { inherit (pkgs) lib; }).stanzas;
      generated = pkgs.writeText "harness.env.example.generated" (
        renderers.renderHarnessEnvExample schema consumerStanzas
      );
    in
    pkgs.runCommand "harness-env-example"
      {
        inherit generated;
        committed = ../../templates/default/harness.env.example;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "templates/default/harness.env.example is out of sync with lib/env-schema.nix or the Connector modules' knobs — regenerate it" >&2; exit 1; }
        touch $out
      '';

  # Pins templates/core-connector's env example: the core secrets (Driver
  # credentials included) plus the github Connector's, no forgejo (issue #7418);
  # also pins the template's .gitignore listing harness.env, as the example promises.
  core-connector-harness-env-example =
    let
      generated = pkgs.writeText "core-connector.harness.env.example.generated" (
        renderers.renderHarnessEnvExample schema (
          (import ../consumer-stanzas.nix { inherit (pkgs) lib; }).templateStanzas
            ../../templates/core-connector
        )
      );
    in
    pkgs.runCommand "core-connector-harness-env-example"
      {
        inherit generated;
        committed = ../../templates/core-connector/harness.env.example;
        gitignore = ../../templates/core-connector/.gitignore;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "templates/core-connector/harness.env.example is out of sync with lib/env-schema.nix or the core and github Consumer stanzas — run nix run .#regen" >&2; exit 1; }
        # The example's header promises harness.env is gitignored.
        grep -qx 'harness.env' "$gitignore" \
          || { echo "templates/core-connector/.gitignore must list harness.env" >&2; exit 1; }
        touch $out
      '';

  # Forward: every lib/env-schema.nix knob appears as a literal in one of the
  # forwardGoSrc files (presence only; pinning values is refactor-brittle).
  # The scan is kept to those files so a stray literal elsewhere cannot
  # satisfy it. Reverse: every env var read in non-test cmd/launcher source
  # must be a schema knob, a document artifact, a Box env name
  # (lib/promptassembly-boxenv.nix), or in nonKnobEnvNames (issue #3751).
  launcher-env-coverage =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib)
        attrValues
        concatStringsSep
        filter
        hasInfix
        hasSuffix
        splitString
        subtractLists
        ;
      # lib.hasInfix wraps builtins.match with a leading and trailing `.*`, and
      # that std::regex backtracking recurses per haystack character. The
      # concatenated forwarded source exceeds 100KB, enough to blow the
      # evaluator's C stack (issue #2533: flake check segfaulted, exit 139).
      # splitString's regex has no `.*` wrapper, so it does not recurse per byte.
      containsLiteral = needle: haystack: builtins.length (splitString needle haystack) > 1;
      launcherDir = ../../cmd/launcher;
      # loadknobs_gen.go carries the env-var literal of every knob that
      # LoadKnobs loads into inputdoc.Knobs (issue #2364).
      # registry_gen.go carries each backend row's TokenEnvVar, which the
      # launcher reads through the row rather than a literal (issue #5642).
      forwardGoSrc = concatStringsSep "\n" (
        map (name: builtins.readFile (launcherDir + "/${name}")) [
          "main.go"
          "backend.go"
          "internal/inputdoc/loadknobs_gen.go"
          "internal/backend/registry_gen.go"
        ]
      );
      schemaEnvNames = map (e: e.env) (attrValues schema);
      # Forwarded to containers via BOX_ENV_VARS only: the Go binary never
      # reads them, so they need no os.Getenv call.
      boxEnvOnly = map (e: e.env) (filter (e: e.boxEnvOnly or false) (attrValues schema));
      missingFromGo = filter (name: !containsLiteral ''"${name}"'' forwardGoSrc) (
        subtractLists boxEnvOnly schemaEnvNames
      );
      # Per-dispatch facts the launcher forwards into the Box, read there by
      # promptassembly/boxenv_gen.go; derived from its registry, not hand-listed.
      boxEnvNames = map (r: r.env) (import ../../lib/promptassembly-boxenv.nix);
      # Read by cmd/launcher but not operator-facing SPINDRIFT knobs.
      nonKnobEnvNames = [
        # Ambient process / toolchain environment.
        "HOME"
        "PATH"
        "GITHUB_OUTPUT" # GitHub Actions step-output file (issue #6611)
        "GH_HOST" # gh CLI host override
        "OPENCODE_DB" # lib/drivers/opencode.nix envCommon, read by the opencode resume lookup (issue #5378)
        # Go ecosystem proxy settings forwarded as-is.
        "GOPRIVATE"
        "GONOPROXY"
        "GONOSUMDB"
        "GOSUMDB"
        "GOTOOLCHAIN"
        # An operator's yarn berry whitelist, extended by the yarn Strategy (issue #6408).
        "YARN_UNSAFE_HTTP_WHITELIST"
        # Launcher-internal plumbing, never set by an operator.
        "SPINDRIFT_REPORT_FD" # report FD handed to a child
        "SPINDRIFT_DAEMON_PROGRAM" # daemon wrapper's own program path
        "SPINDRIFT_DRIVER_WARNED" # daemon-set marker on children (issue #5050)
        "SPINDRIFT_DAEMON_POOL_CHILD" # daemon-set marker on pool children: the daemon owns the late-merge sweep (issue #7342)
        "SPINDRIFT_BWRAP_NETNS_PROBE" # set on the launcher's own re-exec under pasta by the bwrap probe (issue #5983)
        "SPINDRIFT_SEAM_FIXTURES_DIR" # test-only override read by internal/seamtest (issue #4280)
        "SPINDRIFT_CONNECTOR_FIXTURES_DIR" # test-only override read by internal/fixturebuild (issue #6794)
        "SPINDRIFT_CONNECTOR_HOST" # test-only override read by internal/fixturebuild (issue #7013)
        "SPINDRIFT_CONNECTOR_HOST_ESCAPEPROBE" # test-only override read by internal/fixturebuild (issue #7017)
        "SPINDRIFT_CLAUDE_CONNECTOR_WASM" # test-only override read by internal/fixturebuild (issue #6799)
        "UPDATE_GOLDENS" # test-only regen switch read by internal/golden (issue #4781)
        "SPINDRIFT_BACKEND_CONNECTOR_WASM" # nix/quickstart.nix wrapper's baked github Connector (issue #6884)
        "SPINDRIFT_BACKEND_CONNECTOR_ROUTES" # nix/quickstart.nix wrapper's baked github Route table (issue #6884)
        "SPINDRIFT_BACKEND_CONNECTOR_SCRIPT" # test-only scripted answers read by internal/connectorconformance (issue #7419)
        "REGISTRY_PROXY_TCP_SECRET" # launcher-minted, read by driver-exec registry helpers
        "SIGNAL_SOCKET_ENDPOINT" # launcher-minted, read by driver-exec signal helper
        "SIGNAL_SOCKET_SECRET" # launcher-minted, read by driver-exec signal helper
        "REGISTRY_PROXY_MANIFEST" # launcher-minted, read by box via internal/bindregistry
        # Naming-convention fallback for --secret-cmd, not a registered knob.
        "SECRET_CMD"
        "DRIVER" # ambient fallback when no document bakes a Driver (ADR 0064)
        "NIX_STORE_WRITABLE" # Box-side env the bwrap runner exports, read by box/configure.go
      ];
      # Reverse direction: every name read anywhere in non-test cmd/launcher
      # source; testdata fixtures are skipped since Go never builds them.
      treeGoSrc = concatStringsSep "\n" (
        map builtins.readFile (
          filter (f: hasSuffix ".go" f && !hasSuffix "_test.go" f && !hasInfix "/testdata/" f) (
            map toString (pkgs.lib.filesystem.listFilesRecursive launcherDir)
          )
        )
      );
      # Fragments shared across the passes below so they cannot drift apart.
      readerPattern = "os\\.Getenv|os\\.LookupEnv|getenv";
      identRe = "[A-Za-z_][A-Za-z0-9_]*";
      envNameRe = "[A-Z_][A-Z0-9_]*";
      matches = re: filter builtins.isList (builtins.split re treeGoSrc);
      # Groups: 1 reader, 2 env name.
      literalNames = map (m: builtins.elemAt m 1) (matches ''(${readerPattern})\("(${envNameRe})"[,)]'');
      # An env name bound by const/var or `:=` and read as os.Getenv(ident) or
      # os.Getenv(pkg.Ident). Matched by name, not scope, so a same-named
      # unrelated binding fails loudly (safe direction). Not resolved:
      # struct-field or parameter indirection, os.Getenv as a function value,
      # raw-string, multi-name, or concatenated bindings.
      # Groups: 1 reader, 2 optional `pkg.` prefix, 3 identifier.
      readIdents = map (m: builtins.elemAt m 2) (
        matches ''(${readerPattern})\((${identRe}\.)?(${identRe})[,)]''
      );
      # Groups: 1 first token before `=`, 2 optional second token, 3 env name.
      # Typed (`const fooEnv string = ...`): the ident is token 1 and the type,
      # maybe `pkg.Name`, is token 2. An untyped match starts one word early
      # (`const`, or in a block the previous line's last word, as [[:space:]]
      # crosses newlines), putting the ident in token 2. The binding is kept if
      # either token is read; a stray token 1 can only add a false positive.
      boundNames = map (m: builtins.elemAt m 2) (
        filter (
          m: builtins.elem (builtins.elemAt m 0) readIdents || builtins.elem (builtins.elemAt m 1) readIdents
        ) (matches ''(${identRe})[[:space:]]*([A-Za-z0-9_.]+)?[[:space:]]*:?=[[:space:]]*"(${envNameRe})"'')
      );
      goEnvNames = literalNames ++ boundNames;
      extraInGo = subtractLists (schemaEnvNames ++ boxEnvNames ++ nonKnobEnvNames) goEnvNames;
      # Without this the allowlist could only grow.
      deadNonKnobs = subtractLists goEnvNames nonKnobEnvNames;
    in
    assert pkgs.lib.assertMsg (missingFromGo == [ ])
      "schema knobs absent from main.go/backend.go/loadknobs_gen.go/registry_gen.go: ${concatStringsSep ", " missingFromGo}";
    assert pkgs.lib.assertMsg (extraInGo == [ ])
      "cmd/launcher reads env vars absent from schema/Box env/nonKnobEnvNames: ${concatStringsSep ", " extraInGo}";
    assert pkgs.lib.assertMsg (
      deadNonKnobs == [ ]
    ) "nonKnobEnvNames entries no longer read in cmd/launcher: ${concatStringsSep ", " deadNonKnobs}";
    pkgs.runCommand "launcher-env-coverage" { } "touch $out";

  # continuousDispatch's doc string is the single source rendered onto --help,
  # the man page, and docs/flake-options.md, so a stale pointer is stale
  # everywhere. It must name docs/reference.md's Dispatch exit codes section, not
  # the nonexistent README exit-code table it once cited (issue #1879), and it
  # must not point at the deleted Dogfood loop section either (issue #3548).
  continuous-dispatch-doc-reference =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib) assertMsg hasInfix;
      doc = schema.continuousDispatch.doc;
    in
    assert assertMsg (!hasInfix "README" doc)
      "lib/env-schema.nix: continuousDispatch.doc must not point at README for the exit-code table (issue #1879) — it lives in docs/reference.md's Dispatch exit codes section, got: ${doc}";
    assert assertMsg (hasInfix "docs/reference.md" doc)
      "lib/env-schema.nix: continuousDispatch.doc must point at docs/reference.md's exit-code table (issue #1879), got: ${doc}";
    assert assertMsg (hasInfix "Dispatch exit codes" doc)
      "lib/env-schema.nix: continuousDispatch.doc must name docs/reference.md's Dispatch exit codes section, not just the file (issue #1879), got: ${doc}";
    assert assertMsg (!hasInfix "Dogfood loop" doc)
      "lib/env-schema.nix: continuousDispatch.doc must not point at the deleted Dogfood loop section (issue #3548), got: ${doc}";
    # The deprecation notice rides this one doc string, which is what renders
    # it onto --help, the man page, and docs/flake-options.md (issue #3547).
    assert assertMsg (hasInfix "DEPRECATED" doc)
      "lib/env-schema.nix: continuousDispatch.doc must mark the knob DEPRECATED now that the daemon supersedes it (issue #3547), got: ${doc}";
    assert assertMsg (hasInfix "nix run .#daemon" doc)
      "lib/env-schema.nix: continuousDispatch.doc must name nix run .#daemon as the replacement (issue #3547), got: ${doc}";
    assert assertMsg (hasInfix "not removed" doc)
      "lib/env-schema.nix: continuousDispatch.doc must say plainly it is not removed — it stays for no-daemon operators (issue #3547), got: ${doc}";
    pkgs.runCommand "continuous-dispatch-doc-reference" { } "touch $out";

  # The read-write removal (issue #6901) rides the knob's doc string, which is
  # what renders it onto --help, the man page, and docs/flake-options.md, and
  # its removedChoices row, which the launcher's rejection is generated from.
  box-access-doc-names-removal =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib) assertMsg hasInfix;
      entry = schema.boxForgeAndIssueAccess;
    in
    assert assertMsg (hasInfix "#6901" entry.doc)
      "lib/env-schema.nix: boxForgeAndIssueAccess.doc must name issue #6901 that removed read-write, got: ${entry.doc}";
    assert assertMsg (!(hasInfix "DEPRECATED" entry.doc))
      "lib/env-schema.nix: boxForgeAndIssueAccess.doc must not call read-write deprecated: it is removed (issue #6901), got: ${entry.doc}";
    assert assertMsg (
      builtins.attrNames entry.removedChoices == [ "read-write" ]
    ) "lib/env-schema.nix: boxForgeAndIssueAccess.removedChoices must name exactly read-write";
    pkgs.runCommand "box-access-doc-names-removal" { } "touch $out";

  # A knob's launcherIgnores = true axis and its doc's "the launcher itself
  # ignores it" clause must agree both ways, or the generated flag table
  # (inputdoc/flagtable_gen.go) desyncs from its prose (issue #3698). Such a
  # knob must also set flakeOption (its settings path is all
  # ambientKnobEnvError can suggest) and not be secret (inputdoc.IsDaemonOnly
  # reads SchemaFlags, which has no secret rows). The remaining asserts pin
  # docs/reference.md's `### Advanced tuning` table to the axis both ways and
  # require the inert-flag aside on every clause-bearing row (issue #3855).
  launcher-ignores-doc-consistency =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib)
        assertMsg
        hasInfix
        hasPrefix
        filter
        attrNames
        sort
        concatStringsSep
        splitString
        listToAttrs
        elemAt
        ;
      clause = "the launcher itself ignores it";
      inertFlagClause = "(its `--flag` is accepted but inert)";
      axisSet = n: schema.${n}.launcherIgnores or false;
      docSet = n: hasInfix clause schema.${n}.doc;
      names = attrNames schema;
      missingAxis = sort builtins.lessThan (filter (n: docSet n && !axisSet n) names);
      staleAxis = sort builtins.lessThan (filter (n: axisSet n && !docSet n) names);
      # ambientKnobEnvError points a launcherIgnores knob at its settings path
      # alone, so a knob without a flake option would leave it with nothing to
      # suggest (cmd/launcher/inputdoc.go).
      noFlakeOption = sort builtins.lessThan (
        filter (n: axisSet n && !(schema.${n}.flakeOption or false)) names
      );
      secretAxis = sort builtins.lessThan (filter (n: axisSet n && (schema.${n}.secret or false)) names);

      # docs/reference.md's `### Advanced tuning` table, sliced from that
      # heading to the next one (any level) — a renamed heading trips the
      # sectionFound assert below rather than leaving the check vacuous.
      docSrc = builtins.readFile ../../docs/reference.md;
      heading = "### Advanced tuning";
      headingSplit = splitString "\n${heading}\n" docSrc;
      sectionFound = builtins.length headingSplit > 1;
      sectionBody =
        if sectionFound then builtins.head (splitString "\n#" (elemAt headingSplit 1)) else "";
      rowLines = filter (l: hasPrefix "| `" l) (splitString "\n" sectionBody);
      rowEnv = l: elemAt (splitString "`" l) 1;
      rowsWithClause = filter (l: hasInfix clause l) rowLines;
      docEnvsWithClause = map rowEnv rowsWithClause;
      # Keyed on env name, so two knobs sharing one would silently collapse
      # (listToAttrs keeps the first); the sharedEnvs assert rules that out.
      envByName = listToAttrs (
        map (n: {
          name = schema.${n}.env;
          value = n;
        }) names
      );
      envGroups = builtins.groupBy (n: schema.${n}.env) names;
      sharedEnvs = filter (e: builtins.length envGroups.${e} > 1) (attrNames envGroups);

      # (a) axis knobs whose docs/reference.md row never states the clause.
      axisNames = filter axisSet names;
      docMissingClause = sort builtins.lessThan (
        filter (env: !(builtins.elem env docEnvsWithClause)) (map (n: schema.${n}.env) axisNames)
      );
      # (b) clause-bearing rows whose knob doesn't set the axis (or whose env
      # name doesn't resolve to a schema knob at all).
      docStaleClause = sort builtins.lessThan (
        filter (env: !(envByName ? ${env} && axisSet envByName.${env})) docEnvsWithClause
      );
      # (c) each clause-bearing row must also carry the inert-flag aside.
      rowsMissingInertFlag = sort builtins.lessThan (
        map rowEnv (filter (l: !(hasInfix inertFlagClause l)) rowsWithClause)
      );
    in
    assert assertMsg (missingAxis == [ ])
      "lib/env-schema.nix: knob(s) [ ${concatStringsSep " " missingAxis} ] doc says \"${clause}\" but do not set launcherIgnores = true (issue #3698)";
    assert assertMsg (staleAxis == [ ])
      "lib/env-schema.nix: knob(s) [ ${concatStringsSep " " staleAxis} ] set launcherIgnores = true but their doc no longer says \"${clause}\" (issue #3698)";
    assert assertMsg (noFlakeOption == [ ])
      "lib/env-schema.nix: knob(s) [ ${concatStringsSep " " noFlakeOption} ] set launcherIgnores = true without flakeOption = true, leaving ambientKnobEnvError no settings path to suggest in place of the inert flag (issue #3698)";
    assert assertMsg (secretAxis == [ ])
      "lib/env-schema.nix: secret knob(s) [ ${concatStringsSep " " secretAxis} ] set launcherIgnores = true, but SchemaFlags has no row for a secret knob, so inputdoc.IsDaemonOnly would never see the axis";
    assert assertMsg sectionFound
      "docs/reference.md: could not find the \"${heading}\" section — has it been renamed or removed (issue #3855)?";
    assert assertMsg (sharedEnvs == [ ])
      "lib/env-schema.nix: env name(s) [ ${
        concatStringsSep "; " (map (e: "${e}: ${concatStringsSep " " envGroups.${e}}") sharedEnvs)
      } ] shared by more than one knob, so an Advanced tuning row would resolve against the wrong knob (issue #3855)";
    assert assertMsg (docMissingClause == [ ])
      "docs/reference.md: Advanced tuning table has no row saying \"${clause}\" for launcherIgnores knob(s) [ ${concatStringsSep " " docMissingClause} ] (issue #3855)";
    assert assertMsg (docStaleClause == [ ])
      "docs/reference.md: Advanced tuning table row(s) for [ ${concatStringsSep " " docStaleClause} ] say \"${clause}\" but the knob doesn't set launcherIgnores = true (issue #3855)";
    assert assertMsg (rowsMissingInertFlag == [ ])
      "docs/reference.md: Advanced tuning table row(s) for [ ${concatStringsSep " " rowsMissingInertFlag} ] say \"${clause}\" but omit \"${inertFlagClause}\" (issue #3855)";
    pkgs.runCommand "launcher-ignores-doc-consistency" { } "touch $out";

  # A knob's `choices` must be a non-empty list of strings and its `default` a
  # member, or tab-completion would offer values the knob can never hold
  # (issue #554). The per-knob asserts below pin each exact value set, and the
  # set of choices-bearing knob names is itself asserted so a tenth knob
  # declaring `choices` cannot go unpinned silently (issue #2519).
  schema-choices =
    let
      schema = assertChoiceKnobSetOk (assertSchemaChoicesOk (import ../../lib/env-schema.nix));
      inherit (pkgs.lib) assertMsg;
    in
    assert pkgs.lib.assertMsg (
      schema.mergeMode.choices or [ ] == [
        "immediate"
        "auto"
        "manual"
      ]
    ) "lib/env-schema.nix: mergeMode.choices must be [ immediate auto manual ]";
    assert pkgs.lib.assertMsg (
      schema.codeForge.choices or [ ] == [
        "github"
        "git"
        "local"
        "forgejo"
      ]
    ) "lib/env-schema.nix: codeForge.choices must be [ github git local forgejo ]";
    assert pkgs.lib.assertMsg (
      schema.issueTracker.choices or [ ] == [
        "github"
        "local"
        "jira"
        "forgejo"
      ]
    ) "lib/env-schema.nix: issueTracker.choices must be [ github local jira forgejo ]";
    assert pkgs.lib.assertMsg (
      schema.overlapGate.choices or [ ] == [
        "defer"
        "off"
      ]
    ) "lib/env-schema.nix: overlapGate.choices must be [ defer off ]";
    assert pkgs.lib.assertMsg (
      schema.mergeMethod.choices or [ ] == [
        "merge"
        "squash"
        "rebase"
      ]
    ) "lib/env-schema.nix: mergeMethod.choices must be [ merge squash rebase ]";
    assert pkgs.lib.assertMsg (
      schema.syncMethod.choices or [ ] == [
        "rebase"
        "merge"
      ]
    ) "lib/env-schema.nix: syncMethod.choices must be [ rebase merge ]";
    assert pkgs.lib.assertMsg (
      schema.jiraDeployment.choices or [ ] == [
        "cloud"
        "server"
      ]
    ) "lib/env-schema.nix: jiraDeployment.choices must be [ cloud server ]";
    assert pkgs.lib.assertMsg (
      schema.boxForgeAndIssueAccess.choices or [ ] == [ "read-only" ]
    ) "lib/env-schema.nix: boxForgeAndIssueAccess.choices must be [ read-only ] (issue #6901)";
    assert pkgs.lib.assertMsg (
      schema.networkMode.choices or [ ] == [
        "open"
        "no-host-loopback"
        "none"
        "host"
      ]
    ) "lib/env-schema.nix: networkMode.choices must be [ open no-host-loopback none host ]";
    assert assertMsg (
      schema.signalCarrier.choices or [ ] == [
        "log"
        "socket"
      ]
    ) "lib/env-schema.nix: signalCarrier.choices must be [ log socket ] (issue #3727)";
    pkgs.runCommand "schema-choices" { } "touch $out";

  # Regression guard (issue #2519): injects a tenth synthetic choices-bearing
  # knob and runs it through assertChoiceKnobSetOk, the same function
  # schema-choices uses, so the knob-set assertion is known to reject one.
  schema-choices-knobset-guard =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib) assertMsg;
      badSchema = schema // {
        extraChoiceKnob = (schema.mergeMode) // {
          choices = [
            "a"
            "b"
          ];
          default = "a";
        };
      };
      result = builtins.tryEval (assertChoiceKnobSetOk badSchema);
    in
    assert assertMsg (!result.success)
      "schema-choices-knobset-guard: expected the choices-bearing knob-set assertion to reject a schema with an injected tenth choices knob (extraChoiceKnob), but it evaluated successfully";
    pkgs.runCommand "schema-choices-knobset-guard" { } "touch $out";

  # signalCarrier must stay out of the settings map: ChildCommand
  # (internal/daemon/command.go) strips every settings key from a child's
  # environment, so a flakeOption promotion would silently break the
  # documented `BOX_SIGNAL_CARRIER=log nix run .#daemon` opt-out. The second
  # assert is an issue #2519-style guard that the first is not vacuous;
  # envOnly's `?` test stops a rename passing it by absence.
  signal-carrier-env-only =
    let
      inherit (pkgs.lib) assertMsg;
      envOnly = s: s ? signalCarrier && !(s.signalCarrier.flakeOption or false);
      daemonCommand = builtins.readFile ../../cmd/launcher/internal/daemon/command.go;
      carrierFlag = "--${
        pkgs.lib.replaceStrings [ "_" ] [ "-" ] (pkgs.lib.toLower schema.signalCarrier.env)
      }";
      badSchema = schema // {
        signalCarrier = schema.signalCarrier // {
          flakeOption = true;
        };
      };
    in
    assert assertMsg (envOnly schema)
      "lib/env-schema.nix: signalCarrier must exist and keep flakeOption unset — a settings-map knob is stripped from every child's environment (issue #3727)";
    assert assertMsg (!(envOnly badSchema))
      "signal-carrier-env-only: expected the env-only predicate to reject a signalCarrier with flakeOption = true, but it accepted one";
    assert assertMsg
      (
        pkgs.lib.hasInfix "\"${schema.signalCarrier.env}\"" daemonCommand
        && pkgs.lib.hasInfix "\"${carrierFlag}\"" daemonCommand
      )
      "cmd/launcher/internal/daemon/command.go no longer spells `${schema.signalCarrier.env}` and `${carrierFlag}` as string literals matching lib/env-schema.nix signalCarrier (issue #6623) — the daemon lifts the env knob into that flag by hand";
    pkgs.runCommand "signal-carrier-env-only" { } "touch $out";

  # Regression guard (issue #872): the completion renderers scope `choices` to
  # nonSecret knobs, since a secret gets only a `--*-file` flag, so `choices`
  # on a secret knob is a silent no-op. Injecting one into the real schema
  # keeps the badSecret assert non-vacuous.
  schema-secret-choices-guard =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib) assertMsg;
      badSchema = schema // {
        jiraToken = schema.jiraToken // {
          choices = [
            "a"
            "b"
          ];
          default = "a";
        };
      };
      result = builtins.tryEval (assertSchemaChoicesOk badSchema);
    in
    assert assertMsg (!result.success)
      "schema-secret-choices-guard: expected assertSchemaChoicesOk to reject the injected secret+choices fixture (jiraToken), but it evaluated successfully";
    pkgs.runCommand "schema-secret-choices-guard" { } "touch $out";

  # Regression guard (issue #2619): a choices knob with no default makes
  # mkHarness's choiceViolations throw for every Consumer. Stripping the
  # default from an otherwise-valid choices knob keeps the missingDefault
  # assert non-vacuous.
  schema-choices-default-guard =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib) assertMsg;
      badSchema = schema // {
        mergeMethod = builtins.removeAttrs schema.mergeMethod [ "default" ];
      };
      result = builtins.tryEval (assertSchemaChoicesOk badSchema);
    in
    assert assertMsg (!result.success)
      "schema-choices-default-guard: expected assertSchemaChoicesOk to reject the injected default-less choices fixture (mergeMethod), but it evaluated successfully";
    pkgs.runCommand "schema-choices-default-guard" { } "touch $out";

  # Regression guard (issue #2519 slice 2): lib/flakeModule.nix's types.enum
  # only protects Consumers going through the flake module. A Consumer calling
  # mkHarness directly bypasses it, so prove lib/mkHarness.nix itself rejects
  # an invalid `mergeMethod`.
  mkharness-direct-choices-guard =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (
        import ../../lib/mkHarness.nix {
          inherit nixpkgs system;
          defaults = {
            mergeMethod = "bogus-merge-method";
          };
          packages = p: [ p.hello ];
        }
      );
    in
    assert assertMsg (!result.success)
      "mkharness-direct-choices-guard: expected mkHarness to reject a direct-caller `defaults.mergeMethod = \"bogus-merge-method\"` (not a member of lib/env-schema.nix's mergeMethod.choices), but it evaluated successfully";
    pkgs.runCommand "mkharness-direct-choices-guard" { } "touch $out";

  # The gate-not-triggered counterpart: without it, an unrelated eval failure
  # in the mkHarness call above (a new required argument, say) would make the
  # guard pass vacuously. The same call shape must still evaluate cleanly for
  # an in-choice value, so the guard's failure comes from the choices assert.
  mkharness-direct-choices-guard-not-triggered =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (
        import ../../lib/mkHarness.nix {
          inherit nixpkgs system;
          defaults = {
            mergeMethod = "squash";
          };
          packages = p: [ p.hello ];
        }
      );
    in
    assert assertMsg result.success
      "mkharness-direct-choices-guard-not-triggered: expected mkHarness to accept a direct-caller `defaults.mergeMethod = \"squash\"` (a member of lib/env-schema.nix's mergeMethod.choices), but it failed to evaluate";
    pkgs.runCommand "mkharness-direct-choices-guard-not-triggered" { } "touch $out";

  # Regression guard (issue #2519): choiceViolations once skipped a null choice
  # value outright, so `mergeMethod = null` passed and documentSettings
  # rendered MERGE_METHOD="" via `toString null`. The guard above cannot catch
  # a reintroduced skip, since its bogus string value never reaches the same
  # branch, so the null case is pinned separately here.
  mkharness-direct-choices-guard-null =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (
        import ../../lib/mkHarness.nix {
          inherit nixpkgs system;
          defaults = {
            mergeMethod = null;
          };
          packages = p: [ p.hello ];
        }
      );
    in
    assert assertMsg (!result.success)
      "mkharness-direct-choices-guard-null: expected mkHarness to reject a direct-caller `defaults.mergeMethod = null` (not a member of lib/env-schema.nix's mergeMethod.choices), but it evaluated successfully";
    pkgs.runCommand "mkharness-direct-choices-guard-null" { } "touch $out";

  # JIRA_LIFECYCLE rides the same jira-row validateKnobs seam: status mode
  # without every work state mapped, and an unknown mode, fail the build under
  # ISSUE_TRACKER=jira; a fully mapped status mode builds, and a stale value is
  # dead config under another tracker.
  mkharness-jira-lifecycle-guard =
    let
      inherit (pkgs.lib) assertMsg;
      evals =
        defaults:
        (builtins.tryEval (
          import ../../lib/mkHarness.nix {
            inherit nixpkgs system defaults;
            packages = p: [ p.hello ];
          }
        )).success;
      full = builtins.toJSON {
        dispatchable = "To Do";
        inProgress = "In Progress";
        complete = "Done";
        failed = "Blocked";
        ambiguous = "Needs Spec";
      };
      jira = {
        issueTracker = "jira";
      };
    in
    assert assertMsg (
      !evals (jira // { jiraLifecycle = "status"; })
    ) "mkharness-jira-lifecycle-guard: status mode with an empty mapping must not evaluate";
    assert assertMsg (
      !evals (
        jira
        // {
          jiraLifecycle = "status";
          jiraStatusMapping = builtins.toJSON { complete = "Done"; };
        }
      )
    ) "mkharness-jira-lifecycle-guard: status mode with a partial mapping must not evaluate";
    assert assertMsg (
      !evals (jira // { jiraLifecycle = "bogus"; })
    ) "mkharness-jira-lifecycle-guard: an unknown mode must not evaluate";
    assert assertMsg (evals (
      jira
      // {
        jiraLifecycle = "status";
        jiraStatusMapping = full;
      }
    )) "mkharness-jira-lifecycle-guard: status mode with every work state mapped must evaluate";
    assert assertMsg (evals (
      jira // { jiraLifecycle = "hybrid"; }
    )) "mkharness-jira-lifecycle-guard: hybrid with an empty mapping must evaluate";
    assert assertMsg (evals {
      issueTracker = "github";
      jiraLifecycle = "status";
    }) "mkharness-jira-lifecycle-guard: a stale status lifecycle under another tracker is dead config";
    pkgs.runCommand "mkharness-jira-lifecycle-guard" { } "touch $out";

  # Regression guard (issue #2539): proves lib/jira-status-mapping.nix's
  # `parse` is wired into mkHarness's eval-time assert chain, not only
  # exercised in isolation by nix/checks/jira-status-mapping.nix.
  mkharness-jira-status-mapping-guard =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (
        import ../../lib/mkHarness.nix {
          inherit nixpkgs system;
          defaults = {
            issueTracker = "jira";
            jiraStatusMapping = builtins.toJSON { bogusKey = "Done"; };
          };
          packages = p: [ p.hello ];
        }
      );
    in
    assert assertMsg (!result.success)
      "mkharness-jira-status-mapping-guard: expected mkHarness to reject a direct-caller `defaults.jiraStatusMapping` with an unknown key (\"bogusKey\", not a member of lib/jira-status-mapping.nix's validKeys) under ISSUE_TRACKER=jira, but it evaluated successfully";
    pkgs.runCommand "mkharness-jira-status-mapping-guard" { } "touch $out";

  # The gate-not-triggered counterpart: the same call shape must evaluate
  # cleanly for a valid JIRA_STATUS_MAPPING, so the guard above is known to
  # fail on that knob and not on an incidental break elsewhere.
  mkharness-jira-status-mapping-guard-not-triggered =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (
        import ../../lib/mkHarness.nix {
          inherit nixpkgs system;
          defaults = {
            issueTracker = "jira";
            jiraStatusMapping = builtins.toJSON { inProgress = "In Progress"; };
          };
          packages = p: [ p.hello ];
        }
      );
    in
    assert assertMsg result.success
      "mkharness-jira-status-mapping-guard-not-triggered: expected mkHarness to accept a direct-caller `defaults.jiraStatusMapping` with only valid keys (\"inProgress\") under ISSUE_TRACKER=jira, but it failed to evaluate";
    pkgs.runCommand "mkharness-jira-status-mapping-guard-not-triggered" { } "touch $out";

  # A non-jira tracker never reaches jira.ParseStatusMapping in
  # the jira Strategy, so a stale JIRA_STATUS_MAPPING left from a prior
  # ISSUE_TRACKER=jira config must not fail a github-tracker build.
  mkharness-jira-status-mapping-guard-non-jira-tracker-not-triggered =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (
        import ../../lib/mkHarness.nix {
          inherit nixpkgs system;
          defaults = {
            issueTracker = "github";
            jiraStatusMapping = builtins.toJSON { bogusKey = "Done"; };
          };
          packages = p: [ p.hello ];
        }
      );
    in
    assert assertMsg result.success
      "mkharness-jira-status-mapping-guard-non-jira-tracker-not-triggered: expected mkHarness to accept a direct-caller `defaults.jiraStatusMapping` with an unknown key under ISSUE_TRACKER=github (the knob is dead config there), but it failed to evaluate";
    pkgs.runCommand "mkharness-jira-status-mapping-guard-non-jira-tracker-not-triggered" { }
      "touch $out";

  # Regenerate with `nix run .#regen` when lib/env-schema.nix or
  # lib/renderers.nix's groupOrder changes.
  launcher-flag-table =
    let
      schema = import ../../lib/env-schema.nix;
      generated = pkgs.writeText "flagtable_gen.go.generated" (renderers.renderFlagTableGo schema);
    in
    pkgs.runCommand "launcher-flag-table"
      {
        inherit generated;
        committed = ../../cmd/launcher/internal/inputdoc/flagtable_gen.go;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "cmd/launcher/internal/inputdoc/flagtable_gen.go is out of sync with lib/env-schema.nix or lib/renderers.nix's groupOrder — regenerate it" >&2; exit 1; }
        touch $out
      '';

  # Regenerate with `nix run .#regen` when a host-config schema member
  # changes. The raw renderer output is intentionally unaligned: gofmt owns
  # the struct column alignment (issue #2364).
  launcher-knobs = mkGofmtDriftCheck {
    name = "launcher-knobs";
    rendered = renderers.renderKnobsGo schema;
    committedPath = "cmd/launcher/internal/inputdoc/knobs_gen.go";
    source = "lib/env-schema.nix";
  };

  # Regenerate with `nix run .#regen` when a host-config schema member
  # changes. The raw renderer output is intentionally unaligned: gofmt owns
  # the composite-literal column alignment (issue #2364).
  launcher-load-knobs =
    let
      schema = import ../../lib/env-schema.nix;
    in
    mkGofmtDriftCheck {
      name = "launcher-load-knobs";
      rendered = renderers.renderLoadKnobsGo schema;
      committedPath = "cmd/launcher/internal/inputdoc/loadknobs_gen.go";
      source = "lib/env-schema.nix";
    };

  # Regenerate with `nix run .#regen` when a box-env row changes. The raw
  # renderer output is intentionally unaligned: gofmt owns the struct
  # literal's column alignment (issue #2979).
  promptassembly-boxenv-gen =
    let
      promptAssemblyBoxEnv = import ../../lib/promptassembly-boxenv.nix;
    in
    mkGofmtDriftCheck {
      name = "promptassembly-boxenv-gen";
      rendered = renderers.renderPromptAssemblyBoxEnvGo promptAssemblyBoxEnv;
      committedPath = "cmd/launcher/internal/promptassembly/boxenv_gen.go";
      source = "lib/promptassembly-boxenv.nix";
    };

  # Regenerate with `nix run .#regen` when a flakeOption knob is added or
  # removed, or a structural knob's doc metadata changes (issue #2572).
  flake-options-doc =
    let
      schema = import ../../lib/env-schema.nix;
      structuralOptionsDoc = import ../../lib/structural-options-doc.nix;
      generated = pkgs.writeText "flake-options.md.generated" (
        renderers.renderFlakeOptionsDocFull schema structuralOptionsDoc structuralPaths (extraOptionPaths)
      );
    in
    pkgs.runCommand "flake-options-doc"
      {
        inherit generated;
        committed = ../../docs/flake-options.md;
      }
      ''
        diff "$generated" "$committed" \
          || { echo "docs/flake-options.md is out of sync with lib/env-schema.nix — regenerate it" >&2; exit 1; }
        touch $out
      '';

  # No real knob defaults to `true`, so the flake-options-doc diff alone cannot
  # cover that branch of the default renderer (issue #5036).
  flake-options-doc-default-literal-guard =
    let
      inherit (pkgs.lib) assertMsg hasInfix;
      structuralOptionsDoc = import ../../lib/structural-options-doc.nix;
      knob = default: {
        flakeOption = true;
        group = "infra";
        env = "SYNTHETIC";
        doc = "synthetic";
        inherit default;
      };
      rendered = renderers.renderFlakeOptionsDocFull {
        yes = knob true;
        no = knob false;
        blank = knob "";
        zero = knob 0.0;
        text = knob "abc";
        count = knob 3;
        none = knob null;
      } structuralOptionsDoc structuralPaths extraOptionPaths;
      cell = literal: "| `SYNTHETIC` | `${literal}` | synthetic |";
      expected = [
        "true"
        "false"
        "\"\""
        "0.0"
        "abc"
        "3"
        "null"
      ];
      missing = builtins.filter (literal: !(hasInfix (cell literal) rendered)) expected;
    in
    assert assertMsg (missing == [ ])
      "flake-options-doc-default-literal-guard (issue #5036): renderFlakeOptionsDocFull must render each default as a literal code span -- missing: ${builtins.concatStringsSep ", " missing}";
    pkgs.runCommand "flake-options-doc-default-literal-guard" { } "touch $out";

  # lib/structural-template-examples.nix only regex-matches each example's
  # rendered text, never the values, so an unusable example could ship
  # (issue #2572). Each entry must survive normalizeRoster, match its
  # defaultRoster counterpart on every field but `model` (the one a Consumer
  # is expected to customize), and name a promptFile that exists.
  structural-template-examples-roster-valid =
    let
      inherit (pkgs.lib) assertMsg;
      rosterEntry = builtins.head (
        builtins.filter (e: pkgs.lib.last e.path == "roster") structuralTemplateExamples
      );
      parsedFromLines = builtins.tryEval (
        let
          r = evalExampleLines rosterEntry;
        in
        builtins.deepSeq r r
      );
      roster = if parsedFromLines.success then parsedFromLines.value else rosterEntry.example;
      normalizeResult = builtins.tryEval (
        let
          r = rosterLib.normalizeRoster roster;
        in
        builtins.deepSeq r r
      );
      missingDescription = builtins.filter (e: (e.description or "") == "") roster;
      missingTools = builtins.filter (e: (e.tools or [ ]) == [ ]) roster;
      defaultRosterEntries = rosterLib.defaultRoster { };
      knownNames = map (d: d.name) defaultRosterEntries;
      entryFor = name: builtins.head (builtins.filter (d: d.name == name) defaultRosterEntries);
      fieldsMustMatchDefault = [
        "mode"
        "description"
        "tools"
        "promptFile"
        "effort"
      ];
      fieldMismatches = builtins.concatMap (
        e:
        if !(builtins.elem e.name knownNames) then
          [ ]
        else
          let
            defaults = entryFor e.name;
          in
          builtins.concatMap (
            f: if (e.${f} or null) != (defaults.${f} or null) then [ "${e.name}.${f}" ] else [ ]
          ) fieldsMustMatchDefault
      ) roster;
      normalized = if normalizeResult.success then normalizeResult.value else roster;
      promptsDir = ../../templates/default/prompts;
      missingPromptFiles = builtins.filter (
        e: !(builtins.pathExists (promptsDir + "/${e.promptFile}"))
      ) normalized;
    in
    assert assertMsg (parsedFromLines.success)
      "structural-template-examples-roster-valid (issue #2572): lib/structural-template-examples.nix's roster example's rendered `lines` threw a catchable error when parsed back as Nix (a renderer bug can desync `lines` from the backing `.example` value even though the value itself stays valid) -- note a genuine Nix syntax error in `lines` instead crashes eval with a raw parse error before this assert is reached, so it fails the build with different text but still fails it";
    assert assertMsg (parsedFromLines.value == rosterEntry.example)
      "structural-template-examples-roster-valid (issue #2572): the roster example's rendered `lines`, parsed back as Nix, must equal its backing `.example` value -- they have desynced";
    assert assertMsg (normalizeResult.success)
      "structural-template-examples-roster-valid (issue #2572): lib/structural-template-examples.nix's roster example must survive rosterLib.normalizeRoster without throwing";
    assert assertMsg (missingDescription == [ ])
      "structural-template-examples-roster-valid (issue #2572): every roster example entry must carry a non-empty description (a Driver renders description: \"\" otherwise, producing a broken agent) -- offending entries: ${
        builtins.toJSON (map (e: e.name) missingDescription)
      }";
    assert assertMsg (missingTools == [ ])
      "structural-template-examples-roster-valid (issue #2572): every roster example entry must carry a non-empty tools list (a Driver renders tools: [ ] otherwise, producing a capability-less agent) -- offending entries: ${
        builtins.toJSON (map (e: e.name) missingTools)
      }";
    assert assertMsg (fieldMismatches == [ ])
      "structural-template-examples-roster-valid (issue #2572 round 3): every roster example entry's mode/description/tools/promptFile/effort must match rosterLib.defaultRoster { }'s entry of the same name (model is exempt -- it's the field a Consumer is expected to customize) -- mismatched fields: ${builtins.toJSON fieldMismatches}";
    assert assertMsg (missingPromptFiles == [ ])
      "structural-template-examples-roster-valid (issue #2572 round 3): every roster example entry's promptFile (after rosterLib.normalizeRoster's default injection) must resolve to a file under templates/default/prompts/ -- offending entries: ${
        builtins.toJSON (map (e: { inherit (e) name promptFile; }) missingPromptFiles)
      }";
    pkgs.runCommand "structural-template-examples-roster-valid" { } "touch $out";

  # The byName example has no normalize function of its own, so it goes
  # through rosterLib.defaultRoster's byName argument as a proxy for
  # flakeModule.nix's byNameOption: types.attrsOf does not constrain key names
  # the way defaultRoster's runtime checks do (issue #2572 round 2).
  structural-template-examples-byname-valid =
    let
      inherit (pkgs.lib) assertMsg;
      byNameEntry = builtins.head (
        builtins.filter (e: pkgs.lib.last e.path == "byName") structuralTemplateExamples
      );
      parsedFromLines = builtins.tryEval (
        let
          r = evalExampleLines byNameEntry;
        in
        builtins.deepSeq r r
      );
      byName = if parsedFromLines.success then parsedFromLines.value else byNameEntry.example;
      result = builtins.tryEval (
        let
          r = rosterLib.defaultRoster { inherit byName; };
        in
        builtins.deepSeq r r
      );
    in
    assert assertMsg (parsedFromLines.success)
      "structural-template-examples-byname-valid (issue #2572): lib/structural-template-examples.nix's byName example's rendered `lines` threw a catchable error when parsed back as Nix (a renderer bug can desync `lines` from the backing `.example` value even though the value itself stays valid) -- note a genuine Nix syntax error in `lines` instead crashes eval with a raw parse error before this assert is reached, so it fails the build with different text but still fails it";
    assert assertMsg (parsedFromLines.value == byNameEntry.example)
      "structural-template-examples-byname-valid (issue #2572): the byName example's rendered `lines`, parsed back as Nix, must equal its backing `.example` value -- they have desynced";
    assert assertMsg (result.success)
      "structural-template-examples-byname-valid (issue #2572): lib/structural-template-examples.nix's byName example must survive rosterLib.defaultRoster { byName = ...; } without throwing";
    pkgs.runCommand "structural-template-examples-byname-valid" { } "touch $out";

  # The generated man page must render under mandoc with no ERROR-level
  # finding and cover the schema in full: every SH section, every OPTIONS
  # group, every non-secret flag, and every secret env var.
  launcher-manpage =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib)
        filter
        attrValues
        concatMapStrings
        replaceStrings
        unique
        ;
      # Roff escapes every hyphen, so match the \-\- form. toKebab is the same
      # helper the man page itself is rendered through.
      roffFlag = e: "\\-\\-" + replaceStrings [ "-" ] [ "\\-" ] (renderers.toKebab e.env);
      nonSecret = renderers.flaggedKnobs schema;
      secretEntries = filter (e: e.secret or false) (attrValues schema);
      groups = unique (map (e: e.group) nonSecret);
      groupChecks = concatMapStrings (g: "need -F '.SS ${g}'\n") groups;
      flagChecks = concatMapStrings (e: "need -F '${roffFlag e}'\n") nonSecret;
      secretChecks = concatMapStrings (e: "needEntry '.B ${e.env}'\n") secretEntries;
      # Non-schema flags (lib/cli-flags.nix) each get a described .TP entry under
      # COMMAND FLAGS, so a row added there can never miss the man page.
      # -x: a bare prefix would also match every `.B \-\-butler\-...` schema knob.
      cliFlagChecks = concatMapStrings (
        r:
        let
          argToken = if r.arg == null then "" else " \\fI${r.arg}\\fR";
          shortToken = renderers.manShortToken r;
        in
        "need -xF '.B \\-\\-${replaceStrings [ "-" ] [ "\\-" ] r.flag}${shortToken}${argToken}'\n"
      ) (import ../../lib/cli-flags.nix);
      subcommands = import ../../lib/subcommands.nix;
      subcommandChecks = concatMapStrings (s: "need -F '.B ${s.name}'\n") subcommands;
    in
    pkgs.runCommand "launcher-manpage"
      {
        nativeBuildInputs = [ pkgs.mandoc ];
        man = "${harness.packages.spindrift-manpage}/share/man/man1/spindrift.1";
      }
      ''
        need() { grep -q "$@" "$man" || { echo "man page missing: $*" >&2; exit 1; }; }
        # Pair `.TP` with `.B <ENV>` exactly, inside ENVIRONMENT: GH_TOKEN_REFRESH_FILE
        # and the prose `.B GH_TOKEN` line would both pass a GH_TOKEN
        # substring match. One awk read, not `grep | grep -q`, which pipefail
        # fails on SIGPIPE once -q exits early.
        needEntry() {
          awk -v e="$1" '/^\.SH /{s = ($2 == "ENVIRONMENT")} s && p && $0 == e {f = 1} {p = ($0 == ".TP")} END {exit !f}' "$man" \
            || { echo "man page missing ENVIRONMENT entry: $1" >&2; exit 1; }
        }
        # mandoc recovers from everything and exits 0 unless a -W level is set;
        # -Werror, not -Wwarning, since the real page has a WARNING-level .TH date.
        mandoc -man -Tascii -Werror "$man" >/dev/null
        for s in NAME SYNOPSIS DESCRIPTION SUBCOMMANDS "COMMAND FLAGS" OPTIONS ENVIRONMENT FILES EXAMPLES; do
          grep -Eq "^\.SH \"?$s" "$man" || { echo "man page missing .SH $s" >&2; exit 1; }
        done
        ${groupChecks}
        ${flagChecks}
        ${secretChecks}
        ${cliFlagChecks}
        ${subcommandChecks}
        # A presence-style bool flag (kind = "bool", issue #2145) renders its
        # name with no italic type placeholder; it never emits \fIbool\fR.
        if grep -qF '\fIbool\fR' "$man"; then
          echo "man page renders a \\fIbool\\fR type placeholder for a presence flag" >&2
          exit 1
        fi
        touch $out
      '';

  # Pure-eval pin on renderZshCompletion's shape (issue #552). Complements
  # launcher-zsh-completion below, which covers the built artifact end to end;
  # this one pins the renderer's output without a store build.
  renderer-zsh-completion-shape =
    let
      schema = import ../../lib/env-schema.nix;
      subcommandRegistry = import ../../lib/subcommands.nix;
      inherit (pkgs.lib) assertMsg hasInfix;
      out = renderers.renderZshCompletion schema subcommandRegistry;
    in
    assert assertMsg (hasInfix "#compdef spindrift" out)
      "renderZshCompletion must emit a #compdef spindrift header, got: ${out}";
    assert assertMsg (hasInfix "'--issue-number:${schema.issueNumber.doc}'" out)
      "renderZshCompletion must annotate --issue-number with its schema doc string, got: ${out}";
    assert assertMsg (hasInfix "'--issue:${schema.issueNumber.doc}'" out)
      "renderZshCompletion must complete the --issue alias with a description, got: ${out}";
    assert assertMsg (hasInfix "'--gh-token-file:${schema.ghToken.doc}'" out)
      "renderZshCompletion must annotate --gh-token-file with its schema doc string, got: ${out}";
    assert assertMsg (hasInfix ''case "$prev" in'' out && hasInfix "--gh-token-file" out)
      "renderZshCompletion must complete a --*-file flag's argument via a case \"$prev\" branch, got: ${out}";
    assert assertMsg (hasInfix "_files" out)
      "renderZshCompletion must complete a --*-file flag's argument via _files, got: ${out}";
    # An `_arguments -C ... '*::arg:->args'` state machine with no `args)` case
    # arm silently swallows every word after the subcommand, so flags never
    # complete there even though the flags array looks complete. Pin an
    # unconditional _describe on the flags array instead (issue #552).
    assert assertMsg (hasInfix ''if [[ "$cur" == -* ]]'' out)
      "renderZshCompletion must branch on a literal cur/prev flag-prefix check, not an _arguments state machine, got: ${out}";
    assert assertMsg (hasInfix "_describe -t options 'spindrift flag' flags" out)
      "renderZshCompletion's flag-prefix branch must _describe the flags array directly (reachable, unconditional), got: ${out}";
    assert assertMsg (!hasInfix "_arguments" out)
      "renderZshCompletion must not use _arguments' '*::state:->state' catch-all — issue #552 review found it swallows post-subcommand words with no matching case arm, got: ${out}";
    pkgs.runCommand "renderer-zsh-completion-shape" { } "touch $out";

  # A knob carrying both `alias` and `choices` must complete its value list
  # for either flag form (issue #874). No real schema knob combines the two,
  # and the issue's research verdict kept the fixture off the production
  # schema, so this uses a synthetic one.
  renderer-choices-alias-shape =
    let
      inherit (pkgs.lib) assertMsg hasInfix;
      syntheticSchema = {
        aliasedChoice = {
          env = "ALIASED_CHOICE";
          doc = "test-only knob carrying both alias and choices";
          alias = "ac";
          choices = [
            "one"
            "two"
          ];
        };
      };
      bashOut = renderers.renderBashCompletion syntheticSchema [ ];
      zshOut = renderers.renderZshCompletion syntheticSchema [ ];
    in
    assert assertMsg
      (hasInfix ''
        --aliased-choice|--ac)
          # shellcheck disable=SC2207 # COMPREPLY split-on-space is the standard completion idiom; mapfile needs bash 4+
          COMPREPLY=($(compgen -W "one two" -- "$cur"))
          return 0
          ;;
      '' bashOut)
      "renderBashCompletion's choicesFlagBranch must complete both the canonical flag name and the --ac alias to the choices list in one case arm, got: ${bashOut}";
    assert assertMsg
      (hasInfix ''
        --aliased-choice|--ac)
          compadd -- one two
          return
          ;;
      '' zshOut)
      "renderZshCompletion's choicesFlagBranch must complete both the canonical flag name and the --ac alias to the choices list in one case arm, got: ${zshOut}";
    pkgs.runCommand "renderer-choices-alias-shape" { } "touch $out";

  # A schema alias already renders through secondaryFlagNames, so re-listing it
  # by hand in a renderer's extraFlags emits the flag twice (issue #3794). Parses
  # only the flag-name lists, not whole scripts: bash's prev-word case arms
  # legitimately repeat flag names.
  renderer-completion-no-duplicate-flags =
    let
      subcommandRegistry = import ../../lib/subcommands.nix;
      inherit (pkgs.lib)
        assertMsg
        elemAt
        removePrefix
        splitString
        ;
      # Capture group 1 of `re` on every line it matches.
      captures =
        re: out:
        builtins.concatMap (
          l:
          let
            m = builtins.match re l;
          in
          if m == null then [ ] else [ (builtins.head m) ]
        ) (splitString "\n" out);
      bashFlags = map (removePrefix "--") (
        builtins.concatMap (line: builtins.filter (w: w != "") (splitString " " line)) (
          captures ''.*compgen -W "(--[^"]*)" -- "\$cur".*'' (
            renderers.renderBashCompletion schema subcommandRegistry
          )
        )
      );
      fishFlags = captures "complete -c spindrift -l ([^ ]+) .*" (
        renderers.renderFishCompletion schema subcommandRegistry
      );
      # Only the `flags=( ... )` block, so a spec-shaped line elsewhere in the
      # script can't count as a flag.
      zshOut = renderers.renderZshCompletion schema subcommandRegistry;
      zshAfterOpener = splitString "flags=(\n" zshOut;
      zshBlockParts = splitString "\n  )" (elemAt zshAfterOpener 1);
      zshFlagsBlock =
        assert assertMsg (builtins.length zshAfterOpener == 2 && builtins.length zshBlockParts > 1)
          "zsh flag-list extraction expects one `flags=(` block closed by `  )`; parser is stale, got: ${zshOut}";
        builtins.head zshBlockParts;
      zshFlags = captures " *'--([^:']+):.*" zshFlagsBlock;
      # An empty parse would pass the duplicate check vacuously.
      assertUniqueFlags =
        shell: flags:
        assert assertMsg (builtins.elem "issue-number" flags)
          "${shell} flag-list extraction found no issue-number; parser is stale, got: ${builtins.toJSON flags}";
        assert assertMsg (
          duplicateNames flags == [ ]
        ) "${shell} completion lists flags more than once: ${builtins.toJSON (duplicateNames flags)}";
        true;
    in
    assert assertUniqueFlags "bash" bashFlags;
    assert assertUniqueFlags "fish" fishFlags;
    assert assertUniqueFlags "zsh" zshFlags;
    pkgs.runCommand "renderer-completion-no-duplicate-flags" { } "touch $out";

  # Dynamic issue-number completion must derive from each registry entry's
  # dynamicIssueCompletion field, not a list independent of the registry
  # passed in (issue #1603). None of the synthetic names are real subcommands,
  # so a renderer matching the production literal fails. "research" stays
  # unflagged here to pin issue #556's deliberate exclusion.
  renderer-issue-completion-registry-shape =
    let
      inherit (pkgs.lib) assertMsg hasInfix;
      syntheticSubcommandRegistry = [
        {
          name = "alpha";
          doc = "opts in to dynamic issue completion";
          dynamicIssueCompletion = true;
        }
        {
          name = "beta";
          doc = "leaves dynamicIssueCompletion unset";
        }
        {
          name = "gamma";
          doc = "opts out explicitly";
          dynamicIssueCompletion = false;
        }
        {
          name = "research";
          doc = "takes an issue list but stays excluded (issue #556)";
        }
      ];
      bashOut = renderers.renderBashCompletion { } syntheticSubcommandRegistry;
      fishOut = renderers.renderFishCompletion { } syntheticSubcommandRegistry;
      zshOut = renderers.renderZshCompletion { } syntheticSubcommandRegistry;
      excluded = [
        "beta"
        "gamma"
        "research"
      ];
    in
    assert assertMsg (hasInfix "alpha)" bashOut)
      "renderBashCompletion's issue-completion case arm must include a dynamicIssueCompletion = true entry, got: ${bashOut}";
    assert assertMsg (builtins.all (n: !hasInfix "${n})" bashOut) excluded)
      "renderBashCompletion's issue-completion case arm must exclude entries without dynamicIssueCompletion = true, got: ${bashOut}";
    # The closing quote right after "alpha" makes this exact membership rather
    # than a prefix check: any extra name would push the quote further along,
    # so this one assertion covers inclusion and exclusion.
    assert assertMsg (hasInfix "'__fish_seen_subcommand_from alpha'" fishOut)
      "renderFishCompletion's __fish_seen_subcommand_from predicate must be exactly the dynamicIssueCompletion = true entries, got: ${fishOut}";
    assert assertMsg (hasInfix "alpha)" zshOut)
      "renderZshCompletion's issue-completion case arm must include a dynamicIssueCompletion = true entry, got: ${zshOut}";
    assert assertMsg (builtins.all (n: !hasInfix "${n})" zshOut) excluded)
      "renderZshCompletion's issue-completion case arm must exclude entries without dynamicIssueCompletion = true, got: ${zshOut}";
    pkgs.runCommand "renderer-issue-completion-registry-shape" { } "touch $out";

  # A noFlag row stays in the flag table (defaults and document source) with
  # an empty Flag, and no completion or the man page names a flag for it.
  renderer-noflag-knob-has-no-flag-surface =
    let
      inherit (pkgs.lib) assertMsg hasInfix;
      schema = {
        keeps = {
          env = "KEEPS_A_FLAG";
          group = "issues";
          default = "";
          doc = "has a flag";
        };
        bakedOnly = {
          env = "BAKED_ONLY";
          group = "issues";
          default = "";
          doc = "has none";
          noFlag = true;
        };
      };
      surfaces = {
        bash = renderers.renderBashCompletion schema [ ];
        fish = renderers.renderFishCompletion schema [ ];
        zsh = renderers.renderZshCompletion schema [ ];
        man = renderers.renderManpageRoff schema "0" [ ];
      };
      table = renderers.renderFlagTableGo schema;
    in
    assert assertMsg (builtins.all (
      out: hasInfix "keeps\\-a\\-flag" out || hasInfix "keeps-a-flag" out
    ) (builtins.attrValues surfaces)) "the control knob's flag must render on every surface";
    assert assertMsg (builtins.all (out: !(hasInfix "baked-only" out || hasInfix "baked\\-only" out)) (
      builtins.attrValues surfaces
    )) "a noFlag knob must not name a flag in the completions or man page";
    assert assertMsg (hasInfix ''{Env: "BAKED_ONLY", Flag: "", Group'' table)
      "a noFlag knob must keep its flag-table row with an empty Flag, got: ${table}";
    pkgs.runCommand "renderer-noflag-knob-has-no-flag-surface" { } "touch $out";

  # The generated bash completion must cover the schema and lib/subcommands.nix
  # in full: every non-secret flag, the --issue alias, every secret --*-file
  # flag, and every registered subcommand.
  launcher-bash-completion =
    let
      schema = import ../../lib/env-schema.nix;
      cliFlags = import ../../lib/cli-flags.nix;
      subcommandRegistry = import ../../lib/subcommands.nix;
      inherit (pkgs.lib)
        filter
        attrValues
        concatMapStrings
        concatStringsSep
        ;
      nonSecret = renderers.flaggedKnobs schema;
      secretEntries = filter (e: e.secret or false) (attrValues schema);
      choicesKnobs = filter (e: e ? choices) nonSecret;
      subcommands = map (s: s.name) subcommandRegistry;
      # Token-boundary match: a plain substring grep would pass `--issue` as
      # covered merely because `--issue-number` contains it as a prefix.
      flagChecks = concatMapStrings (e: "need '--${renderers.toKebab e.env}'\n") nonSecret;
      aliasChecks = concatMapStrings (e: if e ? alias then "need '--${e.alias}'\n" else "") nonSecret;
      cliFlagChecks = concatMapStrings (
        e: "need '--${e.flag}'\n" + (if renderers.hasShort e then "need '-${e.short}'\n" else "")
      ) cliFlags;
      secretChecks = concatMapStrings (e: "need '--${renderers.toKebab e.env}-file'\n") secretEntries;
      secretCmdChecks = concatMapStrings (e: "need '--${renderers.toKebab e.env}-cmd'\n") secretEntries;
      # Subcommand names are plain English words that can appear in a comment,
      # so a per-word check would pass with one missing. Require the exact
      # assembled list the renderer emits.
      subcommandLine = concatStringsSep " " subcommands;
      # Pin the exact `compgen -W "..."` string the renderer emits, not a
      # per-word substring check, so a value attached to the wrong flag or
      # dropped fails here (issue #554).
      choicesChecks = concatMapStrings (
        e:
        "grep -qF -- 'compgen -W \"${concatStringsSep " " e.choices}\"' \"$completion\" "
        + "|| { echo 'bash completion missing choices for --${renderers.toKebab e.env}' >&2; exit 1; }\n"
      ) choicesKnobs;
      # Dynamic issue-number completion gates on the registry's
      # dynamicIssueCompletion entries, not the full subcommand set (build and
      # doctor take no issue argument). Derived the same way the renderer
      # derives it, so the two cannot drift (issues #556, #1603).
      issueCaseLine = concatStringsSep "|" (renderers.issueCompletionSubcommands subcommandRegistry);
    in
    pkgs.runCommand "launcher-bash-completion"
      {
        nativeBuildInputs = [
          pkgs.bash
          pkgs.shellcheck
        ];
        completion = "${harness.packages.spindrift-bash-completion}/share/bash-completion/completions/spindrift";
      }
      ''
        need() {
          grep -Eq -- "(^|[\"[:space:]])$1([\"[:space:]]|\$)" "$completion" \
            || { echo "bash completion missing: $1" >&2; exit 1; }
        }
        bash -n "$completion"
        shellcheck --shell=bash "$completion"
        ${flagChecks}
        ${aliasChecks}
        ${cliFlagChecks}
        ${secretChecks}
        ${secretCmdChecks}
        grep -qF -- '${subcommandLine}' "$completion" \
          || { echo "bash completion missing subcommand list: ${subcommandLine}" >&2; exit 1; }
        ${choicesChecks}
        grep -qF -- '${issueCaseLine})' "$completion" \
          || { echo "bash completion missing issue-completion case arm: ${issueCaseLine}" >&2; exit 1; }
        grep -qF -- 'spindrift __complete-issues' "$completion" \
          || { echo "bash completion never shells out to __complete-issues" >&2; exit 1; }
        touch $out
      '';

  # The generated fish completion must cover the schema and lib/subcommands.nix
  # the same way launcher-bash-completion above does.
  launcher-fish-completion =
    let
      schema = import ../../lib/env-schema.nix;
      cliFlags = import ../../lib/cli-flags.nix;
      subcommandRegistry = import ../../lib/subcommands.nix;
      inherit (pkgs.lib)
        filter
        attrValues
        concatMapStrings
        ;
      nonSecret = renderers.flaggedKnobs schema;
      secretEntries = filter (e: e.secret or false) (attrValues schema);
      choicesKnobs = filter (e: e ? choices) nonSecret;
      subcommands = map (s: s.name) subcommandRegistry;
      # fish's `-l LONG_OPTION` takes the flag name without its leading `--`,
      # so the needle is `-l <name>` (still boundary-checked on both sides:
      # `-l issue` must not match inside `-l issue-number`).
      flagChecks = concatMapStrings (e: "need '-l ${renderers.toKebab e.env}'\n") nonSecret;
      aliasChecks = concatMapStrings (e: if e ? alias then "need '-l ${e.alias}'\n" else "") nonSecret;
      # A short form shares its long flag's `complete` line, so pin the adjacent
      # `-s X -l LONG` pair rather than a bare `-s X` that could match elsewhere.
      cliFlagChecks = concatMapStrings (
        e: if renderers.hasShort e then "needF '-s ${e.short} -l ${e.flag} '\n" else "need '-l ${e.flag}'\n"
      ) cliFlags;
      secretChecks = concatMapStrings (e: "need '-l ${renderers.toKebab e.env}-file'\n") secretEntries;
      secretCmdChecks = concatMapStrings (e: "need '-l ${renderers.toKebab e.env}-cmd'\n") secretEntries;
      # Subcommands render as `-a '<name>'`, and that quoted token cannot
      # appear incidentally in a comment the way the bare word can, so a
      # fixed-string search needs no boundary check.
      subcommandChecks = concatMapStrings (s: "needF \"-a '${s}'\"\n") subcommands;
      # Pin the exact `-a '...'` list the renderer emits, so a value attached
      # to the wrong flag or dropped fails here (issue #554).
      choicesChecks = concatMapStrings (
        e: "needF \"-a '${builtins.concatStringsSep " " e.choices}'\"\n"
      ) choicesKnobs;
      # Gates on the registry's dynamicIssueCompletion entries, not the full
      # subcommand set. Derived the same way renderFishCompletion derives it,
      # so the two cannot drift (issues #556, #1603).
      issueSeenFrom = "__fish_seen_subcommand_from ${builtins.concatStringsSep " " (renderers.issueCompletionSubcommands subcommandRegistry)}";
    in
    pkgs.runCommand "launcher-fish-completion"
      {
        nativeBuildInputs = [ pkgs.fish ];
        completion = "${harness.packages.spindrift-fish-completion}/share/fish/vendor_completions.d/spindrift.fish";
      }
      ''
        need() {
          grep -Eq -- "(^|[\"'[:space:]])$1([\"'[:space:]]|\$)" "$completion" \
            || { echo "fish completion missing: $1" >&2; exit 1; }
        }
        needF() {
          grep -qF -- "$1" "$completion" \
            || { echo "fish completion missing: $1" >&2; exit 1; }
        }
        fish -n "$completion"
        ${flagChecks}
        ${aliasChecks}
        ${cliFlagChecks}
        ${secretChecks}
        ${secretCmdChecks}
        ${subcommandChecks}
        ${choicesChecks}
        needF "${issueSeenFrom}"
        needF "-a '(spindrift __complete-issues 2>/dev/null)'"
        touch $out
      '';

  # zsh equivalent of launcher-bash-completion. renderZshCompletion emits each
  # entry as `'--flag:description'`, so the name followed by `:` inside its
  # opening quote is already a token boundary and a substring check suffices:
  # the colon only ever follows the exact name.
  launcher-zsh-completion =
    let
      schema = import ../../lib/env-schema.nix;
      cliFlags = import ../../lib/cli-flags.nix;
      subcommandRegistry = import ../../lib/subcommands.nix;
      inherit (pkgs.lib)
        filter
        attrValues
        concatMapStrings
        ;
      nonSecret = renderers.flaggedKnobs schema;
      secretEntries = filter (e: e.secret or false) (attrValues schema);
      choicesKnobs = filter (e: e ? choices) nonSecret;
      subcommands = map (s: s.name) subcommandRegistry;
      flagChecks = concatMapStrings (e: "need \"'--${renderers.toKebab e.env}:\"\n") nonSecret;
      aliasChecks = concatMapStrings (e: if e ? alias then "need \"'--${e.alias}:\"\n" else "") nonSecret;
      cliFlagChecks = concatMapStrings (
        e: "need \"'--${e.flag}:\"\n" + (if renderers.hasShort e then "need \"'-${e.short}:\"\n" else "")
      ) cliFlags;
      secretChecks = concatMapStrings (e: "need \"'--${renderers.toKebab e.env}-file:\"\n") secretEntries;
      secretCmdChecks = concatMapStrings (
        e: "need \"'--${renderers.toKebab e.env}-cmd:\"\n"
      ) secretEntries;
      subcommandChecks = concatMapStrings (s: "need \"'${s}:\"\n") subcommands;
      # Pin the exact `compadd -- ...` list, not a per-word substring check, so
      # a value attached to the wrong flag or dropped fails here (issue #554).
      choicesChecks = concatMapStrings (
        e: "need 'compadd -- ${builtins.concatStringsSep " " e.choices}'\n"
      ) choicesKnobs;
      # Gates on the registry's dynamicIssueCompletion entries, not the full
      # subcommand set. Derived the same way renderZshCompletion derives it,
      # so the two cannot drift (issues #556, #1603).
      issueCaseLine = builtins.concatStringsSep "|" (
        renderers.issueCompletionSubcommands subcommandRegistry
      );
    in
    pkgs.runCommand "launcher-zsh-completion"
      {
        nativeBuildInputs = [ pkgs.zsh ];
        completion = "${harness.packages.spindrift-zsh-completion}/share/zsh/site-functions/_spindrift";
      }
      ''
        need() {
          grep -qF -- "$1" "$completion" \
            || { echo "zsh completion missing: $1" >&2; exit 1; }
        }
        zsh -n "$completion"
        ${flagChecks}
        ${aliasChecks}
        ${cliFlagChecks}
        ${secretChecks}
        ${secretCmdChecks}
        ${subcommandChecks}
        ${choicesChecks}
        need '${issueCaseLine})'
        need '_describe -t issues'
        need 'spindrift __complete-issues'
        touch $out
      '';

  # ADR 0037 Pass 2 (issue #2188): the flake path is derived, not stored.
  # Every flakeOption knob must declare a non-empty `group`, which
  # resolveNixPath combines with the optional `nixSubPath` (defaulting to the
  # schema key) into a dotted leaf. Folded with the structural paths, those
  # leaves must be unique and prefix-disjoint so none nests inside another.
  flake-nixpath-exhaustive-disjoint =
    let
      inherit (pkgs.lib)
        assertMsg
        attrNames
        filter
        concatStringsSep
        ;
      # Only the `group` check needs this list; the cross-set disjointness fold
      # lives in the shared allNixPaths binding above.
      flakeOptionNames = filter (n: schema.${n}.flakeOption or false) (attrNames schema);
      missingGroup = filter (
        n:
        let
          e = schema.${n};
        in
        !(e ? group) || !builtins.isString e.group || e.group == ""
      ) flakeOptionNames;
    in
    assert assertMsg (missingGroup == [ ])
      "lib/env-schema.nix: every flakeOption knob must declare a non-empty group (ADR 0037 Pass 2): ${concatStringsSep ", " missingGroup}";
    assert (assertNixPathsOk allNixPaths) == allNixPaths;
    pkgs.runCommand "flake-nixpath-exhaustive-disjoint" { } "touch $out";

  # The fixture's schemaDefaults must restate lib/env-schema.nix's own
  # .default values (issue #2514). It is the anti-vacuity root that
  # nix/checks/image.nix and nix/checks/equivalence.nix import instead of
  # re-typing the literals, so a bump with a stale fixture must fail here.
  default-model-fixture-schema-sync =
    let
      schema = import ../../lib/env-schema.nix;
    in
    assert
      (assertFixtureMatchesSchemaOk {
        inherit schema;
        fixtureSchemaDefaults = defaultModelFixture.schemaDefaults;
      }) == defaultModelFixture.schemaDefaults;
    pkgs.runCommand "default-model-fixture-schema-sync" { } "touch $out";

  # Regression guard (issue #2514 AC3): bumps reviewModel's default away from
  # the fixture, so the sync assertion above is known to reject drift rather
  # than passing vacuously.
  default-model-fixture-schema-sync-guard =
    let
      inherit (pkgs.lib) assertMsg;
      schema = import ../../lib/env-schema.nix;
      driftedSchema = schema // {
        reviewModel = schema.reviewModel // {
          default = "claude-opus-6";
        };
      };
      result = builtins.tryEval (assertFixtureMatchesSchemaOk {
        schema = driftedSchema;
        fixtureSchemaDefaults = defaultModelFixture.schemaDefaults;
      });
    in
    assert assertMsg (!result.success)
      "default-model-fixture-schema-sync-guard: expected assertFixtureMatchesSchemaOk to reject a synthetic schema whose reviewModel default has drifted from the fixture, but it evaluated successfully";
    pkgs.runCommand "default-model-fixture-schema-sync-guard" { } "touch $out";

  # Regression guard (issue #2514): the guard above only covers a mismatched
  # value, so this adds a model-shaped key absent from the fixture to keep the
  # missingFromFixture assert non-vacuous too.
  default-model-fixture-schema-sync-completeness-guard =
    let
      inherit (pkgs.lib) assertMsg;
      schema = import ../../lib/env-schema.nix;
      driftedSchema = schema // {
        extraModel = {
          default = "claude-extra-1";
        };
      };
      result = builtins.tryEval (assertFixtureMatchesSchemaOk {
        schema = driftedSchema;
        fixtureSchemaDefaults = defaultModelFixture.schemaDefaults;
      });
    in
    assert assertMsg (!result.success)
      "default-model-fixture-schema-sync-completeness-guard: expected assertFixtureMatchesSchemaOk to reject a synthetic schema with a model-shaped key missing from the fixture, but it evaluated successfully";
    pkgs.runCommand "default-model-fixture-schema-sync-completeness-guard" { } "touch $out";

  # Regenerate with `nix run .#regen` when lib/default-model-fixture.nix
  # changes (issue #2514, slice 2 of 3).
  default-models-gen-go = mkGofmtDriftCheck {
    name = "default-models-gen-go";
    rendered = renderers.renderDefaultModelFixtureGo defaultModelFixture;
    committedPath = "cmd/launcher/defaultmodels_gen_test.go";
    source = "lib/default-model-fixture.nix";
  };

  # Regenerate with `nix run .#regen` when lib/env-schema.nix's daemon tuning
  # knob defaults change (issue #3619).
  daemon-knob-defaults-gen-go = mkGofmtDriftCheck {
    name = "daemon-knob-defaults-gen-go";
    rendered = renderers.renderDaemonKnobDefaultsGo schema;
    committedPath = "cmd/launcher/internal/daemon/shippeddefaults_gen_test.go";
    source = "lib/env-schema.nix";
  };

  # Proves assertMarkedBlockOk rejects a drifted block rather than passing
  # vacuously (issue #2948). Every row is exercised, not just the first, by
  # appending a content-agnostic sentinel to its own docSrc. `postSplice ==
  # "gofmt"` rows never take that path in production, so they drive
  # assertSplicedSpanOk's expectMismatch instead (issue #2949).
  documented-fact-guard =
    let
      inherit (pkgs.lib) assertMsg concatStringsSep filter;
      markedBlockRows = filter (row: (row.postSplice or null) != "gofmt") documentedFacts;
      gofmtRows = filter (row: (row.postSplice or null) == "gofmt") documentedFacts;
      results = map (row: {
        inherit (row) name;
        result = builtins.tryEval (assertMarkedBlockOk {
          inherit (row)
            blockName
            sourceDesc
            beginMarker
            endMarker
            generated
            ;
          docPath = "<synthetic-test-doc>";
          docSrc = row.beginMarker + row.generated + "DRIFTED-SENTINEL" + row.endMarker + "\n";
        });
      }) markedBlockRows;
      unexpectedlySucceeded = map (r: r.name) (filter (r: r.result.success) results);
      gofmtDriftGuards = map (
        row:
        documentedFactChecker.assertSplicedSpanOk {
          name = "${row.name}-drift-guard";
          file = ../../. + "/${row.docPath}";
          generated = row.generated + "// DRIFTED-SENTINEL\n";
          inherit (row)
            blockName
            sourceDesc
            beginMarker
            endMarker
            ;
          gofmt = true;
          expectMismatch = true;
        }
      ) gofmtRows;
    in
    assert assertMsg (unexpectedlySucceeded == [ ])
      "documented-fact-guard: expected assertMarkedBlockOk to reject a synthetic drifted docSrc for every documentedFacts row, but it evaluated successfully for: ${concatStringsSep ", " unexpectedlySucceeded}";
    pkgs.runCommand "documented-fact-guard" { inherit gofmtDriftGuards; } "touch $out";

  # renderOptionSurfaceTableDoc must throw when a structuralPaths/extraOptionPaths
  # key has no matching table row, rather than letting it vanish from the
  # generated block (issues #2950, #3067). deepSeq forces the throw inside
  # tryEval instead of it escaping as a lazy thunk. Only the added-key
  # direction is testable here; a deleted row is caught by the row-count pin.
  option-surface-doc-paths-exhaustive-guard =
    let
      inherit (pkgs.lib) assertMsg;
      driftedResult = builtins.tryEval (
        let
          r = renderers.renderOptionSurfaceTableDoc {
            structuralPaths = structuralPaths // {
              syntheticUnknownKnob = [
                "agents"
                "syntheticKnob"
              ];
            };
            inherit extraOptionPaths;
            nixBuilderImage = "synthetic-guard-image";
          };
        in
        builtins.deepSeq r r
      );
    in
    assert assertMsg (!driftedResult.success)
      "option-surface-doc-paths-exhaustive-guard (issue #2950): renderOptionSurfaceTableDoc must throw when structuralPaths/extraOptionPaths carries a key with no matching row in the rendered table, so a newly added structural path without a matching doc row fails loudly at eval time instead of silently vanishing from the generated option-surface table -- it did not throw for a synthetic unlisted key";
    pkgs.runCommand "option-surface-doc-paths-exhaustive-guard" { } "touch $out";

  # The guard above only sees tryEval's success or failure, so a renderer
  # regressed to an unanchored substring match over the whole table would
  # still throw and pass for the wrong reason. `allowUnfree` appears in the
  # config row's default cell but never as a first-column name.
  option-surface-doc-row-anchor-guard =
    let
      inherit (pkgs.lib) assertMsg;
      driftedResult = builtins.tryEval (
        let
          r = renderers.renderOptionSurfaceTableDoc {
            structuralPaths = structuralPaths // {
              allowUnfree = [
                "agents"
                "allowUnfree"
              ];
            };
            inherit extraOptionPaths;
            nixBuilderImage = "synthetic-guard-image";
          };
        in
        builtins.deepSeq r r
      );
    in
    assert assertMsg (!driftedResult.success)
      "option-surface-doc-row-anchor-guard (issue #3067): renderOptionSurfaceTableDoc must throw for a synthetic key (\"allowUnfree\") that appears only inside the config row's prose, never as a first-column row name -- it did not throw, so the match is no longer anchored to the first column";
    pkgs.runCommand "option-surface-doc-row-anchor-guard" { } "touch $out";

  # The five editorial rows carry a literal em dash in their domain-path cell
  # rather than a real path, so a registry key whose name collides with one
  # (`settings` here) would render a silently wrong domain path unless that
  # row's cell is checked by value against the registry path (issues #3067,
  # #3387).
  option-surface-doc-editorial-name-guard =
    let
      inherit (pkgs.lib) assertMsg;
      driftedResult = builtins.tryEval (
        let
          r = renderers.renderOptionSurfaceTableDoc {
            structuralPaths = structuralPaths // {
              settings = [
                "agents"
                "settings"
              ];
            };
            inherit extraOptionPaths;
            nixBuilderImage = "synthetic-guard-image";
          };
        in
        builtins.deepSeq r r
      );
    in
    assert assertMsg (!driftedResult.success)
      "option-surface-doc-editorial-name-guard (issues #3067, #3387): renderOptionSurfaceTableDoc must throw for a synthetic key (\"settings\") whose name matches an editorial row -- that row's domain-path cell is a literal em dash, not a path, so treating it as the key's row would render a silently wrong domain path";
    pkgs.runCommand "option-surface-doc-editorial-name-guard" { } "touch $out";

  # The editorial rows have no registry key by design, so a forward-only
  # registry-to-row check cannot notice one disappearing or a stray row
  # appearing. Rows are read back through the renderer's own
  # optionSurfaceRowNamePaths so the two cannot disagree about what a row is.
  option-surface-doc-editorial-rows-pin =
    let
      inherit (pkgs.lib) assertMsg;
      # `reviewPrompt` and `filerPrompt` share the `scoutPrompt` row, whose
      # cell reports only that first name: five editorial names, five rows.
      editorialRowNames = [
        "system"
        "scoutPrompt"
        "settings"
        "nixBuilderImage"
        "imageAttrName"
      ];
      rendered = renderers.renderOptionSurfaceTableDoc {
        inherit structuralPaths;
        inherit extraOptionPaths;
        nixBuilderImage = "pin-guard-image";
      };
      rowNames = map (cells: cells.name) (renderers.optionSurfaceRowNamePaths rendered);
      # Derived, not a literal: a legitimate new registry key brings its own
      # row and needs no number bumped here, while a stray or lost row still
      # breaks the count.
      expectedRowCount =
        builtins.length (builtins.attrNames (structuralPaths // extraOptionPaths))
        + builtins.length editorialRowNames;
      missingEditorialNames = builtins.filter (n: !(builtins.elem n rowNames)) editorialRowNames;
    in
    assert assertMsg (missingEditorialNames == [ ])
      "option-surface-doc-editorial-rows-pin (issue #3067): the editorial rows (no registry key by design) must still appear as first-column names in the rendered option-surface table -- missing: ${builtins.concatStringsSep ", " missingEditorialNames}";
    assert assertMsg (builtins.length rowNames == expectedRowCount)
      "option-surface-doc-editorial-rows-pin (issue #3067): expected exactly ${builtins.toString expectedRowCount} data rows in the rendered option-surface table (one per structuralPaths/extraOptionPaths key plus ${builtins.toString (builtins.length editorialRowNames)} editorial), got ${builtins.toString (builtins.length rowNames)}: ${builtins.concatStringsSep ", " rowNames}";
    pkgs.runCommand "option-surface-doc-editorial-rows-pin" { } "touch $out";

  # The renderer's table is inline, so a registry override cannot cross-wire a
  # row: expected and rendered paths move together. Rendering the real table
  # already proves it clean (the renderer throws on a mismatch), so feed the
  # exported comparison a copy with overlays's cell swapped for nixpkgs's path
  # (issue #3387).
  option-surface-doc-domain-path-value-guard =
    let
      inherit (pkgs.lib) assertMsg;
      rendered = renderers.renderOptionSurfaceTableDoc {
        inherit structuralPaths;
        inherit extraOptionPaths;
        nixBuilderImage = "value-guard-image";
      };
      registryPath = key: "`perSystem.spindrift.${builtins.concatStringsSep "." structuralPaths.${key}}`";
      overlaysRow = "| `overlays`  | ";
      crossWired =
        builtins.replaceStrings
          [ "${overlaysRow}${registryPath "overlays"}" ]
          [ "${overlaysRow}${registryPath "nixpkgs"}" ]
          rendered;
      crossWiredMismatches = renderers.optionSurfaceDomainPathMismatches (
        structuralPaths // extraOptionPaths
      ) crossWired;
      crossWiredNames = map (m: m.name) crossWiredMismatches;
    in
    assert assertMsg (crossWired != rendered)
      "option-surface-doc-domain-path-value-guard (issue #3387): the synthetic overlays->nixpkgs path swap did not change the rendered table, so this guard would be vacuous";
    assert assertMsg (crossWiredNames == [ "overlays" ])
      "option-surface-doc-domain-path-value-guard (issue #3387): renderOptionSurfaceTableDoc's domain-path check must flag the overlays row once its cell is swapped for nixpkgs's path -- got mismatched names: ${builtins.concatStringsSep ", " crossWiredNames}";
    pkgs.runCommand "option-surface-doc-domain-path-value-guard" { } "touch $out";

  # flake-options-doc above regenerates the byName row from the same source it
  # diffs against, so it cannot catch a path renderStructuralOptionsDoc
  # hardcodes. Feeding synthetic extra option paths proves the renderer derives the
  # path from its argument (issue #2796).
  structural-options-doc-byname-path-derived-guard =
    let
      inherit (pkgs.lib) assertMsg hasInfix;
      structuralOptionsDoc = import ../../lib/structural-options-doc.nix;
      syntheticExtraOptionPaths = {
        byName = [
          "agents"
          "synthetic"
          "byName"
        ];
      };
      rendered =
        renderers.renderStructuralOptionsDoc structuralOptionsDoc structuralPaths
          syntheticExtraOptionPaths;
    in
    assert assertMsg (hasInfix "perSystem.spindrift.agents.synthetic.byName" rendered)
      "structural-options-doc-byname-path-derived-guard (issue #2796): renderStructuralOptionsDoc's byName row must derive its path from the passed extra option paths argument, not a hardcoded literal -- expected the rendered doc to contain \"perSystem.spindrift.agents.synthetic.byName\"";
    pkgs.runCommand "structural-options-doc-byname-path-derived-guard" { } "touch $out";

  # Pins regen.regenRowScript's dispatch against three synthetic rows: a
  # postSplice = "gofmt"; row emits the gofmt line, a row with no postSplice
  # field does not, and neither does a wrong-case "Gofmt" typo, which this
  # documents rather than fixes. The positive assertion pins the exact path,
  # so gofmt run against the wrong file is caught (issue #2949).
  regen-postsplice-dispatch-guard =
    let
      inherit (pkgs.lib) assertMsg hasInfix escapeShellArg;
      gofmtRow = {
        docPath = "docs/placeholder.md";
        beginMarker = "<!-- BEGIN PLACEHOLDER -->\n";
        endMarker = "<!-- END PLACEHOLDER -->";
        generated = "placeholder generated content\n";
        postSplice = "gofmt";
      };
      plainRow = builtins.removeAttrs gofmtRow [ "postSplice" ];
      typoRow = gofmtRow // {
        postSplice = "Gofmt";
      };
      gofmtScript = regen.regenRowScript gofmtRow;
      plainScript = regen.regenRowScript plainRow;
      typoScript = regen.regenRowScript typoRow;
      # regenRowScript escapeShellArg's the docPath, so the emitted invocation
      # is a double-quoted "$root/" prefix followed by a single-quoted docPath
      # literal, not one double-quoted string (issue #2949).
      expectedGofmtInvocation = ''gofmt -w "$root/"${escapeShellArg gofmtRow.docPath}'';
    in
    assert assertMsg (hasInfix expectedGofmtInvocation gofmtScript)
      "regen-postsplice-dispatch-guard: expected regenRowScript to emit \"${expectedGofmtInvocation}\" for a postSplice = \"gofmt\"; row, but it did not";
    assert assertMsg (!(hasInfix "gofmt -w" plainScript))
      "regen-postsplice-dispatch-guard: expected regenRowScript NOT to emit \"gofmt -w\" for a row with no postSplice field, but it did";
    assert assertMsg (!(hasInfix "gofmt -w" typoScript))
      "regen-postsplice-dispatch-guard: expected regenRowScript NOT to emit \"gofmt -w\" for a postSplice = \"Gofmt\"; (wrong-case typo) row, but it did -- this pins the current typo-silently-no-ops behavior, not a validation guarantee";
    pkgs.runCommand "regen-postsplice-dispatch-guard" { } "touch $out";

  # flake.nix's apps.regen must resolve to the same derivation this check
  # builds from nix/regen.nix. Referencing regen's output path in the build
  # script forces this check to build it, including writeShellApplication's
  # shellcheck pass, so a broken regen script fails `nix build .#checks-inbox`
  # instead of only `nix run .#regen` (issue #3128).
  regen-app-wiring = mkAppWiringCheck {
    name = "regen";
    apps = config.apps;
    package = regen;
    exposedReason = "flake.nix must expose apps.regen at the top level so \`nix run .#regen\` actually resolves";
    sameEnvReason = "flake.nix's top-level apps.regen must be built from nix/regen.nix with the SAME pkgs this check uses -- otherwise \`nix run .#regen\` silently regenerates against a foreign env";
  };

  # write_between must preserve the target file's mode across its `mv`:
  # `splice` writes $file.regen-tmp fresh under the default umask, so a plain
  # `mv` onto an executable committed file such as agent/entrypoint.sh
  # silently dropped its exec bit on every `nix run .#regen`, including a
  # no-op run that must produce no diff at all (issue #3128).
  regen-write-between-preserves-mode =
    pkgs.runCommand "regen-write-between-preserves-mode"
      {
        nativeBuildInputs = [ pkgs.gawk ];
      }
      ''
        ${documentedFactChecker.spliceShellFn}
        ${regen.writeBetweenShellFn}

        root="$PWD"
        cat > fixture <<'EOF'
        before
        <!-- BEGIN GENERATED -->
        old content
        <!-- END GENERATED -->
        after
        EOF
        chmod 755 fixture

        write_between fixture '<!-- BEGIN GENERATED -->' '<!-- END GENERATED -->' 'new content
        '

        [ -x "$root/fixture" ] || {
          echo "regen-write-between-preserves-mode (issue #3128): write_between dropped the executable bit across its mv -- this is the real-world bug that silently turned agent/entrypoint.sh from 100755 to 100644 on every \`nix run .#regen\` run, including a no-op run against an unmodified tree" >&2
          exit 1
        }

        cat > fixture.expected <<'EOF'
        before
        <!-- BEGIN GENERATED -->
        new content
        <!-- END GENERATED -->
        after
        EOF
        diff -u fixture.expected fixture || {
          echo "regen-write-between-preserves-mode (issue #3128): write_between's mode-preservation fix must not come at the cost of the splice itself -- fixture content above does not match the expected before/BEGIN/new content/END/after shape" >&2
          exit 1
        }
        touch $out
      '';

  # splice must fail loudly unless it sees the begin line exactly once and one
  # end line after it: a gofmt-re-indented BEGIN once made regen a silent
  # no-op, and a BEGIN with no END truncated the target (issue #6137). The
  # harness is a standalone `set -e` script like regen's own, so a failing
  # splice aborts write_between before its mv.
  regen-write-between-rejects-bad-markers =
    pkgs.runCommand "regen-write-between-rejects-bad-markers"
      {
        nativeBuildInputs = [ pkgs.gawk ];
      }
      ''
        cat > harness.sh <<'HARNESS'
        set -euo pipefail
        ${documentedFactChecker.spliceShellFn}
        ${regen.writeBetweenShellFn}
        root="$PWD"
        write_between fixture '	// BEGIN GENERATED' '	// END GENERATED' 'new content
        '
        HARNESS

        check_rejected() {
          local label="$1"
          cp fixture fixture.orig
          if bash harness.sh >out.log 2>&1; then
            echo "regen-write-between-rejects-bad-markers (issue #6137): $label: write_between succeeded on a malformed marker layout" >&2
            exit 1
          fi
          cmp -s fixture fixture.orig || {
            echo "regen-write-between-rejects-bad-markers (issue #6137): $label: target file was modified by a failed splice" >&2
            exit 1
          }
          [ ! -e fixture.regen-tmp ] || {
            echo "regen-write-between-rejects-bad-markers (issue #6137): $label: fixture.regen-tmp left behind" >&2
            exit 1
          }
          grep -q 'BEGIN GENERATED' out.log || {
            echo "regen-write-between-rejects-bad-markers (issue #6137): $label: error does not name the marker" >&2
            cat out.log >&2
            exit 1
          }
        }

        printf 'before\n\t\t// BEGIN GENERATED\nold\n\t// END GENERATED\nafter\n' > fixture
        check_rejected "BEGIN re-indented"

        printf 'before\n\t// BEGIN GENERATED\nold\nafter\n' > fixture
        check_rejected "END missing"

        printf 'before\n\t// BEGIN GENERATED\nold\n\t\t// END GENERATED\nafter\n' > fixture
        check_rejected "END re-indented"

        printf 'a\n\t// BEGIN GENERATED\nx\n\t// END GENERATED\n\t// BEGIN GENERATED\ny\n\t// END GENERATED\nb\n' > fixture
        check_rejected "BEGIN twice"

        printf 'a\n\t// END GENERATED\n\t// BEGIN GENERATED\nx\n\t// END GENERATED\nb\n' > fixture
        check_rejected "END before BEGIN"

        printf 'before\n\t// BEGIN GENERATED\nold\n\t// END GENERATED\nafter\n' > fixture
        bash harness.sh >/dev/null
        printf 'before\n\t// BEGIN GENERATED\nnew content\n\t// END GENERATED\nafter\n' > fixture.expected
        diff -u fixture.expected fixture
        touch $out
      '';

  # write_between's mktemp'd content file must not survive a failed splice:
  # its own `rm -f` sits after the splice, so the EXIT trap is the only
  # cleanup there (issue #3128). The harness must be a standalone script,
  # because bash fires a subshell's EXIT trap with the function frame still
  # live, and a reintroduced `local` would pass there.
  regen-write-between-cleans-up-temp-on-failure =
    pkgs.runCommand "regen-write-between-cleans-up-temp-on-failure"
      {
        nativeBuildInputs = [ pkgs.gawk ];
      }
      ''
        # splice's awk cannot open a target that does not exist, so
        # write_between dies mid-function, before reaching its own `rm -f`.
        cat > harness.sh <<'HARNESS'
        set -euo pipefail

        ${documentedFactChecker.spliceShellFn}
        ${regen.writeBetweenShellFn}

        root="$PWD"
        write_between missing-fixture '<!-- BEGIN GENERATED -->' '<!-- END GENERATED -->' 'new content'
        HARNESS

        # A TMPDIR of our own reduces "did the trap delete the file" to "is
        # this directory still empty"; the ambient build TMPDIR already holds
        # unrelated files.
        export TMPDIR="$PWD/isolated-tmp"
        mkdir -p "$TMPDIR"

        set +e
        bash harness.sh 2> splice-failure.log
        status=$?
        set -e

        [ "$status" -ne 0 ] || {
          echo "regen-write-between-cleans-up-temp-on-failure (issue #3128): write_between was expected to fail against a nonexistent target file, but the harness exited 0 -- the cleanup path below is no longer being exercised at all" >&2
          cat splice-failure.log >&2
          exit 1
        }

        [ -z "$(ls -A "$TMPDIR")" ] || {
          echo "regen-write-between-cleans-up-temp-on-failure (issue #3128): write_between leaked its mktemp'd content file when the splice failed (leftover: $(ls -A "$TMPDIR")) -- the EXIT trap is the only cleanup on that path, and it fires after write_between's frame has unwound, so \$content_file must stay script-scope (never a \`local content_file\`) for the trap body to still resolve it" >&2
          exit 1
        }
        touch $out
      '';

  # Proves checkedMerge actually catches `//`'s silent overwrite on collision,
  # rather than the hazard being merely unreachable today (issue #2948).
  checked-merge-rejects-name-collision-guard =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (checkedMerge { foo = 1; } { foo = 2; });
    in
    assert assertMsg (!result.success)
      "checked-merge-rejects-name-collision-guard: expected checkedMerge to throw when the right-hand attrset's key collides with the left-hand attrset's, but it evaluated successfully";
    pkgs.runCommand "checked-merge-rejects-name-collision-guard" { } "touch $out";

  # Proves duplicateNames actually finds and names a duplicate, rather than
  # being guaranteed to see none today (issue #2948).
  documented-fact-registry-rejects-duplicate-name-guard =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (duplicateNames [
        "a"
        "b"
        "a"
      ]);
    in
    assert assertMsg (result.success && result.value == [ "a" ])
      "documented-fact-registry-rejects-duplicate-name-guard: expected duplicateNames to return the offending duplicate name(s) rather than throwing or missing them, got: ${builtins.toJSON result}";
    pkgs.runCommand "documented-fact-registry-rejects-duplicate-name-guard" { } "touch $out";

  # Drives assertNoDuplicateRowNames, the same function documentedFactChecks
  # runs its registry through, on a synthetic two-row list so the real
  # registry stays untouched (issue #2948).
  documented-fact-checks-throws-on-duplicate-registry-row-name-guard =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (assertNoDuplicateRowNames [
        { name = "dup"; }
        { name = "dup"; }
      ]);
    in
    assert assertMsg (!result.success)
      "documented-fact-checks-throws-on-duplicate-registry-row-name-guard: expected the duplicate-name assert to throw given two synthetic rows sharing a name, but it evaluated successfully";
    pkgs.runCommand "documented-fact-checks-throws-on-duplicate-registry-row-name-guard" { }
      "touch $out";

  # lib/documented-facts.nix's begin/end trailing-newline contract was once
  # enforced only by its header comment. This drives the shared
  # lib/documented-fact-shape.nix function so the two cannot drift
  # (issue #2948).
  documented-fact-marker-shape-guard =
    let
      inherit (pkgs.lib) assertMsg;
      inherit (import ../../lib/documented-fact-shape.nix) assertMarkerShape;
      okRow = {
        name = "synthetic";
        beginMarker = "<!-- BEGIN SYNTHETIC -->\n";
        endMarker = "<!-- END SYNTHETIC -->";
        generated = "synthetic content\n";
      };
      okResult = builtins.tryEval (assertMarkerShape okRow);
      noTrailingNewlineBeginResult = builtins.tryEval (
        assertMarkerShape (okRow // { beginMarker = "<!-- BEGIN SYNTHETIC -->"; })
      );
      trailingNewlineEndResult = builtins.tryEval (
        assertMarkerShape (okRow // { endMarker = "<!-- END SYNTHETIC -->\n"; })
      );
      noTrailingNewlineGeneratedResult = builtins.tryEval (
        assertMarkerShape (okRow // { generated = "synthetic content"; })
      );
    in
    assert assertMsg okResult.success
      "documented-fact-marker-shape-guard: expected assertMarkerShape to accept a row whose beginMarker ends with a trailing newline and whose endMarker doesn't, but it threw";
    assert assertMsg (!noTrailingNewlineBeginResult.success)
      "documented-fact-marker-shape-guard: expected assertMarkerShape to reject a beginMarker with no trailing newline, but it evaluated successfully";
    assert assertMsg (!trailingNewlineEndResult.success)
      "documented-fact-marker-shape-guard: expected assertMarkerShape to reject an endMarker with a trailing newline, but it evaluated successfully";
    assert assertMsg (!noTrailingNewlineGeneratedResult.success)
      "documented-fact-marker-shape-guard: expected assertMarkerShape to reject a generated value with no trailing newline, but it evaluated successfully";
    pkgs.runCommand "documented-fact-marker-shape-guard" { } "touch $out";

  # MIGRATING.md's generated table maps each legacy `settings.<section>` alias
  # to its canonical `perSystem.spindrift.*` path, so it cannot drift from the
  # frozen alias map the way the hand-picked prose examples around it could
  # (issue #2558). Regenerate with `nix run .#regen`.
  legacy-settings-mapping-doc =
    let
      generated = renderers.renderLegacySettingsMappingDoc legacySettingsSection schema;
      docSrc = builtins.readFile ../../MIGRATING.md;
    in
    assert (assertLegacySettingsMappingDocOk { inherit docSrc generated; }) == docSrc;
    pkgs.runCommand "legacy-settings-mapping-doc" { } "touch $out";

  # Regression guard (issue #2558): swaps `filerModel`'s placed path in the
  # table for its deprecated top-level one, the shape of issue #6141, so the
  # assertion above is known to reject drift rather than pass vacuously.
  legacy-settings-mapping-doc-guard =
    let
      inherit (pkgs.lib) assertMsg replaceStrings;
      generated = renderers.renderLegacySettingsMappingDoc legacySettingsSection schema;
      beginMarker = "<!-- BEGIN GENERATED LEGACY SETTINGS MAPPING -- nix run .#regen -- DO NOT EDIT -->\n";
      endMarker = "<!-- END GENERATED LEGACY SETTINGS MAPPING -->";
      filerModelPath = "perSystem.spindrift.${placedPath "<name>" "filerModel" schema.filerModel}";
      driftedGenerated =
        replaceStrings [ "`${filerModelPath}`" ] [ "`perSystem.spindrift.agents.models.filer`" ]
          generated;
      driftedDocSrc = beginMarker + driftedGenerated + endMarker + "\n";
      result = builtins.tryEval (assertLegacySettingsMappingDocOk {
        docSrc = driftedDocSrc;
        inherit generated;
      });
    in
    assert assertMsg (!result.success)
      "legacy-settings-mapping-doc-guard: expected assertLegacySettingsMappingDocOk to reject a synthetic doc whose generated legacy settings mapping table has drifted, but it evaluated successfully";
    pkgs.runCommand "legacy-settings-mapping-doc-guard" { } "touch $out";

  # builtins.split's pattern argument is a POSIX extended regex, so a marker
  # carrying a metacharacter must still be treated as literal text rather than
  # silently mis-split. Both the accepted and the rejected case are proved
  # against synthetic markers (issue #2948).
  marked-block-escaping-guard =
    let
      inherit (pkgs.lib) assertMsg;
      beginMarker = "<!-- BEGIN (TEST).* -->\n";
      endMarker = "<!-- END (TEST).* -->";
      generated = "committed content line\n";
      okDocSrc = beginMarker + generated + endMarker + "\n";
      driftedDocSrc = beginMarker + "drifted content line\n" + endMarker + "\n";
      okResult = builtins.tryEval (assertMarkedBlockOk {
        blockName = "TEST";
        sourceDesc = "synthetic";
        docPath = "<synthetic-test-doc>";
        inherit beginMarker endMarker generated;
        docSrc = okDocSrc;
      });
      driftedResult = builtins.tryEval (assertMarkedBlockOk {
        blockName = "TEST";
        sourceDesc = "synthetic";
        docPath = "<synthetic-test-doc>";
        inherit beginMarker endMarker generated;
        docSrc = driftedDocSrc;
      });
    in
    assert assertMsg okResult.success
      "marked-block-escaping-guard: expected assertMarkedBlockOk to accept a docSrc whose block content matches generated even with regex-metacharacter markers, but it threw";
    assert assertMsg (!driftedResult.success)
      "marked-block-escaping-guard: expected assertMarkedBlockOk to reject a synthetic doc whose block content has drifted, even with regex-metacharacter markers, but it evaluated successfully";
    pkgs.runCommand "marked-block-escaping-guard" { } "touch $out";

  # The three settings-example renderers must derive each line's left-hand
  # path through resolveNixPath, never a hand-typed literal: otherwise a
  # `group`/`nixSubPath` rename leaves them emitting a stale path while
  # settings-example-*-doc stays green, since that check only compares a
  # renderer against its own committed output (issue #2557).
  settings-example-paths-resolve-nix-path =
    let
      modelsOk = assertRendererPathsResolveOk {
        generated = renderers.renderSettingsExampleModelsDoc defaultModelFixture schema;
        keys = settingsExampleModelsKeys;
      };
      labelsOk = assertRendererPathsResolveOk {
        generated = renderers.renderSettingsExampleLabelsDoc schema;
        keys = settingsExampleLabelsKeys;
      };
      configOk = assertRendererPathsResolveOk {
        generated = renderers.renderSettingsExampleConfigDoc schema;
        keys = settingsExampleConfigKeys;
      };
    in
    assert modelsOk && labelsOk && configOk;
    pkgs.runCommand "settings-example-paths-resolve-nix-path" { } "touch $out";

  # Proves assertRendererPathsResolveOk rejects renderer output whose path has
  # reverted to a hand-typed literal, rather than passing vacuously. The
  # synthetic string mimics renderSettingsExampleModelsDoc's shape.
  settings-example-paths-resolve-nix-path-guard =
    let
      inherit (pkgs.lib) assertMsg;
      driftedGenerated = ''
        agents.drivers.claude.models.WRONG_HAND_TYPED_PATH = "x";
        agents.drivers.claude.models.scout = "x";
        agents.drivers.claude.models.review = "x";
        agents.drivers.claude.models.filer = "x";
      '';
      result = builtins.tryEval (assertRendererPathsResolveOk {
        generated = driftedGenerated;
        keys = settingsExampleModelsKeys;
      });
    in
    assert assertMsg (!result.success)
      "settings-example-paths-resolve-nix-path-guard: expected assertRendererPathsResolveOk to reject a synthetic generated string whose path has reverted to a hand-typed literal, but it evaluated successfully";
    pkgs.runCommand "settings-example-paths-resolve-nix-path-guard" { } "touch $out";

  # The disjointness assertion must cover the structural domain-tree paths
  # too, not just the flakeOption nixPaths: a prefix collision between the two
  # otherwise appears as an opaque buildTree throw at flake eval.
  # "agents.driver" is a real structural leaf (issue #2184, ADR 0037).
  flake-nixpath-disjointness-collision-guard = mkNixPathCollisionGuard {
    name = "flake-nixpath-disjointness-collision-guard";
    leaf = "agents.driver";
  };

  # The same for the byName leaf (issue #2731): it fails if allNixPaths ever
  # stops folding in the byName paths, or assertNixPathsOk ever stops
  # rejecting a collision under them. Such a collision would otherwise appear
  # as an opaque buildTree throw at flake eval.
  flake-nixpath-byname-collision-guard = mkNixPathCollisionGuard {
    name = "flake-nixpath-byname-collision-guard";
    leaf = builtins.concatStringsSep "." byNamePaths.byName;
  };

  # Runs assertMarkerConsistencyOk's invariants against the real schema
  # (issue #2363; emptyDisables added for #3048; kind = "int" for #4420).
  marker-consistency =
    let
      schema = import ../../lib/env-schema.nix;
    in
    assert (assertMarkerConsistencyOk schema) == schema;
    pkgs.runCommand "marker-consistency" { } "touch $out";

  # Regression guard (issue #2363): copies of the real schema, each
  # violating exactly one invariant, so dropping any assert from
  # assertMarkerConsistencyOk fails here instead of passing vacuously.
  marker-consistency-guard =
    let
      schema = import ../../lib/env-schema.nix;
      inherit (pkgs.lib) assertMsg;
      # maxParallel is a real int-typed, non-boxEnvOnly member, so stripping
      # intKind must be caught by missingIntKind.
      missingIntKindSchema = schema // {
        maxParallel = builtins.removeAttrs schema.maxParallel [ "intKind" ];
      };
      # label is a real string-typed member, so an injected intKind must be
      # caught by intKindOnNonInt.
      intKindOnNonIntSchema = schema // {
        label = schema.label // {
          intKind = "nonneg";
        };
      };
      # gitUserName is a real hostDerived member, so marking it boxEnvOnly, a
      # non-membership signal, must be caught by hostDerivedExcluded.
      hostDerivedExcludedSchema = schema // {
        gitUserName = schema.gitUserName // {
          boxEnvOnly = true;
        };
      };
      # gitUserName is a real hostDerived and boxEnv member, so dropping its
      # hostGitConfigKey must be caught by hostGitConfigKeyMismatch.
      missingHostGitConfigKeySchema = schema // {
        gitUserName = builtins.removeAttrs schema.gitUserName [ "hostGitConfigKey" ];
      };
      # label is not hostDerived, so an injected hostGitConfigKey must be
      # caught by hostGitConfigKeyMismatch's other direction.
      strayHostGitConfigKeySchema = schema // {
        label = schema.label // {
          hostGitConfigKey = "user.name";
        };
      };
      # intKind is an enum of exactly "positive" or "nonneg", so a typo like
      # "positve" must be caught by badIntKindValue.
      badIntKindValueSchema = schema // {
        maxParallel = schema.maxParallel // {
          intKind = "positve";
        };
      };
      # localIssueReference is a real bool-typed member, so emptyDisables,
      # which is string-knobs-only, must be caught by emptyDisablesOnNonString.
      emptyDisablesOnNonStringSchema = schema // {
        localIssueReference = schema.localIssueReference // {
          emptyDisables = true;
        };
      };
      # label is a real string-defaulted member, so an injected kind = "int"
      # must be caught by kindDefaultMismatch. kind = "int" also makes label a
      # host-config int member, so it carries intKind to keep missingIntKind
      # quiet.
      kindIntOnStringSchema = schema // {
        label = schema.label // {
          kind = "int";
          intKind = "positive";
        };
      };
      # maxParallel is a real int-defaulted member; kind = "string" (with
      # intKind stripped, so intKindOnNonInt stays quiet) must be caught by
      # kindDefaultMismatch's other direction.
      kindStringOnIntSchema = schema // {
        maxParallel = builtins.removeAttrs schema.maxParallel [ "intKind" ] // {
          kind = "string";
        };
      };
      missingIntKindResult = builtins.tryEval (assertMarkerConsistencyOk missingIntKindSchema);
      intKindOnNonIntResult = builtins.tryEval (assertMarkerConsistencyOk intKindOnNonIntSchema);
      hostDerivedExcludedResult = builtins.tryEval (assertMarkerConsistencyOk hostDerivedExcludedSchema);
      missingHostGitConfigKeyResult = builtins.tryEval (
        assertMarkerConsistencyOk missingHostGitConfigKeySchema
      );
      strayHostGitConfigKeyResult = builtins.tryEval (
        assertMarkerConsistencyOk strayHostGitConfigKeySchema
      );
      badIntKindValueResult = builtins.tryEval (assertMarkerConsistencyOk badIntKindValueSchema);
      emptyDisablesOnNonStringResult = builtins.tryEval (
        assertMarkerConsistencyOk emptyDisablesOnNonStringSchema
      );
      kindIntOnStringResult = builtins.tryEval (assertMarkerConsistencyOk kindIntOnStringSchema);
      kindStringOnIntResult = builtins.tryEval (assertMarkerConsistencyOk kindStringOnIntSchema);
    in
    assert assertMsg (!missingIntKindResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject maxParallel with intKind removed, but it evaluated successfully";
    assert assertMsg (!intKindOnNonIntResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject label decorated with an injected intKind, but it evaluated successfully";
    assert assertMsg (!hostDerivedExcludedResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject gitUserName (hostDerived) decorated with an injected boxEnvOnly, but it evaluated successfully";
    assert assertMsg (!missingHostGitConfigKeyResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject gitUserName (hostDerived and boxEnv) with hostGitConfigKey removed, but it evaluated successfully";
    assert assertMsg (!strayHostGitConfigKeyResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject label (not hostDerived) decorated with an injected hostGitConfigKey, but it evaluated successfully";
    assert assertMsg (!badIntKindValueResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject maxParallel with intKind mistyped as \"positve\", but it evaluated successfully";
    assert assertMsg (!emptyDisablesOnNonStringResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject localIssueReference (bool) decorated with an injected emptyDisables, but it evaluated successfully";
    assert assertMsg (!kindIntOnStringResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject label (string default) decorated with an injected kind = \"int\", but it evaluated successfully";
    assert assertMsg (!kindStringOnIntResult.success)
      "marker-consistency-guard: expected assertMarkerConsistencyOk to reject maxParallel (int default) decorated with kind = \"string\", but it evaluated successfully";
    pkgs.runCommand "marker-consistency-guard" { } "touch $out";

  # Runs assertLegacySettingsSectionOk's coverage invariants against the real
  # map and schema (issue #2522).
  legacy-settings-section-coverage =
    assert
      (assertLegacySettingsSectionOk { inherit legacySettingsSection schema; }) == legacySettingsSection;
    pkgs.runCommand "legacy-settings-section-coverage" { } "touch $out";

  # Regression guard (issue #2522): mutated copies of the real map and schema,
  # each exercising exactly one failure shape, so dropping any assert from
  # assertLegacySettingsSectionOk fails here instead of passing vacuously. The
  # exemption escape hatch is covered too, in its accepting direction, for a
  # knob that genuinely postdates the freeze.
  legacy-settings-section-coverage-guard =
    let
      inherit (pkgs.lib) assertMsg;
      # filerModel is a real row for a flakeOption knob with no exemption, so
      # dropping its row must be caught by missing.
      missingLegacySettingsSection = builtins.removeAttrs legacySettingsSection [ "filerModel" ];
      # A row naming a schema key that does not exist, the shape a removed
      # knob leaves behind, must be caught by stale.
      staleLegacySettingsSection = legacySettingsSection // {
        removedKnobNeverInSchema = "someSection";
      };
      # A knob demoted to flakeOption = false; while its row survives. The key
      # still exists, so a stale predicate checking key existence alone would
      # miss it and must consult flakeOption too.
      deadAliasSchema = schema // {
        branchPrefix = schema.branchPrefix // {
          flakeOption = false;
        };
      };
      # A knob in neither the real schema nor preFreezeFlakeOptionNames
      # genuinely postdates the freeze, which is the case legacySettingsExempt
      # exists for, so assertLegacySettingsSectionOk must accept it.
      exemptSkipSchema = schema // {
        syntheticPostFreezeKnob = {
          flakeOption = true;
          legacySettingsExempt = true;
        };
      };
      # mergeMode is a real pre-freeze knob that already has a row, so an
      # injected legacySettingsExempt reproduces the mergeMethod bug. That bug
      # lacked a row entirely; keeping mergeMode's row proves wronglyExempt
      # fires either way.
      wronglyExemptSchema = schema // {
        mergeMode = schema.mergeMode // {
          legacySettingsExempt = true;
        };
      };
      missingResult = builtins.tryEval (assertLegacySettingsSectionOk {
        legacySettingsSection = missingLegacySettingsSection;
        inherit schema;
      });
      staleResult = builtins.tryEval (assertLegacySettingsSectionOk {
        legacySettingsSection = staleLegacySettingsSection;
        inherit schema;
      });
      deadAliasResult = builtins.tryEval (assertLegacySettingsSectionOk {
        inherit legacySettingsSection;
        schema = deadAliasSchema;
      });
      exemptSkipResult = builtins.tryEval (assertLegacySettingsSectionOk {
        inherit legacySettingsSection;
        schema = exemptSkipSchema;
      });
      wronglyExemptResult = builtins.tryEval (assertLegacySettingsSectionOk {
        inherit legacySettingsSection;
        schema = wronglyExemptSchema;
      });
    in
    assert assertMsg (!missingResult.success)
      "legacy-settings-section-coverage-guard: expected assertLegacySettingsSectionOk to reject a legacySettingsSection with filerModel's row dropped (a flakeOption knob left with no alias and no exemption), but it evaluated successfully";
    assert assertMsg (!staleResult.success)
      "legacy-settings-section-coverage-guard: expected assertLegacySettingsSectionOk to reject a legacySettingsSection with a stale row injected (no matching schema entry), but it evaluated successfully";
    assert assertMsg (!deadAliasResult.success)
      "legacy-settings-section-coverage-guard: expected assertLegacySettingsSectionOk to reject a legacySettingsSection row (branchPrefix) whose schema entry lost flakeOption = true; (a dead alias row), but it evaluated successfully";
    assert assertMsg exemptSkipResult.success
      "legacy-settings-section-coverage-guard: expected assertLegacySettingsSectionOk to accept a synthetic knob genuinely postdating the freeze (legacySettingsExempt = true;, not in preFreezeFlakeOptionNames, no map row), but it failed";
    assert assertMsg (!wronglyExemptResult.success)
      "legacy-settings-section-coverage-guard: expected assertLegacySettingsSectionOk to reject mergeMode (a pre-freeze knob per preFreezeFlakeOptionNames, with a real map row) decorated with an injected legacySettingsExempt = true; -- the same wrongly-exempt-despite-predating-the-freeze mistake as the mergeMethod bug -- but it evaluated successfully";
    pkgs.runCommand "legacy-settings-section-coverage-guard" { } "touch $out";
} documentedFactChecks
