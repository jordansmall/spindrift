# Baked-skill end-to-end regression guards (issue #2532); "regen is clean"
# (nix/checks/regen-clean.nix) guards each lib/documented-facts.nix span. This
# file keeps the one a per-row string-diff cannot express, a synthetic seventh
# row driven through every renderer, plus rowByName's own guard.
{
  pkgs,
  launcherGoModules,
  goCheckEnv,
  ...
}:
let
  renderers = import ../../lib/renderers.nix;
  bakedSkills = import ../../lib/baked-skills.nix;
  # nix/checks/schema-drift.nix imports this same marker-splice
  # implementation (issue #2949).
  inherit (import ../../lib/documented-fact-splice.nix) spliceShellFn;

  # The add-row guard sources its marker literals from these rows
  # (issue #2949) instead of keeping a separate copy.
  documentedFacts = import ../../lib/documented-facts.nix { inherit (pkgs) lib; };
  # driver-exec's TestMain registers each connectorHosted Driver from its
  # compiled Connector (issue #6799); there is no flake beside the copied tree
  # to build it.
  hostedConnectorEnv = import ./helpers/hosted-connector-env.nix { inherit pkgs; };
  # The documentedFacts registry keys on path and markers, not name, so this
  # lookup is the only place a duplicate name would surface.
  rowByNameIn =
    rows: name:
    let
      matches = builtins.filter (r: r.name == name) rows;
    in
    if matches == [ ] then
      throw "nix/checks/baked-skills.nix: no documentedFacts row named \"${name}\" (lib/documented-facts.nix row name may have been renamed)"
    else if builtins.length matches > 1 then
      throw "nix/checks/baked-skills.nix: ${toString (builtins.length matches)} documentedFacts rows are named \"${name}\" (lib/documented-facts.nix row names must be unique)"
    else
      builtins.head matches;
  rowByName = rowByNameIn documentedFacts;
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
        	"spindrift.dev/launcher/internal/testutil/repopath"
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
        	row := promptassembly.FragmentRow{Gate: "TEST_SKILL_BAKED", Fragment: "caveman-directive.md", Var: "CAVEMAN_STEP"}
        	registryPath := testutil.WriteRegistry(t, []promptassembly.FragmentRow{row})

        	// distinctiveSentinel is the injected row's fragment's full trimmed
        	// text, read from the file so a reword cannot break this check. It
        	// relies on that text never otherwise appearing in the covered-cell prompt.
        	directiveRaw, err := os.ReadFile(filepath.Join(repopath.PromptsDir(), "fragments", row.Fragment))
        	if err != nil {
        		t.Fatalf("read caveman directive fragment: %v", err)
        	}
        	distinctiveSentinel := strings.TrimSpace(string(directiveRaw))
        	if distinctiveSentinel == "" {
        		t.Fatalf("caveman directive fragment is empty; the false-branch check would be vacuous")
        	}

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
        ${hostedConnectorEnv}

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

  # Regression guard (issue #2949): rowByName used to call bare
  # builtins.head, so an unmatched name threw Nix's "list is empty" with no
  # indication of which row it was looking for. A duplicate name must throw
  # too rather than silently resolving to the first row.
  baked-skills-row-by-name-guard =
    let
      inherit (pkgs.lib) assertMsg;
      result = builtins.tryEval (rowByName "no-such-row");
      duplicate = builtins.tryEval (
        rowByNameIn [
          { name = "dup"; }
          { name = "dup"; }
        ] "dup"
      );
    in
    assert assertMsg (!result.success)
      "baked-skills-row-by-name-guard: expected rowByName to throw for an unknown row name, but it evaluated successfully";
    assert assertMsg (!duplicate.success)
      "baked-skills-row-by-name-guard: expected rowByName to throw when two rows share a name, but it evaluated successfully";
    pkgs.runCommand "baked-skills-row-by-name-guard" { } "touch $out";
}
