# A re-dispatch reads the open PR's review threads and answers them in-thread

> **Amended by [ADR 0081](0081-forgejo-reads-review-threads-with-outdated-unknown-and-replies-from-v15.md):**
> Forgejo joins the feature from v15. It reports a thread's outdated state as
> unknown and picks its reply endpoint by server version.

> **Amended by [ADR 0082](0082-automated-reviewers-are-read-only-on-opt-in-as-claims-to-verify.md)
> (proposed):** an automated reviewer's feedback is read only on a second
> opt-in. A bot-only thread carries an asymmetric burden of proof, and a
> bot's review summary is never read. Points 2, 3 and 6 below hold for
> human reviewers unchanged.

Status: accepted

## Context

On a team, reviewers comment on the PR spindrift opened, mostly on code
lines. Spindrift never reads that feedback. The only human text that reaches
an Agent is `ISSUE_TEXT`, the issue body and its last 10 comments, so a
reviewer must restate PR feedback on the issue and re-label it. The PR
review is where the feedback naturally lives, and an inline comment already
says which `path:line` it is about.

Facts that shape the decision:

- **The label is the trust boundary**
  ([SECURITY.md](../../SECURITY.md#threat-model)). Once an issue is
  labelled, its body and every comment feed the Agent as untrusted, quoted
  input. The author filter, issue #382, is decided but not yet enforced.
- **Re-labelling an issue with an open PR already re-dispatches onto that
  PR's branch.** The host names the PR to the Box, which checks the existing
  branch out instead of resetting it.
- **The Box is read-only.** The Launcher performs every forge write. Mid-run
  signals cross the Signal socket, and the Launcher buffers them and
  writes at Settle (ADR 0052).
- **The forge protocol has no review read and no reply write.** Its one PR
  comment method posts a conversation comment.
- **Forgejo's API has no thread reply.** Its review comments carry a
  `resolver` but no thread object and no per-comment outdated flag. Nothing
  in its API spec settles whether a comment at the same position joins an
  existing conversation.
- **Connector writes use the Operator's token**, which can be a personal
  token. A reply's author does not tell a human's comment from spindrift's.

## Decision

1. **The trigger stays on the issue.** No PR-side event dispatches
   anything. When a labelled issue has an open agent PR, the Dispatch also
   reads that PR's review feedback. The label still authorises everything
   the Agent reads.
2. **Two kinds of feedback are read; conversation comments are not.**
   - A **review summary** is the body of a review that is not dismissed and
     has a non-empty body.
   - A Review thread is read unless it is resolved. An outdated thread is
     kept, marked outdated, with its original diff hunk: the code moving does
     not mean the point was answered.
   - Discussion that is not on a code line belongs on the issue, as today.
3. **No new author filter.** PR feedback passes through the same trust step
   as issue comments, so #382 enforces one filter over both when it lands.
4. **The feature is opt-in per Consumer and GitHub-only.** A Consumer knob,
   off by default, turns it on. A backend capability bit, set only on the
   `github` row, is checked against the selected Code Forge at Consumer
   eval time. Enabling the knob on any other forge fails the build. A Go
   startup check backs this up for runtime overrides.
5. **The feedback reaches the Box as PR review text.** This is its own
   env var with its own untrusted-content fence in the prompt, so a long
   issue cannot crowd it out. It is capped at 96 KiB, below the 128 KiB
   per-string `execve` bound, and kept off argv like `ISSUE_TEXT`. Over the
   cap, the newest items are kept and a line says how many were dropped. The
   Launcher reads it once per Dispatch, and fix passes reuse that snapshot.
6. **Every open thread is addressed or declined.**
   - The worker either changes the code or declines with a reason, and
     records a Thread disposition for each open thread.
   - The in-box reviewer pass sees the same text and the dispositions. It
     blocks on a thread with no disposition, never on a reasoned decline, so
     the Agent can disagree with a reviewer.
7. **Replies go in the thread, and spindrift never resolves one.**
   - Each disposition except `no-response-needed` becomes one reply in its
     thread.
   - Resolving is the reviewer's word that a point is done. A resolved thread
     drops out of the next read, so an Agent resolving its own threads would
     grade its own work.
8. **Replies post at Settle, only alongside a successful push.**
   - Dispositions cross the Signal socket on a new route. The latest one
     for a thread wins.
   - The Launcher posts them after the push lands, citing the head it
     pushed.
   - With no push, nothing is posted, every thread stays unanswered, and the
     next Dispatch sees it again.
9. **A hidden marker identifies spindrift's replies.**
   - Every reply ends with `<!-- spindrift-thread-reply -->`, following the
     existing `spindrift-dedup` and `spindrift-research` markers.
   - If a thread's last comment carries the marker, the thread is awaiting
     the reviewer. It is rendered as context, and neither the worker nor the
     reviewer pass must act on it.
   - If a human wrote the last comment, the thread is open.
10. **Review summaries get one conversation comment per pass.**
    - A summary has no thread to reply in. Spindrift answers only summaries
      whose review was submitted against the PR head at dispatch time. A
      push moves the head, so a summary is answered at most once without
      spindrift reading conversation comments.
    - A summary can be marked `no-response-needed`, and nothing is posted
      when every summary is.
    - The comment carries the marker and a footer: spindrift does not read
      replies there, so answer inline or on the issue.

## Considered Options

- **A PR-side trigger.** This would be a label on the PR, or a "Request
  changes" review, dispatching a revise pass. Deferred. It adds a second
  trust boundary and a PR-keyed Dispatch kind. It is the follow-up if going
  back to the issue proves clumsy.
- **Settle watches the PR for review activity.** Rejected. It would tie a
  live Settle to how fast humans review.
- **Fold the feedback into `ISSUE_TEXT`.** Rejected. The two would share one
  64 KiB cap, and the issue body would truncate the review.
- **The Agent fetches the feedback itself over the socket.** Rejected. That
  is the self-serve pattern #382 replaces with a Launcher-vetted transcript.
- **Filter authors now.** Rejected for this phase. Forgejo cannot attest a
  reviewer's standing, and the label vouches for PR feedback as well as it
  does for issue comments.
- **One summary comment instead of thread replies.** Rejected. A reply next
  to the code is what a reviewer reads, and the thread is also where they
  answer back.
- **Auto-resolve addressed threads.** Rejected. See point 7.
- **Recognise replies by the token's login.** Deferred. It fails when the
  token belongs to a human, which is the common case today. It can replace
  the marker when a Consumer uses a bot or app identity.
- **Forgejo parity now.** Deferred to a research spike. It needs threads
  rebuilt from `resolver`, `stale` and position data, plus a reply write the
  API may not support.

## Consequences

- A reviewer can stay on the PR for code-line feedback. Re-labelling the
  issue is still the button.
- An injected instruction in a review thread arrives pinned to a code line
  and phrased as a change request, which is a sharper vector than an issue
  comment. Until #382 lands, the label-applier vouches for every reviewer on
  the PR.
- The forge protocol gains a review read and a thread reply write, and
  conversation comments gain a second use. A third-party forge Connector
  adds no capability bit until it implements both.
- A reply on a summary comment goes unread by design. The footer says so.
- The marker is visible in raw Markdown and can be copied into a human
  comment. A copied marker makes that thread read as awaiting the reviewer
  until someone comments again.
- If a pass dies after the worker records dispositions but before a push,
  that work's replies are lost. The threads come back on the next Dispatch,
  which records them again.

Spec #8149.
