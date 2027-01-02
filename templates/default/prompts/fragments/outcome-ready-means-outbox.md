`status=ready` = your branch is written to the outbox and your PR-intent
line above is ready to open — not that a PR already exists. The launcher
relays your branch, opens the draft PR from your PR-intent line, then takes
it from there as OPEN A PULL REQUEST above describes. You never run
`gh pr create`, `gh pr ready`,
`gh issue edit ... --add-label ${COMPLETE_LABEL}`, or `gh pr merge` — the
launcher owns each of those.
