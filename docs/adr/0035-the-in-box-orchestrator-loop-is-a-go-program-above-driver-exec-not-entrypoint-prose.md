# The in-box orchestrator loop is a Go program above `driver-exec`, not entrypoint prose

> Amended by [ADR 0058](0058-the-box-main-is-a-go-program-above-a-generated-shim.md):
> the entrypoint did not "shrink back" as this record expected; a `box` Go
> binary now owns the sequence around the orchestrator, and the
> `ORCHESTRATOR_ENABLED` switch below is removed with its off-path.

> **Note (issue #5045):** the hardcoded `claude` Driver is gone: every log
> reader in the orchestrator now selects the Driver by name; see the
> [issue #5045 amendment](#amendment-issue-5045-the-driver-is-selected-by-name).

ADR 0007 drew the runtime into three tiers: nix computes everything knowable
at evaluation time, a nix-built Go binary orchestrates live state, and the
in-container entrypoint stays thin generated bash — linear exec glue with no
branching logic. That third tier held one exception in prose: the box's
implementor was a single long-lived Driver session that both *coordinated*
the scout → implement → review → fix → land loop and *accumulated* every
token of context that loop produced, and the loop's own control flow lived as
prose in `issue-prompt.md` ("repeat until no blocking findings remain")
rather than as anything a program owned. #1627 named the cost on a genuinely
context-heavy issue: monotonic context growth toward the window, mid-task
compaction with lost precision, and a termination condition that depends
entirely on the model obeying prose rather than on caps a program enforces.

The fix is ADR 0007's own tier boundary applied one level deeper than 0007
drew it. 0007 kept the *launcher's* orchestration in Go, host-side, and left
the box's entrypoint as bash because entrypoint.sh had no branching logic to
speak of. That premise stopped holding the moment the box needed a real loop
— invoke `driver-exec` N times, track a state machine over
`BLOCK`/`APPROVE`/no-verdict, enforce numeric caps — which is exactly the
"graph and poll code" 0007 already found bash unfit for. So the same move
0007 made for the launcher now applies inside the box too: `cmd/launcher/orchestrator`
is a Go binary that sits between `entrypoint.sh` and `driver-exec`
(issues #1996, #1997, #1998), and entrypoint.sh's role shrinks back to what
0007 always intended for it — assemble the prompt/`--agents` JSON, mount the
session cache, and exec.

Concretely:

- **Per-slice fresh sessions, not one growing conversation.** Every pass
  after the first invokes `driver-exec` with a fresh Driver session (no
  `--resume`, ever); only the very first pass carries the box's own initial
  session pin verbatim. This generalizes a pattern the box already had rather
  than inventing one: the conflict-resolve pass already runs the Driver
  sessionless with a tmp-file prompt (`run_driver_in_env "$_cr_prompt" "" ""`).
  Continuity across passes is carried by the state file, not the transcript,
  so a long issue never runs one 200k+-token session to exhaustion (#1627
  user stories 2, 7, 11).
- **State handoff through a tmp file, not a resumed transcript.** `RunState`
  (`cmd/launcher/internal/runstate/runstate.go`) is a compact JSON artifact — done
  slices, remaining slices, the last reviewer verdict, and the scout-brief
  path — written outside the repo the same way `/tmp/brief.md` already
  survives context compaction today. Each pass reads it before running and
  writes it back after; a missing or corrupt file degrades to a cold start
  rather than an error, since a crashed or evicted prior pass must never
  block the next one from running. Writes go through a temp-file-then-rename,
  so a mid-write kill (OOM, SIGKILL, host preemption) can never leave a
  half-written, unparseable state file behind.
- **Termination is code, not a "repeat until" instruction.** Two numeric caps
  the orchestrator itself enforces replace the prose loop's termination
  condition (the verdict wording itself stays prose — see Consequences):
  `max-review-rounds` (default 3, additional passes a `BLOCK` verdict may
  trigger) and `max-slices` (default 5, the total `driver-exec` invocation
  count regardless of verdict; amended by issue #6462: the default is now 9,
  and a run whose cap fires makes `max-slices + 1` invocations, see the
  amendment below; amended by issue #8334: `max-slices + 2` when the
  delta-review gate also fires after that land pass, since the delta review is
  not charged against `max-slices`); either set to `0` disables that cap. The loop
  terminates the instant a pass's own log carries a terminal
  `SPINDRIFT_OUTCOME` line — unconditionally, ahead of either cap — or as
  soon as a pass's verdict is anything but `BLOCK`. (Amended by issue #2037:
  with the code-owned review pass, a review pass's outcome line is never
  consulted. Amended by issue #5972: a `status=ready` an implement or fix
  pass prints before a review pass has returned `APPROVE` is premature, so a
  review pass, or the terminal land pass once `max-slices` has fired,
  follows it.)
- **The Driver stays pluggable (ADR 0009).** The orchestrator only ever talks
  to `driver-exec` via the same flag surface entrypoint.sh's direct call
  already used (`--prompt-file`/`--agents-file`/`--session-file`/`--log-path`,
  plus the devshell pair) — no CLI-specific assumptions cross into the
  orchestrator itself. (Superseded by [ADR 0046](0046-the-turn-configuration-crosses-the-box-seam-as-one-handoff-document.md):
  this flag surface was later replaced by a single handoff document.) The
  one narrow exception is verdict/outcome
  extraction: `scanPassLog` renders each pass's raw stream-json log back into
  readable lines via the claude Driver's own `RenderTranscript` strategy,
  because a bare-line scan of stream-json would never match either marker
  (both live inside JSON string fields). That call is hardcoded to
  `driver.New("claude")` today — the one Driver-specific line in an otherwise
  Driver-agnostic loop — noted here as a gap a future opencode Driver will
  need to close, not a violation of ADR 0009. (Amended by issue #5045:
  issue #262 closed this gap, and the Driver is now selected by name; see
  the amendment below.)
- **The entrypoint is a swap, not a rewrite.** `ORCHESTRATOR_ENABLED` (default
  off) is the only seam: off, `entrypoint.sh` calls `driver-exec` directly
  exactly as before; on, the identical flag set goes to `orchestrator`
  instead, which forwards it to `driver-exec` for the loop's own passes.
  `entrypoint.sh`'s prompt/`--agents` assembly and session-cache mounting are
  unchanged either way — turning the knob on only changes the loop shape.

## Considered Options

- **Leave the loop as prose in `issue-prompt.md`, keep the implementor one
  long-lived session (status quo).** Rejected for the reason #1627
  documents: no externally-owned termination, context growth toward the
  window on a genuinely long issue, and no seam to inject a precise
  between-iteration instruction.
- **Move the loop into `entrypoint.sh` bash instead of a Go binary.** This is
  the same tier ADR 0007 already ruled on for the launcher — a state machine
  over `BLOCK`/`APPROVE`/no-verdict, numeric caps, and log-scanning is
  exactly the "logic tier" 0007 found bash unfit for. Keeping the loop as
  bash would repeat 0005's original mistake one layer deeper than 0007
  already corrected it. Rejected.
- **One long Driver session with `--resume` across every pass, orchestrated
  externally only for caps/termination.** Solves the caps/termination half
  but not the context-growth half — the fused coordinator-plus-accumulator
  problem #1627 names would persist even with a Go-owned loop wrapped around
  it. Rejected in favor of a fresh session per slice with state carried
  through the handoff file instead of the transcript.
- **An orchestrator that special-cases every Driver's transcript format
  inline.** Rejected for now in favor of routing transcript rendering
  through each Driver's own ADR 0009 strategy (`RenderTranscript`); the
  orchestrator's one hardcoded `driver.New("claude")` call is a known,
  narrow gap rather than the general shape. (Amended by issue #5045: issue
  #262 closed this gap, and the Driver is now selected by name; see the
  amendment below.)

## Consequences

- `cmd/launcher/orchestrator` becomes a second in-box Go binary alongside
  `driver-exec`, baked into the image and built by the same hermetic
  `buildGoModule` pipeline ADR 0007 already established — no new
  cross-compilation or interpreter closure, since it runs inside the box, not
  on the host.
- `entrypoint.sh` keeps exactly one branch point (`ORCHESTRATOR_ENABLED`) and
  otherwise stays the thin exec glue ADR 0007 intended; the loop, caps, and
  log-scanning logic that used to have no code owner now live in Go tests
  against a fake Driver, rather than only being observable in a live run.
- `issue-prompt.md`'s REVIEW section no longer needs to carry the
  *termination* half of its "repeat until no blocking findings remain"
  instruction — the caps are enforced by the orchestrator regardless of what
  the model does — though the verdict wording (`VERDICT: APPROVE`/
  `VERDICT: BLOCK`) stays load-bearing, since `scanPassLog` still greps for
  it verbatim.
- A run under `ORCHESTRATOR_ENABLED` produces up to `max-slices` separate
  Driver sessions and log files instead of one; anything downstream that
  assumed a single session per box needs to account for N passes, not just
  N=1. (Amended by issue #6462: up to `max-slices + 1`, counting the terminal
  land pass; see the amendment below. Amended by issue #8334: up to
  `max-slices + 2` when the delta-review gate also fires after that land pass,
  since the delta review is not charged against `max-slices`.)
- The orchestrator's hardcoded `claude` Driver in `scanPassLog` is a known
  gap against ADR 0009's Driver-agnostic goal, left for whichever issue lands
  the opencode Driver rather than solved speculatively here. (Amended by
  issue #5045: issue #262 closed this gap, and the Driver is now selected by
  name; see the amendment below.)
- Default is off (`ORCHESTRATOR_ENABLED=false`); every existing dispatch
  keeps its current single-pass `driver-exec` behavior unchanged until an
  operator opts in. (Amended by issue #4290: the default is now on; see the
  amendment below.)

## Amendment (issue #2047): `ORCHESTRATOR_ENABLED` is a master feature-flag switch, not merely a binary swap

"The entrypoint is a swap" (above) undersold what the flag was already
doing. By the time #2019 landed the filer's read-only write-mechanism split,
`ORCHESTRATOR_ENABLED` gated two independent things — which binary receives
the pass, and (in a compound condition with `BOX_WRITE_ENABLED`) whether the
filer relays issue-filing host-side instead of calling `gh issue create`
in-box — each tested ad hoc at its own call site, with no single place
declaring "this segment differs when the orchestrator is on." That shape
would only have gotten worse: #2037 (next) needs to drop the review-loop
prose and the `reviewer` subagent from the on-path prompt entirely once the
orchestrator's own code-owned review pass replaces it, which means the
prompt itself — not just the invoked binary — has to fork on this flag.

`ORCHESTRATOR_ENABLED` is therefore amended to **master feature-flag switch**
semantics: a single canonical `ORCHESTRATOR` gate local, computed once at the
top of `entrypoint.sh`'s prompt assembly, is the one authority every
orchestrator-conditioned prompt/`--agents` fork reads — expressed through the
repo's existing gate/registry-row idiom (the same shape
`FILER_FILE_DIRECT`/`FILER_FILE_RELAY`, `ISSUE_TRACKER_GITHUB`/`_LOCAL`, and
`BOX_ACCESS_READ_WRITE`/`_READ_ONLY` already use) rather than each fork
testing the raw env var independently. Issue #2047 lands this seam
behavior-preserving — the rendered prompt and `--agents` JSON stay
byte-identical to today for every input combination, and the review-loop
prose/`reviewer` subagent are untouched; only the predicate's plumbing
changes. A fork-well-formedness parity check (`orchestrator-fork-well-formed`,
`nix/checks/prompts.nix`, run in `checks-inbox`) now fails pre-merge if a
future orchestrator-gated segment is added with only an on-row or only an
off-row, or with more than one rendering for a given input.

**Migration stance.** `ORCHESTRATOR_ENABLED` is a migration flag, not a
permanent configuration axis: orchestrator-on is the destination, and the
orchestrator-off path (direct `driver-exec`, the prose review loop) is
legacy, kept alive only until the on-path fully subsumes it. The prompt fork
this amendment introduces is built to be *collapsed*, not curated forever —
when the off-path is deleted, its registry rows and gate come out together,
not maintained in parallel indefinitely.

**Demolition trigger.** The orchestrator-off path is deleted once both hold:
`ORCHESTRATOR_ENABLED` defaults to *on* in production, and the live A/B
harness (`ab-orchestrator.sh`) shows the on-arm performing at least as well
as the off-arm across a sustained default-on run (the exact dispatch-count/
duration threshold for "sustained" is fixed when the flag is actually
flipped to default-on, not speculatively here). The tracking issue for that
deletion is filed only once the condition is observed to hold, not now.
(Amended by issue #4290: the default is now on, so the first condition holds;
see the amendment below for the sustained-run gate.) (Amended by issue #7887:
the harness is deleted; see the amendment below.)

## Amendment (issue #4290): the default flips to on

The "Default is off" consequence no longer holds, and the Demolition
trigger's first condition is now met. The second, the A/B harness's
sustained-run gate, no longer applies: [ADR
0058](0058-the-box-main-is-a-go-program-above-a-generated-shim.md)'s port
of the Box main to Go removes the off-path instead, and this flip is its
prerequisite. Issue #4290 flipped `ORCHESTRATOR_ENABLED` to default on, one
line in the env schema (`orchestratorEnabled` in `lib/env-schema.nix`),
shipping in 0.22.0.

Setting it off (`orchestrator.enable = false`) still selects the direct
`driver-exec` path, so the Migration stance holds as written: the off-path is
legacy and stays only until that port removes it, with its registry rows and
gate. Because the default now builds orchestrator-on, a custom `reviewPrompt`
missing the `VERDICT:` marker fails at build time unless the Consumer sets
the switch off.

## Amendment (issue #4291): the switch and the direct `driver-exec` path are removed

`ORCHESTRATOR_ENABLED`, its `--orchestrator` flag, the
`dispatch.orchestrator.enable` flake option, and the direct `driver-exec`
path they selected are gone. The Migration stance and Demolition trigger
above are discharged: the orchestrator is the only Box path, and the
"Default is off" and "one branch point" consequences no longer describe the
tree. The loop's own `driver-exec` passes are unchanged; what went is the
entrypoint's choice to skip the loop.

The reasons are the ones the #4290 amendment gave, plus cost. [ADR
0058](0058-the-box-main-is-a-go-program-above-a-generated-shim.md)'s port of
the Box main to Go would otherwise carry two implementor paths. Dogfood had
run the orchestrator for weeks and #4290 made it the shipped default. And a
switch that stays keeps every fork it created in the tree: the fragment gates
(`REVIEW_LOOP_INLINE`/`REVIEW_LOOP_ORCHESTRATOR`, now ungated registry rows;
the inline review-loop fragment is deleted), the Filer's write mechanism
under `read-only` (now always the relay), the prompt-assembly env field, the
`Handoff.Invoker` field, and the launcher flag.

