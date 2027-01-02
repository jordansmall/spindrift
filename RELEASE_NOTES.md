# Release notes

Highlights for each released version of **spindrift**, the nix-based harness
that runs headless coding agents in disposable per-issue containers (the "Box").

For a detailed view of every change, see [`CHANGELOG.md`](CHANGELOG.md).
Anything tagged **⚠ Breaking** may need a change on your end when you upgrade,
depending on how you use spindrift; it won't affect everyone.
A breaking release also says whether its working directory can be shared with
the previous [breaking series](VERSIONING.md#breaking-series-and-a-shared-working-directory).

---

## 0.40.3 — 2027-01-01

More for host schedulers: `spindrift demand` says whether Security sweeps
are due, Butler and Security sweeps stop on a signal, and two launchers
started together no longer trip over each other.

No breaking changes.

- **`spindrift demand` reports Security sources.** The record has a new
  `security` array with one entry per source in `SECURITY_SOURCES`: its
  name, whether a `security` run would sweep it now, and for a source
  that isn't due, the time it next could be. It's the same decision the
  `security` verb makes, but asking claims nothing and starts no Box. A
  source whose alerts can't be read (a refused token, say) comes back as
  `unreadable` with the reason, and the rest of the record still
  answers. With no sources enabled the array is empty and nothing else
  changes.
- **`--answer-cache` covers Security sources too.** A source reported not
  due until a given time is answered from the cache until that time
  passes, with no alert or Ledger read. A due source is always read
  fresh. Changing a cadence, a budget, the source list or the target
  repo makes the cache ask again.
- **Butler and Security sweeps stop when asked.** `spindrift butler` and
  `spindrift security` now handle SIGINT and SIGTERM the way dispatch and
  recover do. The first signal ends the sweep's Box, releases its claim
  and exits 7. Nothing is marked swept, so the unit is picked up again
  on the next run instead of waiting out its interval or claim timeout.
  The stopped run still counts toward the day's sweep budget.
- **A launcher skips issues another live run holds.** When two launchers
  started a moment apart in one checkout, the second could count an
  issue the first had just claimed as its job, then skip it and exit
  having done nothing. Selection now passes over a held issue before
  counting jobs and takes the next one. If every listed issue is held,
  the run exits 2, the same as an empty queue.
- **PRs GitHub won't rebase get the conflict treatment.** GitHub can
  report a PR as mergeable and still refuse to rebase-merge it, when its
  commits conflict one by one with the base. spindrift used to read that
  refusal as a checks block or a permanent failure and leave the PR for
  a human. The GitHub Connector now reports such a PR as conflicting, so
  it gets rebased and conflict-resolved like any other.

---

## 0.40.2 — 2026-12-30

Host-side git can no longer hang on a stalled remote, and a repo that
refuses auto-merge is caught before any Box runs.

No breaking changes.

- **Network git calls give up after five minutes.** A stalled remote could
  hang a Butler sweep, the Daemon's tip check, or a continuous-dispatch
  launcher between waves, sometimes forever. Every host-side fetch, push
  and remote lookup now has a five-minute limit and takes its helper
  processes down with it, so nothing is left running behind a timed-out
  call. A timeout is treated like any other failed fetch or push.
- **`MERGE_MODE=auto` is checked at startup, everywhere.** The check that
  the repo allows auto-merge used to run only in bare `spindrift dispatch`.
  `dispatch <n>`, `recover` and the Butler now refuse at startup too,
  instead of running a Box, waiting for green CI and then settling
  `merge-blocked`. `preview` and `doctor` report the same failure. Research
  and Security runs land no PR, so they aren't held to it. To clear it,
  enable auto-merge on the repo or set `MERGE_MODE` to `manual` or
  `immediate`.
- **A Box's repo mirror points at the base branch.** On GitHub, Forgejo and
  Connector forges, the mirror a Box clones now holds every remote branch
  with `HEAD` at the base branch, as the `git` forge's already did. It used
  to sit on the remote's default branch. Tags are no longer fetched
  explicitly, so only tags reachable from a fetched branch arrive. This
  only matters if a custom prompt or Box hook reads a tag or `origin/HEAD`
  from that clone.
- **A missing base branch fails with one clearer error.** It now fails at
  the mirror fetch on every network forge and names the remote's default
  branch. The wording changed, so update any script that matches the old
  text.

---

## 0.40.1 — 2026-12-27

Fewer reads against your tracker, a credential-free "can this host start a
Box?" check, and a safer landing when the last review rejects late changes.

No breaking changes.

- **Fewer calls to your tracker and forge.** Each dispatch selection pass
  and each `spindrift demand` run now reads an issue, blocker or PR once,
  however many issues depend on it. Label swaps on GitHub skip an issue
  read they didn't need. `spindrift demand --answer-cache` goes further:
  it keeps answers in `.spindrift/demand-answer-cache.json` and asks the
  server only for what changed, so re-probing an unchanged queue is
  cheap. The file stays under 8 MiB, and only `demand` uses it; dispatch
  and recover always read fresh.
- **`doctor --runtime-only` for schedulers.** It runs just the runtime and
  sandbox checks, resolves no credentials and touches no tracker or forge,
  and prints one versioned JSON document with each check's outcome and
  remedy. Plain `doctor` is unchanged.
- **A blocked final review keeps the approved work.** When the review of a
  land pass's late changes blocks, but the reviewer already approved an
  earlier commit, spindrift now lands that approved commit instead of
  failing the run. The PR body says the late changes were dropped, the
  review findings get posted, and a follow-up issue carries the dropped
  changes and why they were rejected.
- **Conflicting PRs get rebased instead of timing out.** GitHub runs no CI
  on a PR that already conflicts with its base, so spindrift used to wait
  out the merge timeout and close it as a CI timeout. It now spots the
  conflict early, rebases (sending it to conflict-resolve if needed) and
  carries on as normal, in every merge mode.
- **`agent-recover` works on the host again.** Since 0.38.2 the Daemon,
  `spindrift demand` and a bare `spindrift recover` only picked up
  `agent-recover-trigger`, so labeling an issue `agent-recover` did
  nothing there. They read `agent-recover` again, and
  `agent-recover-trigger` only starts the Actions recover workflow. Every
  claim clears both labels, and doctor knows about both. If you switched to
  `agent-recover-trigger` to recover on a host, switch back.
- **Smaller fixes.** A blocker that points at a pull request now resolves:
  a merged or closed PR clears it instead of holding the dependent issue
  forever. A Jira backlog read across several labels comes back newest
  first again, which duplicate detection relies on. The report pipe's
  settled record now names the settle reason, so a merged PR and one left
  open read differently. A Connector that fails to load can no longer
  flood the error output.

---

## 0.40.0 — 2026-12-21

Groundwork for driving spindrift from another program: a demand count,
recovery for stranded issues, up-front readiness checks and a versioned
report pipe.

No breaking changes.

- **`spindrift demand` says how much work is waiting.** It prints one JSON
  record of how many issues the work and research kinds would take if a
  run started now, and how many `recover` would pick up, then exits
  without claiming or locking anything. It also splits in-progress issues
  by whether a live launcher holds them, and lists candidates held by a
  blocker this launcher will never work, such as one in another repo. The
  record and its exit codes are versioned, so a script can rely on them.
- **Stranded issues can be recovered.** A launcher that died before
  settling used to leave its issue on `agent-in-progress` until someone
  noticed. Each claim now leaves a marker beside the per-issue lock, and
  `spindrift recover --include-stranded` adopts those issues, oldest
  first. An open PR or a finished bundle goes through the usual merge or
  relay. With nothing to salvage, the issue goes back up for dispatch
  with a comment saying why, and it waits longer each time this happens.
  The Daemon doesn't pass the flag, so nothing changes unless you do.
- **`--no-build` checks the whole Box before it starts.** It now checks
  every Box artifact and the Connector sandbox before touching the
  tracker, refuses to build a missing sandbox, and exits with a new code,
  8, so a wrapper can tell "build first" from any other failure. If yours
  treated exit 1 as that case, look for 8 instead. `spindrift build` now
  readies the Connector sandbox too. Doctor's new `--require-runtime` and
  `--require-cgroup-delegation` flags make it fail when this host can't
  actually start a Box.
- **Late merges on your own schedule.** `spindrift late-merges` runs the
  late-merge sweep and exits, and `SPINDRIFT_SKIP_LATE_MERGE_SWEEP=1`
  stops each dispatch run from sweeping again at the end. The sweep now
  reaches back from the last sweep that succeeded, so a working directory
  left idle for more than 14 days no longer misses merges, and one Pass
  log it can't read no longer stalls the whole sweep.
- **A richer report pipe.** Every record now carries a version marker. A
  new `limit_wait` record says when a run is waiting out a model-account
  limit, with the reset time when it's known, so a waiting run can be
  told apart from a stuck one. A recover run's settled record says whether
  the issue landed, was released or was parked. A fix pass that runs out
  of limit retries now says `limit-exhausted` in its note.
- **Building a Consumer's Harness from outside.** The flake module
  publishes each Driver's Harness arguments, and a Harness returns the
  derivations its Box and Connector sandbox come from. `mkHarness` takes
  `hostNixpkgs`, which keeps a Consumer's overlays off the launcher and
  other host programs, and `builderFallback = false`, which stops the OCI
  builder container from mounting the working directory. Helpers list
  the settings each runner family ignores and the credentials a Driver
  needs.
- **Fewer hangs, races and silent typos.** Host-side clones give up after
  five minutes, so a stalled SSH connection can't hold a settle run or a
  Daemon slot. Two OCI Boxes loading the same Driver's image at once no
  longer tag each other's image, and a running bwrap launcher keeps its
  snapshot even when a newer build lands. Started from a directory that
  isn't a git checkout, `preview` and continuous dispatch now refuse, and
  doctor no longer reads an unrelated parent checkout's registries. A
  typo in a backend row or in `byName` next to an explicit roster now
  fails evaluation instead of being ignored.

---

## 0.39.2 — 2026-12-20

A fix release: PR rebases respect the branch a PR targets, Daemon children
stay on one issue, and security alert sweeps work on Jira.

No breaking changes.

- **Retargeted PRs aren't rebased onto the wrong branch.** A PR aimed at a
  branch other than the base branch (one a human retargeted, say) used to
  get rebased onto the base branch and force-pushed, so its eventual merge
  dragged the whole base branch along. The GitHub and Forgejo Connectors
  now report each PR's base, and the rebase refuses a PR whose base
  doesn't match. Connectors that don't report a base behave as before.
- **Daemon children work one issue each.** If your Launcher input turned on
  continuous dispatch, each Daemon child kept picking up issue after issue
  and exited in ways the Daemon didn't expect. Children now always run a
  single issue, whatever that setting says.
- **`.npmrc` references no longer break the Box.** The Box used to export a
  placeholder for every unset `${NAME}` in a tracked `.npmrc`, so a line
  like `cache=${XDG_CACHE_HOME}/npm` broke Go builds, and `${GIT_DIR}` or
  `${NODE_OPTIONS}` broke git or node. Only names used in credential keys
  (`_authToken`, `_auth`, `_password`, `username`) get a placeholder now.
  Any other unset reference makes yarn stop and name the variable, as it
  would on any machine.
- **Security alert sweeps work on Jira.** A finding filed on Jira was
  recorded without its issue key, so the alert never came back after the
  finding closed. An alert deduped against an existing Jira issue was
  left undecided, so every sweep filed it again. Both now record the key.
- **A refused issue search gets its retry.** When GitHub or Forgejo refused
  a dedup search (too many terms, or text it couldn't quote), the agent
  saw "no search" and fell back to weaker dedup. It now sees
  `invalid_query` and retries with a simpler search, as its instructions
  already said to.
- **Forgejo under a subpath matches its https checkout.** With a
  `FORGEJO_BASE_URL` like `https://host/gitea`, an https clone of the
  Target repo was never recognised, which hid doctor's registry rows and
  broke route resolution. It matches now.
- **Tighter limits around Connectors.** One launcher reads cross-repo
  blockers from at most six other repos; a dependent that names a seventh
  holds with the unresolvable-blocker notice. A third-party Connector
  whose update starts sending a new header or GraphQL document is refused
  until you accept it. A crashing Connector can no longer flood logs with
  a huge stack trace, and large failing CI logs are scanned much faster,
  so self-heal is far less likely to time out reading one.

---

## 0.39.1 — 2026-12-20

Research now judges whether a finding is worth doing, not only whether it's
true, and the Security kind actually runs on GitHub.

No breaking changes.

- **The Security kind works on GitHub.** In 0.39.0, `spindrift security`
  stopped with "has no security-alert reader" and `spindrift doctor` said
  the forge serves no security-alert read, so no sweep ever reached the
  alerts. Both now read them, and doctor reports what the forge really
  answers: readable, a missing permission, or a scanner that's off.
- **Research rejects findings that aren't worth doing.** A finding earns
  `recommend` only when the researcher can name a concrete consequence of
  never doing it, and a refactor has to delete something or ease a named
  next change. A finding that is true but fails that bar is a `reject`,
  which closes the issue as it always has. Each reject rationale opens with
  a reason: `already-fixed`, `duplicate #N`, `no-consequence`,
  `thin-refactor` or `wrong-fix`. Expect research to close more findings.
- **Research looks for duplicates first.** Before its verdict the
  researcher searches open and closed issues for the same work and rejects
  a finding another issue already covers. Where no issue search reaches the
  Box (the `log` carrier, the `local` tracker), the verdict comment says no
  duplicate search ran.
- **Fewer `unclear` verdicts.** The researcher answers `unclear` only when
  a human's answer would flip the verdict and it can't find that answer
  itself. The comment then says which answer leads to which verdict, and
  what happens if nobody answers.
- **A verdict can narrow the work, never widen it.** A real problem with an
  oversized fix is recommended at its smallest fix, and the agent that
  later works the issue follows that narrower scope over the issue's
  acceptance criteria. A finding whose problem is already fixed, or whose
  proposed change is wrong, is rejected instead of being rebuilt from the
  leftovers.
- **Review files fewer findings.** Review triage applies the same bar and
  drops an out-of-scope finding that fails it instead of filing it, so
  fewer findings go to research only to be rejected. Security findings are
  never dropped this way, and a finding the agent is merely unsure about is
  still escalated.
- **Prompt overrides need the new pieces.** These rules live in the default
  prompts. If you override the prompt directory, copy in the fragments and
  variables [`MIGRATING.md`](MIGRATING.md) lists, or the Box silently gets
  none of them.

---

## 0.39.0 — 2026-12-19

A new Security kind turns the forge's security alerts into finding issues,
quickstart asks which Driver to use, and agents see an issue's parent and
siblings.

No breaking changes.

- **Security alerts become finding issues.** `spindrift security` is a new
  Dispatch kind that reads the repository's open Dependabot and code
  scanning alerts and files an `agent-security-finding` issue for the ones
  that need a decision, each linking the alerts it covers. It's off until
  you list sources in `SECURITY_SOURCES` (`dependency`, `code`, or both);
  the daemon then sweeps whenever an alert needs a decision. It only
  advises: spindrift never dismisses or fixes an alert itself. It works on
  GitHub only (Forgejo has no alerts to read), and the token needs read
  access to Dependabot and code scanning alerts; `spindrift doctor` checks
  each source and names the permission that's missing.
- **Findings carry the alert's severity, and can dispatch themselves.**
  Critical and high alerts get the matching `agent-priority-*` label, and
  `SECURITY_SEVERITY_FLOOR` ignores alerts below a severity you pick.
  Promotion to the work queue is off by default. Set
  `SECURITY_MAX_PROMOTIONS_PER_DAY` above 0 and dependency bumps with a
  patched version go straight to `ready-for-agent` once a second reviewer
  agrees; everything else waits for a human. Sweeps, findings and tokens
  have their own daily caps.
- **Quickstart asks which Driver to use.** The wizard now offers claude,
  opencode or pi (and a model for the last two) and writes the choice into
  the flake. You can also leave the agent credential blank: the wizard
  still finishes and names the `harness.env` variable to fill in before
  your first dispatch.
- **PR bodies open with a plain summary.** The agent now starts a PR body
  with a short paragraph saying what changes once it merges and what is
  left alone, before the issue reference and the detail. If the Target
  repo's `AGENTS.md` or `CLAUDE.md` says how a PR body should read, that
  wins. If you override the prompt directory, add the new variable
  [`MIGRATING.md`](MIGRATING.md) lists, or the agent gets no summary step.
- **Agents see the parent and sibling issues.** On GitHub, an issue that is
  a sub-issue now shows the agent its parent and the open siblings. During
  review triage the agent reads a sibling that might already cover a
  finding and leaves the finding to it, so the later slices of a split-up
  spec stop being filed as findings against the earlier ones.
- **Fewer duplicate finding issues.** Issue search now matches on any term
  instead of all of them, so a longer subject still turns up overlapping
  issues. The Filer also reads the closest open hits before filing and
  skips a finding one of them already covers.
- **Fixes.** Under `MERGE_MODE=immediate`, a conflict resolve that pulled a
  guarded path into the PR could merge without human review; the merge
  guard now runs again after a resolve. The delta review no longer counts
  against `--max-slices`, so it isn't skipped on a run that used up its
  review rounds.

---

## 0.38.3 — 2026-12-12

The live heartbeat gets more useful on pi and opencode, and its narration
reads in whole sentences.

No breaking changes.

- **pi's heartbeat follows its subagents.** pi runs used to go quiet in the
  heartbeat while a subagent worked: subagents rarely write text, and most
  tool calls in a pi log line were dropped. The heartbeat now counts every
  tool call, shows which subagent is working, and narrates a message's
  thinking when it has no text.
- **opencode's heartbeat shows tool activity.** opencode runs now get the
  same tool counts, phase and model header lines that claude runs have.
- **Narration keeps whole sentences.** A narration line now holds as many
  complete sentences as fit, instead of stopping at the first full stop.
  It never ends mid-sentence; only a first sentence that's too long on its
  own still gets cut with an ellipsis.
- **Heartbeat helpers for Driver authors.** The SDK has a shared table for
  describing a Driver's tools (how each one counts and which phase it
  marks), and an opt-in `NarrateReasoning` setting that narrates every
  message, subagents included, falling back to reasoning when a message has
  no text. claude, opencode and pi build their heartbeats from the table,
  and pi turns on `NarrateReasoning`.

---

## 0.38.2 — 2026-12-11

PR review feedback reaches Forgejo, automated reviewers' comments are
filtered and treated as claims to verify, and the daemon can recover issues
by label.

No breaking changes.

- **Recover fires from `agent-recover-trigger`.** Labeling an issue
  `agent-recover` no longer does anything. Create the `agent-recover-trigger`
  label (`spindrift doctor` offers to, or use `gh label create`) and apply
  that one instead; the old label can go. The
  label also works without the workflow now: the daemon's recover kind and
  a bare `spindrift recover` pick up labeled issues, adopt the open PR and
  run the merge gate. Whichever side removes the label first runs the
  recover, so the workflow and the daemon never adopt the same issue twice.
- **PR review feedback works on Forgejo.** `PR_REVIEW_FEEDBACK` is no longer
  GitHub-only. It needs Forgejo v15 or later, which the launcher checks
  before dispatching anything. Before v18 the reviewer isn't notified of
  spindrift's thread replies. Forgejo also can't say whether a thread is
  outdated, so the agent always sees the diff hunk it's on, and review
  summaries get one PR comment in reply.
- **Automated reviewers' feedback is filtered.** With PR review feedback
  on, threads only bots have commented on and bot review summaries no
  longer reach the agent, and `github-actions` comments are always dropped.
  A thread a human has joined still comes through, with each bot comment
  tagged. The prompts tell the agent to treat those comments as claims to
  check against the code, decline anything doubtful or out of scope, and
  say what it checked when it marks a bot-only thread addressed. If you
  override the prompt directory, add the new variables
  [`MIGRATING.md`](MIGRATING.md) lists, or the agent gets none of that
  framing.
- **Opt in to bot-only threads.** Turn on `PR_REVIEW_BOT_FEEDBACK` (flake
  option `forge.prReviewBotFeedback`; off by default) to have bot-only
  threads read in, labeled as such, instead of dropped. It needs
  `PR_REVIEW_FEEDBACK` and GitHub; any other setup fails the build or is
  refused at launcher startup. Bot review summaries and `github-actions`
  comments stay dropped either way.
- **Tighter Connector permissions.** Connector Routes can now match one
  exact path instead of a whole subtree. The Forgejo and GitHub Connectors'
  write Routes use this, so the Forgejo one can no longer submit an
  approving review or resolve a review thread. Review thread data from a
  Connector is also checked the way issue comments are, so an author name
  with a newline in it can't forge headings in the agent's review text.
- **Doctor can create just the required labels.** When both required and
  advisory labels are missing, the create prompt now offers all, required
  only, or none. Piping `y` still creates everything.
- **Fixes.** A `BASE_BRANCH` missing from the remote now fails the Pass up
  front with an error naming it and the remote's default branch. A
  `PI_MODELS_TOKEN` from a `_CMD` refreshes every 5 minutes, so cached
  cloud tokens no longer expire mid-run. An empty or cut-off answer from
  GitHub costs a retry instead of failing the dispatch. PR review text
  keeps recently active threads when it hits its size cap. Under Intercept
  Binding, the launch check that a host's toolchain trusts the Box CA now
  covers routes whose paths you pinned by hand.

---

## 0.38.1 — 2026-12-09

Agents can read and answer PR review comments on GitHub, and the registry
proxy reads Gradle build scripts and lets you pin a route's paths by hand.

No breaking changes.

- **Agents answer PR review feedback.** Turn on `PR_REVIEW_FEEDBACK` (flake
  option `forge.prReviewFeedback`; off by default, GitHub only) and a
  re-dispatch on an issue with an open agent PR hands the Box that PR's
  unresolved review threads, plus any review summaries left on its latest
  commit. The agent answers each one as addressed, declined with a reason,
  or needing no response, and the reviewer pass won't sign off while one is
  unanswered. Once the push succeeds, spindrift replies in each thread (an
  addressed reply names the commit) and answers the review summaries in one
  PR comment. It never resolves a thread; that's the reviewer's call.
  Turning the knob on with any other forge fails the build, and a runtime
  override is refused at launcher startup.
- **Custom prompts and review feedback.** If you override the prompt
  directory and turn the knob on, add the new thread-disposition variables
  to your issue, fix and review prompts, or the agent is never asked to
  answer. [`MIGRATING.md`](MIGRATING.md) shows where they go.
- **Gradle routes derive their own path-set.** The registry proxy now reads
  the literal `maven { url ... }` repository URLs in committed
  `settings.gradle(.kts)` and `build.gradle(.kts)` files, root and
  subprojects, so a gradle route on such a host needs no hand-written path,
  `upstream-origin` or `allow`. A URL it can't read literally (a variable,
  a property, interpolation) isn't guessed: discovery lists it, and you
  declare the path by hand as before.
