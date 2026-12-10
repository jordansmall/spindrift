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
  export COMMENTS_FILE="$BATS_TEST_TMPDIR/comments.json"
  export GH_TOKEN=write-scoped-token
  export GITHUB_SERVER_URL=https://github.com GITHUB_RUN_ID=777 GITHUB_RUN_ATTEMPT=2
  export RUN_URL=https://github.com/owner/repo/actions/runs/777/attempts/2

  stub gh <<'STUB'
echo "$*" >>"$CAPTURE/gh.calls"
case "$1 $2" in
  "pr view")
    case "$*" in
      *"--json body"*) cat "$BODY_FILE" ;;
      *"--json state,"*) echo "${PR_STATE:-OPEN} headsha main mergesha ${PR_PENDING:-false}" ;;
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
      *"-X PATCH"*"issues/comments/"*)
        echo "$*" >"$CAPTURE/patch.call"
        while [ $# -gt 0 ]; do
          case "$1" in body=*) printf '%s' "${1#body=}" >"$CAPTURE/patch.body" ;; esac
          shift
        done ;;
      # Run the script's real --jq program over the raw comments array.
      *"issues/42/comments"*)
        prog=
        while [ $# -gt 0 ]; do
          if [ "$1" = --jq ]; then prog=$2; fi
          shift
        done
        if [ -e "$COMMENTS_FILE" ]; then jq -r "$prog" "$COMMENTS_FILE"; fi ;;
      *"/compare/"*) echo basesha ;;
      *"/commits/"*) printf '%s\n' "$*" >"$CAPTURE/commit.call"; echo parentsha ;;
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

@test "a merged PR compares the manifest at the merge commit with its first parent" {
  printf 'plain\n' >"$BODY_FILE"
  PR_STATE=MERGED PR_PENDING=true run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  grep -q '/commits/mergesha ' "$CAPTURE/commit.call"
  run grep -q '/compare/' "$CAPTURE/gh.calls"
  [ "$status" -eq 1 ]
  [ "$(cat "$CAPTURE/check.base")" = '{"ref":"parentsha"}' ]
  [ "$(cat "$CAPTURE/check.head")" = '{"ref":"mergesha"}' ]
}

@test "a failing check comments its error on the PR and exits non-zero" {
  printf 'plain\n' >"$BODY_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$output" == *"missing: cmd/launcher"* ]]
  grep -q '^pr comment 42 --body' "$CAPTURE/gh.calls"
  [[ "$(cat "$CAPTURE/comment.body")" == *"missing: cmd/launcher"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" == *"$RUN_URL"* ]]
}

@test "a failing check on a merged PR says no release is cut, not to fix before merging" {
  printf 'plain\n' >"$BODY_FILE"
  PR_STATE=MERGED PR_PENDING=true CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$(cat "$CAPTURE/comment.body")" == *"No release is cut"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" == *"re-run"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" != *"merging"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" != *"COMMIT_OVERRIDE"* ]]
}

@test "a failing check on an unmerged release PR names the commit-override route" {
  printf 'plain\n' >"$BODY_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$(cat "$CAPTURE/comment.body")" == *"BEGIN_COMMIT_OVERRIDE"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" == *"END_COMMIT_OVERRIDE"* ]]
}

