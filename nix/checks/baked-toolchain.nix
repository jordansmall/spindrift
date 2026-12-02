# Facts about the Box's baked toolchain, which only the built image (or the
# harness that renders it) can settle. Image-only (default.nix's
# imageOnlyCheckNames): `checks-inbox` skips them. The claude-code grep lives
# here, not in drivers/claude.nix, because it asserts what the Box ships, not
# the claude Driver's Nix surface.
{
  pkgs,
  fixtures,
  nixpkgs,
  system,
  ...
}:
let
  inherit (fixtures) harness;
  inherit (pkgs.lib) assertMsg escapeShellArg;
  driverRegistry = import ../../lib/drivers/default.nix { inherit (pkgs) lib; };
  entry = driverRegistry.entries.claude;
in
{
  # nil is baked into the dogfood toolchain for fast, store-free Nix structural
  # checks as uid 1000, where nix flake check is unavailable.
  nil-baked-in-dogfood =
    let
      inherit (pkgs.lib) assertMsg any hasInfix;
      names = map (p: p.name or "") harness.internals.agentEnv.paths;
      hasNil = any (n: hasInfix "nil-" n || n == "nil") names;
    in
    assert assertMsg hasNil "expected nil to be baked into the dogfood toolchain";
    pkgs.runCommand "nil-baked-in-dogfood" { } "touch $out";

  # nix-eval-jobs is baked into the dogfood toolchain for `nix run .#gate`
  # (issue #5862), which evaluates and builds the inbox checks in one pipeline.
  nix-eval-jobs-baked-in-dogfood =
    let
      inherit (pkgs.lib) assertMsg any hasInfix;
      names = map (p: p.name or "") harness.internals.agentEnv.paths;
      hasNixEvalJobs = any (n: hasInfix "nix-eval-jobs-" n || n == "nix-eval-jobs") names;
    in
    assert assertMsg hasNixEvalJobs "expected nix-eval-jobs to be baked into the dogfood toolchain";
    pkgs.runCommand "nix-eval-jobs-baked-in-dogfood" { } "touch $out";

  # bats and shellcheck are baked into the dogfood toolchain so an agent editing
  # shell files can lint and test them in-box (issue #471).
  bats-baked-in-dogfood =
    let
      inherit (pkgs.lib) assertMsg any hasInfix;
      names = map (p: p.name or "") harness.internals.agentEnv.paths;
      hasBats = any (n: hasInfix "bats-" n) names;
    in
    assert assertMsg hasBats "expected bats to be baked into the dogfood toolchain";
    pkgs.runCommand "bats-baked-in-dogfood" { } "touch $out";

  shellcheck-baked-in-dogfood =
    let
      inherit (pkgs.lib) assertMsg any hasInfix;
      names = map (p: p.name or "") harness.internals.agentEnv.paths;
      hasShellcheck = any (n: hasInfix "shellcheck-" n) names;
    in
    assert assertMsg hasShellcheck "expected shellcheck to be baked into the dogfood toolchain";
    pkgs.runCommand "shellcheck-baked-in-dogfood" { } "touch $out";

  # The dogfood skills (nix/dogfood-skills.nix) are baked in as <name>/SKILL.md
  # directories, the layout Claude Code discovers: a flat <name>.md is ignored.
  # Fails if the dogfood config stops baking any of them or reverts to the flat
  # layout (issue #486).
  caveman-baked-in-dogfood = pkgs.runCommand "caveman-baked-in-dogfood" { } ''
    test -s ${harness.internals.skillsDir}/caveman/SKILL.md
    test -s ${harness.internals.skillsDir}/tdd/SKILL.md
    test -s ${harness.internals.skillsDir}/to-tickets/SKILL.md
    test -s ${harness.internals.skillsDir}/commit/SKILL.md
    test -s ${harness.internals.skillsDir}/code-review/SKILL.md
    test -s ${harness.internals.skillsDir}/nix-checks/SKILL.md
    touch $out
  '';

  # A claude-code bump could rename or drop
  # CLAUDE_CODE_DISABLE_BACKGROUND_TASKS silently, and no public doc names
  # the var, so this greps the pinned binary itself. In 2.1.204 it gates
  # `.omit({run_in_background:!0})` on the Bash, Agent/Task, and PowerShell
  # schemas. Drift fails here instead of leaving envCommon's export inert.
  drivers-claude-cli-knows-disable-background-tasks-env =
    let
      # claude-code carries an unfree license, so the plain `pkgs` above
      # refuses to evaluate it. This is the only check here that needs the
      # real package rather than its registry data, so it builds its own
      # allowUnfree pkgs the way lib/mkHarness.nix does for the image bake.
      unfreePkgs = import nixpkgs {
        inherit system;
        config.allowUnfree = true;
      };
      claudePackage = entry.package unfreePkgs;
      # Named explicitly rather than derived from envCommon's keys: envCommon
      # may grow a second entry, and attrNames' alphabetical head would then
      # silently pin the wrong var.
      envVarName = "CLAUDE_CODE_DISABLE_BACKGROUND_TASKS";
    in
    assert assertMsg (
      (entry.envCommon or { }) ? ${envVarName}
    ) "envVarName must name a key entry.envCommon actually sets, got: ${envVarName}";
    pkgs.runCommand "drivers-claude-cli-knows-disable-background-tasks-env"
      { nativeBuildInputs = [ pkgs.gnugrep ]; }
      ''
        # Grepped over the whole package output, not just bin/, since the
        # string's exact location inside claude-code's packaging is an
        # upstream implementation detail this check shouldn't assume.
        if grep -aqr ${escapeShellArg envVarName} ${claudePackage}; then
          touch $out
        else
          echo "pinned claude-code no longer references ${envVarName} -- lib/drivers/claude.nix's envCommon relies on it to omit run_in_background from the Bash/Agent/Task/PowerShell tool schemas (issue #2011); re-verify against the new build and update the Driver" >&2
          exit 1
        fi
      '';
}
