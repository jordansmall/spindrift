#!/usr/bin/env bash
# Build or check a Connector subflake against the LOCAL core tree:
# `connector-dev <connector> <nix-args...>`. The lock is never written, so the
# Connector's pinned core is never fetched. A bare <connector> resolves to
# connectors/<name>, never a cwd-relative directory. The override flags must
# precede the first `--`/`-c`/`--command`: nix hands the rest to the program.
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "usage: connector-dev <connector> <nix-args...>" >&2
  exit 2
fi
connector="$1"
shift

root="$(git rev-parse --show-toplevel 2>/dev/null)" || root=
if [ -z "$root" ] || [ ! -f "$root/core/flake.nix" ]; then
  echo "connector-dev: run from a spindrift checkout (no core/flake.nix found)" >&2
  exit 1
fi

case "$connector" in
  */* | . | ..) dir="$connector" ;;
  *) dir="$root/connectors/$connector" ;;
esac
if [ -d "$dir" ]; then
  dir="$(cd "$dir" && pwd -P)"
fi
if [ ! -f "$dir/flake.nix" ]; then
  available=()
  for f in "$root"/connectors/*/flake.nix; do
    [ -f "$f" ] && available+=("$(basename "$(dirname "$f")")")
  done
  echo "connector-dev: no Connector '$connector' (no flake.nix at $dir)" >&2
  echo "available Connectors: ${available[*]:-none}" >&2
  echo "pass a Connector directory (containing /) to use one outside connectors/" >&2
  exit 1
fi

override=(--override-input core "git+file://$root?dir=core" --no-write-lock-file)
args=()
injected=
for a in "$@"; do
  if [ -z "$injected" ] && { [ "$a" = "--" ] || [ "$a" = "-c" ] || [ "$a" = "--command" ]; }; then
    args+=("${override[@]}")
    injected=1
  fi
  args+=("$a")
done
[ -n "$injected" ] || args+=("${override[@]}")

# A Connector template is checked under generated names so that more than its
# placeholder name is exercised: it is generated under two distinct non-core
# names and the same nix args run in each; both always run so one CI log shows
# both failures.
case "$dir" in
  "$root"/templates/connector-*)
    kind="${dir##*/connector-}"
    gen="$(mktemp -d)"
    trap 'rm -rf "$gen"' EXIT
    rc=0
    for name in acme zeta; do
      new-connector "$kind" "$name" "$gen/$name"
      (cd "$gen/$name" && nix "${args[@]}") || rc=1
    done
    exit "$rc"
    ;;
esac

cd "$dir"
exec nix "${args[@]}"