@test "a merged PR already released (no pending label) is left alone" {
  printf '## Notes\n- uses <name>\n' >"$BODY_FILE"
  PR_STATE=MERGED PR_PENDING=false CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  run grep -q "^pr edit" "$CAPTURE/gh.calls"
  [ "$status" -eq 1 ]
  no_comment_calls
  [ ! -e "$CAPTURE/check.args" ]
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
  [[ "$(cat "$CAPTURE/comment.body")" == *"BEGIN_COMMIT_OVERRIDE"* ]]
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

MARKER=$(sed -n "s/^marker='\(.*\)'\$/\1/p" "${RELEASE_PR_SH:-$BATS_TEST_DIRNAME/../.github/scripts/release-body/release-pr.sh}")
[ -n "$MARKER" ] || { echo 'release-pr.sh has no marker= line' >&2; exit 1; }

# Append a raw issue comment (id, user type, body) to the PR's comments.
add_comment() {
  local all='[]'
  if [ -e "$COMMENTS_FILE" ]; then all=$(cat "$COMMENTS_FILE"); fi
  jq -c --argjson id "$1" --arg type "$2" --arg body "$3" \
    '. + [{id: $id, body: $body, user: {type: $type}}]' <<<"$all" >"$COMMENTS_FILE"
}
# The sticky comment alone, Bot-authored; replaces any earlier comments.
existing_comment() { rm -f "$COMMENTS_FILE"; add_comment "$1" Bot "$2"; }

no_comment_calls() {
  [ ! -e "$CAPTURE/comment.body" ]
  [ ! -e "$CAPTURE/patch.call" ]
}

@test "a first failing check posts one marked comment" {
  printf 'plain\n' >"$BODY_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [ ! -e "$CAPTURE/patch.call" ]
  [ "$(grep -c '^pr comment' "$CAPTURE/gh.calls")" -eq 1 ]
  [ "$(head -n1 "$CAPTURE/comment.body")" = "$MARKER" ]
  [[ "$(cat "$CAPTURE/comment.body")" == *"missing: cmd/launcher"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" == *"re-runs this check"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" != *"release-notes.md"* ]]
}

@test "a failing check on overflow notes says an edit to release-notes.md does not re-run it" {
  overflow_stub
  printf 'plain\n' >"$NOTES_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$(cat "$CAPTURE/comment.body")" == *"does not re-run"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" != *"re-runs this check"* ]]
}

@test "a failing check with a different marked comment edits it in place" {
  printf 'plain\n' >"$BODY_FILE"
  existing_comment 77 "$MARKER
older mismatch"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [[ "$(cat "$CAPTURE/patch.call")" == *"-X PATCH repos/owner/repo/issues/comments/77 "* ]]
  [[ "$(cat "$CAPTURE/patch.body")" == "$MARKER"*"missing: cmd/launcher"* ]]
  [ ! -e "$CAPTURE/comment.body" ]
}

@test "a marker in a human's comment is not the sticky comment" {
  printf 'plain\n' >"$BODY_FILE"
  add_comment 66 User "$MARKER
planted"
  add_comment 67 Bot "an unmarked bot comment"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [ ! -e "$CAPTURE/patch.call" ]
  [ "$(grep -c '^pr comment' "$CAPTURE/gh.calls")" -eq 1 ]
}

@test "with several marked bot comments only the first is edited" {
  printf 'plain\n' >"$BODY_FILE"
  add_comment 77 Bot "$MARKER
first"
  add_comment 78 Bot "$MARKER
second"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  [ "$(grep -c 'issues/comments/' "$CAPTURE/gh.calls")" -eq 1 ]
  [[ "$(cat "$CAPTURE/patch.call")" == *"issues/comments/77 "* ]]
  [ ! -e "$CAPTURE/comment.body" ]
}

@test "a repeated identical failure writes nothing" {
  printf 'plain\n' >"$BODY_FILE"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  existing_comment 77 "$(cat "$CAPTURE/comment.body")"
  rm "$CAPTURE/comment.body"
  CHECK_STATUS=1 run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 1 ]
  no_comment_calls
}

@test "a passing check resolves an existing marked comment" {
  printf 'plain\n' >"$BODY_FILE"
  existing_comment 77 "$MARKER
older mismatch"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  [[ "$(cat "$CAPTURE/patch.call")" == *"issues/comments/77 "* ]]
  [[ "$(cat "$CAPTURE/patch.body")" == "$MARKER"*"the PR body now match the components the manifest bumps."* ]]
  [ ! -e "$CAPTURE/comment.body" ]
}

@test "a passing check with an already-resolved comment writes nothing" {
  printf 'plain\n' >"$BODY_FILE"
  existing_comment 77 "$MARKER
older mismatch"
  run bash "$RELEASE_PR_SH" 42
  existing_comment 77 "$(cat "$CAPTURE/patch.body")"
  rm "$CAPTURE/patch.body" "$CAPTURE/patch.call"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  no_comment_calls
}

@test "a passing check with no marked comment makes no comment calls" {
  printf 'plain\n' >"$BODY_FILE"
  run bash "$RELEASE_PR_SH" 42
  [ "$status" -eq 0 ]
  no_comment_calls
}

@test "--failed with no marked comment posts one naming the run" {
  run bash "$RELEASE_PR_SH" --failed 42
  [ "$status" -eq 0 ]
  [ "$(grep -c '^pr comment 42 --body' "$CAPTURE/gh.calls")" -eq 1 ]
  [ "$(head -n1 "$CAPTURE/comment.body")" = "$MARKER" ]
  [[ "$(cat "$CAPTURE/comment.body")" == *"$RUN_URL"* ]]
  [[ "$(cat "$CAPTURE/comment.body")" == *"unchecked"* ]]
  run grep -q '^pr view' "$CAPTURE/gh.calls"
  [ "$status" -eq 1 ]
  [ ! -e "$CAPTURE/node.token" ]
}

@test "--failed leaves a marked comment that already names this run alone" {
  existing_comment 77 "$MARKER
detailed mismatch from $RUN_URL"
  run bash "$RELEASE_PR_SH" --failed 42
  [ "$status" -eq 0 ]
  no_comment_calls
}

@test "--failed overwrites a marked comment that names a different run" {
  existing_comment 77 "$MARKER
mismatch from https://github.com/owner/repo/actions/runs/700/attempts/1"
  run bash "$RELEASE_PR_SH" --failed 42
  [ "$status" -eq 0 ]
  [[ "$(cat "$CAPTURE/patch.call")" == *"issues/comments/77 "* ]]
  [[ "$(cat "$CAPTURE/patch.body")" == "$MARKER"*"$RUN_URL"* ]]
  [ ! -e "$CAPTURE/comment.body" ]
}

@test "--failed is not suppressed by a human's marked comment naming this run" {
  add_comment 66 User "$MARKER
planted $RUN_URL"
  run bash "$RELEASE_PR_SH" --failed 42
  [ "$status" -eq 0 ]
  [ ! -e "$CAPTURE/patch.call" ]
  [ "$(grep -c '^pr comment' "$CAPTURE/gh.calls")" -eq 1 ]
}
