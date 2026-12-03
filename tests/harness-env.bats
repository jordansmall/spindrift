#!/usr/bin/env bats

# These pin the shell wrapper's harness.env sourcing (lib/mkHarness.nix
# runShellBody, shared by the spindrift CLI), which is shell no in-process Go
# test can reach. The files carry secrets only: a non-secret knob in the
# environment exits 6 (ADR 0020), so knobs go on the command line here.

load helper

setup() { setup_dispatch_env; }

# tokens_seen: the distinct GH_TOKEN values the fake runtime started a Box
# with; the launcher forwards it by name (`-e GH_TOKEN`).
tokens_seen() { sort -u "$PODMAN_LOG.token"; }

@test "harness.env is sourced and overrides the environment" {
  export GH_TOKEN=env-token
  echo 'GH_TOKEN=from-file-token' >"$BATS_TEST_TMPDIR/harness.env"
  run "$SPINDRIFT_CMD" dispatch "${DISPATCH_FLAGS[@]}"
  [ "$status" -eq 0 ]
  [ "$(tokens_seen)" = from-file-token ]
}

# Issue #5053 (ADR 0064): in a multi-Driver flake harness.<driver>.env layers
# over harness.env for the Harness's own baked Driver (claude here); a
# single-Driver Harness ignores it.
@test "multi-Driver: harness.claude.env overrides harness.env and harness.opencode.env is ignored" {
  echo 'GH_TOKEN=shared-token' >"$BATS_TEST_TMPDIR/harness.env"
  echo 'GH_TOKEN=claude-token' >"$BATS_TEST_TMPDIR/harness.claude.env"
  # Sourced at any point in any order, this file exits the wrapper 97.
  echo 'exit 97' >"$BATS_TEST_TMPDIR/harness.opencode.env"
  run "$SPINDRIFT_MULTI_DRIVER_CMD" dispatch "${DISPATCH_FLAGS[@]}"
  [ "$status" -eq 0 ]
  [ "$(tokens_seen)" = claude-token ]
}

@test "single-Driver: harness.claude.env is ignored" {
  echo 'GH_TOKEN=shared-token' >"$BATS_TEST_TMPDIR/harness.env"
  echo 'GH_TOKEN=claude-token' >"$BATS_TEST_TMPDIR/harness.claude.env"
  run "$SPINDRIFT_CMD" dispatch "${DISPATCH_FLAGS[@]}"
  [ "$status" -eq 0 ]
  [ "$(tokens_seen)" = shared-token ]
}
