#!/usr/bin/env bats
# Issue #5860: eval-probe.sh reports the second harness instance's marginal
# function calls. A fake nix stands in for the two real evals, since
# NIX_SHOW_STATS is what the runner reads back.

setup() {
  EVAL_PROBE_SH="${EVAL_PROBE_SH:-$BATS_TEST_DIRNAME/../.github/scripts/eval-probe.sh}"
  FAKE_BIN="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$FAKE_BIN"
  cat >"$FAKE_BIN/nix" <<'FAKE'
#!/bin/sh
echo "$*" >>"$NIX_LOG"
case "$*" in *builtins.currentSystem*) printf 'x86_64-linux'; exit 0 ;; esac
[ -z "${FAKE_NIX_FAIL:-}" ] || { echo "error: eval failed" >&2; exit 1; }
case "$*" in
  *checkSystemSplit.home*) printf 'aarch64-linux' ;;
  *checkSystemSplit*) printf '179' ;;
  *builtins.mapAttrs*) printf '{"aarch64-linux": 929, "x86_64-linux": 1108}' ;;
  *evalProbe.one*) if [ -n "${FAKE_NIX_NO_CALLS:-}" ]; then printf '{}'; else printf '{"nrFunctionCalls": 1000}'; fi >"$NIX_SHOW_STATS_PATH"; echo '[]' ;;
  *evalProbe.two*) printf '{"nrFunctionCalls": 1750}' >"$NIX_SHOW_STATS_PATH"; echo '[]' ;;
  *) echo '[]' ;;
esac
FAKE
  chmod +x "$FAKE_BIN/nix"
  export NIX_LOG="$BATS_TEST_TMPDIR/nix.log"
  unset RUNNER_TEMP CI_EVAL_CHECK_TIMES
  PATH="$FAKE_BIN:$PATH"
}

@test "reports the counts, marginal, check attributes and home system as JSON" {
  run bash "$EVAL_PROBE_SH" github:o/r
  [ "$status" -eq 0 ]
  [ "$(jq -r .oneInstanceFunctionCalls <<<"$output")" = 1000 ]
  [ "$(jq -r .twoInstancesFunctionCalls <<<"$output")" = 1750 ]
  [ "$(jq -r .marginalFunctionCalls <<<"$output")" = 750 ]
  [ "$(jq -c .checkAttrs <<<"$output")" = '{"aarch64-linux":929,"x86_64-linux":1108}' ]
  [ "$(jq -r .systemIndependentChecks <<<"$output")" = 179 ]
  [ "$(jq -r .homeSystem <<<"$output")" = aarch64-linux ]
}

@test "evaluates the given flake ref on the current system without the eval cache" {
  run bash "$EVAL_PROBE_SH" github:o/r
  [ "$status" -eq 0 ]
  grep -q 'github:o/r#legacyPackages.x86_64-linux.evalProbe.one' "$NIX_LOG"
  grep -q 'github:o/r#legacyPackages.x86_64-linux.evalProbe.two' "$NIX_LOG"
  [ "$(grep -c -- '--no-eval-cache.*evalProbe' "$NIX_LOG")" -eq 2 ]
  grep -q 'github:o/r#checks' "$NIX_LOG"
  grep -q 'github:o/r#legacyPackages.x86_64-linux.checkSystemSplit.systemIndependent' "$NIX_LOG"
  grep -q 'github:o/r#legacyPackages.x86_64-linux.checkSystemSplit.home' "$NIX_LOG"
}

@test "a failing eval or a stats file without nrFunctionCalls exits non-zero" {
  FAKE_NIX_FAIL=1 run bash "$EVAL_PROBE_SH" .
  [ "$status" -ne 0 ]
  FAKE_NIX_NO_CALLS=1 run bash "$EVAL_PROBE_SH" .
  [ "$status" -ne 0 ]
}

