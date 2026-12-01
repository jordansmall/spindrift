# mkHarness takes the locked nixpkgs input rather than a pre-built `pkgs` so it
# can map a darwin `system` to its Linux twin and re-instantiate for the OCI
# image, keeping the agent's toolchain and the Consumer's dev shell on one pin
# (ADR 0002). The image is target-agnostic: REPO_SLUG, auth, and commit
# identity stay runtime env, never Nix options (ADR 0001).
{
  nixpkgs,
  system,
  overlays ? [ ],
  config ? { },
  # The Consumer's own tools, baked into the image. A function of the (Linux)
  # pkgs so it stays correct on a darwin host.
  packages ? (_pkgs: [ ]),
  # Shell snippet box runs after cloning, to warm toolchain caches
  # (for example, fetching pinned deps). Baked into the image.
  prefetch ? "",
  # Baked into the image at /agent/prompts (see agentFiles), so changing it
  # requires an image rebuild. SPINDRIFT_PROMPT_DIR mounts an override
  # directory at runtime for zero-rebuild iteration; the mount itself lives in
  # cmd/launcher/internal/runner.
  prompt ? builtins.readFile ../templates/default/prompts/issue-prompt.md,
  scoutPrompt ? builtins.readFile ../templates/default/prompts/scout-prompt.md,
  reviewPrompt ? builtins.readFile ../templates/default/prompts/review-prompt.md,
  # One axis (Standards or Spec) of the /code-review skill's two-axis fan-out
  # spawns as this roster entry (issue #3447).
  reviewAxisPrompt ? builtins.readFile ../templates/default/prompts/review-axis-prompt.md,
  # Provisioned only when filerModel is non-empty (see agentsJsonTemplate).
  filerPrompt ? builtins.readFile ../templates/default/prompts/filer-prompt.md,
  # Provisioned by default (issue #2054: workerModel defaults to
  # claude-sonnet-5); empty only when workerModel is set to "".
  workerPrompt ? builtins.readFile ../templates/default/prompts/worker-prompt.md,
  # The N-agent roster (issue #264, lib/roster.nix), rendered by the selected
  # Driver into --agents JSON (claude) or on-disk agents/*.md (opencode).
  # `null` resolves to `rosterLib.defaultRoster` built from the four
  # deprecated model knobs, so a Consumer that has never heard of `roster`
  # keeps its old roster. An explicit `roster` ignores the legacy knobs.
  roster ? null,
  # Name-keyed model/effort shorthand (issue #2560), forwarded into
  # `rosterLib.defaultRoster`'s `byName` param. Takes effect only when
  # `roster` is null; an explicit `roster` always wins.
  byName ? { },
  conflictResolvePrompt ? builtins.readFile ../templates/default/prompts/conflict-resolve-prompt.md,
  # Used instead of `prompt` on a fix box (FIX_PASS>0): the branch is already
  # checked out, so this prompt skips scout/implement-from-scratch and goes
  # straight to check/fix/commit/push/watch-CI.
  fixPrompt ? builtins.readFile ../templates/default/prompts/fix-prompt.md,
  # Used instead of `prompt` when DISPATCH_KIND=research (ADR 0022,
  # issue #640): the researcher posts a verdict comment instead of
  # implementing the issue, so this prompt replaces the whole issue-prompt.md
  # flow rather than sharing its COMMS/CHECK blocks.
  researchPrompt ? builtins.readFile ../templates/default/prompts/research-prompt.md,
  # Used instead of `researchPrompt` in the self-contained research sub-mode
  # (ADR 0022, issue #2202): no repo and no clone, so this prompt skips the
  # EXPLORE step rather than sharing research-prompt.md's repo-exploration
  # prose.
  researchSelfContainedPrompt ? builtins.readFile ../templates/default/prompts/research-self-contained-prompt.md,
  # Used instead of `prompt` when DISPATCH_KIND=butler (ADR 0056, issue
  # #3875): a read-only sweep of one Ledger Chore, never an issue, so like
  # researchPrompt it replaces the whole issue-prompt.md flow. No contract is
  # injected: its OUTCOME section is self-contained in the template.
  butlerPrompt ? builtins.readFile ../templates/default/prompts/butler-prompt.md,
  # The butler's own in-Box reviewer prompt (ADR 0056, issue #3880): a butler
  # candidate's finding lives only in the delegation message, never a branch
  # diff, so its `reviewer` subagent renders from this file instead of
  # reviewPrompt above.
  butlerReviewPrompt ? builtins.readFile ../templates/default/prompts/butler-review-prompt.md,
  # The named-Chore prompt directory ${CHORE_PROMPT} resolves into (ADR
  # 0056): copied whole into the image, like fragmentsDir below, so a new
  # Chore needs no mkHarness plumbing, only a new file under it. Must stay
  # a plain path, not a derivation: choreCatalog below readDirs it, which
  # a derivation would turn into import-from-derivation.
  choresDir ? ../templates/default/prompts/chores,
  # The conditional fragment registry (issue #622): rows of (gate, fragment,
  # var) that box renders into the prompt from fragmentsRegistryJson. A new
  # row needs no entrypoint edit, but its gate must be in gateVocabulary.
  fragments ? import ./fragments.nix,
  # The Gate vocabulary (lib/gate-vocabulary.nix, issue #6589): the closed set
  # of names a fragment row's `gate` may use. Not Consumer-tunable; overridable
  # only so a check can add a synthetic gate.
  gateVocabulary ? import ./gate-vocabulary.nix,
  # The directory the fragment registry's files live under, copied whole into
  # the image. Not Consumer-tunable; overridable here only so
  # nix/checks/prompts.nix (issue #2250) can point the
  # research-verdict-relay.md lookup at a broken fixture directory
  # without touching the real templates tree.
  fragmentsDir ? ../templates/default/prompts/fragments,
  # The dispatch kind rows (lib/dispatch-kinds), whose `prompts` axis lists
  # every kind prompt the image bakes (issue #5671). Not Consumer-tunable;
  # overridable here only so nix/checks/prompts.nix can add a stub row.
  dispatchKinds ? import ./dispatch-kinds,
  # Where a row prompt no Consumer parameter binds is read from; overridable
  # only so the same check can point a stub row at a fixture file.
  kindPromptsDir ? ../templates/default/prompts,
  # Skill files baked into the image at /agent/skills. Each element is a
  # path/derivation (copied under its basename) or a { name; src; } entry
  # (issue #597) re-realized with the image's Linux pkgs, since a host
  # derivation would tag the image's drvPath with the host system. box copies
  # SPINDRIFT_SKILLS_DIR (/operator-skills) over the baked set at startup, so an
  # operator skill wins a name clash without erasing the rest.
  skills ? [ ],
  # Non-secret run config baked into the `run` command as its built-in defaults;
  # the knob's flag still wins at runtime, so one build can be re-pointed.
  defaults ? { },
  # Container runtime the launcher commands drive; the accepted values are the
  # runtimes the rows in lib/runners/default.nix list, and the default is the
  # first runtime of the first row.
  runtime ? builtins.head (import ./runners/index.nix { }).runtimes,
  # The flake output attribute the image (OCI) or agent closure (bwrap) is
  # exposed under, and the one the baked freshness probe realizes. A second
  # Harness in one flake needs its own name (ADR 0064, issue #5049).
  imageAttrName ? ((import ./runners/index.nix { }).forRuntime runtime).imageAttrName,
  # The agent CLI Driver (ADR 0009, issues #261/#262): selects one entry from
  # the lib/drivers/ registry, baked into the image (in-box half) and threaded
  # to the Go launcher as DRIVER (host-side half). "claude", "opencode" and "pi".
  driver ? "claude",
  # Driver rows Connectors declare (lib/flakeModule.nix's
  # spindrift.connectors.<name>.driver), keyed by Connector name, in the
  # lib/drivers/ row shape plus `module = pkgs: <wasm file path>`. A row
  # outside the core registry is carried to the host and Box binaries; `driver`
  # may select one.
  driverRows ? { },
  # Backend rows network Connectors declare (lib/flakeModule.nix's
  # spindrift.connectors.<name>.backend), keyed by Connector name, each
  # `{ module = pkgs: <wasm file path>; routes = [ { method; host; path; } ]; }`,
  # plus optional `credentialScheme` ("bearer" or "basic"), `identityEnv`
  # (Basic identity) and `baseEnv` (the site base URL a `{base}` route host
  # resolves from). `credentialEnv = "<env var>"` is a first-party row's only
  # (see `derivedCredentialEnv` in lib/connector-names.nix). They reach the host
  # through the input document's `backends` section (ADR 0073, issue #6805).
  backendRows ? { },
  # Prompt fragment files Connectors contribute (lib/flakeModule.nix's
  # spindrift.connectors.<name>.fragments), each `{ name; dir; shipped; }` in
  # lib/fragment-paths.nix's Connector shape (issue #6857). Their dirs overlay
  # the image's prompts/fragments, and a path one declares is read from it.
  connectorFragments ? [ ],
  # Core Drivers whose Connector row (a `driverRows` entry carrying `module`)
  # runs in shadow mode (ADR 0073, issue #6797): the native Strategy stays
  # authoritative while the Box replays each Pass log through the module and
  # records divergences. Only the Harness's own `driver` bakes its shadow wasm;
  # a connectorHosted Driver has nothing to shadow and is refused. Set from
  # `spindrift.connectors.<name>.shadow`.
  shadowDrivers ? [ ],
  # Core Drivers whose Connector row is primary (ADR 0073, issue #6999): the
  # Connector replaces the native Strategy on the host and in the Box,
  # whichever Driver the Harness selects, with no fallback. A connectorHosted
  # Driver is always Connector-run and is refused here. Set from
  # `spindrift.connectors.<name>.primary`.
  primaryDrivers ? [ ],
  # Set by lib/flakeModule.nix when more than one Driver is declared (ADR 0064,
  # issue #5053): the wrapper then layers harness.<driver>.env over harness.env.
  multiDriver ? false,
  # Fallback Linux builder for a host that cannot realize the Linux image
  # itself. Fully qualified so podman needs no default registry, and pinned by
  # manifest-list digest: this container runs with the consumer tree
  # bind-mounted read-write, so a silently-updated :latest could run someone
  # else's code against it. To bump, see docs/reference.md's "Bumping the pin".
  nixBuilderImage ? (import ./build-constants.nix).nixBuilderImage,
  # Bake a usable nix into the box (binary, a registered store DB, and a
  # single-user sandbox-off nix.conf) so `nix flake check` and `nix develop`
  # run inside the unprivileged throwaway container. Set false for a lean,
  # nix-free image.
  nixInBox ? true,
  # Self-test mode (ADR 0018, issue #469): makes the /nix/store directory (not
  # its root-owned contents) writable by the agent uid, so an in-Box `nix
  # flake check` can build new store paths instead of hitting EACCES. New
  # paths die with the Box. OCI bakes the chown into the image (lib/image.nix);
  # bwrap overlays an ephemeral tmpfs on the host's real store (ADR 0042).
  nixStoreWritable ? false,
  # Extra derivations whose closures are baked into the image and, when
  # nixInBox is on, registered in the store DB, so in-box nix sees them as
  # already present instead of cold-substituting them on every Box. A function
  # of the (Linux) pkgs, like `packages`, so Consumer-supplied derivations
  # stay correct on a darwin host (issue #469).
  extraClosures ? (_pkgs: [ ]),
  # dockerTools.buildLayeredImage compressor for the image tarball. Not
  # Consumer-tunable; overridable only so check-only fixtures (nix/fixtures.nix)
  # can skip the gzip nothing reads: the launcher loads shipped images.
  imageCompressor ? "gz",
  # Short git revision injected into the binary via ldflags for `spindrift --version`.
  # Callers pass self.shortRev or self.rev; defaults to "unknown" for impure builds.
  revision ? "unknown",
}:
let
  # Single source of truth for the vendorHash values and the nix-builder
  # digest otherwise duplicated across build sites (issue #784 / #2523).
  buildConstants = import ./build-constants.nix;
  connectorData = import ./connector-data.nix;

  nixpkgsShared = import ./nixpkgs-shared.nix;

  # OCI images are Linux-only, so the image always builds for the Linux twin.
  linuxSystem = nixpkgsShared.linuxTwin.${system};

  # The single param preambles.runArtifacts takes (issue #2770);
  # lib/preambles.nix explains the bundling.
  systems = {
    host = system;
    linux = linuxSystem;
  };

  mergedConfig = {
    allowUnfree = true;
  }
  // config;

  # `import nixpkgs { ... }` is not memoized, and spindrift's own checkset
  # calls mkHarness ~100 times per `nix flake check`. For the default toolset,
  # consult the shared per-system cache a `withSharedInstances`-wrapped input
  # carries (lib/nixpkgs-shared.nix). A Consumer passing `overlays` or
  # `config` cannot be cached: functions have no stable identity.
  defaultToolset = overlays == [ ] && config == { };
  instantiate =
    forSystem:
    if defaultToolset then
      (nixpkgsShared.sharedInstancesOf nixpkgs).${forSystem}
        or (nixpkgsShared.instantiate nixpkgs forSystem)
    else
      import nixpkgs {
        system = forSystem;
        inherit overlays;
        config = mergedConfig;
      };

  # Image toolset: the Consumer's locked nixpkgs, re-instantiated for Linux.
  pkgs = instantiate linuxSystem;

  # Host toolset: the launcher commands run on the Consumer's own system.
  # Takes the same overlays as the image so the tools pinned into the
  # launchers (gh/git/coreutils) can be overridden consistently.
  hostPkgs = if system == linuxSystem then pkgs else instantiate system;

  # The revision-free Go binaries and their sources (lib/harness-core.nix),
  # evaluated once per system for a wrapped nixpkgs and default toolset.
  core =
    let
      shared = (nixpkgsShared.sharedCoresOf nixpkgs).${system} or null;
    in
    if defaultToolset && shared != null && shared.root == ../cmd/launcher then
      shared
    else
      nixpkgsShared.harnessCore { inherit pkgs hostPkgs; };
  inherit (core)
    spindriftVersion
    backendBundleDirs
    driverExecBin
    boxBin
    orchestratorBin
    daemonBin
    connectorHostLinuxBin
    launcherModuleSrc
    launcherCurrencyFileset
    launcherCurrencyBin
    ;

  inherit (pkgs) lib;

  # Single source of truth for every runtime knob: name mapping, defaults,
  # scope. Generators below derive all per-knob output from this registry, so
  # no per-knob lines appear anywhere else in this file.
  schema = import ./env-schema.nix;

  # Single source of truth for the completion renderers' subcommand candidate
  # lists (issues #1575/#1577) and the man page SUBCOMMANDS section below.
  subcommandRegistry = import ./subcommands.nix;
  subcommands = subcommandRegistry;

  # One row per ISSUE_TRACKER/CODE_FORGE backend, carrying the capability bits
  # readOnlyCapabilityOk and codeForgeRow/issueTrackerRow below read
  # (issues #2521, #2527).
  backends = import ./backends/default.nix;

  # Section taxonomy and man-page renderer, shared with flakeModule.nix and
  # the nix/checks/schema-drift.nix guards so none of them can drift from each
  # other (issue #461).
  renderers = import ./renderers.nix;

  # Nix to bash preamble marshalling shared by the entrypoint and the Go
  # launcher wrappers below (issue #513); nix/checks/preambles.nix pins each
  # renderer's output shape.
  preambles = import ./preambles.nix;

  # Marker-delimited slicing/injection primitives (issue #512);
  # nix/checks/prompt-inject.nix pins each primitive's behavior.
  promptInject = import ./prompt-inject.nix;
  inherit (promptInject) sliceFromMarker injectSection;

  # Single source of truth for each harness-owned shared prompt block's
  # id/marker/source/slice-range/kinds (issues #2245/#2246), driving the
  # marker constants and canonical text below. The research block below is the
  # one exception that still slices its own source: it needs the
  # RESEARCH_VERDICTS-rendered text, not the registry's unrendered default.
  promptContract = import ./prompt-contract.nix;
  # The Consumer's Connector fragments plus the batteries flake's for each
  # fallback Connector's paths it did not declare: a Consumer's own forgejo
  # row may omit some, and the Box would otherwise ship no forgejo fragments
  # for them (issue #6867). Unlike hostedRowOf's `driverRows` fallback, which
  # swaps the whole row by name, this trims per path: each path the Consumer
  # declares wins and the fallback ships the rest. Sorted by name. Only
  # forgejo falls back: core shipped its fragments to every Box, while jira's
  # shipped only where the Consumer registered it.
  fragmentFallbackConnectors = [ "forgejo" ];
  effectiveConnectorFragments =
    let
      # Imported directly: `fragmentPaths` depends on this very binding.
      inherit (import ./fragment-paths.nix)
        declaredBy
        pathOf
        connectorProblemsWith
        unservedProblems
        shipped
        ;
      taken = lib.concatMap (f: declaredBy f.shipped) connectorFragments;
      # A Consumer forking a fallback Connector's fragment, under any name,
      # takes over the paths it declares: drop them from the fallback, from
      # its `dir` too, which connectorProblemsWith requires to match `shipped`.
      withoutTaken =
        f:
        let
          dropped = lib.filter (p: lib.elem p taken) (declaredBy f.shipped);
          kept = lib.filterAttrs (_: dirs: dirs != [ ]) (
            lib.mapAttrs (frag: dirs: lib.filter (d: !lib.elem (pathOf d frag) taken) dirs) f.shipped
          );
        in
        if dropped == [ ] then
          f
        else
          f
          // {
            shipped = kept;
            dir = builtins.path {
              name = "${f.name}-fragments";
              path = f.dir;
              filter = p: _: !lib.elem (lib.removePrefix "${toString f.dir}/" p) dropped;
            };
          };
      # A third-party Connector's own folder serves the axes its backend row
      # declares (issue #7647); a first-party one keeps core's axis folders.
      withAxes =
        f:
        if backendRows ? ${f.name} && !backendFirstParty.${f.name} then
          f // { axes = checkedBackendRows.${f.name}.axes; }
        else
          f;
      isFallback = f: lib.elem f.name fragmentFallbackConnectors;
      fallback = lib.filter (f: f.shipped != { }) (
        map (f: (withoutTaken f) // { name = "${f.name} (batteries fallback)"; }) (
          lib.filter isFallback (import ../nix/connector-fragments.nix)
        )
      );
      contributions = lib.sort (a: b: a.name < b.name) (map withAxes connectorFragments ++ fallback);
      # The one gate every consumer of the contributions (scans, the image's
      # fragments install) passes through, so a Consumer's bad Connector
      # fragments fail here rather than at a Box's first prompt read.
      # A third-party row contributing no fragments is held to the same rule.
      # A row on a first-party backend's name is skipped: checkBackendRow
      # refuses it by name, and its fragments would only mask that refusal.
      unregistered = lib.filter (
        n:
        !backendFirstParty.${n}
        && !batteriesBackendRows ? ${n}
        && !lib.any (f: f.name == n) connectorFragments
      ) (lib.attrNames backendRows);
      problems =
        connectorProblemsWith shipped contributions
        ++ lib.concatMap (
          n:
          unservedProblems {
            name = n;
            axes = checkedBackendRows.${n}.axes;
            shipped = { };
          }
        ) unregistered;
    in
    if problems != [ ] then
      throw "mkHarness: a Connector's fragment dir disagrees with the axes its backend row declares or the fragments it ships:\n  ${lib.concatStringsSep "\n  " problems}"
    else
      contributions;
  # folderOf and mayBeAbsent are connector-independent; the rest resolve over
  # the Connectors' contributions.
  fragmentPaths =
    let
      base = import ./fragment-paths.nix;
    in
    base // base.withConnectors effectiveConnectorFragments;
  # Shared per-file scan of the default prompt corpus (issue #5858).
  corpusScan = import ./prompt-corpus-scan.nix;
  # A source left at its default resolves to the shared per-file scan; an
  # override is scanned here. A prompt arg defaults to a readFile string, so
  # "left at default" is string equality. A fragment absent from the default
  # dir falls through to readFile and aborts eval; callers that tolerate
  # absence check pathExists first.
  promptScanOf =
    file: text:
    let
      cached = corpusScan.prompts.${file} or null;
    in
    if cached != null && cached.text == text then cached else corpusScan.scan text;
  fragmentScanOf =
    path:
    let
      scanned = corpusScan.scan (builtins.readFile (fragmentPaths.fileOf fragmentsDir path));
    in
    if fragmentsDir == corpusScan.fragmentsDir then
      corpusScan.fragments.${path} or scanned
    else
      scanned;
  inherit (promptContract) byId;

  fragmentsSourceDir = fragmentsDir;
  choresSourceDir = choresDir;

  # The `<name>.md` stems lib/image.nix bakes under chores/, shared by the
  # CHORE_CATALOG run artifact (issue #3905) and butlerChoresPromptOk below
  # (issue #3991) so both read choresSourceDir once.
  choreStems = lib.pipe (builtins.readDir choresSourceDir) [
    (lib.filterAttrs (name: type: (type == "regular" || type == "symlink") && lib.hasSuffix ".md" name))
    builtins.attrNames
    (map (lib.removeSuffix ".md"))
  ];
  choreCatalog = lib.concatStringsSep " " choreStems;

  # The SPINDRIFT_OUTCOME contract is harness-owned (issue #419): a Consumer
  # `prompt` that drops it ships an agent that never emits the outcome line,
  # so the launcher never learns the PR and the merge silently never happens.
  # Sliced from the default prompt's own heading rather than duplicated into a
  # second file, so the injected block and the prompt cannot drift apart.
  outcomeContractMarker = (byId "outcome").marker;
  outcomeContract = promptContract.canonicalText.outcome;

  injectOutcomeContract = injectSection outcomeContractMarker outcomeContract;

  # COMMS and CHECK/COMMIT are sliced like the outcome contract, so
  # fix-prompt.md receives them byte-identical at bake time rather than
  # hand-copying them from issue-prompt.md (issue #455).
  commsMarker = (byId "comms").marker;
  commsBlock = promptContract.canonicalText.comms;
  checkMarker = (byId "check").marker;
  checkBlock = promptContract.canonicalText.check;

  injectComms = injectSection commsMarker commsBlock;
  injectCheckCommit = injectSection checkMarker checkBlock;

  # COMMS, then CHECK/COMMIT, then the outcome contract, in that order, so a
  # fix prompt missing all three ends up with them in the order
  # issue-prompt.md carries them (issue #455). This mirrors the injection
  # order in cmd/launcher/internal/promptassembly, so the baked and
  # mounted-override cases agree.
  injectFixSharedBlocks =
    promptText: injectOutcomeContract (injectCheckCommit (injectComms promptText));

  # research-prompt.md carries its own harness-owned outcome contract
  # (issue #640) rather than sharing issue-prompt.md's blocks. Sliced from the
  # default research prompt's own "# POST THE VERDICT" heading through EOF, so
  # the injected block and that prompt's own copy cannot drift apart.
  researchPromptSource = builtins.readFile ../templates/default/prompts/research-prompt.md;
  researchOutcomeContractMarker = (byId "research-verdict").marker;
  # Render the verdict contract from the RESEARCH_VERDICTS knob (issue #2201)
  # before slicing the outcome contract and baking the prompt, so the default
  # set and a custom set both reach the baked prompt and the injected contract
  # through the same path (issue #2525). Even the default set is rendered, so
  # no case passes the template through byte for byte.
  researchVerdicts = import ./research-verdicts.nix;
  researchVerdictsKnob = mergedDefaults.researchVerdicts or "";
  researchPromptSourceRendered = researchVerdicts.render researchVerdictsKnob researchPromptSource;
  researchOutcomeContract = sliceFromMarker researchOutcomeContractMarker researchPromptSourceRendered;
  injectResearchOutcomeContract = injectSection researchOutcomeContractMarker researchOutcomeContract;

  # The work row's issue prompt role: keyed below and filtered on by the
  # forbidden-marker scan, so one binding keeps them in step.
  issueRole = "issue";

  # The one place a Consumer prompt parameter meets a dispatch kind row, keyed
  # by kind name then prompt role. A row prompt with no entry here is read
  # from kindPromptsDir instead (issue #5671).
  consumerKindPrompts =
    let
      bind = source: text: { inherit source text; };
    in
    {
      work = {
        ${issueRole} = bind "prompt" prompt;
        fix = bind "fixPrompt" fixPrompt;
      };
      research = {
        base = bind "researchPrompt" researchPrompt;
        selfContainedBase = bind "researchSelfContainedPrompt" researchSelfContainedPrompt;
      };
      butler = {
        base = bind "butlerPrompt" butlerPrompt;
        reviewer = bind "butlerReviewPrompt" butlerReviewPrompt;
      };
    };

  # What a row's Contract axis does to a prompt before it is baked: the
  # verdict set renders into research prompts (issue #2201), then each
  # harness-owned block is injected. A prompt the contract names nothing for
  # is baked verbatim.
  renderByContract.ContractVerdict = researchVerdicts.render researchVerdictsKnob;
  injectByContract = {
    ContractLanding = {
      ${issueRole} = injectOutcomeContract;
      fix = injectFixSharedBlocks;
    };
    ContractVerdict = {
      base = injectResearchOutcomeContract;
      selfContainedBase = injectResearchOutcomeContract;
    };
  };

  # A key in consumerKindPrompts, injectByContract or renderByContract that no
  # row declares would be skipped silently by the lookups below (a Consumer
  # override dropped, an injection omitted), so a rename or typo fails eval.
  kindPromptKeyStrays =
    let
      rowPrompts = lib.concatMap (
        row:
        map (role: {
          inherit (row) name contract;
          inherit role;
        }) (lib.attrNames (row.prompts or { }))
      ) dispatchKinds;
      declared = pred: lib.any pred rowPrompts;
      pathsOf =
        attrs:
        lib.concatMap (outer: map (inner: { inherit outer inner; }) (lib.attrNames attrs.${outer})) (
          lib.attrNames attrs
        );
    in
    map (p: "consumerKindPrompts.${p.outer}.${p.inner}") (
      lib.filter (p: !declared (r: r.name == p.outer && r.role == p.inner)) (pathsOf consumerKindPrompts)
    )
    ++ map (p: "injectByContract.${p.outer}.${p.inner}") (
      lib.filter (p: !declared (r: r.contract == p.outer && r.role == p.inner)) (pathsOf injectByContract)
    )
    ++ map (c: "renderByContract.${c}") (
      lib.filter (c: !declared (r: r.contract == c)) (lib.attrNames renderByContract)
    );

  # Forces kindPromptKeyStrays, the way forbiddenMarkerCheckOk forces its
  # violations; asserted ahead of the returned attrset.
  kindPromptKeysOk =
    if kindPromptKeyStrays == [ ] then
      true
    else
      throw "mkHarness: kind prompt binding names no dispatch kind row prompt (renamed or misspelled row, role or contract?): ${lib.concatStringsSep ", " kindPromptKeyStrays}";

  # Every prompt every dispatch kind row declares: `raw` is the Consumer text
  # (or the template), `text` has the Contract's rendering applied, `baked` is
  # what lands in /agent/prompts.
  kindPrompts = lib.concatMap (
    row:
    lib.mapAttrsToList (
      role: file:
      let
        bound =
          consumerKindPrompts.${row.name}.${role} or {
            source = file;
            text = builtins.readFile (kindPromptsDir + "/${file}");
          };
        text = (renderByContract.${row.contract} or lib.id) bound.text;
      in
      {
        kind = row.name;
        inherit (row) contract;
        inherit role file text;
        inherit (bound) source;
        raw = bound.text;
        baked = (injectByContract.${row.contract}.${role} or lib.id) text;
      }
    ) (row.prompts or { })
  ) dispatchKinds;

  # driverEntry is the selected Driver's in-box half (ADR 0009): invocation
  # binary and flags, agent-config rendering, skill wiring, and outcome
  # extraction, baked into the image below.
  driverRegistry = import ./drivers/default.nix { inherit lib; };

  # The Box loads a Driver Connector in-process only when its wire row carries
  # the first-party mark, so the mark follows the wasm, not a row claim: rowOf
  # renders it iff the row's module is the one the batteries flake itself
  # builds under that name. Overriding `module` or renaming a batteries row
  # yields no mark, and no row may set the attribute.
  batteriesConnectors = map (dir: (import dir).lib.connector { core = import ../core; }) (
    import ../nix/connector-dirs.nix
  );
  batteriesRows = lib.listToAttrs (
    lib.concatMap (
      c:
      let
        row = connectorData.driverRowOf lib c;
      in
      lib.optional (row != null) (lib.nameValuePair row.name row)
    ) batteriesConnectors
  );
  wasmOf = p: r: builtins.unsafeDiscardStringContext (r.module p);
  sameWasmAs =
    p: rows: name: r:
    rows ? ${name} && wasmOf p r == wasmOf p rows.${name};
  isBatteriesBuild = p: r: sameWasmAs p batteriesRows r.name r;

  # The same derived mark for backend rows: a row is first-party when its
  # module is the batteries Connector of that name, never by its name alone.
  batteriesBackendRows = lib.listToAttrs (
    lib.concatMap (
      c:
      let
        rows = connectorData.rowsOf lib c;
      in
      lib.concatMap (
        n: lib.optional ((rows.${n}.backend or null) != null) (lib.nameValuePair n rows.${n}.backend)
      ) (lib.attrNames rows)
    ) batteriesConnectors
  );
  backendFirstParty = lib.mapAttrs (
    name: r: builtins.isFunction (r.module or null) && sameWasmAs pkgs batteriesBackendRows name r
  ) backendRows;

  # Driver rows a Connector declares (ADR 0073), checked as the core entries
  # are. The Go fallback reads the generated Descriptors and the generated
  # credential lists cover core rows only, so a row that would make either
  # disagree with the Nix side fails here instead of in a live Box.
  checkConnectorRow =
    name: row:
    let
      shaped = driverRegistry.assertRow name row;
      core = driverRegistry.entries.${name} or null;
      # From `shaped`, so a row missing `credentials` fails with assertRow's
      # shape message rather than a raw missing-attribute error.
      credentialEnvNames =
        lib.concatMap (rule: rule.env) shaped.credentials ++ map (f: f.env) (shaped.envFiles or [ ]);
      foreign = lib.filter (e: !(lib.elem e driverRegistry.credentialEnv)) credentialEnvNames;
    in
    if row.name != name then
      throw "mkHarness: driverRows.${name} has name '${row.name}'; the two must match"
    else if row ? firstParty then
      throw "mkHarness: driverRows.${name} sets `firstParty`; mkHarness derives the mark itself from the batteries flake's own Connector wasm, so no row may set it"
    else if core != null then
      if driverRegistry.descriptorFacts row == driverRegistry.descriptorFacts core then
        shaped
      else
        throw "mkHarness: driverRows.${name} names a core Driver but its descriptor facts differ from lib/drivers/${name}.nix; the Go registry would disagree with Nix"
    else if !(row ? module) then
      throw "mkHarness: driverRows.${name} is outside the core registry and must carry a `module` (its Connector wasm)"
    else if foreign != [ ] then
      throw "mkHarness: driverRows.${name} names credential env(s) outside the core registry's generated set: ${lib.concatStringsSep ", " foreign}; the Box scrub list and runner off-argv set are generated from core rows only"
    else
      shaped;
  checkedRows = lib.mapAttrs checkConnectorRow driverRows;
  # Forced whole, so every row is checked whichever Driver the Harness selects.
  connectorEntries = builtins.deepSeq checkedRows checkedRows;
  # A shadow replays through the row's module and compares against the native
  # Strategy of the same name, so it needs both a native Driver and a module.
  checkShadow =
    name:
    if lib.elem name driverRegistry.connectorHosted then
      throw "mkHarness: shadowDrivers names '${name}', whose host half is its Connector: there is no native Strategy to compare against"
    else if !(connectorEntries ? ${name}) then
      throw "mkHarness: shadowDrivers names '${name}' but driverRows has no such Connector row"
    else if !(driverRegistry.entries ? ${name}) then
      throw "mkHarness: shadowDrivers names '${name}', which is outside the core registry and has no native Strategy to compare against"
    else if !(connectorEntries.${name} ? module) then
      throw "mkHarness: shadowDrivers names '${name}' but its Connector row carries no `module`"
    else
      name;
  checkedShadows = map checkShadow shadowDrivers;
  # Forced whole, like checkedRows, whichever Driver the Harness selects.
  shadowNames = builtins.deepSeq checkedShadows checkedShadows;
  shadowActive = lib.elem driver shadowNames;
  # A primary row replaces the native Strategy of the same name, so it needs a
  # native Driver and a module, and is never also shadowed.
  checkPrimary =
    name:
    if lib.elem name driverRegistry.connectorHosted then
      throw "mkHarness: primaryDrivers names '${name}', whose host half is its Connector: there is no native Strategy to replace, its Connector is always the Driver"
    else if !(connectorEntries ? ${name}) then
      throw "mkHarness: primaryDrivers names '${name}' but driverRows has no such Connector row"
    else if !(driverRegistry.entries ? ${name}) then
      throw "mkHarness: primaryDrivers names '${name}', which is outside the core registry and has no native Strategy to replace"
    else if !(connectorEntries.${name} ? module) then
      throw "mkHarness: primaryDrivers names '${name}' but its Connector row carries no `module`"
    else if lib.elem name shadowNames then
      throw "mkHarness: '${name}' is in both shadowDrivers and primaryDrivers"
    else
      name;
  checkedPrimaries = map checkPrimary primaryDrivers;
  primaryNames = builtins.deepSeq checkedPrimaries checkedPrimaries;
  driverEntries = driverRegistry.entries // connectorEntries;
  outsideRows = removeAttrs connectorEntries (lib.attrNames driverRegistry.entries);
  # The rows the launcher input document and the Box's rows file carry: the
  # Descriptor facts plus the wasm path, built with `p` (the host's pkgs for
  # the document, the Box's for the image). The document carries outside,
  # connectorHosted and primary rows only, since the host never runs a shadow;
  # a host that cannot evaluate a module fails eval here rather than reading
  # Pass logs with no Driver.
  rowOf =
    p: r:
    driverRegistry.descriptorFacts r
    // {
      module = r.module p;
    }
    // lib.optionalAttrs (isBatteriesBuild p r) { firstParty = true; };
  moduleEvaluates = p: r: (builtins.tryEval (builtins.deepSeq (toString (r.module p)) true)).success;
  primaryRowOf =
    p: name:
    if moduleEvaluates p connectorEntries.${name} then
      rowOf p connectorEntries.${name} // { primary = true; }
    else
      throw "mkHarness: driverRows.${name} is primary, so its Connector module must evaluate for ${p.stdenv.hostPlatform.system}, and it does not";
  # A connectorHosted Driver has no native Strategy, so its Connector row is
  # always rendered, whichever Driver the Harness selects: the Consumer's own
  # `driverRows` entry when it sets one, else the batteries flake's. It carries
  # no `primary` mark; the Go side registers it as the only host half.
  hostedRowOf =
    p: name:
    let
      row = connectorEntries.${name} or batteriesRows.${name} or null;
    in
    if row == null || !(row ? module) then
      throw "mkHarness: the ${name} Driver's host half is its Connector, but neither driverRows.${name} nor the batteries flake supplies a row with a `module`"
    else if moduleEvaluates p row then
      rowOf p row
    else
      throw "mkHarness: the ${name} Driver's host half is its Connector, so its module must evaluate for ${p.stdenv.hostPlatform.system}, and it does not";
  docDriverRows =
    p:
    lib.mapAttrsToList (_: rowOf p) outsideRows
    ++ map (hostedRowOf p) driverRegistry.connectorHosted
    ++ map (primaryRowOf p) primaryNames;
  boxDriverRows =
    p:
    docDriverRows p
    ++ lib.optional shadowActive (rowOf p connectorEntries.${driver} // { shadow = true; });
  # A host-side test renders the rows with its own pkgs, so a darwin check
  # never demands the Linux wasm.
  driverRowsFileWith = p: p.writeText "driver-rows.json" (builtins.toJSON (boxDriverRows p));
  driverRowsFile = driverRowsFileWith pkgs;

  # Backend rows (issue #6805): the Go side refuses a built-in name, a row
  # missing its module or credential env, and a bad Route table; refusing them
  # here too fails the build naming the Connector.
  coreBackendNames = map (b: b.name) (lib.filter (b: b.core or false) backends);
  # The Consumer's accepted baseline may be empty (nothing accepted yet) but
  # not malformed: a blanket path in it would accept every route on a host, so
  # a non-empty table passes the same rules as a live one.
  checkAcceptedRoutes =
    name: accepted:
    if !(builtins.isList accepted) then
      throw "mkHarness: backendRows.${name}.acceptedRoutes (the accepted baseline) must be a list"
    else
      let
        ps = (import ./connector-routes.nix).problems name accepted;
      in
      if accepted == [ ] || ps == [ ] then
        accepted
      else
        throw "mkHarness: the accepted baseline (spindrift-connector-routes.json) is invalid:\n${lib.concatStringsSep "\n" ps}";
  isNonEmptyStr = v: builtins.isString v && v != "";
  connectorNames = import ./connector-names.nix;
  coreEnvs = lib.listToAttrs (
    lib.concatMap (
      k: lib.optional ((schema.${k}.env or null) != null) (lib.nameValuePair schema.${k}.env k)
    ) (lib.attrNames schema)
  );
  # The variable a row's credential resolves to, first-party or derived.
  credentialEnvOf =
    name: r:
    if backendFirstParty.${name} && builtins.isString (r.credentialEnv or null) then
      r.credentialEnv
    else
      connectorNames.derivedCredentialEnv name;
  otherBackendEnvs =
    name:
    lib.concatMap (
      other:
      let
        r = backendRows.${other};
      in
      [
        {
          row = other;
          field = "credentialEnv";
          env = credentialEnvOf other r;
        }
      ]
      ++
        lib.concatMap
          (
            field:
            lib.optional (builtins.isString (r.${field} or null)) {
              row = other;
              inherit field;
              env = r.${field};
            }
          )
          [
            "identityEnv"
            "baseEnv"
            "gitRemoteEnv"
          ]
    ) (lib.filter (n: n != name) (lib.attrNames backendRows));
  checkBackendRow =
    name: row:
    let
      scheme = row.credentialScheme or "bearer";
      nameErr = connectorNames.firstPartyNameError {
        inherit name;
        firstParty = backendFirstParty.${name};
        firstPartyNames = lib.attrNames batteriesBackendRows;
      };
      credentialErr = connectorNames.backendCredentialError {
        inherit name row coreEnvs;
        firstParty = backendFirstParty.${name};
        otherEnvs = otherBackendEnvs name;
      };
      factsErr = connectorNames.backendFactsError {
        inherit name row;
        firstParty = backendFirstParty.${name};
      };
    in
    if lib.elem name coreBackendNames then
      throw "mkHarness: backendRows.${name} is a built-in backend and cannot be replaced by a Connector row"
    else if !(builtins.isFunction (row.module or null)) then
      throw "mkHarness: backendRows.${name} must carry `module`, a function of pkgs returning the Connector's wasm path"
    else if nameErr != null then
      throw nameErr
    else if credentialErr != null then
      throw credentialErr
    else if factsErr != null then
      throw factsErr
    else if
      !(lib.elem scheme [
        "bearer"
        "basic"
      ])
    then
      throw "mkHarness: backendRows.${name} `credentialScheme` must be \"bearer\" or \"basic\""
    else if scheme == "basic" && !isNonEmptyStr (row.identityEnv or null) then
      throw "mkHarness: backendRows.${name} with the basic `credentialScheme` must carry a non-empty string `identityEnv`"
    else if scheme == "bearer" && row ? identityEnv then
      throw "mkHarness: backendRows.${name} `identityEnv` applies only to the basic `credentialScheme`"
    else if row ? baseEnv && !isNonEmptyStr row.baseEnv then
      throw "mkHarness: backendRows.${name} `baseEnv` must be a non-empty string"
    else if
      !(row ? baseEnv)
      &&
        lib.any (t: builtins.isList t && lib.any (r: builtins.isAttrs r && (r.host or null) == "{base}") t)
          [
            (row.routes or null)
            (row.acceptedRoutes or null)
          ]
    then
      throw "mkHarness: backendRows.${name} has a route host of {base} but no `baseEnv` naming the site's base URL"
    else if
      row ? credentialKnob && !(builtins.isString row.credentialKnob && row.credentialKnob != "")
    then
      throw "mkHarness: backendRows.${name} `credentialKnob` must be a non-empty string"
    else if row ? gitRemote && row ? gitRemoteEnv then
      throw "mkHarness: backendRows.${name} sets both `gitRemote` and `gitRemoteEnv`; declare one"
    else if row ? gitRemote && !connectorNames.isGitOrigin row.gitRemote then
      throw "mkHarness: backendRows.${name} `gitRemote` must be a bare https origin (`https://host[:port]`, no path)"
    else if row ? gitRemoteEnv && !isNonEmptyStr row.gitRemoteEnv then
      throw "mkHarness: backendRows.${name} `gitRemoteEnv` must be a non-empty string"
    else if
      !(row ? gitRemote || row ? gitRemoteEnv)
      && connectorNames.isCodeForgeRow backends name (row.axes or null)
    then
      throw (connectorNames.codeForgeRowRemoteMissing name)
    else
      row
      // {
        routes = (import ./connector-routes.nix).check name (row.routes or null);
      }
      // lib.optionalAttrs (!backendFirstParty.${name}) {
        credentialEnv = connectorNames.derivedCredentialEnv name;
      }
      // lib.optionalAttrs (row ? acceptedRoutes) {
        acceptedRoutes = checkAcceptedRoutes name row.acceptedRoutes;
      }
      // lib.optionalAttrs (row ? acceptedGrant) {
        acceptedGrant =
          let
            problem = (import ./connector-baseline.nix).grantProblem "mkHarness: backendRows.${name}.acceptedGrant" row.acceptedGrant;
          in
          if problem != null then throw problem else row.acceptedGrant;
      };
  docBackendRows =
    p:
    lib.mapAttrsToList (
      name: r:
      {
        inherit name;
        module = r.module p;
        inherit (r) routes credentialEnv;
      }
      // lib.optionalAttrs (r ? acceptedRoutes) { inherit (r) acceptedRoutes; }
      // lib.optionalAttrs (r ? acceptedGrant) { inherit (r) acceptedGrant; }
      // lib.optionalAttrs (r ? credentialKnob) { inherit (r) credentialKnob; }
      // lib.optionalAttrs (r ? credentialScheme) { inherit (r) credentialScheme; }
      // lib.optionalAttrs (r ? identityEnv) { inherit (r) identityEnv; }
      // lib.optionalAttrs (r ? baseEnv) { inherit (r) baseEnv; }
      // lib.optionalAttrs (r ? gitRemote) { inherit (r) gitRemote; }
      // lib.optionalAttrs (r ? gitRemoteEnv) { inherit (r) gitRemoteEnv; }
      // lib.optionalAttrs (r ? axes) { inherit (r) axes; }
      // lib.optionalAttrs (r ? displayName) { inherit (r) displayName; }
    ) checkedBackendRows;
  checkedBackendRows = lib.mapAttrs checkBackendRow backendRows;
  # A third-party Connector row beyond its accepted baseline must not run
  # (issue #7564). Refusal gates the programs that run Connectors, never the
  # input document: `spindrift connectors accept` reads its rows from it. A
  # first-party row never refuses.
  baselineRefusals = lib.concatMap (
    name:
    let
      message = (import ./connector-baseline.nix).refusal {
        inherit name;
        row = checkedBackendRows.${name};
      };
    in
    lib.optional (!backendFirstParty.${name} && message != null) message
  ) (lib.attrNames checkedBackendRows);
  refuseUnaccepted =
    program:
    if baselineRefusals == [ ] then program else throw (lib.concatStringsSep "\n" baselineRefusals);
  driverEntry =
    driverEntries.${driver}
      or (throw "mkHarness: unknown driver '${driver}'; known drivers: ${lib.concatStringsSep ", " (lib.attrNames driverEntries)}");

  # The OCI image name, scoped to the selected Driver (issue #262); claude keeps
  # the bare `spindrift` name existing tags and bats fixtures use. Threaded
  # through image.nix and preambles so the image, its content-hash tag, and the
  # launcher's re-tag all agree.
  imageName = if driver == "claude" then "spindrift" else "spindrift-${driver}";

  # flakeOption entries are the Consumer-tunable subset.
  flakeOptionEntries = lib.filterAttrs (_: e: e.flakeOption or false) schema;

  # Built-in run defaults from the schema; the Consumer's `defaults` arg
  # overrides them per key, and the knob's flag overrides those at runtime.
  # Non-strict (issue #2506): most flakeOption keys have no model concept and
  # cannot guarantee a `.default`, unlike the roster helper's four model keys.
  schemaDefaults = rosterSchemaDefaults.readSchemaDefaults { strict = false; } flakeOptionEntries;
  issueRoute = import ./issue-route.nix { inherit lib; };
  trackerScope = import ./tracker-scope.nix { inherit lib; };
  unroutedDefaults = schemaDefaults // defaults;
  # The flake option is an attrset and a direct caller may pass either form;
  # every consumer below (preamble, document settings, asserts) reads the one
  # rendered ISSUE_ROUTE string.
  mergedDefaults = unroutedDefaults // {
    issueRoute = issueRoute.render unroutedDefaults.issueRoute;
  };

  # The two registry rows the selected CODE_FORGE and ISSUE_TRACKER values
  # pick out (issue #2527), so the capability bits below do not re-state
  # per-backend facts. Falls back to `{ }` on an unregistered name (every
  # capability bit then reads false) rather than throwing: Go's own validate()
  # already rejects an invalid CODE_FORGE/ISSUE_TRACKER at runtime.
  # A forge no first-party row owns is a registered Connector row declaring the
  # forge axis, and takes core's one fixed descriptor (ADR 0073, issue #7650).
  thirdPartyForgeNames = connectorNames.thirdPartyForgeNames {
    inherit backendRows;
    firstParty = backendFirstParty;
  };
  codeForgeRow = lib.findFirst (r: r.name == mergedDefaults.codeForge) (
    if lib.elem mergedDefaults.codeForge thirdPartyForgeNames then
      connectorNames.thirdPartyForgeRow mergedDefaults.codeForge
    else
      { }
  ) backends;
  # A tracker no first-party row owns is a registered Connector row declaring
  # the tracker axis, and takes core's one fixed descriptor (ADR 0073, issue
  # #7649). A first-party name always finds its first-party row first.
  thirdPartyTrackerNames = connectorNames.thirdPartyTrackerNames {
    inherit backendRows;
    firstParty = backendFirstParty;
  };
  issueTrackerRow = lib.findFirst (r: r.name == mergedDefaults.issueTracker) (
    if lib.elem mergedDefaults.issueTracker thirdPartyTrackerNames then
      connectorNames.thirdPartyTrackerRow mergedDefaults.issueTracker
    else
      { }
  ) backends;

  # Threaded into the Launcher input document's `run` artifacts as
  # HOST_MEDIATED_REMOTE / OUTBOX_RELAY_CAPABLE / IN_BOX_UNREACHABLE_TRACKER /
  # FULLY_LOCAL (issue #2527), so the Go side reads them from the document
  # instead of re-deriving backend facts itself.
  hostMediatedRemote = codeForgeRow.hostMediatedRemote or false;
  outboxRelayCapable = codeForgeRow.outboxRelayCapable or false;
  inBoxUnreachableTracker = issueTrackerRow.inBoxUnreachableTracker or false;
  fullyLocal = hostMediatedRemote && inBoxUnreachableTracker;

  # Threaded into the Launcher input document's `run` artifacts as
  # TRACKER_AXIS_READ / TRACKER_AXIS_WRITE / TRACKER_AXIS_FILER /
  # FORGE_BACKEND (issue #2533). cmd/launcher/internal/backend's
  # TrackerAxisSignals/ForgeBackendSignal read the same
  # lib/backends/default.nix row fields, so neither side switches by hand.
  trackerAxisRead = issueTrackerRow.trackerAxisRead or "GITHUB";
  trackerAxisWrite = issueTrackerRow.trackerAxisWrite or "GITHUB";
  trackerAxisFiler = issueTrackerRow.trackerAxisFiler or "GH";
  forgeBackend = codeForgeRow.forgeBackend or "GH";

  # A value a knob's `removedChoices` row names fails with that row's migration
  # message. It runs ahead of choicesCheckOk, whose generic "valid: ..." error
  # would otherwise name no way forward.
  removedChoiceError = import ./removed-choice-error.nix {
    inherit lib;
  } flakeOptionEntries mergedDefaults;
  removedChoiceCheckOk = if removedChoiceError == null then true else throw removedChoiceError;

  # Eval-time choices guard (issue #2519): flakeModule.nix's `types.enum` only
  # protects Consumers going through the flake module, so this validates the
  # resolved value where both entry paths funnel through.
  choiceViolations = lib.filter (issue: issue != null) (
    lib.mapAttrsToList (
      key: entry:
      let
        value = mergedDefaults.${key} or null;
      in
      # A first-party choice cannot be refused, so skip the call: it runs for
      # every knob of every harness, and each nix-eval-jobs worker must stay
      # under its 12 GiB --max-memory-size (nix/gate.sh, CI's partition step).
      if !(entry ? choices) || lib.elem value entry.choices then
        null
      else
        connectorNames.choiceRefusal {
          inherit
            key
            entry
            value
            backendRows
            ;
          firstParty = backendFirstParty;
        }
    ) flakeOptionEntries
  );
  choicesCheckOk =
    if choiceViolations == [ ] then
      true
    else
      throw "mkHarness: invalid choice value(s) for ${lib.concatStringsSep "; " choiceViolations}";

  # A fragment row's gate must be in the Gate vocabulary (issue #6589): the
  # assembler treats an unknown gate as never true, so a typo would silently
  # drop the fragment. A row omitting `gate` is ungated and legal.
  unknownGateRows = lib.filter (
    r: r ? gate && r.gate != "" && !(builtins.isString r.gate && gateVocabulary.gates ? ${r.gate})
  ) fragments;
  gateVocabularyOk =
    if unknownGateRows == [ ] then
      true
    else
      throw "mkHarness: fragment row(s) name a gate outside the Gate vocabulary (lib/gate-vocabulary.nix): ${
        lib.concatMapStringsSep "; " (
          r: "gate ${builtins.toJSON r.gate} on fragment '${r.fragment or "?"}' (var '${r.var or "?"}')"
        ) unknownGateRows
      }";

  # NETWORK_MODE coherence (issue #2562): network.mode and the raw per-runtime
  # knobs say the same thing with no precedence rule between them, so a
  # Consumer that sets both must pick one. The mode must also be one the
  # runtime's runner row (lib/runners) lists in `networkModes`; why a family
  # omits a mode is documented on its row.
  networkModeCoherenceOk =
    if
      (defaults ? networkMode)
      && ((mergedDefaults.podmanNetwork or "" != "") || (mergedDefaults.bwrapUnshareNet or false))
    then
      throw "mkHarness: network.mode=${mergedDefaults.networkMode} is set together with a raw network knob (network.podman/network.bwrapUnshare) -- there is no precedence rule between them, so the Consumer must pick one"
    else if !(builtins.elem (mergedDefaults.networkMode or "open") runnerRow.networkModes) then
      throw "mkHarness: ${
        runners.unsupportedNetworkModeMessage runnerRow (mergedDefaults.networkMode or "open")
      }"
    else
      true;

  # nixStoreWritable needs nixInBox (issue #6136): the OCI image's nix/store
  # directory (which lib/image.nix chowns) only exists inside the nixInBox
  # block, and bwrap would silently ignore the knob. Checked here rather than
  # in image.nix so it fires on every runner, not just the ones that build it.
  nixStoreWritableCoherenceOk =
    if nixStoreWritable && !nixInBox then
      throw "mkHarness: nixStoreWritable (infra.nix.storeWritable) requires nixInBox (infra.nix.inBox) -- without in-box nix there is no store DB or nix.conf, so a writable /nix/store has no effect; set nixInBox = true or drop nixStoreWritable"
    else
      true;

  defaultsKeyError = import ./defaults-key-error.nix {
    inherit lib;
    validKeys = lib.attrNames flakeOptionEntries;
  } defaults;
  removedFragmentVars = import ./removed-fragment-vars.nix;

  # An explicit `roster` always wins; otherwise it resolves from the four
  # deprecated per-agent model knobs (issue #264, lib/roster.nix).
  rosterLib = import ./roster.nix { inherit lib; };
  skillsLib = import ./skills.nix;
  # The one schema-defaults reader (issue #2506), also used above in
  # non-strict mode. It is a separate file so roster.nix can import it without
  # importing mkHarness.nix; lib/roster-schema-defaults.nix explains why.
  rosterSchemaDefaults = import ./roster-schema-defaults.nix { inherit lib; };
  resolvedRoster = rosterLib.normalizeRoster (
    if roster != null then
      roster
    else
      rosterLib.defaultRoster {
        scoutModel = mergedDefaults.scoutModel or "";
        reviewModel = mergedDefaults.reviewModel or "";
        filerModel = mergedDefaults.filerModel or "";
        workerModel = mergedDefaults.workerModel or "";
        inherit byName;
      }
  );
  # The #392 opt-out: drops any entry whose model is the explicit "" sentinel,
  # after normalizeRoster (which never filters) and before any Driver or
  # downstream consumer of finalRoster sees the roster (issue #2571).
  keptRoster = rosterLib.dropOptedOut resolvedRoster;

  # A Driver with `subagents = false` keeps only the reviewer, whose model and
  # effort the orchestrator's own review pass reads; every subagent role drops,
  # baking SCOUT_PROVISIONED, WORKER_PROVISIONED and FILER_ENABLED false.
  # Dropping before the namespaced-model check keeps those roles' inherited
  # bare claude ids from failing the build.
  provisionedRoster =
    if driverEntry.subagents or true then
      keptRoster
    else
      lib.filter (e: e.name == "reviewer") keptRoster;

  # A provisioned worker makes the coordinator delegate every IMPLEMENT slice
  # to it, so a worker on a model the Provider cannot serve breaks the whole
  # implement phase. Under a Driver with Provider-namespaced model ids, drop a
  # worker that lacks the "/" so neither the bake nor WORKER_PROVISIONED
  # claims it (issue #5331).
  providerNamespacedModelsLib = import ./provider-namespaced-models.nix { inherit lib; };
  bareWorker = e: e.name == "worker" && !(providerNamespacedModelsLib.namespaced e.model);
  rosterWithoutBareWorker =
    if driverEntry.providerNamespacedModels or false then
      lib.filter (e: !bareWorker e) provisionedRoster
    else
      provisionedRoster;

  # Every other model, the default included, must be namespaced too: the
  # inherited claude ids are bare and a Provider-namespaced Driver would reject them at run time,
  # so a bare one fails the build (issue #5355). The worker is exempt above.
  bareModelOffenders =
    if driverEntry.providerNamespacedModels or false then
      providerNamespacedModelsLib.offenders {
        roster = rosterWithoutBareWorker;
        defaultModel = mergedDefaults.model or "";
      }
    else
      [ ];
  bareModelCheckOk =
    if bareModelOffenders == [ ] then
      true
    else
      throw (lib.concatMapStringsSep "\n" providerNamespacedModelsLib.message bareModelOffenders);

  # reviewEffort (issue #2512) is the one legacy knob that overrides an
  # already-resolved roster's reviewer entry whatever the roster's source,
  # unlike the four model knobs above. Applied post-normalize so it reaches
  # the defaultRoster branch and an explicit roster identically.
  effortAppliedRoster =
    let
      reviewEffort = mergedDefaults.reviewEffort or "";
    in
    if reviewEffort == "" then
      rosterWithoutBareWorker
    else
      map (
        e: if e.name == "reviewer" then e // { effort = reviewEffort; } else e
      ) rosterWithoutBareWorker;

  # A Driver whose effort rides on the model validates each role's effort level
  # and folds an existing `:<level>` suffix here, after the opt-out drop and
  # reviewEffort, so the agent files, roleModels and flags all see the result
  # (issues #5483, #5811).
  finalRoster =
    if driverEntry ? effortOnModelLevels then
      (import ./effort-on-model.nix { inherit lib; }).applyEffort {
        roster = effortAppliedRoster;
        levels = driverEntry.effortOnModelLevels;
      }
    else
      effortAppliedRoster;

  # --agents JSON, rendered by the selected Driver (ADR 0009) so a Driver with
  # a different agent-config shape (opencode's agents/*.md) can supply its own
  # renderer without touching mkHarness.
  agentsJsonTemplate = driverEntry.agentsJsonTemplate { roster = finalRoster; };

  # Threaded into the Launcher input document's `run` artifacts as
  # FILER_ENABLED / WORKER_PROVISIONED / SCOUT_PROVISIONED (issues #2533,
  # #3157), so the Go side reads them from the document instead of
  # re-deriving roster membership itself.
  #
  # All three key off finalRoster rather than agentsJsonTemplate's parsed
  # output: opencode's agentsJsonTemplate always returns "" and provisions
  # subagents through driverAgentFiles (rendered by lib/drivers/opencode.nix's
  # agentFilesTemplate), so a check keyed off that JSON would wrongly read
  # false for an opencode box that does carry them (issues #5330, #5331). The
  # bake and the flag therefore cannot disagree under any Driver.
  scoutProvisioned = lib.any (e: e.name == "scout") finalRoster;
  workerProvisioned = lib.any (e: e.name == "worker") finalRoster;
  filerEnabled = lib.any (e: e.name == "filer") finalRoster;

  # Stamped onto every Pass log's dispatch_start (issue #4783). The Launcher
  # overlays the runtime-switchable "main" and reviewer models itself.
  roleModels = builtins.toJSON (
    builtins.listToAttrs (
      map (e: lib.nameValuePair e.name e.model) (lib.filter (e: (e.model or "") != "") finalRoster)
    )
  );
  driverVersion = (driverEntry.package pkgs).version or "";

  # On-disk files rendered by the selected Driver: subagent files and, for
  # opencode, the Bash guard plugin (issue #5346). A Driver with no on-disk
  # agent-config mechanism (claude.nix) returns { } here; its subagents ride
  # agentsJsonTemplate's --agents JSON flag instead.
  driverAgentFiles = driverEntry.agentFilesTemplate { roster = finalRoster; };
  driverConfigFiles = driverEntry.configFiles or { };

  # Name to prompt-file map (issue #264), read at runtime by the per-agent
  # prompt injection in cmd/launcher/internal/promptassembly so a custom
  # agent's prompt resolves the same way as the built-in names. normalizeRoster
  # guarantees every entry carries a promptFile (issue #2152), so there is no
  # fallback to re-derive.
  agentsPromptFilesJson = builtins.toJSON (
    lib.listToAttrs (
      map (e: {
        name = e.name;
        value = e.promptFile;
      }) finalRoster
    )
  );

  # Custom roster entries carrying their own prompt, baked into the image
  # alongside the fixed prompt files. An entry omitting `prompt`, or setting it
  # to null or "", has no inline prompt (issue #264); "" in the copy loop would
  # overwrite a read-only shipped prompt.
  customRosterPromptFiles = lib.filter rosterLib.hasInlinePrompt finalRoster;

  # The Driver's in-box half, rendered by the registry (issue #624) into
  # entrypoint DRIVER_* vars (ADR 0009), shared by the image preamble and the
  # bats harness file (issue #433) so neither can drift. DRIVER_ROWS_FILE is
  # appended here because the rows file is the Harness's, not a Driver fact;
  # its string context pulls the wasm into the image closure. Always present:
  # a connectorHosted Driver's row is always in it.
  driverPreambleWith =
    rowsFile:
    driverRegistry.renderPreamble driverEntry + "DRIVER_ROWS_FILE=${lib.escapeShellArg rowsFile}\n";
  driverPreamble = driverPreambleWith driverRowsFile;

  # The baked /agent/* path literals and their fallback-preserving preamble
  # (issue #2531). lib/image.nix's agentFiles copy destinations read the same
  # binding, so a rename here updates the image and the entrypoint together.
  agentPaths = import ./agent-paths.nix;
  agentPathsPreamble = preambles.renderAgentPathsPreamble agentPaths;

  # The registry as JSON (issue #2354), for box's `--registry` flag.
  fragmentsRegistryJson = builtins.toJSON fragments;

  # lib/prompt-contract.nix's validateMarkers list as JSON (issue #2356), for
  # box's `--validate-markers-registry` flag.
  promptContractRegistryJson = builtins.toJSON promptContract.validateMarkers;

  # lib/prompt-contract.nix's forbiddenMarkers list as JSON (issue #2464), for
  # box's `--forbidden-markers-registry` flag (the read-only guards).
  forbiddenMarkersRegistryJson = builtins.toJSON promptContract.forbiddenMarkers;

  # Build-time reject arm (issue #2250): resolves both validateMarkers
  # "reject" rows against this build's static knowledge. The relay row is
  # checked only when the tracker's tracker-axis folder has no
  # research-verdict-relay.md of its own, so the shared root file is the one
  # rendered; otherwise it resolves per arm, its id is omitted from
  # contentByRowId, and the row resolves to "advise". buildTimeRejectOk below
  # forces the list.
  researchRelayChecksFragment =
    issueTrackerRow ? name
    && !builtins.pathExists (
      fragmentPaths.fileOf fragmentsDir "${
        # A third-party tracker's folder is its name, not its lowercased signal.
        if lib.elem issueTrackerRow.name thirdPartyTrackerNames then
          issueTrackerRow.name
        else
          fragmentPaths.folderOf "tracker" issueTrackerRow
      }/research-verdict-relay.md"
    );
  buildTimeRejectVerdicts = promptContract.buildTimeRejectVerdicts {
    staticGates = {
      reviewPrompt = true;
      readOnlyResearch = true;
    };
    contentByRowId = {
      "reviewer-verdict" = reviewPrompt;
    }
    // lib.optionalAttrs researchRelayChecksFragment {
      "verdict-comment-relay" = builtins.readFile (
        fragmentPaths.fileOf fragmentsDir "research-verdict-relay.md"
      );
    };
  };

  # Ungated fragments whose only forbidden-marker text is a negation. Every Box
  # is read-only, so a row with no gate has no read-only gate name to prove it.
  negationOnlyFragments = [ "open-pr-push-outbox.md" ];

  # The fragment rows the forbidden-marker scan reaches (issue #2510): every
  # row except those whose gate proves the fragment access-mode-aware, so a
  # negation ("do NOT `git push`") in a pair's read-only half is no leak. A
  # HOST_MEDIATED* gate qualifies under either mode (issue #6259): its clone
  # source is read-only. Unconditional: such a marker is a problem for any
  # Consumer, not just this build.
  readOnlyReachableFragmentRows = builtins.filter (
    row:
    !(
      lib.hasInfix "READ_ONLY" row.gate
      || lib.hasInfix "READONLY" row.gate
      || lib.hasInfix "HOST_MEDIATED" row.gate
      || builtins.elem row.fragment negationOnlyFragments
    )
  ) fragments;

  # Every non-exempt fragment's raw content, plus the three shared templates'
  # unsubstituted text, scanned for any forbiddenMarkers "substring" row. See
  # lib/prompt-contract.nix's buildTimeForbiddenMarkerViolations for the design.
  forbiddenMarkerViolations = promptContract.buildTimeForbiddenMarkerViolations {
    fragmentHitsByFile = builtins.listToAttrs (
      builtins.concatMap (
        row:
        map
          (path: {
            name = path;
            value = (fragmentScanOf path).forbidden;
          })
          # An axis row's per-backend files and a deprecated row's files may
          # be absent from an old-layout fragmentsDir (a test fixture); a
          # plain row's absence still aborts eval.
          (
            builtins.filter (
              path:
              !(fragmentPaths.mayBeAbsent row) || builtins.pathExists (fragmentPaths.fileOf fragmentsDir path)
            ) (fragmentPaths.scanPathsOf fragmentsDir row)
          )
      ) readOnlyReachableFragmentRows
    );
    # Just these three: issue #2510 scopes the shared-template half of this
    # rule to the issue, review and filer prompts by name. fix-prompt.md and
    # the research prompts also carry forbiddenMarkers substrings, but
    # bringing them under this scan is out of scope. The issue prompt is
    # whatever file the rows give the `issue` role.
    templateHitsByFile = {
      "review-prompt.md" = (promptScanOf "review-prompt.md" reviewPrompt).forbidden;
      "filer-prompt.md" = (promptScanOf "filer-prompt.md" filerPrompt).forbidden;
    }
    // lib.listToAttrs (
      map (e: lib.nameValuePair e.file (promptScanOf e.file e.raw).forbidden) (
        builtins.filter (e: e.role == issueRole) kindPrompts
      )
    );
  };

  # Forces forbiddenMarkerViolations' evaluation, the way buildTimeRejectOk
  # forces buildTimeRejectVerdicts; asserted ahead of the returned attrset.
  forbiddenMarkerCheckOk =
    if forbiddenMarkerViolations == [ ] then
      true
    else
      throw "mkHarness: structural forbidden-marker check failed -- a forbidden marker (lib/prompt-contract.nix forbiddenMarkers) must live only in a gate-paired fragment (issue #2510):\n${
        lib.concatMapStringsSep "\n" (
          v: "  ${v.file}: contains forbidden marker '${v.marker}' (${v.id})"
        ) forbiddenMarkerViolations
      }";

  # A removed fragment variable still written as a literal ${NAME} in a prompt
  # arg, fragment file or chore file renders as that literal text (issue
  # #4401); a deprecated one only warns (deprecatedFragmentVarWarnings). Scans
  # the prompt args, each lib/fragments.nix row's file present under
  # fragmentsDir and the top-level *.md under choresDir, whatever gates a build
  # turns on. Registry and rationale: lib/removed-fragment-vars.nix.
  removedFragmentVarHits =
    let
      promptArgs = {
        scoutPrompt = promptScanOf "scout-prompt.md" scoutPrompt;
        reviewPrompt = promptScanOf "review-prompt.md" reviewPrompt;
        reviewAxisPrompt = promptScanOf "review-axis-prompt.md" reviewAxisPrompt;
        filerPrompt = promptScanOf "filer-prompt.md" filerPrompt;
        workerPrompt = promptScanOf "worker-prompt.md" workerPrompt;
        conflictResolvePrompt = promptScanOf "conflict-resolve-prompt.md" conflictResolvePrompt;
      }
      // lib.listToAttrs (map (e: lib.nameValuePair e.source (promptScanOf e.file e.raw)) kindPrompts);
      labelled = label: attrs: lib.mapAttrs' (n: v: lib.nameValuePair "${label} ${n}" v) attrs;
      fragmentFiles = builtins.listToAttrs (
        # A fragment missing from a Consumer fragmentsDir renders empty, so
        # skip it rather than abort eval on a file-not-found.
        map
          (path: {
            name = path;
            value = fragmentScanOf path;
          })
          (
            builtins.filter (path: builtins.pathExists (fragmentPaths.fileOf fragmentsDir path)) (
              builtins.concatMap (fragmentPaths.scanPathsOf fragmentsDir) fragments
            )
          )
      );
      choreFiles =
        if choresDir == corpusScan.choresDir then corpusScan.chores else corpusScan.scanDir choresDir;
      sources =
        labelled "prompt arg" promptArgs
        // labelled "fragment file" fragmentFiles
        // labelled "chore file" choreFiles;
    in
    lib.concatMap (
      source:
      map (name: {
        inherit source name;
        inherit (removedFragmentVars.${name}) issue;
        severity = removedFragmentVars.${name}.severity or "removed";
        replacement = removedFragmentVars.${name}.replacement or null;
      }) (lib.attrNames (builtins.intersectAttrs sources.${source}.vars removedFragmentVars))
    ) (lib.attrNames sources);

  removedFragmentVarViolations = builtins.filter (v: v.severity == "removed") removedFragmentVarHits;

  # A deprecated var only warns (through warnAll); the launcher repeats the
  # warning at run time. One line per variable, like the launcher, however many
  # sources name it. Exposed through `internals` so a check can assert on it
  # without capturing stderr.
  deprecatedFragmentVarWarnings =
    let
      hits = builtins.filter (v: v.severity == "deprecated") removedFragmentVarHits;
    in
    lib.optional (hits != [ ])
      "mkHarness: a prompt arg, fragment file or chore file references a deprecated fragment variable, slated for removal (see MIGRATING.md):\n${
        lib.concatMapStringsSep "\n" (
          name:
          let
            named = builtins.filter (v: v.name == name) hits;
            first = builtins.head named;
          in
          "  \${${name}} in ${
              lib.concatMapStringsSep ", " (v: v.source) named
            } (deprecated in issue #${toString first.issue}); use \${${first.replacement}} instead"
        ) (lib.unique (map (v: v.name) hits))
      }";

  removedFragmentVarCheckOk =
    if removedFragmentVarViolations == [ ] then
      true
    else
      throw "mkHarness: a prompt arg, fragment file or chore file references a removed fragment variable, which would render as literal text (see MIGRATING.md):\n${
        lib.concatMapStringsSep "\n" (
          v: "  ${v.source}: \${${v.name}} (removed in issue #${toString v.issue})"
        ) removedFragmentVarViolations
      }";

  # The host-native mirror derivations further down this file (promptDir,
  # driverPreambleFile, runArtifacts, and others) read the same fields off the
  # parameter groups below instead of re-deriving them from the bare locals.
  imagePackageSet = {
    inherit packages extraClosures;
  };
  imageDriver = {
    inherit
      driverEntry
      driverExecBin
      orchestratorBin
      boxBin
      driverPreamble
      driverAgentFiles
      driverConfigFiles
      ;
  };
  imageAgents = {
    inherit
      agentsJsonTemplate
      agentsPromptFilesJson
      customRosterPromptFiles
      ;
    # Validated here so both bake sites (skillsDir below, lib/image.nix) inherit it.
    skills = skillsLib.validateSkills skills;
  };
  imageContracts = {
    inherit
      agentPaths
      agentPathsPreamble
      fragmentsRegistryJson
      promptContractRegistryJson
      forbiddenMarkersRegistryJson
      outcomeContract
      commsBlock
      checkBlock
      researchOutcomeContract
      ;
  };
  imagePrompts = {
    inherit
      scoutPrompt
      reviewPrompt
      reviewAxisPrompt
      filerPrompt
      workerPrompt
      conflictResolvePrompt
      fragmentsSourceDir
      choresSourceDir
      ;
    connectorFragments = effectiveConnectorFragments;
    kindPrompts = map (e: { inherit (e) file baked; }) kindPrompts;
  };
  imageKnobs = {
    inherit
      nixInBox
      nixStoreWritable
      prefetch
      imageName
      imageCompressor
      ;
    entrypointDefaultsPreamble = renderDefaultsPreamble { };
  };

  imageModule = import ./image.nix {
    inherit pkgs lib;
    packageSet = imagePackageSet;
    driver = imageDriver;
    agents = imageAgents;
    contracts = imageContracts;
    prompts = imagePrompts;
    knobs = imageKnobs;
  };
  inherit (imageModule)
    image
    agentEnv
    agentFiles
    passwdFile
    groupFile
    nixConfigFile
    syscallFilter
    ;

  # The Connector sandbox image: connector-host alone, loaded into the runtime
  # the way the Box image is (issue #7014).
  connectorSandboxImageName = import ./connector-sandbox-image-name.nix;
  connectorSandboxImage = import ./connector-sandbox-image.nix {
    inherit pkgs;
    connectorHost = connectorHostLinuxBin;
  };

  # The canonical outcome contract as a host store path, so checks can diff it
  # against what a Consumer prompt lacking the contract gets injected with.
  # That is the proof the two cannot drift apart (issue #419).
  outcomeContractFile = hostPkgs.writeText "outcome-contract.md" imageContracts.outcomeContract;

  # The COMMS and CHECK/COMMIT blocks as host store paths, for the same
  # drift-proof reason (issue #455).
  commsContractFile = hostPkgs.writeText "comms-contract.md" imageContracts.commsBlock;
  checkContractFile = hostPkgs.writeText "check-contract.md" imageContracts.checkBlock;

  # The research dispatch kind's own outcome contract as a host store path,
  # for the same drift-proof reason (issue #640).
  researchOutcomeContractFile = hostPkgs.writeText "research-outcome-contract.md" imageContracts.researchOutcomeContract;

  # The Driver's preamble as a host store-path file, which the bats harness
  # prepends so tests exercise the exact bytes baked into the image (issues
  # #433/#624). Its rows file uses hostPkgs: a darwin host cannot build the
  # image's Linux wasm.
  driverPreambleFile = hostPkgs.writeText "driver-preamble.sh" (
    driverPreambleWith (driverRowsFileWith hostPkgs)
  );

  # The baked /agent/* path literals' fallback preamble as a host store-path
  # file (issue #2531), prepended by the bats harness for the same reason, so
  # tests do not run an entrypoint with no default for these vars at all.
  agentPathsPreambleFile = hostPkgs.writeText "agent-paths-preamble.sh" agentPathsPreamble;

  # The rendered prompt directory as a host store path (native-buildable on
  # darwin, so it needs no Linux builder). The prompt is normally baked into
  # the image via agentFiles; this output exists so tests can assert it is NOT
  # bind-mounted by default, and so SPINDRIFT_PROMPT_DIR can point to it.
  promptDir = hostPkgs.runCommand "prompt-dir" { } ''
    mkdir -p $out
    ${lib.concatMapStrings (
      e: "cp ${hostPkgs.writeText e.file e.baked} $out/${e.file}\n"
    ) imagePrompts.kindPrompts}
    cp ${hostPkgs.writeText "scout-prompt.md" imagePrompts.scoutPrompt} $out/scout-prompt.md
    cp ${hostPkgs.writeText "review-prompt.md" imagePrompts.reviewPrompt} $out/review-prompt.md
    cp ${hostPkgs.writeText "review-axis-prompt.md" imagePrompts.reviewAxisPrompt} $out/review-axis-prompt.md
    cp ${hostPkgs.writeText "filer-prompt.md" imagePrompts.filerPrompt} $out/filer-prompt.md
    cp ${hostPkgs.writeText "worker-prompt.md" imagePrompts.workerPrompt} $out/worker-prompt.md
    ${lib.concatMapStrings (
      e:
      let
        pf = e.promptFile;
      in
      "cp ${hostPkgs.writeText pf e.prompt} $out/${pf}\n"
    ) imageAgents.customRosterPromptFiles}
    cp ${hostPkgs.writeText "conflict-resolve-prompt.md" imagePrompts.conflictResolvePrompt} $out/conflict-resolve-prompt.md
    ${import ./fragments-install.nix {
      inherit lib;
      src = imagePrompts.fragmentsSourceDir;
      inherit (imagePrompts) connectorFragments;
      dest = "$out/fragments";
    }}
    cp -r ${imagePrompts.choresSourceDir} $out/chores
  '';

  # agentFiles' /agent/skills and /home/agent slice, realized with hostPkgs so
  # the Go seam test can read it on a darwin host too (issue #4296).
  homeLayoutDir = imageModule.homeLayoutFor hostPkgs;

  # The baked-skills directory as a host store path, laid out as lib/image.nix
  # bakes it: each skill is a `<name>/SKILL.md` directory, because Claude Code
  # discovers skills only as directories. A { name; src; } content entry
  # (issue #597) is realized with hostPkgs because this is a host-only test
  # artifact, never an input to the Linux image.
  skillsDir = hostPkgs.runCommand "skills-dir" { } (
    if imageAgents.skills == [ ] then
      "mkdir -p $out"
    else
      ''
        mkdir -p $out
        ${lib.concatMapStrings (
          f:
          if builtins.isAttrs f && !(lib.isDerivation f) then
            ''
              mkdir -p $out/${lib.escapeShellArg f.name}
              cp ${hostPkgs.writeText "SKILL.md" f.src} $out/${lib.escapeShellArg f.name}/SKILL.md
            ''
          else
            ''
              cp -r ${f} $out/${if lib.isDerivation f then f.name else builtins.baseNameOf f}
            ''
        ) imageAgents.skills}
      ''
  );

  # Store paths are `/nix/store/<32-char-base32-hash>-<name>`, so characters 11
  # to 42 (0-indexed) are the hash.
  storeHashOf = path: builtins.substring 11 32 path;

  # The image's store path as plain text (context discarded), so the launcher
  # commands embed the exact Linux image path without taking a build-time
  # dependency on it. That lets `build`, `run` and `nix flake check` build
  # natively on darwin; realizing the image stays `nix build .#<imageAttrName>`.
  imagePath = builtins.unsafeDiscardStringContext (toString image);

  # The content-hash image tag: a changed flake produces a new hash, so the
  # old tag is absent and `run` rebuilds.
  imageHash = storeHashOf imagePath;

  # The image's `.drv` path, also context-discarded. `build` realizes it with
  # `nix build "<drv>^*"` before loading, so a fresh machine builds the image
  # instead of failing on an unrealized path. Reading `.drvPath` instantiates
  # the derivation at eval time, so the .drv exists by the time `build` runs;
  # only realizing it needs a Linux builder.
  imageDrv = builtins.unsafeDiscardStringContext image.drvPath;

  # The Connector sandbox image's refs, derived like imagePath/imageHash/imageDrv
  # above so the OCI runner can build, load and tag it the same way.
  connectorSandboxImagePath = builtins.unsafeDiscardStringContext (toString connectorSandboxImage);
  connectorSandboxImageTag = "${connectorSandboxImage.imageName}:${storeHashOf connectorSandboxImagePath}";
  connectorSandboxImageDrv = builtins.unsafeDiscardStringContext connectorSandboxImage.drvPath;

  # bwrap runner store paths, context-discarded for the same reason. Reading
  # `.drvPath` instantiates each derivation at eval time (creating the .drv
  # file) but does not realize the output; `bwrap build` does that.
  agentFilesPath = builtins.unsafeDiscardStringContext (toString agentFiles);
  agentFilesDrv = builtins.unsafeDiscardStringContext agentFiles.drvPath;
  agentEnvPath = builtins.unsafeDiscardStringContext (toString agentEnv);
  agentEnvDrv = builtins.unsafeDiscardStringContext agentEnv.drvPath;
  passwdFilePath = builtins.unsafeDiscardStringContext (toString passwdFile);
  passwdFileDrv = builtins.unsafeDiscardStringContext passwdFile.drvPath;
  groupFilePath = builtins.unsafeDiscardStringContext (toString groupFile);
  groupFileDrv = builtins.unsafeDiscardStringContext groupFile.drvPath;
  nixConfigFilePath = builtins.unsafeDiscardStringContext (toString nixConfigFile);
  nixConfigFileDrv = builtins.unsafeDiscardStringContext nixConfigFile.drvPath;
  syscallFilterPath = builtins.unsafeDiscardStringContext (toString syscallFilter);
  syscallFilterDrv = builtins.unsafeDiscardStringContext syscallFilter.drvPath;
  connectorHostPath = builtins.unsafeDiscardStringContext (toString connectorHostLinuxBin);
  connectorHostDrv = builtins.unsafeDiscardStringContext connectorHostLinuxBin.drvPath;

  # The bwrap freshness check (issue #2667) needs one comparable output path
  # standing in for everything that changes bwrap Box behavior. linkFarm
  # bundles them into one derivation without merging their directory trees.
  # Any knob that reaches the Box at runtime belongs here: omitting `prefetch`
  # left Probe reporting the box fresh across a prefetch bump (issue #2954).
  agentClosure = pkgs.linkFarm "agent-closure" [
    {
      name = "files";
      path = agentFiles;
    }
    {
      name = "env";
      path = agentEnv;
    }
    {
      name = "nix-config";
      path = nixConfigFile;
    }
    {
      name = "prefetch";
      path = pkgs.writeText "prefetch" prefetch;
    }
  ];
  agentClosurePath = builtins.unsafeDiscardStringContext (toString agentClosure);

  # The runner row (lib/runners) that lists the runtime knob; its artifact picks
  # the flake package below.
  runners = import ./runners/index.nix { };
  runnerRow = runners.forRuntime runtime;

  # One renderer over the flakeOption schema entries, used by the entrypoint's
  # Box-side preamble and the document's `settings` section below. Box env is
  # launcher-to-Box plumbing, not an operator knob (ADR 0020).
  renderDefaultsPreamble =
    args: preambles.renderDefaultsPreamble (args // { inherit flakeOptionEntries mergedDefaults; });

  # The Launcher input document's `settings` section (ADR 0020): every
  # flakeOption knob's resolved mergedDefaults value, keyed by env var name
  # and carried as JSON rather than env.
  documentSettings = lib.mapAttrs' (
    key: entry: lib.nameValuePair entry.env (toString mergedDefaults.${key})
  ) flakeOptionEntries;

  # The document's `run` and `build` artifacts sections (ADR 0020): the
  # nix-computed plumbing (image refs, agent files, driver name).
  runArtifacts = preambles.runArtifacts {
    row = runnerRow;
    inherit
      agentFilesPath
      agentEnvPath
      passwdFilePath
      groupFilePath
      agentFilesDrv
      agentEnvDrv
      passwdFileDrv
      groupFileDrv
      agentClosurePath
      imagePath
      imageHash
      launcherCurrencyHash
      runtime
      imageAttrName
      imageDrv
      connectorSandboxImagePath
      connectorSandboxImageTag
      connectorSandboxImageDrv
      nixBuilderImage
      systems
      hostMediatedRemote
      outboxRelayCapable
      inBoxUnreachableTracker
      fullyLocal
      trackerAxisRead
      trackerAxisWrite
      trackerAxisFiler
      forgeBackend
      filerEnabled
      workerProvisioned
      scoutProvisioned
      choreCatalog
      roleModels
      driverVersion
      # Always renders the Consumer's raw knob value (issue #2665), unlike
      # nixConfigPath below. The AND-gate with NixConfigFile lives in
      # bwrap.go, not here.
      nixStoreWritable
      ;
    driverEntry = imageDriver.driverEntry;
    prefetch = imageKnobs.prefetch;
    imageName = imageKnobs.imageName;
    boxEnvVars = preambles.renderBoxEnvVarsList schema;
    # bwrap-only (issue #2664): renders as "" when nixInBox is off, matching
    # how the OCI branch never gets this key. The overlay store's nix.conf
    # only matters when the Box actually gets in-box nix.
    nixConfigPath = if nixInBox then nixConfigFilePath else "";
    # Mirrors the nixConfigPath line above.
    nixConfigDrv = if nixInBox then nixConfigFileDrv else "";
    # The syscall filter is independent of nix-in-box, so it always renders
    # its real path.
    inherit syscallFilterPath syscallFilterDrv;
    inherit connectorHostPath connectorHostDrv;
  };

  # The rendered document as a host store-path JSON file. The generated
  # wrapper passes exactly one nix-computed argument, `--input <path>`.
  runInputDocumentFile = hostPkgs.writeText "launcher-run-input.json" (
    preambles.renderInputDocumentJSON {
      settings = documentSettings;
      artifacts = runArtifacts;
      drivers = docDriverRows hostPkgs;
      backends = docBackendRows hostPkgs;
    }
  );

  # vendorHash lives in lib/build-constants.nix. Recompute it with
  # pkgs.lib.fakeHash against this recipe's own `src` and commit it alongside
  # go.sum. launcherCurrencyBin, driverExecBin, orchestratorBin and boxBin each vendor
  # a narrower fileset off the same go.mod/go.sum, so each needs its own
  # recompute against its own src; the hashes are not interchangeable (#784).
  launcherBin = hostPkgs.buildGoModule {
    pname = "spindrift-launcher";
    version = spindriftVersion;
    src = launcherModuleSrc;
    vendorHash = buildConstants.launcherVendorHash;
    subPackages = [ "." ]; # build only the launcher; driver-exec is in-box only
    # nix/checks/go.nix already runs `go test ./...` vendored and offline
    # against the same source, so running it again here is redundant
    # (issue #1142).
    doCheck = false;
    ldflags = [
      "-X main.version=${spindriftVersion}"
      "-X main.revision=${revision}"
    ];
    meta.license = lib.licenses.mit;
  };

  # Store path as plain text (context discarded), the same trick as imagePath
  # above: output paths are computed from the derivation's hash at eval time,
  # so reading this does not force a build.
  launcherCurrencyPath = builtins.unsafeDiscardStringContext (toString launcherCurrencyBin);

  # Used by the freshness probe to compare the loaded launcher's store hash
  # against the one the current flake would produce.
  launcherCurrencyHash = storeHashOf launcherCurrencyPath;

  # Shared by the spindrift CLI and the daemon wrapper: sources harness.env
  # (secrets, gitignored) from $PWD, since the harness is a store path with no
  # working tree. Knobs and artifacts flow through the --input
  # document instead (ADR 0020), so this wrapper bakes nothing per-knob; a knob
  # assigned in a sourced file reaches the launcher and exits 6.
  runShellBody =
    let
      # Sources `file` with every assignment exported.
      sourceEnv = file: ''
        if [ -f "${file}" ]; then
          set -a
          # shellcheck disable=SC1091
          . "${file}"
          set +a
        fi
      '';
    in
    if !multiDriver then
      sourceEnv "$PWD/harness.env"
    else
      sourceEnv "$PWD/harness.env" + sourceEnv "$PWD/harness.${driver}.env";

  # Roff man page rendered from the schema so `man spindrift` carries the full
  # flag reference while `spindrift --help` stays concise.
  manpageRoff = renderers.renderManpageRoff schema spindriftVersion subcommands;

  manpage = hostPkgs.runCommand "spindrift-manpage" { } ''
    install -Dm644 ${hostPkgs.writeText "spindrift.1" manpageRoff} \
      "$out/share/man/man1/spindrift.1"
  '';

  # Bash completion script rendered from the schema (issue #551), same
  # build-time-only pattern as the man page: no committed copy, out of
  # `nix run .#regen`, coverage-guarded by nix/checks/schema-drift.nix.
  bashCompletionScript = renderers.renderBashCompletion schema subcommandRegistry;

  bashCompletion = hostPkgs.runCommand "spindrift-bash-completion" { } ''
    install -Dm644 ${hostPkgs.writeText "spindrift-completion.bash" bashCompletionScript} \
      "$out/share/bash-completion/completions/spindrift"
  '';

  # Same build-time-only pattern as the bash completion above (issue #553).
  fishCompletionScript = renderers.renderFishCompletion schema subcommandRegistry;

  fishCompletion = hostPkgs.runCommand "spindrift-fish-completion" { } ''
    install -Dm644 ${hostPkgs.writeText "spindrift.fish" fishCompletionScript} \
      "$out/share/fish/vendor_completions.d/spindrift.fish"
  '';

  # Same build-time-only pattern as the bash completion above (issue #552).
  zshCompletionScript = renderers.renderZshCompletion schema subcommandRegistry;

  zshCompletion = hostPkgs.runCommand "spindrift-zsh-completion" { } ''
    install -Dm644 ${hostPkgs.writeText "_spindrift" zshCompletionScript} \
      "$out/share/zsh/site-functions/_spindrift"
  '';

  # One wrapper per launcher entry point: passes the rendered Launcher input
  # document via --input and execs the Go launcher (ADR 0020). sqlite3 backs
  # `launcher build`'s bwrap+nixInBox store-DB snapshot step (ADR 0042).
  # Whether a command needs it is a runtime decision (the Consumer's nixInBox
  # knob), which these derivations cannot gate, so each carries sqlite3
  # unconditionally.
  launcherProgram =
    name: args:
    (hostPkgs.writeShellApplication {
      inherit name;
      runtimeInputs = with hostPkgs; [
        git
        coreutils
        sqlite
      ];
      text = runShellBody + ''
        exec ${launcherBin}/bin/launcher --input ${runInputDocumentFile} ${args}"$@"
      '';
    }).overrideAttrs
      (_: {
        meta.license = lib.licenses.mit;
      });

  # The spindrift CLI. The man page is joined into the same output so `man
  # spindrift` resolves from the dev shell (nixpkgs adds share/man to MANPATH)
  # and on install.
  spindriftBin = launcherProgram "spindrift" "";

  # The one program that runs for a Connector `refuseUnaccepted` refuses: the
  # accept verb that writes its baseline entry. It is not gated.
  connectorsAcceptBin = launcherProgram "spindrift-connectors-accept" "connectors accept ";

  spindrift = hostPkgs.symlinkJoin {
    name = "spindrift";
    paths = [
      (refuseUnaccepted spindriftBin)
      manpage
      bashCompletion
      fishCompletion
      zshCompletion
    ];
    meta.license = lib.licenses.mit;
  };

  # The unattended driving loop (issue #3538): shares harness.env sourcing and
  # runInputDocumentFile with spindriftBin, so no knob can drift between the
  # CLI and the loop. It runs each child Dispatch through `nix run` of the
  # Consumer's own CLI app (DAEMON_APP, default `.#`), so the flake's app
  # resolution picks the binary (e.g. `.#dogfood-bwrap`), not the one it was
  # built against. The only runtime `nix` caller, hence the runtimeInput below.
  daemonWrapper =
    (hostPkgs.writeShellApplication {
      name = "spindrift-daemon";
      runtimeInputs = with hostPkgs; [
        nix
        git
        coreutils
      ];
      text = runShellBody + ''
        # The daemon compares its own program store path against what the daemon
        # attribute evaluates to at the fetched tip (issue #3543). It has to come
        # from $0 at runtime: a derivation cannot interpolate its own store path
        # into its own text without infinite recursion. Unset means the daemon
        # cannot know its own build, and the check is simply skipped. No
        # readlink -f: `nix eval --raw` returns the uncanonicalised store path,
        # so resolving symlinks here would make a legitimate store diverge from
        # what it is compared against. That trades one edge case for the other —
        # a wrapper invoked through a symlink or a relative path (./result/bin/…,
        # a hand-written shim) exports a non-store $0 that can never match, so
        # the daemon halts self-changed on iteration 1 forever — and this is the
        # cheaper hazard: daemonWrapper is reachable only as apps.daemon.program
        # (never a package, so never `nix profile`-installable), and `nix run`
        # execs that exact store path, making $0 byte-identical to what
        # `nix eval --raw` returns. Not a SPINDRIFT_* knob in env-schema.nix:
        # it is set by this wrapper from $0, not resolved from the run-input
        # document, so an operator could only use it to lie to the self check.
        SPINDRIFT_DAEMON_PROGRAM="$0"
        export SPINDRIFT_DAEMON_PROGRAM
        exec ${daemonBin}/bin/daemon --input ${runInputDocumentFile} "$@"
      '';
    }).overrideAttrs
      (_: {
        meta.license = lib.licenses.mit;
      });

  # Realizing the Linux image on darwin needs a Linux builder, so the image is
  # only offered as a package where it can actually build. `nix flake check`
  # on darwin thus never forces a Linux build.
  isLinux = system == linuxSystem;

  # Checked against the Consumer's own `defaults` arg, not mergedDefaults
  # (which always carries every schema key), so the warning fires only when
  # the Consumer actually set one of these knobs (issue #264). stderr-only,
  # so it never changes a derivation's output hash: the legacy knobs and an
  # equivalent `roster` still produce byte-identical images.
  legacyKnobsSet = lib.filter (k: defaults ? ${k}) [
    "scoutModel"
    "reviewModel"
    "filerModel"
    "workerModel"
  ];
  deprecationMsg = "spindrift: the per-agent model knobs (${lib.concatStringsSep ", " legacyKnobsSet}) are deprecated and will be removed; migrate to the `roster` option (see docs/reference.md).";

  # Silent-regression guard (issue #3447): an explicit `roster` replaces
  # defaultRoster wholesale, so one composed from the historical four entries
  # provisions no `review-axis` and the baked /code-review anchor silently
  # falls back to the Driver's ungoverned default. Read off finalRoster so
  # the #392 reviewer opt-out stays silent. stderr-only and hash-neutral.
  explicitRosterMissingReviewAxis =
    roster != null
    && lib.any (e: e.name == "reviewer") finalRoster
    && !(lib.any (e: e.name == "review-axis") finalRoster);
  missingReviewAxisMsg = "spindrift: the explicit `roster` carries a `reviewer` entry but no `review-axis` entry, so the /code-review fan-out runs on the Driver's ungoverned `general-purpose` default instead of a rostered agent (issue #3447); compose the roster from `rosterLib.defaultRoster { }`, or add a `review-axis` entry to it by hand.";

  # Under a Driver with Provider-namespaced model ids, a bare worker model the
  # Consumer set on purpose (`roster`, `byName.worker.model`, or legacy
  # `defaults.workerModel`) is otherwise dropped silently (issues #5331,
  # #6142); dropping the inherited schema default is expected and not warned.
  # normalizeRoster rejects duplicate names, so at most one worker drops.
  # `byName` is tested for a non-null model, not presence: the flake module
  # passes every `byName.<name>.model` through, defaulting to null.
  workerModelSetOnPurpose =
    roster != null || defaults ? workerModel || (byName.worker.model or null) != null;
  droppedBareWorkers = lib.optionals (
    workerModelSetOnPurpose && (driverEntry.providerNamespacedModels or false)
  ) (lib.filter bareWorker keptRoster);
  droppedBareWorkerMsg = "spindrift: the worker model ${builtins.toJSON (lib.head droppedBareWorkers).model} is not a `<provider>/<model>` id, which this Driver requires, so the worker is not provisioned (issue #5331).";

  # The same warnings as data, so a check can assert on them without
  # capturing stderr.
  rosterWarnings =
    lib.optional explicitRosterMissingReviewAxis missingReviewAxisMsg
    ++ lib.optional (droppedBareWorkers != [ ]) droppedBareWorkerMsg;

  # Every eval-time warning, applied to the outputs attrset in one fold: a
  # nested `lib.warnIf` per warning would re-indent that whole attrset each
  # time another one is added.
  warnAll =
    outputs:
    lib.foldl' (acc: msg: lib.warn msg acc) outputs (
      lib.optional (legacyKnobsSet != [ ]) deprecationMsg
      ++ rosterWarnings
      ++ deprecatedFragmentVarWarnings
    );

  # Forces buildTimeRejectVerdicts' evaluation (issue #2250): builtins.all
  # must evaluate every element to decide its result, so a `throw` from one
  # element's "reject" branch propagates through it and the `assert` below,
  # with no lazy element to skip past. "advise" traces to stderr instead, and
  # "ok" is silent.
  buildTimeRejectOk = builtins.all (
    v:
    if v.verdict == "reject" then
      throw v.message
    else if v.verdict == "advise" then
      builtins.trace v.message true
    else
      true
  ) buildTimeRejectVerdicts;

  # REPO_SLUG is runtime-optional at the Nix layer (most Consumers pass
  # --repo-slug at dispatch; equivalence.nix pins `mkRun {}` baking
  # `"REPO_SLUG":""`, issue #2527), so only an explicit `repoSlug = "";` in the
  # raw `defaults` fails here, with a non-fully-local pairing or with an
  # issueRoute set (the route names its Target repo through REPO_SLUG). A
  # runtime-missing slug is cmd/launcher/main.go's validate()'s to catch.
  repoSlugCoherenceOk =
    if
      (defaults ? repoSlug) && defaults.repoSlug == "" && (!fullyLocal || mergedDefaults.issueRoute != "")
    then
      throw "mkHarness: repoSlug is explicitly set to an empty string, but REPO_SLUG is required here (CODE_FORGE=${mergedDefaults.codeForge}/ISSUE_TRACKER=${mergedDefaults.issueTracker} is not fully-local, or an ISSUE_ROUTE names its Target repo through REPO_SLUG even when fully-local) -- either supply a real repoSlug or omit the key entirely so REPO_SLUG is supplied at dispatch runtime instead"
    else
      true;

  # An Issue route (ADR 0075) names kinds the selected tracker row must have
  # declared in `routeKinds`: a tracker that ignored one would quietly list the
  # whole Tracker scope instead of this instance's slice.
  issueRouteKindsError = issueRoute.kindsError {
    tracker = mergedDefaults.issueTracker;
    declared = issueTrackerRow.routeKinds or [ ];
    route = mergedDefaults.issueRoute;
  };
  issueRouteKindsOk = if issueRouteKindsError == null then true else throw issueRouteKindsError;

  trackerScopeOk = trackerScope.sameRepoOk {
    row = issueTrackerRow;
    scope = trackerScope.of {
      row = issueTrackerRow;
      inherit mergedDefaults;
    };
    repoSlug = mergedDefaults.repoSlug or "";
  };

  # BOX_FORGE_AND_ISSUE_ACCESS=read-only denies the Box a write token on both
  # axes, so the selected CODE_FORGE must be relayCapable and the selected
  # ISSUE_TRACKER hostPostingCapable (lib/backends/default.nix, issue #2526).
  # Mirrors cmd/launcher/main.go's checkReadOnlyCapabilityGate.
  readOnlyCapabilityOk =
    if !(codeForgeRow.relayCapable or false) then
      throw "mkHarness: BOX_FORGE_AND_ISSUE_ACCESS=read-only: the selected CODE_FORGE=${mergedDefaults.codeForge} does not implement bundle-relay (forge.BundleRelay) for the Box's finished branch hand-off"
    else if !(issueTrackerRow.hostPostingCapable or false) then
      throw "mkHarness: BOX_FORGE_AND_ISSUE_ACCESS=read-only: the selected ISSUE_TRACKER=${mergedDefaults.issueTracker} does not implement host-posted comments and issue-filing (forge.HostPostedCommenter / forge.HostPostedIssueFiler)"
    else
      true;

  # A selected backend row's `validateKnobs` (lib/backends/jira.nix: its
  # JIRA_STATUS_MAPPING parse, which mirrors jira.go's ParseStatusMapping,
  # issue #2539) fails the build here. Only the selected rows run, so the
  # knobs are dead config elsewhere and must not fail a github/forgejo/local
  # build. `builtins.all` forces the result so the `assert` below throws.
  backendKnobsOk = builtins.all (row: (row.validateKnobs or (_: true)) mergedDefaults) [
    issueTrackerRow
    codeForgeRow
  ];

  # lib/awake-window.nix's `parse` mirrors awake.go's ParseWindow (issue
  # #3542); unlike backendKnobsOk it needs no backend gate. `builtins.seq`
  # forces the result so the `assert` below throws.
  awakeWindow = import ./awake-window.nix;
  daemonAwakeWindowOk = builtins.seq (awakeWindow.parse (
    mergedDefaults.daemonAwakeWindow or ""
  )) true;

  # A Chore named in BUTLER_CHORES with no matching <name>.md would otherwise
  # go unnoticed until a Box claims its Ledger and finds nothing to run (issue
  # #3991). Splits on runs of space, tab, CR and LF, close to Go's
  # strings.Fields, which also splits on \v, \f and Unicode spaces.
  butlerChoresTokens = lib.filter (s: s != "") (
    lib.splitString " " (
      lib.replaceStrings [ "\t" "\n" "\r" ] [ " " " " " " ] (mergedDefaults.butlerChores or "")
    )
  );
  butlerChoresMissingPrompt = lib.filter (name: !(lib.elem name choreStems)) butlerChoresTokens;
  butlerChoresPromptOk =
    if butlerChoresMissingPrompt == [ ] then
      true
    else
      throw "mkHarness: BUTLER_CHORES enables chore(s) with no prompt file in choresDir: ${lib.concatStringsSep ", " butlerChoresMissingPrompt}; each needs <name>.md in the chores directory";
  # The always-present flake packages; imageAttrName must not shadow one of
  # them, or the `//` merge below would silently drop the sibling package.
  basePackages = {
    inherit spindrift;
    launcher-currency = launcherCurrencyBin;
    spindrift-manpage = manpage;
    spindrift-bash-completion = bashCompletion;
    spindrift-fish-completion = fishCompletion;
    spindrift-zsh-completion = zshCompletion;
  };
  imageAttrNameOk =
    if imageAttrName == "" then
      throw "mkHarness: imageAttrName must not be empty"
    else if lib.hasInfix "." imageAttrName then
      throw "mkHarness: imageAttrName '${imageAttrName}' must not contain '.' -- it names a single flake package attribute, and a dotted name would be read as an attribute path"
    else if imageAttrName == connectorSandboxImageName then
      throw "mkHarness: imageAttrName '${imageAttrName}' collides with the Connector sandbox image package of the same name"
    else if basePackages ? ${imageAttrName} then
      throw "mkHarness: imageAttrName '${imageAttrName}' collides with the built-in package of the same name; pick a name outside: ${lib.concatStringsSep ", " (lib.attrNames basePackages)}"
    else
      true;
