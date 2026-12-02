# Baked-skill end-to-end regression guards (issue #2532); the per-span drift
# checks are lib/documented-facts.nix rows (nix/checks/schema-drift.nix, issue
# #2949). This file keeps the two a per-row string-diff cannot express, a
# synthetic seventh row driven through every renderer and a missing BEGIN
# marker that must throw, plus rowByName's own guard.
{
  pkgs,
  launcherGoModules,
  goCheckEnv,
  ...
}:
let
  renderers = import ../../lib/renderers.nix;
  bakedSkills = import ../../lib/baked-skills.nix;
  # nix/checks/schema-drift.nix imports this same marker-splice and
  # drift-comparison implementation (issue #2949).
  documentedFactChecker = import ../../lib/documented-fact-checker.nix { inherit pkgs; };
  inherit (documentedFactChecker) spliceShellFn;

  # The two guards below source their marker literals from these rows
  # (issue #2949) instead of keeping a separate copy.
  documentedFacts = import ../../lib/documented-facts.nix { inherit (pkgs) lib; };
  rowByName =
    name:
    let
      matches = builtins.filter (r: r.name == name) documentedFacts;
    in
    if matches == [ ] then
      throw "nix/checks/baked-skills.nix: no documentedFacts row named \"${name}\" (lib/documented-facts.nix row name may have been renamed)"
    else
      builtins.head matches;
  probesRow = rowByName "baked-skills-probes-gen";
  flagsRow = rowByName "baked-skills-flags-gen";
  envRow = rowByName "baked-skills-env-assign-gen";
  fieldsRow = rowByName "baked-skills-fields-gen";
  gatesRow = rowByName "baked-skills-gates-gen";
