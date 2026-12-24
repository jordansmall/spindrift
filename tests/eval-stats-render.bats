#!/usr/bin/env bats
# Issue #5860: eval-stats-render.sh turns two NIX_SHOW_STATS captures into the
# Markdown table a reviewer reads. It reports eval cost and never gates on it,
# so every content problem must still exit 0.

setup() {
  EVAL_STATS_RENDER_SH="${EVAL_STATS_RENDER_SH:-$BATS_TEST_DIRNAME/../.github/scripts/eval-stats-render.sh}"
  FX="$BATS_TEST_DIRNAME/testdata/eval-stats"
}

@test "a baseline renders every table row with deltas, the baseline commit, both test:code ratios and the per-package breakdown" {
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"### Eval stats"* ]]
  [[ "$output" == *"Baseline: \`abc1234\`"* ]]
  [[ "$output" == *"| Metric | Current | Baseline | Δ |"* ]]
  [[ "$output" == *"| Function calls | 1000000 | 800000 | +25.0% |"* ]]
  [[ "$output" == *"| CPU time | 10.00s | 8.00s | +25.0% |"* ]]
  [[ "$output" == *"| Heap | 1024.0 MiB | 512.0 MiB | +100.0% |"* ]]
  [[ "$output" == *"| Marginal instance cost | 5000 | 4000 | +25.0% |"* ]]
  [[ "$output" == *"| Checks (aarch64-linux) | 929 | 1106 | -16.0% |"* ]]
  [[ "$output" == *"| Checks (x86_64-linux) | 1108 | 1000 | +10.8% |"* ]]
  [[ "$output" == *"| Checks on x86_64-linux only | 179 | 100 | +79.0% |"* ]]
  [[ "$output" == *"| Go test:code | 1.21 | 1.15 | +5.1% |"* ]]
  [[ "$output" == *"| bats test:code | 1.50 | 1.25 | +20.0% |"* ]]
  [[ "$output" != *"noise"* ]]
  [[ "$output" == *"<details><summary>Go test:code by package</summary>"* ]]
  [[ "$output" == *"| \`cmd/a\` | 2.00 | 1.50 | +33.3% |"* ]]
  # A test-only package has no ratio; a package new since the baseline has no baseline.
  [[ "$output" == *"| \`cmd/c\` | n/a | n/a | n/a |"* ]]
  [[ "$output" == *"| \`cmd/d\` | 0.25 | n/a | n/a |"* ]]

  # Swapped, the same delta is negative and signed.
  run bash "$EVAL_STATS_RENDER_SH" "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" \
    "$FX/current.stats.json" "$FX/current.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Function calls | 800000 | 1000000 | -20.0% |"* ]]
}

@test "deltas under 1% are labelled noise, judged on the rounded value" {
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
    "$FX/baseline-noise.stats.json" "$FX/baseline-noise.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Function calls | 1000000 | 1004000 | -0.4% (noise) |"* ]]
  [[ "$output" == *"| CPU time | 10.00s | 10.05s | -0.5% (noise) |"* ]]
  [[ "$output" == *"| Heap | 1024.0 MiB | 1026.2 MiB | -0.2% (noise) |"* ]]
  [[ "$output" == *"| Marginal instance cost | 5000 | 5010 | -0.2% (noise) |"* ]]

  # +0.96% rounds to +1.0%, which is not noise; +0.94% rounds to +0.9%, which is.
  printf '{"nrFunctionCalls":1000000}\n' >"$BATS_TEST_TMPDIR/base.json"
  printf '{"nrFunctionCalls":1009600}\n' >"$BATS_TEST_TMPDIR/over.json"
  printf '{"nrFunctionCalls":1009400}\n' >"$BATS_TEST_TMPDIR/under.json"
  run bash "$EVAL_STATS_RENDER_SH" "$BATS_TEST_TMPDIR/over.json" "$FX/empty.json" \
    "$BATS_TEST_TMPDIR/base.json" "$FX/empty.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Function calls | 1009600 | 1000000 | +1.0% |"* ]]

  run bash "$EVAL_STATS_RENDER_SH" "$BATS_TEST_TMPDIR/under.json" "$FX/empty.json" \
    "$BATS_TEST_TMPDIR/base.json" "$FX/empty.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Function calls | 1009400 | 1000000 | +0.9% (noise) |"* ]]
}

