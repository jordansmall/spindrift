# Golden-scaffold eval guards (issue #2565, nix half). The Go golden tests pin
# the wizard's rendered bytes, not whether they evaluate, so this module imports
# each golden's own `outputs` function and wires its `spindrift` input to the
# in-repo lib/flakeModule.nix. It never resolves a golden's `inputs` block, so
# a corrupt `inputs.nixpkgs.url` passes here but breaks a real `nix develop`;
# it only reads the block as data, to hold every Connector input to the one
# core (`inputs.core.follows = "spindrift"`).
{
  pkgs,
  nixpkgs,
  system,
  flake-parts,
  ...
}:
let
  inherit (pkgs.lib) assertMsg;

  # The runtime enum's valid values (ADR 0027, 0069), the union of the runner
  # rows. The check below uses the first entry as a valid, in-enum replacement
  # for the broken golden's out-of-enum value.
  runtimeValues = (import ../../lib/runners/index.nix { }).runtimes;
  # The first row's first runtime is the quickstart's detected default, which
  # the github golden records.
  defaultRuntime = builtins.head runtimeValues;

  # Evaluates a golden flake.nix's own `outputs` function against stubbed
  # inputs, with `spindrift.flakeModules.default` wired to the local
  # lib/flakeModule.nix rather than a fetched copy of this repo. The
  # `self.inputs` stub is required because flake-parts computes a perSystem's
  # `inputs'` from it, and forcing `devShells.default` forces that computation.
  # `lib` rides along because a Connector's package reads core.lib.sdkSrc.
  mkSpindriftInput = mod: {
    inherit (import ../../core) lib;
    flakeModules.default = mod;
  };
  # The fixture Connector's real data, as the third-party golden's
  # `inputs.fixture.connectorData`, with the overlay of connector-backend-rows'
  # `forgeRow`: it serves the forge axis too, which needs a Git remote (issue
  # #7650) and so ships the fragments serving it (issue #7647). Its base names
  # a core env-schema key (issue #7685), so the golden covers a base Core
  # resolves against the whole schema, not only the Connector's own knobs.
  # nix/fixtures/connector/data.nix itself stays tracker-only, its row pinned
  # by the first-party renders.
  fixtureDataFor = core: ((import ../fixtures/connector).lib.connector { inherit core; }).data;
  fixtureGoldenDataFor =
    core:
    (fixtureDataFor core)
    // {
      axes = [
        "tracker"
        "forge"
      ];
      gitRemote = "https://git.fixture.test";
      base = "forgejoBaseURL";
      fragments = import ../fixtures/connector-fragments-rows.nix {
        name = "fixture";
        axes = [
          "tracker"
          "forge"
        ];
      };
    };
  quickstartDir = ../../cmd/launcher/quickstart;
  # The function the wizard embeds to read a Connector flake's `connectorData`.
  connectorDataProjection = import (quickstartDir + "/connector-data-projection.nix");
  # The Connector inputs a golden's `inputs` block declares: one per backend
  # row whose Consumer stanza declares a flakeInput, built on the same core
  # stub the golden's `spindrift` input is.
  connectorInputs =
    core:
    builtins.listToAttrs (
      map
        (row: {
          inherit (row) name;
          value.connectorData = ((import ../../connectors/${row.name}).lib.connector { inherit core; }).data;
        })
        (
          builtins.filter (row: row.consumerStanza.flakeInput != null) (import ../../lib/backends/default.nix)
        )
    )
    // {
      fixture.connectorData = fixtureGoldenDataFor core;
    };
  # A golden that ships its own Route baseline (a third-party Connector's
  # accepted grant) is read from its own directory; every other golden keeps
  # the repo root, whose baseline holds the dogfood Connectors'.
  outPathFor =
    goldenPath:
    let
      dir = dirOf goldenPath;
    in
    if builtins.pathExists (dir + "/spindrift-connector-routes.json") then dir else ../../.;
  evalGoldenUsing =
    flakePartsInput: spindriftInputArg: goldenPath:
    let
      connectors = connectorInputs spindriftInputArg;
    in
    (import goldenPath).outputs (
      {
        inherit nixpkgs;
        flake-parts = flakePartsInput;
        self = {
          outPath = outPathFor goldenPath;
          inputs = {
            inherit nixpkgs;
            flake-parts = flakePartsInput;
            spindrift = spindriftInputArg;
          }
          // connectors;
        };
        spindrift = spindriftInputArg;
      }
      // connectors
    );
  evalGoldenWith = evalGoldenUsing flake-parts;
  spindriftInput = mkSpindriftInput ../../lib/flakeModule.nix;
  evalGolden = evalGoldenWith spindriftInput;
  # flake-parts' `debug` output exposes the evaluated flake config, which the
  # plain outputs hide; a golden's own `mkFlake` call is made to set it.
  flakePartsDebug = flake-parts // {
    lib = flake-parts.lib // {
      mkFlake = args: module: flake-parts.lib.mkFlake args (module // { debug = true; });
    };
  };
  evalGoldenDebug = evalGoldenUsing flakePartsDebug spindriftInput;

  # Simulates a schema rename for the two checks below. An option can't be
  # removed by module composition, so the only way to make the real
  # `infra.runtime` path disappear is a patched copy of lib/flakeModule.nix
  # itself. Every needle is guarded by an assertMsg, since a real rename of
  # structuralOptions.runtime would otherwise make these checks vacuous.
  renamedRuntimeOption = "runtimeSchemaDrift";

  # lib/flakeModule.nix asserts that structuralOptions and structuralPlacements
  # share the same key set, so the rename below must move both the mkOption
  # entry and this placement's key and path segment together. builtins.toFile
  # writes content-addressed text at eval time with no derivation build, so the
  # patched copies here are not import-from-derivation.
  patchedStructuralPaths =
    let
      text = builtins.readFile ../../lib/structural-paths.nix;
      needle = "  runtime = [\n    \"infra\"\n    \"runtime\"\n  ];\n";
    in
    assert assertMsg (pkgs.lib.hasInfix needle text)
      "lib/structural-paths.nix no longer contains the expected runtime placement block — quickstart-golden-github-with-renamed-runtime-option-{fails,evaluates}'s patch needle is stale";
    builtins.toFile "structural-paths-runtime-schema-drift.nix" (
      builtins.replaceStrings
        [ needle ]
        [
          "  ${renamedRuntimeOption} = [\n    \"infra\"\n    \"${renamedRuntimeOption}\"\n  ];\n"
        ]
        text
    );

  # builtins.toFile writes at the store root, so every `import ./X.nix` in the
  # patched text must become an absolute store path first. The specific
  # structural-paths needle is tried before the generic one, per replaceStrings'
  # in-order-per-position matching. The generic rewrite points at the repo root,
  # not lib/, because lib/mkHarness.nix reads relative `../templates/...` paths.
  patchedFlakeModule =
    let
      text = builtins.readFile ../../lib/flakeModule.nix;
      optionNeedle = "runtime = mkOption {";
      structuralPathsNeedle = "import ./structural-paths.nix";
      relativeImportNeedle = "import ./";
      # structuralArgs forwards each structural knob to mkHarness under its own
      # flatName, and the unpatched mkHarness still only accepts `runtime`, so
      # the renamed knob needs a translation back to that engine-side name.
      structuralArgsNeedle = "\${flatName} = structuralResolved.\${flatName};";
    in
    assert assertMsg (pkgs.lib.hasInfix optionNeedle text)
      "lib/flakeModule.nix no longer contains the expected `${optionNeedle}` declaration — quickstart-golden-github-with-renamed-runtime-option-{fails,evaluates}'s patch needle is stale";
    assert assertMsg (pkgs.lib.hasInfix structuralPathsNeedle text)
      "lib/flakeModule.nix no longer contains `${structuralPathsNeedle}` — quickstart-golden-github-with-renamed-runtime-option-{fails,evaluates}'s patch needle is stale";
    assert assertMsg (pkgs.lib.hasInfix relativeImportNeedle text)
      "lib/flakeModule.nix no longer contains any `${relativeImportNeedle}` import — quickstart-golden-github-with-renamed-runtime-option-{fails,evaluates}'s patch needle is stale";
    assert assertMsg (pkgs.lib.hasInfix structuralArgsNeedle text)
      "lib/flakeModule.nix no longer contains the expected structuralArgs forwarding line `${structuralArgsNeedle}` — quickstart-golden-github-with-renamed-runtime-option-{fails,evaluates}'s patch needle is stale";
    builtins.toFile "flakeModule-runtime-schema-drift.nix" (
      builtins.replaceStrings
        [
          optionNeedle
          structuralPathsNeedle
          relativeImportNeedle
          structuralArgsNeedle
        ]
        [
          "${renamedRuntimeOption} = mkOption {"
          "import ${patchedStructuralPaths}"
          "import ${../..}/lib/"
          "\${if flatName == \"${renamedRuntimeOption}\" then \"runtime\" else flatName} = structuralResolved.\${flatName};"
        ]
        text
    );
  patchedSpindriftInput = mkSpindriftInput patchedFlakeModule;

  # One core in the lock graph: a golden's Connector input must follow the
  # `spindrift` input's core rather than lock its own, and nothing may pin the
  # core subflake (`?dir=core`) beside the batteries root. The root flake has
  # no `core` input, so `follows = "spindrift"` is the valid spelling.
  assertOneCore =
    name: goldenPath:
    let
      inputs = (import goldenPath).inputs;
      connectorNames = builtins.filter (
        n:
        !builtins.elem n [
          "nixpkgs"
          "flake-parts"
          "spindrift"
        ]
      ) (builtins.attrNames inputs);
    in
    assert builtins.all (
      n:
      assertMsg (inputs.${n}.inputs.core.follows or null == "spindrift")
        "${name}: golden input `${n}` must set inputs.core.follows = \"spindrift\" so the lock graph holds one core"
    ) connectorNames;
    assert builtins.all (
      n:
      assertMsg (!pkgs.lib.hasInfix "dir=core" (inputs.${n}.url or ""))
        "${name}: golden input `${n}` points at the core subflake (?dir=core), a second core beside spindrift"
    ) (builtins.attrNames inputs);
    true;

  # Forces the packages output to prove the module actually ran, not just that
  # flake-parts.lib.mkFlake accepted the shape, and forces the golden's own
  # devShells.default block, which is no part of the spindrift module and would
  # otherwise never be evaluated here.
  mkEvaluatesCheckWith =
    evalFn: name: goldenPath:
    let
      oneCore = assertOneCore name goldenPath;
      outputs =
        assert oneCore;
        evalFn goldenPath;
      spindrift = outputs.packages.${system}.spindrift;
      devShell = outputs.devShells.${system}.default;
    in
    pkgs.runCommand name { inherit spindrift devShell; } ''
      : "$spindrift"
      : "$devShell"
      touch $out
    '';
  mkEvaluatesCheck = mkEvaluatesCheckWith evalGolden;

  # One golden per tracker/forge pairing: every directory under testdata/golden
  # but the deliberately broken one. TestGoldenPairings_MatchGoldenDirs pins the
  # Go table to the same listing.
  goldenDir = ../../cmd/launcher/quickstart/testdata/golden;
  pairings = builtins.filter (name: name != "broken") (
    builtins.attrNames (
      pkgs.lib.filterAttrs (_: type: type == "directory") (builtins.readDir goldenDir)
    )
  );
  pairingGolden = pairing: goldenDir + "/${pairing}/flake.nix";
  githubGolden = pairingGolden "github-github";
  brokenGolden = goldenDir + "/broken/flake.nix";

  # Copy of the github golden with its infra.runtime line renamed to match
  # patchedFlakeModule's renamed option path, for the positive control below.
  githubGoldenRenamedRuntime =
    let
      text = builtins.readFile githubGolden;
      needle = ''infra.runtime = "${defaultRuntime}";'';
    in
    assert assertMsg (pkgs.lib.hasInfix needle text)
      "cmd/launcher/quickstart/testdata/golden/github-github/flake.nix no longer contains the expected ${needle} — quickstart-golden-github-with-renamed-runtime-option-evaluates' replaceStrings needle is stale";
    builtins.toFile "golden-github-renamed-runtime.nix" (
      builtins.replaceStrings
        [ needle ]
        [
          ''infra.${renamedRuntimeOption} = "${defaultRuntime}";''
        ]
        text
    );
