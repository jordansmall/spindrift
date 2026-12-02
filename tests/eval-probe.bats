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
  PATH="$FAKE_BIN:$PATH"
}

@test "reports both counts and the marginal as JSON" {
  run bash "$EVAL_PROBE_SH" .
  [ "$status" -eq 0 ]
  [ "$(jq -r .oneInstanceFunctionCalls <<<"$output")" = 1000 ]
  [ "$(jq -r .twoInstancesFunctionCalls <<<"$output")" = 1750 ]
  [ "$(jq -r .marginalFunctionCalls <<<"$output")" = 750 ]
}

@test "evaluates evalProbe.one and evalProbe.two of the given flake ref on the current system" {
  run bash "$EVAL_PROBE_SH" github:o/r
  [ "$status" -eq 0 ]
  grep -q 'github:o/r#legacyPackages.x86_64-linux.evalProbe.one' "$NIX_LOG"
  grep -q 'github:o/r#legacyPackages.x86_64-linux.evalProbe.two' "$NIX_LOG"
  [ "$(grep -c -- '--no-eval-cache.*evalProbe' "$NIX_LOG")" -eq 2 ]
}

@test "a failing eval exits non-zero" {
  FAKE_NIX_FAIL=1 run bash "$EVAL_PROBE_SH" .
  [ "$status" -ne 0 ]
}

@test "a stats file without nrFunctionCalls exits non-zero" {
  FAKE_NIX_NO_CALLS=1 run bash "$EVAL_PROBE_SH" .
  [ "$status" -ne 0 ]
}

@test "reports the per-system check attribute counts" {
  run bash "$EVAL_PROBE_SH" github:o/r
  [ "$status" -eq 0 ]
  [ "$(jq -c .checkAttrs <<<"$output")" = '{"aarch64-linux":929,"x86_64-linux":1108}' ]
  grep -q 'github:o/r#checks' "$NIX_LOG"
}

@test "reports how many checks only x86_64-linux evaluates" {
  run bash "$EVAL_PROBE_SH" github:o/r
  [ "$status" -eq 0 ]
  [ "$(jq -r .systemIndependentChecks <<<"$output")" = 179 ]
  grep -q 'github:o/r#legacyPackages.x86_64-linux.checkSystemSplit.systemIndependent' "$NIX_LOG"
}

@test "reports the home system the stamp checks are evaluated on" {
  run bash "$EVAL_PROBE_SH" github:o/r
  [ "$status" -eq 0 ]
  [ "$(jq -r .homeSystem <<<"$output")" = aarch64-linux ]
  grep -q 'github:o/r#legacyPackages.x86_64-linux.checkSystemSplit.home' "$NIX_LOG"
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
