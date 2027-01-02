# Linux-only: the bats-shard-N checks run off the Linux-only batsHarness (see
# its Check row's linuxOnly). The portable shellcheck lives in
# shellcheck.nix.
{
  pkgs,
  fixtures,
  batsShards,
  ...
}:
let
  agentHooks = import ../../lib/agent-hooks.nix pkgs;
  inherit (fixtures) batsHarness multiDriverBatsHarness;

  # `batsShards` is threaded in via `common` rather than imported here, so its
  # directory scan and @test count run once per eval, not once per consumer.
  inherit (batsShards) shardFiles shardNames;

  # The bats-shard-N derivations export the rendered
  # lib/fragments.nix JSON that entrypoint.sh hands box, the same bytes
  # nix/checks/promptassembly.nix reads.
  promptassemblyRegistryJsonFile = pkgs.writeText "fragments-registry.json" (
    builtins.toJSON (import ../../lib/fragments.nix)
  );

  promptContractRegistryJsonFile = pkgs.writeText "prompt-contract-registry.json" (
    builtins.toJSON (import ../../lib/prompt-contract.nix).validateMarkers
  );

  # entrypoint.sh hands it to box's `--forbidden-markers-registry` flag on every
  # run, so each suite that exports PROMPT_CONTRACT_REGISTRY_FILE needs this
  # sibling var too.
  forbiddenMarkersRegistryJsonFile = pkgs.writeText "forbidden-markers-registry.json" (
    builtins.toJSON (import ../../lib/prompt-contract.nix).forbiddenMarkers
  );

  # Tools every bats suite shells out to; shared by batsEnv.
  batsNativeBuildInputs = [
    pkgs.bats
    pkgs.bash
    pkgs.git
    pkgs.gettext
    pkgs.coreutils
    pkgs.gnugrep
    pkgs.util-linux
    pkgs.gnused
    pkgs.jq
    # ci-changes.sh's comment-only parsers.
    pkgs.go
    pkgs.nix
  ];

  batsEnv = {
    nativeBuildInputs = batsNativeBuildInputs;
    ENTRYPOINT = ../../agent/entrypoint.sh;
    # Tested against its own source: the hook needs nothing from the Box.
    REJECT_BACKGROUND_BASH_SCRIPT = ../../agent/reject-background-bash.sh;
    CREDENTIAL_DENY_HOOK_SCRIPT = ../../agent/credential-deny.sh;
    # The scrub and tee hooks source credential-vars-parse from beside
    # themselves, so they run from the baked hooks dir, not a lone store path.
    ENV_CREDENTIAL_SCRUB_HOOK_SCRIPT = "${agentHooks}/env-credential-scrub.sh";
    BASH_OUTPUT_TEE_SCRIPT = "${agentHooks}/bash-output-tee.sh";
    BASH_OUTPUT_SUMMARY_SCRIPT = ../../agent/bash-output-summary.sh;
    # tests/gh-token-refresher.bats extracts mint_token
    # straight out of the composite action's `run:` block, so it tracks the
    # real body rather than a hand-copied stand-in.
    GH_TOKEN_REFRESHER_ACTION_YML = ../../.github/actions/gh-token-refresher/action.yml;
    # tests/agent-dispatch-blocked-step.bats runs the Forgejo
    # dispatch workflow's "Detect a blocked marker" step body.
    FORGEJO_AGENT_DISPATCH_YML = ../../.forgejo/workflows/agent-dispatch.yml;
    # CI's change classifier and required-check verdict. The
    # classifier reads its Go helper and reader list beside it.
    CI_CHANGES_SH = "${../../.github/scripts}/ci-changes.sh";
    CI_OK_SH = ../../.github/scripts/ci-ok.sh;
    CI_PARTITION_SH = ../../.github/scripts/ci-partition-checks.sh;
    CI_IMAGE_SET_SH = ../../.github/scripts/ci-image-set.sh;
    RELEASE_PR_SH = ../../.github/scripts/release-body/release-pr.sh;
    # Eval-cost table renderer and marginal-cost probe runner,
    # and the eval-profile top-N renderer.
    EVAL_STATS_RENDER_SH = ../../.github/scripts/eval-stats-render.sh;
    EVAL_PROBE_SH = ../../.github/scripts/eval-probe.sh;
    EVAL_PROFILE_TOP_SH = ../../.github/scripts/eval-profile-top.sh;
    # tests/gate.bats runs the parallel-eval gate script against
    # stubbed nix-eval-jobs/nix.
    GATE_SH = ../../nix/gate.sh;
    # tests/connector-dev.bats runs the Connector dev wrapper
    # against a stubbed nix.
    CONNECTOR_DEV_SH = ../../nix/connector-dev.sh;
    # tests/new-connector.bats runs the scaffold script on the
    # real templates and the core row names the app bakes in.
    NEW_CONNECTOR_SH = ../../nix/new-connector.sh;
    NEW_CONNECTOR_TEMPLATES = ../../templates;
    NEW_CONNECTOR_CORE_NAMES = toString (map (r: r.name) (import ../../lib/backends/default.nix));
    NEW_CONNECTOR_CORE_DRIVER_NAMES = toString (
      builtins.attrNames (import ../../lib/drivers/default.nix { inherit (pkgs) lib; }).entries
    );
    PROMPTS_DIR = ../../templates/default/prompts;
    # The same rendered bytes the Go seam tests read; helper.bash derives the
    # per-file vars from this dir.
    SPINDRIFT_SEAM_FIXTURES_DIR = fixtures.seamFixtures;
    # The rendered registries entrypoint.sh hands box (see
    # comment above promptassemblyRegistryJsonFile).
    PROMPTASSEMBLY_REGISTRY_FILE = promptassemblyRegistryJsonFile;
    PROMPT_CONTRACT_REGISTRY_FILE = promptContractRegistryJsonFile;
    FORBIDDEN_MARKERS_REGISTRY_FILE = forbiddenMarkersRegistryJsonFile;
    SPINDRIFT_CMD = "${batsHarness.spindrift}/bin/spindrift";
    SPINDRIFT_MULTI_DRIVER_CMD = "${multiDriverBatsHarness.spindrift}/bin/spindrift";
    # tests/fakes/runtime execs it for a Connector sandbox run.
    FAKE_CONNECTOR_HOST = "${fixtures.connectorHost}/bin/connector-host";
  };

  # Shared by the bats-shard-N derivations: stage a writable copy of tests/,
  # rewrite the runtime fake's shebang for the sandboxed build host, and export
  # FAKES_DIR.
  batsBuilderSetup = ''
    export HOME="$TMPDIR/home"
    mkdir -p "$HOME"
    cp -r ${../../tests} tests
    chmod -R +w tests
    # The runtime fake ships a `#!/usr/bin/env bash` shebang, and the
    # suites exec it through PATH as podman. A sandboxed Linux build has
    # no /usr/bin/env, so rewrite it to the store bash before use.
    for f in tests/fakes/*; do
      substituteInPlace "$f" \
        --replace '#!/usr/bin/env bash' "#!${pkgs.bash}/bin/bash"
    done
    export FAKES_DIR="$PWD/tests/fakes"
  '';

  # The bash layers under bats, driven entirely through fakes. Sharded so Nix
  # builds the slices concurrently.
  batsShardChecks = pkgs.lib.listToAttrs (
    pkgs.lib.imap0 (
      idx: name:
      let
        files = shardFiles idx;
      in
      {
        inherit name;
        value = pkgs.runCommand name batsEnv (
          batsBuilderSetup
          # A shard can legitimately be empty when tests/*.bats files are
          # fewer than shards, and `bats` with no file arguments is a usage
          # error, so skip the invocation rather than pass an empty list.
          + (
            if files == [ ] then
              "touch $out"
            else
              ''
                bats --print-output-on-failure ${
                  pkgs.lib.concatMapStringsSep " " (f: pkgs.lib.escapeShellArg "tests/${f}") files
                }
                touch $out
              ''
          )
        );
      }
    ) shardNames
  );
in
batsShardChecks