in
(pkgs.lib.listToAttrs (
  map (
    pairing:
    let
      name = "quickstart-golden-${pairing}-evaluates";
    in
    {
      inherit name;
      value = mkEvaluatesCheck name (pairingGolden pairing);
    }
  ) pairings
))
// {
  # The deliberately-broken golden sets infra.runtime to a value outside the
  # runtime enum and must fail to evaluate. That proves this check module can
  # detect a real schema regression instead of rubber-stamping anything that
  # parses as valid Nix syntax.
  quickstart-golden-broken-fails =
    let
      result = builtins.tryEval (evalGolden brokenGolden).packages.${system}.spindrift;
    in
    assert assertMsg (!result.success)
      "cmd/launcher/quickstart/testdata/golden/broken/flake.nix must fail to evaluate against the real spindrift flake module (infra.runtime is set to an out-of-enum value) — it evaluated successfully instead";
    pkgs.runCommand "quickstart-golden-broken-fails" { } "touch $out";

  # AC2 of issue #2735: builtins.tryEval sees only success or failure, never the
  # thrown message, so quickstart-golden-broken-fails alone cannot tell whether
  # the failure came from the `infra.runtime` key or its out-of-enum value.
  # Swapping only the value proves it was the value. This pair does not detect a
  # schema rename, where the key disappears; the two checks below cover that.
  quickstart-golden-broken-with-valid-runtime-evaluates =
    let
      brokenText = builtins.readFile brokenGolden;
      runtimeNeedle = ''infra.runtime = "not-a-real-runtime";'';
      goldenValidRuntime = builtins.toFile "golden-broken-valid-runtime.nix" (
        assert assertMsg (pkgs.lib.hasInfix runtimeNeedle brokenText)
          "cmd/launcher/quickstart/testdata/golden/broken/flake.nix no longer contains the expected out-of-enum infra.runtime line ${runtimeNeedle} — quickstart-golden-broken-with-valid-runtime-evaluates' replaceStrings needle is stale";
        builtins.replaceStrings
          [ runtimeNeedle ]
          [
            ''infra.runtime = "${builtins.head runtimeValues}";''
          ]
          brokenText
      );
    in
    mkEvaluatesCheck "quickstart-golden-broken-with-valid-runtime-evaluates" goldenValidRuntime;

  # Simulates a schema rename, as distinct from the value drift
  # quickstart-golden-broken-fails covers: the unmodified github golden,
  # evaluated against patchedFlakeModule, must fail with an unknown option.
  quickstart-golden-github-with-renamed-runtime-option-fails =
    let
      result =
        builtins.tryEval
          (evalGoldenWith patchedSpindriftInput githubGolden).packages.${system}.spindrift;
    in
    assert assertMsg (!result.success)
      "cmd/launcher/quickstart/testdata/golden/github-github/flake.nix must fail to evaluate against a spindrift flake module with infra.runtime renamed to infra.${renamedRuntimeOption} — it evaluated successfully instead";
    pkgs.runCommand "quickstart-golden-github-with-renamed-runtime-option-fails" { } "touch $out";

  # Positive control for the check above: without it, that failure proves only
  # that patchedFlakeModule broke something, not that the old infra.runtime path
  # is gone. githubGoldenRenamedRuntime sets the option at its new path.
  quickstart-golden-github-with-renamed-runtime-option-evaluates =
    mkEvaluatesCheckWith (evalGoldenWith patchedSpindriftInput)
      "quickstart-golden-github-with-renamed-runtime-option-evaluates"
      githubGoldenRenamedRuntime;

  # nix/fixtures/connector's data, projected by the file the wizard embeds, is
  # the JSON its Go tests read: a change to the fixture, or to the projection,
  # that leaves the committed copy behind fails here.
  quickstart-golden-connector-data-projection =
    let
      committed = builtins.fromJSON (
        builtins.readFile (quickstartDir + "/testdata/fixture-connector-data.json")
      );
    in
    assert assertMsg (connectorDataProjection (fixtureDataFor (import ../../core)) == committed)
      "cmd/launcher/quickstart/testdata/fixture-connector-data.json is not the projection of nix/fixtures/connector/data.nix by cmd/launcher/quickstart/connector-data-projection.nix — regenerate it";
    pkgs.runCommand "quickstart-golden-connector-data-projection" { } "touch $out";

  # The third-party pairing selects the fixture on both axes, and its
  # harness.env holds only knobs the evaluated Consumer's env schema declares:
  # the Connector's own (FIXTURE_TOKEN, FIXTURE_GREETING) beside core's. Its
  # base names a core settings knob (issue #7685): the run input carries that
  # env as the backend's baseEnv, and harness.env must not set it, as the
  # launcher refuses a flakeOption knob in the environment.
  quickstart-golden-fixture-fixture-selects-fixture =
    let
      name = "quickstart-golden-fixture-fixture-selects-fixture";
      outputs = evalGoldenDebug (pairingGolden "fixture-fixture");
      schema = builtins.attrValues outputs.debug.config.spindrift.envSchema;
      knownEnvs = builtins.filter (e: e != null) (map (k: k.env or null) schema);
      flakeOptionEnvs = builtins.filter (e: e != null) (
        map (k: if k.flakeOption or false then k.env or null else null) schema
      );
      assigned = builtins.concatMap (
        line:
        let
          m = builtins.match "#? ?([A-Z][A-Z0-9_]*)=.*" line;
        in
        pkgs.lib.optional (m != null) (pkgs.lib.removeSuffix "_CMD" (builtins.head m))
      ) (pkgs.lib.splitString "\n" (builtins.readFile (goldenDir + "/fixture-fixture/harness.env")));
      unknown = builtins.filter (k: !builtins.elem k knownEnvs) assigned;
      ambient = builtins.filter (k: builtins.elem k flakeOptionEnvs) assigned;
    in
    assert assertMsg (unknown == [ ])
      "${name}: harness.env assigns ${builtins.concatStringsSep ", " unknown}, which the evaluated Consumer's env schema does not declare";
    assert assertMsg (ambient == [ ])
      "${name}: harness.env assigns ${builtins.concatStringsSep ", " ambient}, flakeOption knobs the launcher refuses in the environment (inputdoc.AmbientKnobError); they belong in the flake settings block";
    assert assertMsg (
      builtins.elem "FIXTURE_TOKEN" assigned && builtins.elem "FIXTURE_GREETING" assigned
    ) "${name}: harness.env must carry the fixture Connector's credential and its greeting knob";
    pkgs.runCommand name
      {
        nativeBuildInputs = [ pkgs.jq ];
        launcher = outputs.apps.${system}.default.program;
      }
      ''
        input=$(grep -o -- '--input [^ ]*' "$launcher" | head -n 1 | cut -d' ' -f2)
        jq -e '.artifacts | .FORGE_BACKEND == "FIXTURE" and .TRACKER_AXIS_READ == "FIXTURE" and .TRACKER_AXIS_WRITE == "FIXTURE"' "$input"
        jq -e '.backends[0] | .axes == ["tracker", "forge"] and .gitRemote == "https://git.fixture.test"' "$input"
        jq -e '.backends[0].baseEnv == "FORGEJO_BASE_URL"' "$input"
        jq -e '.settings.FORGEJO_BASE_URL | type == "string" and length > 0' "$input"
        touch $out
      '';
}