- **Pin a route's paths by hand on any host.** Under Intercept Binding, a
  `path-set = "declared"` route can now sit on a host the repo's config names
  a registry on, which launch used to refuse. Its `allow` prefixes replace
  the derived set, so the route only changes when you edit the routes file.
  `spindrift doctor` lists the derived subtrees the pin leaves out.
- **Intercept routes learn same-host download paths.** Under Intercept
  Binding, a registry whose index points downloads at another path on the
  same host (an Artifactory cargo registry, say) now works without an
  `allow` entry, as it already did under Config Binding.

---

## 0.38.0 — 2026-12-07

Intercept Binding arrives, letting package tools keep their real registry
hosts behind a per-Box CA, agents get a few tries to fix a misformatted
outcome line, and rate limits, credential floors and bwrap hangs get fixes.

No breaking changes.

- **Intercept Binding, a second way to wire the registry proxy.** Set
  `binding = "intercept"` in the routes file and the toolchain keeps each
  route host's real name and the repo's own config instead of being pointed
  at a local proxy URL. The launcher answers those hosts' TLS with a
  short-lived CA made for that Box alone (its key never leaves launcher
  memory), and the Box trusts it through the usual settings for OpenSSL, Go,
  .NET, git, Node, cargo and the JVM. It works on OCI and on bwrap's isolated
  network modes, over the unix socket or the TCP fallback, and serves port
  443 only. `spindrift doctor` shows which binding is selected. Every request
  to a route host now goes through the proxy, so paths outside a route's
  path-set get a 403 until you add them to `allow`. For a registry with no
  built-in ecosystem support, a route can set `path-set = "declared"` and
  list its `allow` prefixes by hand; doctor flags those as not drift-checked.
- **More tries to fix a misformatted outcome line.** An agent that glues its
  `SPINDRIFT_OUTCOME` line onto a sentence, or gets a field wrong, is now
  shown the rejected line and why, and resumed up to `MARKER_FORMAT_RETRIES`
  times instead of once (set `dispatch.markers.formatRetries`; default 2, 0
  turns it off). A reviewer's malformed verdict line gets the same retries,
  and a retry can't flip the verdict it first gave. When the retries run
  out, the run settles with a note quoting the rejected line instead of
  claiming the work was never reviewed.
- **Rate limits wait for the real reset.** When GitHub rate-limits a
  Connector call, the daemon now holds until the reset GitHub names (capped
  at an hour) instead of a fixed fallback, and a rate-limited 403 is no
  longer mistaken for an auth failure. Re-run `spindrift connectors accept`
  and commit the routes diff so the github Connector can read the header it
  needs; until then doctor shows an advisory. [`MIGRATING.md`](MIGRATING.md)
  has the details.
- **Tighter credential floors.** The credential deny hook now covers file
  edits and writes, not just reads, and opencode's read and edit deny rules
  now apply after a Target repo's own opencode config, so a repo-level
  `"*": "allow"` can't reopen credential paths. Credential dirs and scratch
  repo mirrors left behind by a killed or crashed launcher are cleaned up on
  the next start.
- **bwrap no longer hangs on an unpatched pasta.** A host pasta hit by the
  passt exit race could hang the launcher at start-up or hold a finished Box
  forever; both now give up with a warning naming the race. A Box killed
  while waiting on the host pre-build lock, or just before it launched, now
  actually stops.
- **Fewer stuck or wasted runs.** On GitHub or Jira, a read-only run that
  can't land now parks at `agent-failed` with a `spindrift recover N`
  pointer, instead of wearing a recoverable label that nothing ever cleared.
  The butler no longer promotes findings that touch `.github/workflows/`,
  which its push credential can't write. If you override `scout-prompt.md`,
  drop its `${SKILL_PREAMBLE}` line: the scout has no skills to offer.
- **Forge and Connector fixes.** A `FORGEJO_BASE_URL` with a port now
  matches your checkout's remote, and so does a third-party forge
  Connector's. A Connector advertising both push-only and PR support is now
  refused instead of quietly stranding a read-only run's work. Shell
  completion of issue numbers reads one page instead of timing out on a big
  queue.

---

## 0.37.0 — 2026-12-04

pi and opencode now run only as Connectors, yarn classic repos install
through the registry proxy, and Connector sandboxes under bwrap finally get
their resource caps.

**⚠ Breaking changes** this release: shadow and primary mode are gone, along
with their Connector options, `mkHarness` arguments and `spindrift
shadow-replay`.

- **⚠ Breaking: shadow and primary mode are gone.** Every Driver now runs as
  its Connector, so there's nothing left to shadow or switch over. Setting
  `spindrift.connectors.<name>.shadow`, `.shadowEvery` or `.primary` fails
  evaluation, and so does passing `shadowDrivers` or `primaryDrivers` to
  `mkHarness`: delete them. `spindrift shadow-replay` is removed, and Pass
  logs no longer carry shadow records. [`MIGRATING.md`](MIGRATING.md) has
  the details.
- **⚠ Breaking: pi and opencode always run as their Connectors.** Their
  native Drivers are deleted, so `primary` or `shadow` on either one is
  refused along with everything above. One behaviour change to know about:
  a resumed opencode Pass no longer looks up its earlier session in
  `OPENCODE_DB` and starts from the cold-context flow instead.
- **yarn classic installs go through the registry proxy.** yarn v1 fetches
  the absolute URLs in `yarn.lock` as written, so it used to bypass the
  proxy. With the proxy on, the Box now points those URLs at the local
  Forwarder in the working tree while git keeps recording the real upstream
  URLs, so no commit or PR ever carries a `127.0.0.1` URL. Variables the
  repo's `.npmrc` references but the Box leaves unset get a harmless
  placeholder so yarn can start; the proxy supplies the real credential.
- **Connector sandboxes get their caps under bwrap.** A Connector sandbox
  was meant to run under a 128-process and 512 MiB cap but ran with neither.
  It now lands in a cgroup that enforces both, and `spindrift doctor`'s
  cgroup delegation check now asks for the memory and pids controllers those
  caps need, so a host that only delegates what your Box limits use will
  start failing it. Empty sandbox cgroups left behind by a crashed launcher
  are swept up.
- **Optional host pre-build for bwrap Boxes.** Set `BWRAP_HOST_PREBUILD`
  (`infra.nix.hostPrebuild`, off by default) to a flake attribute and a cold
  start builds it once on the host, so every Box of that store generation
  starts with those outputs already valid instead of each building them. It
  skips while any Box on the checkout is running, and a failure only warns.
- **A forge hiccup no longer fails a landing.** A transient error while
  polling CI status (a one-off GraphQL 502, say) is now retried with the
  same backoff the merge step uses, instead of ending the run as
  `ci-check-error`. A failed lookup of the CI run's link no longer fails the
  watch either.
- **Dispatch makes fewer tracker calls.** Blockers are now read from the
  issue bodies the listing already returned, instead of reading every
  candidate a second time; that was about half the tracker calls in a
  research pass here. A `MAX_JOBS`-capped pass also only resolves blockers
  for the candidates it actually walks.

---

## 0.36.2 — 2026-12-03

Boxes stop running out of processes, dropped CI jobs get re-run instead of
"fixed", cross-repo blockers really block, and pi and opencode take
short-lived and self-hosted model credentials.

No breaking changes.

- **The Box's process cap defaults to 2048.** The `PIDS_LIMIT`
  (`infra.limits.pids`) default moves from 512 to 2048. Under bwrap the
  per-Box `pids.max` counts threads as well as processes, and a busy Box
  running the in-Box gate peaks around 640, so gates failed on fork `EAGAIN`
  ("resource temporarily unavailable") in `launcher-go-seam-test`. 2048 is
  podman's own `--pids-limit` default, about three times the measured worst
  case, and still stops a runaway fork quickly. A Consumer who pinned
  `PIDS_LIMIT` keeps their value; nothing to do if you take the default.
- **The Box's own programs hold fewer threads.** The supervisor programs
  inside a Box now cap Go at two cores' worth of threads. On a 32-core host
  each one used to hold 27 to 30 threads, all counted against that same cap.
- **A CI job that never started gets re-run, not fixed.** When a red PR has
  a failing check that was cancelled before any runner picked it up,
  spindrift re-runs the failed jobs straight away and comments with the
  check names, instead of spending a fix pass on something code can't cure.
  A head gets up to three of these re-runs, outside the fix budget; if the
  check still never starts, the landing fails and names it. A green that
  follows one files no flake finding.
- **Dispatch picks the right issues.** Priority now orders the whole ready
  backlog before spindrift trims it to its 100-issue window, so on a long
  backlog old Low issues no longer go ahead of newer Normal and High ones.
  A `## Blocked by` entry naming another repo (`owner/repo#N`, or a link to
  one) used to be read as the local issue with that number. It now holds the
  dependent until that other issue is closed, and a blocker spindrift can't
  read holds it with an "unresolvable blocker" notice.
- **pi can use a short-lived Provider token.** Set `PI_MODELS_TOKEN` (or
  `PI_MODELS_TOKEN_CMD`) and point the Provider's `apiKey` at
  `!cat /credentials/pi-models-token`. The token stays out of the Box
  environment: the launcher writes it to a read-only file every Box mounts
  and re-runs the `_CMD` every 30 minutes (5 minutes after a failed try), so
  an hour-long token never goes stale mid-session. The agent itself can't
  read the file.
- **opencode takes self-hosted Providers.** The new secret
  `OPENCODE_PROVIDERS_CONTENT` (or its `_CMD` form) holds a JSON object of
  opencode Providers, merged under `provider` in the baked opencode config
  when the Box starts, so the conflict-resolve pass sees them too. A value
  that isn't a JSON object fails the run before opencode starts, without
  echoing it, and the agent's shell commands never see the variable, so an
  `apiKey` written into it stays private.
- **The old per-backend prompt variables are gone.** The 27 per-backend
  fragment variables that slot variables replaced in 0.29.0 are removed. An
  override prompt that still names one now fails the build with the
  removed-variable error; [`MIGRATING.md`](MIGRATING.md) lists the
  replacements. Long-retired `REGISTRY_PROXY_*` knobs are now simply ignored,
  and a routes file using a retired route key fails as an unknown key.

---

## 0.36.1 — 2026-12-01

Newer default models, and CI flakes now get recorded and root-caused
instead of retried away or papered over with a longer timeout.

No breaking changes.

- **Default models move to 5.5.** The coordinator and worker now default to
  `claude-sonnet-5-5` and the reviewer to `claude-opus-5-5`. Nothing to do
  if you're on defaults; [`MIGRATING.md`](MIGRATING.md) shows how to pin the
  previous models back.
- **CI flakes get filed.** When the single CI re-run on an unchanged PR
  turns a red check green, spindrift files an `agent-flake-finding` issue
  naming the check, the platform leg, the first failing test and a log
  excerpt. A repeat flake comments on the same issue, so it builds up a
  history. The PR lands exactly as before, and `spindrift doctor` offers to
  create the new label.
- **Timing fixes have to find the cause.** Agents get a safe single-copy way
  to reproduce a timing failure under load, and the review pass now blocks a
  fix that adds a retry, loosens a production limit, or raises a timeout
  without evidence in the commit message that the timeout was the right
  fix. Flake findings come with acceptance criteria a Box can actually meet.
  If you override `review-prompt.md` or `issue-prompt.md`,
  [`MIGRATING.md`](MIGRATING.md) lists the edits to carry over.
- **opencode can't edit credential files.** The baked opencode config now
  blocks edits and writes to the same credential paths it already blocked
  from reading.
- **Busy daemons stop tripping over dispatch records.** Several Daemon slots
  settling at once on a loaded host could make a dispatch-record write give
  up on a busy database. Writers now wait their turn on a lock.
- **Connectors compile once.** A long-running daemon keeps each Connector's
  compiled module for the life of the process instead of recompiling it on
  every load.

---

## 0.36.0 — 2026-12-01

Third-party Connectors become first-class: you register any Connector as
data, pick it by name as your tracker or forge, and core holds it to the
grant you accepted. Built-in Connectors now read the usual token variables.

**⚠ Breaking changes** this release: Connectors register only as data, the
`SPINDRIFT_*_CONNECTOR_*` credential variables are gone, Jira Server sites
must set `JIRA_DEPLOYMENT=server`, and Connector authors rebuild against
protocol 0.4.

- **⚠ Breaking: register a Connector as data.** A Consumer that imported a
  Connector's flake module (jira's `inputs.jira.flakeModules.default`, or a
  third-party Connector's) now keeps importing `spindrift.flakeModules.default`
  and adds `spindrift.connectorData = [ inputs.jira.connectorData ];`; github
  and forgejo stay registered for you. A Connector author exports a top-level
  `connectorData` output and returns `data` from `lib.connector`. See
  [`MIGRATING.md`](MIGRATING.md) for before and after.
- **⚠ Breaking: a Connector name registers once.** Importing a Connector
  twice no longer dedups: a second registration of a name fails evaluation
  naming both. An `mkForce` or `mkOverride` of `spindrift.connectorData` is
  refused, and so is any setting on `spindrift.connectors.<name>` other than
  `shadow`, `shadowEvery` and `primary`, `mkForce` included, so a module can no
  longer adjust or replace a Connector's row.
- **⚠ Breaking: Connector credentials use the usual token variables.**
  github reads `GH_TOKEN`, forgejo reads `FORGEJO_TOKEN` (or
  `FORGEJO_TOKEN_CMD`) for both its API calls and git, and jira reads
  `JIRA_TOKEN`, `JIRA_EMAIL` and `JIRA_TOKEN_CMD`. Move any value you kept in
  a `SPINDRIFT_<NAME>_CONNECTOR_*` variable; setting
  `SPINDRIFT_GITHUB_CONNECTOR_TOKEN` now fails outright. A third-party
  Connector's token is `<NAME>_TOKEN`, and its row can no longer pick a
  different credential.
- **⚠ Breaking: Jira Server sites set `JIRA_DEPLOYMENT=server`.** The API
  dialect no longer depends on whether `JIRA_EMAIL` is empty, and it
  defaults to Cloud. A Server or Data Center site that left `JIRA_EMAIL`
  blank to get the Server dialect must now set `JIRA_DEPLOYMENT=server` (or
  `issues.jira.deployment`). `JIRA_EMAIL` is the login on both: an email on
  Cloud, a username on Server.
- **⚠ Breaking: Connector authors rebuild against protocol 0.4.** Core
  refuses a forge or Driver Connector built for 0.3. A forge Connector drops
  `forge.remote`, must answer `forge.probe`, and declares its Git remote
  (`gitRemote` or `gitRemoteEnv`) on its row. A Driver row lists its session
  flag names in `argvShape.sessionFlags`, and a session-flag answer is now a
  flag and a value. A third-party backend row sets `axes` and `displayName`
  and ships the prompt fragments its axes need. [`MIGRATING.md`](MIGRATING.md)
  walks through each step.
- **⚠ Breaking: re-accept third-party Route baselines.** The baseline now
  records which axes a third-party Connector serves, so one accepted before
  this release reads those axes as a widening and evaluation fails. Re-run
  `spindrift connectors accept` to fix it.
- **Use a third-party tracker or forge.** `ISSUE_TRACKER`, `CODE_FORGE` and
  `issues.tracker` accept any registered Connector by name, and doctor, the
  daemon and every other host path follow that choice. Quickstart can read a
  Connector from its flake ref, show the grant it asks for, and write its
  setup once you say yes.
- **Tighter Connector grants.** A new GraphQL query or request header now
  counts as a widening, so a third-party Connector that asks for more than
  you accepted is refused until you accept again. On the wire, core sends
  only declared headers, hides undeclared response headers, refuses GraphQL
  bodies that match no declared query, and dials only public addresses,
  redirect hops included. The Connector sandbox runs from a pinned,
  read-only image and restarts on its next use if it dies.
- **A flaky CI run gets one retry.** When a fix pass finds nothing to change
  on a red PR, spindrift now re-runs the failed CI jobs once on github before
  giving up with `agent-failed`, so a flaked setup step no longer sinks the
  issue.
- **Two checkouts on one host no longer collide.** Box names now include a
  hash of the checkout, so two Consumers dispatching the same issue number
  on one machine can't stop or remove each other's Boxes.
- **Smaller fixes.** A forgejo served under a subpath (like
  `https://example.org/forgejo`) works, a URL with an explicit `:443` matches
  one without it, registry discovery finds NuGet configs below the repo root,
  and doctor and launcher hints name the exact flag or settings path to
  change.

---

## 0.35.0 — 2026-11-24

Cleanup and hardening after the Connector switch: the backend shadow is gone,
core's git credential is pinned to your repo, and Connector calls get tighter
limits.

**⚠ Breaking changes** this release: a backend Connector row no longer takes
`shadow`, `shadowEvery` or `primary`.

- **⚠ Breaking: backend shadow and primary settings removed.** github, jira
  and forgejo run only through their Connectors now, so there's nothing left
  to shadow. Delete `shadow`, `shadowEvery` and `primary` from
  `spindrift.connectors.<name>` (evaluation fails and names the row until
  you do), and regenerate any run-input document that still carries them.
  Driver rows are unaffected.
- **Git credential only goes to your repo.** Core's git token is now offered
  only for the exact Target repo URL, and git no longer follows a redirect
  with it. A renamed or transferred repo fails its git operations until you
  update `REPO_SLUG`; `spindrift doctor` now warns ahead of time when the
  forge's canonical repo name differs from it.
- **Tracker calls retry like forge calls.** A transient tracker error is
  retried instead of failing the operation, and a tracker rate limit makes
  the daemon hold and resume rather than treat it as a failure.
- **Tighter limits on Connector calls.** Core caps the error text a
  Connector hands back, checks the URLs and methods `http_request` accepts,
  and gives each call five minutes of `http_request` time in total. Signed
  redirect URLs stay out of error messages, and malformed forge and tracker
  answers (bad PR file lists, merge commits that aren't hex ids,
  inconsistent token grants) are refused.
- **No refiling when a filed issue's URL is unusable.** If the tracker files
  an issue but hands back a URL spindrift can't use, it's now recorded as
  filed rather than failed, so neither the run nor the next butler sweep
  files it again.
- **Merge guard holds Route baseline edits.** An agent PR that edits
  `spindrift-connector-routes.json`, which accepts a Connector's wider
  grant on your behalf, now waits for a human merge by default.
- **forgejo logs failed Connector calls.** It writes the same per-process
  `.log` as github and jira, and a Connector whose audit file can't open now
  refuses to load instead of running without an audit trail.

---

## 0.34.0 — 2026-11-23

One tracker, many repos: an instance can take just its slice of a shared
tracker, and you can scaffold your own Connector from a template.

**⚠ Breaking changes** this release: two tracker reads in the Connector SDK
changed shape (Go source only).

- **⚠ Breaking: SDK tracker reads changed shape.** `Reader.Statuses` now
  returns `[]tracker.Status`, which carries each status's category, instead
  of `[]string`, and `Reader.LabeledPage` takes a route argument after the
  label. This only affects Connectors written in Go against the SDK: update
  those calls and rebuild. The Connector wire format is unchanged, so
  already-built Connectors keep working.
- **One tracker scope, many repos.** Set `issues.route` (`ISSUE_ROUTE`) to
  give each instance its slice of a shared tracker, by label on any
  first-party tracker or by component on Jira. A routed instance only
  queues, counts and dedups the issues on its route, stamps the route on
  everything it files, and tells the Box which repo its change must stay
  in. A route needs `REPO_SLUG`, and naming an off-route issue to
  `spindrift dispatch` asks before it runs. See "Routed deployments" in
  the reference for the setup checklist.
- **A routed daemon checks itself at startup.** It runs each queue's
  routed query once and halts if the tracker rejects it. It logs how many
  issues match, so a `0` points at a wrong route value, and it warns when
  Jira's `complete` status sits in the Done category, since that releases
  dependents before the PR merges.
- **Scaffold your own Connector.** `nix run
  github:jordansmall/spindrift#new-connector -- <kind> <name>` generates a
  tracker, forge or Driver Connector from a template, and the conformance
  checks run for a Connector of any name. The reference has a new
  "Authoring a Connector" guide covering all three.
- **pi is a Connector.** The pi Driver's host half now ships as its own
  Connector, alongside claude, opencode, github, forgejo and jira.
- **Quickstart asks about the tracker and the forge separately.** It
  offers jira, wires in the matching Connector input and writes the
  Connector's credential. The generated `harness.env.example` lists
  Connector credentials too.
- **Dashboard follows your OS theme.** It switches between light and dark
  with the system setting, and the dark theme's greys now meet WCAG AA
  contrast.

---

## 0.33.0 — 2026-11-21

Connectors take over: github, forgejo, jira and claude now run only through
their Connectors, every Box hands its work to the launcher, and the Console is
gone.

**⚠ Breaking changes** this release: the built-in github, forgejo, jira and
claude code is deleted, read-write Box access and the Box token knobs are
removed, the Connector sandbox is always on, and `spindrift console` is gone.

- **⚠ Breaking: github runs only through its Connector.** Every run whose
  `CODE_FORGE` or `ISSUE_TRACKER` is `github` needs a write-capable
  `SPINDRIFT_GITHUB_CONNECTOR_TOKEN`, and `MERGE_METHOD` must be `rebase` or
  unset, since the Connector merges by rebase only. Drop `primary` from the
  github row (it now fails evaluation) and `shadow` (a shadow row now fails
  every call). GitHub Enterprise, a `GH_HOST` other than `github.com`, isn't
  served for now. The launcher no longer puts `gh` on PATH, so a host-side
  hook or `SECRET_CMD` that calls `gh` needs its own. `MIGRATING.md` covers
  the edge cases.
