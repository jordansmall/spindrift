#!/usr/bin/env bash
# Usage: release-pr.sh <pr-number>
# Env: GH_TOKEN, GH_REPO. Run from the repo root with the helper's npm deps installed.
set -euo pipefail

pr=$1
dir=$(dirname "$0")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# GH_TOKEN is write-scoped and node loads npm code, so node runs without it.
rb() ( unset GH_TOKEN; node "$dir/release-body.js" "$@" )
raw() { gh api -H 'Accept: application/vnd.github.raw' "repos/$GH_REPO/contents/$1?ref=$2"; }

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

read -r head base_ref < <(gh pr view "$pr" --json headRefOid,baseRefName --jq '.headRefOid + " " + .baseRefName')
base=$(gh api "repos/$GH_REPO/compare/$base_ref...$head" --jq .merge_base_commit.sha)
manifest() { raw .release-please-manifest.json "$1"; }
manifest "$base" >"$tmp/base.json"
manifest "$head" >"$tmp/head.json"

if ! rb check "$tmp/fixed.md" .release-please-config.json \
  "$tmp/base.json" "$tmp/head.json" 2>"$tmp/err.txt"; then
  cat "$tmp/err.txt" >&2
  gh pr comment "$pr" --body "The release notes in $where don't match the components the manifest bumps:

\`\`\`
$(cat "$tmp/err.txt")
\`\`\`

Merging as-is would skip each \`missing\` release or cut an \`unexpected\` one. Fix the notes (look for an unclosed or unescaped \`<tag>\` in them) before merging."
  exit 1
fi
