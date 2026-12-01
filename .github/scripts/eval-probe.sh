#!/usr/bin/env bash
# Marginal-cost eval probe runner (issue #5860): prints the function calls of
# nix/eval-probe.nix's `one` and `two` plus the second instance's marginal cost,
# the per-system check attribute counts (`checkAttrs`), the number of checks
# only the home system evaluates (`systemIndependentChecks`) and that system
# (`homeSystem`) as JSON on stdout. The last three come from
# nix/checks/default.nix (`checkSystemSplit`). Reported, never gated; an eval
# failure is still a real failure and exits non-zero.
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

jq -n --argjson one "$one" --argjson two "$two" --argjson checks "$check_attrs" \
  --argjson si "$system_independent" --arg home "$home_system" \
  '{oneInstanceFunctionCalls: $one, twoInstancesFunctionCalls: $two, marginalFunctionCalls: ($two - $one),
    checkAttrs: $checks, systemIndependentChecks: $si, homeSystem: $home}'
