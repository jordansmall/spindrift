#!/usr/bin/env bash
# Classifies a PR diff for CI (issue #5155). Reads `git diff --name-status -M`
# on stdin and prints `docs` when every path is on the docs allowlist,
# `connector` when the rest are all Connector paths, else `code`. A `docs`
# or `connector` verdict skips CI's heavy matrix, so anything unrecognised falls
# to `code`.
#
# The allowlist is docs/**, root *.md, and the release-please manifest.
# Prompt templates and skills are prompt inputs and never qualify. Adding,
# deleting, renaming, or copying an ADR counts as code: checks resolve ADRs
# by filename, outside the docs lane's reach.
#
# Given the diff's two revisions as `$1 $2`, a modified .go or .nix file whose
# edit is comment-only also qualifies (issue #5158): its comment-free Go token
# stream (ci-go-tokens.go) or `nix-instantiate --parse` output is unchanged,
# no changed line carries a directive or marker, and no check outside the
# docs lane reads its text (ci-comment-readers). Anything that fails to parse
# or build is code.
#
# A Connector path is connectors/<name>/**, <name> matching [a-z0-9][a-z0-9_-]*,
# and connectors/<name>/flake.nix exists at the new revision. Git's quoted form
# of a path ("connectors/...") counts too. Without revisions nothing
# qualifies. So a deleted or renamed-away Connector is core, and the full
# matrix checks what still references it. A Connector path is judged before
# the docs and comment-only exemptions, so no edit under it is ever docs: the
# connector-escape guard reads its Nix text. Any other path under connectors/
# is core, hence code. Connector and docs paths only give `connector`; one
# core path gives `code`. The Connector of a connectorHosted Driver (the list
# in lib/drivers/default.nix at the new revision) is core too: every Consumer's
# harness evaluates it. An unreadable list makes every Connector core.
#
# `--connectors OLD NEW` instead prints the sorted, unique Connector names any
# path in the diff touches (both sides of a rename or copy) as a JSON array,
# core paths or not. The name regex makes plain quoting safe, so no jq. A path
# matching ci-connector-contract (the SDK, canonical types, Host calls) selects
# every Connector with a flake.nix at NEW instead, since each one depends on it.
# A path under cmd/launcher/internal/{forge,driver}/<name>/ selects <name> too
# (when it has a flake.nix at NEW): the subflake's conformance test runs that
# core package. Plain classify mode still treats it as core, hence code.
# A Connector template is selected as its path, templates/connector-<kind>
# (when that directory exists at NEW), which connector-dev generates and checks
# under two names (issue #7421). A path under it selects it; so does the
# generator (nix/new-connector.{sh,nix}) and a contract path, which select
# every such template. Plain classify mode treats all of these as code.
#
# `--connectors --all NEW` reads no diff and prints what a contract path
# selects at NEW: every Connector and every template. A push to main has no
# diff to select from, so this is its net under a selection miss (issue #7996).
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
mode=classify
all=0
if [ "${1:-}" = --connectors ]; then
  mode=connectors
  shift
  if [ "${1:-}" = --all ]; then
    all=1
    set -- "" "${2:-}"
  fi
fi
old_rev=${1:-}
new_rev=${2:-}

# Comments a tool reads: Go directives (`//go:build`, `//line`, `//export`,
# `//nolint:x`), linter and shellcheck suppressions, and the generated-block
# markers nix/checks splices between.
functional_re='//[a-z0-9]+:[a-z0-9]|//(line|export|extern) |\+build|nolint|shellcheck|GENERATED|DO NOT EDIT'

is_docs_path() {
  case $1 in
    docs/*) return 0 ;;
    */*) return 1 ;;
    *.md | .release-please-manifest.json) return 0 ;;
    *) return 1 ;;
  esac
}

# Succeeds when connectors/$1/flake.nix exists at the new revision; caches per name.
declare -A has_flake=()
connector_name_re='[a-z0-9][a-z0-9_-]*'
flake_at_new() {
  [ -n "$new_rev" ] || return 1
  if [ -z "${has_flake[$1]:-}" ]; then
    if git cat-file -e "$new_rev:connectors/$1/flake.nix" 2>/dev/null; then
      has_flake[$1]=1
    else
      has_flake[$1]=0
    fi
  fi
  [ "${has_flake[$1]}" = 1 ]
}