in
{
  # Regression guard (issue #2532 AC2): adding a row to lib/baked-skills.nix
  # must flow through every renderer with no edit to any consumer file. This
  # is end to end on purpose, not a string-diff against a renderer's raw
  # output: it splices a synthetic seventh row's spans into copies of the real
  # committed files, compiles that tree, and runs it.
  baked-skills-add-row-guard =
    let
      inherit (pkgs.lib) removeSuffix;

      extra = {
        name = "test-skill";
        goVar = "testSkillSkillBaked";
        field = "TestSkillSkillBaked";
        gate = "TEST_SKILL_BAKED";
      };
      withExtra = bakedSkills ++ [ extra ];

      # spliceShellFn's `splice` matches a bare line with awk `$0 == begin`,
      # but rows store beginMarker with a trailing "\n", so strip it. Same
      # removeSuffix as nix/regen.nix's write_between call sites.
      probesBegin = removeSuffix "\n" probesRow.beginMarker;
      probesEnd = probesRow.endMarker;
      flagsBegin = removeSuffix "\n" flagsRow.beginMarker;
      flagsEnd = flagsRow.endMarker;
      envBegin = removeSuffix "\n" envRow.beginMarker;
      envEnd = envRow.endMarker;
      fieldsBegin = removeSuffix "\n" fieldsRow.beginMarker;
      fieldsEnd = fieldsRow.endMarker;
      gatesBegin = removeSuffix "\n" gatesRow.beginMarker;
      gatesEnd = gatesRow.endMarker;

      probesRaw = pkgs.writeText "baked-skills-add-row-guard-probes.raw" (
        renderers.renderBakedSkillProbesGo withExtra
      );
      flagsRaw = pkgs.writeText "baked-skills-add-row-guard-flags.raw" (
        renderers.renderBakedSkillFlagsGo withExtra
      );
      envRaw = pkgs.writeText "baked-skills-add-row-guard-env.raw" (
        renderers.renderBakedSkillEnvAssignGo withExtra
      );
      fieldsRaw = pkgs.writeText "baked-skills-add-row-guard-fields.raw" (
        renderers.renderBakedSkillFieldsGo withExtra
      );
      gatesRaw = pkgs.writeText "baked-skills-add-row-guard-gates.raw" (
        renderers.renderBakedSkillGatesGo withExtra
      );

      # Spliced into the reconstructed tree's driver-exec package, reusing its
      # coveredCellArgs and replaceArg helpers.
      testFile = pkgs.writeText "bakedskillsaddrowguard_test.go" ''
        package main

        import (
        	"bytes"
        	"io"
        	"os"
        	"path/filepath"
        	"strings"
        	"testing"

        	"spindrift.dev/launcher/internal/promptassembly"
        	"spindrift.dev/launcher/internal/testutil"
        )

        // TestBakedSkillsAddRowGuard is spliced into a reconstructed, compiled
        // copy of the real launcher tree by nix/checks/baked-skills.nix's
        // baked-skills-add-row-guard check (issue #2532 AC2). It proves a
        // synthetic seventh lib/baked-skills.nix row (test-skill /
        // --test-skill-skill-baked / TestSkillSkillBaked / TEST_SKILL_BAKED),
        // spliced into the real FLAGS/ENV/FIELDS/GATES generated spans and
        // compiled for real, actually reaches promptassembly.Assemble's
        // fragment-inclusion chain end to end: CLI flag ->
        // *testSkillSkillBaked -> Env.TestSkillSkillBaked ->
        // Gates()["TEST_SKILL_BAKED"] -> registry gate lookup -> fragment
        // rendered into the assembled prompt -- not a string comparison
        // against a renderer's raw output.
        func TestBakedSkillsAddRowGuard(t *testing.T) {
        	// The registry is only the injected row, so the sentinel can come from
        	// nowhere else. It borrows a real fragment/var pair so its effect is
        	// observable through the ''${CAVEMAN_STEP} placeholder.
        	registryPath := testutil.WriteRegistry(t, []promptassembly.FragmentRow{{
        		Gate:     "TEST_SKILL_BAKED",
        		Fragment: "caveman-directive.md",
        		Var:      "CAVEMAN_STEP",
        	}})

        	// distinctiveSentinel is caveman-directive.md's only sentence --
        	// unique enough that it never otherwise appears in the
        	// covered-cell prompt.
        	const distinctiveSentinel = "Default to the `/caveman` skill for all narration and prose output this run."

        	run := func(testSkillBaked bool) string {
        		promptOutput := filepath.Join(t.TempDir(), "prompt.txt")
        		agentsJSONOutput := filepath.Join(t.TempDir(), "agents.json")
        		handoffOutput := filepath.Join(t.TempDir(), "handoff.json")
        		args := coveredCellArgs(t, promptOutput, agentsJSONOutput, handoffOutput)
        		args = replaceArg(args, "--registry", registryPath)
        		if testSkillBaked {
        			args = replaceArg(args, "--test-skill-skill-baked", "true")
        		} else {
        			args = replaceArg(args, "--test-skill-skill-baked", "false")
        		}

        		var stdout bytes.Buffer
        		rc := runAssemblePrompt(args, &stdout, io.Discard)
        		if rc != 0 {
        			t.Fatalf("runAssemblePrompt(--test-skill-skill-baked=%v) exit = %d, want 0 (stdout=%q)", testSkillBaked, rc, stdout.String())
        		}
        		promptBytes, err := os.ReadFile(promptOutput)
        		if err != nil {
        			t.Fatalf("read prompt output: %v", err)
        		}
        		return string(promptBytes)
        	}

        	truePrompt := run(true)
        	if !strings.Contains(truePrompt, distinctiveSentinel) {
        		t.Errorf("--test-skill-skill-baked=true prompt missing the caveman-directive.md sentinel %q -- the injected TEST_SKILL_BAKED gate never reached Assemble's fragment-inclusion chain", distinctiveSentinel)
        	}

        	falsePrompt := run(false)
        	if strings.Contains(falsePrompt, distinctiveSentinel) {
        		t.Errorf("--test-skill-skill-baked=false prompt contains the caveman-directive.md sentinel %q, want it absent", distinctiveSentinel)
        	}
        }
      '';

      # Runs inside the reconstructed promptassembly package: the spliced
      # ProbeBakedSkills must see the injected row's SKILL.md on disk.
      probeTestFile = pkgs.writeText "bakedskillsprobeaddrowguard_test.go" ''
        package promptassembly

        import (
        	"os"
        	"path/filepath"
        	"testing"
        )

        func TestBakedSkillsProbeAddRowGuard(t *testing.T) {
        	dir := t.TempDir()
        	var absent Env
        	absent.ProbeBakedSkills(dir)
        	if absent.TestSkillSkillBaked {
        		t.Error("TestSkillSkillBaked = true with no test-skill/SKILL.md")
        	}
        	if err := os.MkdirAll(filepath.Join(dir, "test-skill"), 0o755); err != nil {
        		t.Fatal(err)
        	}
        	if err := os.WriteFile(filepath.Join(dir, "test-skill", "SKILL.md"), nil, 0o644); err != nil {
        		t.Fatal(err)
        	}
        	var present Env
        	present.ProbeBakedSkills(dir)
        	if !present.TestSkillSkillBaked {
        		t.Error("TestSkillSkillBaked = false with test-skill/SKILL.md present")
        	}
        }
      '';
    in
    pkgs.runCommand "baked-skills-add-row-guard"
      {
        nativeBuildInputs = [ pkgs.go ];
        launcherSrc = ../../cmd/launcher;
        # driver-exec's TestMain registers claude from its compiled Connector
        # (issue #6799); there is no flake beside the copied tree to build it.
        SPINDRIFT_CLAUDE_CONNECTOR_WASM = "${
          ((import ../../connectors/claude).lib.connector { core = import ../../core; }).package pkgs
        }/claude.wasm";
        promptsDir = ../../templates/default/prompts;
        vendorModules = launcherGoModules;
        inherit
          probesRaw
          flagsRaw
          envRaw
          fieldsRaw
          gatesRaw
          testFile
          probeTestFile
          probesBegin
          probesEnd
          flagsBegin
          flagsEnd
          envBegin
          envEnd
          fieldsBegin
          fieldsEnd
          gatesBegin
          gatesEnd
          ;
      }
      ''
        ${spliceShellFn}

        # Step 1+2: reconstruct the real committed files with the injected
        # row's generated spans spliced in, inside a real copy of the
        # cmd/launcher module tree, then actually compile it (mirrors
        # nix/checks/go.nix's launcher-go-vet/launcher-go-test vendor
        # pattern: GOPROXY=off against the real vendored deps).
        mkdir -p src/cmd
        cp -r "$launcherSrc" src/cmd/launcher
        cp -r "$promptsDir" ./templates-default-prompts
        mkdir -p src/templates/default
        cp -r ./templates-default-prompts src/templates/default/prompts
        chmod -R +w src
        cp -r "$vendorModules" src/cmd/launcher/vendor

        splice src/cmd/launcher/driver-exec/assembleprompt_cmd.go "$flagsBegin" "$flagsEnd" "$flagsRaw" assembleprompt_cmd.step1.go
        splice assembleprompt_cmd.step1.go "$envBegin" "$envEnd" "$envRaw" src/cmd/launcher/driver-exec/assembleprompt_cmd.go

        splice src/cmd/launcher/internal/promptassembly/env.go "$fieldsBegin" "$fieldsEnd" "$fieldsRaw" env.step1.go
        mv env.step1.go src/cmd/launcher/internal/promptassembly/env.go

        splice src/cmd/launcher/internal/promptassembly/skillprobe.go "$probesBegin" "$probesEnd" "$probesRaw" skillprobe.step1.go
        mv skillprobe.step1.go src/cmd/launcher/internal/promptassembly/skillprobe.go

        splice src/cmd/launcher/internal/promptassembly/gates.go "$gatesBegin" "$gatesEnd" "$gatesRaw" gates.step1.go
        mv gates.step1.go src/cmd/launcher/internal/promptassembly/gates.go

        gofmt -w \
          src/cmd/launcher/driver-exec/assembleprompt_cmd.go \
          src/cmd/launcher/internal/promptassembly/env.go \
          src/cmd/launcher/internal/promptassembly/gates.go \
          src/cmd/launcher/internal/promptassembly/skillprobe.go

        cp "$testFile" src/cmd/launcher/driver-exec/bakedskillsaddrowguard_test.go
        cp "$probeTestFile" src/cmd/launcher/internal/promptassembly/bakedskillsprobeaddrowguard_test.go

        ${goCheckEnv}
        cd src/cmd/launcher
        go vet ./...
        go build ./...

        # Step 3: actually run the compiled reconstruction -- proves the
        # spliced-in flag/field/gate names carry a real value through
        # promptassembly.Assemble's fragment-inclusion chain, not just that
        # they type-check.
        go test ./driver-exec/... -run TestBakedSkillsAddRowGuard -v

        # The Go probes span is the runtime behavior: a spliced test-skill row
        # must read as present/absent from a real directory (probeTestFile).
        go test ./internal/promptassembly/... -run TestBakedSkillsProbeAddRowGuard -v
        cd - > /dev/null

        touch $out
      '';

  # Regression guard for the marker-presence bug (issue #2532): without
  # it, a future edit could drop the eval-time missing-marker check again,
  # exactly how the bug shipped undetected the first time, and no check would
  # complain.
  baked-skills-marker-guard =
    let
      inherit (pkgs.lib) assertMsg replaceStrings;
      inherit (probesRow) beginMarker endMarker generated;

      probesSrc = builtins.readFile ../../cmd/launcher/internal/promptassembly/skillprobe.go;
      fieldsFile = ../../cmd/launcher/internal/promptassembly/env.go;
      fieldsSrc = builtins.readFile fieldsFile;
      probesSynthetic = pkgs.writeText "baked-skills-marker-guard-probes.go" (
        replaceStrings [ beginMarker ] [ "" ] probesSrc
      );
      fieldsSynthetic = pkgs.writeText "baked-skills-marker-guard-env.go" (
        replaceStrings [ fieldsRow.beginMarker ] [ "" ] fieldsSrc
      );

      markedBlock =
        docSrc:
        documentedFactChecker.assertMarkedBlockOk {
          inherit (probesRow)
            blockName
            sourceDesc
            beginMarker
            endMarker
            docPath
            generated
            ;
          inherit docSrc;
        };

      splicedSpan =
        file:
        documentedFactChecker.assertSplicedSpanOk {
          name = "baked-skills-marker-guard-fields-gen";
          inherit file;
          inherit (fieldsRow)
            blockName
            sourceDesc
            beginMarker
            endMarker
            generated
            ;
          gofmt = true;
        };

      # Without an accepting case a guard that rejected everything would pass.
      accepts = [
        {
          name = "the real probes source";
          run = markedBlock probesSrc;
        }
        {
          name = "the real fields source";
          run = splicedSpan fieldsFile;
        }
      ];

      rejects = [
        # The guard must agree with the awk splice, which matches whole lines
        # only: a re-indented or repeated marker is rejected here, not left to
        # fall through silently at build time.
        {
          name = "a re-indented BEGIN marker";
          run = markedBlock (replaceStrings [ beginMarker ] [ ("\t" + beginMarker) ] probesSrc);
        }
        {
          name = "a repeated BEGIN marker";
          run = markedBlock (replaceStrings [ beginMarker ] [ (beginMarker + beginMarker) ] probesSrc);
        }
        {
          name = "a repeated END marker";
          run = markedBlock (beginMarker + generated + endMarker + "\n" + endMarker + "\n");
        }
        {
          name = "an END marker before BEGIN";
          run = markedBlock (endMarker + "\n" + beginMarker + generated);
        }
        {
          name = "a probes file missing its BEGIN marker";
          run = markedBlock (builtins.readFile probesSynthetic);
        }
        {
          name = "a fields file missing its BEGIN marker";
          run = splicedSpan fieldsSynthetic;
        }
      ];

      wrongRejected = builtins.filter (c: !(builtins.tryEval c.run).success) accepts;
      wrongAccepted = builtins.filter (c: (builtins.tryEval c.run).success) rejects;
      names = cases: pkgs.lib.concatMapStringsSep "\n  " (c: c.name) cases;
    in
    assert assertMsg (
      wrongRejected == [ ]
    ) "baked-skills-marker-guard: valid input wrongly rejected:\n  ${names wrongRejected}";
    assert assertMsg (wrongAccepted == [ ])
      "baked-skills-marker-guard: expected rejection, but these evaluated successfully:\n  ${names wrongAccepted}";
    pkgs.runCommand "baked-skills-marker-guard" { } "touch $out";

  # Regression guard (issue #2949): rowByName used to call bare
  # builtins.head, so an unmatched name threw Nix's "list is empty" with no
  # indication of which row it was looking for.
  baked-skills-row-by-name-guard =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (rowByName "no-such-row");
    in
    assert assertMsg (!result.success)
      "baked-skills-row-by-name-guard: expected rowByName to throw for an unknown row name, but it evaluated successfully";
    pkgs.runCommand "baked-skills-row-by-name-guard" { } "touch $out";
}
