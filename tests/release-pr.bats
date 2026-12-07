#!/usr/bin/env bats
# Issue #8130: release-pr.sh decides whether the release PR body is rewritten
# and which manifests the check compares; a wrong branch merges a release that
# silently skips components. gh and node are stubbed (the helper's JS is
# covered by the release-body-test check).

# A PATH stub run by the interpreter running bats: a sandboxed build has no
# /usr/bin/env for an env shebang.
stub() { { printf "#!%s\n" "$BASH"; cat; } >"$STUBS/$1"; chmod +x "$STUBS/$1"; }

setup() {
  RELEASE_PR_SH="${RELEASE_PR_SH:-$BATS_TEST_DIRNAME/../.github/scripts/release-body/release-pr.sh}"
  CAPTURE="$BATS_TEST_TMPDIR/capture"
  STUBS="$BATS_TEST_TMPDIR/bin"
  mkdir -p "$CAPTURE" "$STUBS" "$BATS_TEST_TMPDIR/work"
  export CAPTURE GH_REPO=owner/repo
  export PATH="$STUBS:$PATH"
  export BODY_FILE="$BATS_TEST_TMPDIR/pr-body.md"
  export NOTES_FILE="$BATS_TEST_TMPDIR/release-notes.md"
  export NOTES_BRANCH=release-please--branches--main--release-notes
  export CHECK_STATUS=0
  export GH_TOKEN=write-scoped-token

  stub gh <<'STUB'
echo "$*" >>"$CAPTURE/gh.calls"
case "$1 $2" in
  "pr view")
    case "$*" in
      *"--json body"*) cat "$BODY_FILE" ;;
      *"--json headRefOid,baseRefName"*) echo "headsha main" ;;
    esac ;;
  "pr edit")
    while [ $# -gt 0 ]; do
      if [ "$1" = --body-file ]; then cp "$2" "$CAPTURE/edit.body"; fi
      shift
    done ;;
  "pr comment")
    while [ $# -gt 0 ]; do
      if [ "$1" = --body ]; then printf '%s' "$2" >"$CAPTURE/comment.body"; fi
      shift
    done ;;
  api*)
    case "$*" in
      *"-X PUT"*"contents/release-notes.md"*)
        printf '%s\n' "$@" >"$CAPTURE/put.args"
        while [ $# -gt 0 ]; do
          case "$1" in content=@*) cp "${1#content=@}" "$CAPTURE/put.content" ;; esac
          shift
        done ;;
      *"contents/release-notes.md?ref="*"--jq"*) echo notessha ;;
      *"contents/release-notes.md?ref="*)
        echo "$*" >"$CAPTURE/notes.ref"; cat "$NOTES_FILE" ;;
      *"/compare/"*) echo basesha ;;
      *"contents/.release-please-manifest.json?ref="*)
        all="$*"; echo "{\"ref\":\"${all##*ref=}\"}" ;;
    esac ;;
esac
STUB

  stub node <<'STUB'
echo "${GH_TOKEN-unset}" >>"$CAPTURE/node.token"
case "$2" in
  notes-branch) if grep -q 'too large to preview' "$3"; then echo "$NOTES_BRANCH"; fi ;;
  rewrite) sed 's/<name>/{name}/g' "$3" ;;
  check)
    echo "$3 $4 $5 $6" >"$CAPTURE/check.args"
    cp "$3" "$CAPTURE/check.body"
    cp "$5" "$CAPTURE/check.base"
    cp "$6" "$CAPTURE/check.head"
    if [ "$CHECK_STATUS" -ne 0 ]; then
      echo "missing: cmd/launcher" >&2
      exit "$CHECK_STATUS"
    fi ;;
esac
STUB
  cd "$BATS_TEST_TMPDIR/work" || return
}

@test "a body with no tag-like text is not edited and the check passes" {
  printf '## Notes\n- plain\n' >"$BODY_FILE"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  run grep -q "^pr edit" "$CAPTURE/gh.calls"
  [ "$status" -eq 1 ]
  [ ! -e "$CAPTURE/comment.body" ]
  [ -e "$CAPTURE/check.args" ]
}

@test "a body with an unescaped tag is edited and the check reads the rewritten body" {
  printf '## Notes\n- uses <name>\n' >"$BODY_FILE"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  grep -q '^pr edit 42 --body-file' "$CAPTURE/gh.calls"
  [ "$(cat "$CAPTURE/check.body")" = "$(cat "$CAPTURE/edit.body")" ]
}

@test "the check compares the manifest at the merge base with the one at the head" {
  printf 'plain\n' >"$BODY_FILE"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  grep -q 'compare/main\.\.\.headsha' "$CAPTURE/gh.calls"
  [ "$(cat "$CAPTURE/check.base")" = '{"ref":"basesha"}' ]
  [ "$(cat "$CAPTURE/check.head")" = '{"ref":"headsha"}' ]
  [[ "$(cat "$CAPTURE/check.args")" == *" .release-please-config.json "* ]]
}

@test "a failing check comments its error on the PR and exits non-zero" {
  printf 'plain\n' >"$BODY_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing: cmd/launcher"* ]]
  grep -q '^pr comment 42 --body' "$CAPTURE/gh.calls"
  [[ "$(cat "$CAPTURE/comment.body")" == *"missing: cmd/launcher"* ]]
}

overflow_stub() {
  printf 'This release is too large to preview in the pull request body. View the full release notes here: https://github.com/owner/repo/blob/%s/release-notes.md\n' \
    "$NOTES_BRANCH" >"$BODY_FILE"
}

@test "an overflow stub body uploads the rewritten release-notes.md to its branch, not the PR body" {
  overflow_stub
  printf '## Notes\n- uses <name>\n' >"$NOTES_FILE"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  run grep -q "^pr edit" "$CAPTURE/gh.calls"
  [ "$status" -eq 1 ]
  [[ "$(cat "$CAPTURE/notes.ref")" == *"contents/release-notes.md?ref=$NOTES_BRANCH"* ]]
  grep -qx "branch=$NOTES_BRANCH" "$CAPTURE/put.args"
  grep -qx "sha=notessha" "$CAPTURE/put.args"
  [ "$(cat "$CAPTURE/put.content")" = "$(base64 -w0 "$CAPTURE/check.body")" ]
  [ "$(cat "$CAPTURE/check.body")" = "$(printf '## Notes\n- uses {name}')" ]
}

@test "an overflow stub whose release-notes.md is already clean uploads nothing" {
  overflow_stub
  printf '## Notes\n- plain\n' >"$NOTES_FILE"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  [ ! -e "$CAPTURE/put.args" ]
  [ "$(cat "$CAPTURE/check.body")" = "$(cat "$NOTES_FILE")" ]
}

@test "a failing check on overflow notes names release-notes.md and its branch" {
  overflow_stub
  printf 'plain\n' >"$NOTES_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$(cat "$CAPTURE/comment.body")" == *"release-notes.md"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" == *"$NOTES_BRANCH"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" == *"<tag>"* ]]
}

@test "a failing check on a plain body names the PR body" {
  printf 'plain\n' >"$BODY_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$(cat "$CAPTURE/comment.body")" == *"PR body"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" != *"release-notes.md"* ]]
}

@test "node never sees the write-scoped GH_TOKEN" {
  printf 'plain\n' >"$BODY_FILE"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  [ -s "$CAPTURE/node.token" ]
  run grep -v '^unset$' "$CAPTURE/node.token"
  [ "$status" -eq 1 ]
}