# Sets connector_name for a Connector path; fails for any other path. Sets a
# global, not stdout: a command substitution's subshell would drop
# flake_at_new's per-name cache.
connector_of() {
  [[ $1 =~ ^\"?connectors/($connector_name_re)/. ]] || return 1
  connector_name=${BASH_REMATCH[1]}
  flake_at_new "$connector_name"
}

# Fills hosted from the `connectorHosted = [ ... ];` literal in
# lib/drivers/default.nix at the new revision, either on one line or in
# nixfmt's form (one quoted name per line, closed by a `];` line). hosted_ok
# stays 0 (fail closed) when the list is missing, repeated, unterminated, or
# anything but quoted names.
declare -A hosted=()
hosted_loaded=0
hosted_ok=0
load_hosted() {
  [ "$hosted_loaded" -eq 0 ] || return 0
  hosted_loaded=1
  local src line body name closed=0
  local open_re='^[[:space:]]*connectorHosted = \['
  local line_re="$open_re(.*)\\];[[:space:]]*\$"
  local close_re='^[[:space:]]*\];[[:space:]]*$'
  local body_re="^([[:space:]]*\"$connector_name_re\")*[[:space:]]*\$"
  src=$(git show "$new_rev:lib/drivers/default.nix" 2>/dev/null) || return 0
  [ "$(grep -cE "$open_re" <<<"$src")" -eq 1 ] || return 0
  line=$(grep -E "$open_re" <<<"$src")
  if [[ $line =~ $line_re ]]; then
    body=${BASH_REMATCH[1]}
  else
    [[ $line =~ ${open_re}[[:space:]]*$ ]] || return 0
    body=
    while IFS= read -r line; do
      if [[ $line =~ $close_re ]]; then
        closed=1
        break
      fi
      body+=" $line"
    done < <(sed -nE "/$open_re/,\$p" <<<"$src" | tail -n +2)
    [ "$closed" -eq 1 ] || return 0
  fi
  [[ $body =~ $body_re ]] || return 0
  body=${body//\"/ }
  for name in $body; do hosted[$name]=1; done
  hosted_ok=1
}

# Whether the Connector in connector_name is core's to evaluate.
connector_is_core() {
  load_hosted
  [ "$hosted_ok" -eq 0 ] || [ -n "${hosted[$connector_name]:-}" ]
}

# Sets paths to the paths a name-status line touches; fails on an unknown
# status letter.
diff_paths() {
  case $1 in
    M | T | A | D) paths=("$2") ;;
    R[0-9]* | C[0-9]*) paths=("$2" "${3:-}") ;;
    *) return 1 ;;
  esac
}

# Whether path $2 matches a glob listed in the file $1 beside this script.
matches_globs() {
  local glob
  while IFS= read -r glob; do
    case $glob in '' | '#'*) continue ;; esac
    # shellcheck disable=SC2053 # the glob is meant to match
    [[ $2 == $glob ]] && return 0
  done <"$script_dir/$1"
  return 1
}

is_comment_reader() { matches_globs ci-comment-readers "$1"; }

work=
cleanup() { [ -z "$work" ] || rm -rf "$work"; }
trap cleanup EXIT

# Builds the helper once, in this shell: source_key runs in a subshell.
build_go_tokens() {
  [ -z "$work" ] || return 0
  work=$(mktemp -d)
  GOWORK=off GOTOOLCHAIN=local go build -o "$work/ci-go-tokens" "$script_dir/ci-go-tokens.go" >&2
}

source_key() {
  case $2 in
    *.go) git show "$1:$2" | "$work/ci-go-tokens" ;;
    # Relative paths parse to absolute ones against the cwd, the same for
    # both revisions.
    *.nix) git show "$1:$2" | nix-instantiate --store dummy:// --parse - 2>/dev/null ;;
  esac
}

is_comment_only() {
  local path=$1 old new diff
  [ -n "$old_rev" ] && [ -n "$new_rev" ] || return 1
  case $path in *.go | *.nix) ;; *) return 1 ;; esac
  ! is_comment_reader "$path" || return 1
  if [[ $path == *.go ]]; then build_go_tokens || return 1; fi
  old=$(source_key "$old_rev" "$path") || return 1
  new=$(source_key "$new_rev" "$path") || return 1
  [ "$old" = "$new" ] || return 1
  diff=$(git diff -U0 --no-color "$old_rev" "$new_rev" -- "$path") || return 1
  # One grep on a captured string: `grep -q` quitting early inside a
  # pipeline SIGPIPEs its upstream, and pipefail turns that into a miss.
  # The ---/+++ header lines are matched too, which only fails closed.
  ! grep -qE "^[-+].*($functional_re)" <<<"$diff"
}

