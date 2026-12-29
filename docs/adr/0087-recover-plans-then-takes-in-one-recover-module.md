# Recover plans, then takes, in one Recover module

Status: proposed

## Context

Queue-mode `spindrift recover` decides which issue to land next, and
`spindrift demand` reports how many issues it would take. Both need the same
answer, and for a long time each worked it out for itself. The eligibility
rules (a free lock, no open PR, a bundle the run reviewed, an attempt record
inside its cap and past its backoff) were written once in the recover scan
and again in demand, and the source order (trigger-labeled issues, then
Stranded ones when asked for, then agent-failed ones) was written twice as
well. The two agreed only by how the rules interacted: a change to one that
the other did not copy made demand promise work recover would not do, or
hide work it would. A parity test in the main package caught some of that
drift after the fact.

The sequencing lived in the main package beside the verbs: the scan, the
claim, the landing, the release and the park each called settle and the
tracker from the verb's own code. Nothing owned the question "what does
recover do with this issue, and why", so nothing could answer it without
also doing it.

## Decision

1. **One Recover module, `internal/recovery`, owns recover's eligibility and
   order.** `Plans` walks the candidate issues in the one order recover takes
   them (trigger-labeled, then Stranded when included, then agent-failed)
   and yields one Recover plan per issue. A plan carries a verdict, either
   take or the reason the issue is not taken (lock held, open PR, unreviewed,
   nothing to recover, backing off, give-up pending, gave up), and the
   evidence the verdict rests on: the open PR, the bundle, the Attempt record
   and the run's self-report. Stranded classification moved in from demand.

2. **Planning is read-only, and taking is separate.** `Plans` writes nothing
   to the tracker or any record and prints nothing; it only takes and drops
   claim locks. The attempt record checks run after settle's strict decline,
   as recover always ran them, so a plan's verdict is the one the real path
   would have reached.

3. **Demand counts plans and the scan takes the first.** The `recover` count
   in the Demand record is the number of plans that say take. The queue scan
   takes the first such plan through the existing claim and landing code. The
   give-up comment for a plan that is give-up pending is an action the scan
   performs when it reaches that plan, through recover's under-lock path,
   which re-reads the attempt record under the claim lock and posts it there;
   demand does nothing with it. Demand's
   own copy of the rules is deleted, so the two cannot disagree about which
   issues are eligible.

4. **The decision stays in settle.** Settle still owns whether a bundle may
   land, as the original single-entry design intended. Until settle exposes
   that decision on its own, planning probes settle's recover path with a
   `Begin` callback that returns a sentinel, so the landing never starts.
   Sibling work splits settle's recover into a read-only decision and a
   landing call that takes that decision, which removes the callback and the
   sentinel. Only sequencing moves into the Recover module, never the rule
   for what settles an issue.

5. **The module is meant to take as well as plan.** Further sibling work moves
   the taking of a plan into the module, returning an outcome (landed,
   released, parked or stopped), then routes the hand-run `recover <issue>`
   through it so the verb becomes wiring and rendering, and finally deletes
   the forwarders and the legacy main-package suite, including the parity
   test. This ADR records the direction; each step lands on its own and
   leaves `main` releasable.

## Considered Options

- **A dry-run flag on the real recover path.** Rejected: `demand` is a
  Published read-only surface ([ADR 0084](0084-the-one-issue-run-is-a-published-surface.md)
  and [ADR 0086](0086-demand-replays-unchanged-answers-from-a-launcher-side-cache.md)
  both rest on it holding no lock, writing nothing and claiming nothing).
  With a flag, that safety depends on every present and future side effect on
  the path remembering to check it, and one that forgets turns a poll into a
  claim. A plan that is read-only by construction cannot forget.
- **Keep two copies and tighten the parity test.** Rejected: the test only
  catches the drift it was written for, and the two copies still have to be
  edited together by hand.
- **A lifecycle transition table, as ADR 0017 considered.** Rejected, and
  unrelated: the question here is who owns recover's sequencing, not which
  edges between states are legal. See below.

## Consequences

- Eligibility and order are written once. Adding a reason an issue is not
  taken means adding a verdict, and demand and the scan both see it.
- A plan names why an issue was skipped, so a later change can show it to an
  operator without re-deriving the rules.
- Until settle splits its decision from its landing, planning depends on a
  probe: a settle change that runs side effects before `Begin` would break
  planning's read-only guarantee until the split lands.
- [ADR 0017](0017-lifecycle-stays-call-site-transitions.md)'s re-open trigger
  was examined for the edges recover added and answered by this module, not
  by a lifecycle table; its instruction not to re-suggest the table stands.