@test "no baseline arguments print the current numbers, every row and a no baseline line" {
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"no baseline"* ]]
  [[ "$output" == *"| Function calls | 1000000 |"* ]]
  [[ "$output" == *"| Marginal instance cost | 5000 |"* ]]
  [[ "$output" == *"| Checks (aarch64-linux) | 929 |"* ]]
  [[ "$output" == *"| Checks (x86_64-linux) | 1108 |"* ]]
  [[ "$output" == *"| Checks on x86_64-linux only | 179 |"* ]]
}

@test "a bad baseline stats file or empty SHA prints no baseline; a bad baseline probe only blanks its marginal row" {
  printf 'not json' >"$BATS_TEST_TMPDIR/garbage.json"
  for bad in "$FX/empty.json" "$BATS_TEST_TMPDIR/absent.json" "$BATS_TEST_TMPDIR/garbage.json"; do
    echo "input: $bad"
    run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
      "$bad" "$FX/baseline-big.probe.json" abc1234
    [ "$status" -eq 0 ]
    [[ "$output" == *"no baseline"* ]]
    [[ "$output" == *"| Function calls | 1000000 |"* ]]

    run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
      "$FX/baseline-big.stats.json" "$bad" abc1234
    [ "$status" -eq 0 ]
    [[ "$output" == *"Baseline: \`abc1234\`"* ]]
    [[ "$output" == *"| Function calls | 1000000 | 800000 | +25.0% |"* ]]
    [[ "$output" == *"| Marginal instance cost | 5000 | n/a | n/a |"* ]]
  done

  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" ""
  [ "$status" -eq 0 ]
  [[ "$output" == *"no baseline"* ]]
}

@test "a baseline probe predating newer fields renders n/a for Checks, the x86_64-linux-only row and both test:code ratios" {
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
    "$FX/baseline-noise.stats.json" "$FX/baseline-noise.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Checks (aarch64-linux) | 929 | n/a | n/a |"* ]]
  [[ "$output" == *"| Checks on x86_64-linux only | 179 | n/a | n/a |"* ]]
  [[ "$output" == *"| Go test:code | 1.21 | n/a | n/a |"* ]]
  [[ "$output" == *"| \`cmd/a\` | 2.00 | n/a | n/a |"* ]]
  [[ "$output" == *"| bats test:code | 1.50 | n/a | n/a |"* ]]
}

@test "a partial, unreadable or missing current probe still renders, dropping or blanking only what it lacks; the home system defaults" {
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/baseline-noise.probe.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" != *"Checks ("* ]]
  [[ "$output" != *"x86_64-linux only"* ]]
  [[ "$output" == *"| Go test:code | n/a | "* ]]
  [[ "$output" == *"| bats test:code | n/a | "* ]]

  # A probe with no line counts at all, without a baseline.
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/baseline-noise.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Go test:code | n/a |"* ]]
  [[ "$output" == *"| bats test:code | n/a |"* ]]

  # A missing probe still renders the stats.
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/empty.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Function calls | 1000000 |"* ]]
  [[ "$output" == *"| Marginal instance cost | n/a |"* ]]

  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/empty.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Go test:code | n/a | "* ]]
  [[ "$output" == *"| bats test:code | n/a | "* ]]

  # The only-row label names the probe's home system, x86_64-linux when absent.
  jq '.homeSystem = "aarch64-linux"' "$FX/current.probe.json" >"$BATS_TEST_TMPDIR/home.probe.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$BATS_TEST_TMPDIR/home.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Checks on aarch64-linux only | 179 |"* ]]

  jq 'del(.homeSystem)' "$FX/current.probe.json" >"$BATS_TEST_TMPDIR/nohome.probe.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$BATS_TEST_TMPDIR/nohome.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Checks on x86_64-linux only | 179 |"* ]]
}

