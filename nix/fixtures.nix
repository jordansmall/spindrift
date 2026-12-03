{
  pkgs,
  nixpkgs,
  system,
  flake-parts,
  caveman,
  matt-skills,
  jordan-skills,
  revision ? "unknown",
}:
let
  # Shared with flake.nix's `spindrift` module config so the two wiring paths
  # below can never drift (issue #459).
  dogfoodDefaults = import ./dogfood-defaults.nix {
    inherit system;
    lib = pkgs.lib;
  };

  rosterLib = import ../lib/roster.nix { inherit (pkgs) lib; };
  rowFragments = import ./fixtures/connector-fragments-rows.nix;
  connectorData = import ../lib/connector-data.nix;

  dogfoodShadow = import ./dogfood-shadow.nix;
  dogfoodPrimary = import ./dogfood-primary.nix;
  githubConnector = (import ../connectors/github).lib.connector { core = import ../core; };
  forgejoConnector = (import ../connectors/forgejo).lib.connector { core = import ../core; };
  jiraConnector = (import ../connectors/jira).lib.connector { core = import ../core; };
  dogfoodDriverPrimaries = builtins.filter (n: dogfoodDriverRows ? ${n}) dogfoodPrimary;
  # Every Driver Connector's row, as the module registers it, so the
  # nix/dogfood-*.nix lists alone decide which are shadowed or primary. A
  # backend Connector has no Driver row; the directory name is the row's name.
  dogfoodDriverRows = builtins.listToAttrs (
    builtins.concatMap (
      dir:
      let
        row = connectorData.driverRowOf pkgs.lib ((import dir).lib.connector { core = import ../core; });
      in
      pkgs.lib.optional (row != null) (pkgs.lib.nameValuePair (baseNameOf dir) row)
    ) (import ./connector-dirs.nix)
  );

  # Shared with flake.nix's `spindrift` module config the same way (issue #486).
  dogfoodSkills = import ./dogfood-skills.nix {
    inherit caveman matt-skills jordan-skills;
  };

  # The launchers pin the real `gh` via runtimeInputs, which shadows a
  # PATH-injected fake, so the bats harnesses below overlay `gh` with the
  # recording fake to keep the suite offline. podman/docker stay unpinned host
  # installs, so their fakes still resolve through PATH.
  ghFakeOverlay = _final: prev: {
    gh = prev.runCommand "fake-gh" { } ''
      mkdir -p $out/bin
      # The launcher execs this by path, so rewrite the fake's
      # `#!/usr/bin/env bash` to the store bash — a sandboxed Linux
      # build has no /usr/bin/env.
      substitute ${../tests/fakes/gh} $out/bin/gh \
        --replace '#!/usr/bin/env bash' "#!${prev.bash}/bin/bash"
      chmod +x $out/bin/gh
    '';
  };

  batsHarnessArgs = {
    inherit nixpkgs system;
    overlays = [ ghFakeOverlay ];
    packages = p: [ p.hello ];
    # The shipped tree as a Consumer of the in-repo Connectors gets it, so the
    # image checks see the Connector-owned fragment files (issue #6857).
    connectorFragments = import ./connector-fragments.nix;
  };

  batsHarness = import ../lib/mkHarness.nix batsHarnessArgs;

  # batsHarness as a multi-Driver flake renders it (ADR 0064, issue #5053):
  # the wrapper layers harness.<driver>.env over harness.env.
  multiDriverBatsHarness = import ../lib/mkHarness.nix (batsHarnessArgs // { multiDriver = true; });

  # Rendered artifacts for the Go seam tests (issue #4280).
  seamFixtures = import ./seam-fixtures.nix {
    inherit
      pkgs
      batsHarness
      dockerHarness
      bwrapHarness
      butlerHarness
      opencodeHarness
      ;
  };

  # The batsHarness document with a provisioned Filer and a Chore enabled,
  # the two things `spindrift butler` preflight needs from the document
  # (FILER_ENABLED, BUTLER_CHORES). Rendered for the Go seam smoke matrix.
  butlerHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    overlays = [ ghFakeOverlay ];
    defaults = {
      filerModel = "seam-filer";
      butlerChores = "bugs";
    };
    packages = p: [ p.hello ];
  };

  # The repo's own baseline as backend row fields, read through the helper the
  # flake module uses so the two paths agree.
  baselineFields =
    name:
    (import ../lib/connector-baseline.nix).rowFields "spindrift-connector-routes.json" name (
      (builtins.fromJSON (builtins.readFile ../spindrift-connector-routes.json)).${name}
    );
  # Bound once and shared verbatim by every dogfood mkHarness call below, so a
  # future nix/dogfood-defaults.nix key threaded into only one call site can't
  # turn the podman/bwrap A/B into a comparison of diverging configs instead of
  # a runtime-only one (issue #2672).
  dogfoodHarnessArgs = {
    inherit nixpkgs system revision;
    inherit (dogfoodDefaults)
      prefetch
      packages
      defaults
      nixStoreWritable
      extraClosures
      roster
      ;
    skills = dogfoodSkills;
    # flake.nix declares the opencode Driver beside claude, so the module
    # renders the default Harness with harness.<driver>.env layering on.
    # dogfoodBwrapHarness inherits it, so `.#dogfood-bwrap` layers too.
    multiDriver = true;
    # The Connector modules' work, done by hand: flake.nix registers the Driver
    # Connectors' and github's rows, shadowing the nix/dogfood-shadow.nix
    # Connectors and running those in nix/dogfood-primary.nix as primary, so
    # the module path hands mkHarness all of it. A Driver row is shadowed or
    # primary by name in `shadowDrivers` / `primaryDrivers`, and a shadowed row
    # bakes only into the Harness running that Driver; a backend row is never
    # either (issue #7456). claude's row is neither: it has no native Strategy
    # (issue #6799).
    driverRows = dogfoodDriverRows;
    shadowDrivers = builtins.filter (n: dogfoodDriverRows ? ${n}) dogfoodShadow;
    primaryDrivers = dogfoodDriverPrimaries;
    # Connector-shipped fragment files (issue #6857), as the module collects them.
    connectorFragments = import ./connector-fragments.nix;
    backendRows.github = {
      module = p: "${githubConnector.package p}/github.wasm";
      inherit (githubConnector) routes;
      credentialEnv = "GH_TOKEN";
      credentialKnob = "ghToken";
      gitRemote = "https://github.com";
    }
    // baselineFields "github";
    # The Connector is the tracker and Code Forge.
    backendRows.forgejo = {
      module = p: "${forgejoConnector.package p}/forgejo.wasm";
      inherit (forgejoConnector) routes;
      credentialEnv = "FORGEJO_TOKEN";
      credentialKnob = "forgejoToken";
      baseEnv = "FORGEJO_BASE_URL";
      gitRemoteEnv = "FORGEJO_BASE_URL";
    }
    // baselineFields "forgejo";
    # jira's Connector is its only tracker, so the row loads for ISSUE_TRACKER=jira.
    backendRows.jira = {
      module = p: "${jiraConnector.package p}/jira.wasm";
      inherit (jiraConnector) routes;
      credentialEnv = "JIRA_TOKEN";
      credentialKnob = "jiraToken";
      credentialScheme = "basic";
      identityEnv = "JIRA_EMAIL";
      baseEnv = "JIRA_BASE_URL";
    }
    // baselineFields "jira";
  };

  # The dogfood as a direct call, mirroring the `spindrift = { ... }` module
  # config below, so the equivalence check can prove the module and direct
  # paths yield byte-identical outputs.
  harness = import ../lib/mkHarness.nix dogfoodHarnessArgs;

  # The A/B twin of `harness` above (issue #2672), differing only in `runtime`,
  # `daemonApp`, and `daemonSelfApp`, so the bwrap loop cannot drift from the
  # podman one. daemonApp re-invokes `.#dogfood-bwrap` (issue #3538), not the
  # schema default `.#` (podman). daemonSelfApp names the attribute flake.nix
  # exposes this harness's daemon under (issue #3543), or the self-check would
  # evaluate the podman harness's daemon and see a permanent mismatch.
  dogfoodBwrapHarness = import ../lib/mkHarness.nix (
    dogfoodHarnessArgs
    // {
      runtime = bwrapRuntime;
      defaults = dogfoodHarnessArgs.defaults // {
        daemonApp = ".#dogfood-bwrap";
        daemonSelfApp = ".#dogfood-bwrap-daemon";
      };
    }
  );

  # The opencode Driver's Harness as the module's otherHarness renders it, so
  # the equivalence check can pin its content. A non-default Driver never
  # inherits the default entry's Driver-valued env keys, so removeAttrs drops
  # them and opencode's own bashTimeoutMs is re-added. That key list is
  # hand-written on purpose, independent of driver-map.nix's
  # driverValued.env, so a new top-level Driver-valued default must join it.
  dogfoodOpencodeHarnessArgs = dogfoodHarnessArgs // {
    driver = "opencode";
    roster = dogfoodDefaults.opencode.roster;
    imageAttrName = "agent-image-opencode";
    defaults =
      removeAttrs dogfoodHarnessArgs.defaults [
        "effort"
        "driverBashTimeoutMs"
      ]
      // {
        model = dogfoodDefaults.opencode.model;
        driverBashTimeoutMs = dogfoodDefaults.defaults.driverBashTimeoutMs;
        daemonApp = ".#opencode";
        daemonSelfApp = ".#opencode-daemon";
      };
  };
  dogfoodOpencodeHarness = import ../lib/mkHarness.nix dogfoodOpencodeHarnessArgs;

  # The opencode Driver on a self-hosted Provider in a bwrap Box, the opencode
  # twin of dogfoodBwrapPiHarness. It exists so #6877's live primary-mode runs
  # need no Copilot credits; the Copilot runners above stay as they are.
  dogfoodBwrapOpencodeLocalHarness = import ../lib/mkHarness.nix (
    dogfoodOpencodeHarnessArgs
    // {
      runtime = bwrapRuntime;
      roster = dogfoodDefaults.opencodeLocal.roster;
      imageAttrName = "agent-closure-opencode-local";
      defaults = dogfoodOpencodeHarnessArgs.defaults // {
        model = dogfoodDefaults.opencodeLocal.model;
        daemonApp = ".#dogfood-bwrap-opencode-local";
        daemonSelfApp = ".#dogfood-bwrap-opencode-local-daemon";
      };
    }
  );

  # The pi Driver's Harness, mirroring dogfoodOpencodeHarness. flake.nix sets
  # no bashTimeoutMs for pi (its row declares no timeout variable), so nothing
  # is re-added. The args are shared with dogfoodBwrapPiHarness, which differs
  # only in runner, imageAttrName and daemon app names (issue #6064).
  dogfoodPiHarnessArgs = dogfoodHarnessArgs // {
    driver = "pi";
    roster = dogfoodDefaults.pi.roster;
    imageAttrName = "agent-image-pi";
    defaults =
      removeAttrs dogfoodHarnessArgs.defaults [
        "effort"
        "driverBashTimeoutMs"
      ]
      // {
        model = dogfoodDefaults.pi.model;
        daemonApp = ".#pi";
        daemonSelfApp = ".#pi-daemon";
      };
  };
  dogfoodPiHarness = import ../lib/mkHarness.nix dogfoodPiHarnessArgs;

  # The pi Driver in a bwrap Box (issue #6064), the pi twin of
  # dogfoodBwrapHarness. A bwrap harness publishes its closure under
  # imageAttrName, so the inherited "agent-image-pi" would collide with the
  # podman pi image and FLAKE_IMAGE_ATTR would name the wrong closure.
  dogfoodBwrapPiHarness = import ../lib/mkHarness.nix (
    dogfoodPiHarnessArgs
    // {
      runtime = bwrapRuntime;
      imageAttrName = "agent-closure-pi";
      defaults = dogfoodPiHarnessArgs.defaults // {
        daemonApp = ".#dogfood-bwrap-pi";
        daemonSelfApp = ".#dogfood-bwrap-pi-daemon";
      };
    }
  );

  # Used by template-fixture: the template module consumer has a stub self with
  # no shortRev, so its revision is "unknown" and this call must match by
  # leaving `revision` unset.
  harnessNoRevision = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    prefetch = "go mod download || true";
    packages = p: [ p.go ];
  };

  # Proves the engine bakes an arbitrary `packages` set with no
  # language-specific machinery. Eval-only: the checks introspect it, nothing
  # builds it.
  nonRustHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    imageCompressor = "none";
    # Empty tiers keep this a genuine no-model harness, so agents-json-baked
    # can assert an empty AGENTS_JSON_TEMPLATE. scoutModel, reviewModel and
    # workerModel each need an explicit "" because their schema defaults are
    # non-empty (issues #2433, #2054); filerModel already defaults to empty.
    defaults = {
      scoutModel = "";
      reviewModel = "";
      workerModel = "";
    };
    packages = p: [ p.hello ];
  };

  # A Consumer that opts out of the nix-in-box default for the smallest
  # possible image. Eval-only.
  leanHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    nixInBox = false;
    packages = p: [ p.hello ];
  };

  # Self-test mode opted in (ADR 0018, issue #469): /nix/store becomes
  # agent-writable and mkHarness bakes the entrypoint's warning marker. Only
  # the Linux checks that inspect the built image realize it.
  nixStoreWritableHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    imageCompressor = "none";
    nixStoreWritable = true;
    packages = p: [ p.hello ];
  };

  # Proves an arbitrary derivation, unrelated to `packages`, lands in the image
  # and store DB (issue #469). No other fixture bakes cowsay, so its presence
  # is unambiguous.
  extraClosuresHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    imageCompressor = "none";
    extraClosures = p: [ p.cowsay ];
    packages = p: [ p.hello ];
  };

  # Proves mkHarness bakes each subagent into `--agents` independently rather
  # than as an all-or-nothing pair. Eval-only, consumed by agents-json-baked.
  # Every single-agent fixture below pins workerModel to empty because its
  # schema default is non-empty, so leaving it unset bakes a worker entry
  # alongside the one under test.
  scoutOnlyHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      scoutModel = "solo-scout";
      reviewModel = "";
      workerModel = "";
    };
    packages = p: [ p.hello ];
  };

  # The reviewer-only mirror of scoutOnlyHarness.
  reviewerOnlyHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      scoutModel = "";
      reviewModel = "solo-reviewer";
      workerModel = "";
    };
    packages = p: [ p.hello ];
  };

  # review-axis (issue #3447, ADR 0049) has no model knob of its own: it tracks
  # whatever the reviewer entry resolves to. This fixture pins the reviewer
  # through the recommended `byName` knob, leaving the deprecated positional
  # reviewModel unset. Eval-only, consumed by agents-json-baked.
  reviewAxisTracksReviewerHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      scoutModel = "";
      workerModel = "";
    };
    byName.reviewer.model = "pinned-reviewer";
    packages = p: [ p.hello ];
  };

  # The opt-out mirror of reviewAxisTracksReviewerHarness: the reviewer opts
  # out through the #392 "" sentinel, so review-axis must go with it.
  # scoutModel stays set, or the absence assertions pass vacuously against an
  # empty AGENTS_JSON_TEMPLATE. Eval-only, consumed by agents-json-baked.
  reviewAxisOptOutHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      scoutModel = "axis-optout-scout";
      workerModel = "";
    };
    byName.reviewer.model = "";
    packages = p: [ p.hello ];
  };

  # The historical four entries, reviewer present and review-axis absent, so
  # the /code-review fan-out falls back to the Driver's ungoverned default
  # (issue #3447). Filters defaultRoster rather than hand-writing the entries,
  # so it keeps the real shape normalizeRoster contracts for. Eval-only,
  # consumed by the roster-explicit-roster-* warning checks.
  legacyFourEntryRosterHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    roster = builtins.filter (e: e.name != "review-axis") (rosterLib.defaultRoster { });
    packages = p: [ p.hello ];
  };

  # Provider-namespaced ids for the opencode Harnesses that inherit schema
  # defaults, which are bare claude ids and fail eval under opencode (issue
  # #5355). workerModel is left to the inherited bare default on purpose: the
  # worker drop (issue #5331) is silent and many fixtures exercise it.
  opencodeDefaultModel = "anthropic/claude-sonnet-5";
  opencodeNamespacedDefaults = {
    model = opencodeDefaultModel;
    scoutModel = "anthropic/claude-haiku-5";
    reviewModel = "anthropic/claude-opus-5";
    filerModel = "anthropic/claude-haiku-5";
  };
  # An opencode Harness over the given `defaults`, for the eval-level checks
  # that probe the namespaced-model rule (issue #5355).
  opencodeHarnessWith =
    defaults:
    import ../lib/mkHarness.nix {
      inherit nixpkgs system defaults;
      driver = "opencode";
      packages = p: [ p.hello ];
    };

  # Explicit opencode roster holding only a worker, bare and namespaced
  # (issue #5331). Eval-only, consumed by the roster-opencode-*-worker checks.
  opencodeWorkerRosterHarness =
    model:
    import ../lib/mkHarness.nix {
      inherit nixpkgs system;
      driver = "opencode";
      defaults.model = opencodeDefaultModel;
      roster = [
        {
          name = "worker";
          inherit model;
          mode = "subagent";
          description = "fixture worker description";
          tools = [ ];
        }
      ];
      packages = p: [ p.hello ];
    };
  opencodeBareWorkerRosterHarness = opencodeWorkerRosterHarness "gpt-4o";
  opencodeNamespacedWorkerRosterHarness = opencodeWorkerRosterHarness "openai/gpt-4o";

  # The legacy `defaults.workerModel` knob set bare under opencode (issue
  # #5331); no roster, so the drop must still warn.
  opencodeLegacyBareWorkerHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    driver = "opencode";
    defaults = opencodeNamespacedDefaults // {
      workerModel = "gpt-4o";
    };
    packages = p: [ p.hello ];
  };

  # The `byName.worker.model` shorthand set bare under opencode (issue #6142);
  # no roster and no legacy knob, so the drop must still warn.
  opencodeByNameBareWorkerHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    driver = "opencode";
    defaults = opencodeNamespacedDefaults;
    byName.worker.model = "gpt-4o";
    packages = p: [ p.hello ];
  };

  # An effort-only `byName.worker` leaves the model at the inherited schema
  # default, whose drop is the expected silent path.
  opencodeByNameEffortOnlyHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    driver = "opencode";
    defaults = opencodeNamespacedDefaults;
    byName.worker.effort = "high";
    packages = p: [ p.hello ];
  };

  # The #392 `""` opt-out via byName: dropOptedOut removes the worker before
  # the bareWorker filter sees it, so nothing warns.
  opencodeByNameOptOutHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    driver = "opencode";
    defaults = opencodeNamespacedDefaults;
    byName.worker.model = "";
    packages = p: [ p.hello ];
  };

  # Proves the opt-in, default-empty filer model composes on its own rather
  # than needing scout or reviewer set. Eval-only, consumed by
  # agents-json-baked.
  filerOnlyHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      scoutModel = "";
      reviewModel = "";
      filerModel = "solo-filer";
      workerModel = "";
    };
    packages = p: [ p.hello ];
  };

  # Proves the worker model composes on its own (issue #2054). Unlike filer,
  # WORKER_MODEL's schema default is non-empty, so scout/reviewer/filer are
  # pinned empty here to leave the worker the only baked entry. Eval-only,
  # consumed by agents-json-baked.
  workerOnlyHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      scoutModel = "";
      reviewModel = "";
      filerModel = "";
      workerModel = "solo-worker";
    };
    packages = p: [ p.hello ];
  };

  # One harness per non-default backend axis combination, kept for
  # helpers/backend-harnesses.nix, which feeds forge-cli-closure.nix and
  # forge-cli-closure-linux.nix; they need each backend's agent files and
  # agentEnv to prove none of them reaches a forge CLI or token (issues #6902,
  # #7730).
  # No check builds their images.
  forgejoHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      issueTracker = "forgejo";
    };
    packages = p: [ p.hello ];
  };

  # forgejo on the code-forge axis alone; the tracker keeps its github
  # default.
  forgejoForgeHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      codeForge = "forgejo";
    };
    packages = p: [ p.hello ];
  };

  forgejoBothHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      issueTracker = "forgejo";
      codeForge = "forgejo";
    };
    packages = p: [ p.hello ];
  };

  jiraHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      issueTracker = "jira";
    };
    packages = p: [ p.hello ];
  };

  # The opencode Driver's on-disk agent files (issue #262 slice 5, AC4).
  # filerModel stays empty so the filer file's omission is provable too.
  # Eval-only, consumed by the opencode-agent-files image check.
  opencodeHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    imageCompressor = "none";
    driver = "opencode";
    defaults = {
      model = opencodeDefaultModel;
      scoutModel = "anthropic/claude-x";
      reviewModel = "anthropic/claude-y";
      filerModel = "";
      workerModel = "anthropic/claude-z";
    };
    packages = p: [ p.hello ];
  };

  # The pi Harness over arbitrary defaults, for the effort-on-model checks
  # (issue #5483): a bad `reviewEffort` is the reject fixture.
  piHarnessWith =
    defaults:
    import ../lib/mkHarness.nix {
      inherit nixpkgs system defaults;
      driver = "pi";
      packages = p: [ p.hello ];
    };

  # The pi Driver's Harness: the pi roster bakes, the
  # session-cache-mountpoint-baked-pi image check (issue #5481), and the
  # pi-hook-bridge image checks (issue #5482) share it.
  piHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    imageCompressor = "none";
    driver = "pi";
    packages = p: [ p.hello ];
    # pi model ids are `<provider>/<model>`, like opencode's.
    defaults = opencodeNamespacedDefaults;
  };

  # The pi Harness with a Provider-namespaced worker too, so the bare-worker
  # gate (issue #5331) drops nothing and the full roster provisions (issue
  # #5483).
  piFullRosterHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    driver = "pi";
    packages = p: [ p.hello ];
    defaults = opencodeNamespacedDefaults // {
      workerModel = "anthropic/claude-sonnet-5";
    };
  };

  # Exercises the run knobs (#3) with non-default baked `defaults`.
  customHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    overlays = [ ghFakeOverlay ];
    defaults = {
      label = "custom-label";
      baseBranch = "develop";
      maxParallel = 5;
      branchPrefix = "bot/";
      inProgressLabel = "custom-wip";
      failedLabel = "custom-broken";
      scoutModel = "custom-scout";
      reviewModel = "custom-reviewer";
      completeLabel = "custom-done";
    };
    packages = p: [ p.hello ];
  };

  # One harness per runtime the runner rows list, so a new row is covered by
  # nix/checks/equivalence.nix without editing it.
  runners = import ../lib/runners/index.nix { };
  # The store-closure runner row and its runtime, read from the row so no check
  # names either.
  bwrapRow = import ../lib/runners/bwrap.nix;
  bwrapRuntime = builtins.head bwrapRow.runtimes;
  runtimeHarnessArgs =
    runtime:
    {
      inherit nixpkgs system runtime;
      overlays = [ ghFakeOverlay ];
      packages = p: [ p.hello ];
    }
    # nixInBox = false on a store-closure runner because `bwrap build`'s
    # EnsureReady (ADR 0042) reads the live /nix/var/nix/db/db.sqlite, which a
    # sandboxed `nix flake check` build cannot reach (issue #2664).
    // pkgs.lib.optionalAttrs ((runners.forRuntime runtime).artifact == "store-closure") {
      nixInBox = false;
    };
  runtimeHarnesses = pkgs.lib.genAttrs runners.runtimes (
    runtime: import ../lib/mkHarness.nix (runtimeHarnessArgs runtime)
  );

  # Named handles into runtimeHarnesses for the checks and seam fixtures that
  # test one runtime's own behaviour.
  # The docker seam golden (nix/seam-fixtures.nix) pins docker specifically.
  dockerHarness = runtimeHarnesses.docker;
  # Exposed as args so harness-linux.nix can build a twin that overrides only
  # `prefetch`.
  bwrapHarnessArgs = runtimeHarnessArgs bwrapRuntime;
  bwrapHarness = runtimeHarnesses.${bwrapRuntime};

  # Proves the `prompt` argument is what gets rendered to the store path and
  # reaches the agent (#4). The per-issue placeholders are escaped so they
  # survive to run time.
  promptHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    prompt = ''
      CONFIGURED-PROMPT-MARKER
      Implement issue #''${ISSUE_NUMBER}: ''${ISSUE_TITLE} on ''${BRANCH}
    '';
    packages = p: [ p.hello ];
  };

  # Proves a fix-prompt carrying only a fix-specific preamble, with no
  # COMMS/CHECK/outcome-contract markers, still gets all three shared blocks
  # injected (issue #455).
  fixPromptHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    fixPrompt = ''
      CONFIGURED-FIX-PROMPT-MARKER
      Fix issue #''${ISSUE_NUMBER}: ''${ISSUE_TITLE} on ''${BRANCH}
    '';
    packages = p: [ p.hello ];
  };

  # Proves a research prompt carrying only a research-specific preamble, with
  # no "# POST THE VERDICT" marker, still gets the research outcome-contract
  # block injected (issue #640).
  researchPromptHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    researchPrompt = ''
      CONFIGURED-RESEARCH-PROMPT-MARKER
      Research issue #''${ISSUE_NUMBER}: ''${ISSUE_TITLE}
    '';
    packages = p: [ p.hello ];
  };

  # Proves a custom RESEARCH_VERDICTS set reaches the baked research prompt's
  # verdict contract, not only the launcher (issue #2201).
  # nix/checks/prompts.nix greps the rendered research-prompt.md.
  researchVerdictsHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    defaults = {
      researchVerdicts = builtins.toJSON [
        {
          verdict = "approve";
          label = "agent-research-approve";
          description = "relevant and worth doing; promote it.";
        }
        {
          verdict = "decline";
          label = "agent-research-decline";
          description = "not worth doing.";
        }
      ];
    };
    packages = p: [ p.hello ];
  };

  # Proves the `skills` argument bakes skill files into the image's skills path
  # (#119). A { name; src; } content entry (issue #597) rather than a pre-built
  # pkgs.writeText derivation, so the fixture carries no host-tagged skill into
  # either harness below.
  bakedSkillFixture = {
    name = "baked-skill";
    src = ''
      ---
      name: baked-skill
      description: A skill baked into the image at build time.
      ---
      BAKED-SKILL-MARKER
    '';
  };

  skillsHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    overlays = [ ghFakeOverlay ];
    skills = [ bakedSkillFixture ];
    packages = p: [ p.hello ];
  };

  # No Consumer `skills` at all, proving the harness-owned skill (issue #2489)
  # bakes into the image regardless of Consumer config.
  noSkillsHarness = import ../lib/mkHarness.nix {
    inherit nixpkgs system;
    overlays = [ ghFakeOverlay ];
    packages = p: [ p.hello ];
  };

  # A minimal flake-parts consumer (#5), evaluated in-repo through a nested
  # `mkFlake` so it needs no separate lock and no network. The checks compare
  # its outputs to the equivalent direct `mkHarness` call.
  minimalDirectArgs = {
    inherit nixpkgs system;
    packages = p: [ p.hello ];
  };
  minimalDirect = import ../lib/mkHarness.nix minimalDirectArgs;
  # `selfPath` is the Consumer's source tree; the flake module reads the
  # accepted Route baseline (spindrift-connector-routes.json) from it.
  consumerAtVia =
    selfPath: extra: modules:
    flake-parts.lib.mkFlake
      {
        inputs = {
          inherit nixpkgs;
          self = {
            outPath = selfPath;
          };
        };
      }
      (
        {
          systems = [ system ];
          imports = modules;
          perSystem.spindrift.packages = p: [ p.hello ];
        }
        // extra
      );
  consumerVia = consumerAtVia ../.;
  # Parameterised on the module so core-entry.nix can evaluate the one
  # unchanged config through two entry points (issue #6765).
  moduleConsumerVia = module: consumerVia { } [ module ];
  moduleConsumerWith = consumerVia { };
  moduleConsumer = moduleConsumerVia ../lib/flakeModule.nix;
  # `debug = true` exposes the flake-level config (`.debug.config`) that the
  # plain outputs hide, for checks reading Connector registrations (#6766).
  connectorConsumerVia = consumerVia { debug = true; };
  # A Connector's data registered the way a Consumer's flake does.
  registerData = data: { spindrift.connectorData = [ data ]; };
  # Shared by the Connector registration checks: whether forcing `v` throws,
  # and whether every string occurs in an error message.
  fails = v: !(builtins.tryEval (builtins.deepSeq v true)).success;
  hasAll = msg: builtins.all (s: pkgs.lib.hasInfix s msg);
  # A hand-written row as the data core builds it back into the same row, for
  # checks that probe a row's contents: a Connector registers as data only
  # (issue #7562). The backend row's fields sit flat beside the row's own. A
  # row declaring axes ships the fragments serving them, as a real third-party
  # Connector must (issue #7647), unless the row brings its own `fragments`.
  rowAsData = name: row: {
    spindrift.connectorData = [
      (
        {
          inherit name;
        }
        // pkgs.lib.optionalAttrs ((row.backend.axes or [ ]) != [ ] && !row ? fragments) {
          fragments = rowFragments {
            inherit name;
            axes = row.backend.axes;
          };
        }
        // removeAttrs row [ "backend" ]
        // row.backend or { }
      )
    ];
  };

  # Fixture Connectors built as wasip1 reactors for the Connector host tests.
  connectorWasm = import ./connector-wasm.nix { inherit pkgs; };

  # The out-of-process connector host (issue #7013) the Connector host tests
  # spawn; built for the system the tests run on, hence hostPkgs = pkgs.
  connectorHost =
    (import ../lib/harness-core.nix {
      inherit pkgs;
      hostPkgs = pkgs;
    }).connectorHostBin;

  # connector-host with the test-only escape primitives (issue #7017), for the
  # sandbox escape tests. The distinct pname keeps the build out of every
  # production name, which checks match on to prove none ships.
  connectorHostEscape = connectorHost.overrideAttrs (_: {
    pname = "connector-host-escapeprobe";
    tags = [ "escapeprobe" ];
  });

  # The Connector sandbox image around that host, under its own image name so
  # loading it never replaces an operator's real sandbox image.
  connectorSandboxImageEscape = import ../lib/connector-sandbox-image.nix {
    inherit pkgs;
    connectorHost = connectorHostEscape;
    name = "spindrift-connector-sandbox-escapeprobe";
  };

  # Issue #6796: a Consumer importing the fixture Driver Connector, and the
  # input document and rows file its row renders, which the Go tests read
  # instead of hand-written rows. `module.wasm` keeps the Connector's wasm in
  # the closure the tests run against.
  driverConnectorConsumer = connectorConsumerVia [
    ../lib/flakeModule.nix
    (registerData ((import ./fixtures/connector).lib.connector { core = import ../core; }).data)
  ];
  # Shell that sets `doc` to the launcher-run-input document an app program
  # references.
  runInputDocOf = program: ''
    doc=$(grep -o '/nix/store/[a-z0-9]*-launcher-run-input.json' ${program} | head -n 1)
  '';
  driverConnectorArtifacts =
    let
      row = driverConnectorConsumer.debug.config.spindrift.connectors.fixture.driver;
      boxHarness = import ../lib/mkHarness.nix {
        inherit nixpkgs system;
        packages = p: [ p.hello ];
        driverRows.fixture = row;
      };
      # A Consumer that registers no Driver Connector: its rows file still
      # carries the batteries claude row, always on (issue #6799) and the one
      # first-party Driver row, so driver-exec's Box-side rows file must carry
      # the mark for it to apply.
      claudeBoxHarness = import ../lib/mkHarness.nix {
        inherit nixpkgs system;
        packages = p: [ p.hello ];
      };
    in
    pkgs.runCommand "driver-connector-artifacts" { nativeBuildInputs = [ pkgs.jq ]; } ''
      mkdir $out
      ${runInputDocOf driverConnectorConsumer.apps.${system}.connectors-accept.program}
      cp "$doc" $out/input.json
      cp ${boxHarness.internals.driverRowsFileWith pkgs} $out/box-rows.json
      cp ${claudeBoxHarness.internals.driverRowsFileWith pkgs} $out/claude-box-rows.json
      ln -s "$(jq -r '.drivers[0].module' "$doc")" $out/module.wasm
    '';

  # Issue #6806: a Consumer importing the fixture network Connector from a
  # source tree holding an accepted Route baseline, one tree per relation of
  # the baseline to the Connector's live table (GET api.fixture.test /repos):
  # `widened` (live broader than accepted), `accepted` (equal) and `narrowed`
  # (live narrower). Their input documents, side by side for the Go doctor test.
  baselineConsumerAt =
    dir:
    consumerAtVia dir { debug = true; } [
      ../lib/flakeModule.nix
      (registerData ((import ./fixtures/connector).lib.connector { core = import ../core; }).data)
    ];
  baselineConsumers = pkgs.lib.genAttrs [
    "widened"
    "accepted"
    "narrowed"
    "grant"
    "grant-remoteenv"
    "grant-noaxes"
  ] (n: baselineConsumerAt (./fixtures/connector-routes + "/${n}"));
  connectorBaselineDocs = pkgs.runCommand "connector-baseline-docs" { } (
    ''
      mkdir $out
    ''
    + pkgs.lib.concatStrings (
      pkgs.lib.mapAttrsToList (n: c: ''
        ${runInputDocOf c.apps.${system}.connectors-accept.program}
        cp "$doc" $out/${n}.json
      '') baselineConsumers
    )
  );

  consumerPkgs = moduleConsumer.packages.${system};
  consumerFormatter = moduleConsumer.formatter.${system};

  # The `templates.default` starter (#6): call its real `outputs` directly, no
  # `nix flake init` and no network, wiring `spindrift` to this checkout
  # instead of the github input. The podman builder verifies the full Linux
  # image realize out of band; here the checks assert eval and the image store
  # path resolving into the launcher commands.
  templateOutputs = (import ../templates/default/flake.nix).outputs {
    inherit nixpkgs flake-parts;
    self = {
      outPath = ../templates/default;
    };
    spindrift = {
      flakeModules.default = ../lib/flakeModule.nix;
      lib.mkHarness = import ../lib/mkHarness.nix;
    };
  };
  templatePkgs = templateOutputs.packages.${system};

  # `templates.core-connector`: the same direct-`outputs` call, with core and
  # the github Connector wired to this checkout in place of their github inputs.
  coreConnectorTemplateOutputs =
    let
      core = import ../core;
    in
    (import ../templates/core-connector/flake.nix).outputs {
      inherit nixpkgs flake-parts;
      self = {
        outPath = ../templates/core-connector;
      };
      spindrift = core;
      spindrift-github = (import ../connectors/github/flake.nix).outputs { inherit core; };
    };
