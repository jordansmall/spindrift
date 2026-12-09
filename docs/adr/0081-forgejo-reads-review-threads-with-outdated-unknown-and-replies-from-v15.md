# Forgejo reads review threads with outdated unknown, and replies from v15

Status: proposed

Amends [ADR 0080](0080-a-re-dispatch-reads-the-open-prs-review-threads-and-answers-them-in-thread.md)
point 4, which made PR review feedback GitHub-only.

## Context

The research spike #8157 read Forgejo's source (`forgejo/forgejo` at
`386a617856b6` and its `v13.0`–`v17.0` branches). It corrected the premise
ADR 0080 deferred on:

- **Forgejo can reply in a thread.** `POST .../pulls/{index}/comments/{id}/replies`
  lands in v18, which is unreleased. It joins the thread and notifies the
  reviewer. On v13–v17, a comment posted through
  `POST .../pulls/{index}/reviews/{review id}/comments` at the root comment's
  path and line joins the same conversation, because the UI groups comments by
  (review id, path, line). That comment sends no notification, and before v15
  a base-side (old-line) reply does not join its thread.
- **A thread can be rebuilt.** There is no PR-wide comment list, so the
  Connector reads each review's comments and groups them by that same key. A
  thread is resolved when its root comment has a `resolver`.
- **Outdated is not exposed.** Forgejo computes it (`comment.invalidated`), but
  no API version returns it. A review's `stale` flag is set on every review
  whenever a push changes the diff, so it cannot stand in.
- **Forgejo's line is not a head line.** A comment's line counts lines in its
  `commit_id`, which is the commit that last touched the line, not the PR head.
- **The `POST /pulls` Route root admits `/pulls/comments/{id}/resolve`** and
  approving a review. A Route path is a subtree root, so the route table
  cannot refuse either one.

## Decision

1. **Forgejo gets full parity: thread reads and in-thread replies.** Review
   summaries are answered by ADR 0080's one PR comment, which Forgejo already
   supports.
2. **A forge may report a thread's outdated state as unknown.** The protocol's
   `outdated` is optional, and its absence means unknown. A thread may carry
   the `commitId` its line is numbered in. Forgejo always reports unknown.
   PR review text then always renders the thread's diff hunk and shows its
   line as `path:N @ commit`, never as a head line. GitHub keeps reporting
   `outdated`, and its render does not change.
3. **The reply endpoint is chosen by server version, never by a 404.** A 404
   cannot tell a missing route from a deleted comment. The Connector reads
   `GET /api/v1/version` through a new Route:
   - on v18 and later it posts to the replies endpoint;
   - on v15–v17 it posts into the root comment's review, at its path and line;
   - below v15 it refuses. With the knob on, the Launcher refuses to start
     against a server below v15.

   Core learns the version through a new optional `forge.serverVersion`
   Connector read, `{version, major}`, rather than by growing `forge.probe`'s
   result. A network launch gate, `forgejo-version`, calls it before any
   Dispatch. A Connector that does not declare it is refused too.
4. **Never resolving a thread is Connector code policy on both forges.** No
   Route enforces it today. The Route model gains an exact-match form to close
   that gap (ADR 0073's issue #8180 amendment).
5. **The forgejo row sets the capability bit only once reads and replies both
   ship,** as ADR 0080's Consequences require of any forge.

## Considered Options

- **Wait for an upstream field.** Forgejo could expose `invalidated` on a review
  comment in a one-field change. Rejected as a prerequisite: it would gate
  Forgejo support on a release no earlier than mid-2027. Always rendering the
  hunk costs some prompt bytes and loses nothing the Agent needs. If the field
  ships, the Connector can fill `outdated` on servers that have it.
- **Report Forgejo threads as outdated, or as current, with no protocol
  change.** Rejected. Either one mislabels every thread, and "current" renders
  a line number that does not exist at the head.
- **Replies on v18 only.** Rejected. Every released Forgejo, Codeberg included,
  would wait until about January 2027.
- **The same-review comment on every version.** Rejected. It would leave the
  reviewer without a notification even on servers that can send one.
- **Read threads but answer them in one summary comment.** Rejected for the
  same reason ADR 0080 gave for GitHub. It would also add a second capability
  tier and a second Settle path to core.

## Consequences

- On v15–v17, a reviewer learns of a reply only by revisiting the PR. The push
  that carried the fix still notifies them.
- An Agent on Forgejo always sees the hunk a thread was left on, and never
  learns whether the code has since moved.
- The forgejo Route table gains `GET /api/v1/version`, which doctor's
  Route-table diff shows as a widening.
- The Connector protocol gains one optional capability, `forge.serverVersion`,
  additive within 0.4.0 and so no bump.
- Tickets: #8176 (outdated unknown), #8177 (reads), #8178 (replies), #8179
  (capability bit and the v15 floor).
