# One Check row per file of spindrift's own Nix checks (ADR 0077), keyed by the
# file's path under nix/checks/ without .nix. The checkset's imports derive from
# this table, as do the inbox, darwin and docs-lane sets: the optional reason
# fields `imageOnly`, `linuxOnly`, `docsLane` and `docsGuardExempt` place a row
# in them. `attrs` is a ceiling: lowering it needs nothing, raising it is the
# one-line diff a reviewer sees. `extraArgs` names the arguments a module takes
# beyond the shared bundle.
{
  adr-numbers = {
    guards = "ADR files keep a unique, well-formed four-digit number prefix.";
    dependsOn = "CI";
    attrs = 4;
    docsLane = "Reads docs/adr/ to check the four-digit ADR number prefixes.";
  };
  agent-workflow-smoke = {
    guards = "Both control-plane workflow sets reach the image build through the shared agent-setup composite and claim the issue first.";
    dependsOn = "CI";
    attrs = 6;
  };
  awake-window = {
    guards = "The awake-window parser in Nix accepts and rejects the same windows as the launcher's Go parser.";
    dependsOn = "Consumer";
    attrs = 1;
  };
  backend-name-guard = {
    guards = "Core code never compares a backend-name literal, so behaviour varies only through a row's facts.";
    dependsOn = "CI";
    attrs = 1;
    docsLane = "Reads no docs, but scans core .go and .nix files as text; a comment-only edit can add a trailing-comment comparison it flags.";
  };
  baked-skills = {
    guards = "A synthetic baked-skill row renders through every renderer, and a row lookup by name fails loudly on a missing or duplicate name.";
    dependsOn = "Box";
    attrs = 2;
  };
  baked-toolchain = {
    guards = "The built image ships the toolchain facts the Box depends on, which only the image or its harness can settle.";
    dependsOn = "Box";
    attrs = 6;
    imageOnly = "Asserts the Box's own baked toolchain (agentEnv tools and skills, and the unfree claude-code binary, issue #2011), so re-running it inside that Box is redundant and heavy (issue #581).";
  };
  bare-bang-guard = {
    guards = "No check script uses a bare negated shell command that errexit would silently ignore.";
    dependsOn = "CI";
    attrs = 1;
    docsLane = "Reads no docs, but scans every *.nix under nix/checks/, which a comment-only edit (issue #5158) can reach.";
  };
  bats = {
    guards = "The bats suite runs in shards on Linux, one check per shard.";
    dependsOn = "CI";
    attrs = 3;
    linuxOnly = "The bats-shard-N checks run off the Linux-only batsHarness.";
  };
  bats-shard-partition = {
    guards = "The bats shards cover the bats test files exactly, with none dropped or run twice.";
    dependsOn = "CI";
    attrs = 1;
  };
  box-access-default = {
    guards = "Forge and issue access is read-only only, and a Consumer's explicit read-only reaches the run input document.";
    dependsOn = "Consumer";
    attrs = 3;
  };
  box-recipes = {
    guards = "A Harness's boxRecipes keys and derivation paths match the non-empty *_DRV keys of the Launcher input, and a darwin system evaluates the same recipes as its Linux twin.";
    dependsOn = "Box";
    attrs = 5;
  };
  builtins-compat = {
    guards = "The shared pure-builtins primitives behave identically, since the prompt and renderer libraries all build on them.";
    dependsOn = "CI";
    attrs = 22;
  };
  changelog = {
    guards = "The release-please config declares every changelog section that VERSIONING.md documents.";
    dependsOn = "CI";
    attrs = 1;
    docsLane = "Reads CHANGELOG.md, VERSIONING.md and .release-please-config.json to check the changelog-sections map against the documented headings.";
  };
  check-hygiene-fragment-parity = {
    guards = "The check-hygiene fallback fragment stays byte-identical to the vendored skill it mirrors.";
    dependsOn = "Box";
    attrs = 1;
  };
  chore-catalog = {
    guards = "The built-in butler Chore catalog is well-formed and agrees with the Chore prompt files.";
    dependsOn = "Consumer";
    attrs = 14;
  };
  ci-scripts-from-base = {
    guards = "CI's required-check jobs run the PR base's copy of the CI scripts, so a PR cannot rewrite its own verdict.";
    dependsOn = "CI";
    attrs = 1;
  };
  code-review-fragment-parity = {
    guards = "The code-review fallback fragment stays in step with the upstream code-review skill.";
    dependsOn = "Box";
    attrs = 4;
  };
  commit-fragment-parity = {
    guards = "The commit fallback fragment stays in step with the upstream commit skill.";
    dependsOn = "Box";
    attrs = 9;
  };
  connector-backend-rows = {
    guards = "A network Connector's backend row reaches the harness and launcher input, with its Route table validated at evaluation.";
    dependsOn = "Consumer";
    attrs = 25;
  };
  connector-checks-any-name = {
    guards = "Connector conformance checks run for a Driver Connector of any name, the Driver Connector scaffold starts green, and the forge scaffold's starter test passes.";
    dependsOn = "Consumer";
    attrs = 9;
  };
  connector-checks-generic = {
    guards = "Tracker and forge conformance runs for a Connector of any name, not only those named after a core backend row.";
    dependsOn = "Consumer";
    attrs = 1;
  };
  connector-checks-parity = {
    guards = "Every Connector subflake exposes its conformance suite as a check, so none ships without one.";
    dependsOn = "Consumer";
    attrs = 1;
  };
  connector-data = {
    guards = "A Connector registers as plain data that core alone turns into its connector row.";
    dependsOn = "Consumer";
    attrs = 7;
  };
  connector-driver-rows = {
    guards = "A Connector's Driver row reaches the harness and the Box's driver preamble, held to the registry's shape rules and failing closed.";
    dependsOn = "Consumer";
    attrs = 10;
  };
  connector-driver-rows-linux = {
    guards = "The Linux-only Driver row checks that read the Box's rendered Driver rows file hold for Connector rows.";
    dependsOn = "Consumer";
    attrs = 8;
    linuxOnly = "Reads the Box's Driver rows file, which mkHarness renders with the Linux twin's pkgs, so its Connector wasm is an aarch64-linux build that a darwin eval cannot realise.";
  };
  connector-escape-guard = {
    guards = "A Connector's Nix never reaches outside its own directory, so first-party and third-party Connectors reach core alike.";
    dependsOn = "Consumer";
    attrs = 1;
    docsLane = "Reads no docs, but scans every Connector's *.nix as text, which a comment-only edit can reach.";
  };
  connector-ownership = {
    guards = "Every Connector subflake is its own release package and has its own CODEOWNERS entry.";
    dependsOn = "CI";
    attrs = 2;
    docsLane = "Reads .release-please-manifest.json, which is on the docs allowlist.";
  };
  connector-record-run-recipes = {
    guards = "Each consecutive-clean-runs recipe in the reference docs runs as written over fixture logs.";
    dependsOn = "Consumer";
    attrs = 1;
    linuxOnly = "Pins an en_US.UTF-8 sort through pkgs.glibcLocales, which is null off Linux, so interpolating it throws during darwin eval.";
    docsLane = "Extracts the \"consecutive clean runs\" recipes from docs/reference.md and runs them over fixture logs.";
  };
  connector-registration = {
    guards = "Core refuses a second registration of a Connector name, however the registration is expressed.";
    dependsOn = "Consumer";
    attrs = 6;
    extraArgs = [
      "rootFlakeModule"
      "githubConnectorData"
      "forgejoConnectorData"
    ];
  };
  connector-scaffold = {
    guards = "Each Connector scaffold template keeps the file layout and shape of a first-party Connector of its kind.";
    dependsOn = "Consumer";
    attrs = 5;
    docsLane = "Reads no docs, but scans the scaffold's text for \"example\" and compares jira's main.go, which a comment-only edit can reach.";
  };
  connectors = {
    guards = "Connector rows register through the connectors option and fold their own knobs into the env schema like a core row.";
    dependsOn = "Consumer";
    attrs = 19;
  };
  consumer-stanzas = {
    guards = "The consumer stanza composer joins each backend row's stanza with its Connector's knobs and names the offending row on error.";
    dependsOn = "Consumer";
    attrs = 1;
  };
  context-entry-shape = {
    guards = "CONTEXT.md entries stay short and cite no issue number.";
    dependsOn = "CI";
    attrs = 7;
    docsLane = "Reads CONTEXT.md to check each entry stays short and cites no issue number.";
  };
  core-entry = {
    guards = "The root flake takes its module from the core entry point, and the core lock tracks the root lock.";
    dependsOn = "Consumer";
    attrs = 6;
    extraArgs = [
      "rootFlakeModule"
      "githubConnectorData"
      "forgejoConnectorData"
    ];
  };
  dashboard-js = {
    guards = "The Dashboard's client-side logic passes its tests under Node's built-in runner.";
    dependsOn = "Consumer";
    attrs = 1;
  };
  default = {
    guards = "The checkset's own lane, coverage, and system-independence guards hold, so no check silently drops out of CI.";
    dependsOn = "CI";
    attrs = 6;
  };
  dispatch-labels = {
    guards = "The label literals hand-maintained in the agent workflows agree with the label registry in both directions.";
    dependsOn = "CI";
    attrs = 3;
  };
  docs-edit-isolation = {
    guards = "A docs-only edit rebuilds only the checks that read that doc.";
    dependsOn = "CI";
    attrs = 1;
    extraArgs = [
      "checksAt"
      "baselineChecks"
    ];
    docsGuardExempt = "It names docs paths only to filter them out of a perturbed copy and never reads them; its verdict is docs-independent unless a pinned file vanishes, and its own assert names the fix.";
  };
  docs-edit-isolation-families = {
    guards = "Every check family docs-edit-isolation pins still matches at least one check, so a stale family prefix fails in PR CI instead of on main.";
    dependsOn = "CI";
    attrs = 1;
    linuxOnly = "The bats-shard-N family it pins exists only off the Linux-only batsHarness.";
    extraArgs = [ "baselineChecks" ];
  };
  doctor-report-routing = {
    guards = "Every line the doctor report prints goes through the Reporter, never a raw write call.";
    dependsOn = "Consumer";
    attrs = 2;
  };
  dogfood-pi-roster = {
    guards = "The dogfood pi Driver's self-hosted roster runs every role on the intended model and provider.";
    dependsOn = "CI";
    attrs = 3;
  };
  driver-map = {
    guards = "The multi-Driver flake surface resolves a Driver per role, matches the single-Driver default, and fails on bad maps.";
    dependsOn = "Consumer";
    attrs = 12;
    docsLane = "Reads MIGRATING.md to check its legacy-settings-to-Driver-map table against the resolver.";
  };
  drivers = {
    guards = "The Driver registry's generic shape and argv-shape rules hold for every entry, and each Driver's own checks are unioned in.";
    dependsOn = "Box";
    attrs = 33;
    extraArgs = [ "checkedByRow" ];
  };
  "drivers/claude" = {
    guards = "The claude Driver row and its credential-deny hook render what the Box depends on.";
    dependsOn = "Box";
    attrs = 16;
  };
  "drivers/opencode" = {
    guards = "The opencode Driver row, and the pinned binary run against its baked config, behave as the Box depends on.";
    dependsOn = "Box";
    attrs = 26;
  };
  "drivers/pi" = {
    guards = "The pi Driver row and the pi Harness's roster bakes render what the Box depends on.";
    dependsOn = "Box";
    attrs = 19;
  };
  equivalence = {
    guards = "mkHarness output and the flake module shim agree byte for byte, and the schema-derived settings options hold.";
    dependsOn = "Consumer";
    attrs = 68;
  };
  eval-probe = {
    guards = "The eval probe keeps forcing every attribute it names, so a rename cannot break it silently.";
    dependsOn = "CI";
    attrs = 1;
  };
  event-stream-parity = {
    guards = "The daemon event-stream table in the reference docs matches the events and fields the Go code emits.";
    dependsOn = "Consumer";
    attrs = 18;
    docsLane = "Reads docs/reference.md's daemon event-stream table to compare it with the Go emit sites.";
  };
  forge-cli-closure = {
    guards = "The agent environment is the same whichever backend is selected, and no backend's agent files reach a forge CLI or token.";
    dependsOn = "Box";
    attrs = 1;
  };
  forge-cli-closure-linux = {
    guards = "The Linux-only closure scan finds no forge CLI or token in any backend's rendered agent files.";
    dependsOn = "Box";
    attrs = 1;
    linuxOnly = "Closure-scans each backend's agentFiles, which mkHarness renders with the Linux twin's pkgs, so a darwin build demands a Linux builder.";
  };
  fragment-pairs = {
    guards = "The fragment pair registry is well-formed and maps each fallback fragment to its upstream skill.";
    dependsOn = "Box";
    attrs = 7;
  };
  fragment-paths = {
    guards = "The shipped per-backend fragment files are declared independent of disk, so a deleted one fails instead of shrinking the set.";
    dependsOn = "Box";
    attrs = 6;
    extraArgs = [
      "rootFlakeModule"
      "githubConnectorData"
      "forgejoConnectorData"
    ];
  };
  gate-vocabulary = {
    guards = "A fragment row naming a gate outside the Gate vocabulary fails evaluation instead of rendering nothing.";
    dependsOn = "Box";
    attrs = 5;
  };
  go = {
    guards = "The launcher, its Driver adapters, and the SDK pass go test, vet, and fmt.";
    dependsOn = "CI";
    attrs = 45;
    docsLane = "Copies docs/ and README.md beside cmd/launcher so the Go tests resolve their relative doc paths.";
  };
  go-vendor-errors = {
    guards = "A failed module download in the narrowed vendor derivation fails the build instead of exiting zero.";
    dependsOn = "CI";
    attrs = 1;
  };
  guard-runner-twin-parity = {
    guards = "The code the opencode guard plugin and the pi hook bridge repeat verbatim stays identical.";
    dependsOn = "Box";
    attrs = 2;
  };
  harness-linux = {
    guards = "The Linux-only agent-closure and bwrap packages the harness assembles hold their expected contents.";
    dependsOn = "Box";
    attrs = 7;
    linuxOnly = "lib/mkHarness.nix only exposes packages.agent-closure when isLinux and nix/fixtures.nix instantiates bwrapHarness at the current system, so on darwin the bwrap harness packages lack it and the asserts throw during eval; the same gate hides agent-closure-pi and agent-closure-opencode-local, and a bwrap harness's image attr exists only when isLinux.";
  };
  host-nixpkgs = {
    guards = "hostNixpkgs moves the launcher, Daemon and Connector host onto its own nixpkgs without Consumer overlays, and null changes nothing.";
    dependsOn = "Consumer";
    attrs = 2;
  };
  image = {
    guards = "The built OCI image holds the layers, contents, and settings the Box depends on.";
    dependsOn = "Box";
    attrs = 39;
  };
  image-compression = {
    guards = "Shipped images stay gzip-compressed and check-only fixtures skip the compression.";
    dependsOn = "Box";
    attrs = 1;
  };
  in-box-forge-cli-allowlist = {
    guards = "No shipped prompt or skill template tells the credential-less Box agent to use a forge CLI beyond a shrink-only allowlist.";
    dependsOn = "Box";
    attrs = 1;
    docsLane = "Reads docs/in-box-forge-cli.md to check the allowlist of templates that instruct the agent to use a forge CLI.";
  };
  issue-route = {
    guards = "The issue route and Tracker scope reach the run input document and fail evaluation when inconsistent.";
    dependsOn = "Consumer";
    attrs = 8;
  };
  jira-status-mapping = {
    guards = "The Jira status mapping parser in Nix accepts and rejects the same mappings as the Go parser.";
    dependsOn = "Consumer";
    attrs = 5;
  };
  merge-guard-paths = {
    guards = "The merge-guard path default and the dogfood's by-hand merge globs stay as pinned.";
    dependsOn = "Consumer";
    attrs = 4;
  };
  mk-check-rows-rejects = {
    guards = "The Check row validator fails on each malformed table it must reject and accepts a well-formed one.";
    dependsOn = "CI";
    attrs = 2;
  };
  mk-fragment-parity-rejects = {
    guards = "The fragment parity helper rejects each malformed input and keeps its comparator and needle semantics.";
    dependsOn = "CI";
    attrs = 1;
  };
  network-mode = {
    guards = "The network mode knob accepts a valid choice and throws when combined with a raw per-runtime network knob.";
    dependsOn = "Consumer";
    attrs = 7;
  };
  nix-cache-key = {
    guards = "The agent setup's restore-only Nix cache key matches the key CI saves, so agent runs do not silently build cold.";
    dependsOn = "CI";
    attrs = 2;
  };
  nix-checks-lore-parity = {
    guards = "The in-repo nix-checks skill and the Nix edits section of CLAUDE.md state the same shared clauses.";
    dependsOn = "Box";
    attrs = 19;
    docsLane = "Reads CLAUDE.md's \"Nix edits\" section to compare its vocabulary with the nix-checks skill.";
  };
  nix-store-writable = {
    guards = "A writable Nix store without the in-box Nix fails evaluation on every runner.";
    dependsOn = "Consumer";
    attrs = 3;
  };
  opencode-formatter-lsp-pin = {
    guards = "A Target repo's opencode config cannot enable formatters or language servers that would run with the Box's credentials.";
    dependsOn = "Box";
    attrs = 1;
  };
  opencode-guards = {
    guards = "The opencode guard plugin runs the baked hooks and refuses credential access, environ reads, and backgrounding.";
    dependsOn = "Box";
    attrs = 1;
  };
  opencode-self-hosted-provider = {
    guards = "A Target repo's opencode config cannot replace an operator Provider, and a self-hosted OpenAI-compatible Provider runs on opencode's bundled SDK with no registry reachable.";
    dependsOn = "Box";
    attrs = 2;
  };
  pr-review-feedback = {
    guards = "PR_REVIEW_FEEDBACK fails evaluation on a Code Forge row that is not prReviewCapable and evaluates on github, on forgejo, or when off; PR_REVIEW_BOT_FEEDBACK fails without PR_REVIEW_FEEDBACK or on a row that is not prReviewBotCapable, and evaluates on github or when off.";
    dependsOn = "Consumer";
    attrs = 2;
  };
  preambles = {
    guards = "The generated preambles render the expected content, beyond the byte-identity equivalence checks.";
    dependsOn = "Box";
    attrs = 20;
  };
  prompt-assembly-golden-coverage = {
    guards = "Every shipped fragment is rendered by some prompt-assembly golden cell or sits on an explicit allowlist.";
    dependsOn = "Box";
    attrs = 1;
  };
  prompt-contract = {
    guards = "The prompt contract registry matches the on-disk sources and holds its cross-row invariants.";
    dependsOn = "Box";
    attrs = 36;
  };
  prompt-contract-parity = {
    guards = "The prompt contract's parity fixtures hold the gate and marker semantics on the Nix side alone.";
    dependsOn = "Box";
    attrs = 3;
  };
  prompt-inject = {
    guards = "Prompt variable injection behaves as pinned at evaluation time.";
    dependsOn = "Box";
    attrs = 8;
  };
  promptassembly = {
    guards = "No fragment or variable identifier from the registry is hardcoded in the Go prompt assembler.";
    dependsOn = "Box";
    attrs = 1;
  };
  promptassembly-linux = {
    guards = "The Linux-only golden regeneration app exists, so prompt-assembly goldens can always be refreshed.";
    dependsOn = "CI";
    attrs = 1;
    linuxOnly = "flake.nix only exposes apps.regen-goldens under isLinux, because it pulls in fixtures.seamFixtures, rendered off the Linux-only batsHarness, so on darwin the app is absent and the check's own existence assert would throw.";
  };
  prompts = {
    guards = "The configured prompt renders correctly, and the outcome contract is injected exactly once.";
    dependsOn = "Box";
    attrs = 58;
    docsLane = "Reads docs/reference.md to check that its \"Claude Code output caps\" section quotes the derived caps.";
  };
  quickstart-golden = {
    guards = "Each quickstart golden scaffold evaluates against the in-repo flake module.";
    dependsOn = "Consumer";
    attrs = 14;
  };
  regen-clean = {
    guards = "Every row of the regen artifact table renders to exactly the committed file, so a stale generated artifact fails naming its path.";
    dependsOn = "Consumer";
    attrs = 1;
    docsLane = "Reads every row's target through the regen artifact table, docs/reference.md, docs/flake-options.md and MIGRATING.md among them, to compare their generated blocks.";
  };
  release-body = {
    guards = "The release-PR body helper drops no bumped component when run through release-please's own parser, pinned to the version the workflow's action bundles.";
    dependsOn = "CI";
    attrs = 2;
  };
  removed-surfaces = {
    guards = "Every row of each removed-surface table is its own case, so a Consumer setting a removed knob, choice or fragment variable fails evaluation with the row's message.";
    dependsOn = "Consumer";
    attrs = 3;
  };
  research-verdicts = {
    guards = "The research verdict registry renders as expected in the harness prompts, and parses in agreement with Go's ParseResearchVerdicts through the shared case file.";
    dependsOn = "Box";
    attrs = 8;
  };
  roster = {
    guards = "Roster normalization validates names, rejects duplicates, and injects the default prompt file.";
    dependsOn = "Consumer";
    attrs = 74;
    docsLane = "Reads docs/reference.md's \"Subagent roster\" shape and docs/adr/0049 to check the roster entry keys and role capability profiles.";
  };
  row-knobs = {
    guards = "Registry rows contribute their own knobs to the env schema, and a knob collision names both sources.";
    dependsOn = "Consumer";
    attrs = 1;
  };
  runner-names-guard = {
    guards = "No Nix file outside the runner registry quotes a runner family or runtime name, so adding a runner is a one-row change.";
    dependsOn = "CI";
    attrs = 1;
    docsLane = "Reads no docs, but scans every *.nix in the repo (trailing comments included), which a comment-only edit can reach.";
  };
  runner-unhonoured = {
    guards = "Each runner row declares the settings it ignores, derived from the other rows' knobs rather than hand-copied, and every declared name is real.";
    dependsOn = "Consumer";
    attrs = 4;
  };
  runners-unique-runtime = {
    guards = "No two runner rows claim the same runtime name.";
    dependsOn = "CI";
    attrs = 1;
  };
  schema-drift = {
    guards = "The schema sources, renderer output shapes and registry rows stay well-formed, with reject cases proving each guard fires.";
    dependsOn = "Consumer";
    attrs = 58;
    docsLane = "Reads docs/reference.md to check its Advanced tuning table against the launcherIgnores axis and its default column against the schema defaults (issue #7953).";
  };
  scout-rationale-parity = {
    guards = "Every site that points at the canonical scoutProvisioned rationale still has that rationale to point at.";
    dependsOn = "CI";
    attrs = 9;
  };
  scout-rationale-parity-rejects = {
    guards = "The scout rationale pointer matcher rejects each malformed pointer and accepts each real one.";
    dependsOn = "CI";
    attrs = 1;
  };
  seam-fixtures = {
    guards = "The fixture names the Nix derivation lays down agree with the names the Go resolver expects.";
    dependsOn = "CI";
    attrs = 2;
  };
  seam-fixtures-store-paths = {
    guards = "Every store path in the seam fixtures lies in the fixtures' own closure or is the zero-hash sentinel.";
    dependsOn = "CI";
    attrs = 1;
  };
  seam-fixtures-store-paths-linux = {
    guards = "The Linux-only rendered seam fixtures reference only store paths in their own closure.";
    dependsOn = "CI";
    attrs = 1;
    linuxOnly = "Scans fixtures.seamFixtures, which is rendered off the Linux-only batsHarness, so a darwin eval would demand a Linux builder.";
  };
  seccomp = {
    guards = "The seccomp filter is a well-formed raw program that bwrap can load, since a bad one fails only at launch.";
    dependsOn = "Box";
    attrs = 3;
    linuxOnly = "lib/seccomp.nix builds against pkgs.libseccomp, whose meta.platforms is Linux-only, so evaluating it on darwin throws \"Refusing to evaluate package 'libseccomp'\" before the check derivation runs.";
  };
  security-source-catalog = {
    guards = "The built-in Security source catalog is well-formed: slug names and classes, no repeats, a non-empty class list, never-promote and default allow-list classes drawn from the class list (the default never naming a never-promote class), and a prompt file for every source and none stray.";
    dependsOn = "Consumer";
    attrs = 10;
  };
  shellcheck = {
    guards = "The repo's bash scripts pass shellcheck.";
    dependsOn = "CI";
    attrs = 1;
  };
  skills = {
    guards = "A baked skill's name is validated as one safe path component before it reaches the bake scripts.";
    dependsOn = "Box";
    attrs = 2;
  };
  tdd-fragment-parity = {
    guards = "The tdd fallback fragment stays in step with the upstream tdd skill.";
    dependsOn = "Box";
    attrs = 4;
  };
  testdata-budget = {
    guards = "Tracked testdata bytes stay within the committed budget.";
    dependsOn = "CI";
    attrs = 1;
    docsLane = "Reads no docs, but sums every testdata file's bytes, which a comment-only edit to a testdata .go or .nix file can grow.";
  };
  unknown-names = {
    guards = "A mistyped agent name or field in byName fails evaluation whether or not an explicit roster is set, as does a mistyped key in a backend row or in defaults.";
    dependsOn = "Consumer";
    attrs = 6;
  };
  versioning-prompt-template-carve-out = {
    guards = "VERSIONING.md's prompt-template carve-out and the MIGRATING.md override-directory entry stay in agreement.";
    dependsOn = "Consumer";
    attrs = 1;
    docsLane = "Reads VERSIONING.md and MIGRATING.md to keep the prompt-template carve-out and its migration entry in step.";
  };
  wazero-pin-guard = {
    guards = "The wazero Connector sandbox is pinned to one plain release version, with no replace or exclude.";
    dependsOn = "Consumer";
    attrs = 1;
  };
}