- **⚠ Breaking: forgejo, jira and claude run only through their
  Connectors.** forgejo needs `SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` beside
  `FORGEJO_TOKEN`, an https `FORGEJO_BASE_URL`, and `MERGE_METHOD` set to
  `rebase` or unset; drop `primary` and `shadow` from its row. A custom
  `forgejo/<name>.md` fragment override is now ignored without a warning, so
  fork the Connector's fragments instead. Jira needs the `connectors/jira`
  flake module, a bare https `JIRA_BASE_URL`, and
  `SPINDRIFT_JIRA_CONNECTOR_TOKEN` plus `SPINDRIFT_JIRA_CONNECTOR_EMAIL`;
  drop `primary`, and leave `JIRA_TOKEN` set since startup still checks it.
  claude can no longer be shadowed or set primary, a claude Connector that
  fails to load fails the run, and claude fix passes start from a cold
  context instead of resuming. The Connectors ship as claude 0.3.0, github
  0.3.0, forgejo 0.2.0, jira 0.2.0 and opencode 0.1.1.
- **⚠ Breaking: `read-write` Box access is removed.** Setting
  `BOX_FORGE_AND_ISSUE_ACCESS` (`forge.boxAccess`, `--box-access`) to
  `read-write` now fails the build, the launch, the daemon start and
  `spindrift doctor`, with a pointer to `MIGRATING.md`. Delete the setting or
  set it to `read-only`; an explicit `read-only` keeps working. The forge must
  support bundle relay, as it already had to under `read-only`.
- **⚠ Breaking: Box env vars and prompt variables removed.**
  `BOX_WRITE_ENABLED`, `BOX_HOST_SEEDED_MIRROR`, `BOX_GH_TOKEN_OPTIONAL` and
  `BOX_FORGE_AND_ISSUE_ACCESS` are no longer set in the Box, and the Box always
  clones the host-seeded mirror. The Box's outcome backstop no longer pushes,
  so it ignores `MAX_REBASE_ATTEMPTS`, `TRANSIENT_BACKOFF_SECS` and
  `HOLD_JITTER_SECS`; the launcher still reads all three for its own retries.
  A prompt override that references a removed `*_READ_WRITE_*` or `*_DIRECT_*`
  variable, `RESEARCH_VERDICT_STEP`, or a `BOX_ACCESS_READ_WRITE`-style gate
  fails to render; `MIGRATING.md` has the full list.
- **⚠ Breaking: the Box token knobs are rejected, and the Box has no forge
  CLI.** Setting `BOX_GH_TOKEN`, `BOX_FORGEJO_TOKEN` or `BOX_FORGE_CREDENTIAL`
  (`forge.boxForgeCredential`, `--box-forge-credential`) now fails the build,
  the launch and `spindrift doctor`, even when set to empty; delete them. The
  image no longer ships `gh` or `fj`, so a custom prompt or skill that runs
  either in the Box fails with command-not-found. Move that step to a
  host-mediated intent, or add the CLI through `infra.image.packages` (it
  gets no credential).
- **⚠ Breaking: the Connector sandbox is always on.** Every Connector the
  launcher hosts now runs in the locked-down sandbox (container or bwrap jail),
  on every runner, with no setting to turn it off. `CONNECTOR_SANDBOX` (flake
  option `infra.connector.sandbox`) is removed and a leftover setting fails the
  build, the launch and `spindrift doctor` as a removed knob; delete it. A
  sandbox that cannot start fails the run, with no fallback to the launcher's
  own process. `spindrift quickstart` cannot start one, so its token scope
  audit and finish-line check now say they are deferred to `spindrift doctor`.
  The read shadow summary and the github totals line no longer carry
  `in_process_loads`.
- **⚠ Breaking: the Console is removed.** `spindrift console` now fails with
  `unknown subcommand: console`. Triage with tracker labels, launch one issue
  with `spindrift dispatch N` (or `ISSUE_NUMBER`), keep a pool filled with
  the daemon, and watch it with the Dashboard (`nix run .#dashboard`).
- **Safer landing.** The launcher now rebases a PR only when its head is the
  agent's own branch, so it can't force-push some other branch. Closing
  keywords for other issues in a PR body (cross-repo and URL references
  included) are defused, so merging a PR closes only its own issue, and a PR
  no longer gets `Closes #N` when the tracker's issue numbers aren't the
  forge's. A conflict the launcher can't rebase away now leaves the PR ready
  for review instead of a draft marked complete. Daemon slots also free up
  as soon as their run settles, instead of sometimes sitting through the
  late-merge sweep.

---

## 0.32.0 — 2026-11-18

Boxes now default to read-only and carry no forge token, and the first
Connectors ship: plug-in modules that can stand in for the github, forgejo
and jira backends and the claude Driver.

**⚠ Breaking changes** this release: Boxes default to read-only with no forge
token inside, and the unreleased Connector protocol and SDK moved on.

- **⚠ Breaking: Boxes are read-only by default.** If you never set
  `BOX_FORGE_AND_ISSUE_ACCESS`, your Boxes now run `read-only`. The agent
  hands back its branch as a bundle, and the launcher pushes it, opens the
  draft PR, posts the comments and swaps the labels with its own token.
  Before you upgrade, make sure that token covers those writes and that the
  triage labels exist (plus `agent-review-finding` if you run a Filer);
  `spindrift doctor` checks both and offers to create the labels. To keep the
  old behaviour for now, set `forge.boxAccess = "read-write"` or pass
  `--box-access read-write`. It still works but warns as deprecated, and a
  later release removes it. `MIGRATING.md` walks through it.
- **⚠ Breaking: a read-only Box holds no forge token.** `GH_TOKEN`,
  `FORGEJO_TOKEN`, `BOX_GH_TOKEN` and `BOX_FORGEJO_TOKEN` no longer reach a
  read-only Box, even with `forge.boxForgeCredential = "forwarded"`. The Box
  clones a mirror the launcher fetched for it, and asks the launcher for the
  issue, linked issues and duplicate searches. You can drop `BOX_GH_TOKEN`
  and `BOX_FORGEJO_TOKEN` from `harness.env` (only `read-write` uses them
  now), and `doctor` no longer asks for a Box token. `BOX_FORGE_CREDENTIAL`
  is now a no-op that warns; unset it.
- **Fix passes see why CI failed.** When CI goes red, the fix pass now gets
  the tail of each failing Actions job's log on GitHub and Forgejo, with any
  earlier `FAIL`, `panic:` or `error:` lines kept, next to the check
  summaries. The agent works from that instead of reaching for a forge CLI,
  and its prompt says what to do when a failure won't reproduce locally.
- **Connectors, opt-in.** A backend or Driver can now be served by a
  Connector, a WebAssembly module core loads and runs. Set
  `spindrift.connectors.<name>.shadow = true` to sample calls through it and
  log where it disagrees with the built-in code, or `primary = true` to hand
  it over. Primary github serves every read and launcher-side write, forgejo
  its whole Code Forge, jira every tracker call; a primary github or forgejo
  row only merges by rebase. Each Connector can reach only the hosts its Route
  table allows, and `doctor` lists the tables and flags any widening. Turn on
  `CONNECTOR_SANDBOX` to run a run's Connectors in one locked-down container
  (or bwrap jail) instead of inside the launcher. The first Connector
  versions are claude 0.2.0, github 0.2.0, forgejo 0.1.1 and jira 0.1.1.
- **⚠ Breaking: Connector protocol and SDK changes.** This only matters if
  you built a Connector against unreleased `main`. Core now refuses one that
  declares protocol 0.0.x or 0.1.x, and `Strategy.NewDecoder` in
  `spindrift.dev/sdk/driver` takes the host's clock. Rebuild against this
  release's SDK, which now ships as its own Go module with a conformance
  suite you can run against your Connector.
- **NuGet through the Registry proxy.** Private NuGet feeds work like the
  other ecosystems: the proxy binds `nuget.config` and rewrites the feed's
  service index and registration documents to point back through it.
  nuget.org counts as a public default and needs no route.
- **Landing and claim fixes.** A green PR that can't be flipped out of draft
  now fails the landing with a comment naming the error, instead of settling
  `agent-complete` behind a PR nobody can merge; transient flip errors are
  retried first. A claim that Jira's workflow refuses, from the daemon or the
  Console, now leaves one comment saying why. On `CODE_FORGE=git`, a token in
  `CODE_FORGE_REMOTE_URL` no longer lands in git's argv or a clone's remote
  URL; if that URL names only a user and a credential helper holds the
  password, drop the user from the URL.

---

## 0.31.0 — 2026-11-08

Your flake is now the only place settings come from: the launcher stops
reading knobs and image names out of the environment. Plus correct usage
figures for resumed sessions.

**⚠ Breaking changes** this release: knob env vars stop the launcher, and
exported artifact names like `IMAGE` no longer take effect.

- **⚠ Breaking: knob env vars are now an error.** A non-secret knob such as
  `MERGE_MODE`, `MAX_JOBS` or `SPINDRIFT_PROMPT_DIR` set in the launcher's
  environment (exported, or assigned in `harness.env` or
  `harness.<driver>.env`) used to print a warning and still win. Now every
  command exits 6 before doing any work, with one line per knob naming the
  `--flag` and settings path to use instead. Move each value into your
  flake's settings or pass the flag; secrets and `DRIVER` are unaffected. A
  daemon started with a stray knob export halts its pool, so clear those
  first (`BOX_SIGNAL_CARRIER` on the daemon still works). If your workflows
  use the `gh-token-refresher` action, it now exports `GH_APP_TOKEN_FILE`
  instead of `GH_TOKEN_REFRESH_FILE`; pass it to the launcher with
  `--gh-token-refresh-file`. `MIGRATING.md` maps every knob.
- **⚠ Breaking: exporting `IMAGE` no longer swaps the image.** The same goes
  for `IMAGE_TAG`, `AGENT_FILES` and the other build artifact names: the
  launcher runs only what the flake built. To run a different image, change
  the flake's image and rebuild. `DRIVER` still falls back to the
  environment for a bare launcher run with no input document.
- **Usage numbers for resumed sessions add up.** A fix pass resumes the
  implement session, and its usage was counting that session's earlier
  cost, API time and model output a second time. Run usage comments and
  pass reports overstated it, sometimes showing tripled subagent output or
  a subagent row on fix passes that ran no subagents. Each pass now counts
  only what it added.
- **A flaky forge no longer fails a merged PR.** When a run reported a
  merge, one transient forge error while looking up its PR marked the issue
  `agent-failed` with a misleading "no PR" note. The lookup now retries,
  and if it still can't get an answer it logs the error and leaves the
  issue as it stands.
- **Typo'd fragment gates fail at build time.** If you supply your own
  prompt fragments, a row naming a gate spindrift doesn't know now stops
  evaluation with a message naming the gate and the fragment, instead of
  the gate quietly reading as off.

---

## 0.30.2 — 2026-11-07

Jira grows up: it can file issues, drive the work lifecycle by status alone,
and get checked by `doctor`. Plus a pi loop breaker and a round of landing
and registry fixes.

No breaking changes.

- **Jira files its own issues.** Findings from the Filer and from research
  now land as issues in your Jira project, of the type `JIRA_ISSUE_TYPE`
  names. Before, a read-write Box filed them into GitHub instead, and
  relayed ones were dropped. Comments and descriptions go up as Jira wiki
  markup so they render properly, and spindrift's bookkeeping markers ride
  in hidden properties instead of showing up as stray text.
- **Status-only Jira lifecycle.** Set `JIRA_LIFECYCLE=status` to make the
  mapped workflow status the whole work state, with no lifecycle labels;
  the default, `hybrid`, behaves as before. A mapping can now name a
  resolution to send on the move to Done, and a new `ambiguous` key maps
  the ambiguous-spec halt to a status. Only `failed` and `ambiguous` may
  share a status; any other duplicate is rejected at startup. When the
  workflow refuses a move, the issue gets a comment saying which move
  failed and what was on offer.
- **`doctor` checks your Jira config.** It confirms the project offers your
  issue type, warns about required create fields spindrift won't fill, and
  fails when the status mapping names a status your workflow doesn't have.
- **Fewer silent failures.** A butler daemon now refuses to start on a
  tracker that can't file issues, rather than running its chores and filing
  nothing. A finding the tracker can't file shows up as "(filing failed)"
  with a warning instead of vanishing. Jira Boxes also stop being told to
  read linked issues through GitHub. If you run Jira with an override
  prompt directory, add the three new issue-read fragments (see the
  migration guide) or those steps render empty.
- **pi breaks out of loops.** A pi agent that makes the same tool call three
  times in a row gets refused, and if it keeps going pi exits with an error
  instead of spinning for hundreds of turns. pi Pass logs also keep only
  the latest progress update for a running subagent, so they no longer
  balloon into gigabytes.
- **Cleaner merge hand-offs.** Under `MERGE_MODE=immediate`, a PR held by
  the merge guard or a merge-by-hand hold is checked for conflicts and
  rebased before it's handed to you, so you don't get a PR that no longer
  merges. The merge guard's comment now goes on the PR, where the reviewer
  will see it.
- **Registry and forge fixes.** yarn berry installs through the Forwarder
  now work. npm tokens in `.npmrc` with inline comments or quotes are read
  the way npm reads them, so they stop drawing 401s. `doctor` on Forgejo
  asks Forgejo whether the base branch is protected, so rules like `Main`
  or `{main,release/*}` are recognised.

---

## 0.30.1 — 2026-11-03

Mostly a fix-up release: the bwrap runner works end to end, Box prompts
stop misdescribing non-GitHub setups, and the registry groundwork for NuGet
is in place.

No breaking changes.

- **The bwrap runner actually runs.** Several launch blockers are gone: pasta
  networking, the missing `/bin` and the seccomp filter all work now, and
  the Box root goes read-only once it's set up. Each closure generation
  keeps its own GC roots and a versioned store snapshot, so a Box launched
  after a rebuild or a garbage collection finds what it needs.
- **Steadier settling and landing.** A review-loop run that reports ready
  from any pass but its land pass now fails instead of landing unreviewed,
  and recover leaves it alone. Sibling seams that land at the same moment
  on a local forge retry instead of ending merge-blocked. Forgejo no longer
  reads draft PRs as conflicts, and podman calls can't hang.
- **Tighter sandbox and credentials.** seccomp now blocks the newer mount
  syscalls, not just `mount(2)`. A go registry route can't slip a `direct`
  fallback past the proxy with a `,` or `|` in its path. `doctor` stops
  echoing the token in a credential-bearing remote URL, quickstart flags
  every classic token scope beyond `public_repo`, and the background-bash
  hook catches `nohup`, `setsid` and `coproc` glued to `&&` or a backtick.
- **Prompts that match your setup.** Read-only, local and Forgejo Boxes were
  told things that only hold on GitHub, like a Forgejo Box opening its own
  PR. Those steps now describe the forge and tracker you actually run.
  Workers also get the Skill tool and the test-first guidance that used to
  reach only the coordinator, since they're the ones writing the code.
- **Usage numbers add up.** claude session totals now include subagent
  output (on its own "(subagents)" row), and opencode credits usage to the
  model the pass actually ran.
- **pi on self-hosted models.** `PI_MODELS_CONTENT` and `PI_SETTINGS_CONTENT`
  let a pi Box talk to a self-hosted OpenAI-compatible server and give a
  slow prefill more time before pi gives up. pi Pass logs also drop the
  streaming deltas of finished messages, so they're much smaller.
- **Registry groundwork for NuGet.** Each package ecosystem is now its own
  module, and `registry discover` and `doctor` know about common registry
  hosts, starting with Artifactory. Discover fills in the auth scheme,
  allowed paths and credential hints, and doctor warns when a route departs
  from them. NuGet support builds on this but isn't in this release yet.

---

## 0.30.0 — 2026-10-23

A hardening and speed release: pi subagents stay inside the roster,
opencode's credential guard closes its gaps, and harness evaluation gets a
lot cheaper.

**⚠ Breaking changes** this release: pi rosters are checked against the
subagents each role may spawn.

- **⚠ Breaking: pi subagents can only spawn what the roster allows.** Under
  the pi Driver, a role's subagent tool now launches only the roles in its
  `spawns` list, and the roster is checked at eval time. A roster that keeps
  the default reviewer but leaves out the `review-axis` entry it spawns now
  fails eval: drop it from the reviewer's `spawns` or restore the entry. An
  entry that declares `spawns` also needs a non-blank description.
- **opencode's credential guard actually holds.** opencode only matched its
  deny rules against simple commands, so a glob, a redirect on a compound
  command or a `$(<file)` read of a dotenv file got past them, and a Target
  repo's own `opencode.json` could re-allow what the config denied. The
  guard plugin now runs the same `credential-deny.sh` hook Claude Code uses
  on every bash and read call, before opencode's permission check, so no
  repo rule can widen it. opencode's own `auth.json` is on the deny list
  too, and a misconfigured guard now refuses every call instead of quietly
  switching itself off.
- **opencode respects your bash timeout.** A model could pass its own longer
  timeout and override `bashTimeoutMs`. The guard now clamps it to the
  configured value, the same ceiling Claude Code enforces.
- **Cheaper harness evaluation.** Harness instances on the shared nixpkgs
  now share one core instead of each re-walking the launcher source, and
  the prompt corpus is scanned once rather than per check. A second
  harness instance costs about a fifth of the eval work it used to.
- **pi model ids line up in stats.** pi used to report its model with the
  thinking level tacked on, so it never matched the configured model and
  one model could show up under two ids. The id is now bare, and each Pass
  records the efforts it ran at separately. Existing Records are re-read
  once on upgrade, so `spindrift stats` stops mixing old and new ids. A
  `:<level>` suffix on a dispatch-time `--review-model` now sets the review
  pass's effort too, unless `REVIEW_EFFORT` is set.
- **`spindrift stats` can't be spoofed by odd labels.** A role or agent
  label made of control characters, or one with a trailing space, used to
  print as a blank or look-alike row. Those labels now print quoted, so two
  different keys never look the same.
- **Friendlier quickstart credential prompts.** The token step names the
  credential it wants (with its env var in parentheses) and shows the
  rule's setup hint again, instead of just a raw env var name.

---

## 0.29.0 — 2026-10-20

spindrift grows up: the driverkit pattern spreads to backends, runners,
ecosystems, Chores and Dispatch kinds, so extending spindrift means adding
a row and a package instead of editing core.

**⚠ Breaking changes** this release: a custom prompt directory that
overrides per-backend fragments needs its files renamed, and an opencode
roster that drops `review-axis` must also drop it from the reviewer's
spawns.

Every kit has the same shape driverkit gave the Drivers in 0.27.0. A Nix
row says what the thing is, a Go Strategy says how it behaves, and a shared
test kit checks that every implementation keeps the same promises. Knobs
now live on their row too: they're folded into the env schema, a duplicate
name fails eval, and each package gets a generated typed reader. None of
this changes what a default setup does. It changes how much work it takes
to add the next one.

- **backendkit, for Code Forges and Issue Trackers.** Adding a backend used
  to touch about twenty files, because the daemon, quickstart and the Box
  each re-derived backend facts by switching on its name, and an unlisted
  forge would quietly clone from github.com. Now github, forgejo, jira,
  local and git are each a row in `lib/backends/` plus a package exporting
  a Strategy that owns its credential, remote identity, construction and
  wording. Quickstart detects a backend from the hosts its row lists, every
  Box token goes through one read-only check, and each backend has its own
  `go test` check. Prompt steps that differ by backend are now one slot
  filled from the backend's fragment folder.
- **⚠ Breaking: prompt fragments moved.** If your prompt directory
  overrides a per-backend fragment, rename it into the new layout
  (`fragments/<backend>/<step>.md`, or one shared root file). The old
  `*_<BACKEND>_STEP` variables still render but warn. Default prompts are
  unaffected. `MIGRATING.md` has the full rename table.
- **runnertest, for podman, docker, rancher and bwrap.** The two runner
  families had no shared test and had picked up 15 features implemented by
  hand twice, while a new family would have silently inherited OCI
  behaviour wherever bwrap wasn't named. Families are now rows in
  `lib/runners/` with a Runner Strategy, and `runnertest` holds lifecycle
  and rendering contracts both families pass. You'll notice it in a few
  places: a `NETWORK_MODE` the family can't render fails up front, launch
  and doctor check the family's own prerequisites (pasta, the overlay
  mount, the podman machine), bwrap refuses to start a Box that's already
  running, and a Box killed by a signal exits 128+N under either family.
- **ecosystemtest, for package-manager credentials.** Each ecosystem row
  (cargo, the npm family, go, gradle) now declares which credential stores
  it reads, so cargo no longer gets special-cased by name. `ecosystemtest`
  replays every stage, from lockfile scan to binding and proxy rewrites,
  against per-ecosystem goldens and a synthetic row, so a new ecosystem
  gets checked the same way. The reference docs now render ecosystem facts
  straight from the rows. Writing the corpus turned up real bugs: an
  `.npmrc` that listed a scoped registry before the default one bound
  npm, pnpm and yarn to the wrong host (or none), and cargo's bind-time
  registry tables weren't decoded.
- **digestkit, for history-scanning Chores.** In the butler, "scoped by
  Dispatch Records" really meant "is the tuning Chore", with tuning's code
  called by name in every branch. A Chore's scope source is now a seam
  with a tree adapter and a records adapter, and a records Chore plugs in a
  Digest Strategy, so the next history-scanning Chore is a row and a
  Digest. Tuning's `BUTLER_TUNING_*` knobs and its merge-by-hand hold now
  sit on its catalog row (`mergeByHand`), snapshots and the not-planned
  cooldown are kept per Chore, and a records finding that cites no record
  gets dropped.
- **Dispatch kinds are Nix rows.** work, research, butler and recover are
  declared once in `lib/dispatch-kinds/`, and `nix run .#regen` renders the
  launcher's kind descriptor from them, including labels, statuses and
  baked prompt files. The guards are generated from the full list, which
  closes a gap where recover slipped past them.
- **⚠ Breaking: opencode roster `spawns`.** Roster entries take an
  optional `spawns` list, and under opencode it scopes the task permission,
  so an agent can only start the subagents it names. A roster that keeps
  the default reviewer but leaves out the `review-axis` entry now fails
  eval. Drop `review-axis` from the reviewer's spawns or restore the
  entry. opencode formatters and LSP servers are also pinned off inside the
  Box.
- **Smaller fixes.** pi records nested subagent usage under the right
  role, and a role model's own level suffix wins over the role effort.
  Jira's HTTP client has a timeout, so a stalled request can't hang a run.
  The daemon won't build a github or forgejo tracker without
  `REPO_SLUG` (it used to start a probe that could never count anything),
  and doctor reports the missing slug once instead of twice. Registry route paths reject control characters
  and Unicode spaces.

---

## 0.28.0 — 2026-10-18

pi joins claude and opencode as a third Driver, and it's the first one
built on driverkit from day one.

No breaking changes.

