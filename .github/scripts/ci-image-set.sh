#!/usr/bin/env bash
# Image check group (issue #7724): prints the checks that realise an OCI image
# as installables for `nix build --stdin`, read by name from the flake's
# `checks-image-set-names` list (imageSetCheckNames in nix/checks/default.nix).
# It reads only the checkset's attribute names, skipping the closure partition.
# The output has the same installable format as ci-partition-checks.sh's image
# set, so the two diff directly. An empty group, or a listed name missing from
# checks.<system>, fails the script so a stale list cannot silently shrink the
# image job.
#
# usage: ci-image-set.sh SYSTEM [FLAKE_REF]    (default ".")
set -euo pipefail

usage() {
  echo "usage: ci-image-set.sh SYSTEM [FLAKE_REF]" >&2
  exit 2
}

{ [ $# -ge 1 ] && [ $# -le 2 ]; } || usage
system=$1
flake=${2:-.}

group=$(nix eval --json "$flake#legacyPackages.$system.checks-image-set-names")
available=$(nix eval --json "$flake#checks.$system" --apply builtins.attrNames)

if [ "$(jq 'length' <<<"$group")" -eq 0 ]; then
  echo "ci-image-set: the image check group for $system is empty" >&2
  exit 1
fi

missing=$(jq -r --argjson have "$available" '.[] | select(. as $n | $have | index($n) | not)' <<<"$group")
if [ -n "$missing" ]; then
  echo "ci-image-set: checks.$system lacks listed image checks: $(tr '\n' ' ' <<<"$missing")" >&2
  exit 1
fi

jq -r --arg prefix "$flake#checks.$system." '.[] | $prefix + .' <<<"$group" | sort
