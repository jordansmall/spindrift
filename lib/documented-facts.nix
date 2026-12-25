# The documentedFact registry (issue #2948, spec #2921): one row per generated
# marker-delimited span whose content must stay byte-for-byte in sync with a
# source of truth, a Nix value or, for the GUARD RUNNER rows, a tracked JS
# fragment. One shared list so each span's marker literals, host file, and
# renderer call are typed once: regen.nix splices each span in place, "regen is
# clean" (nix/checks/regen-clean.nix) guards it, and baked-skills.nix looks rows
# up by name.

# A row's name must stay stable, because baked-skills.nix and error messages key
# off it, and baked-skills.nix throws on a duplicate. beginMarker carries a
# trailing "\n" and endMarker does not, matching the splice in nix/regen.nix.

# postSplice = "gofmt" marks a span inside Go source that `gofmt -w` reformats past
# the span itself, so both checker and regenerator must run `gofmt -w` over the
# whole file before comparing or writing, or a string diff reports false drift.

# Each renderer here is the one `nix run .#regen` calls, so the check and the
# regenerator cannot drift apart (issue #402).
{ lib }:
let
  renderers = import ./renderers.nix;
  daemonEvents = import ./daemon-events.nix;
  defaultModelFixture = import ./default-model-fixture.nix;
  schema = import ./env-schema.nix;
  structuralTemplateExamples = import ./structural-template-examples.nix { inherit lib; };
  consumerStanzas = (import ../nix/consumer-stanzas.nix { inherit lib; }).stanzas;
  bakedSkills = import ./baked-skills.nix;
  gateVocabulary = import ./gate-vocabulary.nix;
  structuralPaths = import ./structural-paths.nix;
  extraOptionPaths = import ./extra-option-paths.nix;
  driverMap = import ./driver-map.nix;
  buildConstants = import ./build-constants.nix;
  rosterDefaults = (import ./roster-schema-defaults.nix { inherit lib; }).rosterDefaults;
  rosterNames = map (e: e.name) ((import ./roster.nix { inherit lib; }).defaultRoster { });
  bashHooks = import ./bash-hooks.nix;
  connectorProtocol = import ./connector-protocol;
  connectorProtocolRender = import ./connector-protocol/render.nix;
  # agent/guard-runner.js minus its header paragraph (up to the first blank line).
  # Pinning both ends of the dropped paragraph catches a blank line added inside
  # the header, which would otherwise splice the rest of it into both plugins.
  guardRunnerJs =
    let
      paragraphs = lib.splitString "\n\n" (builtins.readFile ../agent/guard-runner.js);
      header = builtins.head paragraphs;
    in
    assert lib.assertMsg
      (
        builtins.length paragraphs > 1
        && lib.hasPrefix "// Source of the guard-runner code" header
        && lib.hasSuffix "so it never loads on its own." header
      )
      "guardRunnerJs: agent/guard-runner.js must open with its whole header paragraph, then a blank line";
    lib.concatStringsSep "\n\n" (builtins.tail paragraphs);
  guardRunnerRow = name: docPath: {
    inherit name docPath;
    blockName = "GUARD RUNNER";
    sourceDesc = "agent/guard-runner.js";
    beginMarker = "// BEGIN GENERATED GUARD RUNNER -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "// END GENERATED GUARD RUNNER";
    generated = guardRunnerJs;
  };
