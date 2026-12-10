#!/usr/bin/env bash
# Usage: release-pr.sh <pr-number>
#        release-pr.sh --failed <pr-number>
# Env: GH_TOKEN, GH_REPO; GITHUB_SERVER_URL, GITHUB_RUN_ID, GITHUB_RUN_ATTEMPT name the
# workflow run in comments (Actions sets them; a local run omits the link). Run from the
# repo root with the helper's npm deps installed; --failed needs only gh and jq.
# --failed is for the workflow's failure step: it leaves a comment when the run died
# before the check could report, and keeps the check's own comment if it already did.
set -euo pipefail

failed=false
if [ "$1" = --failed ]; then failed=true; shift; fi
pr=$1
dir=$(dirname "$0")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# GH_TOKEN is write-scoped and node loads npm code, so node runs without it.
rb() ( unset GH_TOKEN; node "$dir/release-body.js" "$@" )
raw() { gh api -H 'Accept: application/vnd.github.raw' "repos/$GH_REPO/contents/$1?ref=$2"; }

run_url=
if [ -n "${GITHUB_RUN_ID:-}" ]; then
  run_url="${GITHUB_SERVER_URL:-https://github.com}/$GH_REPO/actions/runs/$GITHUB_RUN_ID/attempts/${GITHUB_RUN_ATTEMPT:-1}"
fi

marker='<!-- spindrift-release-body-check -->'
# One sticky comment per PR. Bot-only: otherwise anyone could plant the marker
# in their own comment and have the App rewrite or suppress it. Only the first
# marked comment is kept.
existing=$(gh api --paginate "repos/$GH_REPO/issues/$pr/comments" --jq \
  ".[] | select(.user.type == \"Bot\" and (.body | startswith(\"$marker\"))) | {id, body} | tojson")
existing=${existing%%$'\n'*}
existing_body() { jq -r .body <<<"$existing"; }
# Edit the sticky comment in place; open one only when there is a failure to report.
report() {
  local body=$1 outcome=$2
  if [ -n "$existing" ]; then
    [ "$(existing_body)" = "$body" ] && return
    gh api -X PATCH "repos/$GH_REPO/issues/comments/$(jq -r .id <<<"$existing")" -f body="$body"
  elif [ "$outcome" = fail ]; then
    gh pr comment "$pr" --body "$body"
  fi
}

if $failed; then
  if [ -n "$run_url" ] && [ -n "$existing" ] && [[ "$(existing_body)" == *"$run_url"* ]]; then
    exit 0
  fi
  report "$marker
The Release Please run${run_url:+ $run_url} failed before it finished, so this PR's release notes may be unchecked. Until a run passes, don't merge an open release PR, and a merged one is not released: see the run log, fix the cause and re-run." fail
  exit 0
fi

read -r state pr_head base_ref merge pending < <(gh pr view "$pr" --json state,labels,headRefOid,baseRefName,mergeCommit \
  --jq '[.state, .headRefOid, .baseRefName, (.mergeCommit.oid // "-"), (any(.labels[]; .name == "autorelease: pending"))] | join(" ")')
# An edit run on a merged PR that release-please already tagged has nothing left to check.
if [ "$state" = MERGED ] && [ "$pending" != true ]; then exit 0; fi

gh pr view "$pr" --json body --jq .body >"$tmp/body.md"
# Past release-please's body limit the PR body is a stub, and the notes it parses
# at release time live in release-notes.md on a branch it recreates every run.
branch=$(rb notes-branch "$tmp/body.md")
if [ -n "$branch" ]; then
  where="\`release-notes.md\` on branch \`$branch\`"
  sha=$(gh api "repos/$GH_REPO/contents/release-notes.md?ref=$branch" --jq .sha)
  raw release-notes.md "$branch" >"$tmp/notes.md"
  save() {
    # Read from a file: base64 of large notes exceeds the single-argument limit.
    base64 -w0 "$tmp/fixed.md" >"$tmp/fixed.b64"
    gh api -X PUT "repos/$GH_REPO/contents/release-notes.md" \
      -f message="chore: escape tag-like text in release notes" \
      -f branch="$branch" -f sha="$sha" -F content=@"$tmp/fixed.b64"
  }
else
  where="the PR body"
  cp "$tmp/body.md" "$tmp/notes.md"
  save() { gh pr edit "$pr" --body-file "$tmp/fixed.md"; }
fi

rb rewrite "$tmp/notes.md" >"$tmp/fixed.md"
# release-please regenerates the notes on every run, so the rewrite reapplies each time.
if ! cmp -s "$tmp/notes.md" "$tmp/fixed.md"; then
  save
fi

if [ "$state" = MERGED ]; then
  # A merge-commit merge leaves the PR head an ancestor of main, so merge_base(main, head)
  # is the head itself and the bump set empty. For a single-commit release PR the merge
  # commit's first parent is main before the merge, whichever merge method landed it,
  # and its tree carries the bumped manifest.
  merged=true
  tip=$merge
  base=$(gh api "repos/$GH_REPO/commits/$merge" --jq '.parents[0].sha')
else
  merged=false
  tip=$pr_head
  base=$(gh api "repos/$GH_REPO/compare/$base_ref...$pr_head" --jq .merge_base_commit.sha)
fi
manifest() { raw .release-please-manifest.json "$1"; }
manifest "$base" >"$tmp/base.json"
manifest "$tip" >"$tmp/head.json"

lead="$marker
The release notes in $where"

if ! rb check "$tmp/fixed.md" .release-please-config.json \
  "$tmp/base.json" "$tmp/head.json" 2>"$tmp/err.txt"; then
  cat "$tmp/err.txt" >&2
  if $merged; then
    advice="No release is cut from these notes. Fix them (look for an unclosed or unescaped \`<tag>\`) and re-run the Release Please workflow."
  else
    if [ -n "$branch" ]; then
      recheck="An edit to \`release-notes.md\` does not re-run this check, so re-read it against the list above before merging."
    else
      recheck="Editing the PR body re-runs this check and updates this comment."
    fi
    advice="Merging as-is would skip each \`missing\` release or cut an \`unexpected\` one. The tag rewrite already ran, so this mismatch survives it: don't merge as-is. Without a commit override (below), a hand edit to $where is overwritten the next time a push to main regenerates the notes, so make it only after the last change meant for this release, then merge.

For a fix that survives regeneration, put a \`BEGIN_COMMIT_OVERRIDE\` ... \`END_COMMIT_OVERRIDE\` block holding the corrected conventional commit in the description of the merged PR whose commit produced the bad text, not this release PR. Editing that description re-runs neither Release Please nor this check, so still hand-edit $where to clear this mismatch. With the block in place that edit can be made now: from the next push to main on, regeneration produces the corrected text from the block. The block replaces the whole commit message, type and footers included, so it can change the version bump, but not which component the commit counts toward. Use it only on a squash-merged PR: every commit of a rebase or merge-commit merge takes the PR's description, so each would repeat the block.

$recheck"
  fi
  report "$lead don't match the components the manifest bumps:

\`\`\`
$(cat "$tmp/err.txt")
\`\`\`

$advice${run_url:+

Release Please run: $run_url}" fail
  exit 1
fi
report "$lead now match the components the manifest bumps." pass
