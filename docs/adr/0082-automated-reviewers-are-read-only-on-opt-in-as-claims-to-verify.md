# Automated reviewers are read only on opt-in, as claims to verify

Status: proposed

Amends [ADR 0080](0080-a-re-dispatch-reads-the-open-prs-review-threads-and-answers-them-in-thread.md)
points 2, 3 and 6.

## Context

ADR 0080 reads an open agent PR's review feedback on re-dispatch. It has no
author filter, so an automated reviewer's feedback already reaches the Agent
treated exactly like a human's. The common case is GitHub Copilot code
review, which an org or repo ruleset can request on every push.

An automated reviewer lacks the context a human reviewer brings. It sees
the diff but not the issue, the ADRs, CONTEXT.md, or the callers outside
the hunk. Its suggestions often sound plausible and are wrong, or are
refactors outside the issue's scope. ADR 0080's contract is symmetric: the
worker addresses or declines, and the reviewer pass never judges who was
right. That suits a human reviewer the Agent may disagree with. For a bot
the risk runs the other way. The danger is not a wrong decline but the
Agent complying.

Facts that shape the decision:

- **GitHub marks the author's kind.** The GraphQL `author` of a review and
  of a review comment carries `__typename`. A GitHub App's account is
  `Bot`, a person's is `User`. A Copilot review reads author
  `copilot-pull-request-reviewer`, `__typename: Bot`, `authorAssociation:
  NONE`, state `COMMENTED`. Its inline comments may carry a different
  login under the same bot node, so matching by login is fragile.
- **Nothing special is needed to see a bot's review.** It is readable by
  any token that can read the PR.
- **Only an installed App posts as a bot.** A GitHub App acts only on
  repositories where an admin installed it. An account on the internet can
  post a human review comment on a public PR, but not a bot one.
- **The `github-actions` App relays.** It posts whatever a workflow tells
  it to. A `pull_request_target` or `issue_comment` workflow can copy
  outside input into a review comment under the bot's standing.
- **A bot's review summary rarely carries feedback of its own.** Copilot's
  is a "Pull request overview" that restates the PR and the inline
  threads, an error notice ("unable to review… insufficient quota"), or a
  collapsed list of comments Copilot itself suppressed for low confidence.
- **The planned author filter, issue #382, trusts repo roles.** It keeps
  `OWNER`, `MEMBER` and `COLLABORATOR`. A bot never holds a role, so that
  filter alone would drop every bot comment.

## Decision

1. **An automated reviewer is any author the forge reports as a bot.** On
   GitHub that is `__typename: Bot`. There is no vendor login list.
   - A comment by spindrift's own identity is never bot feedback, even
     when that identity is an App. The reply marker of ADR 0080 point 9
     already identifies it.
2. **A Consumer knob, off by default, turns on reading automated
   reviewers.** `PR_REVIEW_BOT_FEEDBACK` requires ADR 0080's
   `PR_REVIEW_FEEDBACK`.
   - Off, a bot-only Review thread is dropped from PR review text. A
     bot-only thread is one whose every live comment, the marker replies
     aside, is a bot's.
   - On, a bot-only thread is read and gets the scrutiny of point 4.
   - The `github-actions` App's comments are dropped either way, as a
     relay.
3. **A thread a human has joined is human feedback.** It is read whether
   the knob is on or off.
   - Its bot comments are still tagged as from an automated reviewer.
   - ADR 0080's symmetric address-or-decline rule governs it, unchanged.
4. **A bot-only thread carries an asymmetric burden of proof.**
   - **The worker treats it as a claim, not a request.** Before changing
     code it checks the claim against the code, the issue and the
     project's recorded decisions. It declines with a reason when the claim
     does not hold up or the change is outside the issue's scope. When in
     doubt it declines.
   - **An `addressed` disposition needs evidence.** Its reply body must say
     what was checked. The Launcher rejects a bot-only thread's `addressed`
     with an empty body, on the socket and in the log scan alike, as it
     already does a `declined` with no reason.
   - **The reviewer pass judges merit on acceptance only.** For a bot-only
     thread marked `addressed`, it blocks when the change was not warranted
     or is outside the issue's scope. It still never blocks on a reasoned
     decline, from either kind of reviewer.
   - The worker's framing in the first bullet applies to bot-tagged text
     anywhere, mixed threads included.