@test "content problems in either stats file render n/a cells or an unavailable line and exit 0" {
  # A missing field.
  printf '{"nrFunctionCalls":5}\n' >"$BATS_TEST_TMPDIR/partial.json"
  run bash "$EVAL_STATS_RENDER_SH" "$BATS_TEST_TMPDIR/partial.json" "$FX/current.probe.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| CPU time | n/a | 8.00s | n/a |"* ]]

  # A zero baseline value.
  printf '{"nrFunctionCalls":0,"cpuTime":1.0,"gc":{"heapSize":1048576}}\n' >"$BATS_TEST_TMPDIR/zero.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
    "$BATS_TEST_TMPDIR/zero.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Function calls | 1000000 | 0 | n/a |"* ]]

  # A non-object gc blanks only the Heap row.
  printf '{"nrFunctionCalls":800000,"cpuTime":8.0,"gc":"x"}\n' >"$BATS_TEST_TMPDIR/badgc.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json" \
    "$BATS_TEST_TMPDIR/badgc.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Heap | 1024.0 MiB | n/a | n/a |"* ]]
  [[ "$output" == *"| Marginal instance cost | 5000 | 4000 | +25.0% |"* ]]

  run bash "$EVAL_STATS_RENDER_SH" "$BATS_TEST_TMPDIR/badgc.json" "$FX/current.probe.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Heap | n/a | 512.0 MiB | n/a |"* ]]
  [[ "$output" == *"| Marginal instance cost | 5000 | 4000 | +25.0% |"* ]]

  # Missing current stats with a usable probe still render the marginal row.
  run bash "$EVAL_STATS_RENDER_SH" "$FX/empty.json" "$FX/current.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" != *"unavailable"* ]]
  [[ "$output" == *"| Function calls | n/a |"* ]]
  [[ "$output" == *"| Marginal instance cost | 5000 |"* ]]

  run bash "$EVAL_STATS_RENDER_SH" "$BATS_TEST_TMPDIR/absent.json" "$FX/current.probe.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"| Function calls | n/a | 800000 | n/a |"* ]]
  [[ "$output" == *"| Marginal instance cost | 5000 | 4000 | +25.0% |"* ]]

  # Current stats and probe both unusable.
  run bash "$EVAL_STATS_RENDER_SH" "$FX/empty.json" "$FX/empty.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"unavailable"* ]]

  run bash "$EVAL_STATS_RENDER_SH" "$BATS_TEST_TMPDIR/absent.json" "$BATS_TEST_TMPDIR/absent.json" \
    "$FX/baseline-big.stats.json" "$FX/baseline-big.probe.json" abc1234
  [ "$status" -eq 0 ]
  [[ "$output" == *"unavailable"* ]]
}

@test "the expired-surface line lists the probe's names, none when empty, n/a when the probe lacks it" {
  jq '.expiredSurfaces = ["A", "B"]' "$FX/current.probe.json" >"$BATS_TEST_TMPDIR/exp.probe.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$BATS_TEST_TMPDIR/exp.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *$'\nExpired removed/deprecated surfaces (2): `A`, `B`'* ]]

  jq '.expiredSurfaces = []' "$FX/current.probe.json" >"$BATS_TEST_TMPDIR/none.probe.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$BATS_TEST_TMPDIR/none.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *$'\nExpired removed/deprecated surfaces: none'* ]]

  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *$'\nExpired removed/deprecated surfaces: n/a'* ]]
}

@test "the costliest-checks line lists names and seconds in order, n/a when the probe lacks the field or carries garbage" {
  jq '.costliestChecks = [{"check": "a", "seconds": 24.6}, {"check": "b", "seconds": 3.1}]' \
    "$FX/current.probe.json" >"$BATS_TEST_TMPDIR/cc.probe.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$BATS_TEST_TMPDIR/cc.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *$'\nCostliest checks to evaluate: `a` 24.60s, `b` 3.10s'* ]]

  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *$'\nCostliest checks to evaluate: n/a'* ]]

  for bad in '"oops"' 'null' '[]' '[{"check": "a"}, 7, {"seconds": 1}]'; do
    jq --argjson v "$bad" '.costliestChecks = $v' "$FX/current.probe.json" >"$BATS_TEST_TMPDIR/bad.probe.json"
    run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$BATS_TEST_TMPDIR/bad.probe.json"
    [ "$status" -eq 0 ]
    [[ "$output" == *$'\nCostliest checks to evaluate: n/a'* ]]
  done
}

@test "the costliest-checks line leaves the other lines unchanged" {
  jq '.costliestChecks = [{"check": "c0", "seconds": 10}, {"check": "c1", "seconds": 9}]' \
    "$FX/current.probe.json" >"$BATS_TEST_TMPDIR/cc2.probe.json"
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$BATS_TEST_TMPDIR/cc2.probe.json"
  [ "$status" -eq 0 ]
  [[ "$output" == *"\`c1\` 9.00s"* ]]
  with=$(grep -v '^Costliest checks' <<<"$output")
  run bash "$EVAL_STATS_RENDER_SH" "$FX/current.stats.json" "$FX/current.probe.json"
  [ "$(grep -v '^Costliest checks' <<<"$output")" = "$with" ]
}

@test "a wrong argument count is a usage error" {
  run bash "$EVAL_STATS_RENDER_SH"
  [ "$status" -eq 2 ]
  [[ "$output" == *usage* ]]

  run bash "$EVAL_STATS_RENDER_SH" a b c
  [ "$status" -eq 2 ]
}