- **pi is a new Driver.** Declare `agents.drivers.pi` and you get `.#pi`,
  `.#pi-daemon` and a `spindrift-pi` image running the nixpkgs
  `pi-coding-agent` build, beside any claude or opencode Drivers in the
  same flake. No overlay or extra flake input needed. Models are named
  with their Provider (`github-copilot/claude-opus-4.5`), and since the
  default roster uses bare claude ids, a pi entry names its coordinator,
  scout and reviewer models itself. See "The pi Driver" in
  `docs/reference.md` and `MIGRATING.md`.
- **driverkit passed its first real test.** 0.27.0 said a third Driver
  would mostly be one decoder. pi was that test: its Pass logs feed the
  same shared readers for outcomes, usage, the Transcript, the heartbeat
  and Dispatch Records. Along the way every Driver became a single
  declared value with its own test corpus and Nix check, so changing one
  Driver no longer rebuilds the others' tests. Credential rules moved onto
  the Driver rows too, and doctor, quickstart, the Bash scrub list and the
  bwrap argv filter all read them from there.
- **pi gets the same guards and roster.** pi has no hook config and no
  built-in subagents, so spindrift brings both. A baked bridge extension
  runs the shared credential deny, env scrub, background-Bash block and
  output tee on every call, and fails closed. The roster renders as agent
  files for pi's official subagent extension, each role with its own model
  and effort. Fix passes resume the issue's own pi session. pi always runs
  with `--no-approve`, so a Target repo's `.pi/` never loads, and PRs
  touching `.pi/**` are merge-guarded by default.
- **pi credentials.** API keys for eight Providers are checked before a
  dispatch (only for Providers a model tier actually names), passed in
  through the environment, kept off the bwrap argv and scrubbed from Bash.
  GitHub Copilot takes `PI_AUTH_CONTENT` instead, written into pi's
  `auth.json`, which the agent can't read. OAuth for other Providers isn't
  supported yet; the reference lists this and pi's other known limits.
- **Usage per agent.** `spindrift stats --by agent` groups usage by
  subagent, and Dispatch Records store the split. Under pi each child's
  usage lands on its own role. Stats text output also strips control
  characters from labels that came from a Box, so a crafted role name
  can't forge table rows or drive your terminal.
- **Smaller fixes.** Doctor checks credentials against every model tier,
  not just `MODEL`, so a Copilot reviewer model with no auth content fails
  doctor instead of the dispatch. A pre-dispatch error that can never
  succeed (a path too long, a symlink loop) fails right away instead of
  burning the whole retry schedule while holding the issue claim. opencode
  session resume honours `OPENCODE_DB`.

---

## 0.27.0 — 2026-10-17

A shared toolkit for Drivers, and the opencode Driver catching up with
claude on it: the same Box guards, session resume, a readable Transcript,
a working Filer, and Dispatch Records.

**⚠ Breaking changes** this release: opencode configs are checked harder
at eval (Provider-namespaced models, roster tools opencode can map).

- **driverkit makes new Drivers much cheaper to add.** A Driver used to
  hand-write its own readers for outcome classification, usage, result
  text, the Transcript and the heartbeat. Now it supplies one decoder
  that turns each line of its CLI's Pass log into a small set of shared
  events, and driverkit's readers do the rest. Both claude and opencode
  run on it today, so a third Driver mostly means writing that decoder
  plus a few per-Driver knobs, with both as worked examples. See
  "Host-side event layer" in `docs/reference.md`.
- **Claude guard hooks actually run now.** The Box's safety hooks (the
  credential scrub and the background-Bash block) shipped with shebangs
  the image couldn't resolve, so they silently let every call through.
  They're now baked with real paths, and a hook that can't run or hangs
  blocks the tool call instead of waving it on.
- **opencode Boxes get the same guards.** A baked plugin runs the shared
  credential scrub and background-Bash check on every opencode Bash call,
  and opencode's own permission rules deny reads of credential files and
  its auth store. Each subagent only gets the tools its roster entry
  lists, so the default reviewer, scout and Filer can't edit files.
- **opencode resumes and reports like claude.** A fix pass picks up the
  issue's own opencode session instead of starting cold, with a per-issue
  session cache. The console Transcript shows tool calls and results,
  long Bash output is cut to a tail with the full log on disk, and the
  Bash timeout is configurable. Usage lands on the right role, so
  `spindrift stats` and Dispatch Records cover opencode runs too. Fewer
  false failures, too: a run that recovered from an error or lacks an
  outcome line no longer fails on that alone, and a rate limit is held
  until its actual reset time.
- **opencode Filer and reviewer.** The Filer now turns on whenever the
  roster provisions it, as it does under claude. The review pass runs at
  the roster reviewer's effort (`high` by default), so a Consumer whose
  coordinator runs lower will see review cost go up unless it pins
  `reviewEffort`. On a read-only opencode deployment with a Filer,
  `spindrift doctor` now wants the `agent-review-finding` label.
- **⚠ Breaking: opencode config checks.** Under `DRIVER=opencode`, eval
  now fails on a bare model id like `claude-sonnet-5-5`; name it with its
  Provider (`anthropic/claude-sonnet-5-5`). A roster entry listing a tool
  opencode can't map (such as `NotebookEdit`) also fails eval. Drop the
  name, or omit `tools` for the full set. See `MIGRATING.md`.
- **Smaller fixes.** The Box now gets your host git identity, and
  `SECRET_CMD` templates the credential for whichever Driver is active.
  A push rejected for lacking workflow scope fails fast instead of
  retrying, in dispatch and in recover. `doctor --research` checks your
  configured `RESEARCH_VERDICTS` labels instead of the defaults, and skips
  label checks on trackers with no labels. The console handles multibyte
  Backspace in filters and keeps the cursor on screen, and the daemon
  carries its probe and breaker state across an in-place restart
  correctly.

## 0.26.0 — 2026-10-13

Mostly bug fixes, plus a pass over the agent prompts so they only tell a
Box what's actually true for its setup.

**⚠ Breaking changes** this release: skill names with unsafe characters
now fail evaluation.

- **Prompts without the mixed signals.** A lot of prompt text assumed one
  setup and confused agents running another. A local read-write Box is no
  longer told to push, `MERGE_MODE=manual` no longer promises a merge, and
  a Box with the Filer off no longer sees "FILE ISSUES" steps. The IF
  BLOCKED steps now match the forge (no PR step where there are no PRs, a
  working `fj pr create` on Forgejo). On Jira, research verdicts and
  blocked notes go through the host instead of a `gh` command that can't
  work there, and a research run whose verdict never arrives fails instead
  of passing silently.
- **A failed draft PR create no longer strands the issue.** The host now
  retries the create, adopts a PR the forge made anyway, and if it still
  fails, parks the issue on `agent-failed` instead of leaving it stuck in
  progress. The end-of-dispatch banner names any run that didn't deliver,
  and research and butler runs get wording that fits them.
- **Safer landings.** Reconcile only trusts a branch landing for the
  issue's own branch and ignores closed PRs behind it. The agent's
  pre-push fetch no longer defeats the force-push lease, and the backstop
  push refuses to overwrite a branch tip it doesn't recognize.
- **Daemon fixes.** An in-place restart keeps a slot's "waiting on CI"
  state, and rolls back if the new build's config refuses the handoff.
  The self-update prebuild and its git fetches now have time limits, so a
  hung `nix` or `git` can't stall the daemon. Parked slots wake up when a
  claim makes their kind due for another look.
- **⚠ Breaking: skill names are checked.** A `skills` entry whose name has
  a character outside `A-Z a-z 0-9 . _ -` (for example `foo+bar`) now
  fails evaluation. Rename it to upgrade. Other config mistakes are caught
  at eval too: duplicate, nested, or shadowing inline prompt files, and
  non-string `JIRA_STATUS_MAPPING` values. An empty `MERGE_GUARD_PATHS`
  now turns the merge guard off.
- **Registry proxy handles big npm packages.** Package metadata is
  rewritten as a stream instead of in memory, and cargo download URLs with
  markers keep their original bytes.
- **Launcher fixes.** Dispatching an unlabeled issue without a terminal
  now stops and asks for `--yes` instead of reading stdin, so a script
  piping `yes |` into `spindrift dispatch` should pass `--yes` instead.
  The `SECRET_CMD` template now works with only an OAuth token in the
  vault: it tries `CLAUDE_CODE_OAUTH_TOKEN` first and falls back to
  `ANTHROPIC_API_KEY`, and skips both under a non-Claude Driver.

## 0.25.0 — 2026-10-12

The Daemon can update itself without dropping its work, and one flake can
now build several Drivers side by side.

**⚠ Breaking changes** this release: an ambient `DRIVER` no longer overrides
the Driver baked into the build.

- **Daemon self-update without the cold rebuild.** When a merge changes the
  daemon itself, it now prebuilds the new version in the background and
  smoke-tests it with the new `--check-only` flag while slots keep working
  on the current build. Only a build that passes halts the pool, so the
  next start is fast. A build that fails is reported as `blocked` and isn't
  retried until the branch moves again, so a broken merge can't loop.
- **New: `--restart-in-place`.** Opt in and the daemon doesn't drain on a
  self-update at all. It waits for a quiet moment, then swaps itself for
  the new build in the same process, keeping its slots and every running
  child. If the new build refuses to start (bad config, failed preflight),
  it rolls back to the previous build and keeps going. Both builds are
  pinned with GC roots in the checkout's git dir so the rollback target
  can't be collected out from under it. Linux only; the default is still
  drain-and-exit.
- **Dashboard shows what the Daemon is doing.** Slots now show a "building
  image" pill and a "waiting on CI" pill that links to the Actions run.
  The header shows the self-update phase and how long it's been there,
  warns with a banner when the update is blocked, and the timeline records
  in-place restarts.
- **New Driver config: `agents.drivers`.** Declare each Driver under
  `agents.drivers.<name>`, holding only the settings that depend on it
  (models, effort, roster, `bashTimeoutMs`), and pick the one behind
  `nix run .` and `.#daemon` with `agents.defaultDriver`. Every Driver gets
  its own `.#<driver>` and `.#<driver>-daemon` apps and its own image, so
  `nix run .#opencode` and `nix run .` can live in the same flake. Driver
  knobs like `MODEL` go in `harness.<driver>.env`, layered over the shared
  `harness.env`. The old `agents.driver` plus top-level `agents.models.*`
  form still builds and warns once per setting; `MIGRATING.md` maps each
  old option to its new home. It'll be removed in a later minor release.
- **⚠ Breaking: the baked Driver wins.** A `DRIVER` set in your shell or
  `harness.env` no longer switches Drivers at runtime. The launcher and
  daemon warn, naming both values, and use the one baked into the build.
  To run another Driver, declare it in `agents.drivers` and use its app.
- **Tuning Chore.** A new butler Chore reads a digest of your Dispatch
  Records (cost, outliers, review evidence, prior findings) and files
  suggestions to tune prompts and config, labeled `agent-tuning-finding`.
  Any PR that closes one of those is always held for a human to merge.
  `spindrift stats` also gains 14-day churn and reverted share for merged
  work, a `--by driver` grouping, and comma-combined `--by` dimensions.
- **Smoother landings.** Conflict resolution now runs under the repo's
  devShell and checks the rebase before finishing. A PR whose CI goes red
  after landing force-pushed it (a rebase retry or a conflict resolve) now
  gets a fix pass from its remaining budget instead of failing outright.

## 0.24.0 — 2026-10-09

Dispatch Records and `spindrift stats`: spindrift now keeps a durable
SQLite record of every Dispatch and can tell you what your runs cost.

No breaking changes.

- **New: `spindrift stats`.** Ask what past Dispatches cost without
  touching the tracker, the forge or a container. You get a summary
  (Records, passes, notional USD, which issues landed and USD per landed
  issue) plus a per-role table of passes, cost, average minutes, API calls
  and the reviewer's block rate. Filter with `--since`, `--kind` and
  `--include-inferred=false`, merge several checkouts with repeated
  `--root`, and pass `--json` for scripting. USD is list-price equivalent,
  not what a subscription actually bills.
- **Slice stats by what changed.** `--by` groups the numbers by spindrift
  `revision`, `model`, a role's prompt template (`prompt:<role>`) or any
  non-secret knob (`knob:<NAME>`). That makes it easy to compare cost and
  block rate before and after a model swap, a prompt edit or a config
  tweak.
- **New: a SQLite Dispatch Records store.** Each Dispatch becomes a Record
  in `.spindrift/dispatch-records.db`, which stays out of version control
  with the rest of `.spindrift/`. The host stamps every Pass log with the
  Record ID, revision, models and effective knob values (never secrets),
  the Box reports its prompt template hashes, and settle appends the final
  outcome. The store is updated as each Dispatch settles, under the daemon
  and a manual `spindrift dispatch` alike. Older logs with no stamp are
  still read and counted as inferred Records.
- **Records outlive your logs.** Once ingested, a Record survives deleting
  the Pass logs it came from, so run `spindrift stats` before pruning
  `.spindrift/logs`. After upgrading to a binary with a parser fix,
  `spindrift stats --reingest` re-reads whatever logs are still on disk.
  A PR that merges after its Dispatch settled (auto or manual merge mode)
  is picked up by `spindrift reconcile` and counted as landed.
- **Butler findings stick to a known class list.** Each built-in Chore now
  has a fixed list of finding classes, and the Box has to pick a class
  from it rather than making up a near-synonym that could never be
  promoted. When settle skips promoting a finding, the log now says why.
- **Security fixes.** The registry proxy no longer forwards its per-run
  secret to the upstream registry. A read-only Box's `gh api` guard now
  also catches `-XPOST` shorthand and the implicit POST `gh` makes when
  you pass `-f`/`--input`.
- **Steadier runs.** Under bwrap, the Box now starts inside its own cgroup,
  so `PIDS_LIMIT` and `MEMORY_LIMIT` reliably apply. A ready issue whose
  claim fails no longer blocks every issue queued behind it. Aborting the
  daemon no longer re-queues a run that had already settled as failed or
  ambiguous. Forgejo checks the repo's configured merge style, and
  `quickstart` keeps an existing ignore file and `.envrc` instead of
  overwriting them.

## 0.23.3 — 2026-10-07

A read-only web Dashboard for the daemon, so you can watch slots, history
and live agent logs from a browser.

No breaking changes.

- **New: a Dashboard for the daemon.** Run `nix run .#dashboard` from the
  daemon's checkout and open `http://127.0.0.1:8099`. It shows the pool
  header and one card per slot (phase, kind, issue, how long it's been in
  that phase, the Pass it's on and the model it's using), plus a history
  timeline. It's a separate process that only reads what the daemon
  publishes, so it stays up while the daemon restarts and never changes
  anything.
- **Drill into any Dispatch.** Each Dispatch has its own page with links to
  its issue and PR, a live tail of its child output, and one tab per Pass
  log that appears as each Pass starts. A tab waits for a log that doesn't
  exist yet, only streams while it's on screen, and notices when a later
  run reuses the same log name.
- **Everything updates live.** Status, history, header facts and logs all
  stream into the page with no reload, and the daemon stopping or coming
  back shows up without restarting the Dashboard. Times show in your own
  time zone.
- **No login, so mind where you bind it.** The Dashboard has no
  authentication. It listens on loopback by default; `--listen
  0.0.0.0:8099` opens it to your LAN. It refuses requests with an
  unexpected `Host` header (blocking DNS rebinding), so to reach it by a
  LAN hostname, name that host in `--listen` or pass `--allow-host`.
- **The daemon publishes more about each run.** It now writes an Events
  file alongside its status file, records each child's output to a Child
  log, and reports the repo, PR, Pass log and active model (for both
  Claude and opencode Boxes). Both files carry a format version; a
  Dashboard older than the daemon shows the raw status and tells you to
  restart it.

## 0.23.2 — 2026-10-07

A read-only Box's finished work no longer gets stranded when the host
fails to push it: spindrift retries, then recovers it on its own.

No breaking changes.

- **Stranded landings recover themselves.** When the host can't relay a
  read-only Box's branch, the issue parks on `agent-failed` with the
  bundle kept in the outbox. Running `spindrift recover` with no issue
  number now finds one such issue and lands it. It only picks issues whose
  run reported ready, that have no open PR, and that no other runner holds.
  The daemon runs this as a new `recover` kind, switched on automatically
  for read-only Boxes on GitHub or Forgejo, and `doctor` tells you whether
  it's on. The local forge stays manual (`spindrift recover <n>`).
- **Recover knows when to stop.** Each issue gets `MAX_RECOVER_ATTEMPTS`
  tries (default 3) with a growing wait between them, then one comment
  saying why landing failed. A hand-run `spindrift recover <n>` ignores
  the limit.
- **Relays retry before giving up.** Every bundle relay now retries
  transient errors, treats an ordinary push rejection as final instead of
  retrying it, and parks the issue as failed once retries run out rather
  than leaving it hanging. Failure messages say whether the relay or the
  PR create broke. A successful landing clears a leftover `agent-failed`
  label and deletes the issue's bundle from the outbox.
- **GitHub pushes and rebases go over HTTPS.** The relay and rebase use
  the `gh` credential over HTTPS and ignore git `insteadOf` rules that
  would quietly switch them to SSH. Rebase errors include git's own
  output.
- **Smaller fixes.** On Forgejo, a merge refused because the PR is
  already merged now counts as a success, and the REST client only
  retries server errors for requests that are safe to repeat. Local
  tracker labels containing quotes round-trip correctly, and a
  path-overlap check no longer eats memory on awkward glob patterns.

## 0.23.1 — 2026-10-06

The daemon now schedules from real tracker demand: it checks how many
issues are ready before starting a Box, instead of starting one to find out.

No breaking changes.

- **The daemon looks before it starts.** Each kind's tracker (GitHub,
  Forgejo, Jira, or the local queue) is asked how many issues are ready,
  using cheap count queries, and the daemon only starts slots for work
  that's actually there. A per-kind start budget stops it from starting
  more Boxes than there are issues. Parked slots wake as soon as demand
  rises or a kind opens up, rather than sitting out a long backoff, and
  `status` now shows demand per kind.
- **Rate limits pause, they don't break.** When a tracker reports a rate
  limit, the daemon pauses just the kinds that use it until the reset time
  instead of tripping its failure breaker.
- **The butler waits until it's due.** A Chore that isn't due reports when
  it next will be, the daemon parks the butler until then, and `status`
  shows the time. Chores also skip the discovery handoff that issue-backed
  kinds use, so they don't hold up other slots.
- **Daemon settings resolve the way a Box sees them.** Knobs the daemon
  reads now fall back to the documented defaults, and values from the
  input document are resolved exactly as a child run would resolve them.
  An empty value in the document (like `"REPO_SLUG": ""`) no longer
  silently disables demand checks; the daemon warns when a kind has
  nowhere to count demand from.
- **Rebases and merges are more reliable.** A GitHub rebase only reports
  a conflict when there really is one, and no longer fails for lack of a
  commit identity. Every kind of merge conflict is recognized, and a merge
  can't hang on a subprocess that holds its output open.
- **Tracker fixes.** On a GitHub repo with more than 100 labels, `doctor`
  no longer reports existing labels as missing and filed issues keep their
  labels. Jira Cloud search pages correctly through large result sets,
  Forgejo stops re-asking about a label that doesn't exist (cached for 10
  minutes), and an issue with many linked issues stays within the prompt's
  size budget.

## 0.23.0 — 2026-10-05

Tighter handling of issue comments, Forgejo runs that don't need a GitHub
token, and a daemon that checks its labels before it starts.

**⚠ Breaking changes** this release: `agents.bashTimeoutMs` now takes an
integer, not a string.

- **⚠ Breaking: `agents.bashTimeoutMs` is an integer.** A Consumer flake
  that quotes the value (`"1800000"`) now fails evaluation; drop the
  quotes. The `DRIVER_BASH_TIMEOUT_MS` env var and its flag still take a
  string as before. `MIGRATING.md` has the details.
- **Less untrusted text reaches the agent.** Comments GitHub has hidden
  (minimized) no longer land in the agent's prompt. Jira comments are no
  longer pasted into the issue body as an unattributed copy, so
  `JIRA_INCLUDE_COMMENTS` is now a deprecated no-op (comments still reach
  the agent, attributed, through the normal path). The local tracker's
  dependency and touched-files parsing ignores comments, so a comment
  can't invent a blocker. The Box also installs its read-only guards
  before branch recovery runs, not after.
- **Forgejo and local forges without `GH_TOKEN`.** A pure-Forgejo setup,
  or `CODE_FORGE=local` paired with a Forgejo or Jira tracker, no longer
  asks for a GitHub token anywhere (validate, the secret template, or the
  Box). Forgejo also strips stacked `[WIP]` markers from a PR title and
  won't mark a PR ready when nothing would be left of the title.
- **The daemon checks labels up front.** When the daemon runs the butler
  (or you explicitly select research), `spindrift doctor` now requires
  that kind's labels and halts startup naming any that are missing,
  instead of burning a Box per sweep on findings that can't be filed.
  Settle also creates provenance labels on demand, and a butler sweep
  whose findings all fail to file now counts as failed, so the findings
  come back next run instead of being skipped past.
- **Mistakes in prompt overrides fail loudly.** A custom prompt that still
  references a removed fragment variable (such as
  `${REVIEW_LOOP_INLINE_STEP}`) is now rejected when the prompt is
  assembled, or at Nix evaluation for a baked `mkHarness` prompt, instead
  of rendering a blank.
- **Clearer daemon and settle reporting.** The launcher now names issues
  it skipped because the other label family (work vs. research) holds
  them, once per run. Settle warnings are kept in the per-issue record,
  and the daemon's jam alarm can fire even while another slot is backing
  off.

## 0.22.0 — 2026-10-05

The orchestrator is now the only way a Box runs, the Signal socket is the
default carrier, and the Box's main loop moved from bash into a Go program.

**⚠ Breaking changes** this release: the orchestrator on/off switch is
gone, `BOX_SIGNAL_CARRIER` now defaults to `socket`, and the inline
review-loop prompt fragment was removed.

- **⚠ Breaking: the orchestrator is always on.** `ORCHESTRATOR_ENABLED`,
  `--orchestrator` and `dispatch.orchestrator.enable` no longer exist,
  along with the direct path they used to select. Setting any of them
  now fails loudly (at dispatch, in doctor, or at Nix evaluation) instead
  of being quietly ignored, so drop the setting. A custom `reviewPrompt`
  needs the `VERDICT:` marker or the build fails.
