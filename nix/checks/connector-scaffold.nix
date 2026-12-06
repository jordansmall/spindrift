# The Connector scaffolds (templates/connector-tracker, templates/connector-driver,
# templates/connector-forge) must keep the layout of a first-party Connector of
# their kind (connectors/jira, connectors/opencode, connectors/forgejo): the
# same skeleton file set and, per file, the same shape, so `nix run
# .#new-connector` hands out what a first-party Connector looks like. A
# template is a valid Connector named `connectorname`; mapping that token to
# the reference's name lines the two trees up. Compared at evaluation, with
# attr names only (no IFD, nothing built), so the reference gaining a skeleton
# file or a module attr fails here until the scaffold follows. Also refuses the
# word "example" anywhere in a template: a generated Connector carries no
# residue.
{
  pkgs,
  nixpkgs,
  system,
  fixtures,
  ...
}:
let
  inherit (pkgs.lib)
    all
    any
    assertMsg
    attrNames
    attrValues
    concatMap
    concatStringsSep
    elem
    filter
    filterAttrs
    hasInfix
    hasPrefix
    hasSuffix
    head
    mapAttrs'
    match
    nameValuePair
    optionals
    removePrefix
    sort
    subtractLists
    toLower
    unique
    ;
  inherit (pkgs.lib.filesystem) listFilesRecursive;

  token = "connectorname";

  core = import ../../core // {
    inputs.nixpkgs = nixpkgs;
  };
  connectorData = import ../../lib/connector-data.nix;
  connectorNames = import ../../lib/connector-names.nix;
  registry = import ../../lib/drivers/default.nix { inherit (pkgs) lib; };
  inherit (import ../../lib/fragment-paths.nix) declaredBy;

  relFiles = root: map (f: removePrefix "${toString root}/" (toString f)) (listFilesRecursive root);

  # The reference's skeleton: what the scaffold mirrors, not its own tests or goldens.
  skeletonOf = filter (r: !(hasPrefix "testdata/" r) && (!(hasSuffix ".go" r) || r == "main.go"));

  # Every way the template's file set (token mapped to the reference) disagrees with the reference's skeleton.
  fileSetProblems =
    ref: tmpl: refFiles:
    map (r: "${r}: in ${ref}'s skeleton but not the template") (subtractLists tmpl refFiles)
    ++ map (r: "${r}: in the template but not ${ref}'s skeleton") (subtractLists refFiles tmpl);

  sorted = xs: sort (a: b: a < b) xs;

  # The reference's fragment files for the `shipped` keys the template omits;
  # they are dropped from the skeleton the template is compared against.
  omittedFragmentFiles =
    omits: refShipped:
    map (p: "fragments/${p}") (declaredBy (filterAttrs (k: _: elem k omits) refShipped));
  fragmentFilesOf = rs: map (removePrefix "fragments/") (filter (hasPrefix "fragments/") rs);
  fragmentFileProblems =
    declared: files:
    map (r: "fragments/${r}: declared in fragments.nix shipped but absent") (
      subtractLists files declared
    )
    ++ map (r: "fragments/${r}: present but not declared in fragments.nix shipped") (
      subtractLists declared files
    );

  # The template's `shipped` (`toRef` maps its token) must equal the reference's
  # minus the keys in `omits`, which must each be a key the reference ships,
  # plus `adds`, keys the reference does not ship but the template does.
  shippedMatches =
    toRef: omits: adds: ref: tmpl:
    let
      mapped = mapAttrs' (k: v: nameValuePair (toRef k) (map toRef v));
    in
    all (k: ref ? ${k}) omits
    && all (k: !(ref ? ${k})) (attrNames adds)
    && mapped tmpl == removeAttrs ref omits // mapped adds;

  # `got` must hold every name in `required` and none outside `allowed`.
  namesProblems =
    what: required: allowed: got:
    map (n: "${what}: missing ${n}") (subtractLists got required)
    ++ map (n: "${what}: unexpected ${n}") (subtractLists allowed got);
  sameNames =
    what: want: got:
    namesProblems what want want got;

  load = dir: f: import (dir + "/${f}");
  # The `spindrift.connectors.<name>` row core builds from a Connector's data.
  registeredRow =
    dir: name: lib:
    (connectorData.rowsOf lib ((load dir "default.nix").lib.connector { inherit core; })).${name};
  argNames = v: attrNames (builtins.functionArgs v);
  expect = ok: msg: if ok then [ ] else [ msg ];
  # The Connector templates hand out data, not a flake-parts module (#7561).
  dataFormProblems =
    {
      dir,
      entry,
      consumed,
    }:
    expect (builtins.pathExists (dir + "/data.nix") && !builtins.pathExists (dir + "/module.nix"))
      "the template must have data.nix and no module.nix: a Connector template is data core turns into the row"
    ++ expect (
      entry ? data
    ) "default.nix: lib.connector carries no `data` for core to build the row from"
    ++ expect (
      consumed ? ${token}
    ) "a Consumer registering the template's data does not register spindrift.connectors.${token}";

  hasCorpusCase = any (r: match "testdata/corpus/[^/]+/pass\\.jsonl" r != null);

  # What a template of one kind must keep from its reference `ref`. `tmplFiles`
  # narrows the template's file set before the compare (a driver template
  # carries a starter corpus the reference's own testdata outgrows);
  # `omitsFragments` names the reference `shipped` fragments the template
  # deliberately leaves out and `addsFragments` the `shipped` entries it carries
  # beyond the reference's. `mainCalls` are SDK calls main.go must make beyond
  # `<sdkPackage>.Register(`; `extra` adds the kind's own pins, given the
  # trees and `outputs`.
  scaffold =
    {
      tmplDir,
      ref,
      tmplFiles ? (fs: fs),
      omitsFragments ? [ ],
      addsFragments ? { },
      sdkPackage,
      mainCalls ? [ ],
      extra,
    }:
    let
      refDir = ../../connectors + "/${ref}";
      toRef = builtins.replaceStrings [ token ] [ ref ];
      forBoth = f: {
        tmpl = f tmplDir;
        ref = f refDir;
      };
      # The reference's and the template's `f` must take the same arguments.
      sameArgs = what: f: sameNames what (argNames (f refDir)) (argNames (f tmplDir));

      tmplSet = sorted (map toRef (tmplFiles (relFiles tmplDir)));
      # Guarded: a Driver reference carries no fragments.nix.
      omittedFiles = optionals (omitsFragments != [ ]) (
        omittedFragmentFiles omitsFragments (load refDir "fragments.nix").shipped
      );
      addedFiles = map (p: "fragments/${toRef p}") (declaredBy addsFragments);
      fileSet = fileSetProblems ref tmplSet (
        sorted (subtractLists omittedFiles (skeletonOf (relFiles refDir)) ++ addedFiles)
      );

      flakes = forBoth (d: load d "flake.nix");
      entries = forBoth (d: ((load d "default.nix").lib.connector { inherit core; }));
      outputs = forBoth (d: (load d "flake.nix").outputs { inherit core; });
      # What a Consumer registering the template's data gets.
      consumed =
        (fixtures.connectorConsumerVia [
          ../../lib/flakeModule.nix
          (fixtures.registerData entries.tmpl.data)
        ]).debug.config.spindrift.connectors;

      structure =
        sameNames "flake.nix inputs" (attrNames flakes.ref.inputs) (attrNames flakes.tmpl.inputs)
        ++ expect (
          flakes.tmpl.inputs.core.url == flakes.ref.inputs.core.url
        ) "flake.nix: inputs.core.url differs from ${ref}'s"
        ++ sameNames "flake.nix outputs args" (argNames flakes.ref.outputs) (argNames flakes.tmpl.outputs)
        ++ sameNames "flake.nix output attrs" (attrNames outputs.ref) (attrNames outputs.tmpl)
        ++ sameNames "flake.nix checks" (attrNames outputs.ref.checks.${system}) (
          sorted (map toRef (attrNames outputs.tmpl.checks.${system}))
        )
        ++ sameNames "default.nix connector attrs" (attrNames entries.ref) (attrNames entries.tmpl)
        ++ expect (
          (connectorData.fragmentsOf entries.ref == null) == (connectorData.fragmentsOf entries.tmpl == null)
        ) "default.nix: exactly one of the template and ${ref} declares fragments"
        ++ sameArgs "default.nix lib.connector args" (d: (load d "default.nix").lib.connector)
        ++ dataFormProblems {
          dir = tmplDir;
          entry = entries.tmpl;
          inherit consumed;
        }
        ++ sameArgs "package.nix args" (d: load d "package.nix")
        ++ sameArgs "data.nix args" (d: load d "data.nix")
        ++ (
          let
            lines = d: filter (l: l != "") (pkgs.lib.splitString "\n" (builtins.readFile (d + "/go.mod")));
            # A replace's target differs by design: the reference's is in-repo, the
            # template's names the SDK on GitHub.
            directive = l: if hasPrefix "replace " l then head (pkgs.lib.splitString "=>" l) else l;
          in
          expect (
            map (l: directive (toRef l)) (lines tmplDir) == map directive (lines refDir)
          ) "go.mod: directives differ from ${ref}'s"
        )
        ++
          concatMap
            (
              s:
              concatMap
                (
                  { dir, who }:
                  if hasInfix s (builtins.readFile (dir + "/main.go")) then
                    [ ]
                  else
                    [ "main.go (${who}): lacks ${s}" ]
                )
                [
                  {
                    dir = tmplDir;
                    who = "template";
                  }
                  {
                    dir = refDir;
                    who = ref;
                  }
                ]
            )
            (
              [
                "package main\n"
                "\"spindrift.dev/sdk/${sdkPackage}\""
                "${sdkPackage}.Register("
                "\nfunc main() {}\n"
              ]
              ++ mainCalls
            )
        ++ (
          let
            heading = d: head (pkgs.lib.splitString "\n" (builtins.readFile (d + "/CHANGELOG.md")));
          in
          expect (heading tmplDir == heading refDir) "CHANGELOG.md: first line differs from ${ref}'s"
        )
        ++ extra {
          inherit
            ref
            tmplDir
            refDir
            toRef
            tmplSet
            omitsFragments
            addsFragments
            consumed
            ;
          entry = entries.tmpl;
        };
    in
    {
      inherit fileSet structure;
      files = relFiles tmplDir;
      residue = filter (
        r:
        hasInfix "example" (toLower r)
        || hasInfix "example" (toLower (builtins.readFile (tmplDir + "/${r}")))
      ) (relFiles tmplDir);
    };

  # A tracker's and a forge's pins: both are backend Connectors.
  backendExtra =
    {
      ref,
      tmplDir,
      refDir,
      toRef,
      tmplSet,
      omitsFragments,
      addsFragments,
      consumed,
      entry,
    }:
    let
      frag = d: load d "fragments.nix";
      rowOf = dir: name: registeredRow dir name pkgs.lib;
      rows = {
        tmpl = rowOf tmplDir token;
        ref = rowOf refDir ref;
      };
      allKnobFields = r: unique (concatMap attrNames (attrValues (r.knobs or { })));
      routeAttrs = d: unique (concatMap attrNames (load d "routes.nix"));
    in
    # The shared data-form guards already report a template missing either side.
    expect
      (
        !(entry ? data && consumed ? ${token})
        || (
          consumed.${token}.routes == entry.data.routes
          && consumed.${token}.backend.credential == (entry.data.credential or null)
          && attrNames consumed.${token}.knobs == attrNames entry.data.knobs
        )
      )
      "a Consumer registering the template's data does not register spindrift.connectors.${token} with the data's row"
    ++
      # A first-party reference may name its own backend's core credential and
      # declare no knobs (issues #7500 and #7501); a third-party row cannot name a core
      # knob, and names no `credential` at all (core derives `<NAME>_TOKEN`, issue
      # #7560), so the template always declares its own `<NAME>_TOKEN` knob.
      sameNames "registered row attrs" (subtractLists [ "knobs" ] (attrNames rows.ref)) (
        subtractLists [ "knobs" ] (attrNames rows.tmpl)
      )
    # The template's backend and knobs may use fewer of the reference's options
    # (token auth, not Basic), never one it does not. The template is
    # third-party, so it also carries `axes` and `displayName`, which a
    # first-party reference leaves to core's backend rows.
    ++
      namesProblems "registered row backend"
        [
          "module"
          "routes"
          "axes"
          "displayName"
          "base"
        ]
        (
          subtractLists [ "credential" ] (attrNames rows.ref.backend)
          ++ [
            "axes"
            "displayName"
          ]
        )
        (attrNames rows.tmpl.backend)
    ++ expect (
      rows.tmpl.knobs.${token + "ConnectorToken"}.env == connectorNames.derivedCredentialEnv token
    ) "registered row knobs: the template's ${token}ConnectorToken knob must carry the derived env"
    ++ namesProblems "registered row knob fields" [ "env" "group" "doc" ] (
      if rows.ref ? knobs then
        allKnobFields rows.ref
      else
        [
          "env"
          "group"
          "doc"
          "secret"
          "flakeOption"
          "boxEnv"
        ]
    ) (allKnobFields rows.tmpl)
    ++ sameNames "fragments.nix attrs" (attrNames (frag refDir)) (attrNames (frag tmplDir))
    ++ expect (
      toRef (frag tmplDir).name == (frag refDir).name
      && shippedMatches toRef omitsFragments addsFragments (frag refDir).shipped (frag tmplDir).shipped
    ) "fragments.nix: name differs, or shipped is not ${ref}'s minus omitsFragments plus addsFragments"
    ++ fragmentFileProblems (sorted (map toRef (declaredBy (frag tmplDir).shipped))) (
      sorted (fragmentFilesOf tmplSet)
    )
    ++ namesProblems "routes.nix route attrs" [ "method" "host" "path" ] (routeAttrs refDir) (
      routeAttrs tmplDir
    );

  # opencode's row is core's own entry plus `module`; the template's is the
  # whole row, so it is held to the registry's own validators and its closed
  # attribute set (the registry's knownAttrs), not to opencode's.
  # `firstParty` is in no row: mkHarness derives that mark from the batteries
  # wasm, so a row naming it falls outside the set.
  driverExtra =
    { tmplDir, consumed, ... }:
    let
      row = (load tmplDir "row.nix") {
        inherit core;
        inherit (pkgs) lib;
      };
      valid = builtins.tryEval (builtins.deepSeq (registry.assertRow token row) true);
    in
    namesProblems "row.nix row attrs" (registry.requiredAttrs ++ [ "module" ]) registry.knownAttrs (
      attrNames row
    )
    ++ expect valid.success "row.nix: refused by the Driver registry's validators (assertRow in lib/drivers/default.nix)"
    ++ expect (
      consumed.${token} ? driver && attrNames consumed.${token}.driver == attrNames row
    ) "registered row: spindrift.connectors.${token}.driver is not row.nix's row";

  trackerScaffold = scaffold {
    tmplDir = ../../templates/connector-tracker;
    ref = "jira";
    # A third-party tracker owes the three tracker-axis fragments core ships for
    # its own trackers only (lib/fragment-paths.nix, issue #7647).
    addsFragments = {
      "filer-dedup.md" = [ token ];
      "pr-body-issue-ref.md" = [ token ];
      "pr-body-no-issue-ref.md" = [ token ];
    };
    sdkPackage = "tracker";
    extra = backendExtra;
  };
  forgeScaffold = scaffold {
    tmplDir = ../../templates/connector-forge;
    ref = "forgejo";
    # The template's starter test; skeletonOf drops the reference's own tests.
    tmplFiles = filter (r: !(hasSuffix "_test.go" r));
    # forgejo's filer-dedup.md is tracker-axis; the forge scaffold contributes
    # to the forge axis only.
    omitsFragments = [ "filer-dedup.md" ];
    sdkPackage = "forge";
    mainCalls = [
      "forge.RegisterBranches("
      "forge.RegisterPRs("
    ];
    extra = backendExtra;
  };
  driverScaffold = scaffold {
    tmplDir = ../../templates/connector-driver;
    ref = "opencode";
    # opencode's own testdata outgrows the template's starter corpus.
    tmplFiles = filter (r: !(hasPrefix "testdata/" r));
    sdkPackage = "driver";
    extra = driverExtra;
  };

  # A scaffold's data and fragments through mkHarness's own validation, as a
  # Consumer registering them hits it (issue #7647): the registration checks
  # fire as the row is read and the fragment validation as the image's prompt
  # dir is derived, so forcing every image's derivation path is the whole test,
  # with nothing built. The template-to-reference comparison above cannot see a
  # fragment folder mkHarness would refuse.
  harnessAccepts =
    baseline: data:
    let
      consumer = fixtures.consumerAtVia baseline { } [
        ../../lib/flakeModule.nix
        (fixtures.registerData data)
      ];
      images = consumer.packages.${system};
    in
    (builtins.tryEval (builtins.deepSeq (attrValues (builtins.mapAttrs (_: p: p.drvPath) images)) true))
    .success;
  scaffoldedData = tmplDir: ((load tmplDir "default.nix").lib.connector { inherit core; }).data;
  # The same data with `file` dropped from the shipped set and the folder, so
  # the Connector contributes cleanly yet no longer serves its declared axis.
  withoutFragment =
    data: file:
    data
    // {
      fragments = data.fragments // {
        dir = builtins.path {
          path = data.fragments.dir;
          name = "fragments-without-${file}";
          filter = p: _: baseNameOf p != file;
        };
        shipped = removeAttrs data.fragments.shipped [ file ];
      };
    };
  # The pure rule behind the refusal: tryEval cannot tell an unserved axis from
  # any other throw, so the control also pins the problem's wording.
  unservedOf =
    d:
    (import ../../lib/fragment-paths.nix).unservedProblems {
      inherit (d) name axes;
      shipped = d.fragments.shipped;
    };
  harnessScaffold =
    kind: owed:
    let
      name = "connector-scaffold-harness-${kind}";
      data = scaffoldedData (../../templates + "/connector-${kind}");
      baseline = ../fixtures/connector-scaffold-baseline + "/${kind}";
    in
    assert assertMsg (harnessAccepts baseline data)
      "${name}: mkHarness refuses the template's data and fragments registered as a Consumer would";
    assert assertMsg (all (
      f: !harnessAccepts baseline (withoutFragment data f)
    ) owed) "${name}: control: dropping an owed fragment must make mkHarness refuse";
    assert assertMsg (unservedOf data == [ ])
      "${name}: the template's own fragments must leave no declared axis unserved, got: ${builtins.toJSON (unservedOf data)}";
    assert assertMsg (all
      (
        f:
        let
          problems = unservedOf (withoutFragment data f);
        in
        builtins.length problems == 1
        && hasInfix "${data.name}/${f}: the ${data.name} Connector declares axis" (head problems)
        && hasInfix "ships no ${f}" (head problems)
      )
      owed
    ) "${name}: dropping an owed fragment must draw one problem naming the Connector and that fragment";
    pkgs.runCommand name { } "touch $out";

  controls = {
    moduleFormIsRefused =
      builtins.length (dataFormProblems {
        dir = ./.;
        entry = { };
        consumed = { };
      }) == 3;
    dataFormPasses =
      dataFormProblems {
        dir = ../fixtures/connector;
        entry.data = { };
        consumed.${token} = { };
      } == [ ];
    dataFormRowRead = (registeredRow ../fixtures/connector "fixture" pkgs.lib) ? backend;
    refGainsAFile = fileSetProblems "r" [ "a.nix" ] [ "a.nix" "foo.nix" ] != [ ];
    templateGainsAFile = fileSetProblems "r" [ "a.nix" "foo.nix" ] [ "a.nix" ] != [ ];
    sameFiles = fileSetProblems "r" [ "a.nix" ] [ "a.nix" ] == [ ];
    skeletonDropsTestsAndGoldens =
      skeletonOf [
        "main.go"
        "reads.go"
        "testdata/x.md"
        "a.nix"
      ] == [
        "main.go"
        "a.nix"
      ];
    missingAttr = namesProblems "x" [ "a" ] [ "a" "b" ] [ ] != [ ];
    extraAttr = namesProblems "x" [ "a" ] [ "a" ] [ "a" "b" ] != [ ];
    optionalAttrOk = namesProblems "x" [ "a" ] [ "a" "b" ] [ "a" ] == [ ];
    corpusCaseFound = hasCorpusCase [ "testdata/corpus/basic/pass.jsonl" ];
    corpusCaseNeedsPass = !(hasCorpusCase [ "testdata/corpus/basic/result.golden.txt" ]);
    corpusCaseNeedsACaseDir = !(hasCorpusCase [ "testdata/pass.jsonl" ]);
    undeclaredFragmentFile = fragmentFileProblems [ "t/a.md" ] [ "t/a.md" "t/b.md" ] != [ ];
    declaredFragmentFileAbsent = fragmentFileProblems [ "t/a.md" "t/b.md" ] [ "t/a.md" ] != [ ];
    declaredFragmentFilesPresent = fragmentFileProblems [ "t/a.md" ] [ "t/a.md" ] == [ ];
    fragmentFilesOfKeepsOnlyFragments =
      fragmentFilesOf [
        "main.go"
        "fragments/t/a.md"
      ] == [ "t/a.md" ];
    omittedFragmentFilesDropsOnlyThose =
      omittedFragmentFiles [ "b.md" ] {
        "a.md" = [ "t" ];
        "b.md" = [
          "t"
          "u"
        ];
      } == [
        "fragments/t/b.md"
        "fragments/u/b.md"
      ];
    noOmissionDropsNothing = omittedFragmentFiles [ ] { "a.md" = [ "t" ]; } == [ ];
    shippedEqualPasses = shippedMatches (x: x) [ ] { } { "a.md" = [ "t" ]; } { "a.md" = [ "t" ]; };
    shippedOmissionPasses = shippedMatches (x: x) [ "b.md" ] { } {
      "a.md" = [ "t" ];
      "b.md" = [ "t" ];
    } { "a.md" = [ "t" ]; };
    shippedTemplateMissingKey =
      !shippedMatches (x: x) [ ] { } {
        "a.md" = [ "t" ];
        "b.md" = [ "t" ];
      } { "a.md" = [ "t" ]; };
    shippedKeyRefLacks = !shippedMatches (x: x) [ ] { } { "a.md" = [ "t" ]; } { "b.md" = [ "t" ]; };
    shippedTemplateKeepsOmittedKey =
      !shippedMatches (x: x) [ "b.md" ] { }
        {
          "a.md" = [ "t" ];
          "b.md" = [ "t" ];
        }
        {
          "a.md" = [ "t" ];
          "b.md" = [ "t" ];
        };
    shippedFolderListDiffers =
      !shippedMatches (x: x) [ ] { } {
        "a.md" = [
          "t"
          "u"
        ];
      } { "a.md" = [ "t" ]; };
    shippedOmissionRefLacks =
      !shippedMatches (x: x) [ "nope.md" ] { } { "a.md" = [ "t" ]; } { "a.md" = [ "t" ]; };
    shippedMapsToken = shippedMatches (builtins.replaceStrings [ "tok" ] [ "ref" ]) [ ] { } {
      "ref.md" = [ "ref" ];
    } { "tok.md" = [ "tok" ]; };
    shippedAddPasses = shippedMatches (x: x) [ ] { "b.md" = [ "t" ]; } { "a.md" = [ "t" ]; } {
      "a.md" = [ "t" ];
      "b.md" = [ "t" ];
    };
    shippedAddMissing =
      !shippedMatches (x: x) [ ] { "b.md" = [ "t" ]; } { "a.md" = [ "t" ]; } { "a.md" = [ "t" ]; };
    shippedAddRefHas =
      !shippedMatches (x: x) [ ] { "a.md" = [ "t" ]; } { "a.md" = [ "t" ]; } { "a.md" = [ "t" ]; };
  };
  failedControls = filter (n: !controls.${n}) (attrNames controls);

  check =
    name: dir: s:
    assert assertMsg (
      failedControls == [ ]
    ) "${name} self-test failed: ${concatStringsSep ", " failedControls}";
    assert assertMsg (s.files != [ ]) "${name} found no template files; the scan is vacuous";
    assert assertMsg (
      s.fileSet == [ ]
    ) "${dir}'s file set drifted from its reference's skeleton:\n${concatStringsSep "\n" s.fileSet}";
    assert assertMsg (
      s.structure == [ ]
    ) "${dir}'s structure drifted from its reference's:\n${concatStringsSep "\n" s.structure}";
    assert assertMsg (s.residue == [ ])
      "${dir} carries the word \"example\" (a generated Connector must have no residue): ${concatStringsSep ", " s.residue}";
    pkgs.runCommand name { } "touch $out";
in
{
  connector-scaffold = check "connector-scaffold" "templates/connector-tracker" trackerScaffold;

  connector-scaffold-driver =
    assert assertMsg (hasCorpusCase driverScaffold.files)
      "templates/connector-driver carries no starter corpus (testdata/corpus/<case>/pass.jsonl)";
    check "connector-scaffold-driver" "templates/connector-driver" driverScaffold;

  connector-scaffold-harness-tracker = harnessScaffold "tracker" [
    "filer-dedup.md"
    "pr-body-issue-ref.md"
    "pr-body-no-issue-ref.md"
  ];

  connector-scaffold-harness-forge = harnessScaffold "forge" [ "fix-ci-read.md" ];

  connector-scaffold-forge =
    check "connector-scaffold-forge" "templates/connector-forge"
      forgeScaffold;
}
