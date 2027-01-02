# Migration Guide

## `MERGE_METHOD` offers only `rebase` (issue #7348)

Every forge that reads `MERGE_METHOD` (`github` and `forgejo`) already refused
`merge` and `squash` at launch, so the knob offered values that could never
work. `rebase` is now the only choice: `perSystem.spindrift.git.merge.method =
"squash"` (or `"merge"`) fails at Nix eval, and `MERGE_METHOD=squash` or
`--merge-method squash` fails the launcher's config validation, instead of
failing when the forge is built. Drop the setting or set it to `rebase`.

## `MERGE_MODE=auto` is checked at startup for every run that can land a PR (issue #8664)

The `MERGE_MODE=auto` check (the repo must allow the forge's native
auto-merge) used to run only in bare `spindrift dispatch`. It is now the
`auto-merge` launch gate, so `spindrift dispatch <n>`, `spindrift recover`, the
Butler, and bare `dispatch` (continuous or not) all refuse at startup, before
any Box runs. A run that used to start, finish its Pass, and settle
`merge-blocked` now exits at once with `MERGE_MODE=auto: the repo does not
allow auto-merge`. A check that cannot reach the forge also refuses the launch
(`spindrift doctor` reports it as a connectivity failure, exit 3). Research and Security runs land no PR and are not held. `spindrift
preview` and `spindrift doctor` enforce and report the gate too: doctor lists
an `auto-merge` row under `--verbose` only when `MERGE_MODE=auto`.

To clear it, enable auto-merge on the repo (on Forgejo, the `MERGE_METHOD`
merge style), or set `MERGE_MODE=manual` or `immediate`. A setting that
changes mid-run still settles `merge-blocked` at merge time.

## A GitHub, Forgejo or Connector-forge Box's mirror has HEAD at the base branch (issue #8637)

The per-Pass `/repo` mirror of a GitHub, Forgejo or Connector forge is now
seeded the way the `git` forge's already was: every remote branch is fetched,
the base branch is checked to exist, and the mirror's `HEAD` points at the base
branch. It used to be a bare clone, so `HEAD` was the remote's default branch.
A Box's clone of `/repo` now checks out the base branch even when that is not
the default branch, and no tag is fetched explicitly, so only tags that point
into fetched branch history arrive. The `git` and `local` forges' mirror
contents are unchanged; the `git` forge's missing-base error gains the
`, whose default branch is "Y"` suffix the other forges' now carry.

Nothing in spindrift depended on the old shape. A Consumer needs to act only if
a custom prompt or Box hook read a tag, or the remote's default branch through
`origin/HEAD`, from the clone of `/repo`.

A base branch missing from the remote now fails at the fetch step, as
`seed mirror: host-side fetch of the <forge> Target repo: base branch "X" is
not on the remote <url>, whose default branch is "Y"`. It used to read `base
branch "X" is not on the <forge> Target repo, whose default branch is "Y"`. A
script matching the old text needs the new one.

## `forge.checks` carries the CI run URL (issue #8595)

Each merge-gate poll now makes one `forge.checks` call and takes both the
rollup state and the CI run link from it, where it made `forge.checks` and
`forge.ciRun`. No action is needed for a Consumer.

Connector authors: protocol 0.4.2 adds an optional `ciRun` string on the
`forge.checks` rollup, the head commit's CI run URL as `forge.ciRun` answers
it. A Connector that does not send it keeps working: core reads `forge.ciRun`
separately, as before.

## An absent Box under `dispatch --no-build` now exits 8, not 1 (issue #8465)

A `spindrift dispatch --no-build` run (and `research`, `butler`, `security`)
that finds its Box, or its Connector sandbox, absent now exits 8
(`box-absent`) instead of 1, before anything touches the tracker. A wrapper
script branching on exit 1 to detect an unbuilt Box needs to check for 8
instead. The error also names the Connector sandbox when that is what is
missing, and points at `spindrift build`.

## A mistyped `byName` or backend row key now fails evaluation (issue #8442)

Two inputs that `mkHarness` used to accept silently now fail evaluation with
a message that names the stray key:

- **`byName` beside an explicit `roster`.** The shorthand is checked even
  though the `roster` wins, so an agent name that is not on the roster
  (`byName.wroker.model`) or a field other than `model` and `effort`
  (`byName.worker.mode`) is refused. Before, only a build with no `roster`
  looked at `byName`, and the typo vanished.
- **A `backendRows` row, or a Connector row, with a key spindrift does not
  read.** A typo such as `credentialEvn` is refused, and the message lists the
  valid keys. Before, the setting was dropped and the row built without it.

Fix the typo; a Consumer config with no stray key evaluates unchanged. The
retired `shadow`, `shadowEvery` and `primary` switches on a `backendRows` row
are still accepted and ignored, not refused.

## Research allows `unclear` only when an answer flips the verdict (issue #8391)

Both research prompts now render a rule for `unclear`
(`${RESEARCH_UNCLEAR_RULE_STEP}`, from `fragments/research-unclear-rule.md`)
right after the worth-doing bar. The researcher renders `unclear` only when a
human's answer would flip the verdict between `recommend` and `reject`, it
cannot find the answer itself, and the comment's Open questions section says
which answer leads to which verdict and what happens if nobody answers. A
finding that fails the bar whatever the answer is a `reject`. Expect fewer
`unclear` verdicts; no verdict, label, outcome field or schema changes.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` that ships its own `research-prompt.md` or
`research-self-contained-prompt.md` renders no rule until it carries
`${RESEARCH_UNCLEAR_RULE_STEP}` after `${RESEARCH_WORTH_BAR_STEP}`, and it
needs `fragments/research-unclear-rule.md` copied in from
`templates/default/prompts/fragments/`. A custom `RESEARCH_VERDICTS` set still
gets the rule, because it sits outside the verdict descriptions.

## Research searches the tracker for a duplicate before its verdict (issue #8390)

Both research prompts now render a `# DUPLICATE SEARCH` step
(`${RESEARCH_DEDUP_STEP}`) right before the verdict. Where the Signal socket's
issue search reaches the Box, the researcher searches open and closed issues
for the same work, and a hit that covers it is a `reject` whose rationale
opens with `duplicate #N`. Where no search reaches the Box (the `log` carrier,
the `local` tracker) or the search fails (a host refusal or a transport
error), the verdict comment states that no duplicate search ran. Expect research to close more findings as
duplicates; no verdict, label, outcome field or schema changes.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` that ships its own `research-prompt.md` or
`research-self-contained-prompt.md` renders no search until it carries
`${RESEARCH_DEDUP_STEP}` before its verdict step, and it needs
`fragments/research-dedup.md` and `fragments/research-dedup-unsearchable.md`
copied in from `templates/default/prompts/fragments/` (and
`fragments/local/research-dedup.md` for the `local` tracker).

## Review triage drops findings that fail the worth-doing bar (issue #8388)

The work prompt's review triage now renders the same worth-doing bar the
research prompts carry (`${RESEARCH_WORTH_BAR_STEP}`, spliced into
`fragments/review-loop-orchestrator.md`). Triage used to drop a Non-blocking
finding only when it was correct but trivial and out of scope; it now drops
any out-of-scope finding that fails the bar, such as a thin refactor or a
change with no consequence. Expect review to file fewer findings, and so fewer
Research dispatches that end in `reject`. A dropped finding is recorded only
on its `/tmp/dispositions.md` line, which opens with the bar's reason word and
reaches the Dispatch Record; nothing is added to the PR body. A finding the
work loop is merely unsure about is still escalated, not dropped: filed with
a Filer, listed in the PR body without one. A security finding is never
dropped this way. The round-aware tiebreak between fixing inline and
filing is unchanged.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` that ships its own `fragments/review-loop-orchestrator.md`
keeps the old drop rule until you copy the new one in; it also needs
`fragments/research-worth-bar.md`, or the bar renders empty. Rewording or
emptying your copy of `research-worth-bar.md` changes the bar for research and
review triage together.

## Research rejects already-fixed and wrong-fix findings and only narrows scope (issue #8389)

The research worth-doing bar (`fragments/research-worth-bar.md`) gains rules
for the issue itself. A finding whose original problem is already fixed is a
`reject` with the reason `already-fixed`, rather than a `recommend` rebuilt
from whatever is left over; a finding whose titled change is wrong is a
`reject` with the reason `wrong-fix`. A real problem with an oversized fix is
a `recommend` scoped to its smallest fix, which replaces the issue's
acceptance criteria, and sharpened acceptance criteria never add tests, docs
or call sites the issue did not ask for. With a Filer provisioned, a leftover
reaches it only when it clears the bar by itself. Expect research to close
more findings and to recommend narrower work; no verdict, label, outcome
field or schema changes.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` that ships its own `fragments/research-worth-bar.md`,
`fragments/research-file-issues-relay.md` or
`fragments/research-file-issues-relay-socket.md` keeps its old wording; copy
the new files in from `templates/default/prompts/fragments/` to get these
rules.

## Research rejects findings that are true but not worth doing (issue #8387)

Both research prompts now render a worth-doing bar
(`${RESEARCH_WORTH_BAR_STEP}`, from `fragments/research-worth-bar.md`) after
the verdict contract. A finding must name a concrete consequence of never
doing it, in a supported configuration, to earn `recommend`; a refactor must
name what it deletes or which next change it eases; a true finding that fails
the bar is a `reject`. Expect research to close more findings: `reject` closes
the issue exactly as it does today, and no verdict, label, outcome field or
schema is added or removed. Each reject rationale now opens with one reason
from `already-fixed`, `duplicate #N`, `no-consequence`, `thin-refactor` or
`wrong-fix`; that is prose for a human and nothing parses it. The same bar
applies to findings the researcher hands to the Filer. The default `recommend`
description now reads "true and worth its cost, now enriched with real
context; promote it." instead of "relevant, now enriched with real context;
promote it." A custom `RESEARCH_VERDICTS` set keeps its own descriptions and
still gets the bar, because the bar sits outside them.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` mounts over the baked prompts with no fallback, so it
must copy `fragments/research-worth-bar.md` in (from
`templates/default/prompts/fragments/`) to get the bar; without it the Box
silently gets none, even with up-to-date templates. An override that ships its
own `research-prompt.md` or `research-self-contained-prompt.md` keeps working,
but without `${RESEARCH_WORTH_BAR_STEP}` (the standard placement is just ahead
of `# POST THE VERDICT`) the Box gets no bar. The prompt contract has no row
for it, so nothing warns. To reword the bar, edit your copy of the fragment.
To drop the bar, leave the fragment out (a missing fragment renders empty) or
ship it empty. Fully restoring the old wording of `recommend` also needs a
custom `RESEARCH_VERDICTS` set carrying the old description ("relevant, now
enriched with real context; promote it.").

## A worker follows a research verdict's narrower scope (issue #8392)

The work prompt's CONTEXT section now tells the Box that when the issue's
comment snapshot holds a research verdict comment, that comment's Context for
a worker section sets the scope. Where it is narrower than the issue body's
acceptance criteria, the narrower scope wins. A verdict only ever narrows the
work and never widens it, since any commenter could post a comment that looks
like a verdict. There is no new prompt variable and no new parsing step: the
Box recognises a verdict comment by reading the snapshot itself, and the
last-10-comment snapshot is unchanged.

No action is needed unless you override the prompt directory. An override that
ships its own `issue-prompt.md` keeps working, but the Box won't follow a
verdict's narrower scope. Copy the paragraph from the CONTEXT section of
`templates/default/prompts/issue-prompt.md` into yours.

## PR bodies open with a plain summary paragraph (issue #8336)

The issue prompt now asks the Box to open the PR body with one short plain
paragraph (no heading, two to five sentences, written for a teammate who has
read neither the issue nor the diff), then the issue reference, then the
detail. Where the Target repo's `AGENTS.md` or `CLAUDE.md` say how a PR body
should read, the Box follows them instead. The new
`${PR_BODY_SUMMARY_STEP}` renders as step 3 of `OPEN A PULL REQUEST`, and the
issue-reference step moves to step 4 and no longer says "Summarize what
changed".

No action is needed unless you override the prompt directory. An override that
ships its own `issue-prompt.md` keeps working, but without the new variable
the Box gets no summary step. The prompt contract has no row for it, so
nothing warns. Add `${PR_BODY_SUMMARY_STEP}` ahead of
`${PR_BODY_CLOSES_STEP}` in the `OPEN A PULL REQUEST` section of your issue
prompt; diff `templates/default/prompts/` against your copy for the exact
placement. An override that ships its own copies of the issue-reference
fragments (`pr-body-closes.md`, `local/pr-body-issue-ref.md`,
`local/pr-body-no-issue-ref.md`), or a tracker Connector built from the
scaffold, may want to drop the "Summarize what changed" wording from them and
renumber them to step 4.

## Recover fires from `agent-recover-trigger`, not `agent-recover` (issue #8274)

`agent-recover.yml` (GitHub and Forgejo), the daemon's recover kind, and a
bare `spindrift recover` now pick up issues labeled `agent-recover-trigger`,
not `agent-recover`. Applying plain `agent-recover` no longer fires anything.
The claim strips `agent-recover-trigger` so it self-clears; re-apply it to
retry.

Target repos must create the `agent-recover-trigger` label before recover
by label works again: `spindrift doctor` offers to create it (it is advisory,
so a missing one never fails the check), or run `gh label create
agent-recover-trigger`. The old `agent-recover` label can be deleted.

## `agent-recover` is back as the queue-mode recover label (issue #8545)

Issue #8274 moved every recover pickup to `agent-recover-trigger`. Two labels
now ask for a recover, each with its own consumer:

- `agent-recover` is queue mode again. The daemon's recover kind, `spindrift
  demand` (which counts an open `agent-recover` issue with a free lock as
  recover demand), a recover Child started by Katabatic, and a bare `spindrift
  recover` pick it up. The claim clears it. With nothing to adopt, the issue
  parks at `agent-failed` with a comment telling you to re-apply
  `agent-recover`. Queue mode ignores `agent-recover-trigger`.
- `agent-recover-trigger` fires only the Actions workflows
  (`agent-recover.yml` on GitHub and Forgejo), and their park comment names it.
  Nothing on the host picks it up.

Every claim strips both labels. Keep the `agent-recover` label you created
before #8274, or create it: `spindrift doctor` lists both as advisory and
offers to create either, and a missing one fails only if you list it in
`requiredLabels`. This supersedes the #8274 note that `agent-recover` can be
deleted. Recovering an `agent-failed` issue from its outbox, `--include-stranded`
adoption, the workflow file names, and the rule that `agent-in-progress` alone
is never adopted are unchanged.

## Prompts frame automated reviewer comments as claims to verify (issue #8198)

When the PR review text holds an `automated reviewer` comment, the prompts now
tell the Box to treat it as a claim to check, not a request. Two new
variables render this, each empty unless `PR_REVIEW_AUTOMATED` is set (it
follows the rendered text, not `PR_REVIEW_BOT_FEEDBACK`, so a mixed thread
with the knob off gets them):
`${THREAD_DISPOSITIONS_AUTOMATED_STEP}` in `issue-prompt.md` and
`fix-prompt.md`, right after `${THREAD_DISPOSITIONS_SOCKET_STEP}`, and
`${THREAD_DISPOSITIONS_AUTOMATED_REVIEW_STEP}` in `review-prompt.md`, right
after `${THREAD_DISPOSITIONS_REVIEW_STEP}`. The worker declines a claim that
fails, is out of scope or is doubtful, and says what it checked when it marks
a bot-only thread `addressed`; the reviewer blocks an `addressed` bot-only
thread whose change was not warranted.

No action is needed unless you override the prompt directory. An override that
ships its own `issue-prompt.md`, `fix-prompt.md` or `review-prompt.md` keeps
working, but without the new variables the Box gets no claim framing and the
reviewer no merit check. The prompt contract has no row for them, so nothing
warns. Add `${THREAD_DISPOSITIONS_AUTOMATED_STEP}` after
`${THREAD_DISPOSITIONS_SOCKET_STEP}` in your issue and fix prompts and
`${THREAD_DISPOSITIONS_AUTOMATED_REVIEW_STEP}` after
`${THREAD_DISPOSITIONS_REVIEW_STEP}` in your review prompt; diff
`templates/default/prompts/` against your copies for the exact placement.

## PR review text drops automated reviewers' feedback (issue #8196)

With `PR_REVIEW_FEEDBACK` on, the PR review text no longer carries an
automated reviewer's feedback. Comments by the `github-actions` bot are always
dropped (except spindrift's own replies), as are threads with a bot comment
and no human comment, and review summaries a bot left. A thread a human has
joined stays, with each bot comment line tagged `author (created-at, automated
reviewer): body`. When a tagged comment survives, the Launcher sets
`PR_REVIEW_AUTOMATED=1` on the Box, the prompt gate for the automated-reviewer
text. No action is needed; a later release adds an opt-in to read automated
reviewers' comments.

Connector authors: protocol 0.4.1 adds an optional `bot` boolean on
`forge.reviewThreads` review comments and reviews. A Connector that does not
set it reports every author as human, so none of its feedback is dropped.

## Prompts require a Thread disposition per open PR review item (issue #8154)

With `PR_REVIEW_FEEDBACK` on, a Dispatch that carries PR review text now asks
the Box to answer each open review item with a Thread disposition (addressed,
declined with a reason, or no-response-needed), sent as `driver-exec signal
thread-reply` under the socket carrier or as `SPINDRIFT_THREAD_REPLY` marker
lines under the log carrier, and the reviewer blocks the review pass on an
item left unanswered. The prompts render this
through three new variables, each empty when the Dispatch has no PR review
text: `${THREAD_DISPOSITIONS_STEP}` (log carrier) and `${THREAD_DISPOSITIONS_SOCKET_STEP}`
(socket carrier) in `issue-prompt.md` (right before `# CHECK`) and `fix-prompt.md` (right
before the shared-contract paragraph that opens at COMMS), and
`${THREAD_DISPOSITIONS_REVIEW_STEP}` at the start of `review-prompt.md`'s
Severity paragraph. Both carrier fragments splice the shared
`thread-dispositions-answer.md` and `thread-dispositions-record.md`. The
dispositions land on the Dispatch result; nothing posts them to the forge yet.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` (or `perSystem.spindrift.agents.promptDir`) override
that ships its own `issue-prompt.md`, `fix-prompt.md` or `review-prompt.md`
keeps working, but a Dispatch with PR review text trips the prompt-contract
warn and the Box is never told to send dispositions. Restore them by adding
`${THREAD_DISPOSITIONS_STEP}${THREAD_DISPOSITIONS_SOCKET_STEP}` to your issue
and fix prompts and `${THREAD_DISPOSITIONS_REVIEW_STEP}` to your review
prompt; diff `templates/default/prompts/` against your copies for the exact
placement.

## The scout prompt drops the skill preamble (issue #8006)

`scout-prompt.md` no longer opens with `${SKILL_PREAMBLE}`. A custom
`scout-prompt.md` override copied from the previous default should drop it.
`${SKILL_PREAMBLE}` still renders for the worker, issue, fix and
conflict-resolve prompts, so a leftover does not fail assembly: it keeps
offering skills the scout has no Skill tool to invoke. The same rule holds for
any custom roster entry whose `tools` list omits `Skill`: keep
`${SKILL_PREAMBLE}` out of its prompt. The
`roster-no-skill-grant-omits-skill-preamble` check reads only the default
templates (`templates/default/prompts`), so it does not catch a consumer
override.

## The github Connector reads `X-RateLimit-Remaining`, so re-accept its Routes (issue #7997)

**Every github Route now declares the `X-RateLimit-Remaining` response header,
so the Connector can class a rate-limited 403 as rate-limited rather than as an
auth failure.**

- **Re-run `spindrift connectors accept` and commit the diff** to
  `spindrift-connector-routes.json`. Until you do, `spindrift doctor` reports
  `connector-routes-widened[github]` as an advisory (it refuses nothing), with a
  `+` line for each github Route, because your baseline records those Routes
  without the header.
- **The same re-accept also records the `rollup` document change from issue
  #7927**, which adds each check's step count to flag a check that never
  started, so a diff line touching the rollup Route is expected.

## Shadow and primary mode are gone: every Driver runs as its Connector (issue #6879)

With claude, opencode and pi all hosted as Connectors, no native Strategy is
left to shadow or replace, so the shadow comparator, primary mode and the replay
verb are deleted. See [Driver rows on a
Connector](docs/reference.md#driver-rows-on-a-connector).

What changed for a Consumer:

- **`shadow`, `shadowEvery` and `primary` are refused on every row.** Setting
  `spindrift.connectors.<name>.shadow`, `.shadowEvery` or `.primary`, on a
  Driver or a backend row, fails evaluation, naming each switch it sets:

  ``Connector '<name>': `<switches>` cannot be set: the switch is retired, since
  <name> is Connector-only, with no native implementation to shadow or replace.
  Delete the setting from spindrift.connectors.<name>.``

  Delete the line; the row runs as its Connector without it. A Consumer config
  that never set them evaluates unchanged. The options stay declared only to
  carry this message.
- **`mkHarness` no longer takes `shadowDrivers` or `primaryDrivers`.** Passing
  either to `mkHarness` directly is now an unexpected-argument evaluation error,
  since the function accepts no undeclared arguments. `spindrift.connectors`
  never needed them; drop them from a hand-written `mkHarness` call.
- **`spindrift shadow-replay` is removed**, with its `--driver` and
  `--connector` flags. Running it prints `unknown subcommand: shadow-replay`
  and the usage text, and exits non-zero. A `.shadow-replay.jsonl` sidecar left
  beside an archived log is no longer written; delete it when convenient.
- **No shadow records are written.** The `shadow_divergence` and
  `shadow_summary` host ops are gone, so a Pass log carries neither and no
  Driver compares a Pass against a native decode. Nothing reads one in an
  archived log either.
- **A stale Driver rows file fails to load.** A `driverRows` entry in the
  launcher input document or the Box's rows file that still carries `shadow` or
  `primary` is rejected as an unknown field, so regenerate it with the new core.
- **The reference sections are gone.** `Shadow mode`, `Driver replay`,
  `Replaying archived Pass logs` and `Driver primary mode` no longer exist, so
  the anchors `docs/reference.md#shadow-mode`, `#driver-replay`,
  `#replaying-archived-pass-logs` and `#driver-primary-mode` no longer resolve.
  `Authoring a new Driver` now walks through copying a Driver Connector.

## The native opencode Strategy is gone: opencode runs through its Connector (issue #6877)

opencode's host half is its Connector for every Consumer; the native Strategy
is deleted, and no native Driver Strategy remains. See [Driver rows on a
Connector](docs/reference.md#driver-rows-on-a-connector).

What changed for a Consumer:

- **The opencode row is always rendered.** `mkHarness` uses your
  `driverRows.opencode` if set, else the batteries flake's, whichever Driver is
  selected. A row whose module does not evaluate fails evaluation, naming the
  opencode Driver's host half; a row with no `module` (for example one set to
  the core entry) fails evaluation instead of falling back to the batteries
  row, so set a row with a `module` or drop the override. A Connector that
  fails to load fails the run with `DRIVER "opencode": ...`, with no fallback
  to a native Strategy.
- **`shadow` and `primary` on opencode are refused.** With no native Strategy
  there is nothing to compare against or replace, so
  `spindrift.connectors.opencode.shadow` and `.primary`, and `shadowDrivers` or
  `primaryDrivers` naming `opencode`, now fail evaluation. Delete them.