- **⚠ Breaking: the Signal socket is the default carrier.** Comments, PR
  intent and issue intent now cross into the launcher over its socket
  unless you set `BOX_SIGNAL_CARRIER=log`. If you run with
  `NETWORK_MODE=none` and never set the knob, the launcher now stops at
  startup and tells you to set it to `log`. On
  `NETWORK_MODE=no-host-loopback`, where your runtime can only reach the
  socket over TCP, each dispatch fails as it starts with a transport-probe
  error that doesn't name the knob; setting `BOX_SIGNAL_CARRIER=log` fixes
  that too. The log carrier is still selectable through the 0.22 releases.
- **⚠ Breaking: one prompt fragment is gone.**
  `fragments/review-loop-inline.md` and its `REVIEW_LOOP_INLINE_STEP` var
  were deleted with the direct path. Overrides that reference the other
  review-loop, land-pass and commit-rework fragments keep working.
- **The Box runs on a Go `box` program.** Clone, configure, toolchain
  choice, the Driver's home, registry proxy, read-only guards, prompt
  assembly, branch recovery, conflict resolve and the first Driver pass
  all moved out of the bash entrypoint, which is now a thin shim. You
  shouldn't see a difference, except that under podman `box` now reaps
  orphaned processes, so zombies no longer pile up until a long build
  dies from hitting the pids limit.
- **Runs finish without a pointless extra round.** A Box no longer ends
  after the implement pass because an outcome line showed up inside tool
  output, no longer loses the land pass's result to the follow-up review
  and re-runs the whole check gate, and isn't nudged to re-run checks when
  nothing changed. Review citations like `run.go:12-15` now match edits
  inside that range instead of triggering another review.
- **Faster checks in the Box.** The Box builds two Nix derivations at
  once, and agents iterate on the narrowest check before running the full
  gate once per pass. A new `agents.bashTimeoutMs` knob
  (`DRIVER_BASH_TIMEOUT_MS`) raises the claude Driver's 10-minute Bash cap
  for long gates.
- **Forgejo and daemon fixes.** The Forgejo backend now reads every page
  of statuses, changed files and issue dependencies (so a blocker past
  the first page holds an issue back), treats `[WIP]` titles as drafts,
  and stops refiling findings when labelling fails. The daemon no longer
  starts a child on a host it just declared unusable, or a redundant
  research Box on an empty queue. Heartbeat and Console text from agents
  is stripped of terminal escapes and bidi controls, and a stray number
  in an opencode error no longer gets a deterministic failure retried as a
  rate limit.

## 0.21.3 — 2026-10-03

Fixes for the Console, the daemon's research floor, and the Filer, plus
tighter credential and probe-cache handling.

No breaking changes.

- **The Console holds up better.** A work row and a research row for the
  same issue number no longer get mixed up, so a research drain can't
  claim a work row and Terminate stops the run you picked. A CJK locale
  no longer crashes the TUI or draws short borders, the fullscreen detail
  view fits the window, and a background panic now hands your terminal
  back before the process exits.
- **The daemon fills its research floor.** `RESEARCH_RESERVATION` used to
  be a per-slot preference, so if research was blocked when a slot
  picked, that slot ran a work child and the floor stayed short for the
  whole run. The daemon now picks the kind from how many research
  children are actually running.
- **A retried ambiguous issue starts clean.** Once you fix an
  ambiguous-spec issue and re-trigger it, the claim drops
  `agent-ambiguous-spec` on every path (launcher, GitHub and Forgejo
  workflows), so it no longer sits next to `agent-in-progress` or
  `agent-complete`. The `agent-failed` label description now also says
  what it really covers: blocked runs, red CI after fix passes, and
  merge-gate failures, not only crashes.
- **Filer findings are easier to act on.** Every criterion on a filed
  finding now has to be something an agent can actually do inside a Box.
  Findings without a named symbol are keyed on the nearest enclosing
  symbol, so unrelated edits shifting line numbers no longer file the
  same defect twice. Read-only runs also stop offering a PR link that doesn't exist.
- **Credentials and probes are stricter.** Quoted passwords in `.netrc`
  are read the way curl reads them; before, `password "s3cr et"` quietly
  came back wrong and doctor still called the route resolved. A
  hand-edited registry probe cache can no longer replay a TCP verdict
  that `NETWORK_MODE=no-host-loopback` or `none` should forbid. Settle
  comments also escape a couple more edge cases in agent-written titles.
- **Shell completions know short flags.** `-h` and doctor's `-v` now show
  up in bash, fish and zsh completions and the man page, and so does
  `--all`.

## 0.21.2 — 2026-10-02

A broad bug-fix sweep across the Console, the daemon, settle, and registry
routes, plus a batch of security tightening.

No breaking changes.

- **Re-dispatches see the latest issue text.** The Console and the
  continuous refill loop used to reuse an issue's text from its first
  dispatch, so a researcher re-running an `unclear` issue never saw the
  answers you'd added. Each dispatch now reads the issue fresh. Custom
  `RESEARCH_VERDICTS` also now reach the Box, and the verdict set the
  researcher reports against follows your configuration.
- **Console picks behave.** Re-picking an issue that already finished
  shows it as running and closes the picker, a pick number always lands
  on the newest row, and Terminate on a research or butler pick stops the
  right kind of run. A stop signal that arrives while the Console is
  shutting down no longer kills the launcher mid-cleanup and orphans
  running Boxes.
- **The daemon reports what's really going on.** `status` no longer shows
  a killed daemon as live during a successor's startup, no longer hides a
  jam behind a sibling that's busy resolving, and says so when the Awake
  schedule can't find a future window instead of promising a reopening
  that will never happen.
- **No double fix passes.** Settle skips a fix pass or conflict resolve
  that's already in flight instead of starting a second one on the same
  PR.
- **bwrap resource limits stick.** A launcher that died mid-run left an
  empty cgroup behind, and every later run of that issue quietly lost its
  pids and memory limits. The leftover is now reclaimed when nothing owns
  it.
- **Registry routes are more forgiving and more careful.** Route hosts
  match case-insensitively, cargo credentials are only set up when the
  cargo ecosystem is in use, a malformed route reports its own error
  first, and an ambiguous discovery error now prints the discover report
  so you can pick. The registry proxy refuses to open a TCP path under
  `NETWORK_MODE=no-host-loopback` or `none` rather than quietly bypassing
  the mode, and caps how many connections it accepts.
- **Smaller security fixes.** The daemon strips credentials embedded in
  URLs from child output, filed issue titles are cut to their first line,
  and Markdown in a failed run's summary is escaped before it's posted.
  On the CLI side, flags before the verb now parse, `--self-contained`
  shows up in `research` help, and duplicate `BUTLER_CHORES` names are
  rejected at startup.

## 0.21.1 — 2026-10-01

Hardening for the new butler patches, plus fewer duplicate issues from the
Filer.

No breaking changes.

- **Patch pushes can't clobber anything.** The host now refuses to push a
  patch onto the base branch, and only ever creates a fresh branch rather
  than overwriting one that already exists.
- **Failed patch PRs clean up after themselves.** If opening the patch PR
  fails, the host checks whether the forge made it anyway. If it did, the
  PR goes through the merge gate as normal; if not, the pushed branch is
  deleted and the finding falls back to promotion. A patch PR that opened
  just before the run lost its Ledger update also still gets watched and
  merged instead of sitting in draft.
- **The daily patch cap holds.** Patch slots are now reserved up front
  alongside promotion slots, so a run that crashes or loses a takeover
  can't let the day go past `BUTLER_MAX_PATCHES_PER_DAY`. The log status
  for a failed reservation is now `reserve-failed` (was
  `promotion-reserve-failed`).
- **Tighter patch rules.** The default `BUTLER_PATCH_PATHS` now blocks
  `CLAUDE.md`, `AGENTS.md`, `CONTEXT.md`, and `CONTRIBUTING.md` at any
  depth, not just the repo root. A patch that would really create or
  delete a file is now skipped with the right reason instead of failing
  to apply. Chore names may no longer start with `-`, so one that does is
  rejected at startup rather than running but being unselectable.
- **Fewer duplicate findings.** The Filer keys a finding on `file:Symbol`
  when it names one, a review round won't re-escalate a finding an earlier
  round already filed, and the host merges two filings in the same run
  whose line ranges overlap in the same file.
- **Clearer errors.** Forge errors now include the forge's own message
  (for example Forgejo's "head branch does not exist"), daemon errors no
  longer repeat the `daemon:` prefix, and route paths containing `?` or
  `#` are rejected up front instead of silently truncating the proxied
  URL.

## 0.21.0 — 2026-09-29

The butler can now fix small things itself: a finding that comes with a
tight, safe diff lands as a PR instead of just an issue.

No breaking changes.

- **Butler patches (opt-in).** A butler finding can now carry its own diff.
  If it passes every check, the host commits it, pushes a branch, and opens
  a PR that closes the finding, rather than only filing or promoting the
  issue. It's off until you set `BUTLER_MAX_PATCHES_PER_DAY` above 0, and
  it needs GitHub or Forgejo as both the Code Forge and the issue tracker.
  `BUTLER_PATCH_CLASSES` picks which finding classes may patch (by default
  just `docs-drift=stale-reference`).
- **Patches are kept small and safe.** A patch may only modify existing
  files (no adds, deletes, renames, or binaries), must stay within
  `BUTLER_PATCH_MAX_FILES` (default 3) and `BUTLER_PATCH_MAX_LINES`
  (default 20), may only touch paths `BUTLER_PATCH_PATHS` allows (docs and
  Markdown by default, never agent instruction files or `.github/`), and
  needs the in-Box reviewer to agree. It also has to apply cleanly to both
  the scanned commit and the current base branch. A patch that misses any
  check is logged as `patch-skipped` or `patch-apply-failed`, and the
  finding is handled as if it had no patch.
- **Patch PRs go through the normal merge gate.** A green patch PR merges
  (or waits for a human under `MERGE_MODE=manual` or a `MERGE_GUARD_PATHS`
  hit) just like a work PR, with no fix passes. A red run leaves the PR in
  draft with a comment and never marks anything `agent-failed`. Patched
  findings carry the new `agent-butler-patch` label, which
  `spindrift doctor` now checks for and offers to create.
- **Butler and daemon fixes.** `nix run .#daemon -- status` works again.
  `spindrift butler` now rejects an empty `--chore`, a value that looks
  like another flag, or a second `--chore`, so an unset variable in a
  wrapper script can't quietly sweep whichever Chore was due. Findings
  whose only file references were junk no longer slip through to
  auto-promotion, and the daemon no longer prints `daemon: daemon:` on
  startup errors.
- **Fewer Forgejo calls.** The Forgejo backend remembers when a repo's
  owner has no org labels instead of asking again on every lookup.

## 0.20.2 — 2026-09-29

Butler groundwork: config mistakes get caught up front, and findings are
checked the same way whichever route they take.

No breaking changes.

- **Butler config typos fail early.** An enabled Chore with no prompt file
  now fails at Nix evaluation, so your own `nix flake check` catches it
  instead of a Box finding out after it already claimed the run. A
  `BUTLER_CHORE_CLASSES` entry for a Chore you haven't enabled, or a class
  that isn't a lowercase slug (like `Error_Handling`), is rejected at
  preflight with an error naming it. Those entries never promoted anything
  before, so if one now fails, fixing it is what finally makes it work.
- **The findings cap you set is the one you get.** A per-sweep cap above
  eight used to be quietly clipped to eight on the signal socket. The socket
  now follows `BUTLER_MAX_FINDINGS_PER_SWEEP`, and the butler prompt tells
  the Box its cap up front rather than letting it learn by having findings
  dropped.
- **Findings are checked at the door.** The signal socket now rejects a
  finding with a blank title or body, an oversized field, or a bad class,
  and tells the Box why. Findings reported through the log instead get the
  same checks at settle and are skipped (with the reason logged) rather than
  filed with the bad parts quietly blanked.
- **Less Ledger chatter.** The hosted Ledger fetches its refs once per run
  instead of before every read, so a sweep makes far fewer round trips.
- **The Box knows its Dispatch key.** Boxes now get `DISPATCH_KEY`,
  `DISPATCH_KEYING`, and `DISPATCH_ANNOUNCE_VERB` alongside `DISPATCH_KIND`,
  and custom prompts can use `DISPATCH_KEY` directly.

## 0.20.1 — 2026-09-28

Issues that are already fixed now close themselves, plus a round of butler
and Forgejo hardening.

No breaking changes.

- **Already-fixed issues close as done.** Before starting work, the worker
  now checks whether the issue's change is already on your base branch. If it
  can show that it is (the commit or PR that did it, plus a check that
  proves it), it reports `already-resolved` and stops without opening a PR.
  The host then closes the issue as completed with `agent-complete` and
  leaves a comment saying why, on GitHub, Forgejo, and the local forge. A run
  that claims this but also made commits counts as a failure instead, so
  real work never gets closed out by mistake. If you use your own worker
  prompt, add the new ALREADY RESOLVED gate to get this (see
  `MIGRATING.md`); without it your runs just behave as before.
- **A sturdier butler.** A butler run is now always read-only, whatever
  your other settings say. Bad butler config is caught up front:
  `spindrift doctor --butler` checks it, the daemon validates it at startup
  and exits config-invalid, and a one-shot run checks its Chores before
  claiming anything. Auto-promotion reserves its budget before filing, so two
  runs can't overshoot the day's promotion cap. The daemon's status now names
  the Chore each butler slot is sweeping, and idle butler slots no longer
  hide a daemon that's jammed on real work. Reviewer quotes on promoted
  issues are rendered as code so they can't inject formatting.
- **Forgejo catches up on big repos.** Issue, pull, and label listings now
  page through everything instead of stopping at the first page, org-level
  labels count as defined, and a missing finding label no longer breaks
  listing or duplicate checks. Issue comments load in one request, the Box
  skips a GitHub-only PR lookup on other forges, and a parked issue's comment
  now says why `recover` parked it.
- **Fewer duplicate findings.** The duplicate check ignores punctuation when
  comparing finding titles, so the same finding worded with different quotes
  or dashes is recognised as a repeat.
- **CI and Box fixes.** The bundled workflows look for run logs in
  `.spindrift/logs`, where they actually live now. The token refresher fails
  loudly when it can't mint a token, and the agent setup reuses the main CI
  job's Nix cache. Inside the Box, skills copied into the workspace are
  writable, dependency prefetch works in repos with no devShell, and the
  in-Box Go checks cap their parallelism to the Box's cores so they're less
  likely to get killed for memory.

## 0.20.0 — 2026-09-27

Introducing the butler (beta): agents that tidy your repo on idle time instead
of waiting for an issue.

No breaking changes.

- **The butler, a new kind of run (beta).** Dispatch works an issue and
  research reviews one, but nothing so far went looking for work on its own.
  The butler does. It runs standing **Chores**, repo hygiene sweeps that ship
  as `bugs`, `refactor`, and `docs-drift`, and each run reads what changed on
  your base branch since the last sweep plus the next slice of the tree, so a
  big repo gets covered bit by bit. It's advise-only: findings come back as
  issues labelled `agent-butler-finding` for a human to promote, just like
  review and research findings. You can add your own Chore, or override a
  built-in's prompt, by dropping a markdown file into `choresDir`. It's off
  until you list Chores in `BUTLER_CHORES` (`spindrift doctor` offers to
  create the new label), and it's beta, so expect the knobs and defaults to
  shift over the next few releases.
- **Run it once, or let the daemon run it for you.** `spindrift butler`
  sweeps the first Chore that's due (or the one you name with `--chore`) and
  exits "no work" (code 2) with a reason when nothing is. Under the daemon,
  any slot with no issue to work picks up a due Chore instead. Each Chore
  keeps its history on a git ref in your repo
  (`refs/spindrift/butler/<chore>`), which doubles as the claim that stops two
  runs sweeping the same Chore at once. A crashed run's claim goes stale after
  `BUTLER_CLAIM_TIMEOUT` and the next run resumes where it left off. It works
  on the local forge, GitHub, and Forgejo.
- **Budgets keep a night of sweeps in check.** Per-Chore intervals
  (`BUTLER_EVERY`, 6h by default) plus daily caps on sweeps, filed findings,
  and tokens (`BUTLER_MAX_SWEEPS_PER_DAY`, `BUTLER_MAX_FINDINGS_PER_DAY`,
  `BUTLER_DAILY_TOKEN_CEILING`) stop the butler from burying your backlog.
  A single sweep files at most `BUTLER_MAX_FINDINGS_PER_SWEEP` findings.
- **Optional auto-promotion for small, trusted findings.** If you want the
  butler to feed the work queue directly, set `BUTLER_MAX_PROMOTIONS_PER_DAY`
  above zero. A finding then gets `ready-for-agent` at settle only when its
  class is on the Chore's allow-list (`BUTLER_CHORE_CLASSES`), it touches no
  more than `BUTLER_PROMOTION_MAX_FILES` files, a separate in-Box reviewer
  agrees with it, and the day's promotion budget has room. Promoted issues
  say so in the body and quote the reviewer. The default is zero, so nothing
  promotes itself unless you turn it on.
- **Closed findings stay closed.** The host-side duplicate check used to look
  only at open issues, so a finding you'd already closed could come back on
  the next run. Closing one is now a triage decision that sticks.
- **Two launchers can't run the same issue anymore.** A race between two
  launchers claiming one issue could let both run it, and the loser would
  move the winner's live log aside, so a green run got parked as
  `agent-failed`. Claims now refuse an issue that's already in progress, a
  per-issue lock stops a second run (or a `recover`) from touching a live
  run's files, and settle finds a log that got moved mid-run instead of
  reporting "no outcome". Losing a claim race now shows up as a skip, not a
  failure.

## 0.19.2 — 2026-09-26

Mostly fixes to how review findings become issues, plus a daemon flag for
pointing a night's work at a feature branch.

No breaking changes.

- **The daemon can run a campaign on a feature branch.** Pointing the daemon's
  own `BASE_BRANCH` at a feature branch used to halt it as "self-changed" on
  every merge that touched its closure. Pass `--feature-branch <branch>` and the
  daemon stays on its base branch for its own fetch and self-check, while every
  child and the startup doctor preflight work against the feature branch. It's a
  CLI flag only, so a throwaway branch name never ends up in your flake config.
  If the branch disappears from origin (merged and deleted, say), the daemon
  refuses at startup or halts mid-run with a new exit code, 12, before claiming
  anything, rather than parking a queue of issues as `agent-failed`. A network
  blip still goes through the normal backoff. Add 12 to your restart wrapper's
  "don't restart" list if you use one.
- **Duplicate findings stop turning into duplicate issues.** Both review axes
  often flag the same defect independently, and a retry or a later run would
  refile whatever was already open. The Filer now tags each finding with where
  it lives (`path/to/file.go:Symbol`), and settle skips any finding whose sites
  are all already tracked by an open issue. A finding that spans two sites
  still files if only one of them is covered. Skips show up in the `filed=`
  tally, and a "Skipped (deduplicated)" section on the issue or verdict comment
  tells you which open issue already covers each one, so "already tracked" no
  longer looks the same as "never filed".
- **Less backlog from review nits.** Review triage used to have two outcomes,
  fix it now or file it. It now has a third: a finding that's correct but
  trivial and outside what the branch touched gets dropped. From round 2 on, an
  ambiguous finding is only escalated when fixing it would widen the diff, so
  small in-scope fixes still land inline instead of becoming issues. An unsure
  finding on code the branch never touched now gets filed rather than fixed out
  of scope.
- **No more made-up PR links in filed issues.** The Filer was told it had a PR
  URL for its "Found by review" line when usually no PR existed yet, so it
  sometimes invented one (`pull/DRAFT`, a 404). It now uses the branch form by
  default and only links a PR it was actually given.
- **Socket signals are harder to get wrong.** The prompts now show a single
  heredoc call for sending a verdict, PR intent, or issue intent over the
  socket, with the full flag list, instead of writing a file first. Research
  runs were spending about an eighth of their API calls on that. When an agent
  does pass a bad flag, the error now reads like a normal rejection and is
  reported to the host log, rather than scrolling off inside a usage dump.
- **Smaller fixes.** The launcher's warning about an exported daemon knob (like
  `DAEMON_IDLE_FLOOR`) no longer suggests a `--daemon-idle-floor` flag that the
  launcher accepts and silently ignores. It points you at the settings path
  instead.

## 0.19.1 — 2026-09-23

Mostly a shakedown of the daemon that 0.19.0 shipped, plus a new way for a Box
to talk back to the launcher that doesn't involve squeezing the message through
the log.

**⚠ Breaking changes** this release: `spindrift doctor` prints nothing on a
healthy run unless you pass `--verbose`.

- **A Box can send its signals over a socket instead of the log.** The three
  mid-run channels (comment, PR intent, issue intent) used to ride nonce-guarded
  marker lines in the Box's captured output. That output has a byte cap, so a
  long payload got cut mid-line and a perfectly good verdict arrived as "no
  verdict comment block", marking a green run failed. The new
  `BOX_SIGNAL_CARRIER` knob takes `log` (the default, exactly what you have
  today) or `socket`, which routes those channels over a launcher-owned unix or
  TCP socket with no cap in the way. Asking for `socket` where it can't work,
  under `NETWORK_MODE=none` for instance, is a startup error rather than a quiet
  fall back to `log`, and `doctor` reports which transport a dispatch would
  actually get.
- **The log carrier got the same bug fixed where it could be.** If you stay on
  the default you're not stuck with the old behaviour. The prompts now state the
  byte budget a verdict has to fit in, a truncated signal line is counted and
  reported by cause instead of vanishing, an empty payload no longer counts as a
  valid signal (an echoed blank line used to mask the real one), and settle says
  what was wrong with a verdict comment rather than just rejecting it.
- **The daemon gives its children a real environment.** In 0.19.0 the daemon
  started each child with an empty environment, so the first thing a Box did was
  fail its credential preflight with "vault may be locked" and no hint as to
  why. Children now run with the captured environment, minus the values they
  shouldn't see, and a host runner that captured nothing is refused at startup
  instead of producing that failure an hour into the night. It also warns about
  knobs you set that a child won't receive.
- **Two slots can no longer claim the same issue.** Discovery runs one child at
  a time behind a baton. Before this, two slots opening in the same second could
  both claim one issue; the loser rotated the live log out from under the
  winner, settle read an empty file, and a Box that had done its work fine got
  parked as `agent-failed`.