in
if defaultsKeyError != null then
  throw defaultsKeyError
else
  assert gateVocabularyOk; # first: later checks assume every row.gate is a string
  assert buildTimeRejectOk;
  assert bareModelCheckOk;
  assert kindPromptKeysOk;
  assert forbiddenMarkerCheckOk;
  assert removedFragmentVarCheckOk;
  assert repoSlugCoherenceOk;
  assert issueRouteKindsOk;
  assert trackerScopeOk;
  assert removedChoiceCheckOk;
  assert choicesCheckOk;
  assert networkModeCoherenceOk;
  assert nixStoreWritableCoherenceOk;
  assert readOnlyCapabilityOk;
  assert backendKnobsOk;
  assert daemonAwakeWindowOk;
  assert butlerChoresPromptOk;
  assert imageAttrNameOk;
  warnAll {
    inherit
      image
      spindrift
      ;

    # Outputs checks and fixtures need that are not part of the versioned
    # Consumer contract (ADR 0010, scoped to image/spindrift/packages/apps,
    # issue #2529). The four completion and manpage outputs are also reachable
    # as `packages.spindrift-*`; this attrset is only where checks read them.
    # Free to churn: the nix analogue of cmd/launcher/internal/*.
    internals = {
      inherit
        agentEnv
        agentFiles
        agentClosurePath
        manpage
        bashCompletion
        fishCompletion
        zshCompletion
        imagePath
        promptDir
        skillsDir
        homeLayoutDir
        outcomeContractFile
        commsContractFile
        checkContractFile
        researchOutcomeContractFile
        driverPreambleFile
        driverRowsFile
        driverRowsFileWith
        agentPathsPreambleFile
        runInputDocumentFile
        backendBundleDirs
        backendFirstParty
        effectiveConnectorFragments
        baselineRefusals
        ;
      driverExecBin = imageDriver.driverExecBin;
      orchestratorBin = imageDriver.orchestratorBin;
      boxBin = imageDriver.boxBin;
      driverEntry = imageDriver.driverEntry;

      # The resolved name, so lib/flakeModule.nix aliases the right package
      # without re-deriving the bwrap/OCI default.
      inherit imageAttrName;

      # daemonBin is otherwise reachable only as the apps.daemon.program
      # string, which equivalence.nix's store-path checks cannot override
      # (issue #3621). launcherBin is exposed for nix/checks/go.nix to scan.
      inherit daemonBin connectorSandboxImage launcherBin;

      # The fully resolved roster, after dropOptedOut and the reviewEffort
      # step (issue #2512). Exposed for nix/checks/equivalence.nix's
      # eval-level introspection, not as part of the settings or CLI.
      roster = finalRoster;

      # The pre-toSource lib.fileset value backing launcherCurrencySrc: a
      # comparison derivation in nix/checks/equivalence.nix needs this exact
      # fileset value, not just the realized store path (issue #2677).
      inherit launcherCurrencyFileset;

      # Exposed for nix/checks/prompts.nix, so its checks run against a real
      # mkHarness build's computed values rather than a reimplemented
      # predicate that could drift from this file.
      inherit readOnlyReachableFragmentRows kindPrompts;

      inherit
        rosterWarnings
        deprecatedFragmentVarWarnings
        ;
    };

    packages =
      basePackages
      # One flake package under ${imageAttrName}, whose artifact the runner row
      # picks: the OCI image (not built for bwrap, which has no image
      # build/load) or, for bwrap, the whole agent closure, so freshness
      # (issue #2667) has a single attr to realize.
      // lib.optionalAttrs isLinux {
        ${imageAttrName} =
          {
            oci-image = image;
            store-closure = agentClosure;
          }
          .${runnerRow.artifact};
      }
      // lib.optionalAttrs (isLinux && runnerRow.artifact == "oci-image") {
        ${connectorSandboxImageName} = connectorSandboxImage;
      };

    apps.default = {
      type = "app";
      program = "${spindrift}/bin/spindrift";
    };

    # The daemon per Consumer, beside apps.default (issue #3538): re-invokes
    # this same Consumer's own CLI app for each child Dispatch, so choosing a
    # runtime is choosing which harness's apps.daemon to run, not editing a
    # script.
    apps.daemon = {
      type = "app";
      program = "${refuseUnaccepted daemonWrapper}/bin/spindrift-daemon";
    };

    # Not gated by the baseline refusal: it is how a Consumer accepts a
    # Connector that refusal blocks.
    apps.connectors-accept = {
      type = "app";
      program = "${connectorsAcceptBin}/bin/spindrift-connectors-accept";
    };
  }
