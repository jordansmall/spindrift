# Security is an issue-less Dispatch kind that triages the forge's alerts

Status: proposed

Amends [ADR 0056](0056-the-butler-is-an-issueless-dispatch-kind-with-its-state-in-git.md)
(the rejected "dependency-update chore", and the butler as the only
ledger-keyed kind) and extends
[ADR 0070](0070-a-chores-scope-source-is-a-seam-and-records-chores-plug-in-a-digest.md)
with a third scope source.

## Context

A forge can scan a repository and raise alerts: on GitHub, Dependabot
alerts for vulnerable dependencies and code scanning alerts from CodeQL.
Nothing in spindrift reads them. When this was written the spindrift repo
had four open Dependabot alerts and one open code scanning alert, each
several days old.

Facts that shape the decision:

- **An agent's own PR is already covered.** A forge's scanner runs as a
  check on the PR. The merge gate reads every check, and a red one sends
  the PR to a fix pass with the check's summary. Only alerts that already
  exist on the default branch have no path.
- **The forge's own fix often stalls.** Dependabot opens a bump PR when it
  can. It opens none for a major bump, and its PR goes red where a bump
  needs a second edit it cannot make, such as a Nix vendor hash. ADR 0056
  rejected a dependency-update chore because "a failing one becomes an
  ordinary work issue", but nothing files that issue.
- **Static analysis has false positives.** A code scanning alert may be
  wrong, so "dismiss it" is a legitimate verdict. Dismissing is a write to
  the forge.
- **A secret scanning alert carries the secret.** GitHub's API returns the
  leaked credential in plaintext, and the fix is to rotate it at its
  issuer, which no agent can do.
- **Advisory text is third-party prose.** A dependency alert's summary and
  description are written by whoever reported the advisory, outside the
  Consumer's repo.
- **The Daemon ranks kinds, not Chores.** A kind's priority tier is a fact
  on its row. The butler's tier is idle, so a Chore runs only when no
  work or research is waiting. Its promotion budget is one cap across
  every Chore.
- **The ledger engine assumes one kind.** The Daemon and the kind table
  read row axes and never name the butler. The engine under them does:
  one ref namespace, one Dispatch key prefix, the `BUTLER_*` knobs and one
  global budget.

## Decision

1. **Security is a fifth Dispatch kind.** It is issue-less and advise-only
   like the butler, and runs on the same ledger engine. One read-only Box
   triages the alerts of one Security source and relays findings to the
   Filer. The work kind makes every fix. The kind's row carries its own
   facts: the verb `spindrift security`, the finding label
   `agent-security-finding`, an enablement knob naming the sources a
   Consumer opts into (empty by default), and a promotions-per-day budget
   (default 0, so enabling a source alone never promotes). It has no
   patch rung.
2. **It runs in the first tier, after recover.** A sweep starts only when
   an alert needs a decision (point 5), and is one short Box, so it costs
   the work queue little and is never starved by it.
3. **The engine is parameterised by kind before the kind is added.** The
   ref namespace, the Dispatch key prefix, the knob group, the budgets and
   doctor's label list become row axes, with the butler as the only row
   and no change in behaviour. Security's Ledgers live under
   `refs/spindrift/security/`.
4. **A Security source is the unit, and two are built in.** Each has its
   own Ledger, prompt, closed class list and due rule.

   | Source | Classes | Promoted by default |
   | --- | --- | --- |
   | `dependency` | `dependency-bump`, `no-patch`, `other` | `dependency-bump` |
   | `code` | `code-fix`, `false-positive`, `other` | none |

   The names are forge-neutral and provisional. They appear in a
   Consumer's config and in ref names, so a rename migrates Ledger state.
   A source's prompt is `prompts/security/<source>.md`, never `chores/`,
   so `BUTLER_CHORES` can not sweep it as a tree Chore. The directory is the
   `unitPromptDir` row axis, which the Box reads off its kind's descriptor, so
   no new Box env var carries it.
5. **`alerts` is a third scope source.** The host fetches the open alerts
   and keeps a disposition for each in the Ledger: filed (with its finding
   issue), deferred to the forge's fix PR, or inside the grace period. A
   source is due only when some alert needs a decision: a new one, a
   deferred one whose fix PR went red or closed, one past its grace
   period, or one whose finding issue closed, or is gone from the tracker,
   while the alert stayed open.
   That last case resurfaces once and then stays with a human, and an open
   passing or pending fix PR holds it back. A finding issue the tracker
   cannot read for any other reason only warns, and the alert stays filed.
   The Box
   sees only the alerts that need a decision, and still clones the Target
   repo to read the code an alert points at.
   A sweep with nothing to decide still records the dispositions it saw, in a
   `recorded` Ledger state that is neither a claim nor a done, so a later
   sweep can tell a fix PR that went away from one never seen.
