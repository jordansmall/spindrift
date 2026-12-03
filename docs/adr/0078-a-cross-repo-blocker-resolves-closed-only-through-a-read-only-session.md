# A cross-repo blocker resolves closed-only through a read-only session

Status: accepted

## Context

A `## Blocked by` bullet or a native dependency can name an issue in another
repo, `owner/repo#N`. Until now the host treated that as no blocker. DepsOf
warned and dropped it, because reading `N` as a number in the Target repo
would gate the issue on the wrong one. The dependent was dispatched as if the
cross-repo work were already done.

Facts that shape the decision:

- **The Target repo is the only repo this instance dispatches.** There is no
  agent PR for a foreign issue to look up and no seed branch to check, so
  the readiness test of ADR 0075's point 5 is the only one that applies: the
  issue is closed.
- **The repo name comes from an issue body.** The label is the trust boundary
  ([SECURITY.md](../../SECURITY.md#threat-model)), and anyone who can edit a
  labelled issue chooses the slug.
- **Connectors are trust-no-one** (ADR 0073). A session holds only the
  routes the host gives it, so the host decides what a session can reach.
- **A tracker may not offer the read.** `local` has no other repo to read,
  and each Connector-backed tracker needs its own session wiring for one.

## Decision

1. **A foreign blocker is a qualified string ID.** `forge.DepsOf` returns a
   Dependency whose ID is `owner/repo#N`; `forge.ForeignRef` is the one place
   that recognises it, and `forge.RefLabel` renders it without a leading
   `#`. No new type: every consumer already carries the ID as a string. A ref
   that names the Target repo still yields the local number. The inline
   `depends on other/repo#7` form still yields nothing. An issue URL on the
   tracker's own host (`forge.TrackerHostNamer`) reads as the short form. A
   URL on any other host, or on a tracker that names none, keeps its host,
   `https://host/owner/repo#N`, and holds: a reader never takes a ref on
   another host for the same-named repo on its own, even when the path is
   the Target repo's. `ForeignRef` returns that host, empty for the short
   form. Native dependencies keep a foreign ID qualified for `nativeDeps`;
   `blocks` still drops it, because a dependent in another repo is not
   dispatched here.
2. **Resolution is closed-only.** A closed issue satisfies the blocker;
   an open one holds the dependent. A PR ref resolves by its closed state
   too, since it is read through the issues endpoint with no merge check.
3. **Doubt holds.** A tracker without the optional `forge.ForeignIssueReader`
   capability, a blocker on another host, and any read error (no access,
   missing repo) hold the dependent, each with an `unresolvable blocker`
   notice: `unresolvable blocker owner/repo#N: this tracker cannot read
   another repo's issues; holding`, `unresolvable blocker
   https://host/owner/repo#N: on another host (host), not this tracker's;
   holding` (no read is made), or `unresolvable blocker owner/repo#N:
   <error>; holding`. A blocker is never satisfied on doubt, so the failure
   is a stuck issue an operator sees, not work built before its
   prerequisite.
4. **The foreign read uses a narrowed session.** The GitHub tracker opens one
   Connector session per foreign repo, keyed by row and Target, whose Routes
   are cut to GET routes bound to that repo (`connectortracker.ReadRoutes`,
   which refuses a slug that is not `owner/repo`). The session carries the
   tracker's existing credential but no write route, so an untrusted slug
   cannot make the host write to a repo the operator never configured.
5. **Only state comes back.** The reader returns Number, State, ClosedAt and
   ClosedNotPlanned. A foreign title, body or label never enters core or a
   prompt, so the label trust boundary does not widen.
6. **Only GitHub reads foreign issues for now.** Forgejo, Jira and `local`
   implement no `ForeignIssueReader`. A Forgejo native cross-repo dependency,
   and any `owner/repo#N` bullet on Forgejo or `local`, therefore holds with
   the notice. Jira's native cross-project links already return
   project-qualified keys (`OTHER-123`) read through the normal issue path,
   so they are unchanged. `local` has no cross-project concept.

## Considered Options

- **Keep skipping with a warning.** Rejected. It released a dependent whose
  prerequisite might not exist yet, and the warning went to stderr only.
- **A new Dependency type with a repo field.** Rejected. The qualified string
  already round-trips through the wave graph, the markers and the logs.
- **Apply the agent-PR and seed-branch checks to a foreign blocker.**
  Rejected. This instance cannot see another repo's PRs or branches.
- **Reuse the Target session for the foreign read.** Rejected. Its Routes
  include writes bound to the Target repo, and the repo is untrusted input.
- **Skip an unreadable blocker as satisfied.** Rejected. It repeats the
  original failure for the cases a human most needs to see.

## Consequences

- A dependent blocked on another repo waits until that issue closes. An
  operator who cannot grant the tracker's credential read access to the
  other repo sees a held dependent and the notice.
- Forgejo native cross-repo dependencies, previously skipped with a warning,
  now hold. A Forgejo `ForeignIssueReader` is separate work.
- A cross-repo blocker closed as not planned counts as closed, the same as a
  local one.
- The Connector wire shape is unchanged: the narrowed session is built from
  the row's existing Routes. The `idList` check changes meaning, though: a
  foreign `nativeDeps` id is now kept qualified rather than dropped.
- This is the opposite direction to ADR 0075, which lets many Target repos
  share one tracker scope; here one Target repo depends on another's issue.

Issue #7751.
