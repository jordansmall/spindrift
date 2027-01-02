#!/usr/bin/env bats
# The Box entrypoint is a generated shim (ADR 0058) whose one job is to hand
# off to `box`, which Go covers. This pins the handoff: the exported
# environment reaches box, and the non-exported values only as flags.

load helper

setup() {
  FAKE_BIN="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$FAKE_BIN"
  export PATH="$FAKE_BIN:$PATH"
  # Install a recorder as box that exits with a code nothing else in the shim
  # could produce.
  {
    # No /usr/bin/env in the nix build sandbox, so name the interpreter directly.
    printf '#!%s\n' "$BASH"
    cat <<'FAKE'
printf '%s\n' "$@" >"$BOX_ARGV_LOG"
env >"$BOX_ENV_LOG"
exit 42
FAKE
  } >"$FAKE_BIN/box"
  chmod +x "$FAKE_BIN/box"
  export BOX_ARGV_LOG="$BATS_TEST_TMPDIR/box.argv"
  export BOX_ENV_LOG="$BATS_TEST_TMPDIR/box.env"

  # Prepend the preambles in lib/image.nix's own concatenation order so the
  # suite sees the bytes the image bakes. Outside nix none are set, the
  # entrypoint stays unwrapped, and tests fail by design.
  if [ -n "${DRIVER_PREAMBLE_FILE:-}" ] || [ -n "${AGENT_PATHS_PREAMBLE_FILE:-}" ]; then
    local _wrapped="$BATS_TEST_TMPDIR/entrypoint.sh"
    {
      if [ -n "${DRIVER_PREAMBLE_FILE:-}" ]; then
        cat "$DRIVER_PREAMBLE_FILE"
      fi
      if [ -n "${AGENT_PATHS_PREAMBLE_FILE:-}" ]; then
        cat "$AGENT_PATHS_PREAMBLE_FILE"
      fi
      tail -n +2 "$ENTRYPOINT"
    } >"$_wrapped"
    chmod +x "$_wrapped"
    ENTRYPOINT="$_wrapped"
    export ENTRYPOINT
  fi
}

@test "the shim execs box and propagates its exit status" {
  run bash "$ENTRYPOINT"
  [ "$status" -eq 42 ]
  [ -s "$BOX_ARGV_LOG" ]
}

@test "the environment the shim was started with reaches box" {
  # The generated exports (AGENTS_JSON_TEMPLATE, the Driver mount dirs) are
  # prepended in the image but not in this suite's wrapper, so a sentinel
  # stands in for them.
  export SHIM_SENTINEL="exported-before-exec"
  run bash "$ENTRYPOINT"
  [ "$status" -eq 42 ]
  grep -qx 'SHIM_SENTINEL=exported-before-exec' "$BOX_ENV_LOG"
}

# Exporting the preamble's other values would change the Driver's environment,
# so box gets them as flag arguments only.
@test "a non-exported preamble value reaches box as a flag, not in its environment" {
  # Cleared so the value below can only come from the preamble's own default.
  unset DRIVER_ARGV_ORDER
  run bash "$ENTRYPOINT"
  [ "$status" -eq 42 ]
  local value
  value="$(grep -xA1 -- '--argv-order' "$BOX_ARGV_LOG" | tail -n 1)"
  [ -n "$value" ]
  [ "$value" != "--argv-order" ]
  ! grep -q '^DRIVER_ARGV_ORDER=' "$BOX_ENV_LOG"
}

@test "the shim hands box an absolute run-state path" {
  run bash "$ENTRYPOINT"
  [ "$status" -eq 42 ]
  local value
  value="$(grep -xA1 -- '--run-state-file' "$BOX_ARGV_LOG" | tail -n 1)"
  [[ "$value" == /* ]]
}

# box defaults both flags to empty, so a shim line that drops or misspells one
# fails silently: the Driver just never gets its Bash-timeout env vars.
@test "the shim hands box the Driver Bash-timeout flags" {
  # The Driver preamble assigns DRIVER_BASH_TIMEOUT_ENV unconditionally, which
  # would clobber an exported value, so assign both just ahead of the shim body,
  # after the preamble has run.
  local wrapped="$BATS_TEST_TMPDIR/entrypoint-timeout.sh"
  awk -v ms='DRIVER_BASH_TIMEOUT_MS=1800000' \
    -v env="DRIVER_BASH_TIMEOUT_ENV='SHIM_A SHIM_B'" \
    '/^exec box/ { print ms; print env } 1' "$ENTRYPOINT" >"$wrapped"
  # Fails here, not at the flag checks, if the shim's exec line changed shape.
  grep -qx 'DRIVER_BASH_TIMEOUT_MS=1800000' "$wrapped"
  run bash "$wrapped"
  [ "$status" -eq 42 ]
  local value
  value="$(grep -xA1 -- '--driver-bash-timeout-ms' "$BOX_ARGV_LOG" | tail -n 1)"
  [ "$value" = "1800000" ]
  value="$(grep -xA1 -- '--driver-bash-timeout-env' "$BOX_ARGV_LOG" | tail -n 1)"
  [ "$value" = "SHIM_A SHIM_B" ]
}
