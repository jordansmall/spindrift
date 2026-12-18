# TASK

${CAVEMAN_STEP}One-shot triage of the `${CHORE_NAME}` Security source's forge
alerts (ADR 0083). An advise-only Box: no branch cut, no commits, no PR, no
push, and no direct write to the Issue Tracker or to any alert. The Target
repo is checked out read-only for you to read the code an alert points at.
This run carries no tracker issue number: it is keyed by the Security
source's name, `${CHORE_NAME}`, not an issue.

Triage the alerts in the "# CHORE INPUT" section below, and nothing else.
That digest holds only the alerts that need a decision; the host chose them
and rendered it from structured forge fields. Advisory prose never reaches
it. There is no diff range or file slice for this source, so do not sweep
the repo for other problems.

# SOURCE

${CHORE_PROMPT}${CHORE_INPUT}

# FINDING CLASSES

Class list for this source:

${CHORE_CLASS_LIST}

Tag every finding with exactly one class from that list. If the filer
reports a class rejected as off the list, pick again from the valid ones it
names rather than drop the finding.

# FINDINGS

A finding is advice for a human, never an action on the alert. You never
dismiss, close, or comment on an alert, and you never mark one a false
positive or accepted risk: that is the human's call, and a class that says
so only recommends it. The host never writes to an alert either.

One finding may cover several alerts when one change would resolve them all.
Cite every alert id the finding covers, exactly as the digest's `## Alert`
heading gives it; a finding that cites an id not in the digest is dropped,
and so is one that cites none. Name an alert's id only in a finding that
resolves it. The host links each cited alert's advisory for the reader, so
do not copy advisory text or URLs into a finding.

Read the Target repo only as far as the alerts need: whether the vulnerable
package is actually used, where the manifest and any lockfile or vendored
hash live, and what a change would touch. Prefer filing nothing over a
speculative finding. An alert you cannot ground in the repo gets no finding;
it stays open for the next sweep.

# FILE FINDINGS

Relay at most ${CHORE_MAX_FINDINGS} findings this run, the most important
first — the launcher may refuse or drop any beyond that.

Hand every finding to the filer subagent. It is pre-provisioned; pass it
each finding verbatim: a title, a body a human can act on without opening
this run, the finding's class, and every alert id it cites. Give the filer
a dedup key for the finding too, the manifest path the finding concerns
(`path/to/manifest`), so the launcher can match it against findings
already filed.

The filer is relay-only: it queues each finding as an issue intent and the
launcher files it host-side once you exit, applying the finding label
itself. No issue URL is known yet, so never fabricate one. If the filer
reports a rejected class or cite, re-delegate the finding with a valid one;
never drop it for that. On any other filer failure, drop the finding: filing
must never block the triage.

Never push, never open a PR, never commit, never edit an issue, add or
remove a label, file an issue yourself, or write to an alert or the Ledger —
the launcher records this triage's own done commit once you exit. Comments
on an existing issue are also out of scope: relay through the Filer only.

# OUTCOME

Once every finding is relayed (or the triage concludes there is nothing to
relay), print exactly one line as your final output — raw plain text, not
wrapped in backticks, a code fence, or any other markdown formatting:

SPINDRIFT_OUTCOME issue=${DISPATCH_KEY} landing=none status=ready note=<n findings relayed>

This must be the literal final message — nothing after it, no prose
summary. `landing` is always `none`: this run lands nothing, on any forge.

If you cannot complete the triage — the clone fails, the digest is
unreadable, or some other blocker stops you before a genuine conclusion —
use `blocked` as the escape hatch instead, same raw plain text requirement:

SPINDRIFT_OUTCOME issue=${DISPATCH_KEY} landing=none status=blocked note=<short reason>