in
[
  {
    name = "default-models-doc";
    docPath = "docs/reference.md";
    blockName = "DEFAULT MODELS";
    sourceDesc = "lib/default-model-fixture.nix";
    beginMarker = "<!-- BEGIN GENERATED DEFAULT MODELS -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED DEFAULT MODELS -->";
    generated = renderers.renderDefaultModelsDoc defaultModelFixture;
  }
  {
    name = "driver-valued-paths-doc";
    docPath = "docs/reference.md";
    blockName = "DRIVER-VALUED PATHS";
    sourceDesc = "the driverValued rows of lib/env-schema.nix and lib/structural-options-doc.nix, via lib/driver-map.nix";
    beginMarker = "<!-- BEGIN GENERATED DRIVER-VALUED PATHS -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED DRIVER-VALUED PATHS -->";
    generated = renderers.renderDriverValuedPathsDoc driverMap.paths;
  }
  {
    name = "roster-doc-flake-path";
    docPath = "docs/reference.md";
    blockName = "ROSTER FLAKE PATH";
    sourceDesc = "lib/structural-paths.nix's roster entry";
    beginMarker = "<!-- BEGIN GENERATED ROSTER FLAKE PATH -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED ROSTER FLAKE PATH -->";
    generated = renderers.renderRosterFlakePathDoc structuralPaths.roster;
  }
  {
    name = "roster-doc-efforts";
    docPath = "docs/reference.md";
    blockName = "ROSTER EFFORTS";
    sourceDesc = "lib/roster-schema-defaults.nix's rosterDefaults";
    beginMarker = "<!-- BEGIN GENERATED ROSTER EFFORTS -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED ROSTER EFFORTS -->";
    generated = renderers.renderRosterEffortsDoc rosterDefaults rosterNames;
  }
  {
    name = "dogfood-doc-roster-pins";
    docPath = "docs/reference.md";
    blockName = "DOGFOOD ROSTER PINS";
    sourceDesc = "lib/default-model-fixture.nix's dogfoodPins";
    beginMarker = "<!-- BEGIN GENERATED DOGFOOD ROSTER PINS -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED DOGFOOD ROSTER PINS -->";
    generated = renderers.renderDogfoodRosterPinsDoc defaultModelFixture;
  }
  {
    name = "dogfood-doc-models-guard";
    docPath = "docs/reference.md";
    blockName = "DOGFOOD MODELS";
    # The "-guard" suffix is historical and stays for name stability.
    sourceDesc = "lib/default-model-fixture.nix's schemaDefaults";
    beginMarker = "<!-- BEGIN GENERATED DOGFOOD MODELS -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED DOGFOOD MODELS -->";
    generated = renderers.renderDogfoodModelsDoc defaultModelFixture;
  }
  {
    name = "byname-example-doc";
    docPath = "docs/reference.md";
    blockName = "BYNAME EXAMPLE";
    sourceDesc = "lib/structural-template-examples.nix's byName entry";
    beginMarker = "<!-- BEGIN GENERATED BYNAME EXAMPLE -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED BYNAME EXAMPLE -->";
    generated = renderers.renderByNameExampleDoc (
      builtins.head (builtins.filter (e: lib.last e.path == "byName") structuralTemplateExamples)
    );
  }
  {
    name = "option-surface-doc-paths";
    docPath = "docs/reference.md";
    blockName = "OPTION SURFACE TABLE";
    # The "-paths" name is narrower than the row, which now owns the whole table
    # (issue #2950), but it stays for name stability.
    sourceDesc = "lib/structural-paths.nix, lib/byname-paths.nix, lib/driver-map.nix, and lib/build-constants.nix";
    beginMarker = "<!-- BEGIN GENERATED OPTION SURFACE TABLE -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED OPTION SURFACE TABLE -->";
    generated = renderers.renderOptionSurfaceTableDoc {
      inherit structuralPaths extraOptionPaths;
      nixBuilderImage = buildConstants.nixBuilderImage;
    };
  }
  {
    name = "settings-example-models-doc";
    docPath = "docs/reference.md";
    blockName = "SETTINGS EXAMPLE MODELS";
    sourceDesc = "lib/default-model-fixture.nix";
    beginMarker = "# BEGIN GENERATED SETTINGS EXAMPLE MODELS -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "# END GENERATED SETTINGS EXAMPLE MODELS";
    generated = renderers.renderSettingsExampleModelsDoc defaultModelFixture schema;
  }
  {
    name = "settings-example-labels-doc";
    docPath = "docs/reference.md";
    blockName = "SETTINGS EXAMPLE LABELS";
    sourceDesc = "lib/env-schema.nix";
    beginMarker = "# BEGIN GENERATED SETTINGS EXAMPLE LABELS -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "# END GENERATED SETTINGS EXAMPLE LABELS";
    generated = renderers.renderSettingsExampleLabelsDoc schema;
  }
  {
    name = "settings-example-config-doc";
    docPath = "docs/reference.md";
    blockName = "SETTINGS EXAMPLE CONFIG";
    sourceDesc = "lib/env-schema.nix";
    beginMarker = "# BEGIN GENERATED SETTINGS EXAMPLE CONFIG -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "# END GENERATED SETTINGS EXAMPLE CONFIG";
    generated = renderers.renderSettingsExampleConfigDoc schema;
  }
  {
    name = "settings-example-tuning-doc";
    docPath = "docs/reference.md";
    blockName = "SETTINGS EXAMPLE TUNING";
    sourceDesc = "lib/env-schema.nix";
    beginMarker = "# BEGIN GENERATED SETTINGS EXAMPLE TUNING -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "# END GENERATED SETTINGS EXAMPLE TUNING";
    generated = renderers.renderSettingsExampleTuningDoc schema;
  }
  {
    name = "template-settings-block";
    docPath = "templates/default/flake.nix";
    blockName = "SETTINGS EXAMPLE";
    sourceDesc = "lib/env-schema.nix and nix/consumer-stanzas.nix";
    beginMarker = "            # BEGIN GENERATED SETTINGS EXAMPLE -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "            # END GENERATED SETTINGS EXAMPLE";
    generated = renderers.renderTemplateSettingsBlock schema consumerStanzas structuralTemplateExamples;
  }
  {
    name = "baked-skills-probes-gen";
    docPath = "cmd/launcher/internal/promptassembly/skillprobe.go";
    blockName = "SKILL-BAKED PROBES";
    sourceDesc = "lib/baked-skills.nix";
    beginMarker = "\t// BEGIN GENERATED SKILL-BAKED PROBES -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "\t// END GENERATED SKILL-BAKED PROBES";
    generated = renderers.renderBakedSkillProbesGo bakedSkills;
    postSplice = "gofmt";
  }
  {
    name = "baked-skills-flags-gen";
    docPath = "cmd/launcher/driver-exec/assembleprompt_cmd.go";
    blockName = "SKILL-BAKED FLAGS";
    sourceDesc = "lib/baked-skills.nix";
    beginMarker = "\t// BEGIN GENERATED SKILL-BAKED FLAGS -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "\t// END GENERATED SKILL-BAKED FLAGS";
    generated = renderers.renderBakedSkillFlagsGo bakedSkills;
  }
  {
    name = "baked-skills-env-assign-gen";
    docPath = "cmd/launcher/driver-exec/assembleprompt_cmd.go";
    blockName = "SKILL-BAKED ENV";
    sourceDesc = "lib/baked-skills.nix";
    beginMarker = "\t// BEGIN GENERATED SKILL-BAKED ENV -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "\t// END GENERATED SKILL-BAKED ENV";
    generated = renderers.renderBakedSkillEnvAssignGo bakedSkills;
    postSplice = "gofmt";
  }
  {
    name = "baked-skills-fields-gen";
    docPath = "cmd/launcher/internal/promptassembly/env.go";
    blockName = "SKILL-BAKED FIELDS";
    sourceDesc = "lib/baked-skills.nix";
    beginMarker = "\t// BEGIN GENERATED SKILL-BAKED FIELDS -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "\t// END GENERATED SKILL-BAKED FIELDS";
    generated = renderers.renderBakedSkillFieldsGo bakedSkills;
    postSplice = "gofmt";
  }
  {
    name = "baked-skills-gates-gen";
    docPath = "cmd/launcher/internal/promptassembly/gates.go";
    blockName = "SKILL-BAKED GATES";
    sourceDesc = "lib/gate-vocabulary.nix";
    beginMarker = "\t// BEGIN GENERATED SKILL-BAKED GATES -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "\t// END GENERATED SKILL-BAKED GATES";
    generated = renderers.renderBakedSkillGatesGo gateVocabulary.skillBaked;
    postSplice = "gofmt";
  }
  {
    name = "opencode-guards-hooks-gen";
    docPath = "agent/opencode-guards.js";
    blockName = "OPENCODE HOOKS";
    sourceDesc = "lib/bash-hooks.nix";
    beginMarker = "// BEGIN GENERATED OPENCODE HOOKS -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "// END GENERATED OPENCODE HOOKS";
    generated = renderers.renderOpencodeHooksJs bashHooks.opencodeHooks;
  }
  {
    name = "pi-hook-bridge-hooks-gen";
    docPath = "agent/pi-hook-bridge.js";
    blockName = "PI HOOKS";
    sourceDesc = "lib/bash-hooks.nix";
    beginMarker = "// BEGIN GENERATED PI HOOKS -- nix run .#regen -- DO NOT EDIT\n";
    endMarker = "// END GENERATED PI HOOKS";
    generated = renderers.renderPiHooksJs bashHooks.piHooks;
  }
  (guardRunnerRow "opencode-guards-runner-gen" "agent/opencode-guards.js")
  (guardRunnerRow "pi-hook-bridge-runner-gen" "agent/pi-hook-bridge.js")
  {
    name = "opencode-guards-hook-order-doc";
    docPath = "docs/reference.md";
    blockName = "OPENCODE HOOK ORDER";
    sourceDesc = "lib/bash-hooks.nix";
    beginMarker = "<!-- BEGIN GENERATED OPENCODE HOOK ORDER -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED OPENCODE HOOK ORDER -->";
    generated = renderers.renderOpencodeHookOrderDoc bashHooks.opencodeHooks;
  }
  {
    name = "daemon-event-stream-table";
    docPath = "docs/reference.md";
    blockName = "DAEMON EVENT STREAM";
    sourceDesc = "lib/daemon-events.nix";
    beginMarker = "<!-- BEGIN GENERATED DAEMON EVENT STREAM -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED DAEMON EVENT STREAM -->";
    generated = renderers.renderDaemonEventsDoc daemonEvents;
  }
  {
    name = "connector-admit-cases-doc";
    docPath = "docs/reference.md";
    blockName = "CONNECTOR ADMIT CASES";
    sourceDesc = "lib/connector-protocol/default.nix's admitCases";
    beginMarker = "<!-- BEGIN GENERATED CONNECTOR ADMIT CASES -- nix run .#regen -- DO NOT EDIT -->\n";
    endMarker = "<!-- END GENERATED CONNECTOR ADMIT CASES -->";
    generated = connectorProtocolRender.renderAdmitCasesDoc connectorProtocol;
  }
]
