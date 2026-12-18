# TASK

${CAVEMAN_STEP}One-shot triage of the Security source's forge alerts (ADR 0083). An
advise-only Box: no branch cut, no commits, no PR, no push, and no direct
write to the Issue Tracker. This run carries no tracker issue number: it is
keyed by the Security source's name, not an issue.

# OUTCOME

Print exactly one line as your final output — raw plain text, not wrapped in
backticks, a code fence, or any other markdown formatting:

SPINDRIFT_OUTCOME issue=${DISPATCH_KEY} landing=none status=ready note=<n findings relayed>

This must be the literal final message — nothing after it, no prose
summary. `landing` is always `none`: this run lands nothing, on any forge.

If you cannot complete the triage, use `blocked` as the escape hatch, same
raw plain text requirement:

SPINDRIFT_OUTCOME issue=${DISPATCH_KEY} landing=none status=blocked note=<short reason>