in
{
  inherit
    dogfoodSkills
    dogfoodDriverPrimaries
    ghFakeOverlay
    batsHarness
    multiDriverBatsHarness
    seamFixtures
    connectorWasm
    connectorHost
    connectorHostEscape
    connectorSandboxImageEscape
    harness
    dogfoodBwrapHarness
    dogfoodOpencodeHarness
    dogfoodBwrapOpencodeLocalHarness
    dogfoodPiHarness
    dogfoodBwrapPiHarness
    nonRustHarness
    leanHarness
    nixStoreWritableHarness
    extraClosuresHarness
    scoutOnlyHarness
    reviewerOnlyHarness
    reviewAxisTracksReviewerHarness
    reviewAxisOptOutHarness
    legacyFourEntryRosterHarness
    opencodeDefaultModel
    opencodeNamespacedDefaults
    opencodeHarnessWith
    opencodeBareWorkerRosterHarness
    opencodeNamespacedWorkerRosterHarness
    opencodeLegacyBareWorkerHarness
    opencodeByNameBareWorkerHarness
    opencodeByNameEffortOnlyHarness
    opencodeByNameOptOutHarness
    opencodeWorkerRosterHarness
    filerOnlyHarness
    workerOnlyHarness
    forgejoHarness
    forgejoForgeHarness
    forgejoBothHarness
    jiraHarness
    opencodeHarness
    piHarness
    piHarnessWith
    piFullRosterHarness
    customHarness
    runtimeHarnesses
    dockerHarness
    bwrapRow
    bwrapRuntime
    bwrapHarnessArgs
    bwrapHarness
    promptHarness
    fixPromptHarness
    researchPromptHarness
    researchVerdictsHarness
    skillsHarness
    noSkillsHarness
    minimalDirect
    minimalDirectArgs
    moduleConsumer
    moduleConsumerVia
    moduleConsumerWith
    connectorConsumerVia
    consumerAtVia
    registerData
    fails
    hasAll
    rowAsData
    driverConnectorConsumer
    driverConnectorArtifacts
    connectorBaselineDocs
    baselineConsumers
    baselineConsumerAt
    runInputDocOf
    consumerPkgs
    consumerFormatter
    templatePkgs
    coreConnectorTemplateOutputs
    harnessNoRevision
    ;
}