6. **The forge's own fix goes first.** A dependency alert with an open fix
   PR that is not red is skipped. One whose fix PR is red, or that has
   none after a grace period (a knob, default 24 hours), gets a finding.
   The work Agent opens its own PR and never pushes to the forge's branch.
   An alerts source with nothing to decide is next due at the earlier of the
   soonest grace end and an hourly recheck, since a fix PR turning red or a new
   alert moves no Ledger tip and nothing else would wake the unit.
7. **One Connector op returns canonical alerts.** `forge.securityAlerts`
   returns records of `kind` `dependency` or `code` with structured
   fields: for a dependency, the ecosystem, package, manifest, vulnerable
   range, patched version, advisory id and the fix PR with its check
   state; for code, the rule, tool, path, line and the analysis message.
   Both carry an id, a severity and a URL. The Connector matches fix PRs
   to alerts and maps a refusal to one of two reasons, `permission-denied`
   or `not-enabled`. A forge with no alerts answers `not-enabled`.
8. **Only host-checkable fields reach the Box.** The digest is rendered
   from the structured fields and the code analysis message, which is
   derived from the repo the Box already reads. Advisory prose never
   enters it; a finding links the alert for a human to read.
9. **The host never dismisses an alert.** `false-positive` and `no-patch`
   findings are advice for a human. The Box's verdict is model output
   shaped by repo content, so letting it close an alert would let crafted
   code silence a real one.
10. **Secret scanning is never read.** No source covers it and the op does
    not return it.
11. **The host maps severity to priority.** A finding from a critical
    alert is filed with `agent-priority-critical`, a high one with
    `agent-priority-high`, and others with no priority label. A finding
    grouping several alerts takes the highest. The severity is the
    forge's, so the Box has no say. The mapping is a knob.
12. **A refusal is loud at startup.** When a source is enabled, the
    one-shot command and the Daemon probe it once. `permission-denied`
    refuses the source and names the permission to grant. `not-enabled`
    is a doctor advisory, and the source reports nothing due.

## Considered Options

- **A butler Chore with the `alerts` scope source.** The first
  recommendation, and it reuses everything. Rejected because priority is
  a kind's fact: lifting one Chore out of the idle tier means teaching
  the scheduler to look inside a kind, and the shared promotion budget
  lets a documentation finding spend the day's allowance ahead of a
  security fix.
- **A deterministic bridge that files one issue per alert.** No Box, but
  every false positive costs a full work Dispatch that has no good
  outcome.
- **A writable kind that triages and fixes in one Box.** It duplicates the
  work kind's settle path and mixes triage with fixing, which ADR 0056
  already rejected for the butler.
- **spindrift runs its own scanner.** It works on any forge, but it
  duplicates the forge's scanners and makes spindrift own scanner versions
  and a live vulnerability feed. It stays possible later as another
  producer of the same canonical record.
- **Forge-shaped ops, one per alert family.** Less to normalise now, but
  the digest renderer learns one forge's schema and each later forge adds
  branches.
- **A time cadence with model-judged deduplication.** Every sweep would
  boot a Box over the whole backlog, and whether an alert was already
  filed is a fact the host has.
- **Adopting the forge's fix PR.** Needs a new "fix a foreign PR" mode,
  and Dependabot rebases and force-pushes its own branches.
- **Including the advisory's summary line.** It would help judge whether
  the vulnerable code is reachable, but the classes that promote need no
  prose. It is one field to add if triage proves blind without it.

## Consequences

- The butler is no longer the only ledger-keyed kind. A Dispatch key may
  be `security-` plus a source name.
- ADR 0056's rejection of a dependency-update chore is narrowed, not
  reversed: spindrift still does not detect updates. It triages what the
  forge detected and could not fix.
- The GitHub Connector's Route table widens by the two alert reads, which
  a Consumer accepts into the Route baseline. The token needs two more
  read permissions, required only when a source is enabled.
- `agent-security-finding` is a new provenance label. Like
  `agent-butler-finding`, it may be filed already dispatchable when
  promotion is on.
- A fix that touches a merge-guarded path, such as a lockfile under
  `.github/`, lands as a manual merge. That is the Merge guard working as
  designed.
- A Security source's digest is Go, so a Consumer cannot declare one.
- A forge with a fix-PR bot but no alert API gets nothing from this until
  its Connector can answer the op.

## Amendment (issue #8316): a severity floor

`SECURITY_SEVERITY_FLOOR` names the lowest severity a source considers
(`critical`, `high`, `medium` or `low`). An alert below it is never rendered
into the digest or filed. The default is empty, which considers every
severity. An unreported severity ranks below every named one, so any set floor,
even `low`, drops an alert the forge left unreported.

The floor is applied once, at the alerts fetch, so every later step sees the
same filtered set. A below-floor alert that is still open keeps its prior
Ledger disposition, carried forward unchanged, so raising the floor and later
lowering it does not file that alert a second time.
