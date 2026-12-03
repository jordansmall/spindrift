{
  description = "spindrift — headless coding agents in disposable, nix-built containers, one per issue";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    # Upstream caveman skill (issue #486), pinned via flake.lock rather than a
    # floating fetch. Not a flake itself, so `flake = false` and spindrift reads
    # its skill content directly from the fetched source tree.
    caveman = {
      url = "github:juliusbrussee/caveman";
      flake = false;
    };
    # More upstream skills baked into the dogfood Box the same way as caveman
    # (issue #486). Neither is a flake, so `flake = false` and
    # dogfood-skills.nix reads the SKILL.md content directly.
    matt-skills = {
      url = "github:mattpocock/skills/v1.1.0";
      flake = false;
    };
    jordan-skills = {
      url = "github:jordansmall/skills";
      flake = false;
    };
  };

  outputs =
    inputs@{
      flake-parts,
      nixpkgs,
      caveman,
      matt-skills,
      jordan-skills,
      ...
    }:
    let
      core = import ./core;

      # ADR 0073: each Connector subflake is plain-imported here and handed
      # this root's own core, never its pinned one.
      connectorDirs = import ./nix/connector-dirs.nix;
      connectorDataOf = dir: ((import dir).lib.connector { inherit core; }).data;

      # Every Consumer of `spindrift.flakeModules.default` carries the github
      # row (#7139) and the forgejo row (#6868): each Connector answers its
      # forge's reads and writes for all.
      githubConnectorData = connectorDataOf ./connectors/github;
      forgejoConnectorData = connectorDataOf ./connectors/forgejo;

      # Every mkHarness call handed this wrapped input shares one lazy nixpkgs
      # instantiation per system instead of paying its own fixed-point evaluation
      # (lib/nixpkgs-shared.nix); the checkset alone makes ~100 such calls per
      # `nix flake check`. Overriding `inputs.nixpkgs` for mkFlake extends the
      # sharing to lib/flakeModule.nix, which falls back to `inputs.nixpkgs`.
      nixpkgsShared = (import ./lib/nixpkgs-shared.nix).withSharedInstances nixpkgs;

      # One list for mkFlake and for the checkset, which proves its
      # system-independent checks against every system named here.
      flakeSystems = [
        "aarch64-darwin"
        "aarch64-linux"
        "x86_64-linux"
      ];
    in
    flake-parts.lib.mkFlake
      {
        inputs = inputs // {
          nixpkgs = nixpkgsShared;
        };
      }
      {
        systems = flakeSystems;

        # Dogfood the declarative options: our own packages and apps come from
        # the flake-parts shim, not a direct mkHarness call.
        imports = [ core.flakeModules.default ];
        spindrift.connectorData = map connectorDataOf connectorDirs;

        # Pinned dogfood exception: shadow the Connectors listed in
        # nix/dogfood-shadow.nix (the native Strategy stays authoritative; the
        # list may be empty) and run those in nix/dogfood-primary.nix as primary.
        spindrift.connectors =
          let
            shadowed = import ./nix/dogfood-shadow.nix;
            primaries = import ./nix/dogfood-primary.nix;
            both = nixpkgs.lib.intersectLists shadowed primaries;
          in
          assert
            both == [ ]
            || throw "nix/dogfood-shadow.nix and nix/dogfood-primary.nix both list: ${toString both}";
          nixpkgs.lib.genAttrs shadowed (_: {
            shadow = true;
          })
          // nixpkgs.lib.genAttrs primaries (_: {
            primary = true;
          });

        flake = {
          inherit (core) lib;
          flakeModules = core.flakeModules // {
            # `_file` names the batteries module in a duplicate-registration
            # message; no `key`, as a Connector is registered once by name, not
            # deduplicated by module.
            default = {
              _file = "spindrift batteries flakeModules.default";
              imports = [ core.flakeModules.default ];
              spindrift.connectorData = [
                githubConnectorData
                forgejoConnectorData
              ];
            };
          };
        };

        # The dogfood above consumes this same templates/default toolchain and
        # prompt, so an edit here changes both.
        flake.templates.default = {
          path = ./templates/default;
          description = "spindrift consumer starter: flake + prompts + toolchain + harness.env.example";
        };

        # Runs on core plus the github Connector alone; the forgejo row the
        # batteries flake adds for every Consumer is dropped.
        flake.templates.core-connector = {
          path = ./templates/core-connector;
          description = "spindrift consumer on core plus the github Connector, without the batteries flake (no forgejo row)";
        };

        perSystem =
          {
            system,
            pkgs,
            config,
            ...
          }:
          let
            revision = inputs.self.shortRev or inputs.self.dirtyShortRev or "unknown";
            # Upstream passt SIGCHLD race (issue #7867) leaves pasta running
            # after its child exits, hanging the runner integration tests.
            # Only the devShells carry the fix; launcher hosts use their own.
            passt = pkgs.passt.overrideAttrs (o: {
              patches = (o.patches or [ ]) ++ [ ./nix/patches/passt-reap-main-child.patch ];
            });
            dogfoodDefaults = import ./nix/dogfood-defaults.nix {
              inherit system;
              lib = pkgs.lib;
            };
            dogfoodSkills = import ./nix/dogfood-skills.nix {
              inherit caveman matt-skills jordan-skills;
            };
            # Re-importable from any source tree (issue #5154): the
            # docs-edit-isolation check evaluates the checkset off a copy of
            # the repo with docs files removed and compares drvPaths.
            fixturesAt =
              root:
              import (root + "/nix/fixtures.nix") {
                inherit
                  pkgs
                  system
                  flake-parts
                  revision
                  caveman
                  matt-skills
                  jordan-skills
                  ;
                nixpkgs = nixpkgsShared;
              };
            # `fixtures` must be `fixturesAt root`.
            checksWith =
              root: fixtures:
              import (root + "/nix/checks") {
                inherit
                  pkgs
                  config
                  system
                  flake-parts
                  checksAt
                  ;
                baselineChecks = checksResult.checks;
                rootFlakeModule = inputs.self.flakeModules.default;
                inherit githubConnectorData forgejoConnectorData flakeSystems;
                inherit fixtures;
                nixpkgs = nixpkgsShared;
              };
            checksAt = root: checksWith root (fixturesAt root);
            fixtures = fixturesAt ./.;
            # Nix does not memoize function applications: `checksAt ./.` would
            # evaluate fixtures.nix a second time (issue #7733).
            checksResult = checksWith ./. fixtures;
          in
          {
            # The same leaf values feed fixtures.nix's direct mirror
            # (nix/dogfood-defaults.nix, issue #459), so the two stay in sync.
            spindrift = {
              # ADR 0037 Pass 1 (issue #2179): the dogfood sets every knob at its
              # domain-tree path, off the deprecated `settings.*` and flat
              # structural paths, so spindrift's own flake never trips the
              # eval-time deprecation warnings it emits for consumers.
              infra.image.prefetch = dogfoodDefaults.prefetch;
              infra.image.packages = dogfoodDefaults.packages;
              infra.image.extraClosures = dogfoodDefaults.extraClosures;
              infra.nix.storeWritable = dogfoodDefaults.nixStoreWritable;
              infra.limits.memory = dogfoodDefaults.defaults.memoryLimit;
              agents.skills = dogfoodSkills;
              forge.repoSlug = dogfoodDefaults.defaults.repoSlug;
              git.merge.policy = dogfoodDefaults.defaults.mergeMode;
              git.merge.guardPaths = dogfoodDefaults.defaults.mergeGuardPaths;
              forge.boxAccess = dogfoodDefaults.defaults.boxForgeAndIssueAccess;
              agents.format.enable = dogfoodDefaults.defaults.autoFormat;
              agents.lint.enable = dogfoodDefaults.defaults.autoLint;
              # Driver map (ADR 0064, issue #5054); see nix/dogfood-defaults.nix.
              agents.defaultDriver = "claude";
              agents.drivers.claude = {
                models.roster = dogfoodDefaults.roster;
                models.default = dogfoodDefaults.defaults.model;
                models.effort = dogfoodDefaults.defaults.effort;
                bashTimeoutMs = dogfoodDefaults.defaults.driverBashTimeoutMs;
              };
              agents.drivers.opencode = {
                models.default = dogfoodDefaults.opencode.model;
                models.roster = dogfoodDefaults.opencode.roster;
                bashTimeoutMs = dogfoodDefaults.defaults.driverBashTimeoutMs;
              };
              agents.drivers.pi = {
                models.default = dogfoodDefaults.pi.model;
                models.roster = dogfoodDefaults.pi.roster;
              };
              dispatch.maxParallel = dogfoodDefaults.defaults.maxParallel;
              dispatch.butler.chores = dogfoodDefaults.defaults.butlerChores;
              dispatch.butler.maxPromotionsPerDay = dogfoodDefaults.defaults.butlerMaxPromotionsPerDay;
              dispatch.butler.maxPatchesPerDay = dogfoodDefaults.defaults.butlerMaxPatchesPerDay;
              dispatch.butler.every = dogfoodDefaults.defaults.butlerEvery;
              dispatch.butler.maxSweepsPerDay = dogfoodDefaults.defaults.butlerMaxSweepsPerDay;
              dispatch.butler.maxFindingsPerDay = dogfoodDefaults.defaults.butlerMaxFindingsPerDay;
            };

            checks = checksResult.checks;

            # Marginal-cost eval probe (issue #5860); see nix/eval-probe.nix.
            # Under legacyPackages so `nix flake check` leaves its contents
            # alone.
            legacyPackages.evalProbe = import ./nix/eval-probe.nix {
              nixpkgs = nixpkgsShared;
              inherit system;
            };

            # CI builds it on main pushes only (issue #7726). Under
            # legacyPackages so `nix flake check` skips it. Linux-only:
            # forcing it on darwin throws.
            legacyPackages.docs-edit-isolation = checksResult.docs-edit-isolation;

            # The inbox checks as an attrset (issue #5862), outside `packages`
            # because `nix flake check` requires derivations there.
            legacyPackages.checks-inbox-set = checksResult.checks-inbox-set;

            # Which literal stamps only the home system exposes, and why the
            # rest stay on every system.
            legacyPackages.checkSystemSplit = checksResult.checkSystemSplit;

            # The image-realising checks by name (issue #7724), read by
            # ci-image-set.sh for CI's image job.
            legacyPackages.checks-image-set-names = checksResult.checks-image-set-names;

            packages = {
              # Scoped in-box gate (issue #581): the source-level checks only,
              # skipping the OCI-image realization the full `checks` set above
              # still covers for CI.
              checks-inbox = checksResult.checks-inbox;
              # CI's docs-only lane (issue #5155): the checks that read docs
              # files.
              checks-docs = checksResult.checks-docs;
              # The fixtures directory the Go seam tests build on demand
              # (issue #4280).
              seam-fixtures = fixtures.seamFixtures;
              # The fixture Connector .wasm files core's fake Driver loads (issue #6794).
              connector-wasm-fixtures = fixtures.connectorWasm;
              # The compiled connectorHosted Drivers' Connectors, <name>.wasm at the
              # root: the Go tests' TestMain registers them
              # (fixturebuild.HostedConnectorWasm builds <name>-connector when
              # SPINDRIFT_<NAME>_CONNECTOR_WASM is unset).
              claude-connector = ((import ./connectors/claude).lib.connector { inherit core; }).package pkgs;
              pi-connector = ((import ./connectors/pi).lib.connector { inherit core; }).package pkgs;
              # The static out-of-process Connector host (issue #7013).
              connector-host = fixtures.connectorHost;
              # The test-only escape host (issue #7017); see nix/fixtures.nix.
              connector-host-escapeprobe = fixtures.connectorHostEscape;
            }
            # Linux-only, as dockerTools is.
            // pkgs.lib.optionalAttrs pkgs.stdenv.isLinux {
              connector-sandbox-image-escapeprobe = fixtures.connectorSandboxImageEscape;
            }
            # A bwrap harness bakes FLAKE_IMAGE_ATTR as
            # `.#packages.<system>.<imageAttrName>` (issue #2672), agent-closure
            # here, so the launcher's freshness Probe needs it at top level. The
            # guard matches lib/mkHarness.nix: on aarch64-darwin that harness has
            # no agent-closure and the access would throw.
            // pkgs.lib.optionalAttrs (fixtures.dogfoodBwrapHarness.packages ? agent-closure) {
              agent-closure = fixtures.dogfoodBwrapHarness.packages.agent-closure;
            }
            # The pi twin's closure (issue #6064). Its FLAKE_IMAGE_ATTR names
            # agent-closure-pi, not the claude closure above, so freshness
            # needs its own top-level entry; same guard as agent-closure.
            // pkgs.lib.optionalAttrs (fixtures.dogfoodBwrapPiHarness.packages ? agent-closure-pi) {
              agent-closure-pi = fixtures.dogfoodBwrapPiHarness.packages.agent-closure-pi;
            }
            # The opencode-local twin's closure, same reasoning as the pi one.
            //
              pkgs.lib.optionalAttrs
                (fixtures.dogfoodBwrapOpencodeLocalHarness.packages ? agent-closure-opencode-local)
                {
                  agent-closure-opencode-local =
                    fixtures.dogfoodBwrapOpencodeLocalHarness.packages.agent-closure-opencode-local;
                };

            apps = {
              # Repo-internal dev tooling, not for consumers (issue #402). It
              # shares nix/regen-artifacts.nix with nix/checks/regen-clean.nix, so a
              # generated artifact and its check can never diverge.
              regen = {
                type = "app";
                program = "${import ./nix/regen.nix { inherit pkgs; }}/bin/regen";
              };

              # Evaluates and builds the inbox checks in parallel (issue #5862).
              gate = {
                type = "app";
                program = "${import ./nix/gate.nix { inherit pkgs system; }}/bin/gate";
              };

              # Scans the launcher module's dependencies, wazero included, against
              # the live Go vulnerability database (issue #6792).
              govulncheck = {
                type = "app";
                program = "${import ./nix/govulncheck.nix { inherit pkgs; }}/bin/govulncheck";
              };

              # Builds or checks a Connector subflake with core overridden to this
              # checkout and the lock never written (issue #6769).
              connector-dev = {
                type = "app";
                program = "${import ./nix/connector-dev.nix { inherit pkgs; }}/bin/connector-dev";
              };

              # Scaffolds a Connector from templates/connector-<kind> with the
              # name substituted (issue #7421).
              new-connector = {
                type = "app";
                program = "${
                  import ./nix/new-connector.nix {
                    inherit pkgs;
                    self = inputs.self;
                  }
                }/bin/new-connector";
              };

              # Rewrites the opencode session-store fixture from the baked
              # opencode (issue #5492); nix/checks/opencode-session-schema.nix
              # pins it to the derivation built here.
              regen-opencode-schema = {
                type = "app";
                program = "${import ./nix/regen-opencode-schema.nix { inherit pkgs; }}/bin/regen-opencode-schema";
              };

              # The pre-CLI interactive setup (ADR 0027), standalone from the
              # Consumer-facing lib/mkHarness.nix pipeline.
              quickstart = {
                type = "app";
                program = "${import ./nix/quickstart.nix { inherit pkgs; }}/bin/quickstart";
              };

              # The read-only Dashboard (ADR 0060): standalone, no Consumer
              # input document, so it stays outside lib/mkHarness.nix.
              dashboard = {
                type = "app";
                program = "${import ./nix/dashboard.nix { inherit pkgs; }}/bin/dashboard";
              };
            }
            # regen-goldens runs the prompt-assembly golden test in update mode
            # (issue #2951); nix/checks/promptassembly-linux.nix pins it to the
            # derivation built here. Its fixtures.seamFixtures come off
            # batsHarness, which builds only on Linux, hence the isLinux guard.
            // pkgs.lib.optionalAttrs pkgs.stdenv.isLinux {
              regen-goldens = {
                type = "app";
                program = "${import ./nix/regen-goldens.nix { inherit pkgs fixtures; }}/bin/regen-goldens";
              };
            }
            # dogfood-bwrap is the apps.default CLI built off
            # fixtures.dogfoodBwrapHarness (issue #2672), so DAEMON_APP /
            # dogfood-bwrap-daemon can drive a bwrap Box without touching
            # apps.default or the podman module config. Without the guard it
            # resolves on aarch64-darwin and fails opaquely once the launcher
            # realizes agent-closure.
            // pkgs.lib.optionalAttrs (fixtures.dogfoodBwrapHarness.packages ? agent-closure) {
              dogfood-bwrap = fixtures.dogfoodBwrapHarness.apps.default;
              # Its daemon (issue #3538) points back at `.#dogfood-bwrap`, so it
              # drives a bwrap Box rather than apps.daemon's podman one.
              dogfood-bwrap-daemon = fixtures.dogfoodBwrapHarness.apps.daemon;
            }
            # The pi Driver in a bwrap Box (issue #6064): the bwrap twin above
            # with only Driver, model/Roster, image attr and daemon app names
            # changed. Guarded on its own closure, which builds only where
            # dogfoodBwrapHarness's does.
            // pkgs.lib.optionalAttrs (fixtures.dogfoodBwrapPiHarness.packages ? agent-closure-pi) {
              dogfood-bwrap-pi = fixtures.dogfoodBwrapPiHarness.apps.default;
              dogfood-bwrap-pi-daemon = fixtures.dogfoodBwrapPiHarness.apps.daemon;
            }
            # The opencode Driver on a self-hosted Provider in a bwrap Box, the
            # opencode twin of the pi runner above (issue #6050).
            //
              pkgs.lib.optionalAttrs
                (fixtures.dogfoodBwrapOpencodeLocalHarness.packages ? agent-closure-opencode-local)
                {
                  dogfood-bwrap-opencode-local = fixtures.dogfoodBwrapOpencodeLocalHarness.apps.default;
                  dogfood-bwrap-opencode-local-daemon = fixtures.dogfoodBwrapOpencodeLocalHarness.apps.daemon;
                };

            devShells = {
              # For hacking on the harness itself, host-side.
              default = pkgs.mkShell {
                packages = [
                  pkgs.git
                  pkgs.gh
                  pkgs.jq
                  pkgs.go
                  config.packages.spindrift
                ]
                # Linux-only. The runner integration tests need bubblewrap
                # (issue #576) and passt's `pasta` (issue #2666), the egress test
                # iproute2's `ip`, and the in-box nix tests sqlite3. Without
                # them those tests skip, unless SPINDRIFT_REQUIRE_BWRAP is set,
                # as CI sets it.
                ++ pkgs.lib.optionals pkgs.stdenv.isLinux [
                  pkgs.bubblewrap
                  passt
                  pkgs.iproute2
                  pkgs.sqlite
                ];
              };
            }
            # For driving the bwrap dogfood harness directly: the bwrap-baked CLI
            # plus the host binaries the Go launcher execs from ambient PATH,
            # bwrap and pasta (issue #2666), which the generic every-runtime CLI
            # wrapper's own runtimeInputs deliberately don't pin. Linux-only,
            # guarded like apps.dogfood-bwrap above and for the same reason.
            // pkgs.lib.optionalAttrs (fixtures.dogfoodBwrapHarness.packages ? agent-closure) {
              bwrap = pkgs.mkShell {
                packages = [
                  fixtures.dogfoodBwrapHarness.packages.spindrift
                  pkgs.bubblewrap
                  passt
                ];
              };
            };
          };
      };
}
