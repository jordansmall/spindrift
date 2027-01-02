#!/usr/bin/env bash
# Forgejo REST issue close. Forgejo issues carry no `state_reason`, so the
# close is plain and the `agent-research-reject` label records why.
set -euo pipefail

: "${CLOSE_BASE_URL:?}" "${CLOSE_TOKEN:?}" "${CLOSE_REPO:?}" "${CLOSE_ISSUE:?}"

api="${CLOSE_BASE_URL%/}/api/v1/repos/${CLOSE_REPO}"
auth="Authorization: token ${CLOSE_TOKEN}"

# Idempotence lives here rather than in the workflow's `if:` guard: the
# Forgejo payload is not guaranteed to carry the issue state.
state=$(curl -fsS -H "$auth" "${api}/issues/${CLOSE_ISSUE}" | jq -r '.state')
if [ "$state" != "open" ]; then
  echo "issue ${CLOSE_ISSUE} is already ${state} — nothing to close"
  exit 0
fi

curl -fsS -X PATCH -H "$auth" -H "Content-Type: application/json" \
  "${api}/issues/${CLOSE_ISSUE}" -d '{"state": "closed"}' >/dev/null