5. **A bot's review summary is never read.** That holds whatever the knob
   says. It needs no disposition and is never answered. A human's summary
   is handled as ADR 0080 point 10 says.
6. **A bot-only thread is answered in-thread as usual, and never
   resolved.** The reply is what a human skimming the PR reads to judge
   the Agent's verification. It also marks the thread as awaiting the
   reviewer, so the next Dispatch does not dispose of it again. Resolving
   stays a human act (ADR 0080 point 7).
7. **Turning the knob on is the Consumer's trust grant for bots.** When
   #382's author filter lands, a bot author passes it whenever the knob is
   on, except the `github-actions` App. An App needs an admin to install
   it, which is a stronger signal than a repo role.
8. **It is GitHub-only.** A new backend capability bit, set only on the
   `github` row, is checked against the selected Code Forge at Consumer
   eval time. Enabling the knob on any other forge fails the build, and a
   Go startup check backs this up for runtime overrides. Forgejo reads
   review threads under ADR 0081, but telling its bots apart is a
   follow-on question.

## Considered Options

- **Match Copilot's logins.** Rejected. The issue is automation, not the
  vendor. Copilot also shows more than one login for one bot, and every
  new reviewer App would need a list update.
- **A Consumer-supplied login list.** Rejected for the same reason. Every
  Consumer would have to learn each vendor's logins.
- **Knob off keeps today's behaviour, knob on adds scrutiny.** Rejected.
  Its default is the failure this ADR exists to remove: the Agent obeying
  a context-free suggestion.
- **Always scrutinise, no knob.** Rejected. A Consumer whose org ruleset
  requests Copilot may want spindrift to ignore it outright.
- **The thread's opener decides whether it is a bot thread.** Rejected.
  With the knob off it would silently drop a human's "good catch, do
  this", breaking ADR 0080's rule that every open human thread is
  answered.
- **Read bot summaries as context.** Rejected. They spend PR review text's
  budget repeating the inline threads. Their one unique part is the
  low-confidence list, which Copilot itself held back.
- **Do not reply in bot threads.** Rejected. The PR then shows no sign that
  the Agent looked, and a thread that is never marked awaiting would be
  disposed of again on every Dispatch.
- **Resolve a bot thread after replying.** Rejected for ADR 0080 point 7's
  reason. A resolved thread drops out of the next read, so a wrong decline
  would vanish unseen.
- **A separate verification pass per bot comment.** Rejected. It costs a
  whole pass of tokens for what the worker's framing and the reviewer's
  merit check already cover.
- **A new `verified` disposition.** Rejected. The reply body carries the
  evidence, so the disposition grammar stays as it is.
- **Keep bots behind #382's role filter.** Rejected. A bot never holds a
  role, so the knob would stop working the day #382 lands.
- **Exempt every bot from #382, `github-actions` included.** Rejected.
  It leaves a workflow relay path for outside text into the Agent's input.

## Consequences

- A Consumer whose repo requests Copilot sees no change until they opt in.
  An existing `PR_REVIEW_FEEDBACK` Consumer stops seeing bot-only threads.
- With the knob on, a bot-only thread costs more of the worker's effort
  per item than a human's, and more often ends in a decline. That is the
  intent.
- Bot threads spindrift answered stay unresolved, awaiting a reviewer who
  never answers, until a human resolves them.
- Linter output posted inline by `github-actions` (reviewdog and the like)
  is never read. CI checks reach the Agent by their own path.
- A bot comment a human has joined arrives without the stricter rules, on
  the strength of the human's comment. A human who writes only "+1" lends
  that standing to a context-free suggestion. The worker's framing still
  applies to the bot text.
- The forge protocol's review comment and review gain an additive bot
  flag. A third-party forge Connector sets no new capability bit until it
  reports one.
- If #382 lands first, it must carry the bot exemption from point 7, or
  the knob does nothing.

Spec #8188.