- **`spindrift shadow-replay --driver opencode` is refused.** It reports
  `driver "opencode" has no native Strategy to compare against` and exits
  non-zero. (Superseded by issue #6879: the verb is removed.)
- **A resumed opencode Pass starts cold.** The Box no longer looks up the
  earlier session in `OPENCODE_DB`, so the outcome nudge, the PR-intent nudge
  and the fix box run the cold-context flow instead of `--session <id>`. The
  initial run still pins its `--title`, and `OPENCODE_DB` still relocates
  opencode's own store into the session cache directory. spindrift's own
  dogfood has worked this way since the switch in #7000.

## The native pi Strategy is gone: pi runs through its Connector (issue #6878)

pi's host half is its Connector for every Consumer; the native Strategy and its
stream filter are deleted. See [Driver rows on a
Connector](docs/reference.md#driver-rows-on-a-connector).

What changed for a Consumer:

- **The pi row is always rendered.** `mkHarness` uses your `driverRows.pi` if
  set, else the batteries flake's, whichever Driver is selected. A row whose
  module does not evaluate fails evaluation, naming the pi Driver's host half;
  a row with no `module` (for example one set to the core entry) fails
  evaluation instead of falling back to the batteries row, so set a row with a
  `module` or drop the override. A Connector that fails to load fails the run
  with `DRIVER "pi": ...`, and a stream filter that fails mid-Pass fails the
  Pass, with no fallback to a native Strategy.
- **`shadow` and `primary` on pi are refused.** With no native Strategy there
  is nothing to compare against or replace, so
  `spindrift.connectors.pi.shadow` and `.primary`, and `shadowDrivers` or
  `primaryDrivers` naming `pi`, now fail evaluation. Delete them.
- **`spindrift shadow-replay --driver pi` is refused.** It reports
  `driver "pi" has no native Strategy to compare against` and exits non-zero.
  (Superseded by issue #6879: the verb is removed.)

## A cross-repo blocker holds its dependent until it closes (issue #7751)

A `## Blocked by` bullet or native dependency naming another repo's issue
(`owner/repo#N`) used to be skipped with a stderr warning, so the dependent
dispatched straight away. It is now a real blocker. On the `github` tracker
the dependent waits until that issue closes, read with the tracker's own
credential; a repo the credential cannot read holds the dependent. Forgejo
and `local` cannot read another repo's issues, so a cross-repo blocker there
holds the dependent with an `unresolvable blocker` notice. To release such a
dependent, close the blocker or remove the bullet or dependency. See [ADR
0078](docs/adr/0078-a-cross-repo-blocker-resolves-closed-only-through-a-read-only-session.md).

## The deprecated per-backend fragment variables are removed (issue #7059)

The 27 per-backend fragment variables that slot variables replaced from 0.29.0,
such as `${ISSUE_READ_GITHUB_STEP}` in favour of `${ISSUE_READ_STEP}`, are
removed in 0.36.2, along with the fallback that read each from its old root
file in `fragments/`. They no longer render or warn: a `prompt` arg, fragment
file, chore file or override prompt directory that still names one fails the
build and prompt assembly, like any other removed fragment variable. Replace
each with its slot variable and move any old fragment file to its new path,
using the tables in [Backend-varying prompt steps are slot
variables](#backend-varying-prompt-steps-are-slot-variables-issues-5646-5647).
A Consumer on the shipped prompts is unaffected.

## The coordinator, reviewer, and worker default to the 5.5 models (issue #7750)

Three default models moved to the 5.5 generation:

| Role | Old default | New default |
| --- | --- | --- |
| Coordinator (`MODEL`) | `claude-sonnet-5` | `claude-sonnet-5-5` |
| Reviewer (`REVIEW_MODEL`) | `claude-opus-5` | `claude-opus-5-5` |
| Worker (`WORKER_MODEL`) | `claude-sonnet-5` | `claude-sonnet-5-5` |

A Consumer that relies on the defaults now gets the new models after
upgrading; nothing needs to change unless you want the old ones. The scout
(`claude-haiku-5-5`) and the opt-in Filer (empty) are unchanged.

To keep a previous model, pin it explicitly in the flake and rebuild the image:

```nix
# Coordinator
perSystem.spindrift.agents.drivers.claude.models.default = "claude-sonnet-5";
# Reviewer (the roster reviewer entry, review-axis, and the review pass)
perSystem.spindrift.agents.drivers.claude.models.byName.reviewer.model =
  "claude-opus-5";
# Worker
perSystem.spindrift.agents.drivers.claude.models.byName.worker.model =
  "claude-sonnet-5";
```

On another Driver, put its name in place of `claude` in those paths.

Only the worker's model is fixed when the image is built. The coordinator can
also be switched back per dispatch by setting `MODEL`, and the review pass by
passing `--review-model claude-opus-5`, with no rebuild.

## The review pass blocks a fix that only widens a timing bound (issue #7702)

`review-prompt.md` now reads each commit's body (`git log
origin/${BASE_BRANCH}..HEAD --format='%h %s%n%n%b'`, not `--oneline`) and
carries a diff-shape trace obligation, **Widened bound as a check fix**, that
blocks a fix whose only change widens a bound; only a timeout, wait, or budget
the test owns can clear, and only with the CHECK guidance's hang-guard evidence
in its commit message.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` (or `perSystem.spindrift.agents.promptDir`) override
that ships its own `review-prompt.md` keeps working but silently loses both
changes: the reviewer sees only commit subjects and never blocks a
widened-bound fix. Restore them by switching the Inputs `git log` line to the
`--format` form and adding the **Widened bound as a check fix** bullet beside
**New error path**; diff `templates/default/prompts/review-prompt.md` against
your copy for the exact text.

## CHECK renders the timing-failure guidance inline when `/check-hygiene` is not baked (issue #7699)

`issue-prompt.md`'s CHECK section now carries `${CHECK_HYGIENE_UNBAKED_STEP}`
right after `${CHECK_HYGIENE_STEP}`. When the `check-hygiene` skill is baked
the new variable renders empty; when it is not (an operator's skills-mount
override shadows it, or it is human-only), it renders
`fragments/check-hygiene-unbaked.md`, the skill's guidance for a check that
fails intermittently or on time. The fix pass's FIX step points at that
guidance too.

No action is needed unless you override the prompt directory. A
`SPINDRIFT_PROMPT_DIR` (or `perSystem.spindrift.agents.promptDir`) override
that ships its own `issue-prompt.md` keeps working but silently loses the
inline fallback when the skill is unbaked: no error, just a CHECK section
with no timing-failure guidance. Restore it by adding
`${CHECK_HYGIENE_UNBAKED_STEP}` immediately after `${CHECK_HYGIENE_STEP}` in
your CHECK section; diff `templates/default/prompts/issue-prompt.md` against
your copy for the exact placement. Adding it is safe in either bakedness
state.

## A third-party backend Connector declares its axes and display name (issue #7647)

**A third-party Connector's backend row must now set `axes` and
`displayName`, and its fragment folder must ship every fragment its declared
axes owe.** A row missing either field fails evaluation, naming the Connector
and the field. A first-party row (github, forgejo, jira) that sets either also
fails, and so does a third-party row named after one of them.

- **Add `axes` and `displayName` to the row.** `axes` is a non-empty list
  drawn from `tracker` and `forge`; `displayName` is a non-empty string.
- **Ship the owed fragments in the row's own folder** (named after the row).
  A `tracker` axis owes `filer-dedup.md`, `pr-body-issue-ref.md` and
  `pr-body-no-issue-ref.md`; a `forge` axis owes `fix-ci-read.md`. Core ships
  these for its own backends only, so a missing one fails evaluation naming
  the Connector and the fragment. The copies in `templates/connector-tracker`
  and `templates/connector-forge` are a starting point.
- **Re-run `spindrift connectors accept`.** The declared axes are now part of
  the row's Route baseline entry, so a baseline accepted before this change
  records no `axes` and the row's axes read as a widening: the launcher and
  daemon refuse to run the Connector until `spindrift connectors accept` is
  re-run.
- **Rename a third-party row named `github`, `forgejo` or `jira`.** A
  first-party name always means the first-party Connector.

```nix
# before
{
  name = "acme";
  module = pkgs: ...;
  routes = import ./routes.nix;
}
# after
{
  name = "acme";
  module = pkgs: ...;
  routes = import ./routes.nix;
  axes = [ "tracker" ];
  displayName = "Acme";
}
```

## A Box is named per checkout, so two Consumers on one host no longer collide (issue #7378)

**A Box's name changes from `agent-issue-<n>` to `agent-<hash>-issue-<n>`,
where `<hash>` is the first 12 hex digits of the SHA-256 of the launcher's
resolved working directory.** That name is the container name on Docker and
Podman and the `spindrift-<name>` cgroup on bwrap. Two checkouts dispatching
the same issue number on one host used to share a name and could stop each
other's Box.

- **A Box started before the upgrade is invisible to the upgraded launcher.**
  Its `IsRunning`, `Kill` (so `Reclaim` on abort) and reconcile liveness look
  only for the new name and miss the old one. Drain in-flight Boxes first: let
  running dispatches finish, or stop them, then upgrade.
- **Remove leftovers by hand** if one slips through: `docker ps --filter
  name=agent-issue-` then `docker rm -f` (the same with `podman`); on bwrap the
  leftover is a `spindrift-agent-issue-<n>` cgroup.
- Anything outside spindrift that matches `docker ps` output against
  `agent-issue-<n>` must match the new form.
- **Two checkouts of the same repository no longer block each other's Box.**
  The old shared name made a second dispatch of the same issue fail with
  `ErrAlreadyRunning`; now only the tracker claim keeps them apart. Start a
  launcher for one Consumer from one directory, too: a different working
  directory (a subdirectory, another worktree) gets a different `<hash>` and
  cannot find that Consumer's orphan Boxes.

## The Network host dials only a public address for a Connector-declared host (issue #7567)

**The host now resolves each destination itself and dials only a public
address, for a host the Connector declared as a literal and for every redirect
hop.** A host a Route takes from an operator-set knob (`{base}`, such as the
Forgejo or Jira base URL) may still resolve anywhere, so a self-hosted
forge or Jira on a private address needs no change.

- **A third-party Connector that declares a literal host on a private,
  loopback or link-local address now fails** with `ErrRouteRefused` and an
  audit `reason` naming the address. Take that host from a knob (a `{base}`
  Route) instead.
- **Behind `HTTP_PROXY`/`HTTPS_PROXY` the check cannot apply**, because the
  host never sees the address the proxy dials. Requests proceed, and the audit
  line's `address_check` says `not applied: proxy`.
- The audit line gains `address_check` and `redirect_status`.

## The Network host refuses a GraphQL body no declared document matches (issue #7566)

**A `POST` Route may declare `documents`, an attrset of name to exact GraphQL
text, and the host then refuses any body whose query is not one of them.** The
github Connector's `POST /graphql` Route declares the 11 documents it sends, so
the Route baseline now records them and a new or changed document counts as a
widening.

- **Re-run `spindrift connectors accept` and commit the diff** to
  `spindrift-connector-routes.json`. Until you do, your baseline records the
  `POST /graphql` Route with no documents, so it admits any GraphQL body and a
  later document change stays silent for you.
- A third-party Connector with a `POST` Route that carries GraphQL may declare
  `documents` on it; a Route without `documents` is unchanged. `documents` is
  allowed on `POST` only and each name needs distinct, non-empty text.

## A Connector registers only as data, never as a flake module (issue #7562)

**A Connector is no longer a flake module: a Consumer lists its data in
`spindrift.connectorData`, and core builds the `spindrift.connectors.<name>`
row from that list alone.** A flake that still imports a Connector's
`flakeModules.default` fails evaluation, because Connector flakes now export a
top-level `connectorData` output instead. `spindrift.flakeModules.default`
still carries github and forgejo, so a Consumer of only those needs no edit.

- **Register a third-party or jira Connector as data.** Keep importing
  `spindrift.flakeModules.default` and drop the Connector's module from
  `imports`. Add its `connectorData` output at flake level.
- **A name registers once.** Importing a Connector twice used to dedup through
  its module key. Two registrations of one name now fail evaluation naming both
  definers, so register each Connector once, and not the batteries' github or
  forgejo again.
- **Import the batteries module once.** `spindrift.flakeModules.default`
  registers github and forgejo, so importing it twice, for example from a
  shared flake-parts module and again from the flake, now fails naming that
  module as both definers instead of deduplicating; import it once.
- **Do not override the list.** `lib.mkForce` or `lib.mkOverride` on
  `spindrift.connectorData` is refused: it would discard other registrations.
- **Set only the switches on a row.** A module may set `shadow`, `shadowEvery`
  and `primary` on `spindrift.connectors.<name>`. Any other key, a
  `lib.mkForce` of the whole row or of one field included, fails naming the
  Connector, the file and the rule. To change a Connector's row, fork its data
  and register the fork (see the forgejo fragments entry below for an example).
  (Superseded by issue #6879: the three switches are retired, so no key is settable.)
- **A Connector author exports `connectorData`.** `core.lib.connectorModule` is
  gone. A `lib.connector` entry returns `data` (plus `package`, `routes` and
  the like) and no `flakeModule`, and the Connector's flake exports
  `connectorData = connector.data;` where it exported `flakeModules.default`.
  Data that sets an unknown key, such as a Box image, hooks or prompts, fails
  with the unknown-key message.

```nix
# before
imports = [
  spindrift.flakeModules.default
  inputs.jira.flakeModules.default
];
# after
imports = [ spindrift.flakeModules.default ];

spindrift.connectorData = [ inputs.jira.connectorData ];
```

The `spindrift quickstart` wizard writes the new form for a chosen Connector.
See [Connector subflake shape](docs/reference.md#connector-subflake-shape).

## The Network host refuses an undeclared request header and hides an undeclared response header (issue #7565)

**A Network Connector's `http_request` now sends and reads only the fixed
header sets plus what its Route declares.** The host refuses a request that
carries a header outside the fixed request set, and a guest reads only the
fixed response set plus the matched Route's `responseHeaders`; any other
response header is absent.

- **Fixed request set:** `Accept`, `Accept-Language`, `Cache-Control`,
  `Content-Type`, `If-Match`, `If-Modified-Since`, `If-None-Match` and
  `If-Unmodified-Since`. Any other header the Connector sends (an API-version
  header, say) needs a `requestHeaders` entry on each Route that carries it.
- **Fixed response set:** `Content-Type`, `Content-Length`, `Content-Range`,
  `Date`, `ETag`, `Last-Modified`, `Link`, `Location` and `Retry-After`. Any
  other header the Connector reads needs a `responseHeaders` entry.
- **Never declarable:** request `Host`, `Cookie`, `Authorization`,
  `Forwarded`, `Via`, `X-Real-IP`, `X-Forwarded-*` and `Proxy-*`; response
  `Set-Cookie` and `Set-Cookie2`. Declaring one fails evaluation.
- Names are case-insensitive. The sets are listed under Network Connectors in
  [Connector protocol](docs/reference.md#connector-protocol).

```nix
# before, in the Connector's connectorData
routes = [
  { method = "GET"; host = "{base}"; path = "/api/v1/repos/{repo}"; }
];
# after: the Connector sends X-Api-Version and reads X-Total-Count
routes = [
  {
    method = "GET"; host = "{base}"; path = "/api/v1/repos/{repo}";
    requestHeaders = [ "X-Api-Version" ];
    responseHeaders = [ "X-Total-Count" ];
  }
];
```

## A third-party backend Connector's credential variable is derived from its name (issue #7560)

**A third-party Connector's backend row no longer names its credential: core
derives it as `<NAME>_TOKEN`, the row name upper-cased with `-` mapped to
`_`.** A row that still sets `backend.credential`, or a direct `mkHarness`
`backendRows` row that sets `credentialEnv`, fails evaluation. A row can no
longer set `firstParty` either: `mkHarness` derives that mark from the wasm.

- **Drop `credential` / `credentialEnv`.** The template-scaffolded
  `connectornameConnectorToken` knob with env
  `SPINDRIFT_<NAME>_CONNECTOR_TOKEN` was named by `backend.credential`.
- **Export the token as `<NAME>_TOKEN`.** The host reads that variable.
- **Optionally rename the own knob's `env` to `<NAME>_TOKEN`.** A secret,
  host-only knob of the Connector's own with that env shows in doctor as the
  row's `credentialKnob`.
- **Rename a row whose derived name collides.** A derived `<NAME>_TOKEN` equal
  to a core knob's env, another row's variable or another Connector's knob
  fails evaluation.

```nix
# before
spindrift.connectors.acme.knobs.acmeConnectorToken = {
  env = "SPINDRIFT_ACME_CONNECTOR_TOKEN";
  secret = true;
  boxEnv = false; # ...
};
spindrift.connectors.acme.backend.credential = "acmeConnectorToken";
# after
spindrift.connectors.acme.knobs.acmeConnectorToken = {
  env = "ACME_TOKEN";
  secret = true;
  boxEnv = false; # ...
};
# no `credential`; the row's credential is ACME_TOKEN
```

## A forge Connector drops `forge.remote` and probes through `Branches` (issue #7510)

**An out-of-tree forge Connector must rebuild against the 0.4 SDK: the
protocol is 0.4.0, and core refuses a 0.3 forge or Driver Connector at the
handshake.** A 0.3 tracker Connector still loads, but a Connector declaring
both tracker and forge capabilities at 0.3 is refused too.

- **Drop `Branches.Remote`.** `forge.remote` is gone from the protocol.
- **Move `Probe` from `PRs` to `Branches`.** It is required whenever
  `Branches` is registered (`RegisterBranches` panics without it, and
  `Compose` refuses a forge without it), and it must make a real backend
  request, since a successful probe proves the credential works.

```go
// before
forge.RegisterBranches(forge.Branches{Remote: remote, BranchExists: exists, DeleteBranch: del})
forge.RegisterPRs(forge.PRs{ /* ... */ Probe: probe})
// after
forge.RegisterBranches(forge.Branches{BranchExists: exists, DeleteBranch: del, Probe: probe})
forge.RegisterPRs(forge.PRs{ /* ... */ })
```

## A Driver Connector answers `driver.sessionFlags` as a flag and a value (issue #7507)

**A third-party Driver Connector must declare its session flag names on its
row and answer `SessionFlags` with a `SessionFlag`.** The answer used to be one
string that driver-exec split on whitespace and appended to the agent's argv.
It is now `{flag, value}`, and core refuses any flag name the row does not
declare and any value beginning with `-`.

- **Declare `argvShape.sessionFlags`** on the `spindrift.connectors.<name>.driver`
  row: the list of flag names the answer may carry, `[ ]` for none. A row
  without it fails evaluation.
- **Return `driver.SessionFlag{Flag, Value}`** from the SDK's
  `Strategy.SessionFlags` instead of a string. The zero value renders nothing;
  a `Value` with no `Flag` is refused.

```go
// before
return "--session-id " + id
// after
return driver.SessionFlag{Flag: "--session-id", Value: id}
```

## `SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` is removed: `FORGEJO_TOKEN` authorizes everything (issue #7500)

A forgejo run now takes one token. `FORGEJO_TOKEN` authorizes the forgejo
Connector's requests (tracker and forge) and core git alike, and is read at each
use from the process environment, so a change to `FORGEJO_TOKEN` there reaches
the next request and push; `FORGEJO_TOKEN_CMD` or `SECRET_CMD` runs once at
launch, with no mid-run re-run. The `forgejoConnectorToken` knob and
`SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` are gone, and setting either now fails with
a message naming `FORGEJO_TOKEN`.

The fix: set `FORGEJO_TOKEN=<token with both scope sets>` (or
`FORGEJO_TOKEN_CMD`) and delete `SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` (and its
`_CMD`) from `harness.env`, the flake, and CI secrets. If the two tokens
differed, the one token needs both sets of scopes, as the `FORGEJO_TOKEN` entry
in [`docs/flake-options.md`](docs/flake-options.md) lists them. The sections
below that name the old variable describe earlier releases.

## Server/Data Center jira sites must set `JIRA_DEPLOYMENT=server` (issue #7501)

**A Jira Server/Data Center site must now set `JIRA_DEPLOYMENT=server`
(`issues.jira.deployment = "server"`).** The jira Connector's API dialect no
longer follows `JIRA_EMAIL`. `JIRA_DEPLOYMENT` is `cloud` (the default) or
`server`, and an unset value means Cloud, so a Server/Data Center site that
left `JIRA_EMAIL` empty to get the v2 `/search` dialect now gets Jira Cloud's
search APIs, and its jira runs fail until it sets `server`. A Cloud site needs
nothing for the dialect.

The jira Connector also authorizes with core's own knobs now:

- **`SPINDRIFT_JIRA_CONNECTOR_TOKEN` is renamed `JIRA_TOKEN`** and
  **`SPINDRIFT_JIRA_CONNECTOR_EMAIL` is renamed `JIRA_EMAIL`.** Setting either
  old name, or the token's `_CMD` form, in the environment, `harness.env`, or an
  `--input` document fails launch and `spindrift doctor` (the `removed-knobs`
  check) with a message naming its replacement. Move the
  values over: `JIRA_TOKEN` is the Cloud API token (Server/Data Center: the
  password or token), `JIRA_EMAIL` the Cloud account email (Server/Data Center:
  the username). The row is Basic, so a Server/Data Center Bearer PAT still does
  not work. The host attaches both on every Connector request; the Connector
  never holds them.
- **A `_CMD` recipe moves with the name.** `SPINDRIFT_JIRA_CONNECTOR_TOKEN_CMD`
  becomes `JIRA_TOKEN_CMD`. `JIRA_EMAIL` is not a secret and takes no `_CMD`.
- **`JIRA_TOKEN` is no longer a leftover.** It was required but unused; it is
  now the credential, so a value that was a placeholder must be the real token.

```sh
# before
SPINDRIFT_JIRA_CONNECTOR_TOKEN_CMD="rbw get spindrift-jira"
SPINDRIFT_JIRA_CONNECTOR_EMAIL=me@example.com
# after (Server/Data Center adds JIRA_DEPLOYMENT=server)
JIRA_TOKEN_CMD="rbw get spindrift-jira"
JIRA_EMAIL=me@example.com
```

## The github Connector takes `GH_TOKEN` as its only credential (issue #7499)

A github run now takes one credential, `GH_TOKEN`. The github Connector no
longer has a token of its own: it and every core git op (push, bundle relay,
rebase, merge, mirror seed, Ledger push) read `GH_TOKEN` at the moment of use.
`SPINDRIFT_GITHUB_CONNECTOR_TOKEN` is removed, and setting it fails evaluation
and the launch with a message naming `GH_TOKEN` and this file.

What to do:

- **Delete `SPINDRIFT_GITHUB_CONNECTOR_TOKEN`** wherever you set it:
  `harness.env`, your CI secret and the `env:` entry that passed it to the
  launcher, a `SPINDRIFT_GITHUB_CONNECTOR_TOKEN_CMD` line, and the `SECRET_CMD`
  template's use of it.
- **Keep `GH_TOKEN`, and make it write-capable.** The Connector's writes now run
  on it, so it needs what the old Connector token needed: a fine-grained token
  with Issues, Pull requests and Contents read and write, plus Checks and Commit
  statuses read, or a classic token with `repo` (`public_repo` for a public
  repository). See the permission table in [Backend
  Connectors](docs/reference.md#backend-connectors). A read-only `GH_TOKEN` no
  longer suffices for a github run.
- **A GitHub App installation token now covers the Connector too.** A token
  rotated through `--gh-token-refresh-file` (`GH_TOKEN_REFRESH_FILE`), which the
  runtime re-reads at each use, reaches the
  next Connector request, where the old Connector token never followed it.
  `GH_TOKEN_CMD` and the `SECRET_CMD` template supply `GH_TOKEN` as before; the
  daemon re-runs the command every 30 minutes.

## The Connector record files are renamed from `primary-*` to `connector-*` (issue #7468)

Every launcher process that routes through a Connector writes a record pair
under `.spindrift/logs/`. The stem is now `connector-<backend>-<UTC
stamp>-<pid>` (`.audit.jsonl` and `.log`), not `primary-<backend>-<UTC
stamp>-<pid>`: the files no longer name a primary mode that no backend row
has. Nothing to do on a live host, since new runs write the new names. The
stderr line printed when a record cannot be written begins `Connector
<backend>`, not `primary <backend>`; update any log grep that matches it.

The clean-run recipe in [Backend
Connectors](docs/reference.md#backend-connectors) globs the new prefix, so old
`primary-*` records in an existing log directory or a CI artifact are never
counted. A streak spanning the rename starts over from the first
`connector-*` record. To count older records, rename them:

```sh
for f in .spindrift/logs/primary-github-*; do
  mv "$f" ".spindrift/logs/connector-${f##*/primary-}"
done
```

The recipe's marker comment is now `# connector=github`, where it was
`# primary=github`; copy the recipe afresh rather than patching a saved one.

What else changed:

- **The github Connector write gate is renamed.** The launch gate that checks
  the github Connector's write credential is now `connector-write-github`, not
  `primary-connector-write-github`. The id appears only in `spindrift doctor`
  and launch output (`ok:`, `MISSING:` and warning lines); no setting takes it.
  The gate's warning, error and refusal lines likewise say `the github
  Connector` where they said `the primary github Connector`. Change any log
  grep, alert or script that matches the old id or text. Nothing to do
  otherwise.
- **The reference's `Backend primary mode` section is now [Backend
  Connectors](docs/reference.md#backend-connectors),** since no backend row has
  a primary mode. Point any bookmark or link at
  `docs/reference.md#backend-connectors` instead of
  `docs/reference.md#backend-primary-mode`; the old anchor no longer resolves.
  The generated `harness.env` comments and the quickstart stanza cite the new
  anchor. A `harness.env` you saved earlier still carries the old link in a
  comment, which is harmless; update it when convenient.

## The Route baseline is merge-guarded by default (issue #7465)

The shipped `MERGE_GUARD_PATHS` default now ends in
`spindrift-connector-routes.json`, the accepted Route baseline at the Consumer
flake's root (ADR 0073). A PR that edits it accepts a Connector's wider grant
on the Operator's behalf, so the merge downgrades to manual. Nothing to do on
the default.

If you override the guard paths, the override replaces the whole default:
append the baseline file to your list or edits to it merge unguarded.

```nix
spindrift.git.merge.guardPaths = ".github/**,**/CLAUDE.md,spindrift-connector-routes.json";
```

The same applies to a `MERGE_GUARD_PATHS` environment override. See [Merge
guard](docs/reference.md#merge-guard).

## The backend read shadow is deleted (issue #7456)

No backend keeps a native adapter, so the sampled read shadow that compared a
backend's reads against one is gone. A `github`, `jira` or `forgejo` row that
sets `shadow`, `shadowEvery` or `primary` now fails evaluation, naming each
switch it sets:

``Connector '<name>': `<switches>` cannot be set on a backend row: <name> is
Connector-only, with no native backend to shadow or replace. Delete the setting
from spindrift.connectors.<name>.``

(Superseded by issue #6879: it reworded this and refuses the switches on every row;
the first entry above quotes the current text.)

Delete the line; the row routes through its Connector without it. A Consumer
config that never set them evaluates unchanged.

What else changed:

- **Driver rows keep both switches.** (Superseded by issue #6879: they are retired on
  every row, so `shadow` and `primary` on a `driver` row now fail evaluation
  too.)
- **`mkHarness` ignores them on `backendRows`.** A `shadow`, `shadowEvery` or
  `primary` field on a `backendRows` entry is dropped from the launcher input
  document, not refused.
- **A stale launcher input document fails to load.** A `backends` entry that
  still carries `shadow`, `shadowEvery` or `primary` is rejected, so regenerate
  the document with the new core.
- **No `shadow-<backend>-*.log` is written, and the connector audit line has no
  `shadow` mark.** Archived `shadow_summary` records keep their shape.
  (Superseded by issue #6879: the `shadow_summary` op is deleted.)

See [Backend Connectors](docs/reference.md#backend-connectors).

## The native forgejo tracker is deleted (issue #7122)

forgejo's issue tracker is built only from the forgejo Connector row, as its
Code Forge already was (issue #6868). `spindrift.connectors.forgejo.primary`
is refused, as no native tracker remains to switch: a forgejo row that sets
it fails evaluation with ``Connector 'forgejo': `primary` needs a native backend of the
same name to replace; none is registered`` (since reworded by issues #7456 and #6879, see
the first entry above). Delete the line; the row routes
through the Connector without it. A forgejo Consumer that never set `primary`
evaluates unchanged.

What else changed:

- **An `ISSUE_TRACKER=forgejo` run needs
  `SPINDRIFT_FORGEJO_CONNECTOR_TOKEN`**, as a `CODE_FORGE=forgejo` run does.
- **A missing or `shadow` forgejo row fails the tracker build** with
  `ErrNoConnectorRow`, as it does the forge build. (Superseded by issue #6879:
  `shadow` is refused on every row, so no forgejo row carries it.)

See [The forgejo Connector](docs/reference.md#the-forgejo-connector).

## `CONNECTOR_SANDBOX` is removed (issue #7022)

The Connector sandbox is now always on: every Connector the launcher hosts,
first-party included, loads into it on every runner family, and there is no
in-process fallback. Delete `CONNECTOR_SANDBOX` (env, settings document,
`mkHarness` `defaults`) and the flake option `infra.connector.sandbox` from
your config. A leftover setting is not ignored: it fails preflight (the
`removed-knobs` check of `spindrift doctor`, and eval of the flake surfaces)
naming the knob as removed.

What else changed:

- **A sandbox that cannot start fails the run** with
  `ErrConnectorSandboxStart`, naming the runner. A host that denies bwrap's
  unprivileged user namespaces, or has no sandbox image loaded, now fails
  where an unset `CONNECTOR_SANDBOX` used to load in-process.
- **`spindrift quickstart` defers its Connector checks.** It cannot start a
  sandbox, so its token scope audit and finish-line check say they are deferred
  to `spindrift doctor`.
- **`in_process_loads` is gone** from the read shadow's `shadow_summary` and
  the github primary totals line. Drop it from any script that reads them.

See [Connector sandbox](docs/reference.md#connector-sandbox).

## The Console is removed (issue #7306)

`spindrift console`, the interactive terminal UI for browsing the backlog,
picking issues, and tailing or stopping live Boxes, is gone. The subcommand no
longer exists: `spindrift console` fails with `unknown subcommand: console`,
and `docs/console.md` is deleted. The removal is recorded in [ADR
0076](docs/adr/0076-the-console-is-removed.md) (issue #7306).

What to use instead:

- **Triage and launch from the tracker.** Label an issue `ready-for-agent` to
  make it dispatchable, and `agent-trigger` to fire one CI dispatch run. See
  [Label lifecycle](docs/reference.md#label-lifecycle).
- **Launch one issue by hand.** Run `spindrift dispatch N`, or set
  `ISSUE_NUMBER=N`, in place of picking it in the Console.
- **Keep a pool filled.** Run the daemon, `nix run .#daemon`, which holds
  `MAX_PARALLEL` slots and refills them as work arrives. See
  [Daemon](docs/reference.md#daemon).
- **Watch what is running.** Run the Dashboard, `nix run .#dashboard`, a
  read-only web page of the daemon's status. See
  [Dashboard](docs/reference.md#dashboard).

`CONTINUOUS_DISPATCH` is unaffected: it stays available, deprecated in favour
of the daemon, for operators who want no daemon at all.

A script or shell alias that ran `spindrift console` needs one of the
replacements above.

## Every Consumer carries the forgejo Connector row (issue #6868)

The Code Forge for forgejo is built only from the forgejo Connector; the native
forgejo forge is gone. So that a forgejo Consumer needs no edit, the root
`spindrift.flakeModules.default` now carries the forgejo backend row, as it
does the github one. See [The forgejo
Connector](docs/reference.md#the-forgejo-connector).

What changed for a forgejo Consumer:

- **A run whose `CODE_FORGE` is forgejo needs
  `SPINDRIFT_FORGEJO_CONNECTOR_TOKEN`.** Set it like any secret knob (the
  value, `_CMD`, or `SECRET_CMD`). `FORGEJO_TOKEN` stays git's credential, so
  both are needed. An `ISSUE_TRACKER=forgejo` run needs it too (issue #7122).
- **`MERGE_METHOD` must be `rebase` or unset.** The Connector merges by rebase
  only; the launcher refuses to build the forge for `squash` or `merge`.
- **`primary = true` no longer evaluates** (issue #7122): the native tracker it
  switched is deleted.
- **A forgejo Code Forge needs an https `FORGEJO_BASE_URL`.** The native forge
  accepted `http`; the Connector's routes are https only. With an unset or
  `http` base the forge build fails with `ErrNoConnectorRow` and the cause,
  such as `FORGEJO_BASE_URL must be an https URL`.
- **A forgejo row set `shadow = true` fails the forge build.** With
  `CODE_FORGE=forgejo` it ends in `ErrNoConnectorRow`: a shadow row only
  observes, so drop `shadow`. (Superseded by issue #6879: setting `shadow` on
  any row now fails evaluation.)
- **Importing `core.flakeModules.default` directly has no forgejo row.** A
  forgejo run then fails with `ErrNoConnectorRow`. Only the root
  `flakeModules.default` carries it; a Consumer that also imports the Connector
  through `lib.connector` dedups on the module's `key`.

## The Box token knobs are removed (issue #6902)

`BOX_GH_TOKEN`, `BOX_FORGEJO_TOKEN` and `BOX_FORGE_CREDENTIAL` had no reader
since issues #6900 and #6901: a Box holds no forge credential. They were
deprecated no-ops, and now each fails loudly instead of being ignored. The
image also stops shipping the forge CLIs that went with them.

What changed for a Consumer:

- **Setting any of the three is rejected.** The build (`defaults.boxGhToken`,
  `defaults.boxForgejoToken`, `defaults.boxForgeCredential`,
  `forge.boxForgeCredential`), the launcher at dispatch (from the environment
  or the input document) and `spindrift doctor`'s
  removed-knobs check all fail with a pointer here. Set-but-empty counts. Delete
  the setting: `BOX_GH_TOKEN` and `BOX_FORGEJO_TOKEN` from `harness.env` (and
  `BOX_GH_TOKEN_CMD` and `BOX_FORGEJO_TOKEN_CMD` if you set them),
  `forge.boxForgeCredential` from the flake, and `--box-forge-credential` from
  any command line.
- **Nothing replaces them.** The launcher's own `GH_TOKEN` or `FORGEJO_TOKEN`
  does every forge write. A Box needs no token of its own.
- **The image no longer ships `gh` or `fj`.** The Box has no forge CLI, and
  `box` runs no in-Box CLI setup (`gh auth setup-git`, `fj auth add-key`). The
  read-only `gh` and `fj` shims, which only guarded those CLIs, are gone; the
  `git push` guard stays. Nothing shipped told the agent to run either CLI
  (issue #6901), so a stock prompt is unaffected. A custom prompt or skill that
  runs `gh` or `fj` in the Box now fails with command-not-found; move that step
  to a host-mediated intent, or add the CLI yourself through
  `infra.image.packages` (it will have no credential to use). The build no
  longer rejects a custom override prompt that orders `gh` or `fj` (the
  `forbidden-gh-*` and `forbidden-fj-*` prompt-contract rows are gone), so such
  a prompt fails only at run time; the shipped prompts stay covered by
  `nix/checks/in-box-forge-cli-allowlist.nix`.
- **Backend rows no longer read `boxTokenEnvVar` or `cliPackage`.** Both
  described a Box that held a token and a CLI to use it. An author of a custom
  backend row (or a Connector that declared them) deletes the two fields; a
  stale one is ignored, not rejected. `BOX_GH_TOKEN_CMD` and
  `BOX_FORGEJO_TOKEN_CMD` are likewise ignored now, not rejected. The
  Box env builder now strips every row's host token variable from the Box
  unconditionally.

## The native github adapter is deleted (issue #6888)

The rest of the native github adapter is gone: the github Connector is the only
github implementation, for writes as well as reads, and the ADR 0073 migration
window is closed. A write with no routed github row fails with `ErrNoRoute`
naming the cause, in place of running `gh`. See [The github
Connector](docs/reference.md#the-github-connector) and [Backend
Connectors](docs/reference.md#backend-connectors).

What changed for a Consumer:

- **`primary` on a github row fails evaluation.** The row is Connector-only,
  and there is no native backend of the same name to replace. Drop `primary`;
  it has been a no-op since #7139. A github config that never set `primary`
  evaluates unchanged.
- **The three unrouted cases fail writes too.** A `GH_HOST` other than
  `github.com`, a flake importing `core.flakeModules.default` directly (no
  github row), and a github `shadow` row each fail every read and write with
  `ErrNoRoute`, where writes used to run `gh`. The fixes are the ones listed
  under #6811 below.
- **The launcher no longer brings `gh` on PATH.** The launcher wrapper's host
  closure dropped it. Anything host-side that relied on the wrapper's `gh`,
  such as a `SECRET_CMD` or hook calling `gh`, needs its own. Quickstart still
  tries an ambient `gh auth token` as a token fallback when `gh` is on PATH. The
  Box kept its own `gh` for its open-PR query until #6902 (above).
- **Go callers rename `ErrNoReadRoute` to `ErrNoRoute`.** One identifier now
  covers reads and writes.

## The native github read path is deleted (issue #6811)

Every github read, tracker and forge, goes through the github Connector alone;
the native adapter's read methods are gone. A read with no routed github row
fails with `ErrNoReadRoute` naming the cause, in place of falling back to `gh`.
Native writes were unchanged until #6888, which deletes them too (see above).
See [The github Connector](docs/reference.md#the-github-connector).

What changed for a Consumer:

- **GitHub Enterprise reads fail.** Under a `GH_HOST` other than `github.com`
  the row is dropped, because the Connector's Routes pin `api.github.com`, and
  reads fail with `ErrNoReadRoute`. GitHub Enterprise is not served until the
  Connector's Routes cover it.
- **Importing `core.flakeModules.default` directly fails github reads.** Only
  the root `flakeModules.default` carries the github row; import it instead.
- **A github `shadow` row fails every read.** No native read path is left to
  compare against; drop `shadow` from the row. (Superseded by issue #6879:
  setting `shadow` on any row now fails evaluation.)
- **Quickstart needs its baked row.** A `go run` of quickstart, or a run under
  a `GH_HOST` other than `github.com`, fails its probe and token audit with
  `ErrNoReadRoute`.

## The forgejo fragments ship from the forgejo Connector (issue #6867)

The `forgejo/` prompt fragments moved from
`templates/default/prompts/fragments/forgejo/` to
`connectors/forgejo/fragments/forgejo/` (nine files then; the folder now ships
two, `filer-dedup.md` and `fix-ci-read.md`), declared by
`connectors/forgejo/fragments.nix` and contributed through
`spindrift.connectors.forgejo.fragments`, as jira's already are. The Box still
reads them at `prompts/fragments/forgejo/<name>.md`, and no prompt text
changed. A Consumer need not register the forgejo Connector for
them: mkHarness ships the batteries flake's forgejo fragments unless the
Consumer registers its own.

What changed for a Consumer:

- **An override directory must carry the Connector-owned files.** A custom
  `forgejo/<name>.md` in a `SPINDRIFT_PROMPT_DIR` still takes effect, but a
  directory freshly copied from `templates/default/prompts` lacks `forgejo/`
  (and `jira/issue-blocked-comment-relay.md`). Copy them from
  `connectors/<connector>/fragments/<connector>/` in the spindrift
  repository. Without them the two forgejo steps
  (`filer-dedup.md`, `fix-ci-read.md`) render empty with no warning, while a
  missing `jira/issue-blocked-comment-relay.md` quietly falls back to the
  shared IF BLOCKED step, which names a forge token.
- **To change one of these steps in a baked build** (no override directory),
  fork the Connector's fragment directory, declaring only the files you
  change, and register the forgejo Connector's data with the fork as its
  `fragments`: `forgejoData // { fragments = { name = "forgejo"; dir = ./fork;
  shipped."fix-ci-read.md" = [ "forgejo" ]; }; }` in `spindrift.connectorData`.
  Each `<folder>/<fragment>` path the fork declares replaces the batteries
  file, and mkHarness still ships the rest. The batteries root module already
  registers forgejo, so import `core.flakeModules.default` instead and register
  github and your forked forgejo data beside it. A `lib.mkForce` of
  `spindrift.connectors.forgejo.fragments`, or a second forgejo entry in
  `spindrift.connectorData` beside the batteries one, fails evaluation: a row
  is built from its data alone, and a name has one definer.

## The github Connector is the default for every Consumer (issue #7139)

Every non-shadow github row now routes its covered reads and writes through the
github Connector, with or without `primary`, and with no `gh` fallback. See [The
github Connector](docs/reference.md#the-github-connector) and [Backend
Connectors](docs/reference.md#backend-connectors). The native adapter stays in
the build until #6811 and #6888 delete it, so reverting the change restores
native routing.

What changed for a github Consumer:

- **Set `SPINDRIFT_GITHUB_CONNECTOR_TOKEN`** (superseded: issue #7499 removed it
  in favour of `GH_TOKEN`, see the first entry above). Every run whose
  `CODE_FORGE` or `ISSUE_TRACKER` is `github` needs it, where it used to be
  needed only under `shadow` or `primary`. It must be write-capable: see the
  permission table in
  [Backend Connectors](docs/reference.md#backend-connectors). Without
  it the run fails.
- **`MERGE_METHOD=merge` and `squash` are refused at launch.** The Connector
  merges by rebase only. Drop the setting, or use `rebase`.
- **`spindrift.connectors.github.primary` is a no-op.** Keep it or delete it;
  nothing changes either way.
- **`shadow` is unchanged on github.com.** A shadow row stays
  native-authoritative and sampled, and keeps its read-only token rule. Under a
  `GH_HOST` other than `github.com` the row is dropped, so reads are no longer
  sampled there. (Superseded by issue #6879: `shadow` is refused on every row,
  github.com included.)
- **GitHub Enterprise keeps native `gh`.** Under a `GH_HOST` other than
  `github.com` the row is dropped, because the Connector's Routes pin
  `api.github.com`. The run keeps native `gh` and fetches no connector token.
- **Importing `core.flakeModules.default` directly keeps native `gh`.** Only
  the root `flakeModules.default` carries the github row.

## The native claude Strategy is gone: claude runs through its Connector (issue #6799)

claude's host half is its Connector for every Consumer; the native Strategy is
deleted. See [Driver rows on a
Connector](docs/reference.md#driver-rows-on-a-connector).

What changed for a Consumer:

- **The claude row is always rendered.** `mkHarness` uses your
  `driverRows.claude` if set, else the batteries flake's, whichever Driver is
  selected. A host that cannot evaluate its module fails evaluation naming the
  row; a Connector that fails to load fails the run with `DRIVER "claude": ...`,
  with no fallback. A `driverRows.claude` override without a `module` (for
  example one set to the core entry) used to be admitted but now fails
  evaluation instead of falling back to the batteries row; set a row with a
  `module`, or drop the override.
- **`shadow` and `primary` on claude are refused.** With no native Strategy
  there is nothing to compare against or replace, so
  `spindrift.connectors.claude.shadow` and `.primary`, and `shadowDrivers` or
  `primaryDrivers` naming `claude`, now fail evaluation. Delete them.
- **claude `--resume` no longer renders on fix passes.** A resume falls back to
  the cold-context fix flow, with no error (tracked as #6824).

## The native jira adapter is gone: jira runs through its Connector (issue #6858)

`ISSUE_TRACKER=jira` is built from the jira Connector alone; the native jira
adapter is deleted. See [Running jira through its
Connector](docs/reference.md#running-jira-through-its-connector).

What changed for a Jira Consumer:

- **Import the Connector's flake module** (`connectors/jira`) and set
  `JIRA_BASE_URL` to a base the row accepts (see [Running jira through its
  Connector](docs/reference.md#running-jira-through-its-connector)). Without
  the module, or with a base the Connector row rejects,
  the run fails with `ISSUE_TRACKER=jira needs the jira Connector`. Add an
  input whose `core` follows your `spindrift` input (one core in the lock
  graph) and import its module beside the batteries flake's:

  ```nix
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    spindrift.url = "github:jordansmall/spindrift";
    jira = {
      url = "github:jordansmall/spindrift?dir=connectors/jira";
      inputs.core.follows = "spindrift";
    };
  };
  # ...
  imports = [
    spindrift.flakeModules.default
    inputs.jira.flakeModules.default
  ];
  ```
- **Set `JIRA_TOKEN` and `JIRA_EMAIL`.** The Connector authorizes with them
  (Basic) on every jira run. A Server/Data Center site needs a username and
  password or token there, not a Bearer PAT. (This entry first named
  `SPINDRIFT_JIRA_CONNECTOR_TOKEN` and `SPINDRIFT_JIRA_CONNECTOR_EMAIL`; those
  are removed, see [the jira credentials
  entry](#serverdata-center-jira-sites-must-set-jira_deploymentserver-issue-7501).)
- **`JIRA_DEPLOYMENT` selects the API dialect,** `cloud` (the default) or
  `server`; `JIRA_EMAIL` no longer affects it (same entry).
- **`spindrift.connectors.jira.primary` is refused.** Delete it: the
  Connector is always the tracker.

## Read-write Box access is removed (issue #6901)

Every Box is now host-mediated. The Box never pushes, opens a PR, comments,
labels, or files an issue itself: it returns its branch as an outbox bundle and
its issue, verdict and PR intents over the Signal socket, and the launcher does
every forge and tracker write with its own token. See [Read-only
Box](docs/reference.md#read-only-box-box_forge_and_issue_accessread-only).

What changed for a Consumer:

- **`BOX_FORGE_AND_ISSUE_ACCESS=read-write` is rejected.** The build, the
  launcher at dispatch (from the environment, the input document or
  `--box-access`), the daemon at start, and `spindrift doctor`'s removed-knobs
  check all fail with a pointer here. Delete the setting, or set it to
  `read-only`. The knob stays, single-valued, so an explicit `read-only`
  (`forge.boxAccess = "read-only"`, `defaults.boxForgeAndIssueAccess`,
  `--box-access read-only`) keeps working silently and needs no edit.
- **The forge must support bundle relay.** The host-mediation capability check
  that a `read-only` build already ran now runs for every build, and the build
  throws naming the missing seam otherwise. Every built-in combination passes
  (see the list under issue #6899, below).
- **`BOX_GH_TOKEN` and `BOX_FORGEJO_TOKEN` have no reader.** No Box consumes
  them now, so delete both from `harness.env`. Issue #6902 removes the
  deprecated names and `BOX_FORGE_CREDENTIAL`.
- **Four Box env vars are gone.** `BOX_WRITE_ENABLED`, `BOX_HOST_SEEDED_MIRROR`,
  `BOX_GH_TOKEN_OPTIONAL` and `BOX_FORGE_AND_ISSUE_ACCESS` are no longer set in
  the Box (`BOX_FORGE_AND_ISSUE_ACCESS` stays a launcher knob). A Box always
  clones the mirror the launcher seeds, for every code forge, and the direct
  clone path (with `gh` as a git credential helper) is deleted.
- **The outcome backstop and branch recovery never push.** They publish only
  through the outbox bundle, and a forge with no outbox relay makes the
  backstop block instead of falling back to a push. The Box no longer reads
  `MAX_REBASE_ATTEMPTS`, `TRANSIENT_BACKOFF_SECS` or `HOLD_JITTER_SECS` (they
  drove its push retries). The launcher still reads all three:
  `MAX_REBASE_ATTEMPTS` and `TRANSIENT_BACKOFF_SECS` shape its own rebase and
  `recover` retries, and `HOLD_JITTER_SECS` its 429 hold jitter.
- **Settle no longer adopts a Box's own writes.** A PR or research verdict
  comment a Box created itself is not picked up; work reaches the forge only
  through the relay.
- **The prompt's read-write gates and slot variables are removed variables.**
  The `BOX_ACCESS_READ_WRITE`, `BOX_PUSH_READ_WRITE`, `PR_FORGE_READ_WRITE` and
  `*_RW_*` gates, the `_READWRITE` tracker gates and the `FILER_FILE_DIRECT_*`
  gates are gone, as are the variables they filled:
  `COMMIT_PUSH_READ_WRITE_STEP`, `OPEN_PR_CREATE_DIRECT_STEP`,
  `OPEN_PR_PUSH_READ_WRITE_STEP`, `IF_BLOCKED_PR_DIRECT_STEP`,
  `RESEARCH_VERDICT_STEP`, `ISSUE_BLOCKED_COMMENT_STEP`,
  `FILE_ISSUES_DIRECT_STEP` and the rest that `lib/removed-fragment-vars.nix`
  lists under issue 6901. The deprecated `OPEN_PR_CREATE_READ_WRITE_*` and
  `IF_BLOCKED_PR_READ_WRITE_*` aliases are removed too, since what they
  pointed at is gone. A prompt override that references any of them fails to
  render: delete the reference, because the host-relayed arms
  (`COMMIT_PUSH_READ_ONLY_STEP` and its siblings) render unconditionally.
- **The in-Box forge CLI allowlist is empty.** No shipped fragment tells the
  agent to run `gh` or `fj`, and the allowlist check keeps it that way (see
  [In-Box forge CLI uses](docs/in-box-forge-cli.md)).

What breaks in an override prompt directory: the read-write fragment files are
deleted, and an override copy of one is never read. Each variable above now
renders the host-relayed fragment that sat beside the deleted file, so move
your edits to that file. Where a row lists a `-socket` file, it renders on the
Signal-socket carrier and the other on the log carrier. A deleted file with no
counterpart has no step left to override: delete your copy.

| Deleted file under `fragments/` | Fragment that renders in its place |
| --- | --- |
| `commit-push-git.md` | `commit-push-outbox.md` (a PR or `git` forge), `commit-push-host-mediated.md` (`local`) |
| `if-blocked-push-git.md` | `if-blocked-push-outbox.md`, `if-blocked-push-host-mediated.md` (as above) |
| `if-blocked-triage-git.md` | `if-blocked-triage-outbox.md`, `if-blocked-triage-host-mediated.md` (as above) |
| `land-git-push-git.md` | none: a `git` Box pushes nothing, delete your copy |
| `land-git-stop-read-write.md` | `land-git-stop-read-only.md` |
| `open-pr-push-git.md` | `open-pr-push-outbox.md` |
| `github/open-pr-create.md`, `forgejo/open-pr-create.md` | `open-pr-create-outbox.md`, `open-pr-create-outbox-socket.md` |
| `github/if-blocked-pr.md`, `forgejo/if-blocked-pr.md` | `if-blocked-pr-outbox.md`, `if-blocked-pr-outbox-socket.md` (a forge with PRs); `if-blocked-pr-none.md` already covers one without |
| `outcome-landing-git.md` | `outcome-landing-outbox.md`, `outcome-landing-outbox-socket.md` |
| `outcome-ready-means-git.md` | `outcome-ready-means-outbox.md`, `outcome-ready-means-outbox-socket.md` |
| `if-blocked-outcome-landing-git.md` | `if-blocked-outcome-landing-outbox.md` (a forge with PRs); `if-blocked-outcome-landing-branch.md` already covers one without |
| `github/research-verdict.md`, `forgejo/research-verdict.md` | `research-verdict-relay.md`, `research-verdict-relay-socket.md` (`local/research-verdict-relay*.md` on a `local` tracker) |
| `github/research-outcome-landing.md`, `forgejo/research-outcome-landing.md` | `research-outcome-landing-relayed.md`, `research-outcome-landing-relayed-socket.md` |
| `github/issue-blocked-comment.md`, `forgejo/issue-blocked-comment.md`, `issue-blocked-comment-unwritable.md` | `issue-blocked-comment-relay.md` |
| `file-issues-direct.md` | `file-issues-relay.md`, `file-issues-relay-socket.md` |
| `github/filer-direct-file.md`, `forgejo/filer-direct-file.md` | `filer-file-relay.md`, `filer-file-relay-socket.md` |
| `github/filer-direct-label.md`, `forgejo/filer-direct-label.md` | `filer-label-relay.md` |

The `*-relay*` and `*-outbox*` files are the ones the launcher already
rendered for a read-only Box, so an override of those keeps working.

## A read-only Box holds no forge credential (issue #6900)

The launcher now forwards no forge token to any `read-only` Box: `GH_TOKEN`,
`FORGEJO_TOKEN`, `BOX_GH_TOKEN` and `BOX_FORGEJO_TOKEN` are all absent from
its environment. The Box clones a mirror the launcher fetched host-side, reads
the issue through host-answered Signal-socket verbs, and the launcher does
every forge write with its own token. See [Credential-free read-only
Box](docs/reference.md#credential-free-read-only-box).

What changed for a Consumer:

- **`BOX_GH_TOKEN` and `BOX_FORGEJO_TOKEN` are deprecated.** A `read-only` run
  no longer requires them, so the Box-token check in the entry below is gone;
  you can delete both from `harness.env`.
- **The read-only token gate is gone.** The `read-only-token-github` and
  `read-only-token-forgejo` launch gates no longer run, so `spindrift doctor`
  neither requires nor reports a Box token, and the launcher no longer
  introspects its scopes.
- **`BOX_FORGE_CREDENTIAL` is a deprecated no-op.** It was the opt-in
  (issue #7140) for this behaviour, which is now the only one. Any explicit
  value, `forwarded` or `none`, warns at build, at launch and in doctor and
  changes nothing. Unset it (`forge.boxForgeCredential`,
  `--box-forge-credential`). Issue #6902 removes it.

## The Box's forge access defaults to read-only (issue #6899)

`BOX_FORGE_AND_ISSUE_ACCESS` (`perSystem.spindrift.forge.boxAccess`,
`defaults.boxForgeAndIssueAccess`, `--box-access`) now defaults to `read-only`.
It used to default to `read-write`. Under `read-only` the Box never writes to
the Code Forge or Issue Tracker. It returns its branch as a bundle, and the
launcher pushes it, opens the draft PR, posts the comments, and swaps the
labels with its own token. See [Read-only
Box](docs/reference.md#read-only-box-box_forge_and_issue_accessread-only).

A Consumer that never set the knob is affected. An explicit `read-write` was
deprecated here and is now rejected (issue #6901, above).

If you never set the knob, check three things before you update:

- **No Box token.** A read-only Box needs no `BOX_GH_TOKEN` or
  `BOX_FORGEJO_TOKEN`; it holds no forge credential at all (issue #6900, above).
  The launcher's own token must cover every write it now makes (see [Read-only
  Box token](docs/reference.md#read-only-box-token)).
- **The labels.** The four triage labels must exist, as before (see [Label
  lifecycle](docs/reference.md#label-lifecycle)). A deployment with a Filer
  also needs `agent-review-finding`, because the host files what the Box
  relays. `spindrift doctor` checks both and offers to create them. Trackers
  with no label registry (`local`, `jira`) skip the check.
- **Host mediation support.** The forge must relay bundles and the tracker must
  post comments host-side. Every built-in combination does: the `github`,
  `forgejo`, `local`, and `git` forges, and `jira` alongside a `github`,
  `forgejo`, or `git` forge. The build throws naming the missing seam
  otherwise.

## A knob env var stops the launcher (issue #6623)

ADR 0020's staging is complete. The warning that named an ambient knob env var
(a forgotten shell export, a line in `harness.env`, CI env) while still letting
it win over the flake setting is now an error: `spindrift` and every verb,
`--help` included, exit 6 (`config-invalid`; `doctor` exits 2) before doing
any work when a non-secret knob is set in the launcher's environment. Only
`--version` still answers. (`spindrift --input <document> doctor` likewise
exits 2, not 1, when the document cannot be read or parsed; other verbs keep
1.) The message is one line per knob, for example:

```
MAX_JOBS=5 set in environment — knob env vars are not read; use --max-jobs or dispatch.maxJobs
```

A knob the launcher itself ignores (a daemon-only one such as
`DAEMON_IDLE_FLOOR`) names only its settings path. A set-but-empty value counts
only for a bool knob or one whose empty value disables it (`MEMORY_LIMIT`,
`PIDS_LIMIT`, `MERGE_GUARD_PATHS`); for every other knob an empty export is
still ignored. The flag/settings table in the [ADR 0020
entry](#knob-env-overrides-deprecated-use---flag-or-settings-adr-0020) below
maps every knob, and `spindrift --help --all` lists them. The dev-iteration
overrides follow the same rule: use `--prompt-dir` and `--skills-dir` instead of
`SPINDRIFT_PROMPT_DIR` and `SPINDRIFT_SKILLS_DIR`.

To migrate, remove the export and set the value in your flake's
`perSystem.spindrift` settings, or pass the `--flag` for a single run (`nix run
. -- dispatch --max-jobs 5`). `harness.env` and `harness.<driver>.env` are
sourced and exported by the wrapper, so a non-secret knob assigned in either
one exits 6 too; they now hold secrets (`GH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`,
their `_CMD` forms, and the like) and `DRIVER` only. The wrapper no longer warns
about a Driver-valued knob such as `MODEL` in `harness.env`, since no knob
belongs there; move it to the Driver's `agents.drivers.<name>` settings.

`BOX_SIGNAL_CARRIER` has no settings path, so the launcher takes it as
`--box-signal-carrier log|socket`, and the remedies the launcher prints name that
flag. The daemon is unchanged for operators: it still reads
`BOX_SIGNAL_CARRIER` from its own environment
(`BOX_SIGNAL_CARRIER=log nix run .#daemon` works as before) and forwards it to
each child and to the startup `doctor` preflight as `--box-signal-carrier`
rather than as env. Any other non-secret knob in the daemon's environment that
the input document does not name reaches a child, which exits 6 and halts the
pool as config-invalid, so clear stray knob exports before starting a daemon.

Unaffected: secrets (`GH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, and the rest of the
secret knobs) and non-knob plumbing (`DRIVER`, the `SPINDRIFT_*` internals) are
still read from the environment. The repo's CI workflows and the daemon set no
non-secret knob env var.

The `gh-token-refresher` composite action now exports its token file as
`GH_APP_TOKEN_FILE`, not `GH_TOKEN_REFRESH_FILE` (itself a knob, so exporting it
into a job's environment made the launcher exit 6). A Consumer workflow that read
`$GH_TOKEN_REFRESH_FILE` from the action must read `$GH_APP_TOKEN_FILE` and hand
it to the launcher with `--gh-token-refresh-file "$GH_APP_TOKEN_FILE"`.

## `IMAGE` and exported artifacts no longer reach the launcher (issue #6611)

The launcher now reads every input artifact (`IMAGE_TAG`, `AGENT_FILES`,
`FLAKE_IMAGE_ATTR`, and the rest) from the Launcher input document only.
`IMAGE` is no longer an environment override and has no replacement knob, and
exporting an artifact name in the environment has no effect (`DRIVER` is the
one exception: a bare launcher with no `--input` document still falls back to
an ambient `DRIVER`, ADR 0064, and a baked value always wins over it). The
image a dispatch runs is the one the flake's runner row builds and renders
into the document, so to run a different image, change or rebuild the flake
output (`spindrift build`) instead of exporting `IMAGE`. A bare launcher with no
document no longer falls back to `spindrift:latest` or the `spindrift-nix`
volume. `GITHUB_OUTPUT` is still read from the environment, as GitHub Actions
sets it.

## A Jira tracker's issue-read steps no longer point at GitHub (issue #6344)

On `ISSUE_TRACKER=jira`, `ISSUE_READ_STEP`, `RESEARCH_ISSUE_READ_STEP` and
`SCOUT_ISSUE_READ_STEP` (and the `*_ISSUE_READ_GITHUB_STEP` variables, since
removed in 0.36.2) now render the new root fragments `issue-read-unreadable.md`,
`research-issue-read-unreadable.md` and `scout-issue-read-unreadable.md`,
which say a Jira Box cannot read linked Jira issues, instead of telling it to
pull them via GitHub. `github`, `forgejo` and `local` render unchanged. No
variable is renamed or removed, but a Jira deployment with an override prompt
directory must add those three files to its `fragments/`, or these steps,
including the work prompt's `git log` bullet, render empty.

## A read-only Box on `CODE_FORGE=local` renders the host-mediated commit step (issue #6259)

A read-only Box on a host-mediated forge (`CODE_FORGE=local`) now renders
`commit-push-host-mediated.md` for its COMMIT push step, instead of
`commit-push-outbox.md`. The outbox copy now renders only for a read-only Box
on a PR forge. If your prompt directory overrides `commit-push-outbox.md` and
you run read-only on `local`, move that override to
`commit-push-host-mediated.md`, or a read-only local Box will no longer see it.

## The pi Driver enforces `spawns` (issue #5809)

Under the pi Driver the hook bridge now refuses a `subagent` call naming an
agent outside the caller's `spawns` list, so the default reviewer can no
longer spawn `worker`. As under opencode, a `spawns` target missing from the
roster now fails eval under pi for an entry that can call `subagent`, e.g. a
roster that keeps the default reviewer but opts out `review-axis`; drop the
target from `spawns` or restore it. Such an entry with a blank `description`
also fails eval, since pi could not tell its subagent which entry it is; give
it a description.

## Roster entries take an optional `spawns` key (issue #5368)

A roster entry may now set `spawns`, a list of roster entry names it is
allowed to spawn as subagents. Absent means no declared restriction, which is
today's behaviour. The default `reviewer` declares `spawns = [ "review-axis"
];`; a hand-built `reviewer` entry without it keeps the unscoped behaviour.
A non-list `spawns`, or one holding an element that is not a valid entry name
(a string matching `[a-z0-9-]+`), fails eval with the `invalid-spawns-type`
violation. Under the opencode Driver the declaration renders `task` as a map
allowing only the named entries, so the default reviewer can no longer spawn
`worker`. A `spawns` target missing from the roster now fails eval under
opencode, e.g. a roster that keeps the default reviewer but opts out
`review-axis`; drop the target from `spawns` or restore it.

## Backend-varying prompt steps are slot variables (issues #5646, #5647)

Every prompt step that used to fork per backend, with one variable and one
fragment file per backend, is now a single slot variable. The slot is filled
from the active backend's own fragment folder, `fragments/<backend>/<step>.md`,
or from one shared file at the root of `fragments/` when every backend reads
alike. The shipped prompts already use the slots, so nothing breaks for the
default prompt; this only matters to a Consumer whose prompt directory
(`--prompt-dir`, `SPINDRIFT_PROMPT_DIR`, or
`perSystem.spindrift.agents.promptDir`) overrides a prompt or a fragment.

How a slot finds its file:

- The folder comes from the signal the step is about, not from a backend name:
  the tracker read arm (`ISSUE_TRACKER`) for the issue-read, verdict, blocked
  comment, outcome landing and PR body steps; the tracker Filer arm for the
  Filer steps; `CODE_FORGE` for the fix-ci, open-PR and if-blocked PR steps.
  GitHub's folder is `github`, and a backend that rides another's arm reads
  that folder, so `jira` reads `github/` (there is no `jira/issue-read.md` any
  more).
- A step whose body is the same everywhere is one root file naming the active
  backend with `${FORGE_DISPLAY_NAME}`, the `displayName` of the backend's row
  in `lib/backends/`. A backend folder's own file still wins over the root one.
- A backend with no file for a slot renders an empty step, not an error.

What breaks in an override prompt directory:

- The per-backend variables below were deprecated from 0.29.0 and removed in
  0.36.2. An override that still names one fails the build and prompt
  assembly, as described after the file table below. Replace every variable
  in the left column's row with the one on the right; where one slot replaces
  several variables, an override that named several of them now names the
  slot once.

  | Removed variables | Replacement |
  | --- | --- |
  | `ISSUE_READ_GITHUB_STEP`, `ISSUE_READ_LOCAL_STEP`, `ISSUE_READ_FORGEJO_STEP` | `ISSUE_READ_STEP` |
  | `RESEARCH_ISSUE_READ_GITHUB_STEP`, `RESEARCH_ISSUE_READ_LOCAL_STEP`, `RESEARCH_ISSUE_READ_FORGEJO_STEP` | `RESEARCH_ISSUE_READ_STEP` |
  | `SCOUT_ISSUE_READ_GITHUB_STEP`, `SCOUT_ISSUE_READ_FORGEJO_STEP` | `SCOUT_ISSUE_READ_STEP` |
  | `FILER_DEDUP_SEARCH_STEP`, `FILER_DEDUP_SEARCH_FORGEJO_STEP`, `FILER_DEDUP_SEARCH_LOCAL_STEP` | `FILER_DEDUP_STEP` |
  | `RESEARCH_VERDICT_GITHUB_STEP`, `RESEARCH_VERDICT_FORGEJO_STEP` | `RESEARCH_VERDICT_STEP` (removed in #6901) |
  | `RESEARCH_VERDICT_GITHUB_READONLY_STEP`, `RESEARCH_VERDICT_FORGEJO_READONLY_STEP`, `RESEARCH_VERDICT_LOCAL_STEP` | `RESEARCH_VERDICT_RELAY_STEP` |
  | `RESEARCH_VERDICT_GITHUB_READONLY_SOCKET_STEP`, `RESEARCH_VERDICT_FORGEJO_READONLY_SOCKET_STEP`, `RESEARCH_VERDICT_LOCAL_SOCKET_STEP` | `RESEARCH_VERDICT_RELAY_SOCKET_STEP` |
  | `RESEARCH_OUTCOME_LANDING_GITHUB_STEP`, `RESEARCH_OUTCOME_LANDING_FORGEJO_STEP` | `RESEARCH_OUTCOME_LANDING_STEP` (removed in #6901) |
  | `ISSUE_BLOCKED_COMMENT_GITHUB_STEP`, `ISSUE_BLOCKED_COMMENT_FORGEJO_STEP` | `ISSUE_BLOCKED_COMMENT_STEP` (removed in #6901) |
  | `ISSUE_BLOCKED_COMMENT_GITHUB_READONLY_STEP`, `ISSUE_BLOCKED_COMMENT_FORGEJO_READONLY_STEP`, `ISSUE_BLOCKED_COMMENT_LOCAL_STEP` | `ISSUE_BLOCKED_COMMENT_RELAY_STEP` |
  | `FILER_FILE_DIRECT_STEP`, `FILER_FILE_DIRECT_FORGEJO_STEP` | `FILER_DIRECT_FILE_STEP` (removed in #6901) |
  | `FILER_LABEL_DIRECT_STEP`, `FILER_LABEL_DIRECT_FORGEJO_STEP` | `FILER_DIRECT_LABEL_STEP` (removed in #6901) |
  | `FIX_CI_READ_GITHUB_STEP`, `FIX_CI_READ_FORGEJO_STEP` | `FIX_CI_READ_STEP` |
  | `OPEN_PR_CREATE_READ_WRITE_STEP`, `OPEN_PR_CREATE_READ_WRITE_FORGEJO_STEP` | `OPEN_PR_CREATE_DIRECT_STEP` (removed in #6901) |
  | `IF_BLOCKED_PR_READ_WRITE_STEP`, `IF_BLOCKED_PR_READ_WRITE_FORGEJO_STEP` | `IF_BLOCKED_PR_DIRECT_STEP` (removed in #6901) |
  | `PR_BODY_LOCAL_REF_STEP` | `PR_BODY_ISSUE_REF_STEP` |
  | `PR_BODY_LOCAL_NOREF_STEP` | `PR_BODY_NO_ISSUE_REF_STEP` |
  | `COMMIT_PUSH_LOCAL_STEP` | `COMMIT_PUSH_HOST_MEDIATED_STEP` |
  | `IF_BLOCKED_TRIAGE_LOCAL_STEP` | `IF_BLOCKED_TRIAGE_HOST_MEDIATED_STEP` |
  | `IF_BLOCKED_PUSH_LOCAL_STEP` | `IF_BLOCKED_PUSH_HOST_MEDIATED_STEP` |

  A row marked "removed in #6901", here or in the file table below, went
  earlier than the rest, with read-write Box access: see [Read-write Box
  access is removed](#read-write-box-access-is-removed-issue-6901).

  `lib/removed-fragment-vars.nix` is the authoritative list. Variables not in
  the table, such as `COMMIT_PUSH_READ_ONLY_STEP`, are unchanged.
- The fragment files moved. Most per-backend files are now in the backend's
  folder under a shorter name, and the files that were the same for several
  backends collapsed into one root file:

  | Old file under `fragments/` | New file |
  | --- | --- |
  | `issue-read-github.md`, `issue-read-forgejo.md` | `issue-read.md` |
  | `issue-read-local.md` | `local/issue-read.md` |
  | `research-issue-read-github.md`, `research-issue-read-forgejo.md` | `research-issue-read.md` |
  | `research-issue-read-local.md` | `local/research-issue-read.md` |
  | `scout-issue-read-github.md`, `scout-issue-read-forgejo.md` | `scout-issue-read.md` |
  | `filer-dedup-search.md` | `github/filer-dedup.md` |
  | `filer-dedup-search-forgejo.md` | `forgejo/filer-dedup.md` |
  | `filer-dedup-search-local.md` | `local/filer-dedup.md` |
  | `filer-file-direct.md` | `github/filer-direct-file.md` (removed in #6901) |
  | `filer-file-direct-forgejo.md` | `forgejo/filer-direct-file.md` (removed in #6901) |
  | `filer-label-direct.md` | `github/filer-direct-label.md` (removed in #6901) |
  | `filer-label-direct-forgejo.md` | `forgejo/filer-direct-label.md` (removed in #6901) |
  | `research-verdict-github.md` | `github/research-verdict.md` (removed in #6901) |
  | `research-verdict-forgejo.md` | `forgejo/research-verdict.md` (removed in #6901) |
  | `research-verdict-github-readonly.md`, `research-verdict-forgejo-readonly.md` | `research-verdict-relay.md` |
  | `research-verdict-github-readonly-socket.md`, `research-verdict-forgejo-readonly-socket.md` | `research-verdict-relay-socket.md` |
  | `research-verdict-local.md` | `local/research-verdict-relay.md` |
  | `research-verdict-local-socket.md` | `local/research-verdict-relay-socket.md` |
  | `research-outcome-landing-github.md` | `github/research-outcome-landing.md` (removed in #6901) |
  | `research-outcome-landing-forgejo.md` | `forgejo/research-outcome-landing.md` (removed in #6901) |
  | `issue-blocked-comment-github.md` | `github/issue-blocked-comment.md` (removed in #6901) |
  | `issue-blocked-comment-forgejo.md` | `forgejo/issue-blocked-comment.md` (removed in #6901) |
  | `issue-blocked-comment-github-readonly.md`, `issue-blocked-comment-forgejo-readonly.md` | `issue-blocked-comment-relay.md` |
  | `issue-blocked-comment-local.md` | `local/issue-blocked-comment-relay.md` |
  | `fix-ci-read-github.md` | `github/fix-ci-read.md` |
  | `fix-ci-read-forgejo.md` | `forgejo/fix-ci-read.md` |
  | `open-pr-create-git.md` | `github/open-pr-create.md` (removed in #6901) |
  | `open-pr-create-forgejo.md` | `forgejo/open-pr-create.md` (removed in #6901) |
  | `if-blocked-pr-git.md` | `github/if-blocked-pr.md` (removed in #6901) |
  | `if-blocked-pr-forgejo.md` | `forgejo/if-blocked-pr.md` (removed in #6901) |
  | `pr-body-local-ref.md` | `local/pr-body-issue-ref.md` |
  | `pr-body-local-noref.md` | `local/pr-body-no-issue-ref.md` |
  | `commit-push-local.md` | `commit-push-host-mediated.md` |
  | `if-blocked-triage-local.md` | `if-blocked-triage-host-mediated.md` |
  | `if-blocked-push-local.md` | `if-blocked-push-host-mediated.md` |

  The merged root files use `${FORGE_DISPLAY_NAME}` where the old files named
  a backend, so an override that copies one of them and edits it should keep
  the variable rather than hard-code a name. If your override copies the old
  files, move them to the new paths.
- The slot variables have no old-layout fallback: a directory still on the old
  layout renders `${ISSUE_READ_STEP}` and the other slots empty. The removed
  variables have none either: before 0.36.2 each fell back to its old root
  file when the new path was missing, and that fallback is gone. A runtime
  `--prompt-dir` replaces the whole prompts directory, so it never falls back
  to the shipped files.

A prompt that still names a removed variable fails instead of shipping the
literal `${...}` token to the model. At `nix build`, `mkHarness` fails with an
error naming each offending variable and where it was found: `prompt arg
<name>`, `fragment file <path under fragmentsDir>`, or `chore file <file
name>`. When the launcher assembles a prompt it fails with an error naming the
variable and the label of the prompt (`prompt`, `review prompt`, or `agent
"<name>" prompt`, never a file name). That launcher error is the only check on
a run-time `--prompt-dir` (`SPINDRIFT_PROMPT_DIR`) directory, since eval never
scans one. Delete the reference or switch it to the replacement above.

## Adding the pi Driver to an existing Consumer flake (issue #5486)

This is an opt-in addition, not a breaking change: a Consumer that does not
declare `agents.drivers.pi` evaluates, builds and dispatches exactly as before.
To add `pi` (the nixpkgs `pi-coding-agent` build, taken from your own locked
nixpkgs, with no overlay or extra flake input), declare it beside the Drivers
you already have:

```nix
perSystem.spindrift.agents.drivers.pi.models = {
  default = "github-copilot/claude-opus-4.5";
  byName.scout = { model = "github-copilot/claude-haiku-4.5"; effort = "low"; };
  byName.reviewer.model = "github-copilot/claude-opus-4.5";
};
```

Two things change in evaluation once the flake declares more than one Driver.
A flake still on the single-Driver form (top-level `agents.models.*`,
`agents.bashTimeoutMs` or `agents.driver`) must first move those settings
under `agents.drivers.claude`, since the two forms cannot be mixed. And
`agents.defaultDriver` becomes required: it is inferred only while a single
Driver is declared, so set it to your current Driver (`"claude"`). The new
Driver adds the `.#pi` and `.#pi-daemon` apps and the `spindrift-pi` image;
`nix run .`, `.#daemon` and CI stay on the default Driver.

- Every model pi runs must be `<provider>/<model>`; a bare id such as
  `claude-sonnet-5` fails evaluation. The coordinator, scout and reviewer
  defaults are bare claude ids, so name all three, as above (the review axis
  follows the reviewer).
  The Filer stays off until you give it a model, and a roster `worker` with a
  bare model (its default) is simply not provisioned.
- A role that sets an `effort` needs a model to carry it, and the level must be
  one of `off`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max`.
- Credentials: a Provider API key goes in the Provider's own environment
  variable, required only when a model tier names that Provider. GitHub
  Copilot has no API key and takes `PI_AUTH_CONTENT` instead.

See [The pi Driver](docs/reference.md#the-pi-driver) for the roster, hooks and
[known limits](docs/reference.md#pi-known-limits), and [the Copilot
credential](docs/reference.md#pi-driver-github-copilot-provider-credential).

## The opencode review pass runs at the roster reviewer's effort (issue #5350)

Under `DRIVER=opencode`, the code-owned review pass now runs at the roster
`reviewer` entry's effort (baked as `reasoningEffort:` in `reviewer.md`,
`rosterDefaults.reviewer.effort`, `"high"` by default, passed as `--variant`)
instead of the coordinator's own effort, as under claude. Every Consumer whose
coordinator runs below `high` sees its review pass cost rise unless it pins
`perSystem.spindrift.agents.drivers.opencode.models.reviewEffort` (or the
roster's `reviewer` entry) explicitly. A dispatch-time `REVIEW_EFFORT` still
wins.

## opencode subagents get only their roster tools (issue #5347)

Under `DRIVER=opencode`, a roster entry's `tools` list now becomes a
`permission` map on its agent file, so a subagent is denied any mapped tool
its entry does not list: the default reviewer, scout, Filer and review-axis
can no longer edit files. A roster entry naming a tool the opencode Driver
cannot map (such as `NotebookEdit`) now fails evaluation, naming the agent
and the tool, where it used to evaluate and grant the full tool set. Drop the
unmapped name, or omit `tools` to keep opencode's full tool set. An explicit
`tools = [ ]` now denies every mapped tool. Rosters under claude are
unaffected.

## The opencode Driver now enables the Filer its roster provisions (issue #5330)

Under `DRIVER=opencode`, Filer presence now follows the roster (and
`FILER_MODEL` when no input document is loaded) as it does under claude, so
an opencode Box with a Filer hands it non-blocking findings and the host
files them. On a read-only opencode deployment with a Filer, `spindrift
doctor` now requires the `agent-review-finding` label, so a doctor run that
passed before can fail until you create it. An opencode butler daemon that
refused to start for want of a provisioned Filer now starts. To keep the
Filer off, opt it out of the roster (`model = ""`).

## Roster inline prompts need a unique, bare promptFile (issue #5203)

A roster entry with a non-empty inline `prompt` now fails evaluation when its
`promptFile` contains a `/` (`nested-inline-promptfile`, e.g. `custom/x.md`,
`../x.md`, `/abs/x.md`), or when another inline-prompt entry uses the same
`promptFile` (`duplicate-inline-promptfile`). Such rosters never built: the
image bake copies inline prompts flat into the prompt directory, so it failed
with a bare `cp` error that named no entry. The error now comes at eval and
names the entry. The only rosters that built before and now fail are those whose
only offending entry is opted out (`model = ""`), since the bake never copied
it. Give each inline prompt its own bare filename. Entries without an inline
prompt are unaffected.

## Roster inline prompts may not shadow a shipped prompt file (issue #5035)

A roster entry with a non-empty inline `prompt` now fails evaluation
(`inline-prompt-shadows-shipped`) when its `promptFile` already exists under
`templates/default/prompts/`. That covers an explicit `promptFile` and the
auto-derived default, so an inline prompt on an entry named `reviewer`,
`worker`, `fix`, and so on is rejected. Such an entry never built: the image
bake failed with `cp: Permission denied`. The error now comes at eval and
names the entry. Override a shipped prompt through the matching `*Prompt`
`mkHarness` arg or `SPINDRIFT_PROMPT_DIR`, or point the entry at a
`promptFile` that does not collide.

An empty-string inline prompt now counts as no inline prompt in the image
bake too, so such an entry builds with its shipped `promptFile`.

## Skill content entries must have a safe name (issue #5022)

A `{ name; src; }` entry in `perSystem.spindrift.agents.skills` (or in the
`skills` argument of a direct `mkHarness` call) now fails evaluation when its
name is empty, `.`, `..`, or contains any character outside `[A-Za-z0-9._-]`.
Previously such a name was spliced into the image-baking scripts unchecked.

Most of those names never worked: Claude Code did not discover the skill, or
the bake wrote outside the skills directory. A name like `foo+bar` may have
worked by accident, though, and must now be renamed. Path and derivation
entries are unaffected.

## Piped input no longer confirms unlabeled `spindrift dispatch` (issue #4995)

`spindrift dispatch <n>...` asks `[y/N]` before dispatching an issue
that lacks the dispatch label. It now asks only when stdin is a terminal.
Without one, the run aborts non-zero before any Box launches and never
reads stdin, so a script like `yes | spindrift dispatch 15` that used to
confirm the prompt now aborts. Pass `--yes` (alias `--force`) instead, as
ADR 0011 already prescribes.

## The scout's default model is now Haiku 5.5 (issue #5135)

The scout's default model changed from `claude-haiku-4-5-20251001` to
`claude-haiku-5-5`. A Consumer that relies on the default now gets Haiku 5.5
after upgrading; nothing needs to change unless you want the old model.

To keep Haiku 4.5, pin it explicitly in the flake and rebuild the image:

```nix
perSystem.spindrift.agents.drivers.claude.models.byName.scout.model =
  "claude-haiku-4-5-20251001";
```

On another Driver, put its name in place of `claude` in that path.

The scout's model is baked into the image at build time, so setting
`SCOUT_MODEL` at dispatch time does not change it.

The Filer stays opt-in (its default is still empty); the model the docs
recommend when you do enable it is now `claude-haiku-5-5`.

## The single-Driver options give way to `agents.drivers` (issue #5055)

`perSystem.spindrift.agents.driver` and every top-level Driver-valued
setting are deprecated in favour of the Driver map (ADR 0064). Each one you
still set raises one evaluation warning naming its new path. The old form
builds the same Harness as before, so nothing breaks yet; a later minor
release removes it.

Move each setting under `agents.drivers.<name>`, where `<name>` is the
Driver (`claude` unless you set `agents.driver`), keeping the rest of its
path:

| Old option | New option |
| --- | --- |
| `perSystem.spindrift.agents.driver = "<name>"` | declare `perSystem.spindrift.agents.drivers.<name>` (the attribute name is the Driver); with several Drivers, set `perSystem.spindrift.agents.defaultDriver = "<name>"` |
| `perSystem.spindrift.agents.models.default` | `perSystem.spindrift.agents.drivers.<name>.models.default` |
| `perSystem.spindrift.agents.models.effort` | `perSystem.spindrift.agents.drivers.<name>.models.effort` |
| `perSystem.spindrift.agents.models.roster` | `perSystem.spindrift.agents.drivers.<name>.models.roster` |
| `perSystem.spindrift.agents.models.byName` | `perSystem.spindrift.agents.drivers.<name>.models.byName` |
| `perSystem.spindrift.agents.models.review` | `perSystem.spindrift.agents.drivers.<name>.models.review` |
| `perSystem.spindrift.agents.models.reviewEffort` | `perSystem.spindrift.agents.drivers.<name>.models.reviewEffort` |
| `perSystem.spindrift.agents.models.filer` | `perSystem.spindrift.agents.drivers.<name>.models.filer` |
| `perSystem.spindrift.agents.models.worker` | `perSystem.spindrift.agents.drivers.<name>.models.worker` |
| `perSystem.spindrift.agents.models.scout` | `perSystem.spindrift.agents.drivers.<name>.models.scout` |
| `perSystem.spindrift.agents.bashTimeoutMs` | `perSystem.spindrift.agents.drivers.<name>.bashTimeoutMs` |

For example:

```nix
# was:
agents.driver = "opencode";
agents.models.default = "anthropic/claude-sonnet-4-5";
agents.bashTimeoutMs = 1800000;

# now (opencode needs every model Provider-namespaced, issue #5355):
agents.drivers.opencode = {
  models = {
    default = "anthropic/claude-sonnet-4-5";
    byName.scout.model = "anthropic/claude-haiku-4-5";
    byName.reviewer.model = "anthropic/claude-sonnet-4-5";
  };
  bashTimeoutMs = 1800000;
};
```

Move every Driver-valued setting in one edit: `agents.drivers` set alongside
any of the old options fails evaluation. Everything else under `agents`
(`prompt`, `skills`, `format`, `lint`, `promptDir`, ...) stays where it is.

## Daemon child output moves off the daemon's stderr (issue #5009)

The daemon no longer echoes each child's stdout and stderr onto its own
stderr, so the systemd journal or terminal running the daemon no longer shows
them. Read a child's output in its Child log under `.spindrift/logs/daemon/`
(the file `child_start`'s `child_log` names) or through the Dashboard. Only
when the Child log cannot be created does child output still land on the
daemon's stderr.

## Settle tokened logs with a current launcher (issue #4812)

Each Pass log's `dispatch_start` stamp now carries a `host_token`, and the
Dispatch Record ingester accepts a `dispatch_settled` op only when it echoes
that token. A launcher built before this change appends ops without it, so
an older binary settling a newer log, for example a `spindrift recover` from
a pre-#4812 build, leaves that Record at `outcome: unknown`. Across
[breaking series](VERSIONING.md#breaking-series-and-a-shared-working-directory),
run every launcher, daemon, and `spindrift recover` on one root from the same
build.
Logs stamped before the token existed keep the old ordering rule and need
nothing.

## Worker and scout prompts drop the caveman anchor (issue #4562)

`worker-prompt.md` no longer opens with a `/caveman` anchor. A custom
`worker-prompt.md` override copied from the previous default must drop
`${CAVEMAN_STEP_WORKER}` (no replacement) and any reference to
`fragments/caveman-default-worker.md`: that var and fragment file no longer
exist. A leftover `${CAVEMAN_STEP_WORKER}` fails loudly: prompt assembly
rejects it before the agent starts, and a baked `mkHarness` `workerPrompt` arg
fails eval.

`scout-prompt.md` likewise no longer opens with `${CAVEMAN_STEP}`; a custom
`scout-prompt.md` override should drop it. `${CAVEMAN_STEP}` still exists for
other prompts, so a leftover does not fail: it keeps rendering the coordinator
caveman fragment, whose `/caveman` skill the scout has no tool to load under
the claude Driver.

## `agents.bashTimeoutMs` takes an integer (issue #4420)

`perSystem.spindrift.agents.bashTimeoutMs` is now `nullOr int`, like every
peer timeout knob. A Consumer flake that quotes the value fails evaluation
with a type error; drop the quotes:

```nix
agents.bashTimeoutMs = 1800000; # was: "1800000"
```

The `DRIVER_BASH_TIMEOUT_MS` env var and `--driver-bash-timeout-ms` flag
still carry a string, which the Box skips with a warning unless it is a
positive integer.

## `JIRA_INCLUDE_COMMENTS` is a deprecated no-op (issue #3747)

Jira comments always reach the agent's prompt, the last 10, attributed,
through the jira Connector's comment lister, whether or not the knob is set.
The knob used to additionally inline an unattributed copy of every comment
into the issue description; that copy is gone, so the description no longer
carries comment text (including any `## Touches` section a commenter wrote).

Nothing breaks: `JIRA_INCLUDE_COMMENTS`, `--jira-include-comments`, and the
`jira.includeComments` flake option / `settings.issueDiscovery.jiraIncludeComments`
setting still evaluate. Drop them from your config at your convenience; they
will be removed.

## `ORCHESTRATOR_ENABLED` is removed (issue #4291)

The in-box orchestrator is now the only Box path; the direct single-pass
`driver-exec` path and the switch that selected it are gone. Delete
`orchestrator.enable` (flake option `dispatch.orchestrator.enable`, legacy
`settings.promptSkillIteration.orchestratorEnabled`), `ORCHESTRATOR_ENABLED`
(env, settings document, `mkHarness` `defaults`), and `--orchestrator` from
your config. A leftover setting is not ignored: it fails preflight (the
`removed-knobs` check of `spindrift doctor`, and eval of the flake surfaces)
naming the knob as removed.

A custom prompt override that references `review-loop-inline.md` or
`${REVIEW_LOOP_INLINE_STEP}` must drop the reference: that fragment and its
var no longer exist. A leftover `${REVIEW_LOOP_INLINE_STEP}` (or any other
removed fragment variable listed in `lib/removed-fragment-vars.nix`) now fails
loudly: prompt assembly rejects it before the agent starts, and a baked
`mkHarness` prompt arg fails eval (issue #4401). The orchestrator review-loop
fragments (`review-loop-orchestrator.md`, `land-pass-order-orchestrator.md`,
`commit-rework-orchestrator.md`) now render unconditionally. A custom
`reviewPrompt` must carry the `VERDICT:` marker, as it already had to under the
default. A `read-only` Box always uses the Filer's issue-intent relay. See
[In-box orchestrator](docs/reference.md#in-box-orchestrator).

## `ORCHESTRATOR_ENABLED` defaults to on (issue #4290)

Since v0.22.0, an unset `ORCHESTRATOR_ENABLED` runs the in-box orchestrator
(a multi-pass implement, code-owned review, fix loop) instead of the direct
single-pass `driver-exec` path. Setting it off kept the direct path as a
legacy escape hatch; issue #4291 then removed both (see above).

A Consumer whose custom `reviewPrompt` lacks the `VERDICT:` marker fails at
build time, because the orchestrator-on build-time reject applies to every
build. See [In-box orchestrator](docs/reference.md#in-box-orchestrator).

## `BOX_SIGNAL_CARRIER` defaults to `socket` (issue #4376)

Since v0.22.0, an unset `BOX_SIGNAL_CARRIER` means the Signal socket: the
three mid-run signal channels (comment, PR intent, issue intent) cross the
Box seam over a Launcher-owned socket instead of marker lines in the Box
log. Unset is treated exactly like an explicit `socket`, so Consumers on
`NETWORK_MODE=none` now fail at launcher startup (the Signal-socket launch
gate) until they set `BOX_SIGNAL_CARRIER=log`. Consumers on `no-host-loopback` with a
runtime that can only reach the socket over its TCP fallback instead hit the
transport-probe error (`signal socket: registry proxy transport probe: ...`)
when each Dispatch starts, which does not name the knob; `BOX_SIGNAL_CARRIER=log`
is the fix there too. There is no silent fallback, and `log` stays selectable
through the whole 0.22 minor.

Custom or forked prompts that rely on the marker lines should know that the
socket-variant prompt fragments now render by default; set
`BOX_SIGNAL_CARRIER=log` to keep the log-variant fragments. See [Signal
socket](docs/reference.md#signal-socket-box_signal_carriersocket).

## CI research runs fire from `agent-research-trigger`, not `agent-research` (issue #3603)

Since v0.19.0, `agent-research.yml` fires on the `agent-research-trigger`
label, not `agent-research`. After upgrading, applying `agent-research`
alone no longer fires a CI research run; it only queues the issue for the
daemon (`nix run .#daemon -- research`) or `spindrift research`. The claim
strips `agent-research-trigger` so it self-clears; re-apply it to retry or
re-research.

Existing Target repos that created research labels from the old list must
create `agent-research-trigger` before the CI path works again: see
[Create the research labels on the Target
repo](docs/reference.md#create-the-research-labels-on-the-target-repo).

`spindrift doctor` never checks or creates `agent-research-trigger` (like
`agent-trigger`, it is repo-local Actions trigger vocabulary), so a missing
one will not show up in doctor's report.

## Custom worker prompts need the ALREADY RESOLVED gate for the new `already-resolved` status (issue #4015)

The work kind's status set grew from `ready`/`blocked`/`ambiguous` to also
include `already-resolved`. The default issue prompt
(`templates/default/prompts/issue-prompt.md`) gained an ALREADY RESOLVED
gate: after scouting, it runs `git fetch origin`, verifies the issue's
change against `origin/<base>` rather than the branch it cut, and on a
demonstrable match prints `SPINDRIFT_OUTCOME ... status=already-resolved
note=<resolving commit/PR + proving check>` and stops — no commits, no
push, no PR.

Consumers running a custom or forked worker prompt — an override prompt
directory supplied via `--prompt-dir` / `SPINDRIFT_PROMPT_DIR` /
`perSystem.spindrift.agents.promptDir` — need to add an equivalent gate to
their `issue-prompt.md`. Without it, a worker that lands on an already-done
issue keeps reporting `status=blocked` instead, and the run settles
`agent-failed` open for a human to close by hand rather than closing itself
out.

On the new status, the host (`settle`) posts a closing comment, transitions
the issue to `agent-complete`, and closes it as `completed` (never "not
planned"), since no PR carries a `Closes #N` for GitHub to catch on its
own. Anything downstream that parses `SPINDRIFT_OUTCOME` status values —
wrapper scripts matching against a fixed set of statuses, for instance —
should accept `already-resolved` alongside `ready`/`blocked`/`ambiguous`.

## `spindrift butler` config failures now exit 6, not 1 (issue #3920)

A `spindrift butler` run that fails config validation — the preflight
checks (Filer, `DRIVER`, `CODE_FORGE` Ledger, `BUTLER_CHORE_CLASSES`, the
sweep-vs-day cap relationship), or a malformed `BUTLER_EVERY`,
`BUTLER_CLAIM_TIMEOUT`, or `DAEMON_AWAKE_WINDOW` — now exits 6
(config-invalid) instead of 1. A wrapper script branching on exit 1 to
detect a butler config problem needs to check for 6 instead. The daemon's
own startup preflight (`spindrift doctor --butler`) picks this up too: a
misconfigured butler now halts daemon startup outright rather than
counting each idle slot's config failure toward the shared breaker.

## The `dogfood-stop` devShell alias is gone along with `dogfood.sh` (issue #3548)

`./dogfood.sh` is deleted — the daemon (`nix run .#daemon`) is the only
headless driving loop left, and it takes its own stop signal directly
rather than through a devShell alias. The `dogfood-stop` alias that
`nix develop` used to print, which sent `SIGUSR1` to a running
`dogfood.sh`'s recorded pid, is gone with it. There is no replacement
alias: stop a `nix run .#daemon` run the same way you stop any other
foreground process (Ctrl-C, or `kill` its pid).

## `spindrift doctor` is quiet by default; `--verbose`/`-v` restores the old report (issue #3777)

A healthy `spindrift doctor` run used to print roughly 35 `ok:`/`advisory:`
lines even when there was nothing to act on. It now prints nothing on a
healthy run and exits 0. Only findings still print unconditionally:
`MISSING:` rows and their `remedy:` lines, plus the interactive
create-label prompt — with the advisory labels it offers re-listed
immediately above it, since their own rows were suppressed — and its
`created:`/still-missing lines. The old full report — every `ok:` row,
every `advisory:` row, and the `WARNING:` line a *passing* read-only token
gate prints when it cannot introspect the Box token — is still one flag
away: pass `--verbose` or its short form `-v` to get it back verbatim.

Exit codes and the on-failure stderr summary are unchanged. If a wrapper
script parses `spindrift doctor`'s stdout rather than just its exit code,
add `--verbose`/`-v` to that invocation to keep seeing the lines it expects.

## Continuous dispatch is deprecated in favour of the daemon (issue #3547)

`CONTINUOUS_DISPATCH`, the `--continuous-dispatch` flag (and its
`--continuous` alias), and the `dispatch.continuous.enable` flake option are
all deprecated. They still work today, nothing breaks, and none of them has
a removal date.

The daemon (`apps.daemon`, `nix run .#daemon`) replaces continuous dispatch
as the recommended way to run an unattended pool. Continuous dispatch holds
the pool inside one long-lived launcher process that re-discovers the queue
and refills a freed slot itself; the daemon holds the same pool as one
single-Box launcher invocation per slot, each pinned to its own fetched
revision, so freshness is no longer something a single process has to
orchestrate for its whole pool lifetime. See docs/reference.md's Daemon
section for the full mechanism.

If you drive spindrift with a headless loop, switch it to `nix run
.#daemon`. If you have no such loop and dispatch by hand, you are not required
to do anything: the knob stays available for operators who want no daemon at
all. (The interactive Console, which once used the continuous engine as its own
dispatch mechanism, has since been removed; see the Console entry at the top of
this guide.)

## `spindrift doctor` now exits 2 on an undersized podman machine (issue #3544)

The `podman-machine-memory` row has been Required tier since #3537, but it
only ever reached doctor's report half, where the extra checks are
informational by contract: a podman machine with less RAM than `MEMORY_LIMIT`
x `MAX_PARALLEL` needs printed a `MISSING` line and `spindrift doctor` still
exited 0. The row now also runs in the classify half, so it fails the run like
any other Required row and the same host exits 2 (config invalid).

This is what lets the daemon's startup preflight refuse to start on a machine
whose VM would OOM-kill the first Box, but it changes `spindrift doctor`'s
exit code for every caller, not only the daemon. If you gate CI, a
provisioning script, or a pre-dispatch check on `spindrift doctor`, a host
that was quietly under-provisioned now fails that gate where it used to pass.
Fix the host rather than the gate: raise the machine's RAM (`podman machine
set --memory <MiB>`, then restart the machine), lower `MAX_PARALLEL`, or lower
`MEMORY_LIMIT` — the failing row names the figure it wants and the remedy
spells out all three.

Hosts with no active podman machine, a non-podman runtime, a bwrap harness, or
an empty `MEMORY_LIMIT` (the documented opt-out) are unaffected: the row
reports "not applicable" and passes exactly as before.

## The comment-discipline anchor is gone; the four prompts inline the `/code-comments` policy body verbatim (issue #3505)

`${CODE_COMMENTS_STEP}` and `fragments/code-comments-default.md` are both
gone. `issue-prompt.md`, `fix-prompt.md`, and `conflict-resolve-prompt.md`
now carry the `/code-comments` policy prose inlined verbatim, the same
treatment `worker-prompt.md` already had (issue #3419) — a rule in the
prompt cannot be skipped, where a pointer at a skill can, and a run against
issue #3478 (PR #3499) showed a coordinator skipping the `/code-comments`
invocation across every pass. The `/code-comments` skill itself is
unaffected: it still bakes into every image unconditionally and stays
invocable, it just no longer backs a prompt-side anchor.

If you override the prompt directory (`perSystem.spindrift.agents.promptDir` or
`SPINDRIFT_PROMPT_DIR`) and your copy of any of these four prompts, or a
fragment it reads, still ships `${CODE_COMMENTS_STEP}` or
`fragments/code-comments-default.md`: drop the fragment file, and replace
`${CODE_COMMENTS_STEP}` with the policy prose inline. Diff the bundled
`templates/default/prompts/issue-prompt.md` against your copy for the exact
wording and placement (inside the IMPLEMENT section's variable run, after
the `${TDD_*_STEP}` pair and before
`${PRINCIPLE_REDESIGN_FROM_FIRST_PRINCIPLES_STEP}${PRINCIPLE_LAZINESS_PROTOCOL_STEP}# CHECK`).

As of issue #4401 a leftover `${CODE_COMMENTS_STEP}` in an override prompt
is an error: prompt assembly rejects it before the agent starts, naming the
variable, the issue that removed it, and this file, and a baked `mkHarness`
prompt arg fails eval. As of issue #4523 an override
`conflict-resolve-prompt.md` and the fragments it reads
(`fragments/caveman-default.md`, `fragments/skill-preamble.md`) are rejected
the same way. Both renderers still pass other unknown `${NAME}` tokens
through untouched.

## The read-only `/issues` mount is retired; local issue text is injected (issue #3471)

The Box no longer gets a read-only `/issues` mount, under either runner, for
any tracker. A `local`-tracker Box's issue content — the subject issue's
body and the whole chain of issues it links — now arrives as host-injected
`ISSUE_TEXT`, rendered into the prompt's `# ISSUE TEXT` section before the
agent starts (issues #3469/#3471, ADR 0050, which partially supersedes ADR
0032's read half). Nothing changes for a `github` or `forgejo` tracker:
those Boxes never read the mount.

The Consumer this bites is one running a **custom prompt directory** whose
own fragments tell the agent to read files under `/issues`. That guidance
now names a path that does not exist in the Box, and the in-tree check that
bans it (the `/issues` sweep in the Clause contract table,
`cmd/launcher/internal/promptassembly`) only scans this repo's
own templates and fragments — it cannot see a custom directory, so nothing
catches the stale guidance on your behalf. Delete the directory-read
guidance from those fragments and rely on the injected `# ISSUE TEXT`
section, which carries strictly more than the mount did.

This retires the issue plane's exception to zero-shared-host-filesystem, not
every exception. Under the `local` Code Forge the read-only
Accumulation-repo mount and the writable outbox remain documented,
deliberate exceptions (ADR 0033); the rule is narrower now, not restored.

## `upstream-base-url` and `enforce-allowlist` are retired; every route is host-rooted and enforced (issue #3261)

A routes file (ADR 0045) used to pick its serving model per route: declaring
`upstream-base-url` selected the legacy base-path-join model, omitting it
selected host-rooted serving (ADR 0047). Host-rooted serving is now the only
model there is, so both the key that selected the legacy one and
`enforce-allowlist`, the advisory switch that only ever governed it, are
retired. A routes file still declaring either is rejected at parse time with
an error that names the route and the retired key and then prints the
replacement `[[routes]]` stanza built from that route's own remaining keys,
so migrating is a paste, not a re-derivation.

| Retired | Replacement |
|---|---|
| `upstream-base-url = "https://host/base/path"` (default scheme and port) | nothing — delete it; `match-host` already names the host, and the route serves the whole of it |
| `upstream-base-url` with a non-default scheme or an explicit port (e.g. `http://host:8081/artifactory/api/npm/npm`) | `upstream-origin = "http://host:8081"` — the origin only; the base path goes away with the join |
| `enforce-allowlist = true` | nothing — delete it; enforcement is unconditional now |
| `enforce-allowlist = false` | nothing — delete it; there is no off switch to set (see below) |

What an upgrading Consumer actually does is delete the two keys, keep
`match-host` and the `credential` table, and add `allow` only when a gap
actually bites. A minimal route — a `match-host` and a credential — is a
complete, working declaration:

```toml
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "/home/you/.netrc" }
```

### Enforcement is unconditional, and `allow` is the only recourse

This is the part that can bite a Consumer who was relying on the old
default. With `enforce-allowlist` unset or `false`, a route-relative path
outside the derived allowlist was logged and relayed, never refused. There
is no such posture any more: every request is checked against the path-set
the launcher derives host-side from the Target repo's own committed registry
config, and anything outside that set — plus whatever the route's own
`allow` and a declared `[routes.ecosystems.<name>]` block's `path` add — is
answered `403` before any upstream is dialed and with no credential
attached. That tightening is intended, not incidental: an agent that can
reach an arbitrary path on a credentialed host is the containment hole
ADR 0047 closes.

The 403's body names the derived set, so the loop out of a false denial is
short: hit the gap, read the refusal, add the one path pattern it was
missing to that route's `allow`, run again. Patterns must be canonical
absolute paths, and the bare root `/` is rejected — blanket-authorizing the
host is exactly the off switch this key must never become. There is
deliberately no `enforce = false` and this migration does not add one.

### `upstream-origin`, and when you need it

The new optional `upstream-origin` key takes an absolute http(s) origin —
`scheme://host` with an optional port, no path and no userinfo — and
overrides the origin the launcher otherwise derives from the Target repo's
committed config. Most routes never need it: the repo's own
`.cargo/config.toml`, `.npmrc`, `.yarnrc.yml`, or `pnpm-workspace.yaml`
already names the registry URL, and the launcher reads the origin straight
off it. Declare it for the two cases that config can't express:

- **A non-default scheme or an explicit port.** A route reached over plain
  `http`, or on `:8081`, needs to say so; `match-host` alone implies
  `https` on the default port.
- **A host serving only ecosystems with no committed config.** Go names no
  registry host in-tree, and Gradle names one only through a literal
  `maven { url ... }` in a build script, so a host that serves only those
  has nothing for the launcher to derive an origin from. `upstream-origin` is
  what makes such a route resolvable at all. It resolves on the strength of
  that key alone, and enforces exactly what it declares itself — its `allow`
  plus its declared paths — which is the empty set, and therefore
  default-deny, when it declares neither.

A declared origin replaces the derived origin only, never the derived
path-set: a route on a host the repo does declare a registry on still
enforces exactly what was derived for it.

### Or regenerate the file

`spindrift registry discover <repo-dir> <routes-file> --force` writes a
conforming routes file straight from the Target repo's committed config, so
an operator with a hand-written file full of retired keys can regenerate
rather than edit. It emits `upstream-origin` only where it is load-bearing —
a non-default scheme or an explicit port — and never emits either retired
key. `--force` discards hand edits, so re-apply any `allow` patterns and
credential references you had added by hand afterwards.

## `go-path`, `gradle-path`, and `cargo-registries` are retired; a route declares them in one `[routes.ecosystems.<name>]` block (issue #3405, ADR 0048)

A routes file (ADR 0045) grew one top-level key per ecosystem as each
gained a per-ecosystem declaration: `gradle-path`, then `go-path`, then
`cargo-registries`. That does not scale to the next ecosystem, and it
buries the same idea — "this route declares something extra for this one
ecosystem" — under three unrelated spellings. All three are retired in
favor of one grammar: a route names the ecosystem as a
`[routes.ecosystems.<name>]` sub-table and declares one typed key inside
it, `path`, with the row for that ecosystem validating any further key —
cargo's `registries` list is the only one today. A routes file still
declaring a retired key is refused at the launch gate with an error that
names the route and every retired key it declares, then prints the
equivalent block-grammar stanza built from that route's own remaining
keys, so migrating is a paste, not a re-derivation.

| Retired | Replacement |
|---|---|
| `gradle-path = "/maven"` | `[routes.ecosystems.gradle]` sub-table with `path = "/maven"` |
| `go-path = "/go"` | `[routes.ecosystems.go]` sub-table with `path = "/go"` |
| `cargo-registries = ["artifactory"]` | `[routes.ecosystems.cargo]` sub-table with `registries = ["artifactory"]` |

Before, a route declaring all three at once:

```toml
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "/home/you/.netrc" }
gradle-path = "/maven"
go-path = "/go"
cargo-registries = ["artifactory"]
```

After — the route's own top-level keys unchanged, one sub-table per
ecosystem appended last (a sub-table ends the entry's top-level keys, so
it has to come after `match-host` and `credential`, not before). The
sub-tables are shown in the order the launch gate's own stanza prints
them, sorted by ecosystem name, so a hand-written file and a pasted
stanza diff cleanly; TOML itself does not care about the order:

```toml
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "/home/you/.netrc" }

[routes.ecosystems.cargo]
registries = ["artifactory"]

[routes.ecosystems.go]
path = "/go"

[routes.ecosystems.gradle]
path = "/maven"
```

### Regenerating the file does not bring these back

`spindrift registry discover <repo-dir> <routes-file> --force` will happily
regenerate a routes file that used to carry one of these three keys, but it
will not put a `[routes.ecosystems.<name>]` block back: discovery scans the
Target repo's own committed registry config for hosts, base URLs, and
credentials, Go names no registry host in-tree for it to scan a path out
of, and Gradle's literal repository URLs are derived rather than written
back, so for a URL it cannot read it has no basis to guess one — it never wrote a
per-ecosystem declaration before this retirement either, and still
doesn't. An operator regenerating a file that had a hand-declared
`[routes.ecosystems.<name>]` block loses it the same way `--force` already
discards `allow` patterns and credential references, and must re-add it by
hand afterwards.

## A launcher/image version mismatch on the registry probe now errors instead of silently mis-dispatching (issue #3120)

The launcher's registry-proxy probe used to read a probe container's exit
`1` as "incapable" (socket probe) or "host-gateway route not reachable" (TCP
sub-probe) with no way to tell that clean answer apart from an *old*
`driver-exec` that doesn't know the `probe-registry-socket` /
`probe-registry-tcp` verbs at all and falls through to its default verb,
which also exits `1`. A launcher newer than its cached Consumer image hit
exactly that: the probe silently misread the mismatch as a capability
verdict and aborted dispatch naming a route nothing had actually tested, no
Box ever started, and (issue #3119) nothing printed why.

Both probe verbs now exit reserved codes —
`cmd/launcher/internal/registryprobe`'s `ExitCapable` / `ExitIncapable` —
that an old `driver-exec` cannot produce. An operator whose launcher is
paired with a stale Consumer image now sees the probe fail loudly instead,
with an error naming the observed exit code and a possible launcher/image
version mismatch. The fix is to rebuild or re-pull the Consumer image so
its `driver-exec` understands both probe verbs.

A launcher and Consumer image built from the same revision are unaffected.

## The issue prompt's coherence gate, COMMS, and OUTCOME sections lost padding; wording only (issue #3224)

> Corrected by issue #5308: the colon form is not invalid. Since issues
> #1899 and #2012 the launcher accepts `SPINDRIFT_OUTCOME:` as well as
> `SPINDRIFT_OUTCOME ` before the fields, so the "space-not-colon
> delimiter" rule named below was no longer enforced when #3224 shipped,
> and issue #5298 dropped the `SPINDRIFT_OUTCOME:` fragment from the
> prompt's invalid list. The other two rules below still hold.

This one is editorial, and there is nothing for a Consumer to do. Nothing
here changes what a Box is told to do, only how many words it takes to say
it.

Three sections of `issue-prompt.md` were tightened: `# ISSUE COHERENCE
GATE`, `# COMMS`, and `# OUTCOME`. Each lost restated or hedging sentences
— the coherence gate's caveats about what counts as a normal issue, the
COMMS section's closing "everywhere else, stay terse" restatement, the
OUTCOME section's per-example prose — while every operative rule stayed
in place.

The OUTCOME section's invalid-examples block changed shape rather than
just length: it used to show three whole counter-example lines, each a
full `SPINDRIFT_OUTCOME issue=... landing=... status=... note=...` string
that a distracted agent could parrot back verbatim. It now shows only the
bare fragment that identifies each failure — `SPINDRIFT_OUTCOME:`, `Done —
SPINDRIFT_OUTCOME …`, `status=SUCCESS` — removing the parrot hazard while
keeping every rule the block enforces: the space-not-colon delimiter after
the token, the column-one-with-nothing-before-it requirement, and the
`ready`/`blocked` status enum.

Nothing structural moved: no heading, `envsubst` variable, or
fragment-pair row changed, and the `# COMMS` / `# LAND THE CHANGE`
injection into `fix-prompt.md` is unchanged — `fix-prompt.md` still
inherits this same wording by injection, so an override that overrides
either prompt sees the identical churn. The outcome grammar's leading
token, its field vocabulary, and the per-run nonce requirement are all
unchanged.

### If you override the prompt directory

An override that ships its own copy of `issue-prompt.md` or
`fix-prompt.md` keeps its own wording; nothing to fix. There is no
silent-loss or double-render hazard here — the sections stayed inline,
none of them moved behind a gated fragment.

## The registry-proxy transport probe is now cached across dispatches (issue #3113)

Deciding whether a proxied dispatch reaches a Box's registry proxy over a
unix socket or loopback TCP used to mean a live probe — up to three
throwaway containers — on every single proxied dispatch. That verdict is
now cached in one file, `<working-dir>/.spindrift/registry-probe-cache.json`,
and only re-probed when the container runtime, the image reference, or
`NETWORK_MODE` actually changes.

There is nothing for a Consumer to do: the cache is transparent, keyed on
the inputs that actually affect the verdict, and self-invalidating — an
operator who never touches those three inputs simply gets a faster
dispatch. The one case that does need action is a change the cache's key
can't see: switching a VM-backed runtime's mount type (Docker Desktop,
Rancher Desktop, or Lima file sharing), which can change whether the socket
can cross without changing any keyed value. If a proxied dispatch is
replaying a stale transport decision after a change like that, delete the
cache file — `rm .spindrift/registry-probe-cache.json` — and the next
proxied dispatch re-probes and rewrites it. An operator inventorying
`.spindrift/` will now also find this file alongside its other state.

See [Registry transport probe
cache](docs/reference.md#registry-transport-probe-cache) for the full key
and corruption-tolerance rules.

## The repo-backed research prompt's EXPLORE section now anchors `/check-hygiene` (issue #3227)

`research-prompt.md`'s `# EXPLORE` section asks a researcher to attempt a
repro — run the repo's own suite, or write and run a throwaway script — when
the issue claims a bug and the repro is cheap. That is a check gate inside a
dispatch that still has to print a `SPINDRIFT_OUTCOME` line, exactly the
concern the harness-owned `/check-hygiene` skill covers, so the section now
carries `${CHECK_HYGIENE_STEP}`, prefixing the repro paragraph — ahead of the
instruction it governs, matching where the same variable sits in
`issue-prompt.md`'s CHECK section.

No new gate, row, or fragment: this reuses the existing `CHECK_HYGIENE_BAKED`
row and its `fragments/check-hygiene-default.md` anchor. When the skill is
not baked the variable renders empty, so adding it to an override is safe in
either bakedness state.

`research-self-contained-prompt.md` deliberately does not get the anchor —
it has no repo and nothing to run, so the line would be dead text. Do not
"fix" that asymmetry by adding it there.

### If you override the prompt directory

A `SPINDRIFT_PROMPT_DIR` (or `perSystem.spindrift.agents.promptDir`) override
that ships its own `research-prompt.md` keeps working — the harness does not
rewrite it — but silently loses the `/check-hygiene` anchor on baked runs,
the same silent-loss failure mode the #3226 entry documents for the review
prompt's hunt dimensions: no error, no double rendering, just a repro
paragraph with no skill backing it. Restore it by adding
`${CHECK_HYGIENE_STEP}` immediately before the repro paragraph in your
EXPLORE section; diff `templates/default/prompts/research-prompt.md` against
your copy for the exact placement.

Separately, the TASK section's advise-only enumeration now appears once, in
the `# POST THE VERDICT` trailer both prompt kinds already shared
byte-for-byte and which is unchanged, and
`fragments/research-file-issues-relay.md` dropped two design-history
clauses that restated rules already stated outright elsewhere in the same
fragment. Neither needs override action — they are noted here so an
override author diffing the bundled templates recognises them as
intentional trims, not drift.

## The fix, worker, scout, and conflict-resolve prompts were re-derived against the layered intent; wording only (issue #3225)

This one is editorial, and there is nothing for a Consumer to do. Nothing
here changes what any of the four prompts tell a Box to do.

`fix-prompt.md`, `worker-prompt.md`, and `scout-prompt.md` each lost a
sentence or two of behavioural coaching explaining *why* a rule holds: the
warm-fix override bullets' argument against COMMIT's "several small
commits" guidance, the batching paragraph's coordinator-side economics,
and the `## Map` section's case for the citation obligation. Every
operative rule those sentences sat beside stays in full.
`conflict-resolve-prompt.md` classified as pure contract and sequencing
end to end — its generated-file examples are detection patterns, not
argument — so it is untouched.

Nothing structural moved either: no section, heading, `envsubst` variable,
or fragment-pair (`inverseOf`) row changed, no anchor line was added, the
`# COMMS` / `# CHECK` / `# LAND THE CHANGE` injection into `fix-prompt.md`
is as it was, and `worker-prompt.md`'s quarantine from the marker grammar
holds. Every operative rule across the four templates is now pinned by a
content-invariant Go test
(`cmd/launcher/orchestrator/{fix,worker,scout,conflict_resolve}_prompt_content_test.go`),
so a later tightening pass can't silently drop one.

### If you override the prompt directory

Nothing to fix. Nothing moved between a gated fragment and a template, so
— unlike the `#3226` entry below — there is no double-render hazard from a
stale fragment and no silent-loss hazard from a stale template. An
override that ships its own copy of any of these four prompts simply keeps
its own, slightly longer, wording.

## The CHECK section's Nix lore is gone from the prompt, replaced by a dogfood-only `/nix-checks` skill (issue #3223)

The bundled issue-pass prompt's `# CHECK` section no longer carries inline
Nix guidance: git-add-before-first-build, preferring the `flake.nix`
devShell's pinned toolchain (`nix develop -c <check-command>`), using a
scoped check target over a full `nix flake check`, and the baked-toolchain
fallback when `nix develop` is unavailable. That prose is not gone — it now
lives in the body of a new `/nix-checks` skill
(`skills/nix-checks/SKILL.md`), and the CHECK section carries a single
anchor line, `${NIX_CHECKS_STEP}`, directing the agent to invoke the skill
when it's baked.

Unlike `/check-hygiene`, `/auto-format`, `/auto-lint`, and `/code-comments`,
`/nix-checks` is **not** a harness-owned skill — it does not bake into every
image. It bakes only into spindrift's own dogfood image, via a repo-local
row in `nix/dogfood-skills.nix` (the same list that pins the upstream
`caveman`/`tdd`/`to-tickets`/`commit`/`code-review` skills). A Consumer's
own image does not inherit it, so a Consumer prompt's CHECK section now
renders no Nix guidance. The harness-owned `auto-format`/`auto-lint`
skills, baked into every image unconditionally, still carry their own
ecosystem-agnostic Nix guardrails — that's deliberate, not a gap (issue
#3268). If your target repo isn't a Nix flake, there is nothing to do
here — the defaults just stopped handing you CHECK-section advice you
couldn't use.

If you were relying on the inline Nix advice — for example a Consumer
targeting a Nix flake repo other than spindrift itself — get it back one of
two ways:

- Add `nix-checks` to your own `agents.skills` list, pointed at this repo's
  `skills/nix-checks/SKILL.md` (or a copy of it), so it bakes into your
  image like any other Consumer-configured skill and the anchor line
  renders once it's present.
- Carry the text yourself, in your own repo's instructions file or a prompt
  override — read `skills/nix-checks/SKILL.md` for the exact wording.

### If you override the prompt directory

A `SPINDRIFT_PROMPT_DIR` (or `perSystem.spindrift.agents.prompt`) override
that ships its own `issue-prompt.md` keeps whatever Nix wording that prompt
already had in its `# CHECK` section — the harness does not rewrite it, and
nothing here forces a change. If your override instead takes the bundled
`issue-prompt.md`, its CHECK section now renders `${NIX_CHECKS_STEP}` in
place of the old inline text; that variable is gated on `/nix-checks` being
baked (`NIX_CHECKS_BAKED`), the same bakedness gating `/check-hygiene` and
`/caveman` already use, so the prompt never names a skill your box doesn't
carry.

## The review prompt hunts deeper: phased ordering, trace obligations, a failure-scenario rule, and an APPROVE receipt (issue #3228)

`review-prompt.md` gained four unconditional depth mechanisms, all inline
between the hunt dimensions and the output contract, none gated by
bakedness — they apply whether or not `/code-review` is baked, same as the
dimensions issue #3226 moved to this file:

- **Phased hunt ordering.** CORRECTNESS and SECURITY must be hunted to
  completion before a single STANDARDS & SMELLS finding gets recorded, so an
  early-noticed smell can't crowd the reviewer's attention (or the output
  cap) ahead of the load-bearing defects those two dimensions exist to
  catch.
- **Trace obligations.** Four diff shapes now carry a named obligation to
  execute with tools beyond the diff hunk, not a hunch to weigh from the
  hunk alone: a rename or mass replacement gets a tree-wide grep of both
  the old and new forms for collisions; a changed signature gets every
  caller read; a concurrency-adjacent change gets its shared state named
  and one interleaving walked by hand; a new error path gets its
  propagation traced.
- **Failure-scenario rule for Blocking.** A Blocking finding must state a
  one-line concrete failure scenario — the triggering input or state, and
  the wrong outcome it produces. A finding that cannot state one is
  Non-blocking by definition, whatever category it otherwise resembles.
- **APPROVE Probed section.** The output contract gained a `## Probed
  (APPROVE only)` section, strictly below the untouched `VERDICT: APPROVE`
  line and inside the existing ~40-line cap, naming which hunt dimensions
  and trace obligations ran clean — a receipt that APPROVE is work done,
  not an assertion taken on faith.

The `VERDICT: APPROVE | BLOCK` first-line grammar (ADR 0035) and the review
caveman fragment's `## Blocking`/`## Non-blocking` exemption tier are both
unchanged.

### If you override the prompt directory

A `SPINDRIFT_PROMPT_DIR` (or `perSystem.spindrift.agents.promptDir`) override
that ships its own `review-prompt.md` predating this issue keeps rendering
its old text — nothing fails, the assembled prompt is still valid, so
there's no error to notice. It silently loses all four mechanisms above:
no phased ordering, no trace obligations, no failure-scenario requirement,
no Probed receipt. Reviews on that override just go shallow again, the same
silent failure mode the #3226 entry below describes. Diff your
`review-prompt.md` against the bundled
`templates/default/prompts/review-prompt.md` and pull the new prose in.

## The review prompt's hunt dimensions now always render; the code-review pair carries execution mode only (issue #3226)

`${CODE_REVIEW_BAKED_STEP}` and `${CODE_REVIEW_UNBAKED_STEP}` still both
exist in `review-prompt.md` and still render exactly-one-on — unlike the
`${COMMIT_STEP}`/`${CODE_REVIEW_STEP}` entry further down, no variable was
renamed or retired here.

What moved: the four hunt dimensions (SPEC / CORRECTNESS / SECURITY /
STANDARDS & SMELLS) and the obligation to reconcile every finding into
Blocking or Non-blocking are now unconditional inline text in
`review-prompt.md`, between the diff-reading instruction and the Severity
bullets. They used to render
only from the gated arms — the dimensions from
`fragments/code-review-unbaked.md`, the reconcile obligation from
`fragments/code-review-baked.md` — so each was invisible on exactly the runs
the other arm covered. The baked arm hands review depth to a pinned upstream
`/code-review` skill spindrift does not author and cannot edit, so a depth
obligation that lived only in the unbaked arm vanished on precisely the runs
with the least in-repo control over how deep the review goes. Depth is
contract now; only the execution mode stays gated.

What the pair carries instead: how the dimensions get hunted, never what
they are. Both arms are one line. Baked: run `/code-review`, fold its
two-axis (Standards + Spec) findings back into the inline hunt below, each
axis holding its own full-diff read. Unbaked: run every dimension yourself
in this one context, no reviewer subagents to fan out to.

Separately, `review-prompt.md`'s role posture, prior-round paragraph, and
Non-blocking severity bullet, plus `filer-prompt.md`'s dedup step, were
tightened editorially — every rule survives in meaning, nothing relocated to
a skill (neither role has a further skill to anchor on), and no anchor was
added. The `VERDICT:` first-line grammar, the review caveman fragment's
`## Blocking`/`## Non-blocking` exemption tier, and the filer's
`SPINDRIFT_ISSUE_INTENT` relay contract and output grammar are all
unchanged. An override that diffs against the bundled templates will see
wording churn in those spots and no behaviour change.

### If you override the prompt directory

A `SPINDRIFT_PROMPT_DIR` (or `perSystem.spindrift.agents.promptDir`) override
that ships its own `fragments/code-review-unbaked.md` carrying the old
four-dimension prose, but takes the bundled `review-prompt.md`, now renders
the dimensions twice on unbaked runs — once inline, once from the stale
fragment. Fix it by replacing that fragment's body with the one-line
execution-mode statement (point at the bundled
`templates/default/prompts/fragments/code-review-unbaked.md` for the exact
text), or by dropping the fragment override entirely so the bundled one
takes over.

The inverse is worse and silent: an override that takes the bundled
fragments but ships its own `review-prompt.md` without the inline
dimensions loses them outright on every run, baked or unbaked — no error,
no double rendering, just a shallower review across the board, since the
bundled `code-review-unbaked.md` no longer carries a fallback copy either.
Unbaked runs come off worst: that fragment's "run every dimension below
yourself" now dangles with nothing below it. Diff your `review-prompt.md`
against the bundled copy and pull the hunt-dimensions block in.

## The CODE COMMENTS section is gone from the prompt, replaced by a harness-owned `/code-comments` skill (issue #3221)

> Superseded by issue #3505 (above): the `${CODE_COMMENTS_STEP}` anchor and
> `fragments/code-comments-default.md` described below are both gone. The
> instructions in this section that tell you to add `${CODE_COMMENTS_STEP}`
> to a custom prompt no longer apply — see the #3505 section at the top of
> this file instead. The rest of this section's history (why the old
> `# CODE COMMENTS` block was removed and the skill introduced) still holds.

The bundled issue-pass prompt template no longer carries a `# CODE COMMENTS`
heading. It used to sit inline at the end of the IMPLEMENT phase, unconditionally,
stating the comment-discipline rule in full: a comment earns its place only by
carrying something the code cannot state itself, never restating what the code
already says, and keeping comment volume proportional to the size of the
change. That prose is not gone — it now lives in the body of a new
harness-owned `/code-comments` skill, and the prompt carries a single anchor
line, `${CODE_COMMENTS_STEP}`, at the end of the IMPLEMENT phase immediately
before `# CHECK`, directing the agent to invoke the skill.

`code-comments` is a **harness-owned** skill, the fourth alongside
`auto-format`, `auto-lint`, and `check-hygiene`: it bakes into every image
unconditionally, independent of the Consumer's `agents.skills` list, and
there is no knob to turn it off. Nothing to configure, and nothing to do if
you use the bundled prompts — rebuild with `spindrift build` and the new
skill and the anchor line arrive together.

### If you override the prompt directory

A Consumer that points `perSystem.spindrift.agents.prompt` (or a
`SPINDRIFT_PROMPT_DIR` override) at its own issue-pass prompt keeps whatever
CODE COMMENTS section that prompt already has — the harness does not rewrite
it. The skill still bakes into the image, so `/code-comments` is available to
the agent, but nothing will invoke it unless your prompt says so. Two
options:

- Take the reduction: delete your inline comment-discipline prose. This
  section told you to put `${CODE_COMMENTS_STEP}` in its place; as of issue
  #3505 that variable no longer resolves, so put the policy prose itself
  there instead. See the #3505 section at the top of this file for the
  current instructions.
- Change nothing: your prompt keeps its inline prose and simply never anchors
  the skill. This is fully supported — the skill is inert if unmentioned —
  but you pay the prompt-context cost the reduction was meant to recover.

### Custom fix-pass prompts: this one needs action

Unlike the CHECK reduction, this change is not automatic for a custom
`fix-prompt.md`. The old `CODE COMMENTS` block was small enough that the
harness sliced it out of `issue-prompt.md` at build time and injected the
same canonical text into `fix-prompt.md` via a prompt-contract block, backed
by a baked `/agent/code-comments-contract.md` file — so a custom fix prompt
picked up the rule with no action on your part. With the section gone from
`issue-prompt.md` there is nothing left to slice: the `code-comments`
prompt-contract inject block and the `/agent/code-comments-contract.md` file
it fed have both been removed. The bundled `fix-prompt.md` now carries
`${CODE_COMMENTS_STEP}` directly in its own FIX section, the same anchor
`worker-prompt.md` and `conflict-resolve-prompt.md` already carried.

If you ship your own `fix-prompt.md`, you no longer gain the comment rule
automatically. This section told you to add `${CODE_COMMENTS_STEP}` yourself;
as of issue #3505 the bundled `fix-prompt.md` no longer carries that anchor
either, so add the policy prose itself instead. See the #3505 section at the
top of this file for the current instructions.

### The fragment file was renamed

`fragments/code-comments.md` is now `fragments/code-comments-default.md`,
matching the `<name>-default.md` naming `check-hygiene-default.md` and
`caveman-default.md` already use. If your `SPINDRIFT_PROMPT_DIR` override
ships this fragment, rename it too. The read was then guarded on the skill
being baked (the entrypoint's former `phase_conflict_resolve` checked
`[ -f "$DRIVER_SKILLS_DIR/code-comments/SKILL.md" ]` before reading the
fragment, the same pattern its `CAVEMAN_STEP` neighbor used), so an override
directory that shipped neither the fragment nor the skill no longer aborted
that pass under `set -euo pipefail` the way the old unguarded read did.
That pass now runs in `box` (issue #4295); the conflict-resolve prompt
already did not render this fragment before that move.

## The COMMIT and CODE-REVIEW sections are baked/unbaked fragment pairs; `${COMMIT_STEP}` and `${CODE_REVIEW_STEP}` are gone (issue #3222)

This only affects consumers who ship their own prompt directory overriding
this repo's `templates/default/prompts/`. If you use the shipped prompts,
there is nothing to do.

Baking the `commit` or `code-review` skill used to *add* prose: the
`COMMIT_STEP` fragment rendered a "the `/commit` skill is authoritative and
supersedes the inline format rules below" deferral, stacked on top of the
Conventional Commits format rules that sat inline in `issue-prompt.md` and
rendered unconditionally; `CODE_REVIEW_STEP` did the same thing in
`review-prompt.md`, deferring to the skill's two-axis verdict on top of the
SPEC/CORRECTNESS/SECURITY/STANDARDS & SMELLS dimensions, which the prompt
said rendered "regardless of whether the `/code-review` skill is baked." In
both cases the driver had to read past prose it was just told a skill
already superseded.

Baking either skill now **subtracts** that prose instead, the same
exactly-one-on fragment-pair mechanic issue #3219 established for the
IMPLEMENT section's test-first step (see the `TDD_STEP` entry below for how
the eval-time declaration-shape assert and the render-time Go sweep divide
the guarantee — that split is not repeated here):

| Gate | Fragment | Variable | Renders |
|---|---|---|---|
| `COMMIT_BAKED` | `fragments/commit-baked.md` | `${COMMIT_BAKED_STEP}` | a one-line anchor pointing at `/commit`, and nothing else |
| `COMMIT_UNBAKED` | `fragments/commit-unbaked.md` | `${COMMIT_UNBAKED_STEP}` | the Conventional Commits format rules |
| `CODE_REVIEW_BAKED` | `fragments/code-review-baked.md` | `${CODE_REVIEW_BAKED_STEP}` | a one-line anchor pointing at `/code-review`, and nothing else |
| `CODE_REVIEW_UNBAKED` | `fragments/code-review-unbaked.md` | `${CODE_REVIEW_UNBAKED_STEP}` | the four SPEC/CORRECTNESS/SECURITY/STANDARDS & SMELLS dimension paragraphs |

`COMMIT_UNBAKED` and `CODE_REVIEW_UNBAKED` are each declared in the fragment
registry as `inverseOf` their baked partner, with the same eval-time
declaration-shape assert that TDD_BAKED/TDD_UNBAKED gets. Issue #6591 removed
the render-time `TestRegistryInverseOfPairsAreExactlyOneOn` Go sweep, so
nothing now checks that these two pairs render exactly one member.

### What breaks in an override prompt directory

- **`${COMMIT_STEP}` and `${CODE_REVIEW_STEP}` no longer exist.** An
  override prompt still writing either one fails prompt assembly before
  the agent starts (issue #4401), and a baked `mkHarness` prompt arg fails
  eval. Replace each with its adjacent pair, no separator between them:
  `${COMMIT_BAKED_STEP}${COMMIT_UNBAKED_STEP}` in
  `issue-prompt.md`'s COMMIT section,
  `${CODE_REVIEW_BAKED_STEP}${CODE_REVIEW_UNBAKED_STEP}` in
  `review-prompt.md`.

- **`fragments/commit-default.md` and `fragments/code-review-default.md` are
  deleted.** An override prompt directory carrying its own copy of either
  file is now an orphan the assembler never reads; an override that
  references either by path breaks. Split them into
  `fragments/commit-baked.md` / `fragments/commit-unbaked.md` and
  `fragments/code-review-baked.md` / `fragments/code-review-unbaked.md`
  respectively.

- **The COMMIT section's granularity preference stayed put — do not move
  it.** Unlike the format rules, the sentence "Prefer several small focused
  commits over one big one — commit each logical unit (domain change, then
  wiring, then tests) so each stands alone" stays inline and unconditional
  in `issue-prompt.md`, outside both arms of the pair.
  `fragments/commit-rework-orchestrator.md` back-references it twice by name
  as "the preference above"; moving it into either arm breaks that
  reference for whichever bakedness state doesn't render the arm it moved
  to.

- **`${CODE_REVIEW_BAKED_STEP}${CODE_REVIEW_UNBAKED_STEP}` renders at a
  different position than `${CODE_REVIEW_STEP}` did.** The old variable sat
  at the top of `review-prompt.md`, ahead of the "Read ONLY the issue and
  the diff" instruction. The new pair renders lower down, immediately
  before the Severity bullets, at the position the four dimension
  paragraphs used to occupy. An override that renames the variable in
  place without moving it will anchor the skill (or render its fallback) in
  the wrong phase of the review.

- **The "renders either way" paragraph is gone, and it is no longer true.**
  `review-prompt.md` used to state that the SPEC/CORRECTNESS/SECURITY/
  STANDARDS & SMELLS dimensions "render regardless of whether the
  `/code-review` skill is baked." That is now false — they render only in
  `CODE_REVIEW_UNBAKED_STEP`, when the skill is absent. An override that
  kept a paraphrase of that claim should delete it along with the
  dimensions themselves.

- **The Severity bullets, fenced output shape, and `VERDICT: APPROVE |
  BLOCK` first-line grammar are unaffected.** They stayed inline and
  unconditional in `review-prompt.md` on both arms — they are machine
  contract (ADR 0035: `scanReviewLog` parses the first line on the
  code-owned review pass, `scanPassLog` on the legacy single loop), not
  coaching, so neither arm owns them. Same for `issue-prompt.md`'s
  `REVIEW_LOOP_INLINE`/`REVIEW_LOOP_ORCHESTRATOR` pair, which gates on
  `$ORCHESTRATOR` rather than on skill bakedness and is untouched by this
  change — do not conflate it with the `CODE_REVIEW_BAKED`/`CODE_REVIEW_UNBAKED`
  pair above.

## CHECK-gate hygiene moved out of the prompt into a harness-owned `/check-hygiene` skill (issue #3220)

The CHECK section of the bundled issue-pass and fix-pass prompt templates has
been cut back to what an agent must read before it can act: the obligation to
run the repo's own checks green before each commit, the Nix check-target lore
(`git add` before the first `nix build`, prefer a `flake.nix` devShell's
pinned toolchain, use a scoped check target and treat "no full `nix flake
check` in-box" as a firm rule, fall back to the baked toolchain and log it),
a tightened one-paragraph statement of the foreground-gate rule (including
the mandate not to stop the run before a terminal `SPINDRIFT_OUTCOME` line
has been printed, which stays inline because the launcher parses that line
on every run, skill or no skill), and a single anchor line directing the
agent to invoke the `/check-hygiene` skill before running its first gate.

The guidance that used to sit inline now lives in that skill's body: the
bounded-tail and log-grepping discipline (never `cat` a whole build/test log
into context — grep or tail the file on disk), the elaborated version of the
foreground-gate guidance, and the killed-build fallback advice (if you ever
background-and-poll a gate anyway, bound the wait and treat a vanished
process as a failure, emitting `status=blocked` rather than looping forever
on an exit marker an OOM-killed build will never write). None of it is gone —
it is loaded on demand, at the moment the agent is about to run a gate,
instead of occupying prompt context for the whole run.

`check-hygiene` is a **harness-owned** skill, the third alongside
`auto-format` and `auto-lint`: it bakes into every image unconditionally,
independent of the Consumer's `agents.skills` list, and there is no knob to
turn it off. Nothing to configure, and nothing to do if you use the bundled
prompts — rebuild with `spindrift build` and the new skill and the reduced
CHECK section arrive together.

### If you override the prompt directory

A Consumer that points `perSystem.spindrift.agents.prompt` (or a
`SPINDRIFT_PROMPT_DIR` override) at its own issue-pass prompt keeps whatever
CHECK section that prompt already has — the harness does not rewrite it. The
skill still bakes into the image, so `/check-hygiene` is available to the
agent, but nothing will invoke it unless your prompt says so. Two options:

- Take the reduction: delete the bounded-tail, elaborated foreground-gate,
  and killed-build paragraphs from your CHECK section and put
  `${CHECK_HYGIENE_STEP}` in their place. That variable renders the
  `fragments/check-hygiene-default.md` anchor whenever the skill is baked —
  the same bakedness gating `/caveman` and `/commit` already use, so a
  prompt never names a skill its box does not carry. Diff
  `templates/default/prompts/issue-prompt.md` against your copy to see the
  exact placement.
- Change nothing: your prompt keeps its inline guidance and simply never
  anchors the skill. This is fully supported — the skill is inert if
  unmentioned — but you pay the prompt-context cost the reduction was meant
  to recover.

Custom **fix-pass** prompts need no action either way: the CHECK section is
injected into `fix-prompt.md` from the same contract, so the reduction
reaches it automatically.

## The IMPLEMENT section's test-first step is a baked/unbaked fragment pair; `${TDD_STEP}` is gone (issue #3219)

This only affects consumers who ship their own prompt directory overriding
this repo's `templates/default/prompts/`. If you use the shipped prompts,
there is nothing to do.

Baking the `tdd` skill used to *add* prose: the `TDD_STEP` fragment rendered
a "its red-green-refactor discipline is authoritative and supersedes the
inline steps" deferral note, stacked on top of the full RED/GREEN/REFACTOR
hard rule that sat inline in `issue-prompt.md` and rendered unconditionally.
The driver had to read past the steps it was just told to ignore.

Baking the skill now **subtracts** that prose instead. The step is a paired
exactly-one-on fork — the same shape as the existing
`${SCOUT_DELEGATE_STEP}${SCOUT_ABSENT_STEP}` pair — where exactly one member
renders and the other is empty:

| Gate | Fragment | Variable | Renders |
|---|---|---|---|
| `TDD_BAKED` | `fragments/tdd-baked.md` | `${TDD_BAKED_STEP}` | a one-line anchor pointing at `/tdd`, and nothing else |
| `TDD_UNBAKED` | `fragments/tdd-unbaked.md` | `${TDD_UNBAKED_STEP}` | the full RED/GREEN/REFACTOR fallback |

`TDD_UNBAKED` is declared in the fragment registry as `inverseOf =
"TDD_BAKED"`. An eval-time assert in `lib/fragments.nix` checks only the
*declaration shape* — the on-gate exists, isn't itself, isn't chained, and
isn't claimed by another pair — not that the two gates disagree when
rendered. That render-time guarantee is the Go test
`TestTDDGatePairRendersExactlyOneMember`, which renders the pair on a
synthetic registry with the skill baked and unbaked and fails if both or
neither member renders (issue #6591 replaced the earlier production-registry
sweep, `TestRegistryInverseOfPairsAreExactlyOneOn`).

### What breaks in an override prompt directory

- **`${TDD_STEP}` no longer exists.** An override `issue-prompt.md` still
  writing it fails prompt assembly before the agent starts (issue #4401),
  and a baked `mkHarness` prompt arg fails eval. Replace it with the
  adjacent pair, no separator between them:

  ```
  ${COORDINATOR_STEP}${COORDINATOR_SCOUT_BRIEF_STEP}${SKILL_PREAMBLE}${TDD_BAKED_STEP}${TDD_UNBAKED_STEP}# CODE COMMENTS
  ```

- **`fragments/tdd-default.md` is deleted.** An override prompt directory
  carrying its own copy of that file is now an orphan the assembler never
  reads; an override that references it by path breaks. Split it into
  `fragments/tdd-baked.md` and `fragments/tdd-unbaked.md`.

- **The IMPLEMENT section is restructured.** The RED/GREEN/REFACTOR prose
  that used to live in the outer `issue-prompt.md` body, right after
  `${TDD_STEP}`, now lives verbatim in `fragments/tdd-unbaked.md`. If you
  edited that prose in your own `issue-prompt.md`, move your edit into your
  `tdd-unbaked.md` — left in the outer template it renders unconditionally
  again, which is exactly the behavior this change retires.

- **The semantics inverted.** Do not assume the baked arm is the old
  fragment plus the old inline steps. With the skill baked, the assembled
  prompt now contains the anchor line *only* — no red-green-refactor prose
  at all, because the skill carries it. Any override that leaned on that
  prose always being present must move it under the unbaked arm or into its
  own fragment.

## Scalar `REGISTRY_PROXY_*` knobs retired; the routes file is the only declaration surface (issue #3145)

The launcher now refuses to start when any of the five scalar
`REGISTRY_PROXY_*` knobs (ADR 0044) is set: `REGISTRY_PROXY_UPSTREAM_URL`,
`REGISTRY_PROXY_CREDENTIAL_FILE`, `REGISTRY_PROXY_CREDENTIAL_ENV`,
`REGISTRY_PROXY_CREDENTIAL_FILE_FORMAT`,
`REGISTRY_PROXY_CREDENTIAL_CARGO_REGISTRY_NAME`.
`REGISTRY_PROXY_ROUTES_FILE` (ADR 0045) is now the only way to configure the
registry proxy; leaving it unset still disables the proxy entirely, same as
before.

Set as environment variables, the retired knobs get a soft landing: the
launch-gate error names every one you still have set and prints a
ready-to-paste `[[routes]]` stanza built from the values you had, so
migrating is "paste this stanza into your routes file," not "read ADR 0045
from scratch":

| Retired scalar knob | Routes-file key |
|---|---|
| `REGISTRY_PROXY_UPSTREAM_URL` | `match-host` (the URL's host), plus `upstream-origin` when the URL carried a non-default scheme or an explicit port — the URL's base path is dropped, since every route is host-rooted (issue #3261, above) |
| `REGISTRY_PROXY_UPSTREAM_URL` alone (no credential knob set) | omit the `credential` key entirely — the route is unauthenticated |
| `REGISTRY_PROXY_CREDENTIAL_ENV` | `credential = { env = "..." }` |
| `REGISTRY_PROXY_CREDENTIAL_FILE` alone (no format, or any format other than `netrc`/`cargo-credentials`) | `credential = { file = "..." }` |
| `REGISTRY_PROXY_CREDENTIAL_FILE_FORMAT=netrc` (+ `REGISTRY_PROXY_CREDENTIAL_FILE`) | `credential = { netrc = "..." }` |
| `REGISTRY_PROXY_CREDENTIAL_FILE_FORMAT=cargo-credentials` (+ `REGISTRY_PROXY_CREDENTIAL_FILE`, `REGISTRY_PROXY_CREDENTIAL_CARGO_REGISTRY_NAME`) | `credential = { cargo-credentials = "...", registry-name = "..." }` |
| `REGISTRY_PROXY_CREDENTIAL_CARGO_REGISTRY_NAME` alone (no `REGISTRY_PROXY_CREDENTIAL_FILE_FORMAT`) | `credential = { cargo-credentials = "<REGISTRY_PROXY_CREDENTIAL_FILE>", registry-name = "..." }` — naming a cargo registry is itself the declaration of intent |
| `REGISTRY_PROXY_CREDENTIAL_FILE_FORMAT` set to anything other than `raw`/`netrc`/`cargo-credentials` | `credential = { file = "..." }` plus a trailing `#` comment naming the unrecognized value and the three the retired knob ever accepted |

Every synthesized route also gets `auth-scheme = "bearer"`, the only scheme
the scalar knobs ever supported; the routes file additionally supports
`basic` and `header:<Name>` if your upstream needs one of those instead.

### The flake options and CLI flags went with them

The knobs are gone from the env schema, so the surfaces generated from it
went too. These flake options no longer exist:

- `perSystem.spindrift.infra.registryProxyCredentialFile`
- `perSystem.spindrift.infra.registryProxyCredentialEnv`
- `perSystem.spindrift.infra.registryProxyCredentialFileFormat`
- `perSystem.spindrift.infra.registryProxyCredentialCargoRegistryName`

and neither do the five matching flags: `--registry-proxy-upstream-url`,
`--registry-proxy-credential-file`, `--registry-proxy-credential-env`,
`--registry-proxy-credential-file-format`, and
`--registry-proxy-credential-cargo-registry-name`.
`REGISTRY_PROXY_UPSTREAM_URL` never had a flake option of its own — it is a
runtime input, so a private registry hostname never lands in a world-readable
store path.

A flake still setting one of those options never reaches the launch gate:
`nix` fails during evaluation with "The option ... does not exist", before
the launcher binary runs, so the ready-to-paste stanza above never gets a
chance to print. Delete the option, set
`perSystem.spindrift.infra.registryProxyRoutesFile`, and write the route by
hand from the mapping table above — or generate the whole file with
`spindrift registry discover`, below. A script still passing one of the
retired flags gets an unknown-flag error, same story.

Rather than hand-transcribe the stanza, `spindrift registry discover
<repo-dir> <routes-file>` (ADR 0045) can write the whole file straight from
the Target repo's own committed registry config, matching each declared host
to a credential across your existing credential stores — see [Registry route
discovery](docs/reference.md#registry-route-discovery).

## `spindrift doctor` exit codes are no longer a flat 0/1 (issue #2569)

`spindrift doctor` used to exit `0` on success and `1` on any failure — the
only two codes it ever produced. It now exits a distinct code per failure
class: `0` healthy (advisory findings — missing research/priority/
ambiguous-spec labels, container runtime not ready, etc. — are allowed and
reported informationally), `1` reserved for internal/unclassified errors,
`2` configuration invalid, `3` auth or connectivity, `4` required checks
failed or declined. See [`spindrift doctor` exit
codes](docs/reference.md#spindrift-doctor-exit-codes) for the full
table.

A script that only distinguishes `$? -eq 0` (success) from anything else is
unaffected. A script that specifically checked `$? -eq 1` to mean "any
failure" must switch to `$? -ne 0` — a real failure can now also exit `2`,
`3`, or `4`.

Two more doctor behaviors changed alongside the exit codes: every
issue-tracker/code-forge connectivity error doctor reports now carries an
`issue tracker or code forge connectivity failure: ` prefix (it names the
failure class being classified as exit `3`), and an advisory-tier label
(research/priority/ambiguous-spec) that fails to create at the interactive
prompt is reported but no longer fails the check — it exits `0`, where it
previously exited `1`. Only a work-tier (triage) label create failure is
still fatal.

## An explicit `roster` that omits `review-axis` leaves the `/code-review` fan-out ungoverned (issue #3447)

`defaultRoster` grew a fifth entry, `review-axis`: the baked `/code-review`
anchor in the reviewer's prompt spawns both review axes (Standards + Spec) as
that agent type, so each axis runs on a rostered model instead of the skill's
own unrostered `general-purpose` default.

A Consumer who supplies an explicit `roster` of the historical four entries —
the documented supersession path, since an explicit `roster` replaces
`defaultRoster` wholesale rather than merging with it — provisions no such
agent. Nothing errors, but an eval-time warning fires: the anchor's agent
type is resolved in-box from the agents the run actually provisions, so it
renders `general-purpose` and the fan-out runs ungoverned again. The same
drop happens for the #392 opt-out (`reviewModel = ""` /
`models.reviewer = ""`), which removes the reviewer entry too — but that
path stays silent, since there the ungoverned fallback is the intended
outcome of asking for no review agent at all.

To keep the fan-out governed, compose the explicit roster from
`defaultRoster { }` (or add a `review-axis` entry to it by hand) rather than
listing entries from scratch:

```nix
roster = rosterLib.defaultRoster { } ++ [ /* your own entries */ ];
```

## Roster entries fail eval on an unknown key, a missing model, or an unresolvable prompt file (issue #2571)

`roster` entries — both `defaultRoster`'s own built-in entries and
hand-authored `perSystem.spindrift.roster` / direct `mkHarness roster`
entries — now go through strict validation in `normalizeRoster`
(`lib/roster.nix`) instead of being accepted as-is. Three previously-silent
mistakes now fail eval:

- An entry carrying a key outside the documented shape (`name`, `model`,
  `effort`, `mode`, `description`, `tools`, `promptFile`, `prompt`) — a
  typo like `dexcription` — now throws instead of silently passing the
  stray key through unused.
- An entry that omits `model` entirely now throws. An explicit `model =
  ""` is unaffected — it's still the supported #392 opt-out, dropped by a
  separate `rosterLib.dropOptedOut` step `lib/mkHarness.nix` applies after
  validation succeeds.
- A `promptFile` that isn't a non-empty string (e.g. a number, `null`, or
  `""`) now throws.
- An entry whose `promptFile` (explicit, or the auto-derived
  `<name>-prompt.md` default) doesn't resolve to a real file under
  `templates/default/prompts/`, and which carries no inline `prompt`, now
  throws instead of silently baking an agent with no usable prompt. The
  auto-derived default is `<name>-prompt.md` for every roster entry except
  `reviewer`, which defaults to `review-prompt.md` (matching that agent's
  on-disk template name, `lib/roster.nix`'s `defaultPromptFileOverrides`).

This promptFile check runs at eval time against the checked-in
`templates/default/prompts/` tree only. A Consumer relying on a *runtime*
prompt-dir override (`SPINDRIFT_PROMPT_DIR` / `--prompt-dir` /
`perSystem.spindrift.agents.promptDir`) to supply a custom agent's prompt
file must add an inline `prompt` to that roster entry (or ship the file in
the checked-in tree) to keep evaluating — the override directory doesn't
exist yet at build time, so the eval-time check can't see into it.

This is a breaking change to the versioned `roster` flake option surface
(see [`VERSIONING.md`](VERSIONING.md)). Most existing rosters are
unaffected: only entries of the exact invalid shapes above — the kind that
used to silently misbehave rather than do anything useful — now fail eval.

A plain default `mkHarness` call (no explicit `byName` overrides) now bakes
3 agents instead of 4: `defaultRoster`'s built-in `filer` entry resolves to
the `filerModel` schema default, `""`, which is the existing #392 opt-out
sentinel, and `rosterLib.dropOptedOut` — which `lib/mkHarness.nix` now runs
unconditionally ahead of every downstream consumer of the resolved roster —
drops it before the image is built. This is not new behavior: `filer` was
always opted out by default, only previously masked by Driver-level
empty-model filters (removed as redundant by this same issue) rather than
by roster-entry count.

## `MAX_BUDGET_TOKENS`/`MAX_BUDGET_USD` now also cap the orchestrator's review loop (issue #2694)

These two knobs previously gated only `selfHealGate`'s host-side decision to
dispatch another fix-pass Box (issue #2001) — the value never left the
launcher process. They are now `boxEnv` (`lib/env-schema.nix`), so
the generated shim forwards them into the Box unconditionally as the
orchestrator's own `--max-budget-tokens`/`--max-budget-usd` flags, and the
orchestrator's review-pass loop (`--review-prompt-file` set, the default
under `ORCHESTRATOR_ENABLED`) now applies the same threshold to its own
cumulative spend to commit to a terminal land pass instead of a further
`BLOCK`-triggered review round. This is the same threshold, not the same
running total: the in-Box sum starts fresh at zero each Box invocation
(implement/fix/review passes plus dispatched workers in that Box only),
distinct from `selfHealGate`'s own cross-Box figure that sums every
attempt across the whole issue — a run spanning several fix-pass Boxes
gets a fresh budget in each one.

If you already set `MAX_BUDGET_TOKENS`/`MAX_BUDGET_USD` purely to bound
host-side fix-pass retries, this is a behavior widening, not a breaking
change: the cap now also applies to the in-Box review loop, which can land
a run earlier than before at the same threshold. A malformed or negative
value degrades to `0` (disabled) rather than erroring, matching this pair's
existing host-side tolerance (`atoiNonnegSchema`/`floatNonnegSchema`) — under the
legacy single-loop path (`ORCHESTRATOR_ENABLED` off, or a custom
`SPINDRIFT_PROMPT_DIR` with no review-pass prompt) the value is accepted
but never consulted.

## `agent-trigger` dropped from the versioned label lifecycle contract (issue #2557)

[`VERSIONING.md`](VERSIONING.md)'s "Label lifecycle names" row no longer lists
`agent-trigger` as part of the versioned contract. It's an internal
CI-dispatch-workflow label `agent-dispatch.yml` swaps away the moment it
claims an issue, not a durable state like the four triage names
(`ready-for-agent`, `agent-in-progress`, `agent-complete`, `agent-failed`) —
so it never should have carried a semver guarantee. The label itself is
unaffected and still in active use by `.github/workflows/agent-dispatch.yml`;
only the documented *contract* — the promise that its name won't change
without a version bump — is withdrawn. If you depended on `agent-trigger`'s
name as a stable integration point, it may still change in a future
non-major release.

The same table also now enumerates the previously-undocumented research
(ADR 0022) and priority (ADR 0040) label families as part of the contract.

## Choices-bearing knobs now enforce their valid values (issue #2519)

The seven knobs that declare a `choices` list in `lib/env-schema.nix`
(`mergeMode`, `codeForge`, `issueTracker`, `overlapGate`, `mergeMethod`,
`syncMethod`, `boxForgeAndIssueAccess`) now reject an out-of-list value at
build/eval time instead of accepting it silently, on both entry paths:

- **Flake module.** Each knob's generated Consumer option
  (`perSystem.spindrift.<path>`) now has type `types.enum choices` instead
  of `types.str`. Setting one to a value outside its choices — e.g.
  `git.merge.policy = "Auto"` (valid: `immediate`, `auto`, `manual`) — now
  fails `nix eval`/`nix build` at the option, naming the option path and
  the valid values, instead of evaluating.
- **Direct `mkHarness` callers.** A Consumer or fixture calling `mkHarness
  { defaults = { ... }; }` directly, bypassing the flake module, now gets
  the same rejection: an out-of-choices value, or explicitly passing `null`
  for one of these seven knobs, now throws naming the knob, the bad value,
  and the valid choices, instead of silently rendering into the Launcher
  input document (a `null` used to render as an empty string, e.g.
  `MERGE_METHOD=""`).

If you set one of these seven knobs, either through `perSystem.spindrift.*`
or a direct `mkHarness` call, confirm the value is one of its documented
choices (see `docs/reference.md` or `spindrift --help --all`).

## `mkHarness`'s check-only return keys moved under `internals` (issue #2529)

A direct `mkHarness { ... }` call's return attrset no longer carries its
21 check-only keys (`build`, `run`, `manpage`, `bashCompletion`,
`fishCompletion`, `zshCompletion`, `imagePath`, `promptDir`, `skillsDir`,
`driverExecBin`, `roster`, …) at the top level. They now live under one
named `internals` attrset instead, e.g. `result.driverExecBin` becomes
`result.internals.driverExecBin`. This surface was never part of the
versioned Consumer contract (ADR 0010 scopes that to `image`/`spindrift`/
`packages`/`apps`; see `docs/reference.md`'s "Calling `mkHarness` directly"),
so it carries no semver bump, but any fixture or fork reaching into these
keys directly needs the `internals.` prefix added.

## Knob env overrides deprecated; use `--flag` or `settings.*` (ADR 0020)

`spindrift` now hands every nix-computed value to the launcher through one
**Launcher input document** (the resolved `settings.*` values plus build/run
artifacts), passed via a single `--input` flag. Precedence is **CLI flag >
flake `settings.<section>.<knob>` > baked default**. An ambient knob env var
(a forgotten shell export, a sourced `harness.env`, CI env) still wins over
the flake setting **this release** — the launcher warns, naming the variable
and both migration targets — but a future MINOR release makes it an error.
Secrets (`GH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`,
`JIRA_TOKEN`) and internal launcher→Box plumbing are unaffected — env keeps
those two jobs unchanged. `harness.env.example` now lists secrets only; move
any other knob you kept there to `settings.*` in your `flake.nix`, or pass it
as a flag per invocation.

A driving loop should forward `MAX_JOBS`/`CONTINUOUS_DISPATCH` as
`--max-jobs`/`--continuous-dispatch` flags rather than exporting them —
prefixing an invocation with `KNOB=x` is no longer a supported override
idiom for any other knob; set it in `flake.nix` `settings` instead.

| Env var (deprecated as a knob channel) | Flag | Flake setting |
|---|---|---|
| `AUTO_FORMAT` | `--auto-format` | `settings.promptSkillIteration.autoFormat` |
| `AUTO_LINT` | `--auto-lint` | `settings.promptSkillIteration.autoLint` |
| `BASE_BRANCH` | `--base-branch` | `settings.branches.baseBranch` |
| `BRANCH_PREFIX` | `--branch-prefix` | `settings.branches.branchPrefix` |
| `BWRAP_UNSHARE_NET` | `--bwrap-unshare-net` | `settings.sandbox.bwrapUnshareNet` |
| `CODE_FORGE` | `--forge-backend` | `settings.repository.codeForge` |
| `CODE_FORGE_REMOTE_URL` | `--remote-url` | `settings.repository.codeForgeRemoteURL` |
| `COMPLETE_LABEL` | `--complete-label` | `settings.lifecycleLabels.completeLabel` |
| `CONTINUOUS_DISPATCH` | `--continuous-dispatch` | `settings.concurrency.continuousDispatch` |
| `DEV_SHELL_NAME` | `--dev-shell-name` | `settings.sandbox.devShellName` |
| `DEV_SHELL_PROBE_TIMEOUT` | `--dev-shell-probe-timeout` | `settings.sandbox.devShellProbeTimeout` |
| `FAILED_LABEL` | `--failed-label` | `settings.lifecycleLabels.failedLabel` |
| `FILER_MODEL` | `--filer-model` | `settings.models.filerModel` |
| `GIT_USER_EMAIL` | `--user-email` | `settings.repository.gitUserEmail` |
| `GIT_USER_NAME` | `--user-name` | `settings.repository.gitUserName` |
| `HOLD_JITTER_SECS` | `--hold-jitter-secs` | `settings.selfHealing.holdJitterSecs` |
| `IN_PROGRESS_LABEL` | `--in-progress-label` | `settings.lifecycleLabels.inProgressLabel` |
| `ISSUE_NUMBER` | `--issue-number` | — |
| `ISSUE_TRACKER` | `--tracker` | `settings.issueDiscovery.issueTracker` |
| `JIRA_BASE_URL` | `--jira-base-url` | `settings.repository.jiraBaseURL` |
| `JIRA_EMAIL` | `--jira-email` | `settings.repository.jiraEmail` |
| `JIRA_INCLUDE_COMMENTS` | `--jira-include-comments` | `settings.issueDiscovery.jiraIncludeComments` |
| `JIRA_PROJECT_KEY` | `--jira-project-key` | `settings.repository.jiraProjectKey` |
| `JIRA_STATUS_MAPPING` | `--jira-status-mapping` | `settings.lifecycleLabels.jiraStatusMapping` |
| `LABEL` | `--dispatch-label` | `settings.issueDiscovery.label` |
| `LOCAL_ISSUES_DIR` | `--local-dir` | `settings.issueDiscovery.localIssuesDir` |
| `LOCAL_ISSUE_REFERENCE` | `--local-reference` | `settings.issueDiscovery.localIssueReference` |
| `MAX_FIX_ATTEMPTS` | `--max-fix-attempts` | `settings.selfHealing.maxFixAttempts` |
| `MAX_JOBS` | `--max-jobs` | `settings.concurrency.maxJobs` |
| `MAX_PARALLEL` | `--max-parallel` | `settings.concurrency.maxParallel` |
| `MAX_REBASE_ATTEMPTS` | `--max-rebase-attempts` | `settings.selfHealing.maxRebaseAttempts` |
| `MEMORY_LIMIT` | `--memory-limit` | `settings.sandbox.memoryLimit` |
| `MERGE_GUARD_PATHS` | `--merge-guard-paths` | `settings.branches.mergeGuardPaths` |
| `MERGE_MODE` | `--merge-policy` | `settings.branches.mergeMode` |
| `MERGE_POLL_INTERVAL` | `--merge-poll-interval` | `settings.branches.mergePollInterval` |
| `MERGE_POLL_TIMEOUT` | `--merge-poll-timeout` | `settings.branches.mergePollTimeout` |
| `MODEL` | `--model` | `settings.models.model` |
| `OVERLAP_GATE` | `--overlap-gate` | `settings.concurrency.overlapGate` |
| `PIDS_LIMIT` | `--pids-limit` | `settings.sandbox.pidsLimit` |
| `PODMAN_NETWORK` | `--podman-network` | `settings.sandbox.podmanNetwork` |
| `REPO_SLUG` | `--repo-slug` | `settings.repository.repoSlug` |
| `REVIEW_MODEL` | `--review-model` | `settings.models.reviewModel` |
| `SCOUT_MODEL` | `--scout-model` | `settings.models.scoutModel` |
| `SPINDRIFT_PROMPT_DIR` | `--prompt-dir` | — |
| `SPINDRIFT_SKILLS_DIR` | `--skills-dir` | — |
| `TRANSIENT_BACKOFF_SECS` | `--transient-backoff-secs` | `settings.selfHealing.transientBackoffSecs` |
| `TRANSIENT_RETRY_MAX` | `--transient-retry-max` | `settings.selfHealing.transientRetryMax` |

### Flag names re-cut to domains (ADR 0037 Pass 2)

The `Flag` column above shows each knob's **canonical** flag. Several were
renamed to read from their domain leaf, dropping a now-redundant prefix —
`--issue-tracker` → `--tracker`, `--code-forge` → `--forge-backend`,
`--merge-mode` → `--merge-policy`, `--git-user-name` → `--user-name`, and so on.
Every previous flag name **keeps working as a deprecated alias** (it resolves to
the same value; `spindrift --help --all` marks it `(deprecated)`), so no
dispatch script breaks — migrate at your leisure before the aliases are removed
at 1.0. The env-var names are unchanged. The primary flake surface is the domain
tree under `perSystem.spindrift.*` (see `docs/flake-options.md`); the
`settings.<section>.*` paths above remain as deprecated aliases until 1.0.

Full alias-to-domain mapping:

<!-- BEGIN GENERATED LEGACY SETTINGS MAPPING -- nix run .#regen -- DO NOT EDIT -->
| Legacy alias | Canonical replacement |
| --- | --- |
| `perSystem.spindrift.settings.branches.baseBranch` | `perSystem.spindrift.git.baseBranch` |
| `perSystem.spindrift.settings.branches.branchPrefix` | `perSystem.spindrift.git.branchPrefix` |
| `perSystem.spindrift.settings.branches.mergeGuardPaths` | `perSystem.spindrift.git.merge.guardPaths` |
| `perSystem.spindrift.settings.branches.mergeMethod` | `perSystem.spindrift.git.merge.method` |
| `perSystem.spindrift.settings.branches.mergeMode` | `perSystem.spindrift.git.merge.policy` |
| `perSystem.spindrift.settings.branches.mergePollInterval` | `perSystem.spindrift.git.merge.pollInterval` |
| `perSystem.spindrift.settings.branches.mergePollTimeout` | `perSystem.spindrift.git.merge.pollTimeout` |
| `perSystem.spindrift.settings.concurrency.continuousDispatch` | `perSystem.spindrift.dispatch.continuous.enable` |
| `perSystem.spindrift.settings.concurrency.maxJobs` | `perSystem.spindrift.dispatch.maxJobs` |
| `perSystem.spindrift.settings.concurrency.maxParallel` | `perSystem.spindrift.dispatch.maxParallel` |
| `perSystem.spindrift.settings.concurrency.overlapGate` | `perSystem.spindrift.dispatch.overlapGate` |
| `perSystem.spindrift.settings.issueDiscovery.issueTracker` | `perSystem.spindrift.issues.tracker` |
| `perSystem.spindrift.settings.issueDiscovery.jiraIncludeComments` | `perSystem.spindrift.issues.jira.includeComments` |
| `perSystem.spindrift.settings.issueDiscovery.label` | `perSystem.spindrift.issues.labels.dispatch` |
| `perSystem.spindrift.settings.issueDiscovery.localIssueReference` | `perSystem.spindrift.issues.localReference` |
| `perSystem.spindrift.settings.issueDiscovery.localIssuesDir` | `perSystem.spindrift.issues.localDir` |
| `perSystem.spindrift.settings.lifecycleLabels.completeLabel` | `perSystem.spindrift.issues.labels.complete` |
| `perSystem.spindrift.settings.lifecycleLabels.failedLabel` | `perSystem.spindrift.issues.labels.failed` |
| `perSystem.spindrift.settings.lifecycleLabels.inProgressLabel` | `perSystem.spindrift.issues.labels.inProgress` |
| `perSystem.spindrift.settings.lifecycleLabels.jiraStatusMapping` | `perSystem.spindrift.issues.jira.statusMapping` |
| `perSystem.spindrift.settings.models.filerModel` | `perSystem.spindrift.agents.drivers.<name>.models.filer` |
| `perSystem.spindrift.settings.models.model` | `perSystem.spindrift.agents.drivers.<name>.models.default` |
| `perSystem.spindrift.settings.models.reviewModel` | `perSystem.spindrift.agents.drivers.<name>.models.review` |
| `perSystem.spindrift.settings.models.scoutModel` | `perSystem.spindrift.agents.drivers.<name>.models.scout` |
| `perSystem.spindrift.settings.models.workerModel` | `perSystem.spindrift.agents.drivers.<name>.models.worker` |
| `perSystem.spindrift.settings.promptSkillIteration.autoFormat` | `perSystem.spindrift.agents.format.enable` |
| `perSystem.spindrift.settings.promptSkillIteration.autoLint` | `perSystem.spindrift.agents.lint.enable` |
| `perSystem.spindrift.settings.repository.boxForgeAndIssueAccess` | `perSystem.spindrift.forge.boxAccess` |
| `perSystem.spindrift.settings.repository.codeForge` | `perSystem.spindrift.forge.backend` |
| `perSystem.spindrift.settings.repository.codeForgeAccumulationRepoDir` | `perSystem.spindrift.forge.accumulationRepoDir` |
| `perSystem.spindrift.settings.repository.codeForgeRemoteURL` | `perSystem.spindrift.forge.remoteURL` |
| `perSystem.spindrift.settings.repository.ghTokenRefreshFile` | `perSystem.spindrift.forge.ghTokenRefreshFile` |
| `perSystem.spindrift.settings.repository.gitUserEmail` | `perSystem.spindrift.git.user.email` |
| `perSystem.spindrift.settings.repository.gitUserName` | `perSystem.spindrift.git.user.name` |
| `perSystem.spindrift.settings.repository.jiraBaseURL` | `perSystem.spindrift.issues.jira.baseURL` |
| `perSystem.spindrift.settings.repository.jiraEmail` | `perSystem.spindrift.issues.jira.email` |
| `perSystem.spindrift.settings.repository.jiraProjectKey` | `perSystem.spindrift.issues.jira.projectKey` |
| `perSystem.spindrift.settings.repository.repoSlug` | `perSystem.spindrift.forge.repoSlug` |
| `perSystem.spindrift.settings.sandbox.bwrapUnshareNet` | `perSystem.spindrift.infra.network.bwrapUnshare` |
| `perSystem.spindrift.settings.sandbox.devShellName` | `perSystem.spindrift.infra.devShell.name` |
| `perSystem.spindrift.settings.sandbox.devShellProbeTimeout` | `perSystem.spindrift.infra.devShell.probeTimeout` |
| `perSystem.spindrift.settings.sandbox.memoryLimit` | `perSystem.spindrift.infra.limits.memory` |
| `perSystem.spindrift.settings.sandbox.pidsLimit` | `perSystem.spindrift.infra.limits.pids` |
| `perSystem.spindrift.settings.sandbox.podmanNetwork` | `perSystem.spindrift.infra.network.podman` |
| `perSystem.spindrift.settings.selfHealing.holdJitterSecs` | `perSystem.spindrift.dispatch.retry.holdJitter` |
| `perSystem.spindrift.settings.selfHealing.maxBudgetTokens` | `perSystem.spindrift.dispatch.budget.tokens` |
| `perSystem.spindrift.settings.selfHealing.maxBudgetUSD` | `perSystem.spindrift.dispatch.budget.usd` |
| `perSystem.spindrift.settings.selfHealing.maxFixAttempts` | `perSystem.spindrift.dispatch.retry.maxFix` |
| `perSystem.spindrift.settings.selfHealing.maxRebaseAttempts` | `perSystem.spindrift.dispatch.retry.maxRebase` |
| `perSystem.spindrift.settings.selfHealing.preflightStaleBase` | `perSystem.spindrift.git.merge.preflightStaleBase` |
| `perSystem.spindrift.settings.selfHealing.transientBackoffSecs` | `perSystem.spindrift.dispatch.retry.transientBackoff` |
| `perSystem.spindrift.settings.selfHealing.transientRetryMax` | `perSystem.spindrift.dispatch.retry.transientMax` |
<!-- END GENERATED LEGACY SETTINGS MAPPING -->

## `REVIEW_EFFORT` dispatch-time override removed (issue #2512)

> **Restored (issue #3171):** a later release brought the dispatch-time
> override back, for `REVIEW_MODEL` too, with cleaner semantics than the
> pre-#2512 behavior this section removed: an explicit
> `REVIEW_MODEL=...`/`REVIEW_EFFORT=...` (or `--review-model`/
> `--review-effort`) at dispatch now overrides the baked roster reviewer
> entry on an already-built image, no rebuild needed — precedence is
> dispatch-time env > baked roster reviewer entry > coordinator fallback,
> and unset/empty at dispatch leaves the baked chain unchanged. The rest of
> this section describes the interim releases between #2512 and #3171; the
> default-behavior change below (unset `REVIEW_EFFORT` follows the roster
> reviewer's effort, not the coordinator's) still stands.

`REVIEW_EFFORT` (`--review-effort` / `perSystem.spindrift.agents.models.reviewEffort`)
no longer takes effect as a live, per-dispatch Box-runtime override —
`REVIEW_EFFORT=xhigh spindrift dispatch ...` (or `--review-effort xhigh`) is
now a silent no-op against an already-built image. The knob now has the same
shape `REVIEW_MODEL` already has: it only sets the roster `reviewer` entry's
effort at nix build time, baked into the image before dispatch, which the
orchestrator's code-owned review pass then reads via the prompt-assembly
Handoff. Set `perSystem.spindrift.agents.models.reviewEffort` (since issue
#5055, `perSystem.spindrift.agents.drivers.<name>.models.reviewEffort`) in
your Consumer flake (or the roster's `reviewer` entry directly) and rebuild
(`spindrift build`) instead.

Until issue #5350, under `DRIVER=opencode` specifically, the review pass's
effort always fell back to the coordinator's own `--effort`: opencode's
`agentsJsonTemplate` never renders a `reviewer` key, so there was no roster
value for the Handoff to extract, and
`perSystem.spindrift.agents.models.reviewEffort` had no effect. The Handoff
now reads `reviewer.md`'s `reasoningEffort:` instead.

This is also a default-behavior change, not just a removed override: with
`REVIEW_EFFORT` unset, the review pass previously fell back to the
coordinator's own `--effort`; under `DRIVER=claude` it now runs at the
roster reviewer's effort (`rosterDefaults.reviewer.effort`, `"high"` by
default) instead. Every default-roster orchestrator Consumer whose
coordinator runs below `high` sees its review pass cost rise accordingly
unless it pins `perSystem.spindrift.agents.drivers.<name>.models.reviewEffort`
(or the roster's `reviewer` entry) explicitly.

| Removed capability | Replacement |
|---|---|
| Dispatch-time `REVIEW_EFFORT=...` / `--review-effort ...` override | `perSystem.spindrift.agents.drivers.<name>.models.reviewEffort` in your Consumer flake under `DRIVER=claude` (image rebuild required), and under `DRIVER=opencode` too since issue #5350 |

## `nix run .#run` / `nix run .#build` (removed in v0.5.0)

spindrift 0.1.1 introduced a unified CLI. The `nix run .#run` and `nix run
.#build` app idioms were deprecated at that point and were removed in
**v0.5.0** (issue #613) — a Consumer invoking either now gets an
unknown-flake-output error, not a forwarding alias.

### Quick-start with the new CLI

```sh
# Enter the dev shell (spindrift goes on PATH automatically)
nix develop      # or: direnv allow  (if your repo has .envrc)

# Dispatch all ready-for-agent issues
spindrift dispatch

# Dispatch a single issue
spindrift dispatch 123

# Build / realize the agent image without running any agent
spindrift build

# Dispatch without auto-building (fail fast if image absent)
spindrift dispatch --no-build

# Show all flags and subcommands
spindrift --help

# Print the installed version
spindrift --version
```

### Old → new mapping

| Old command              | New command              | Notes                               |
|--------------------------|--------------------------|-------------------------------------|
| `nix run .#run`          | `spindrift dispatch`     | Removed alias (v0.5.0)              |
| `nix run .`              | `spindrift dispatch`     | `apps.default` now points to CLI    |
| `nix run .#build`        | `spindrift build`        | Removed alias (v0.5.0)              |
| `ISSUE_NUMBER=42 nix run .#run` | `spindrift dispatch 42` | Positional arg replaces env var |

### Template quick-start

Consumer flakes generated from `nix flake init -t github:jordansmall/spindrift`
now include a `.envrc` (`use flake`) and a `devShells.default` that puts
`spindrift` on PATH via `nix develop` or direnv. See `flake.nix` in the
template for the full pattern.

### Why the change?

ADR-0010 established a single `spindrift` CLI as the primary surface for the
harness. The old `nix run .#run` / `.#build` split was a build artefact, not a
user-facing design. The unified CLI is easier to discover, script, and extend.

## `DEPS_POLL_SECS` / `DEPS_WAIT_SECS` (removed)

`DEPS_POLL_SECS`/`DEPS_WAIT_SECS` (`settings.concurrency.depsPollSecs`/
`depsWaitSecs`) configured the in-process dependency-wave poll loop. That
loop was deleted (ADR 0019): every dispatch invocation now runs at most one
wave and exits, so the poll/wait knobs configure nothing. Setting either in
`settings.concurrency` now fails at flake-eval time with an unknown-key
error naming the valid keys.

`MAX_JOBS` still caps the wave size (`0` means uncapped); re-invoking
`dispatch` (directly, or via a driving loop) is how a dependency graph
drains wave by wave.

| Removed knob     | Replacement                             |
|------------------|------------------------------------------|
| `DEPS_POLL_SECS` | none — remove it from your settings/env |
| `DEPS_WAIT_SECS` | none — remove it from your settings/env |

## `spindrift engage` (removed in v0.2.0)

`spindrift engage <issue>` was removed in **v0.2.0**. Use
`spindrift recover <issue>` instead — it performs the same merge-gate/adopt
operation.

| Removed command              | Replacement command           |
|------------------------------|-------------------------------|
| `spindrift engage <issue>`   | `spindrift recover <issue>`   |