# The generator's sources: an edit rebuilds every scaffold.
is_generator_path() {
  case $1 in nix/new-connector.sh | nix/new-connector.nix) return 0 ;; *) return 1 ;; esac
}

if [ "$mode" = connectors ]; then
  names=()
  contract=$all
  generator=0
  if [ "$all" -eq 1 ]; then exec </dev/null; fi
  # Connector templates at NEW, keyed by their templates/connector-<kind> path.
  declare -A templates=()
  if [ -n "$new_rev" ]; then
    # Captured first, as with the contract's listing below.
    tdirs=$(git ls-tree --full-tree -d --name-only "$new_rev" templates/)
    while IFS= read -r dir; do
      if [[ $dir =~ ^templates/connector-$connector_name_re$ ]]; then templates[$dir]=1; fi
    done <<<"$tdirs"
  fi
  # Without revisions there is no set file to read, so the glob never runs.
  scan_contract=0
  if [ -n "$new_rev" ]; then scan_contract=1; fi
  while IFS=$'\t' read -r status path new_path; do
    diff_paths "$status" "$path" "${new_path:-}" || continue
    for p in "${paths[@]}"; do
      if connector_of "$p"; then
        names+=("$connector_name")
      # Keys on the directory name only: a forge and a driver sharing a name
      # would both select that Connector (no such pair exists today).
      elif [[ $p =~ ^\"?cmd/launcher/internal/(forge|driver)/($connector_name_re)/. ]] &&
        flake_at_new "${BASH_REMATCH[2]}"; then
        names+=("${BASH_REMATCH[2]}")
      elif [[ $p =~ ^\"?(templates/connector-$connector_name_re)/. ]] &&
        [ -n "${templates[${BASH_REMATCH[1]}]:-}" ]; then
        names+=("${BASH_REMATCH[1]}")
      elif is_generator_path "${p#\"}"; then
        generator=1
      fi
      # A git-quoted path loses its leading quote so the globs still anchor.
      if [ "$scan_contract" -eq 1 ] && matches_globs ci-connector-contract "${p#\"}"; then contract=1; fi
    done
  done
  if [ "$contract" -eq 1 ]; then
    names=()
    # Captured first: inside a process substitution a failed listing (an
    # unfetched NEW) is ignored and prints [], skipping every Connector leg.
    dirs=$(git ls-tree --full-tree -d --name-only "$new_rev" connectors/)
    while IFS= read -r dir; do
      # connector_of matches a path inside a Connector dir, so name a child.
      if connector_of "$dir/x"; then names+=("$connector_name"); fi
    done <<<"$dirs"
  fi
  if [ "$contract" -eq 1 ] || [ "$generator" -eq 1 ]; then
    if [ "${#templates[@]}" -gt 0 ]; then names+=("${!templates[@]}"); fi
  fi
  out=
  if [ "${#names[@]}" -gt 0 ]; then
    while IFS= read -r name; do out+=${out:+,}\"$name\"; done < <(printf '%s\n' "${names[@]}" | sort -u)
  fi
  echo "[$out]"
  exit 0
fi

seen=0
connector_seen=0
while IFS=$'\t' read -r status path new_path; do
  [ -n "$status" ] || continue
  seen=1
  if ! diff_paths "$status" "$path" "${new_path:-}"; then
    echo code
    exit 0
  fi
  for p in "${paths[@]}"; do
    if connector_of "$p"; then
      if connector_is_core; then
        echo code
        exit 0
      fi
      connector_seen=1
      continue
    fi
    if [ -n "$p" ] && is_docs_path "$p"; then
      if [ "$status" != M ] && [ "$status" != T ] && [[ $p == docs/adr/* ]]; then
        echo code
        exit 0
      fi
      continue
    fi
    if [ "$status" = M ] && is_comment_only "$p"; then
      continue
    fi
    echo code
    exit 0
  done
done

if [ "$seen" -eq 0 ]; then
  echo code
elif [ "$connector_seen" -eq 1 ]; then
  echo connector
else
  echo docs
fi