A stale setting fails preflight instead of being ignored: the
`removed-knobs` doctor check, and mkHarness and the flake module at eval
time, name `ORCHESTRATOR_ENABLED` as removed, whether it arrives as env, an
input-document key, a flake option, a legacy settings alias, or a `defaults`
key. A Consumer that silently kept the old value would believe it still had
the direct path.

## Amendment (issue #5045): the Driver is selected by name

The "hardcoded `driver.New("claude")`" gap named in the body, Considered Options,
and Consequences above is closed. Commit 025a3c59 (issue #262,
`feat(driver): select the Driver strategy by name in the box`) gave the
orchestrator its own `--driver` flag (default `claude`), which `entrypoint.sh`
fed from the Driver preamble's baked `DRIVER_NAME`, and made `scanPassLog` and
`scanReviewLog` call `driver.New(driverName)` instead of
`driver.New("claude")`. The path has since moved: the orchestrator no longer
takes a `--driver` flag. Prompt assembly's `--driver` flag (default `claude`)
fills the Handoff's `Driver` field (issue #2975), and the orchestrator reads
that into `config.driver`, where an empty value means `claude`, matching
`driver.New`. Every Driver-reading helper in
`cmd/launcher/orchestrator/run.go` (`scanPassLog`, `scanPassOutcome`,
`scanReviewLog`, `passReport`, and `appendResultEvent`) resolves its strategy
the same way. The opencode Driver therefore gets its own `RenderTranscript`
strategy for every log the orchestrator reads, and the loop is
Driver-agnostic end to end, as ADR 0009 aims.

