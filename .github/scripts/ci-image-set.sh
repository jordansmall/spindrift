#!/usr/bin/env bash
# Prints the checks that realise an OCI image as installables for
# `nix build --stdin`, by name from the flake's `checks-image-set-names` list.
# An empty group or a name missing from checks.<system> fails the script.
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