# Builds a tracked tree with known line counts; git ls-files reads the index,
# so nothing is committed.
make_line_repo() {
  repo="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$repo/pkg/b" "$repo/pkg/testdata/hello" "$repo/testdata" "$repo/vendor/m" "$repo/tests" "$repo/with space" "$repo/only_test"
  git -C "$repo" init -q
  printf '1\n2\n3\n' >"$repo/pkg/a.go"
  printf '1\n2\n' >"$repo/pkg/a_test.go"
  printf '1\n2\n3\n4\n' >"$repo/pkg/b/c.go"
  printf '1\n' >"$repo/only_test/z_test.go"
  printf '1\n2\n3\n4\n5\n6\n' >"$repo/main.go"
  printf '1\n2\n' >"$repo/pkg/testdata/hello/h.go"
  printf '1\n2\n' >"$repo/testdata/t.go"
  printf '1\n2\n' >"$repo/vendor/m/v.go"
  printf '1\n2\n' >"$repo/with space/s p.go"
  printf '1\n2\n3\n4\n5\n' >"$repo/x.sh"
  printf '1\n2\n' >"$repo/lib.bash"
  printf '1\n2\n3\n' >"$repo/tests/t.bats"
  printf '1\n' >"$repo/tests/helper.bash"
  printf 'untracked.go\n' >"$repo/untracked.go"
  git -C "$repo" add pkg only_test testdata vendor main.go "with space" x.sh lib.bash tests
}

@test "reports Go test and code lines per package directory, and bats test lines against the bash they exercise" {
  make_line_repo
  run bash "$EVAL_PROBE_SH" "$repo"
  [ "$status" -eq 0 ]
  [ "$(jq -c .goLines <<<"$output")" = '{".":{"test":0,"code":6},"only_test":{"test":1,"code":0},"pkg":{"test":2,"code":3},"pkg/b":{"test":0,"code":4},"with space":{"test":0,"code":2}}' ]
  [ "$(jq -c .batsLines <<<"$output")" = '{"test":4,"code":7}' ]
}

@test "line counts are null outside a git work tree and the other fields survive" {
  mkdir "$BATS_TEST_TMPDIR/plain"
  GIT_CEILING_DIRECTORIES="$BATS_TEST_TMPDIR" run bash "$EVAL_PROBE_SH" "$BATS_TEST_TMPDIR/plain"
  [ "$status" -eq 0 ]
  [ "$(jq -c '[.goLines, .batsLines]' <<<"$output")" = '[null,null]' ]
  [ "$(jq -r .marginalFunctionCalls <<<"$output")" = 750 ]
}

@test "costliestChecks names the five slowest checks, descending, with numeric seconds" {
  printf '0.50\ta\n12.25\tb\n3.1\tc\n9\td\n0.01\te\n7.5\tf\n100.5\tg\n' >"$BATS_TEST_TMPDIR/times.tsv"
  CI_EVAL_CHECK_TIMES="$BATS_TEST_TMPDIR/times.tsv" run bash "$EVAL_PROBE_SH" .
  [ "$status" -eq 0 ]
  [ "$(jq -c .costliestChecks <<<"$output")" = '[{"check":"g","seconds":100.5},{"check":"b","seconds":12.25},{"check":"d","seconds":9},{"check":"f","seconds":7.5},{"check":"c","seconds":3.1}]' ]
}

@test "costliestChecks reads RUNNER_TEMP/eval-check-times.tsv when CI_EVAL_CHECK_TIMES is unset" {
  printf '2.5\tonly\n' >"$BATS_TEST_TMPDIR/eval-check-times.tsv"
  RUNNER_TEMP="$BATS_TEST_TMPDIR" run bash "$EVAL_PROBE_SH" .
  [ "$status" -eq 0 ]
  [ "$(jq -c .costliestChecks <<<"$output")" = '[{"check":"only","seconds":2.5}]' ]
}

@test "costliestChecks is null for an unset, missing, empty or unparseable times file, and the other fields survive" {
  run bash "$EVAL_PROBE_SH" .
  [ "$status" -eq 0 ]
  [ "$(jq -c .costliestChecks <<<"$output")" = null ]
  CI_EVAL_CHECK_TIMES="$BATS_TEST_TMPDIR/absent.tsv" run bash "$EVAL_PROBE_SH" .
  [ "$status" -eq 0 ]
  [ "$(jq -c .costliestChecks <<<"$output")" = null ]
  : >"$BATS_TEST_TMPDIR/empty.tsv"
  CI_EVAL_CHECK_TIMES="$BATS_TEST_TMPDIR/empty.tsv" run bash "$EVAL_PROBE_SH" .
  [ "$status" -eq 0 ]
  [ "$(jq -c .costliestChecks <<<"$output")" = null ]
  printf 'not a time\tx\nnonsense\n' >"$BATS_TEST_TMPDIR/bad.tsv"
  CI_EVAL_CHECK_TIMES="$BATS_TEST_TMPDIR/bad.tsv" run bash "$EVAL_PROBE_SH" .
  [ "$status" -eq 0 ]
  [ "$(jq -c .costliestChecks <<<"$output")" = null ]
  [ "$(jq -r .marginalFunctionCalls <<<"$output")" = 750 ]
}