- **Daemon tuning without a rebuild, and cheaper slot turnover.** The idle
  backoff and circuit breaker were Go constants, so retuning them after a real
  night meant editing code. They're schema knobs now (`DAEMON_IDLE_FLOOR`,
  `DAEMON_IDLE_CAP`, `DAEMON_FAILURE_BACKOFF`, `DAEMON_BREAKER_THRESHOLD`,
  `DAEMON_BREAKER_WINDOW`), with today's values as the defaults, so setting
  nothing changes nothing. Three slots freeing at once used to cost three fetches
  and three nix evals of the same revision; now it costs one of each, without
  ever handing a slot a revision older than the moment it asked. Stop and abort
  are latched on the pool and forwarded per child, and children report over a
  pipe, so the launcher can name each Box and each settle as it happens.
- **⚠ Breaking: `spindrift doctor` is quiet by default.** A healthy run used to
  print 30 to 40 lines, most of them `ok: label "..." present`. It now behaves
  like a Unix tool: silence and exit 0 when everything is fine, with only
  `MISSING:` rows, their remedies, and the interactive label-creation prompt
  printing without a flag. `--verbose` (or `-v`) brings the full report back byte
  for byte. Exit codes and the stderr summary on failure are untouched, so a
  redirected stdout loses nothing, but a wrapper that greps doctor's stdout for
  `ok:` lines will need the flag. In the same change, an unrecognised flag or
  argument to `doctor` is now a usage error with exit 1; it used to be silently
  ignored.
- **A run tells you how many issues it filed.** Settle reports a `filed=` tally
  on work and research runs alike, so a run that quietly opened fifteen review
  findings shows up as a number instead of a surprise in your backlog. Also on
  the smaller side: cargo source URLs are canonicalized before matching, so a
  private registry route stops missing crates over a spelling difference in the
  URL.

## 0.19.0 — 2026-09-20

Unattended operation stops being a shell script you write and becomes a program
spindrift ships. The daemon drives the loop, runs work and research side by
side, and stops cleanly when you ask it to.

**⚠ Breaking changes** this release: `spindrift doctor` now fails the run on a
podman machine too small for the concurrency you configured.

- **The daemon is the driving loop now (beta).** `mkHarness` generates
  `apps.daemon` for every Consumer, beside `apps.default`, so running spindrift
  unattended is something you run rather than something you write. It fetches
  your base branch, pins each child to an exact revision so an evaluation can
  never straddle a commit that landed mid-build, holds `MAX_PARALLEL` slots
  with one Box per child, and keeps going through a bad child instead of ending
  the night. This is the loop spindrift now builds itself with, and it is not a
  spindrift-only script: every Consumer gets the same daemon out of the same
  `mkHarness`. `CONTINUOUS_DISPATCH` (and `--continuous-dispatch`, and
  `dispatch.continuous.enable`) is deprecated in favor of it. Nothing is
  removed and nothing breaks today; see `MIGRATING.md`. Treat the daemon as
  **beta**: the shape is settled and it is under real use here, but it is new,
  so watch your first few nights with it.
- **Work and research run at the same time, out of one pool.** The daemon
  spawns children of either dispatch kind from the same `MAX_PARALLEL` slots,
  so you stop choosing between advancing the queue and enriching the backlog.
  `RESEARCH_RESERVATION` (default 1) is how many slots prefer research; it is a
  floor, not a ceiling, so either kind bursts into the whole pool once the other
  has nothing queued. Each kind keeps its own idle timer, so an empty work queue
  doesn't stall research. Discovery skips an issue the other family already has
  in flight, so a researcher and a worker never land on the same ticket. On the
  research side, applying `agent-research-reject` now closes the issue as not
  planned by itself, which also stops a rejected finding from being refiled.
- **An awake window, and a backoff that tells empty from jammed.**
  `DAEMON_AWAKE_WINDOW` ("22:00-06:00 America/New_York", wrapping past midnight)
  gates starting a Box, never stopping one: a Box running when the window closes
  finishes, settle and all. With nothing to do, the idle wait grows instead of
  polling your tracker every five minutes forever. A queue that is full but
  blocked gets treated differently: that wait is sliced, and the daemon
  rechecks the tip between slices, so a blocker merging gets picked up within
  one slice instead of riding out the rest of a long backoff.
- **One signal drains, two reap, on every launcher path.** A first SIGTERM or
  SIGINT stops claiming new issues and lets the Boxes in flight finish; a second
  reaps them and releases their issues back to dispatchable. Either way the
  launcher exits 7, and that now covers plain `dispatch`, `dispatch <issue>`,
  `research`, and the `recover` gate, not just continuous mode. The daemon
  forwards both stages to its children, so one `systemctl stop` drains the whole
  pool. A settle in flight when the signal lands now stops instead of driving an
  already-released issue to complete or failed, and an abort landing just as a
  merge finishes no longer undoes it.
- **It refuses to start into a host that can't run it.** The daemon runs
  `doctor` once at startup, pinned to the same revision its first child will run
  at, and refuses to start on a failure rather than running all night and
  claiming nothing. A per-checkout lock means a second daemon on the same
  checkout says "already running" instead of quietly doubling your concurrency.
  And when a newer daemon merges, the running one halts at a slot boundary
  rather than orchestrating Boxes under code nobody loaded. **⚠ Breaking:**
  `spindrift doctor` used to print a MISSING line and exit 0 when the podman
  machine had less RAM than `MEMORY_LIMIT` x `MAX_PARALLEL` needs. It exits 2
  now. If you drive doctor from CI or a wrapper script, that host will start
  failing until you resize the machine or lower the limits; the remedy line
  names the exact `--memory` figure.
- **You can see what it is doing.** The daemon writes a JSON-lines event stream
  to stdout, so journald and `jq` do the work instead of the daemon owning a log
  format, and it keeps a status file beside the checkout lock with live pool
  state: which slot holds what kind, at which revision, on which issues.
  `daemon status` prints that without starting anything. The reference docs now
  carry a copyable systemd user unit, which of the daemon's exit codes mean stop
  and which mean restart, and a `TimeoutStopSec` you can actually size against a
  real drain.
- **Fixes for several Boxes sharing one host.** Concurrent children realizing
  the same agent image now serialize behind a per-image lock instead of
  duplicating the work and contending on the runtime's store. A cold start
  releases one slot first and holds the rest until it claims, so a pool coming
  up doesn't race itself onto the same issue. A launcher that finds a container
  a sibling created but hasn't started yet leaves the issue dispatchable instead
  of marking it failed, and continuous refill skips an in-flight issue rather
  than failing it. Separately, delta review of the land pass now fires on the
  lines a reviewer actually read rather than the files it happened to name, so
  prose added late in a run stops slipping through unreviewed.

## 0.18.1 — 2026-09-19

The Box stops fetching its own issue. The host reads the body, the comments,
and the linked issues, then hands the whole thing over as text. Credential
helpers get an allowlist, and prompt assembly becomes something you can
inspect.

No breaking changes.

- **The issue arrives with the Box instead of being fetched inside it.** An
  agent used to go and get its own issue: a tracker round trip from inside the
  sandbox, plus a read-only `/issues` folder mounted in for the local tracker.
  The launcher now reads the body and comments host-side and appends them to
  each prompt as injected text, and the prompts no longer tell the agent to go
  fetch anything. That text reaches the Box through the environment rather than
  the runner's command line, so a long issue can't overflow the argument limit
  and issue text doesn't show up in a process listing. The `/issues` mount is
  retired. If you maintain your own prompt templates and they point at
  `/issues`, that path is gone.
- **Linked issues come along for the ride.** For a local issue, the launcher
  walks the blocked-by and parent chain and renders it into that same injected
  text, under a size budget, so an agent working a ticket can see the spec
  above it without going to look.
- **Registry credential helpers run on an allowlist, with the environment
  cleared first.** An exec credential helper runs only if it is on the
  allowlist, and environment credentials are unset before an exec route runs,
  so a helper can't quietly inherit a token that was never meant for it.
- **A refused socket mount now reads as "this host can't", not as a failure.**
  On a Docker-on-VM setup where the socket directory is shared with the VM, the
  transport probe was having the mount itself rejected and reading that as a
  real error instead of as "unix sockets aren't available here". It falls back
  to TCP now. Registry discovery also disambiguates names to a fixpoint rather
  than in a single pass.
- **You can see what went into a prompt.** Prompts render as attributed
  segments, and each pass emits a composition report saying what it included
  and where each piece came from. That is the thing you want when a prompt is
  too long, or when something you expected to be in it isn't.
- **Cheaper turns, and less comment noise in the diff.** The orchestrator
  appends a pass's seeded block instead of prepending it, which keeps the
  cached prefix stable across passes. Agents also write fewer throwaway code
  comments: the code-comments policy is inlined into the prompt rather than
  fetched through a skill invocation, and prose review findings now fold into
  the surrounding text instead of stacking up.

## 0.18.0 — 2026-09-07

Per-ecosystem registry declarations collapse into one grammar, npm
downloads stay on the credentialed path, and the worker prompt sheds what
the role never used.

**⚠ Breaking changes** this release: the three per-ecosystem routes file
keys are retired in favor of one block.

- **⚠ Breaking: `go-path`, `gradle-path`, and `cargo-registries` move into
  `[routes.ecosystems.<name>]`.** The routes file had grown one top-level
  key per ecosystem, three unrelated spellings for the same idea, with no
  room for a fourth. A route now names the ecosystem as a sub-table and
  declares `path` inside it (cargo's `registries` list is the one extra key
  today). A file still using a retired key is refused at the launch gate,
  and the error names the route, names every retired key it found, and
  prints the equivalent block stanza built from that route's own remaining
  keys, so migrating is a paste. One thing to know: `spindrift registry
  discover --force` will not write a `[routes.ecosystems.<name>]` block
  back for you, since Gradle and Go name no registry host in the repo for
  discovery to read a path out of, so a hand-declared block has to be
  re-added by hand after a regenerate. `MIGRATING.md` has the before/after.
- **npm installs work against a registry with no anonymous read.** pacote
  takes a packument's `dist.tarball` URL literally instead of deriving it
  from the configured registry, so every tarball fetch went straight at the
  real host and came back 401 even though the packument itself had resolved
  through the proxy. The proxy rewrites those URLs now: on a GET of a
  packument (scoped names included), every version whose tarball names the
  route's own host is re-pointed at the Forwarder with the route prefix put
  back, and each rewritten path joins that route's enforced set the way
  cargo's download base already does. A tarball pointing at some other
  host, a CDN say, is left exactly as the registry wrote it and logged as a
  skip.
