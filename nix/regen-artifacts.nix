# The table of everything `nix run .#regen` writes: one row per generated file,
# per spliced region, and per path regen deletes. nix/regen.nix renders it into
# the regen script; nix/checks/regen-clean.nix reads it to compare every row with
# the committed tree. A new generated artifact is one row here.
#
# Row shapes (a closed key set; anything else throws at evaluation, so a
# mistyped field can never silently skip gofmt or the comparison):
#   whole file:      { path; content; gofmt ? false; }
#   spliced region:  { path; content; beginMarker; endMarker; gofmt ? false; }
#   deleted path:    { path; absent = true; }
# `gofmt` on a spliced row formats the whole file after the splice.
{ lib }:
let
  inherit (lib) escapeShellArg removeSuffix;
  renderers = import ../lib/renderers.nix;
  releaseConfig = import ../lib/release-config.nix;
  schema = import ../lib/env-schema.nix;
  structuralOptionsDoc = import ../lib/structural-options-doc.nix;
  structuralPaths = import ../lib/structural-paths.nix;
  extraOptionPaths = import ../lib/extra-option-paths.nix;
  composedStanzas = import ./consumer-stanzas.nix { inherit lib; };
  consumerStanzas = composedStanzas.stanzas;
  envExample = renderers.renderHarnessEnvExample schema consumerStanzas;
  coreConnectorEnvExample = renderers.renderHarnessEnvExample schema (
    composedStanzas.templateStanzas ../templates/core-connector
  );
  flagTable = renderers.renderFlagTableGo schema;
  knobsFile = renderers.renderKnobsGo schema;
  loadKnobsFile = renderers.renderLoadKnobsGo schema;
  flakeOptionsDoc =
    renderers.renderFlakeOptionsDocFull schema structuralOptionsDoc structuralPaths
      extraOptionPaths;
  driverRegistry = import ../lib/drivers/default.nix { inherit lib; };
  driverDescriptorsFile = renderers.renderDriverDescriptorsGo driverRegistry.descriptorRows;
  dispatchKindsFile = renderers.renderDispatchKindsGo (import ../lib/dispatch-kinds);
  connectorProtocol = import ../lib/connector-protocol;
  connectorProtocolRender = import ../lib/connector-protocol/render.nix;
  connectorProtocolGoFile = connectorProtocolRender.renderGo connectorProtocol;
  connectorProtocolSchemaFile = connectorProtocolRender.renderSchema connectorProtocol;
  sdkProtocolFiles = connectorProtocolRender.renderSDK connectorProtocol (
    import ../lib/connector-protocol/sdk.nix
  );
  admitCaseFiles = connectorProtocolRender.renderAdmitCases connectorProtocol;
  choreCatalog = import ../lib/chore-catalog.nix;
  choreBuiltinsFile = renderers.renderChoreBuiltinsGo choreCatalog;
  securitySourcesFile = renderers.renderSecuritySourcesGo (import ../lib/security-source-catalog.nix);
  agentPaths = import ../lib/agent-paths.nix;
  agentPathsFile = renderers.renderAgentPathsGo agentPaths;
  credentialVarsFile = renderers.renderCredentialVarsFile driverRegistry.bashScrubEnv;
  driverCredentialEnvFile = renderers.renderDriverCredentialEnvGo driverRegistry.credentialEnv;
  runnerFamiliesFile = renderers.renderRunnerFamiliesGo (import ../lib/runners/index.nix { }).rows;
  launcherArtifactsFile = renderers.renderLauncherArtifactsGo (import ../lib/preambles.nix)
    .launcherArtifactsInput;
  quickstartPathTable = import ../lib/quickstart-path-table.nix;
  quickstartPathsFile = renderers.renderQuickstartPathsGo quickstartPathTable;
  consumerStanzasFile = renderers.renderConsumerStanzasGo consumerStanzas;
  coreKnobsFile = renderers.renderCoreKnobsGo schema;
  subcommands = import ../lib/subcommands.nix;
  subcommandsFile = renderers.renderSubcommandsGo subcommands;
  cliFlags = import ../lib/cli-flags.nix;
  cliFlagsFile = renderers.renderCliFlagsGo cliFlags;
  promptContract = import ../lib/prompt-contract.nix;
  outcomeStatusGoFile = renderers.renderOutcomeStatusGo promptContract.outcomeStatusSets;
  researchVerdicts = import ../lib/research-verdicts.nix;
  researchVerdictLabelsGoFile = renderers.renderResearchVerdictLabelsGo researchVerdicts.defaultVerdicts;
  markerChannelsGoFile = renderers.renderMarkerChannelsGo promptContract.markerChannels;
  markerChannel = id: lib.findFirst (r: r.id == id) null promptContract.markerChannels;
  # The comment fragment's payload placeholder is prose with a real newline,
  # kept byte-for-byte from the shipped prompt.
  commentMarkerLine = renderers.renderMarkerLine (markerChannel "comment") ''
    <base64-encoded verdict comment body,
    structured per below>'';
  issueIntentMarkerLine = renderers.renderMarkerLine (markerChannel "issue-intent") "<base64-payload>";
  researchMarkerGoFile = renderers.renderResearchMarkerGo promptContract.researchMarker;
  backendRegistry = import ../lib/backends/default.nix;
  backendRegistryFile = renderers.renderBackendRegistryGo backendRegistry;
  dashboardBackendNamesFile = renderers.renderDashboardBackendNamesGo backendRegistry;
  labelRegistry = import ../lib/labels.nix;
  labelRegistryFile = renderers.renderLabelRegistryGo labelRegistry;
  defaultModelFixture = import ../lib/default-model-fixture.nix;
  defaultModelFixtureGo = renderers.renderDefaultModelFixtureGo defaultModelFixture;
  daemonKnobDefaultsGo = renderers.renderDaemonKnobDefaultsGo schema;
  daemonKnobEnvNamesGo = renderers.renderDaemonKnobEnvNamesGo schema;
  daemonEventRowsGo = renderers.renderDaemonEventRowsGo (import ../lib/daemon-events.nix);
  legacySettingsSection = import ../lib/legacy-settings-section.nix;
  legacySettingsMappingDoc = renderers.renderLegacySettingsMappingDoc legacySettingsSection schema;
  promptAssemblyBoxEnv = import ../lib/promptassembly-boxenv.nix;
  promptAssemblyBoxEnvFile = renderers.renderPromptAssemblyBoxEnvGo promptAssemblyBoxEnv;
  removedKnobsFile = renderers.renderRemovedKnobsGo (import ../lib/removed-knobs.nix);
  removedFragmentVarsFile = renderers.renderRemovedFragmentVarsGo (
    import ../lib/removed-fragment-vars.nix
  );
  axisSignalsJson = renderers.renderAxisSignalsJson (import ../lib/fragment-paths.nix).axisSignals;
  seamFixtureNamesJson = renderers.renderSeamFixtureNamesJson (
    builtins.attrNames (import ./seam-fixture-files.nix (throw "seam fixture names read no values"))
  );
  rowKnobReaders = import ../lib/row-knob-readers.nix;
  documentedFacts = import ../lib/documented-facts.nix { inherit lib; };
  inherit (import ../lib/documented-fact-shape.nix) checkRow;

  # A documented-facts registry row as a spliced-region row. postSplice is a
  # closed vocabulary: anything but "gofmt" or absent throws.
  documentedFactRow =
    unchecked:
    let
      row = checkRow unchecked;
      post = row.postSplice or null;
    in
    if post != null && post != "gofmt" then
      throw "documented-facts row '${row.name or row.docPath}': postSplice must be \"gofmt\" or absent, got ${builtins.toJSON post}"
    else
      {
        path = row.docPath;
        content = row.generated;
        # write_between receives the marker as an awk record, which has no
        # trailing newline; the registry keeps it (assertMarkerShape).
        beginMarker = removeSuffix "\n" row.beginMarker;
        inherit (row) endMarker;
        gofmt = post == "gofmt";
      };

  whole = path: content: { inherit path content; };
  goFile = path: content: {
    inherit path content;
    gofmt = true;
  };
  # A whole-file copy of a core Go file for the SDK, which cannot import core.
  # Only the package clause differs, so the original must open with one; the
  # copy's package is named after its SDK directory. It is a row builder like
  # goFile, not a renderer of Nix data, so it lives here rather than in
  # lib/renderers.nix; regen and regen-clean share it through these rows.
  goCopy =
    path: from:
    let
      lines = lib.splitString "\n" (builtins.readFile (../. + "/${from}"));
      clause = builtins.head lines;
    in
    assert lib.assertMsg (lib.hasPrefix "package " clause)
      "goCopy: ${from} must open with a package clause";
    goFile path (
      "// Code generated by nix/regen.nix from ${from}. DO NOT EDIT.\n\n"
      + lib.concatStringsSep "\n" ([ "package ${baseNameOf (dirOf path)}" ] ++ builtins.tail lines)
    );
  # The check-hygiene fallback fragment is the vendored skill's timing-failure
  # section, heading and the blank line after it excluded, so a Box without the
  # skill still gets it in CHECK. The section runs to the next "## " heading or
  # the end of the file.
  checkHygieneUnbaked =
    let
      heading = "## A check that fails intermittently or on time";
      lines = lib.splitString "\n" (builtins.readFile ../templates/default/skills/check-hygiene/SKILL.md);
      start = lib.lists.findFirstIndex (l: l == heading) null lines;
      body = lib.drop (start + 2) lines;
      end = lib.lists.findFirstIndex (lib.hasPrefix "## ") (builtins.length body) body;
      section = lib.take end body;
    in
    assert lib.assertMsg (
      start != null && section != [ ]
    ) "check-hygiene-unbaked: SKILL.md lost the '${heading}' section";
    lib.concatStringsSep "\n" section;
  driverkitCopy =
    name: goCopy "sdk/driver/${name}_gen.go" "cmd/launcher/internal/driver/driverkit/${name}.go";

  rows = [
    (whole "templates/default/harness.env.example" envExample)
    (whole "templates/core-connector/harness.env.example" coreConnectorEnvExample)
    (whole "cmd/launcher/internal/inputdoc/flagtable_gen.go" flagTable)
    (goFile "cmd/launcher/internal/inputdoc/knobs_gen.go" knobsFile)
    (goFile "cmd/launcher/internal/inputdoc/loadknobs_gen.go" loadKnobsFile)
    (whole "docs/flake-options.md" flakeOptionsDoc)
    (goFile "cmd/launcher/internal/driver/descriptor_gen.go" driverDescriptorsFile)
    (goFile "cmd/launcher/internal/dispatchkind/kinds_gen.go" dispatchKindsFile)
    (goFile "cmd/launcher/internal/connectorprotocol/protocol_gen.go" connectorProtocolGoFile)
    (whole "cmd/launcher/internal/connectorprotocol/protocol.schema.json" connectorProtocolSchemaFile)
  ]
  ++ map (path: goFile path sdkProtocolFiles.${path}) (builtins.attrNames sdkProtocolFiles)
  ++ map driverkitCopy [
    "framer"
    "streamfilter"
    "sessionflag"
  ]
  ++ [
    (whole "templates/default/prompts/fragments/check-hygiene-unbaked.md" checkHygieneUnbaked)
    (goCopy "sdk/forge/errorline_gen.go" "cmd/launcher/internal/forge/errorline.go")
    (goCopy "sdk/connector/graphql_gen.go" "cmd/launcher/internal/connectorhost/graphql.go")
  ]
  ++ map (path: goFile path admitCaseFiles.${path}) (builtins.attrNames admitCaseFiles)
  ++ [
    (whole "cmd/launcher/internal/chore/builtins_gen.go" choreBuiltinsFile)
    (whole "cmd/launcher/internal/chore/sources_gen.go" securitySourcesFile)
    (whole "cmd/launcher/internal/agentpaths/agentpaths_gen.go" agentPathsFile)
    (goFile "cmd/launcher/internal/runner/families_gen.go" runnerFamiliesFile)
    (goFile "cmd/launcher/internal/inputdoc/artifacts_gen.go" launcherArtifactsFile)
    (whole "agent/credential-vars" credentialVarsFile)
    (whole "cmd/launcher/internal/runner/credentialenv_gen.go" driverCredentialEnvFile)
    (whole "cmd/launcher/quickstart/quickstart_paths_gen.go" quickstartPathsFile)
    (goFile "cmd/launcher/quickstart/consumer_stanzas_gen.go" consumerStanzasFile)
    (goFile "cmd/launcher/quickstart/core_knobs_gen.go" coreKnobsFile)
    (whole "cmd/launcher/subcommands_gen.go" subcommandsFile)
    (whole "cmd/launcher/cliflags_gen.go" cliFlagsFile)
    (goFile "cmd/launcher/internal/outcome/status_gen.go" outcomeStatusGoFile)
    (goFile "cmd/launcher/internal/forge/verdict_gen.go" researchVerdictLabelsGoFile)
    (goFile "cmd/launcher/internal/outcome/markerchannels_gen.go" markerChannelsGoFile)
    (goFile "cmd/launcher/internal/forge/researchmarker_gen.go" researchMarkerGoFile)
    (goFile "cmd/launcher/internal/backend/registry_gen.go" backendRegistryFile)
    (goFile "dashboard/backendnames_gen_test.go" dashboardBackendNamesFile)
    (goFile "cmd/launcher/internal/doctor/labelmeta_gen.go" labelRegistryFile)
    (goFile "cmd/launcher/defaultmodels_gen_test.go" defaultModelFixtureGo)
    (goFile "cmd/launcher/internal/daemon/shippeddefaults_gen_test.go" daemonKnobDefaultsGo)
    (goFile "cmd/launcher/daemon/knobenvnames_gen_test.go" daemonKnobEnvNamesGo)
    (goFile "cmd/launcher/internal/daemon/eventrows_gen_test.go" daemonEventRowsGo)
  ]
  ++ map documentedFactRow documentedFacts
  ++ [
    {
      path = "MIGRATING.md";
      content = legacySettingsMappingDoc;
      beginMarker = "<!-- BEGIN GENERATED LEGACY SETTINGS MAPPING -- nix run .#regen -- DO NOT EDIT -->";
      endMarker = "<!-- END GENERATED LEGACY SETTINGS MAPPING -->";
    }
    {
      path = "VERSIONING.md";
      content = renderers.renderChangelogSectionsDoc releaseConfig.settings.changelog-sections;
      beginMarker = "<!-- BEGIN GENERATED CHANGELOG SECTIONS -- nix run .#regen -- DO NOT EDIT -->";
      endMarker = "<!-- END GENERATED CHANGELOG SECTIONS -->";
    }
    (goFile "cmd/launcher/internal/promptassembly/boxenv_gen.go" promptAssemblyBoxEnvFile)
    (goFile "cmd/launcher/removedknobs_gen.go" removedKnobsFile)
    (goFile "cmd/launcher/internal/promptassembly/removed_vars_gen.go" removedFragmentVarsFile)
    (whole "cmd/launcher/internal/promptassembly/testdata/axis-signals.json" axisSignalsJson)
    (whole "cmd/launcher/internal/seamtest/fixtures.json" seamFixtureNamesJson)
    (whole ".release-please-config.json" (
      renderers.renderReleaseConfig releaseConfig.settings releaseConfig.connectors
    ))
    (whole ".github/CODEOWNERS" (
      renderers.renderCodeowners releaseConfig.owner releaseConfig.connectors
    ))
    (whole "templates/default/prompts/fragments/comment-marker-line.md" (commentMarkerLine + "\n"))
    (whole "templates/default/prompts/fragments/issue-intent-marker-line.md" (
      issueIntentMarkerLine + "\n"
    ))
  ]
  ++ map (target: goFile target.path (renderers.renderRowKnobsGo target)) rowKnobReaders.generated
  ++ map (path: {
    inherit path;
    absent = true;
  }) rowKnobReaders.absent;

  allowedKeys = [
    "path"
    "content"
    "gofmt"
    "beginMarker"
    "endMarker"
    "absent"
  ];

  validateRow =
    row:
    let
      label =
        if builtins.isAttrs row && builtins.isString (row.path or null) then
          "regen artifact row '${row.path}'"
        else
          "regen artifact row without a string path";
      bad = builtins.filter (k: !(builtins.elem k allowedKeys)) (builtins.attrNames row);
      has = k: row ? ${k};
    in
    if !builtins.isAttrs row then
      throw "regen artifact row is not an attribute set"
    else if bad != [ ] then
      throw "${label}: unknown key '${builtins.head bad}' (allowed: ${builtins.concatStringsSep ", " allowedKeys})"
    else if !builtins.isString (row.path or null) then
      throw "${label}: path must be a string"
    else if has "absent" then
      if row.absent != true then
        throw "${label}: absent must be true"
      else if
        builtins.attrNames row != [
          "absent"
          "path"
        ]
      then
        throw "${label}: an absent row takes no key besides path"
      else
        row
    else if !builtins.isString (row.content or null) then
      throw "${label}: content must be a string"
    else if !builtins.isBool (row.gofmt or false) then
      throw "${label}: gofmt must be a bool"
    else if has "beginMarker" != has "endMarker" then
      throw "${label}: beginMarker and endMarker must be given together"
    else if
      has "beginMarker" && !(builtins.isString row.beginMarker && builtins.isString row.endMarker)
    then
      throw "${label}: beginMarker and endMarker must be strings"
    else
      row;

  # Strict on purpose: validating lazily would let a bad row survive until a
  # consumer happened to force it.
  validateRows =
    rs:
    let
      checked = map validateRow rs;
      wholePaths = map (r: r.path) (builtins.filter (r: !(r ? beginMarker) && !(r ? absent)) checked);
      splicedRows = builtins.filter (r: r ? beginMarker) checked;
      absentPaths = map (r: r.path) (builtins.filter (r: r ? absent) checked);
      repeated = xs: lib.findFirst (x: builtins.length (builtins.filter (y: y == x) xs) > 1) null xs;
      dup = repeated wholePaths;
      mixed = lib.findFirst (p: builtins.elem p wholePaths) null (map (r: r.path) splicedRows);
      dupSplice = repeated (
        map (r: {
          inherit (r) path beginMarker endMarker;
        }) splicedRows
      );
      clash = lib.findFirst (p: builtins.elem p wholePaths) null absentPaths;
    in
    if dup != null then
      throw "regen artifact row '${dup}': whole-file path appears more than once"
    else if mixed != null then
      throw "regen artifact row '${mixed}': path has both a whole-file row and a spliced row"
    else if dupSplice != null then
      throw "regen artifact row '${dupSplice.path}': two spliced rows share the markers ${builtins.toJSON dupSplice.beginMarker} .. ${builtins.toJSON dupSplice.endMarker}"
    else if clash != null then
      throw "regen artifact row '${clash}': path is both written and deleted"
    else
      builtins.deepSeq checked checked;

  # escapeShellArg puts each rendered artifact in a single-quoted shell word,
  # where a `$` or backtick is a literal byte that must not expand, so
  # ShellCheck's SC2016 is a false positive at every call site below. The
  # directive is emitted per call so ShellCheck still catches a genuine SC2016
  # elsewhere in the script.
  disableSC2016 = call: ''
    # shellcheck disable=SC2016
    ${call}'';

  renderRow =
    row:
    let
      path = escapeShellArg row.path;
      gofmtLine = lib.optionalString (row.gofmt or false) ''
        gofmt -w "$root/"${path}
      '';
    in
    if row ? absent then
      ''
        rm -f "$root/"${path}
      ''
    else if row ? beginMarker then
      disableSC2016 ''
        write_between ${path} \
          ${escapeShellArg row.beginMarker} \
          ${escapeShellArg row.endMarker} \
          ${escapeShellArg row.content}''
      + "\n"
      + gofmtLine
    else
      ''
        mkdir -p "$root/"${escapeShellArg (builtins.dirOf row.path)}
      ''
      + disableSC2016 "write ${path} ${escapeShellArg row.content}"
      + "\n"
      + gofmtLine;

  # Depends only on $root, write, splice/write_between (nix/regen.nix defines
  # them), gofmt, and coreutils, so a Nix sandbox can run it against a scratch
  # tree. It trusts its rows: `rows` below and regen-clean validate theirs.
  renderScript = lib.concatMapStrings renderRow;
in
{
  rows = validateRows rows;
  inherit
    validateRows
    renderScript
    documentedFactRow
    goCopy
    ;
}