## Amendment (issue #6462): the `max-slices` default is 9

Commit 8aa00b1c4 (issue #2460, `fix(orchestrator): make review-round cap
reachable`) raised the shipped `max-slices` default from 5 to 9. With 5, the
code-owned review-pass loop always hit `max-slices` before the review-round
counter could reach `max-review-rounds`' default of 3, silently shadowing that
cap. That loop needs at least `2N + 3` invocations to reach N review rounds,
and 9 is `2N + 3` at N = 3.

The Decision's gloss "the total `driver-exec` invocation count" is also loose:
when the `max-slices` cap fires, the run makes one more pass beyond it, the
terminal land pass (issue #2457), so a capped run makes `max-slices + 1`
invocations (amended by issue #8334: `max-slices + 2` when the delta-review
gate also fires after that land pass, since the delta review is not charged
against `max-slices`). `promptassembly.DefaultMaxSlices`
(`cmd/launcher/internal/promptassembly/handoff.go`) is the source of truth for
the value. The "Code-owned caps" bullet in `docs/reference.md` holds the
current description, including each loop's minimum `max-slices` and when the
orchestrator warns about an incoherent pair of caps.

## Amendment (issue #7887): the A/B harness is deleted

The live A/B harness (`ab-orchestrator.sh`) that the Demolition trigger named
is deleted along with its bats suite. It originally compared the
`ORCHESTRATOR_ENABLED` knob, but was later repointed at the worker split
(issue #2057) and ended as a same-config noise baseline. The trigger it served
was discharged by issue #4291, which removed the orchestrator-off path and
that knob, and nothing else ran it.
