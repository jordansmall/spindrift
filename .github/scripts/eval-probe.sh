#!/usr/bin/env bash
# Marginal-cost eval probe runner (issue #5860): prints the function calls of
# nix/eval-probe.nix's `one` and `two` plus the second instance's marginal cost,
# the per-system check attribute counts (`checkAttrs`), the number of checks
# only the home system evaluates (`systemIndependentChecks`) and that system
# (`homeSystem`) as JSON on stdout. The last three come from
# nix/checks/default.nix (`checkSystemSplit`). `goLines` (per Go package
# directory) and `batsLines` count test and code lines of the git work tree at
# a local FLAKE_REF, null otherwise. `expiredSurfaces` lists the removed rows
# whose expiry release is reached (lib/removed-surfaces.nix), null only when
# the tree's evalProbe lacks the attribute. Reported, never gated; an eval
# failure is still a real failure and exits non-zero. `costliestChecks` is the
# five slowest checks of ci-partition-checks.sh's per-check times file, null
# when that file is unset, missing or holds no parseable line.
#
# usage: eval-probe.sh [FLAKE_REF]    (default ".")
set -euo pipefail

flake=${1:-.}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

system=$(nix eval --impure --raw --expr builtins.currentSystem)

calls() {
  local n=$1
  # On a clean tree the eval cache lets a later run skip evaluating the flake's
  # outputs, so `one` and `two` would pay different fixed costs.
  NIX_SHOW_STATS=1 NIX_SHOW_STATS_PATH="$tmp/$n.json" \
    nix eval --no-eval-cache --json "$flake#legacyPackages.$system.evalProbe.$n" >/dev/null
  jq -e '.nrFunctionCalls' "$tmp/$n.json"
}

one=$(calls one)
two=$(calls two)

# Spine only: counts attribute names without forcing any check.
check_attrs=$(nix eval --json "$flake#checks" \
  --apply 'cs: builtins.mapAttrs (_: c: builtins.length (builtins.attrNames c)) cs')

# Any system yields the same list.
system_independent=$(nix eval --json "$flake#legacyPackages.$system.checkSystemSplit.systemIndependent" \
  --apply builtins.length)
home_system=$(nix eval --raw "$flake#legacyPackages.$system.checkSystemSplit.home")

# Test-to-code line counts (ADR 0077). Null when the tree cannot be counted: the
# probe's other fields must survive that, so this never aborts the script.
# Go: _test.go is test, other .go is code, per package directory; testdata/ and
# vendor/ are skipped. Bats: .bats and shell under tests/ is test, shell
# elsewhere is code, so the code side is a proxy for "the bash the suite
# exercises" (every tracked .sh/.bash outside tests/), not the bats.nix wiring.
# Counts key by filename, so xargs splitting the list is safe; NUL framing keeps
# paths with spaces intact.
count_lines() {
  [ -d "$flake" ] || return 1
  git -C "$flake" rev-parse --is-inside-work-tree >/dev/null 2>&1 || return 1
  git -C "$flake" ls-files -z -- '*.go' '*.sh' '*.bash' '*.bats' |
    (cd "$flake" && xargs -0 -r awk '{ n[FILENAME]++ } END { for (f in n) print n[f] "\t" f }') |
    jq -nR '
      def sum(is_test): reduce .[] as $x ({test: 0, code: 0};
        .[if ($x | is_test) then "test" else "code" end] += $x.lines);
      def pkg: .path | if test("/") then sub("/[^/]*$"; "") else "." end;
      [inputs | split("\t") | {lines: (.[0] | tonumber), path: (.[1:] | join("\t"))}] as $files
      | {goLines: ([$files[] | select((.path | endswith(".go")) and (.path | test("(^|/)(testdata|vendor)/") | not))]
           | group_by(pkg)
           | map({key: (.[0] | pkg), value: sum(.path | endswith("_test.go"))}) | from_entries),
         batsLines: ([$files[] | select(.path | test("\\.(bats|sh|bash)$"))]
           | sum(.path | test("\\.bats$|^tests/")))}'
}
# A baseline tree from before the attribute existed must not abort the probe;
# `or null` covers only the missing attribute, so an eval error still aborts.
expired=$(nix eval --json "$flake#legacyPackages.$system.evalProbe" \
  --apply 'p: p.expiredSurfaces or null')

# Same default path as ci-partition-checks.sh, which wrote the file earlier on
# the same runner. Never aborts: the other fields must survive a bad file.
costliest_checks() {
  local times=${CI_EVAL_CHECK_TIMES:-${RUNNER_TEMP:+$RUNNER_TEMP/eval-check-times.tsv}}
  [ -n "$times" ] && [ -r "$times" ] || return 1
  jq -nR '
    [inputs | split("\t") | select(length >= 2)
     | {check: (.[1:] | join("\t")), seconds: (try (.[0] | tonumber) catch empty)}]
    | if length == 0 then null else sort_by(-.seconds) | .[:5] end' <"$times"
}

line_counts=$(count_lines) || line_counts='{"goLines": null, "batsLines": null}'
costliest=$(costliest_checks) || costliest=null

jq -n --argjson one "$one" --argjson two "$two" --argjson checks "$check_attrs" \
  --argjson si "$system_independent" --arg home "$home_system" --argjson lines "$line_counts" \
  --argjson expired "$expired" --argjson costliest "$costliest" \
  '{oneInstanceFunctionCalls: $one, twoInstancesFunctionCalls: $two, marginalFunctionCalls: ($two - $one),
    checkAttrs: $checks, systemIndependentChecks: $si, homeSystem: $home,
    expiredSurfaces: $expired, costliestChecks: $costliest} + $lines'
