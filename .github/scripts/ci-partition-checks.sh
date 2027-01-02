#!/usr/bin/env bash
# Prints the image set or the main set of checks.<system> as installables for
# `nix build --stdin`: a check is in the image set when its build-time
# requisites include an image derivation.
# usage: ci-partition-checks.sh SYSTEM image|main [FLAKE_REF]    (default ".")
set -euo pipefail

usage() {
  echo "usage: ci-partition-checks.sh SYSTEM image|main [FLAKE_REF]" >&2
  exit 2
}

{ [ $# -ge 2 ] && [ $# -le 3 ]; } || usage
system=$1
set_name=$2
flake=${3:-.}
case $set_name in image | main) ;; *) usage ;; esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

workers=${CI_PARTITION_WORKERS:-2}
times_out=${CI_EVAL_CHECK_TIMES:-${RUNNER_TEMP:+$RUNNER_TEMP/eval-check-times.tsv}}

# With one worker the gap between consecutive rows is that check's eval cost;
# with more, rows overlap. The first row's gap is startup, so it is skipped.
stamp() {
  local line
  while IFS= read -r line || [ -n "$line" ]; do
    printf '%s\n' "$line"
    # Timing is report-only (ADR 0077): a failed write must not fail the step.
    { printf '%s\n' "$EPOCHREALTIME" >>"$tmp/stamps"; } 2>/dev/null || :
  done
}

# 12288 MiB matches nix/gate.sh's per-worker ceiling: one worker reaches ~10 GB
# over the whole check set; a lower ceiling forces restarts that re-pay
# shared fixtures.
run_eval_jobs() {
  nix-eval-jobs --flake "$flake#checks.$system" --workers "$workers" \
    --max-memory-size 12288
}

if [ -n "$times_out" ] && [ "$workers" = 1 ]; then
  run_eval_jobs | stamp >"$tmp/jobs"
  # Reported, never gated (ADR 0077): a failure here must not fail the script.
  # A short stamps file would pair gaps with the wrong checks: record nothing.
  {
    [ "$(wc -l <"$tmp/stamps")" -eq "$(wc -l <"$tmp/jobs")" ] &&
      jq -r '.attr' "$tmp/jobs" | tail -n +2 >"$tmp/attrs" &&
      awk 'NR > 1 { printf "%.2f\n", $1 - p } { p = $1 }' "$tmp/stamps" |
      paste -d'\t' - "$tmp/attrs" >"$tmp/times" &&
      cp "$tmp/times" "$times_out"
  } 2>/dev/null || :
else
  run_eval_jobs >"$tmp/jobs"
fi

errors=$(jq -r 'select(has("error")) | "ci-partition-checks: eval error in \(.attr): \(.error)"' "$tmp/jobs")
if [ -n "$errors" ]; then
  printf '%s\n' "$errors" >&2
  exit 1
fi

# `<name>-customisation-layer` (nixpkgs dockerTools) marks a layered image. A
# plain `dockerTools.buildImage` has no such layer and would land in main;
# lib/ uses only the layered builders.
jq -r '.drvPath' "$tmp/jobs" |
  xargs -r nix-store --query --requisites |
  { grep -E -- '-customisation-layer\.drv$' || [ $? -eq 1 ]; } |
  sort -u >"$tmp/layers"

: >"$tmp/dependents"
if [ -s "$tmp/layers" ]; then
  mapfile -t layers <"$tmp/layers"
  nix-store --query --referrers-closure "${layers[@]}" >"$tmp/dependents"
fi

partition() {
  jq -r '[.attr, .drvPath] | @tsv' "$tmp/jobs" |
    prefix="$flake#checks.$system." awk -F'\t' -v set="$1" -v deps="$tmp/dependents" '
      BEGIN { while ((getline d < deps) > 0) dep[d] }
      (($2 in dep) ? "image" : "main") == set { print ENVIRON["prefix"] $1 }
    ' |
    sort
}

if [ -n "${CI_PARTITION_EXPECT_IMAGE:-}" ]; then
  partition image >"$tmp/image"
  sort "$CI_PARTITION_EXPECT_IMAGE" >"$tmp/expect"
  comm -23 "$tmp/image" "$tmp/expect" | sed 's/^/ci-partition-checks: in the image set but not the group: /' >"$tmp/drift"
  comm -13 "$tmp/image" "$tmp/expect" | sed 's/^/ci-partition-checks: in the group but not the image set: /' >>"$tmp/drift"
  if [ -s "$tmp/drift" ]; then
    cat "$tmp/drift" >&2
    echo "ci-partition-checks: the expected image group ($CI_PARTITION_EXPECT_IMAGE) differs from the closure image set" >&2
    exit 1
  fi
fi

if [ "$set_name" = image ] && [ -f "$tmp/image" ]; then
  cat "$tmp/image"
else
  partition "$set_name"
fi