- **Workers replay a lot less on every turn.** Five trims to what a worker
  carries. It writes a group's changes into one patch file and applies them
  in a single command instead of taking a round trip per hunk (a recent run
  spent 185 full-context round trips applying one run's edits). It treats
  the coordinator's quoted brief excerpt as primary and opens
  `/tmp/brief.md` only when that excerpt is thin, wrong, or missing. The
  commit-message half of its caveman exemption is gone, since the
  coordinator owns the commit. The code-comments policy is inlined rather
  than fetched through a skill invocation that fired on nearly every
  worker. And `WebFetch` is off the worker roster entry, since a scoped
  slice works from the delegation, not from open web research. The
  coordinator keeps its skill anchors and its tools: it is one long-lived
  agent paying the round trip once per run, where workers are many, short,
  and each pay it themselves.
- **Every default role documents the capability profile behind its model
  and effort tier.** Why a role runs at the tier it does, and what it
  actually needs from a model, was folklore. It is written down per role
  now in provider-neutral terms, with a check that stops a default roster
  entry shipping without one. That is the thing you need if you are
  pointing spindrift at a non-Anthropic driver.
- **A broad ticket is no longer one of its own seams.** In the local loop, a
  broad ticket that is itself an issue in the local tracker resolved to the
  same group key its seams do, joined their group, and read as a seam
  nothing would ever close, so every sweep re-printed the same held verdict
  while the Integration branch sat finished. The grouping pass drops that
  one self-referential member now, before readiness is derived. Group
  naming got deterministic along the way: it comes from the first real seam
  in created order, not from whichever member happened to come first.

## 0.17.1 — 2026-09-06

A same-day patch on 0.17.0: containment fixes, and reports that say what
they mean.

No breaking changes.

- **Security: a local issue id can't escape the issues directory.** Ids
  were joined straight into a path, so `../../x` resolved outside
  `LOCAL_ISSUES_DIR`. They arrive unvalidated from CLI positionals and,
  less obviously, from the `## Blocked by` bullets parsed out of an issue
  body, which is content an agent writes. An id is accepted now only when
  the resolved filename is the id itself. Relatedly, waves used to swallow
  the error when a blocker slug wouldn't resolve, so a bad dep looked
  identical to an ordinary unready one and printed nothing; both call sites
  print the dep and the error now. Readiness is unchanged, an unfetchable
  blocker still holds the wave.
- **A Box being launched can't be reaped out from under itself.** The
  per-Box cgroup directory exists from the moment it is provisioned, but
  the live PID only lands in `cgroup.procs` after the process starts, and
  in between sit the syscall-filter open, argv assembly, and a blocking
  flock. A reap landing in that window couldn't tell the directory from a
  leftover and deleted it, which left the Box running with no `pids.max` or
  `memory.max` and invisible to running-box detection for the rest of its
  life. Names mid-launch are refcounted now, and reap skips them.
  Separately, an `ImageTag` whose basename is unusable as a path component
  used to fall back to the legacy snapshot path and quietly disable
  stale-generation reclaim; it warns now.
- **Doctor's row prefixes follow the check's tier.** The choice between
  `MISSING:` and `advisory:` keyed off a sentinel in the error chain, which
  pushed call sites into wrapping that sentinel around findings they were
  certain about, just to get the softer wording. The prefix reads the tier
  directly now, and the sentinel goes back to meaning only "the probe
  couldn't determine the answer".
- **Pass numbers agree across the console, the log, and the record.** A
  nudge resume re-invokes the orchestrator as a fresh process, so its
  loop-local counter restarted at 1 while the pass manifest, reloaded from
  disk, kept counting. The same turn showed up as "pass 1 started" in the
  heartbeat and "pass 3" in the console queue row. Anything a human or
  telemetry reads takes the manifest's number now.
- **Smaller ones.** The outcome near-miss nudge builds its grammar
  restatement from the marker registry instead of a hand-typed copy that
  had drifted out of sync with it. Whether a run needs a token is decided
  from the resolved backend's declared env var rather than a literal
  tracker-name comparison, so a `forgejo` forge paired with a non-Forgejo
  tracker no longer gets rejected over a token the run had skipped
  fetching. And the generated option-surface table can't silently render
  short, since its exhaustiveness check reads the row names back off the
  rendered table.

## 0.17.0 — 2026-09-06

Registry routes become host-rooted and always enforced, bwrap Boxes get
their process cap back, and doctor tells you how to fix what it finds.

**⚠ Breaking changes** this release: two registry routes file keys are
retired, and allowlist enforcement is no longer optional.

- **⚠ Breaking: `upstream-base-url` and `enforce-allowlist` are gone from
  the routes file.** Every route is host-rooted now: it names a host and a
  credential, and the Forwarder serves that whole host under the route's
  prefix. A file still declaring either key is rejected at parse time with an
  error that names the route and prints the replacement stanza, so migrating
  is a paste. The bigger change is posture: the old default logged and
  relayed a path outside the allowlist, and there is no such mode any more.
  Every request is checked against the path-set the launcher derives from
  the Target repo's committed registry config, and anything outside it gets a
  403 before any upstream is dialed, with no credential attached. The 403
  body names the derived set, and the new `allow` key is the one recourse:
  add the missing path pattern to the route and run again. Blanket-allowing
  `/` is refused on purpose. Two more optional keys cover what committed
  config can't say: `upstream-origin` for a non-default scheme or port, and
  `gradle-path` / `go-path` for the two ecosystems that name no registry
  in-tree. `spindrift registry discover --force` regenerates a conforming
  file from scratch. `MIGRATING.md` has the full table.
- **Two registries on one host both work now, and crate downloads clear the
  gate.** Under the old model two cargo registries sharing a host folded onto
  one local index URL and whichever rendered second silently lost, which is
  how an Artifactory setup ended up unable to resolve crates.io-chained
  dependencies. Each registry now gets its own local URL and proxy source
  name, and `Cargo.lock` still records the real index URLs. The proxy learns
  each registry's crate download base from its own `config.json` rather than
  guessing, so both the Artifactory shape (download path beside the index)
  and the Gitea shape (nested under it) reach upstream while anything
  unnamed is still refused. npm, yarn, pnpm, gradle, and go bind to their real
  per-registry paths instead of the bare route root. Two bugs from the field
  went with it: over loopback TCP the Forwarder was rewriting the Host header
  so cargo dialed the launcher's listener directly and got a 401 on every
  crate, and the inbound Authorization header (cargo's placeholder token) was
  leaking through to the registry and producing a misleading 401 of its own.
  Both are fixed. A `CODE_FORGE=local` dispatch with a host-rooted route
  could not launch at all, since the Target-repo gate only knew the remote
  forges; it now derives from the Accumulation repo the launcher just seeded.
- **bwrap Boxes are process-contained again.** The per-Box cgroup was created
  under the launcher's own cgroup, which on cgroup v2 can never carry
  `pids.max` because a cgroup holding processes can't enable controllers for
  its children. So `PIDS_LIMIT` was silently unenforceable on any ordinary
  systemd user session, and since 0.16.0 dropped the `prlimit` fallback that
  left bwrap Boxes with no process cap at all. The launcher now walks up to
  the outermost cgroup it can still create children in that carries the
  needed controllers (the per-user slice, on systemd) and anchors there. A
  limit write that still fails no longer throws away the cgroup with it: the
  Box keeps its identity, so already-running detection and the console's
  orphan reaping keep working, and the warning names which limit degraded.
  Doctor's delegation row probes the same anchor so it can't disagree with
  the runtime. Separately, a prefetch-only change now counts as staleness
  under bwrap and gets hot-swapped along with the closure, instead of every
  post-swap Box running the old prefetch snippet forever.
- **Security: `FORGEJO_TOKEN` was on the bwrap command line.** It was
  declared secret but never added to the list bwrap keeps off argv, so any
  local user could read it out of `ps` for the Box's whole lifetime. It now
  travels through the process environment like `GH_TOKEN`. The entrypoint's
  session-cache chmod guard was also hardened against a trailing slash in a
  driver's declared cache dir, which under bwrap would have chmod'd a live
  bind mount of a host-owned directory.
- **Doctor says how to fix it, and finishes the report.** A required row's
  remedy text only ever reached you through the full report; a dispatch that
  aborted in validation, or a `spindrift doctor` exiting 2, printed the bare
  probe error. Both paths now carry the remedy. An unprotected base branch
  used to stop doctor cold, before the label rows and the interactive
  create-labels offer, which is exactly the first-time-setup case it exists
  to catch; connectivity failures still fail fast, but configuration failures
  are held to the end so the rest of the report runs. Missing research and
  priority labels print `advisory:` instead of a fatal-looking `MISSING:`, a
  rate-limited forge gets a hint to wait for the quota window, and
  quickstart's finish-line doctor step now shows the same startup rows
  `spindrift doctor` gates on rather than none of them.
- **Fixes worth naming.** A spoofed nonce, corrupted payload, or unreadable
  log used to look byte-for-byte like a marker that was never printed; the
  scan errors now surface in the driver-exec output while the fail-safe
  nudge decision stays the same. A hard kill mid-rewrite could strand an
  `.intreebinding-*` temp file in the repo root where the next `git add -A`
  would commit it; both apply and revert sweep for leftovers first. A
  rate-limited 403 from the branch-protection check now classifies as a rate
  limit so callers back off instead of reporting "can't determine". The
  GitHub App token refresh cadence has a single registry with build-time
  checks, so the action and the launcher can't drift on it.

## 0.16.0 — 2026-09-04

Cargo binding stops poisoning lockfiles, the prompts shed weight into skills,
and edits made while landing no longer skip review.

No breaking changes.

- **Cargo binds through source replacement, so `Cargo.lock` stays clean.**
  Binding cargo used to rewrite the Target repo's tracked `.cargo/config.toml`
  to point at the per-run proxy, which meant a lockfile resolved inside the Box
  recorded a loopback address and could never be committed back byte-identical
  to one resolved outside it. Cargo now binds through source replacement in the
  Box's own `$CARGO_HOME/config.toml` instead, so the lockfile records the
  registry's real URL either way. npm, yarn, and pnpm keep the rewrite they had.
  Three companion fixes came with it: a sparse index's `config.json` gets its
  `dl` URL re-pointed at the proxy so crate downloads stay on the credentialed
  path (a registry with no anonymous read used to 401 on every crate), a repo
  that already claims a `[source.*]` name for its registry gets that name reused
  instead of colliding with a freshly minted one (which killed every cargo
  command in the Box), and settle now warns if a tracked lockfile still names
  the proxy on its way out.
- **`enforce-allowlist` actually enforces, and the proxy reports what it sees.**
  The routes file has always accepted the key, but it got dropped when routes
  were handed to the proxy, so the strictest thing you could declare changed
  nothing. Set it and a route-relative path matching no pattern gets a 403 whose
  body names the knob, so an agent reads the refusal as policy rather than as a
  registry that's down. Default is still advisory: logged, relayed, never
  refused. Allowlist-miss bookkeeping was also one global set of counters shared
  by every route, so a route that matched immediately lifted the log suppression
  for one that never did. Each route tracks its own now, and the summary counts
  distinct paths rather than requests, so a build looping on one bad path
  reports one path instead of five hundred misses. Errors from the registry
  itself are visible too: a 4xx or 5xx used to say nothing on the launcher
  side, so a 401 from a misconfigured credential surfaced as a pair of
  allowlist-miss lines pointing at the wrong thing. Those now log with the
  route prefix, method, path, and status.
- **Proxied dispatches start faster, and doctor shows the transport.** Working
  out whether a Box reaches the proxy over a unix socket or loopback TCP meant
  a live probe, up to three throwaway containers, on every proxied dispatch.
  The verdict is cached in `.spindrift/registry-probe-cache.json` and re-probed
  only when the runtime, image, or `NETWORK_MODE` changes. `spindrift doctor`
  grew a row reporting which transport a dispatch would pick, which was
  previously something you could only learn by starting a run. If you change a
  VM-backed runtime's file sharing mode the cache key can't see it, so delete
  the file and the next dispatch re-probes.
- **The prompts got shorter, with the guidance moved into skills.** Test-first,
  commit, code-review, check-gate hygiene, code comments, and the Nix build
  lore all came out of the inline prompt text. Each is now either a baked or
  unbaked fragment pair that renders only the half that applies, or a
  harness-owned skill the prompt just points at (`/check-hygiene`,
  `/code-comments`, and a dogfood-only `/nix-checks`). Several prompts also lost
  coaching prose that explained why a rule holds without changing what the rule
  is. If you override the prompt directory with `SPINDRIFT_PROMPT_DIR`, read
  `MIGRATING.md` before upgrading: `${TDD_STEP}`, `${COMMIT_STEP}`, and
  `${CODE_REVIEW_STEP}` no longer exist, and a stale copy of a template can
  silently lose a skill anchor rather than failing loudly.
- **Reviews hunt deep before they hunt wide.** Nothing in the review prompt
  controlled the order of the hunt, so how deep a review went was left to the
  model, and load-bearing bugs surfaced a round later at the cost of an extra
  fix and review cycle. Correctness and security are now hunted to completion
  before any standards or smells finding may be recorded, four diff shapes carry
  an explicit trace obligation (a rename or mass replacement gets a tree-wide
  grep of both forms, a changed signature gets its callers read, a
  concurrency-adjacent change gets one interleaving walked, a new error path
  gets its propagation traced), and a blocking finding has to state a one-line
  failure scenario or it isn't blocking. The review pass also stopped
  materializing the whole branch diff into its own context, reading it by
  `--stat` and targeted hunks out of a file instead.
- **Edits made while landing get one more look.** The land pass treated every
  edit the same, so something the check gate turned up looked exactly like a
  fold of a reviewer finding and could land unreviewed. Work the gate discovers
  now defaults to file, don't fix, and an inline fix owes a declaration naming
  the files and why. The run computes the delta between what the reviewer
  approved and what actually landed, records it, and appends a one-liner to the
  PR body so you can answer "did landing change the reviewed tree" without
  reading the box log. If the landing strayed outside the approved paths, one
  scoped review pass runs against just that delta before the run settles.
- **Fixes worth naming.** `nix run .#regen`, the documented way to regenerate
  every schema-derived artifact, had been unbuildable, and nothing in the check
  set built it so CI stayed green over it. `MERGE_POLL_INTERVAL` goes back to
  30s after a rate-limit sweep bumped it to 180, which cost roughly six minutes
  on every normal landing for no reduction in call volume. A dispatch that dies
  before its Box starts now prints why, instead of pointing you at a zero-byte
  log. And the `out` column in `pass_usage` was reading a placeholder value and
  landing about 100x under the real figure; it now comes from the pass result
  event, covers the main loop only, and reads zero on subagent rows rather than
  reporting a placeholder as if it were real.

## 0.15.0 — 2026-09-03

Private registry config becomes a routes file you can generate instead of
hand-write, and one run can now reach more than one registry.

**⚠ Breaking changes** this release: the five scalar `REGISTRY_PROXY_*` knobs
and the flake options and CLI flags generated from them are gone.

- **⚠ Breaking: a routes file replaces the registry-proxy knobs.**
  `REGISTRY_PROXY_UPSTREAM_URL` and its four credential companions are retired,
  along with the `perSystem.spindrift.infra.registryProxyCredential*` flake
  options and the `--registry-proxy-*` flags. `REGISTRY_PROXY_ROUTES_FILE` is
  the only declaration surface now (unset still means no proxy). If you set the
  retired knobs as env vars you get a soft landing: the launch gate names every
  one you still have and prints a ready-to-paste `[[routes]]` stanza built from
  your own values. A flake still setting a removed option fails during nix eval
  before the launcher runs, so that one you fix by hand. `MIGRATING.md` has the
  full mapping table.
- **`spindrift registry discover` writes the routes file for you.** Point it at
  a Target repo checkout and it reads the registry config the repo already
  commits, matches each declared host against your existing credential stores,
  probes the auth scheme, and writes the file (it won't clobber an existing one
  without `--force`). The report tells you which hosts matched a real
  credential, which got a placeholder you need to fill in, and which config
  files declared no registry at all.
- **More than one private registry per run.** Routes are selected by path
  prefix rather than by Host header, so a run can front several upstreams at
  once, each keeping its own base path. A request under an unknown prefix is
  refused with a 404 before anything gets dialled. Routes can also carry a
  cargo-registries list, which the Box uses to bind the right names.
- **Credentials come out of the files you already have.** New sources read
  netrc, cargo's `credentials.toml`, `.npmrc`, and `gradle.properties`, plus an
  exec source for shelling out to a credential helper. Upstreams that want
  `basic` or a custom header instead of a bearer token are supported now too,
  and an inline scheme in your credential value is honoured rather than
  double-wrapped.
- **The registry proxy works where unix sockets don't.** spindrift probes what
  the container runtime can actually do and, when a socket mount isn't
  available, serves the proxy over loopback TCP instead, gated on a per-run
  secret so the port isn't open to anything else on the host. That also unsticks
  the macOS failure where a long `TMPDIR` under `nix develop` blew past the
  104-byte socket path limit and surfaced as a confusing registry auth error.
- **doctor explains your registry setup.** New rows show each route's upstream
  and where its credential comes from, plus an advisory drift row that re-runs
  discovery and names any host the repo declares that no route covers, with the
  command to fix it. The drift row only runs when the checkout is positively
  identified as the Target repo.
- **Runs waste fewer tokens.** The scout's brief is written to a file the
  coordinator names in every delegation, so workers stop re-discovering the
  codebase one at a time, and each delegation quotes the relevant excerpt
  inline. Worker runs are bounded: the coordinator states a turn budget, and a
  worker nearing it stops cleanly and hands back a checkpoint for a fresh worker
  to pick up rather than dragging a 150K-token context along. Every pass now
  reports what it spent, broken down per agent and sorted costliest first.

## 0.14.0 — 2026-08-31

Private registries stop being cargo-only, and the Box's bootstrap moves out of
bash and into Go.

No breaking changes.

- **Private registries now cover cargo, npm/pnpm/yarn, go, and gradle.** The
  registry proxy reached only cargo, wired up by hand in the Box's bash
  bootstrap. spindrift now works out which ecosystem a Target repo uses from
  its lockfiles and applies the right binding itself: config rewrites hidden
  behind git's skip-worktree bit so the agent never sees or commits them, a
  generated gradle init script, proxy env for go, and a revert path that
  converges even if a run dies half-applied. cargo also gets placeholder
  credential tokens, which it needs because it gives up client-side on a
  registry it holds no token for instead of ever asking the proxy.
- **The Box's bootstrap is Go now, not shell.** Per-pass configuration crosses
  into the orchestrator as one handoff JSON document instead of a growing pile
  of flags, and the bash that scanned agent output with regexes for PR intent
  and run status is gone: a `driver-exec` verb reads the driver log and hands
  back the decision. Env plumbing is generated from the settings schema rather
  than restated by hand in three places. Nothing you'd notice day to day, minus
  a class of parsing bugs.
- **You can see which pass a run is on.** The orchestrator writes a manifest as
  each pass ends (which pass, what kind, the verdict, whether an outcome showed
  up, tokens spent). The console renders it live on a running row, and when a
  run lands, the local tracker records which pass produced that landing
  alongside the ref. It's evidence only; nothing reads it back to make
  decisions.
- **`spindrift dispatch <slug>` targets that issue.** Issue arguments were
  filtered down to positive integers, so a local-tracker slug like
  `fix-the-thing` got silently dropped and dispatch, preview, and research fell
  through to draining the whole queue instead. Issue IDs are opaque now, so
  slugs and numbers both work, in the order you give them.
- **Stricter marker channels.** The five channels a Box talks back through
  (outcome, comment, PR intent, issue intent, review verdict) are declared in
  one registry that the scanners are generated from. The outcome scan no longer
  accepts a mid-sentence mention of the marker, closing a route where quoted
  issue text echoed back through a tool result could turn into a spurious
  near-miss. And when a channel rejects lines (a nonce mismatch, usually a
  relay that broke), settle says so instead of dropping them silently.
- **bwrap is practical to drive by hand.** `nix develop .#bwrap` gives you a
  shell with the bwrap-baked CLI plus the helpers it execs, so `dispatch` and
  `doctor` work without a `nix run` prefix. The `prlimit` wrapper is gone from
  the exec chain: it enforced a per-user limit rather than a per-Box one, and
  on a host with a busy login session it failed every Box launch outright.
  Setting `PIDS_LIMIT=` or `MEMORY_LIMIT=` to empty now really does disable
  that limit, which is what their docs always claimed.
- **doctor reports every launch gate, and Forgejo gets the outbox relay.**
  doctor re-checked only the two token gates, so it could come back green on a
  config dispatch would then refuse (a read-only capability mismatch, a bad
  network mode). It now walks the same gate list dispatch enforces, in the same
  order. Separately, Forgejo backends can use the outbox mount and relay that
  read-only Boxes need, which had been GitHub-only for no reason left standing.

## 0.13.0 — 2026-08-30

The bwrap runner grows up: isolated networking, a syscall filter, resource
limits, a writable store, and rebuilds that no longer stall the run.

**⚠ Breaking changes** this release: bwrap Boxes get their own network
namespace by default and the launcher now requires `pasta` for it.

- **⚠ Breaking: bwrap Boxes no longer share the host's network.** A bwrap Box
  used to sit in the host's network namespace and could reach anything on your
  loopback. It now gets its own namespace with egress through a hardened
  `pasta` helper, matching what the podman runner already did. The launcher
  refuses to start if `pasta` isn't on PATH; `networkMode = "host"` is the
  documented opt-out back to the old shared posture, and `"none"` still means
  fully offline.
- **A real sandbox, not just a chroot.** bwrap Boxes now run behind a seccomp
  syscall filter compiled from a denylist (verified by a test that actually
  runs denied syscalls in a sandbox), enforce the same `PIDS_LIMIT` and
  `MEMORY_LIMIT` knobs as podman via per-Box cgroups, and get killed when the
  launcher dies instead of outliving it.
- **Writable `/nix/store` works under bwrap.** The `nixStoreWritable` knob now
  reaches the bwrap runner: the store is overlaid as an ephemeral tmpfs, in-box
  nix builds are bounded so they can't eat the host, and on kernels that can't
  do unprivileged overlay mounts the launcher refuses up front with a clear
  message instead of failing mid-run.
- **A stale agent closure swaps in without draining the wave.** Under bwrap a
  rebuild is seconds of mostly-cached work, so when only the agent closure is
  stale the launcher now realizes the fresh one and uses it for every new Box
  while running Boxes finish on the closure they started with. A stale launcher
  still drains and exits as before. Box snapshots are kept per closure
  generation and unreferenced generations get reclaimed.
- **bwrap Boxes survive launcher restarts.** `is-running`, `list-running`, and
  `reap` were stubs for bwrap; they now work across launcher runs using each
  Box's cgroup, so a crashed launcher's leftovers get spotted and cleaned up.
- **`spindrift doctor` checks bwrap hosts.** When the bwrap runner is
  configured, doctor reports the capabilities that runner actually needs,
  including whether the host delegates cgroup v2 control.
- **The dogfood loop can drive either runtime.** `DOGFOOD_RUNTIME` picks podman
  (still the default) or bwrap for a whole dogfood run, and `MIGRATING.md` now
  carries a generated table mapping every legacy settings spelling to its
  current home, drift-checked so it can't go stale.

## 0.12.0 — 2026-08-29

Boxes can install from private package registries without ever holding the
credential, and `gh` rate limiting stops silently killing runs.

No breaking changes.

- **Private registries work inside the Box.** Each dispatched Box gets its own
  registry proxy: package-manager traffic goes to a local forwarder, and the
  proxy attaches your registry credential on the way out. The launcher resolves
  the credential at startup and keeps it host-side, so it never enters the Box.
  cargo, go modules, npm, pnpm, yarn (berry and classic), and Gradle are bound
  automatically, including rewrites of in-tree `.npmrc`, `.yarnrc.yml`, and
  `pnpm-workspace.yaml` files that pin their own registries. New schema knobs
  reference the credential, and `spindrift doctor` verifies it resolves before
  a run depends on it.
- **`gh` failures finally say why.** Stderr from failed `gh` calls surfaces in
  error messages instead of vanishing, and rate-limited failures are recognized
  as their own kind rather than a generic error.
- **Rate limits bend the run instead of breaking it.** Continuous mode retries
  a rate-limited issue re-discover instead of giving up, with retry knobs to
  tune it. Console backlog polls, continuous refill polls, and the merge poll
  defaults all slowed down, so long runs put far less pressure on the API in
  the first place.
- **Agents write fewer comments.** A code-comments rule (minimal, only the
  non-obvious why) now reaches the fix, worker, conflict-resolve, and
  coordinator prompts, and the reviewer can block a change whose comments are
  out of proportion to its code.
- **Baked agent files no longer break opencode runs.** The image's baked
  `home/agent` contents are copied into the Box's HOME and made writable, under
  both the docker and bwrap runners, fixing runs that tripped over read-only
  agent files.
- **The bwrap runner stops leaking host env.** Only an allowlist of environment
  variables crosses into the Box instead of whatever the host process happened
  to carry.

## 0.11.0 — 2026-08-26

Configuration mistakes stop being silent. A bad roster entry or an out-of-range
knob now fails nix eval instead of rendering something empty into the Box, and
`spindrift doctor` reports what it found with exit codes a script can read.

**⚠ Breaking changes** this release: doctor's exit codes, strict roster and knob
validation, and `REVIEW_EFFORT` moving into the baked image.

- **⚠ Breaking: bad config fails at eval instead of quietly degrading.** A roster
  entry with an unknown key, a missing `model`, or an unresolvable prompt file
  now stops evaluation. The seven choices-bearing knobs (`mergeMode`,
  `codeForge`, `issueTracker`, `overlapGate`, `mergeMethod`, `syncMethod`,
  `boxForgeAndIssueAccess`) became typed enums, so a typo like
  `git.merge.policy = "Auto"` fails the build instead of reaching the Box as an
  empty string. `MIGRATING.md` has the fix for each.
- **⚠ Breaking: `spindrift doctor` exits with a code you can branch on.** 0
  healthy, 1 internal error, 2 config invalid, 3 auth or connectivity, 4
  required checks failed or declined. Anything scripted against the old flat 0/1
  needs a look. Doctor also picked up a check registry, a container-runtime
  readiness row, branch-protection reporting, and it now degrades an
  inconclusive probe instead of calling it a failure.
- **⚠ Breaking: `REVIEW_EFFORT` is baked into the image, not set per dispatch.**
  Passing `REVIEW_EFFORT` or `--review-effort` at dispatch time is a silent
  no-op now. The value comes from the roster's reviewer entry
  (`settings.models.reviewEffort`), so changing it means an image rebuild, the
  same shape `REVIEW_MODEL` already had. Under `DRIVER=opencode` the review pass
  falls back to the coordinator's own effort.
- **The review loop remembers what it already decided.** Multi-pass orchestrator
  runs keep a decisions record, a dispositions file, and a per-run findings log,
  and round-N review prompts are seeded from run state with a delta focus on
  what changed since the last reviewed commit. Budget caps reach the review loop
  too, so a long review can't quietly outspend the run.
- **Research files its own findings, and read-only Boxes enforce it.** A research
  pass can file findings as issues through a host-side relay and link them back
  in its verdict comment, tagged `agent-research-finding`. Read-only guards are
  rendered and installed inside the Box at runtime, git hooks in extra repo dirs
  included, rather than leaving it to the prompt to ask nicely.
- **Stale runs get caught before they start.** The launcher spots when the host
  launcher or the image is behind, realizes the fresh tip, and the console
  banner reports what the drain cost.
- **Auto-lint and auto-format ship with the harness.** Both are baked into every
  image as harness-owned skills and merged in at Box startup, so an agent lints
  and formats without the Consumer wiring anything.

## 0.10.0 — 2026-08-15

spindrift stops being GitHub-only, and stops losing runs that actually did the
work. A full Forgejo backend lands (Codeberg included), and the host now decides
a run's final verdict from the evidence it can see instead of trusting whatever
the agent managed to say on its way out.

**⚠ Breaking changes** this release: an agent you don't mention in the roster now
inherits a default model instead of staying blank.

- **Forgejo and Codeberg are supported backends.** Set `CODE_FORGE=forgejo` with
  `FORGEJO_BASE_URL` and `FORGEJO_TOKEN` and the whole loop works against a
  Forgejo host: reading issues, pushing branches, opening and merging PRs,
  swapping labels, reading CI status, and auto-closing the issue after merge. The
  `fj` CLI is baked into the Box with its token wired, there are
  `.forgejo/workflows` control-plane templates to copy in, `spindrift doctor`
  probes the new backend, and the quickstart walks the setup.
- **A run that did the work no longer gets lost.** When a Box exits without a
  clean outcome, the host reconstructs the real self-report from the on-disk
  logs, marks the run `Recoverable` instead of failed, and can adopt the branch
  into an open PR on its own. Work that landed on a branch but never became a PR
  gets a draft reconstructed from the commits; an already-open or stranded draft
  gets adopted rather than erroring. Runs whose outcome genuinely can't be pinned
  down get an explicit `ambiguous` status and label instead of a wrong one, and a
  locally killed run is parked as recoverable. Recoverable counts show up in the
  console header and in `doctor`.
- **⚠ Breaking: the roster picks models by name.** `models` is now a name-keyed
  attrset, and each entry can carry its own `effort`. An agent you don't mention
  (or whose legacy positional knob is unset) now inherits its schema default
  instead of staying blank, so set `models.<name> = ""` explicitly to keep an
  agent opted out. `REVIEW_EFFORT` is wired for real now, the reviewer model is
  configurable and pinned to Opus 5, and the coordinator defaults to Sonnet 5.
- **Fewer runs fail for reasons that aren't their fault.** Forge API calls retry
  through rate limits and 5xx responses, merges retry within a bounded budget
  instead of sinking the run, and a transient merge failure is now told apart
  from a real conflict. Rate-limit reset times parse correctly, so a held run
  waits the right amount of time. Issue, PR, and Jira JQL listings walk every
  page, so a large backlog is no longer silently cut off at the first one.
- **Issues get dispatched in priority order.** `agent-priority-*` labels control
  which issue a free slot picks up, and the console Backlog sorts to match.
  `doctor` creates the labels for you, and treats them as advisory so a missing
  one never fails the check.
- **Research can answer without a repo.** A `--self-contained` research run skips
  the clone entirely, which suits advice-only questions that aren't about code.
  The verdict set and the labels it maps to are configurable now rather than
  hard-coded, and the contract the researcher sees is rendered from that config.
- **Read-only mode actually blocks writes.** A read-only Box rejects `gh` write
  subcommands locally instead of letting them travel and fail at the API,
  remote-URL credentials are redacted from logs, and Forgejo gets the same
  host-mediated write relay GitHub has. Prompts are validated against a baked
  contract registry at build and startup, so a misassembled prompt fails loudly
  instead of producing a confusing run.
- **Outcome reporting got quieter and more reliable.** The `SPINDRIFT_OUTCOME`
  line no longer carries a nonce (a stray one is still tolerated if you have
  custom prompts emitting it), the agent's self-report is always carried
  alongside the host's verdict with its provenance recorded, and `Closes #N`
  reliably links a merged PR back to its issue on host-mediated, adopted, and
  relayed PRs alike. Recover comments now name the actual reason a run was
  parked instead of a placeholder.

---

## 0.9.0 — 2026-07-30

A consistency release. The same six-domain taxonomy (agents, git, issues, forge,
dispatch, infra) now shapes the CLI flags, the `--help` output, and the Nix
flake surface, so a knob's flag, help section, and flake path finally line up.
Along the way, boolean flags became presence-style and two hard-coded merge
steps became knobs.

**⚠ Breaking changes** this release: the space-separated value form (`--flag 1`)
no longer works for the converted boolean flags.

- **⚠ Breaking: boolean flags are presence-style.** `--continuous-dispatch`,
  `--auto-format`, `--auto-lint`, `--local-issue-reference`,
  `--orchestrator-enabled`, `--preflight-stale-base`, `--bwrap-unshare-net`, and
  `--jira-include-comments` now turn on from the bare flag alone (e.g.
  `--auto-format`). The old space-separated value form (`--auto-format 1`) no
  longer feeds the flag its value; the trailing `1` is left as a stray
  positional arg. Use the bare flag, or the explicit equals form to set either
  direction (`--auto-format=1` on, `--auto-format=0` off). `--continuous-dispatch`
  also picks up `--continuous` as a bare-flag alias, so `spindrift dispatch
  --continuous` turns on the slot-refill loop.
- **CLI flags group and read by domain.** `--help`, the man page, and shell
  completions now group flags under the six domains (`agents`, `git`, `issues`,
  `forge`, `dispatch`, `infra`), and several flags were renamed to their domain
  leaf: `--issue-tracker` → `--tracker`, `--code-forge` → `--forge-backend`,
  `--code-forge-remote-url` → `--remote-url`,
  `--code-forge-accumulation-repo-dir` → `--accumulation-repo-dir`,
  `--box-forge-and-issue-access` → `--box-access`, `--merge-mode` →
  `--merge-policy`, `--git-user-name` → `--user-name`, `--git-user-email` →
  `--user-email`, `--label` → `--dispatch-label`, `--local-issues-dir` →
  `--local-dir`, `--local-issue-reference` → `--local-reference`,
  `--orchestrator-enabled` → `--orchestrator`, `--spindrift-prompt-dir` →
  `--prompt-dir`, and `--spindrift-skills-dir` → `--skills-dir`. Every old name
  keeps working as a deprecated alias (marked `(deprecated)` in `--help --all`)
  and is removed at 1.0, so no dispatch script breaks today. Env-var names are
  unchanged.
- **The Nix flake surface is a domain tree too.** `perSystem.spindrift.*` is
  regrouped into the same six domains, so you configure a knob at its domain path
  (e.g. `git.merge.policy`, `agents.models.filer`, `infra.image.packages`). Every
  old `settings.<section>.<knob>` path still works, forwarded with a deprecation
  warning to the identical result, so existing flake configs produce
  byte-identical output.
- **Configurable PR merge method.** A new `MERGE_METHOD` knob picks how a green
  PR is integrated (`merge`, `squash`, or `rebase`), on both the immediate
  merge-on-green and GitHub native auto-merge paths. It defaults to `rebase`, the
  previous hard-coded behavior, so nothing changes until you set it.
- **Configurable branch-sync method.** A companion `SYNC_METHOD` knob picks how a
  behind PR branch is brought current before merge: `rebase` (the default,
  unchanged) or `merge` to merge the base branch in instead.

---

## 0.8.0 — 2026-07-28

spindrift can now run an agent other than Claude Code. The Box picks its agent
CLI through a new pluggable "Driver," and the first alternative is an
experimental opencode Driver, which brings GitHub Copilot along as a model
provider.

No breaking changes.

- **Experimental opencode Driver.** spindrift is no longer locked to Claude
  Code. A new Driver seam selects which agent CLI runs in the Box by name;
  `claude` stays the default and is unchanged. Set the Driver to `opencode` and
  the Box runs [opencode](https://opencode.ai) instead, with its own image,
  subagents rendered to `agents/*.md`, and run-log usage parsing. It's
  experimental: expect rough edges and give it a non-critical queue for now.
- **GitHub Copilot through opencode.** Because opencode is provider-flexible,
  pointing it at its `github-copilot` provider is how you run spindrift on
  Copilot. Run `opencode auth login -p github-copilot` on the host once, export
  the resulting auth slice into `OPENCODE_AUTH_CONTENT`, and set
  `MODEL=github-copilot/<model>`. The credential is kept off the sandbox's
  command line, and the launcher only requires it when the Driver actually needs
  it. See the opencode Driver docs in `docs/reference.md`.
- **Orchestrator mode moves more work into the harness.** The opt-in,
  experimental orchestrator (still off by default) leans further on the launcher
  instead of the agent's own judgment. The launcher now resolves each pass's
  role itself, including nested and `Agent`-named subagent spawns, so
  coordinator, worker, and reviewer get wired up by the harness rather than
  inferred by the model, and the review pass is attributed to a reviewer role.
  The harness also takes over steps the agent used to run from its prompt: it
  owns the read-only git bundle and derives the merged-outcome verify ref
  host-side. Less of the run rides on the model doing the right thing.
- **Per-model token usage.** Run usage now breaks tokens down by exact model id
  instead of one lump, with cache-creation split out by TTL, so a run that spans
  a coordinator and a cheaper worker shows where the tokens went. The old dollar
  cost estimate is dropped in favor of that per-model table.
- **Roster of subagents.** Define an N-agent roster and spindrift renders each
  one into the Box, replacing the single-subagent knobs (now deprecated). Lets a
  run stand up several named, differently-tuned subagents instead of one.
- **Sturdier run recovery.** When an agent finishes just short of declaring its
  outcome, the recovery nudge now recognizes that near-miss instead of treating
  it as a clean miss, and the host's outcome-backstop push retries with bounded
  backoff rather than giving up on a transient failure.
- **Local-forge improvements.** Host-posted issues get filed on the local
  tracker (closing the local gap next to GitHub's), blocker chains resolve their
  own seed branch instead of silently seeding off a bare base, and issue
  frontmatter is escaped so a hostile title can't inject fields.
- **Operational tidying.** Host logs and the dogfood pidfile moved under
  `.spindrift/`, continuous dispatch halts on an image that won't converge, and
  the dogfood loop halts on exit code 5 instead of spinning.

---

## 0.7.1 — 2026-07-27

An opt-in multi-pass orchestrator that runs the whole work-review-fix loop
inside the Box, plus a spend cap and issue-filing for read-only runs.

No breaking changes.

- **In-box orchestrator loop (`ORCHESTRATOR_ENABLED`).** Opt in and the Box
  drives its own loop across multiple passes instead of a single shot: a
  coordinator plans the work, hands it to a worker, and keeps going until the
  task is done or gives up cleanly. It writes a run-state artifact and emits a
  heartbeat marker per pass so you can see where a run is. Off by default; the
  existing single-pass behavior is unchanged.
- **Coordinator and worker models.** The orchestrator runs the coordinator on
  Opus 4.8 by default and lets you point the worker at a different model with
  `WORKER_MODEL`, so you can spend the big model where the planning happens and a
  cheaper one on the grind.
- **Code-owned review pass.** The orchestrator can run a review pass over the
  agent's own work and feed the findings back into the next fix pass, driven by
  the harness rather than left to the agent to remember.
- **Spend cap per run (`MAX_BUDGET_TOKENS` / `MAX_BUDGET_USD`).** Set a token or
  dollar ceiling and fix passes stop once the run hits it. Usage is summed across
  a run's own passes, and the check is skipped entirely when no cap is set.
- **Read-only Box can file issues now.** Closing the gap from 0.7.0's read-only
  mode: an agent with no write access emits its issue-filing requests as
  tamper-checked log lines and the host files them on GitHub, the same relay
  pattern already used for comments and PRs.
- **Read-only runs get nudged to declare their PR.** If a read-only agent
  finishes without emitting its PR intent, it gets one reminder to do so, and if
  it still doesn't, the run bails visibly instead of looking done.
- **Quieter, cheaper Box.** Bash output is teed and summarized instead of dumped
  in full, Claude Code's output caps are lower, and the agent's async background
  tasks are off, all of which cuts noise and wasted tokens in a run.
- **Fix: failed blockers no longer cascade.** When a blocking issue fails, its
  dependents are held rather than dragged down with it, so one bad blocker
  doesn't sink an otherwise-fine queue.
- **Fix: stale labels cleared on GitHub claim.** Claiming a GitHub issue strips
  leftover terminal labels, so a re-run doesn't start out wearing a stale
  completed/failed state.

---

## 0.7.0 — 2026-07-25

The sandboxed agent can now run against GitHub with no write access at all, plus
a safer way to hand it secrets.

No breaking changes.

- **Read-only Box for GitHub (`BOX_FORGE_AND_ISSUE_ACCESS`).** The agent no
  longer needs push or write access to GitHub. It writes its work as a git
  bundle and emits comments and PR requests as tamper-checked log lines; the
  host relays them to the forge and lands the branch. A compromised or
  misbehaving agent can't push, comment, or open a PR on its own. This brings
  GitHub to parity with the local-forge runs added in 0.6.1.
- **Startup token gate, fail closed.** In read-only mode the launcher inspects
  the GitHub token before it does anything and refuses to start if that token
  can actually push. `spindrift doctor` reports the result. If the write-enable
  signal never reaches the Box, the Box assumes read-only rather than guessing
  it can write.
- **Secrets from an external command (`--secret-cmd`).** Instead of passing
  tokens as flags or environment variables, point spindrift at a command that
  prints the secret (a keychain or password-manager lookup, say). It only runs
  when attached to a terminal, gives an unlock hint when the command fails, and
  has a per-secret templated fallback.
- **Credentials kept out of the agent's reach.** Two new pre-tool hooks: one
  blocks the agent from reading credential files, the other scrubs secrets from
  the environment of any subprocess it spawns. The image bakes that subprocess
  scrub on by default.
- **Fix: no more wasted fix passes.** A fix pass that changes nothing no longer
  burns one of the run's limited fix attempts.

---

## 0.6.1 — 2026-07-24

Run spindrift against a plain local git repo with no GitHub in the loop, plus a
big Console refresh and safer token handling.

No breaking changes.

- **Fully local runs, no GitHub (`CODE_FORGE=local`).** Point spindrift at a
  local repo and local issue files and it dispatches, works, and lands changes
  without ever touching a forge. The Box hands the host a git bundle to land by
  rebase, so nothing inside the sandbox needs push access.
- **New `spindrift reconcile` command** to clean up stuck work. It finds
  PRs and branches, spots abandoned runs, closes local issues once their change
  has actually landed, and finishes landings that got stuck halfway. A liveness
  probe keeps it from resetting work that's still running.
- **Console got a visual and interaction pass.** Bordered panels, ticket and
  detail views that float over the list, a sidebar that live-tails a running
  agent, vim motions in modals, toast notifications on picks, and quicker keys
  (`p` picks, `P` picks all ready, `r`/`R` research or refresh a row). You can
  start research and pick issues right from the detail modal.
- **The Box can carry its own GitHub token (`BOX_GH_TOKEN`).** Opt in to a
  separate scoped token for the sandboxed agent. A few fixes also stop the
  launcher's own token from leaking into the Box, and tokens now stay fresh
  mid-run via a refresh file.
- **Cross-tracker blocker awareness.** GitHub and Jira issues read native
  "blocked by / blocks" links, and a dependent unblocks the moment its blocker
  *lands* rather than when someone gets around to closing it.
- **Looser outcome parsing.** A near-miss or markdown-wrapped `SPINDRIFT_OUTCOME`
  line is now accepted or cleanly rejected instead of quietly mishandled, so one
  slightly-off agent report won't sink the run.

---

## 0.6.0 — 2026-07-20

A from-scratch Console redesign (keybindings changed) plus guardrails around what
agents can do and how PRs merge.

**⚠ Breaking changes** this release: the Console navigation and keybindings
changed.

- **⚠ Breaking: Console navigation and keys changed.** Drilling into a run opens
  a docked sidebar now, only going fullscreen when the terminal is too narrow,
  instead of always taking over. The body shows one section at a time (`H`/`L`,
  or `1`–`5` to jump) rather than two columns. Terminate moved from `k` to `X`,
  `Tab` and the pane-mode key are gone, and `t` cycles Activity, Transcript, raw
  JSONL. If you drive it interactively, retrain your fingers.
- **Live-tailing session view.** The sidebar advances a running agent on its own
  and opens at the newest output. `G`/`End` re-attach follow mode and `z` zooms
  to fullscreen. Vim-style scrolling works across panes.
- **Agents can't background shell processes anymore.** A guard rejects
  backgrounded Bash from inside the Box, including `&`, `setsid`, and `coproc`
  tricks, so nothing can spawn a process that outlives or escapes the run.
- **PRs open as drafts.** The agent opens a draft; the launcher marks it ready
  only once CI is green and it's about to merge. Half-finished PRs no longer look
  mergeable.
- **Git calls can't hang.** Clone, merge, rebase, `ls-remote`, and force-push all
  have timeouts now, so a stuck network call won't freeze a run.
- **Smaller wins:** issue-number tab completion, a "resume once" recovery when
  the agent quits without an outcome, Quickstart locked to GitHub-only with
  validated input and no echoed secrets, and OAuth session-limit messages treated
  as rate limits so runs back off instead of failing.

---

## 0.5.1 — 2026-07-18

A guided first-run wizard, plus a lot of hardening across the Console,
credentials, and dependency handling.

No breaking changes.

- **New `quickstart` wizard.** Takes you from nothing to a working setup: finds
  your container runtime (Docker, Podman, or Rancher/nerdctl), grabs your git
  identity and repo, captures and audits your GitHub token, captures Claude auth,
  then runs doctor and a build and prints a summary. This is the path new users
  should start on.
- **Rancher / nerdctl support.** Set the runtime to `rancher` (alias for
  nerdctl); quickstart auto-detects it.
- **Credentials scrubbed from errors.** URL credentials get redacted in clone,
  probe, merge, and force-push error messages, so a token baked into a git remote
  won't show up in logs.
- **Console feels more solid.** Quit-confirmation and orphaned-run recovery are
  back, a rebuild-output pane surfaces build failures, a chord indicator shows
  when you're mid-gesture, and actions that used to fail silently now say
  something. Plus a pile of sizing and wrapping fixes for narrow windows and
  wide/emoji characters.
- **Better dependency handling in wave dispatch.** A picked issue is held rather
  than failed when a dependency check hits a transient error, blocked issues name
  their blockers in the skip message, and an issue counts as unblocked once its
  blocker's PR merges.
- **Review findings triaged inline.** Non-blocking findings get handled in place,
  and only real judgment calls get filed as their own issue. Less tracker noise.
- **Safer merge preflight.** The stale-base rebase preflight is opt-in and off by
  default now, since it could thrash without a merge queue.

---

## 0.5.0 — 2026-07-16

The interactive Console lands: a full-screen dashboard for watching and steering
runs. Also a new advise-only research mode.

**⚠ Breaking changes** this release: the `run`/`build` app aliases were removed
and the outcome line's `pr=` field became `landing=`.

- **Interactive Console (TUI).** A full terminal dashboard for running spindrift
  live, with a backlog/queue split and keyboard control throughout. Pick and
  unpick issues, launch everything that's ready, rebuild the Box image without
  leaving, terminate a running Box, and quit with a drain-by-default that
  recovers orphans. Tune live parallelism on the fly with `+`/`-`.
- **Drill into a transcript.** Open a running issue to read its agent transcript
  in a docked or floating pane, with a raw-output toggle and escape-code
  sanitizing so a stray control sequence can't wreck your terminal.
- **Smarter picks.** A pick is held while the issue still has open blockers and
  fires once they clear. Blockers come from GitHub's dependency API first, then
  fall back to issue-body references. Picks on finished or terminated issues get
  rejected.
- **New `research` dispatch kind.** A `research` subcommand (and
  `DOGFOOD_KIND=research`) runs an advise-only review that posts one verdict
  comment and never opens a PR or merges. It has its own label family and can use
  a separate least-privilege research GitHub App token.
- **Merge and settle behavior is steadier.** `agent-complete` waits until the
  landing actually settles, a stale-but-green PR gets rebased before merge, a
  force-pushed head that never goes green now fails the issue, and mid-stream 5xx
  errors are retried as transient.
- **⚠ Breaking:** the deprecated `run`/`build` app aliases are gone. Also the
  outcome line's `pr=` field is now `landing=`, and the default sandbox memory
  limit went up to 5g.

---

## 0.4.2 — 2026-07-14

Small one: turned the Filer on for spindrift's own dogfood loop, so non-blocking
review findings get auto-filed as `agent-review-finding` issues (a human promotes
them before an agent picks them up).

No breaking changes.

---

## 0.4.1 — 2026-07-14

Shell completion, sturdier dispatch and retry logic, and a lighter in-Box check
target.

No breaking changes.

- **Tab completion** for bash, zsh, and fish, built in at image time, with
  per-flag descriptions on zsh.
- **Lighter in-Box checks.** The new `checks-inbox` target runs just the
  source-level checks (Go test/vet/fmt, shellcheck, and so on) and skips the
  heavy OCI image builds, so an agent can validate its work without re-baking the
  container.
- **Dispatch and retry are more careful.** A rate-limited box that exits zero is
  held and retried instead of counted as done, a zero-exit hold isn't
  re-dispatched when a PR already exists, and stale per-issue logs rotate instead
  of getting truncated.
- **Cleaner outcomes and guards.** The agent synthesizes a "blocked" outcome when
  the driver prints none, strips all lifecycle labels when it claims an issue,
  and no longer adopts stray `agent-in-progress` issues. A merge blocked by
  checks is now told apart from a real conflict.
- **Memory preflight for dogfood.** The loop bails early when the podman machine
  has less RAM than `MEMORY_LIMIT` needs.
- A bare or unknown subcommand prints help instead of failing on you.

---

## 0.4.0 — 2026-07-12

The continuous dispatch engine: drain a dependency graph wave by wave, refilling
slots as work finishes. Plus an image-freshness check.

**⚠ Breaking changes** this release: the `DEPS_POLL_SECS`/`DEPS_WAIT_SECS`
settings were removed.

- **Continuous (slot-refill) dispatch.** The new `waves` engine with
  `CONTINUOUS_DISPATCH` keeps parallel slots full, topping them up as issues
  finish instead of running in rigid batches. Exit code 4 means there's more to
  do, and a partial drain prints the leftover issues and the exact command to
  pick up where it stopped.
- **Image-freshness probe.** spindrift notices when the Box image is stale and
  says so on the `preview` verb, so you know before you launch that you'd be
  running an old container.
- **⚠ Breaking:** the `depsPollSecs`/`depsWaitSecs`
  (`DEPS_POLL_SECS`/`DEPS_WAIT_SECS`) settings are gone. Draining is wave-based
  now and `MAX_JOBS` caps the wave size (0 means uncapped). Set either old key
  and you get an unknown-key error.
- **Merge guard:** `MERGE_MODE=auto` is now blocked on a push-only forge that
  can't actually merge.

---

## 0.3.0 — 2026-07-11

Faster, safer batch runs: parallel dispatch by default, plus optional
auto-lint/auto-format inside the agent.

**⚠ Breaking changes** this release: macOS Intel (`x86_64-darwin`) is no longer
built.

- **Runs go parallel by default.** Batch dispatch works issues in bounded
  parallel waves instead of one at a time, so a queue clears much faster. A run
  now reports clearly when there are issues but none are dispatchable (exit 3),
  and a failed blocker cascade-fails whatever depended on it instead of hanging.
- **Graceful stop.** Stop a batch cleanly after the current wave rather than
  hard-killing work in flight.
- **Optional auto-lint and auto-format.** Two knobs, `AUTO_LINT` and
  `AUTO_FORMAT`, tell the agent to lint or format its own changes before it
  wraps up.
- **Real checks baked into the Box.** The image can ship with a writable Nix
  store and pre-baked check/dev tooling (`nixStoreWritable` + `extraClosures`),
  plus `bats` and `shellcheck`, so the agent runs genuine checks instead of
  guessing. It warns loudly when the store is left writable.
- **Plain-language narration on by default.** In-box agents narrate their
  progress in a skimmable style out of the box, with an opt-out.
- **⚠ Breaking:** no more macOS Intel (`x86_64-darwin`) flake outputs.

---

## 0.2.1 — 2026-07-10

Pluggable backends and a smarter merge safety net: drive non-GitHub trackers and
push-only remotes, and feed CI failures back into a fix attempt.

No breaking changes.

- **Pick your tracker and forge.** New `ISSUE_TRACKER` (GitHub, **Jira**, or
  **local**) and `CODE_FORGE` knobs let spindrift drive backends other than
  GitHub, including a push-only Git flow that lands work by pushing a branch with
  no PR/CI round-trip.
- **CI failures drive a targeted fix.** When a pipeline goes red, the actual
  failure detail gets handed to a dedicated fix box with its own prompt
  (`CI_FAILURE_SUMMARY`), so the retry works the real error instead of guessing.
  Transient push failures retry on their own.
- **Overlap guard.** `OVERLAP_GATE` / `MERGE_GUARD_PATHS` spot when two in-flight
  issues touch the same files, from a declared `## Touches` section or the files
  in their open PRs, and serialize them so they don't clobber each other.
- **Optional Filer.** An opt-in step that files follow-up issues for things it
  turns up during a run.
- **Security hardening.** The Git forge rejects flag-like refs (an RCE vector)
  and sets git identity local to the repo instead of globally.
- **Fix passes resume instead of restarting.** The Claude driver pins and resumes
  its session across a fix pass so it keeps its context.

---

## 0.2.0 — 2026-07-09

Settling the config surface and CLI names before wider use: grouped settings, a
tougher reviewer, and a newer default model.

**⚠ Breaking changes** this release: the `engage` command was removed (use
`recover`).

- **⚠ Breaking: `engage` is gone.** `spindrift engage <issue>` is removed; use
  `spindrift recover <issue>`.
- **Newer default model.** The implementor agent defaults to `claude-sonnet-5`.
- **Config is grouped and discoverable.** Consumer config moved to a structured
  `settings.<section>` surface, 13 more knobs became operator-tunable, and a
  generated (drift-guarded) reference documents them.
- **Tougher reviewer.** The reviewer subagent was retuned to dig harder for
  problems.
- **`agent-recover` label workflow** so you can kick off recovery by labeling an
  issue.

---

## 0.1.3 — 2026-07-08

Onboarding and self-checks: a `doctor` command, a real man page, and toolchain
that comes straight from the project's dev shell.

No breaking changes.

- **New `spindrift doctor`.** Checks connectivity and the state of the required
  triage labels, and offers to create any that are missing when you run it
  interactively.
- **Man page and layered help.** The CLI got a proper man page and split its help
  into a short summary and a full reference.
- **Toolchain from your dev shell.** The agent runs post-clone setup inside the
  project's Nix `devShell` (set with `DEV_SHELL_NAME`) so it picks up the right
  tools on its own, with a nudge on cold runs.
- **Containers kept on failure.** A finished container gets reaped on success but
  held on failure, so you can poke at what went wrong.
- **Simpler dependency handling.** The old barrier/fanout-blocker fencing was
  dropped for the newer dependency-wave model.

---

## 0.1.2 — 2026-07-07

The CLI takes shape: a real `spindrift` binary with `dispatch`, `preview`, and
`recover`, plus a configurable merge mode.

No breaking changes.

- **A real CLI.** The `spindrift` command arrives with `--version`, a `dispatch`
  verb (`--no-build`, selective issue lists, `--yes`/`--force`), and a `preview`
  verb that shows the queue and flags which issues are blocked before you commit
  to a run.
- **`recover` replaces `engage`.** The `recover` verb landed and `engage` became
  a deprecated warn-then-run alias (removed in 0.2.0).
- **Configurable merge.** The `MERGE_MODE` knob splits marking an issue "complete"
  from merging it, and adds an `auto` mode that enqueues GitHub auto-merge (with a
  preflight) instead of merging on the spot.
- **Better live progress.** The activity view attributes work to the right
  sub-agent and phase (review, plan, search, git) and shows which model each
  agent is on.

---

## 0.1.1 — 2026-07-07

The foundational release. Basically the whole engine shows up here: the
containerized Box, the Go launcher, dependency-aware dispatch, the merge gate,
the subagent pipeline, and the sandbox.

No breaking changes (first release).

- **The dispatch engine.** A Go launcher runs the show: it claims issues, builds
  and runs the Box on demand, dispatches a single issue or a whole queue, and
  orders work into dependency waves (reading `## Blocked by` edges) so dependents
  wait on their blockers.
- **Two ways to run the Box.** A full OCI image (baked, content-hash-tagged, run
  as non-root) or a daemonless bubblewrap sandbox that runs straight from the Nix
  store with no container runtime at all.
- **Merge gate with conflict resolution.** Once work goes green the launcher
  waits for CI, rebases, and merges. When a rebase conflicts it hands the
  conflict to an agent to resolve. Pushes use `--force-with-lease`.
- **Multi-agent pipeline.** A scout plus reviewer pipeline, per-role model
  tiering (cheaper models for cheaper roles), and a reviewer you can't skip.
- **Self-healing red pipelines.** A capped fix-agent takes a shot at repairing a
  failing pipeline before giving up.
- **Live view and cost tracking.** The transcript streams into a readable
  heartbeat of milestones and phases, and a usage comment (tokens and cost, split
  by sub-agent role) gets posted when the issue finishes.
- **Sandboxed from day one.** Container hardening flags, restricted network
  egress, PID and memory limits, secrets kept off the command line, and the Nix
  builder image pinned by digest.
- **Ready to consume.** Ships a `templates.default` starter, an MIT license,
  schema-derived CLI flags (flag beats env beats default), and a
  language-agnostic core with Nix baked in as the default.
