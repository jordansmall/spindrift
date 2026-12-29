# The daemon's event stream, one row per event: the wire `fields` in the order
# the reference documents them, and the `when` prose. `nix run .#regen`
# renders it into docs/reference.md's event table and into the Go test rows
# the daemon's Source guard compares emit sites against.
#
# `issue or chore` stands for the Dispatch key (`Event.Key`, `json:"-"`),
# which the wire projects onto `issue` or `chore`. `fieldNote` qualifies a row
# whose fields are not all present on every emit site.
[
  {
    event = "awake_close";
    fields = [
      "time"
      "slot"
      "wait"
      "reason"
    ];
    when = ''the first slot parks on a shut Awake window — not the close instant itself, so a pool still busy at the close reports the transition, and computes `wait` (how long until the next opening), at that later parking. `reason` is ordinarily `"outside the Awake window"`; if `Window.Until`'s zone-period walk exhausts its 8-day horizon without finding an opening (a walk bug no real IANA zone reaches), `reason` instead reads `"no Awake window opening found within the walk horizon: re-checking then"` and `wait` is that 192h re-check, not a real opening — the daemon re-checks rather than halting'';
  }
  {
    event = "awake_open";
    fields = [
      "time"
      "slot"
      "reason"
    ];
    when = "the Awake window reopens after a prior `awake_close`; never emitted for a daemon that starts inside an already-open window";
  }
  {
    event = "baton_hold";
    fields = [
      "time"
      "slot"
      "reason"
    ];
    when = ''a slot reaches `awaitBaton` (`pool.go`) and finds another slot still discovering, so it parks — one event per park, since each parking slot logs independently on its own pass through the loop; `reason` is the fixed `batonHoldReason`, `"waiting for the discovery baton: another slot's child is still discovering"`, matching the other wait events in this stream'';
  }
  {
    event = "baton_pass";
    fields = [
      "time"
      "slot"
      "reason"
    ];
    when = ''a slot's discovery round ended and it handed the baton on; `slot` is always the passing slot, never the slot about to receive it (see the events prose above) — a single-slot pool (`MAX_PARALLEL=1`, see **Pool** above) emits neither `baton_hold` nor `baton_pass`, since it has no sibling to stagger against. `reason` names whichever release path fired, one of `pool.go`'s `batonPass*` consts: a live claim while the holder's child is still running (`batonPassClaimed`, `"the holder's child announced a Box: discovery is over, passing the baton to the next waiting slot"`, fired the instant the child's `box` record arrives via `OnRecord`, not at child exit), the holder's child returning having announced nothing — queue empty, none dispatchable, an unrecognised exit, or a `StartChild`/`Wait` seam error, so long as that exit does not halt the pool (`batonPassChildEnded`, `"the holder's child ended without announcing a Box: passing the baton to the next waiting slot"`), an unclassified failure reaching `backoffOrHalt` before the holder ever started a child (`batonPassFailed`, `"the holder's round failed before it could start a child: passing the baton rather than holding the pool through its backoff"`) — reachable only for the pre-assigned initial holder's (`leadSlot`) very first round, since the baton is now acquired after the resolve that can produce this failure — the Awake window shutting between the holder's fetch and starting its child (`batonPassWindowClosed`, `"the Awake window closed before the holder could start a child: passing the baton rather than holding the pool through the shut span"`), `Decide` finding no runnable kind for the holder (`batonPassIdle`, `"no kind is runnable for the holder: passing the baton rather than holding the pool through its idle wait"`) — likewise reachable only for that same initial round, since the baton is acquired after `Decide` runs —, the holder re-deciding at `startChild` and finding a sibling's result (an exit 2 zeroing a probed kind's count) took away the Start it decided on before blocking on the baton (`batonPassOutpaced`, `"a sibling's result left nothing startable for the holder: passing the baton rather than spawning an empty child"`), or the holder starting a Chore-keyed child, which discovers no tracker issue, so the baton passes at the start rather than at a `box` record (`batonPassChoreKeyed`, `"the holder started a Chore-keyed child, which discovers no tracker issue: passing the baton to the next waiting slot"`), or the holder returning for any reason at all before its round otherwise resolved, including a child exit that halts the pool or trips the breaker, whose pass waits until after the `halt` event so no sibling starts a child on a halting pool (`batonPassStopped`, `"the holder stopped before its discovery round resolved: passing the baton so no sibling waits on a slot that has already exited"`, the deferred catch-all in `runSlot`)'';
  }
  {
    event = "preflight";
    fields = [
      "time"
      "revision"
      "exit"
      "outcome"
      "reason"
    ];
    fieldNote = "`reason` instead of `exit` on the paths with no doctor exit code to report — a seam failure, a gone feature branch, or an operator's stop";
    when = ''emitted exactly once, at startup, before the first slot, on every path the preflight can take: a pass, a refusal (doctor's verdict or a gone feature branch), a seam failure, or an operator's Ctrl-C — so "ran and was healthy" and "never ran" cannot look identical the morning after; `outcome` is `ClassifyPreflight`'s own `doctor-`-prefixed label (`doctor-healthy`, `doctor-required-labels-missing`, `doctor-config-invalid`, `doctor-connectivity`, `doctor-unclassified`, `doctor-unknown`) or one of the three the daemon itself adds on the paths that never reached a verdict (`doctor-seam-error` for a failure resolving the tip or running doctor at all, `doctor-feature-branch-gone` for a `--feature-branch` naming a branch origin does not have, `doctor-cancelled` for a stop signal during the preflight), never `Interpret`'s child-outcome vocabulary, so it can never be confused with a `child_finish` outcome'';
  }
  {
    event = "child_start";
    fields = [
      "time"
      "kind"
      "revision"
      "slot"
      "child_log"
    ];
    when = "just before a child is launched. `child_log` names the child's **Child log** (below), relative to the checkout; a daemon that predates Child logs omits it. Carries no `issue` or `chore` — the daemon cannot know which issue or chore a freshly started child will work until it reports a `box` record, and waiting on that would either hide the child from the stream for its whole queue scan or, for a child that never claims, emit nothing at all";
  }
  {
    event = "child_inherited";
    fields = [
      "time"
      "kind"
      "issue or chore"
      "revision"
      "slot"
      "child_log"
    ];
    when = "once per busy Slot that a daemon resumed from an in-place restart's handoff (ADR 0063) inherits, before any new child starts. It stands where `child_start` would for a child the previous daemon image launched, with the `issue` or `chore` the child had already boxed (omitted if it had not boxed yet). The child's later records and its `child_finish` follow as for any child; a child that fails to re-attach shows `child_inherited`, then `child_finish` with outcome `error`, then a `backoff` whose reason starts `inherit-child:`";
  }
  {
    event = "box";
    fields = [
      "time"
      "kind"
      "issue or chore"
      "phase"
      "pass_log"
      "record_id"
      "revision"
      "slot"
    ];
    when = "once per Box the child reported over the report pipe (`initial`, `fix-pass-N`, `conflict-resolve`, `recover`) — not once per issue: a fix pass and a conflict-resolve for the same issue each get their own row, distinguished by `phase`, and this is how the revision a given Box ran at is recovered later (`spindrift stats --by revision` reads it for [inferred](#stats) Records). A butler child (ADR 0056, issue #3878) carries no tracker issue at all, so its rows name `chore` instead of `issue` — exactly one of the two is ever set. `key_kind` (on every row that carries `chore`) is optional: it names the Ledger-keyed Dispatch kind that owns the `chore` key, and is omitted for the default Ledger kind (the Butler), so existing streams read unchanged. `pass_log` names the Pass log that phase writes, relative to the checkout (the un-suffixed path, even when a stale log was rotated aside), carried unchanged from the child's record (a later Dispatch of the same issue or Chore reuses the path once the earlier run's copy is moved to `<pass_log>.prior-run.N`, so the path alone does not identify a run); absent for `recover`, which runs no Box. `record_id` is the Dispatch's [Record ID](#stats), the same for every phase of one Dispatch, so unlike `pass_log` it does identify a run; added without a `v` bump, and absent for `recover`";
  }
  {
    event = "model";
    fields = [
      "time"
      "kind"
      "issue or chore"
      "model"
      "model_role"
      "revision"
      "slot"
    ];
    when = "each time the child reported that the Box's active model changed (the exact model id, plus the optional role, such as a reviewer, that is running it); the record is emitted as it arrives, so the Events file keeps the history a slot's status entry drops. `model_role` is absent when the model has no role";
  }
  {
    event = "image_build";
    fields = [
      "time"
      "kind"
      "state"
      "revision"
      "slot"
    ];
    when = "each time the child reported that its Box image build started or finished (`state` `started` or `finished`); a build that never reports `finished` (the child died mid-build) is cleared on the status entry by the next `box`, the `settled` record, or the child exiting, but leaves only its `started` row here";
  }
  {
    event = "child_finish";
    fields = [
      "time"
      "kind"
      "issue or chore"
      "revision"
      "exit"
      "outcome"
      "slot"
    ];
    when = ''after the child exits; `issue` (or, for a butler child, `chore`) is whichever the child last claimed (the last `box` record's), or absent if it claimed none. `outcome` is the same stable label `Interpret` maps the exit code to (`dispatched`, `queue-empty`, `none-dispatchable`, `image-stale`, `host-tainted`, `config-invalid`, `signalled-stop`, `error`). `signalled-stop` is exit 7's label whichever way the pool then acts on it — it no longer by itself implies a halt: the pool halts on it only while the operator's Stop latch was already closed, and otherwise backs that slot off like any other unclassified failure (see **Failures** above). `exit` is omitted on the one path with no exit code to report — the seam itself failing (the child could not be started, or its wait failed with no exit status), which always carries `outcome: "error"`'';
  }
  {
    event = "settled";
    fields = [
      "time"
      "kind"
      "issue or chore"
      "state"
      "note"
      "pr_url"
      "record_id"
      "revision"
      "slot"
    ];
    when = ''emitted once per issue (or, for a butler run, per Chore), at the end of that issue's settle path — never live at each terminal transition, so `state` carries the issue's last word, never two contradicting rows. Only the dispatch settle path defers through a `flushSettled` latch (issue #3627), since it alone can reach a terminal state twice for the same issue (a green `completeLanding` that `verifyMerged` later demotes to Failed); the research settle path, recover's decline, and the butler settle path each reach exactly one terminal state per issue/Chore and emit inline, already once. `state` is the launcher's own dispatch-state vocabulary (`complete`, `failed`, `recoverable`, `ambiguous`, and `dispatchable`, which only a released `spindrift recover` settles), never `child_finish`'s `outcome` vocabulary above, and the two must not be confused: a `child_finish` reports how the *child process* ended, a `settled` reports what the *issue* ended up at, and the two can disagree (a child can exit `dispatched` for an issue that itself settles `failed`). `note` carries the settling site's own reason wherever one is live — the research path's `"no verdict comment block"` was the original motivating case, and the dispatch settle path now fills it too (the blocked/ambiguous/already-resolved outcome's own note, the unresolved path's classification detail, `verifyMerged`'s demotion reason, the recoverable reason) rather than always passing `""`: with the daemon's terminal gone, that reason previously survived nowhere on disk. The record does not carry the settle's warnings (scan errors, stale-marker and rejected-line warnings): `note` is clipped at `report.MaxLine`, so a settle writes them untruncated, one per line, to the sidecar `.spindrift/logs/issue-<n>.warnings` (a butler run: `issue-butler-<chore>.warnings`) — read it to diagnose a failed settle. `pr_url` is the PR the Dispatch opened or adopted, carried from the child's record: a PR the host opened, adopted, or recovered (named as soon as the host resolves it), the open PR on the agent branch (resolved host-side at settle, never from the Box's `landing=`). It is present even when the landing went red or failed, and absent when there is no PR (push-only forges, research, a butler Chore's own settle, a failure before any PR, no open PR on the agent branch at settle) (issue #4718). `record_id` is the Dispatch's [Record ID](#stats), matching its `box` events and its `dispatch_settled` op; added without a `v` bump, and absent on a Dispatch that failed before minting a Record ID'';
  }
  {
    event = "demand_appeared";
    fields = [
      "time"
      "kind"
      "slot"
      "ready"
    ];
    when = "a Demand probe of a probed kind found startable items (`ready` above 0) where the previous count was 0, or the kind had never been probed; emitted on the zero crossing only, so a count that merely changes between two positive values emits nothing";
  }
  {
    event = "demand_drained";
    fields = [
      "time"
      "kind"
      "slot"
      "ready"
    ];
    when = "a Demand probe found none (`ready` is 0) where the previous count was above 0 — the opposite zero crossing to `demand_appeared`, and a kind probed empty again emits nothing. Neither event is emitted for an exit-driven kind, which has no probe";
  }
  {
    event = "demand_rose";
    fields = [
      "time"
      "kind"
      "slot"
      "ready"
    ];
    when = "a Demand probe of a jammed probed kind counted `ready` strictly above the kind's `ready_at_jam` (the count the jam froze), or, for `recover`, named a bundle the backoff's baseline lacks at any count, which lifts the jam — resetting its gate to `IdleFloor`, as a moved tip does — and wakes parked slots if the kind is now startable. The wait policy above lists the probes that lift nothing. Probed kinds only; it can accompany `demand_appeared` on the same probe";
  }
  {
    event = "probe_rate_limited";
    fields = [
      "time"
      "kind"
      "slot"
      "tracker"
      "until"
      "reason"
    ];
    when = "a kind's Demand probe was refused by the tracker's rate limit, pausing every kind on `tracker` until `until` (RFC3339 UTC); emitted each time a pause begins, not again by a probe that lands while one holds";
  }
  {
    event = "demand_source_missing";
    fields = [
      "time"
      "kind"
      "reason"
    ];
    when = "at startup, once per tracker-probed kind (dispatch, research) the daemon built no Demand source for, so it is scheduled from child exits instead; `reason` names the missing knob, or the unknown or adapterless `ISSUE_TRACKER`, never a token or secret value. A kind with a source, and the butler, never emit it";
  }
  {
    event = "probe_failed";
    fields = [
      "time"
      "kind"
      "slot"
      "reason"
    ];
    when = "a kind's Demand probe failed for any other reason (`reason` `demand: ...`); transition only, and the usual `backoff` event still follows";
  }
  {
    event = "probe_resumed";
    fields = [
      "time"
      "kind"
      "slot"
      "tracker"
    ];
    when = "a kind's first successful probe after a `probe_failed` or `probe_rate_limited`";
  }
  {
    event = "idle";
    fields = [
      "time"
      "kind"
      "wait"
      "slot"
    ];
    when = "recording a no-work result against `kind` after `queue-empty`, or after `none-dispatchable` with a sibling slot `running` (a `running` butler sibling never counts); `wait` carries `kind`'s own idle backoff (for a probed kind, the time to its next probe, flat rather than widening; for the butler, the time to its reported `next_due`), so a widening `wait` across successive `idle` events for the same `kind` is how that kind's growing backoff reaches the stream";
  }
  {
    event = "jam";
    fields = [
      "time"
      "kind"
      "revision"
      "slot"
      "wait"
      "reason"
    ];
    when = "recording a no-work result against `kind` after `none-dispatchable` with every sibling slot `idle`, `awaiting_window`, `resolving` or `backing_off` (a sibling `running` a butler child counts as idle here too) — nothing that could unblock it running anywhere else in the pool, and nothing dispatchable, worth reporting loudly since only an operator (merging a blocker, relabelling an issue) clears it; `wait` carries `kind`'s own jam gate for a probed kind and its idle backoff for an exit-driven one, same as `idle` above";
  }
  {
    event = "tip_moved";
    fields = [
      "time"
      "revision"
      "slot"
      "reason"
      "kinds"
    ];
    when = "any resolve that finds `BASE_BRANCH`'s tip differs from the revision the Runner most recently handed out and so resets at least one jammed kind's backoff, or lifts a butler waiting on `on_tip_move` — the baseline is Runner-global, not per-slot, so it tracks whichever slot resolved last, whichever kind it was running. That resolve can be the ordinary one made after `Decide` on any iteration, or the opportunistic one made mid-wait during a jammed idle sleep (there is no separate poll — see exit 3's row above); either way the slot reset every currently-jammed kind's backoff, and, on the mid-wait path, started its next iteration at once instead of sleeping out the rest of the wait. The event is emitted only when that reset actually ended at least one kind's backoff, so `kinds` is never empty, and an ordinary advance of the base branch with nothing jammed emits no `tip_moved` at all — its absence does not mean the tip stood still. One move therefore yields at most one `tip_moved` pool-wide, not one per idling slot: `slot` names whichever slot's resolve observed the move (slots sharing one coalesced fetch all see it, but only the first to report it still finds a jammed kind to reset). `kinds` names that reset set; no singular `kind` is stamped, since several kinds can be jammed at once and a moved tip is evidence for all of them, not whichever kind this slot happened to be running when it went to sleep — `reason` carries the prose explanation. `revision` is the new tip, not the stale one the child ran at. Worth reading as the explanation for a `jam` (or `idle`) with a long `wait` immediately followed by a `child_start` well before that wait could have elapsed";
  }
  {
    event = "backoff";
    fields = [
      "time"
      "kind"
      "revision"
      "slot"
      "wait"
      "reason"
    ];
    when = "a slot backing off for `FailureBackoff` after an unclassified failure, before it refills itself; `reason` is prefixed by cause — a failed fetch, a failed child seam, an unrecognised exit code, and now a failed self-build evaluation too (`self-build: …`, see **Self-change halt** above)";
  }
  {
    event = "breaker_trip";
    fields = [
      "time"
      "kind"
      "slot"
      "failures"
      "wait"
    ];
    when = "the pool-wide breaker reached `BreakerThreshold` unclassified failures within `BreakerWindow`; `slot` names whichever slot's failure crossed the threshold, `failures` is the count that tripped it (always exactly `BreakerThreshold` — only one crossing is ever reported), `wait` carries the breaker window, and a `halt` follows unless a sibling slot had already halted the pool for its own reason";
  }
  {
    event = "self_update";
    fields = [
      "time"
      "phase"
      "revision"
      "reason"
      "from_path"
      "to_path"
      "slots"
    ];
    fieldNote = "`reason` when blocked or rolled-back, and `from_path`, `to_path`, `slots` when handoff or rolled-back";
    when = "a daemon self-update prebuild finished (issue #5012, see **Self-change halt** above). `phase` is `built` (the new build passed its smoke test; in drain mode the `halt` event with `self-changed: ...` follows, while under `--restart-in-place` the pool waits for a clean moment instead, status `waiting`, then `handoff` from the new image: **Restart in place** above), `blocked` (the build or smoke test failed; `reason` is prefixed `build: ` or `smoke-test: `, or `exec: ` when the in-place restart could not proceed: the exec syscall failed, the target was refused, or preparing the handoff or ignoring the stop signals failed; the pool keeps running on its current build), or `handoff` (under `--restart-in-place`, ADR 0063: the new image emits it once it has taken over the lock and the Events file, same pid, so a failed exec leaves none; `from_path` is the old program, `to_path` the one exec'd, `revision` its revision, `slots` the inherited slot numbers), or `rolled-back` (issue #5017: a resumed image refused to start and `exec`d back to the previous build, which emits this instead of `handoff`; `revision` is the refused revision, `reason` the refusal, `from_path` the refused build, `to_path` the build now running, `slots` the inherited slot numbers). `revision` is the tip the build was made at. No event marks a prebuild starting, and a build cancelled by a stop emits none; the status file's `self_update` shows `building` meanwhile";
  }
  {
    event = "shutdown";
    fields = [
      "time"
      "reason"
    ];
    when = "the signal handler consumed a stop signal; `reason` is `signalled stop: forwarding a drain request to every running child` for the first signal and `second signal: forwarding the escalation so every child reaps and releases` for the second — a third and later signal is a no-op the handler never sees, so `shutdown` never appears more than twice in one run";
  }
  {
    event = "halt";
    fields = [
      "time"
      "kind"
      "reason"
      "revision"
    ];
    fieldNote = "`revision` only when a child was involved";
    when = "the process is about to exit — the loop is returning, or, for `instance-lock:`/`preflight:`/`config-invalid:`, never started; `reason` is prefixed by cause, one of `instance-lock: …` (a second daemon found this checkout's lock already held, see **Instance lock** above), `preflight: …` (the startup doctor preflight refused the start, see **Startup preflight** above — a preflight cancelled by an operator signal carries `context-cancelled: …` instead), `self-changed: …` (the daemon's own build changed at the fetched revision, naming both store paths and the revision, see **Self-change halt** above; drain mode only, since under `--restart-in-place` a self-change records no halt), `feature-branch-gone: …` (`--feature-branch` no longer exists on origin, see **Feature branch** above), `config-invalid: …` (the daemon's own startup config failed validation — a non-positive slot count, an unknown or duplicate kind, and the like — before any pool existed), `context-cancelled: …` (the operator's stop signal, or a caller's own cancelled context, ended the loop — `context-cancelled: stop requested` for the former, see **Halting** above), `breaker: …` (the pool-wide breaker tripped — see the `breaker_trip` row above and **Failures**), and, with no detail after it, a halt-mapped child outcome: `outcome: host-tainted` (a child exited 5), `outcome: config-invalid` (a child exited 6), or `outcome: signalled-stop` (a child exited 7 once the operator's Stop latch was already closed) — see the exit-code table above **Failures**";
  }
]
