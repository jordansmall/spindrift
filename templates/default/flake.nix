{
  description = "A spindrift consumer — headless coding agents, one disposable container per issue";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    spindrift.url = "github:jordansmall/spindrift";
  };

  outputs =
    inputs@{
      flake-parts,
      spindrift,
      ...
    }:
    flake-parts.lib.mkFlake { inherit inputs; } {
      systems = [
        "aarch64-darwin"
        "aarch64-linux"
        "x86_64-linux"
      ];

      # Unset options under `perSystem.spindrift` keep spindrift's own defaults.
      imports = [ spindrift.flakeModules.default ];

      perSystem =
        { config, pkgs, ... }:
        {
          spindrift = {
            # `p` is the image's Linux nixpkgs, not your host's. The engine is
            # language agnostic, so this is the one line to change for your
            # stack. Add `overlays` or an extra input only if your stack needs
            # one (e.g. rust-overlay for pinned Rust channels).
            infra.image.packages = p: [ p.go ];

            # Warm any dependency caches after the clone (runs in the work tree).
            infra.image.prefetch = "go mod download || true";

            # The prompt is baked into the image; changing it requires an image
            # rebuild (spindrift build). Pass --prompt-dir at runtime to
            # point at a local directory for zero-rebuild iteration.
            agents.prompt = builtins.readFile ./prompts/issue-prompt.md;

            # Non-secret run defaults, grouped by domain (ADR 0037); a --flag
            # overrides one for a single run. Secrets (GH_TOKEN, agent auth)
            # are runtime env, see harness.env.example.
            # Full reference: docs/flake-options.md
            # BEGIN GENERATED SETTINGS EXAMPLE -- nix run .#regen -- DO NOT EDIT
            # agents = {
            #   drivers = {
            #     claude = {
            #       # per-call Bash timeout in milliseconds (issue #4409): exported into the Box under the env var names the active Driver's registry entry declares in bashTimeoutEnv (claude: BASH_DEFAULT_TIMEOUT_MS and BASH_MAX_TIMEOUT_MS, the default and maximum a single Bash call may run; opencode: OPENCODE_EXPERIMENTAL_BASH_DEFAULT_TIMEOUT_MS, the default, and spindrift's opencode guard plugin caps a longer model-set per-call timeout at that same value (issue #5381), and, like claude's maximum, leaves a shorter per-call timeout alone); a Driver declaring none ignores it; unset exports nothing and the Driver keeps its own limits (claude: 10-minute maximum; opencode: 2-minute default); a value that is not a positive integer is skipped with a warning in the Box log rather than exported
            #       bashTimeoutMs = null;
            #       models = {
            #         # Name-keyed model/effort shorthand (issue #2560): a lighter alternative to the roster list below when you only want to override one agent's model or effort.
            #         byName = {
            #           filer = {
            #             model = "claude-haiku-5-5";
            #             effort = "high";
            #           };
            #         };
            #         # main/coordinator Claude model for the agent (zero-rebuild runtime switch); worker-tier defaults are unaffected
            #         default = "claude-sonnet-5-5";
            #         # main/coordinator reasoning-effort level for the agent (zero-rebuild runtime switch); pass-through only, no normalization -- the value must be valid for the active Driver: claude accepts low/medium/high/xhigh/max (appended as --effort <level>), opencode's cross-provider variant selector accepts a provider-specific set (appended as --variant <level>); pi passes the value to --thinking (off/minimal/low/medium/high/xhigh/max); unset emits no argument for any Driver, leaving the Driver's own default effort in place
            #         effort = "";
            #         # filer subagent model tier; empty (default) omits the filer entry from --agents and means the filer is not provisioned at all — setting a model is the opt-in (recommended: claude-haiku-5-5). Image-time only: baked into the image's AGENTS_JSON_TEMPLATE at eval time, so a change needs a Consumer config change and a rebuild (spindrift build); a dispatch-time value neither retiers, adds, nor drops the filer subagent, though on an image with no loaded input document it still steers which subagent prompt fragments render, so the two can disagree. DEPRECATED: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); these per-agent knobs still work but will be removed.
            #         filer = "";
            #         # reviewer subagent model tier; empty omits the reviewer entry from --agents; the flag itself is omitted only when no subagent model is set. Its --agents roster entry, which only the butler keeps (see below), is image-time only: baked into the image's AGENTS_JSON_TEMPLATE at eval time, so a change needs a Consumer config change and a rebuild (spindrift build); a dispatch-time value neither retiers, adds, nor drops the reviewer entry. DEPRECATED as an image-time knob: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); the dispatch-time override below is not deprecated. The code-owned review pass, not an inline reviewer subagent, consumes the roster reviewer entry: it binds its model from this value (captured before the entry is removed from the roster, falling back to the coordinator model when unset); only a kind with its own reviewer prompt (the butler) keeps the entry as an inline reviewer subagent. An explicit dispatch-time --review-model ... sets the review pass's model, overriding even that baked extraction, on an already-built image, no rebuild needed (issue #3171) -- precedence is dispatch-time flag > baked roster reviewer entry > coordinator-model fallback; unset or empty at dispatch leaves the baked chain unchanged. Under a Driver that reads effort from a model suffix (pi) a dispatch-time value ending in a :<level> suffix also sets the review pass's effort to that level unless REVIEW_EFFORT is set.
            #         review = "claude-opus-5-5";
            #         # value for the orchestrator's code-owned review pass's own --effort flag (issue #2387); pass-through only, no normalization, same accepted values as EFFORT for the active Driver. Overrides the roster reviewer entry's own effort (rosterDefaults.reviewer.effort by default), regardless of whether the roster is the built-in default or a Consumer-supplied explicit one (lib/mkHarness.nix applies the override post-normalize, issue #2512) -- empty means follow the roster, a non-empty value overrides it. Unlike the four legacy per-agent model knobs (scoutModel/reviewModel/filerModel/workerModel), which an explicit roster arg always wins over, this override applies regardless of roster source (lib/roster.nix). The resolved value reaches the orchestrator via the prompt-assembly Handoff's ReviewEffort field (issue #2512), mirroring how ReviewModel reaches it. Like REVIEW_MODEL, an explicit dispatch-time --review-effort ... overrides the baked value on an already-built image, no rebuild needed (issue #3171) -- precedence is dispatch-time flag > baked roster reviewer entry > coordinator fallback; unset or empty at dispatch leaves the baked chain unchanged (see MIGRATING.md). Under a Driver that reads effort from a model suffix (pi) an explicit value also wins over a :<level> suffix on a dispatch-time --review-model.
            #         reviewEffort = "";
            #         # Subagent roster (issue #264): the first-class N-agent list. Supersedes the four deprecated per-agent model knobs (filer/review above, scout/worker below) and the byName shorthand above (agents.drivers.<name>.models.byName), when set. An explicit roster like this one replaces defaultRoster wholesale, so a Consumer copying this scout/reviewer/review-axis example verbatim drops filer/worker. Add entries for them too, and keep review-axis alongside reviewer or mkHarness fires its explicit-roster warning (rosterWarnings). The reviewer's `spawns` scopes what it can spawn under opencode.
            #         roster = [
            #           {
            #             name = "scout";
            #             model = "claude-haiku-5-5";
            #             mode = "subagent";
            #             description = "Map relevant files, seams, and tests; write a structured brief";
            #             tools = [ "Read" "Bash" "WebFetch" "WebSearch" "Glob" "Grep" ];
            #             promptFile = "scout-prompt.md";
            #             effort = "medium";
            #           }
            #           {
            #             name = "reviewer";
            #             model = "claude-opus-5-5";
            #             mode = "subagent";
            #             description = "Review the branch diff for spec compliance and coding standards";
            #             tools = [ "Read" "Bash" "WebFetch" "Agent" ];
            #             spawns = [ "review-axis" ];
            #             promptFile = "review-prompt.md";
            #             effort = "high";
            #           }
            #           {
            #             name = "review-axis";
            #             model = "claude-opus-5-5";
            #             mode = "subagent";
            #             description = "Run one axis (Standards or Spec) of the code-review skill's two-axis fan-out";
            #             tools = [ "Read" "Bash" "Glob" "Grep" ];
            #             promptFile = "review-axis-prompt.md";
            #             effort = "high";
            #           }
            #         ];
            #         # scout subagent model tier; empty omits the scout entry from --agents; the flag itself is omitted only when no subagent model is set. Image-time only: baked into the image's AGENTS_JSON_TEMPLATE at eval time, so a change needs a Consumer config change and a rebuild (spindrift build); a dispatch-time value neither retiers, adds, nor drops the scout subagent, though on an image with no loaded input document it still steers which subagent prompt fragments render, so the two can disagree. DEPRECATED: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); these per-agent knobs still work but will be removed.
            #         scout = "claude-haiku-5-5";
            #         # implement-capable worker subagent model tier; empty omits the worker entry from --agents. When set, the implementor runs IMPLEMENT as a coordinator and delegates one slice at a time to this subagent (fragments/coordinator.md). Image-time only: baked into the image's AGENTS_JSON_TEMPLATE at eval time, so a change needs a Consumer config change and a rebuild (spindrift build); a dispatch-time value neither retiers, adds, nor drops the worker subagent, though on an image with no loaded input document it still steers which subagent prompt fragments render, so the two can disagree. DEPRECATED: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); these per-agent knobs still work but will be removed.
            #         worker = "claude-sonnet-5-5";
            #       };
            #     };
            #   };
            #   format = {
            #     # when enabled, the implementor auto-detects and runs the project's formatter on changed files before each commit; skips silently when no formatter is found
            #     enable = false;
            #   };
            #   lint = {
            #     # when enabled, the implementor auto-detects and runs the project's linter on changed files before each commit, applying auto-fix then resolving remaining findings; skips silently when no linter is found
            #     enable = false;
            #   };
            #   # host directory mounted over /agent/prompts for zero-rebuild prompt iteration
            #   promptDir = "";
            # };
            # dispatch = {
            #   budget = {
            #     # cumulative tokens across every attempt dispatched so far -- the initial run, every fix pass, and any retried attempt within each (issue #2575) -- before selfHealGate stops dispatching further fix passes (issue #2001) and, forwarded into the Box, before the orchestrator's own review loop commits to a terminal land pass instead of a further BLOCK-triggered review round (issue #2694); 0 disables the token budget cap
            #     tokens = 0;
            #     # cumulative cost in USD across every attempt dispatched so far -- the initial run, every fix pass, and any retried attempt within each (issue #2575) -- before selfHealGate stops dispatching further fix passes (issue #2001) and, forwarded into the Box, before the orchestrator's own review loop commits to a terminal land pass instead of a further BLOCK-triggered review round (issue #2694); 0 disables the cost budget cap; give it as a quoted string in flake settings since it may be fractional, e.g. 4.44
            #     usd = "0.000000";
            #   };
            #   butler = {
            #     # space-separated `<chore>=<class>[,<class>...]` entries, each Chore's host-side allow-list of finding classes (ADR 0056); the auto-promotion trust gate (issue #3880) -- still only acts when BUTLER_MAX_PROMOTIONS_PER_DAY > 0; the default covers the code-scanning built-ins (`bugs`, `refactor`, `docs-drift`); `tuning` never promotes and has no entry, and an entry naming it is rejected whether it is enabled or not; setting it replaces the whole default, so restate any built-in entry you want to keep; a Chore with no entry (for example a Consumer-declared one) has an empty allow-list and never promotes; each built-in Chore's Box classifies findings from a closed class list (lib/chore-catalog.nix), and a class added here joins that Chore's list; each class must be a lowercase slug -- lowercase letters, digits, and '-', not starting with '-', at most 40 characters -- or `spindrift butler` preflight rejects it naming the class and the rule (issue #3986); an entry naming a Chore that is neither in BUTLER_CHORES nor a code-scanning built-in is also rejected (an entry for a code-scanning built-in that is not enabled is accepted rather than rejected as a typo, since the default names it, and stays inert until that Chore is enabled) -- checked at `spindrift butler` and daemon startup whenever BUTLER_CHORES enables a Chore
            #     choreClasses = "bugs=error-handling,resource-leak refactor=dead-code docs-drift=stale-reference";
            #     # space-separated list of butler Chore names this Consumer opts into (ADR 0056); empty (default) enables none. The built-in catalog is `bugs`, `refactor`, `docs-drift`, and `tuning` (templates/default/prompts/chores/). `spindrift butler --chore <name>` refuses a name not listed here; each name must contain only letters, digits, '-', and '_', not starting with '-', or `spindrift butler` and daemon startup reject it (issue #4095); each name may appear only once, a duplicate is rejected too (issue #4143)
            #     chores = "";
            #     # a Go time.ParseDuration string: age past which a butler Chore's Ledger claim is treated as a crashed run's leftover and taken over, carrying lastSwept and cursor forward from the last done; validated by the launcher at `spindrift butler` time
            #     claimTimeout = "6h";
            #     # caps the tokens (input, output, cache-read and cache-creation) completed butler runs spend per day, as a backstop (ADR 0056); gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every Chore enabled in BUTLER_CHORES (a Chore dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset); 0 means no limit
            #     dailyTokenCeiling = 0;
            #     # space-separated tokens controlling how often each enabled butler Chore is due: a bare Go time.ParseDuration string sets the default interval for every enabled Chore not otherwise overridden, and a `<chore>=<duration>` token overrides that interval for one Chore, e.g. BUTLER_EVERY=6h docs-drift=168h. The interval is measured from the Chore's last done Ledger commit; 0 means no interval (due whenever there is something to scan). With no bare default token, the default interval is 6h. A catalog Chore may carry its own default interval (tuning: 24h), which a bare token does not change -- only a `<chore>=` override does. An override naming a Chore not in BUTLER_CHORES is rejected. Validated by the launcher at `spindrift butler` and daemon startup whenever BUTLER_CHORES enables a Chore
            #     every = "6h";
            #     # caps butler findings filed per day (ADR 0056); gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every Chore enabled in BUTLER_CHORES (a Chore dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset); 0 means no limit
            #     maxFindingsPerDay = 10;
            #     # caps findings one butler run may file (ADR 0056): the Box's prompt names the cap, the Signal socket refuses findings past it, and settle drops any that still arrive past it (from either carrier), recording them as `dropped` in the Ledger; a run does not start while fewer than this many remain in the day's BUTLER_MAX_FINDINGS_PER_DAY budget; 0 removes only the per-sweep cap -- a run is still capped at the day's remaining BUTLER_MAX_FINDINGS_PER_DAY headroom when that is set; this headroom gate only applies when BUTLER_MAX_FINDINGS_PER_DAY is non-zero, and this value must not exceed it (rejected at preflight)
            #     maxFindingsPerSweep = 5;
            #     # caps butler findings landed as host-applied patch PRs per day (ADR 0057); like BUTLER_MAX_PROMOTIONS_PER_DAY, 0 means the patch rung is off (the default), so enabling a Chore alone never patches; host-only -- the Box never sees this value; not a start gate -- a spent patch budget still lets sweeps run and file
            #     maxPatchesPerDay = 0;
            #     # caps butler findings auto-promoted to ready-for-agent per day (ADR 0056); unlike the other budgets above, 0 means promotion is off (the default), so enabling a Chore alone never promotes; a finding is promoted only when its class is on BUTLER_CHORE_CLASSES for its Chore, it touches no more than BUTLER_PROMOTION_MAX_FILES files, the in-Box reviewer agreed, and this budget has room; any other finding is filed unlabelled; not a start gate -- a spent promotion budget still lets sweeps run and file
            #     maxPromotionsPerDay = 0;
            #     # caps butler runs started per day (ADR 0056); gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every Chore enabled in BUTLER_CHORES (a Chore dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset); 0 means no limit
            #     maxSweepsPerDay = 8;
            #     # space-separated `<chore>=<class>[,<class>...]` entries, each Chore's host-side patch allow-list (ADR 0057), a subset of that Chore's BUTLER_CHORE_CLASSES entry; checked only when BUTLER_MAX_PATCHES_PER_DAY > 0; an entry naming a Chore not enabled in BUTLER_CHORES, or a class not on that Chore's BUTLER_CHORE_CLASSES allow-list, is rejected naming the offender; setting it replaces the whole default, so restate any built-in entry you want to keep; the default names only docs-drift, so turning the rung on without enabling docs-drift in BUTLER_CHORES requires overriding this to name an enabled Chore instead
            #     patchClasses = "docs-drift=stale-reference";
            #     # host limit on the files a patch candidate's diff may touch (ADR 0057); checked only when BUTLER_MAX_PATCHES_PER_DAY > 0
            #     patchMaxFiles = 3;
            #     # host limit on changed lines (added plus removed, across the whole diff) a patch candidate may carry (ADR 0057); checked only when BUTLER_MAX_PATCHES_PER_DAY > 0
            #     patchMaxLines = 20;
            #     # comma-separated globs (doublestar semantics: `**` any depth, `*` one path segment, so `*.md` matches only root-level Markdown) matched against every path in a patch candidate's diff (ADR 0057); a path is admitted only when it matches at least one plain entry and no `!`-prefixed (deny) entry; setting it replaces the whole default, so restate any built-in deny entry you want to keep; the built-in deny set is `docs/adr/**`, `**/CLAUDE.md`, `**/CONTEXT.md`, `**/CONTRIBUTING.md`, `**/AGENTS.md`, `skills/**`, `templates/**`, `fragments/**`, `.github/**`; the four agent-instruction file names are denied at any depth, including the root, while the directory entries stay root-anchored; host-only -- the Box never sees this value; checked only when BUTLER_MAX_PATCHES_PER_DAY > 0; gates what the host applies as a patch, distinct from MERGE_GUARD_PATHS which still gates what merges -- neither knob absorbs the other
            #     patchPaths = "docs/**,*.md,!docs/adr/**,!**/CLAUDE.md,!**/CONTEXT.md,!**/CONTRIBUTING.md,!**/AGENTS.md,!skills/**,!templates/**,!fragments/**,!.github/**";
            #     # host limit on the files (paths named by its dedup/site keys) an auto-promoted butler finding may touch; a finding over it, or naming none, is filed unlabelled even when its class is allow-listed
            #     promotionMaxFiles = 3;
            #     # a Go time.ParseDuration string (no day unit: 30 days is 720h): how long a tuning finding closed as not planned keeps suppressing a refile of the same pattern, keyed `<class>:<target file>:<metric>` (ADR 0062); after it the pattern may be filed again. An open or closed-completed match always suppresses, and code Chores keep permanent suppression. 0 means a not-planned close never suppresses; negative is rejected. Forgejo reports no close reason, so there every closed tuning finding keeps suppressing permanently; host-only -- the Box never sees this value. Validated by the launcher at `spindrift butler` time and by `spindrift doctor`
            #     tuningCooldown = "720h";
            #     # byte cap on the tuning Chore's digest (ADR 0062): over it, evidence is trimmed first, outliers second, and prior findings third, never the aggregate tables; host-only -- the Box never sees this value
            #     tuningDigestBytes = 49152;
            #     # fewest new settled Dispatch Records since the tuning Chore's last sweep before it is due (ADR 0062), alongside its BUTLER_EVERY interval (tuning default 24h); host-only -- the Box never sees this value
            #     tuningMinRecords = 20;
            #     # per-row sample size n under which the tuning Chore's digest marks a row thin (ADR 0062); host-only -- the Box never sees this value
            #     tuningMinSample = 15;
            #   };
            #   continuous = {
            #     # when enabled, dispatch runs as a long-running slot-refill loop instead of a single wave (#527): as each Box finishes, the launcher re-discovers the queue and refills the freed slot when the image-freshness probe (#526) reports fresh; a rebuild-needed result stops refilling, lets in-flight Boxes finish, and exits with the new documented code (see the exit-code table in docs/reference.md's Dispatch exit codes section). Off by default; applies to queue discovery only — ISSUE_NUMBER-claimed and selective dispatch ignore it. DEPRECATED: superseded by the daemon (apps.daemon, nix run .#daemon), which holds the pool as one single-Box launcher invocation per slot, each pinned to its own fetched revision, instead of one long-lived launcher process doing all the pool-holding itself (#3547); not removed — it stays available for operators who want no daemon at all
            #     enable = false;
            #   };
            #   # flake app attribute the daemon re-invokes for each child Dispatch, pinned to the fetched revision -- the Consumer's own CLI app, e.g. .# or .#dogfood-bwrap; read by the daemon only, the launcher itself ignores it
            #   daemonApp = ".#";
            #   # daily local-time span the daemon is allowed to start a new Box, as 'HH:MM-HH:MM IANA-zone', e.g. '22:00-06:00 Europe/London'; an end before the start wraps past midnight; empty (default) means always awake; gates only starting a Box -- one already running finishes regardless; the zone is explicit and never inherited from the host; `spindrift butler` also reads its zone, to decide the local day its own budget knobs (e.g. BUTLER_MAX_SWEEPS_PER_DAY) reset in
            #   daemonAwakeWindow = "";
            #   # pool-wide unclassified failures within DAEMON_BREAKER_WINDOW that trip the circuit breaker and halt the whole daemon; a positive integer, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it
            #   daemonBreakerThreshold = 5;
            #   # trailing window the circuit breaker counts DAEMON_BREAKER_THRESHOLD unclassified failures within; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it
            #   daemonBreakerWindow = "15m";
            #   # wait a slot backs off for after an unclassified child failure before refilling itself; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it
            #   daemonFailureBackoff = "1m";
            #   # ceiling the jam gate's doubling wait reaches, starting from DAEMON_IDLE_FLOOR, for a tracker-probed kind (dispatch, research); for an exit-driven kind (a tracker kind whose knobs the daemon can't read) it is the ceiling of the whole per-kind no-work backoff, and the butler's ceiling when a not-due child reports no next_due; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it
            #   daemonIdleCap = "30m";
            #   # the jam gate's first wait: when a tracker-probed kind (dispatch, research) has open issues but none dispatchable, the wait before the daemon's first re-check, which is also the poll slice size while riding out the jam; each further consecutive check doubles the wait up to DAEMON_IDLE_CAP, and a kind whose child keeps exiting 3 then waits DAEMON_IDLE_CAP between checks; a kind with no tracker Demand probe (a tracker kind whose knobs the daemon can't read) is exit-driven and uses this as its whole no-work backoff instead; the butler sleeps until its next Chore is due (the next_due its last not-due child reported) and uses this only as the fallback backoff when that child reports none (a Chore held by a claim with no recorded claimant has no instant that lifts it, so it reports none and, when it is the only not-due Chore, the butler falls back too); a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it
            #   daemonIdleFloor = "5m";
            #   # overrides every tracker's default Demand probe interval, the pause between the daemon's cheap ready-issue counts that start slots from tracker demand (blank keeps the per-tracker defaults: each tracker adapter declares its own, local 20s, forgejo 3m, github 60s, jira 5m); an override must be at least 1s; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it
            #   daemonProbeInterval = "";
            #   # flake app attribute of the daemon itself, which the daemon evaluates at each fetched tip to notice its own build changed and halt -- distinct from DAEMON_APP, the child Dispatch app; a Consumer that re-exports the daemon under another attribute name (e.g. .#dogfood-bwrap-daemon) must set this to match; read by the daemon only, the launcher itself ignores it
            #   daemonSelfApp = ".#daemon";
            #   markers = {
            #     # caps formatting-only retries per marker: the Driver's session is resumed with a nudge when the SPINDRIFT_OUTCOME line was rejected or missing, and the review pass's VERDICT line is restated (a fresh reviewer invocation whose prompt carries the review's final message, not a resumed session) only when that final text carried a rejected verdict line (a missing verdict is never restated); 0 disables the retries, so a rejected or missing outcome line goes straight to the backstop and a rejected verdict line to the no-verdict terminal land
            #     formatRetries = 2;
            #   };
            #   # caps the wave size; 0 means uncapped
            #   maxJobs = 0;
            #   # maximum concurrent agent containers
            #   maxParallel = 3;
            #   # declared ## Touches overlap policy: defer (hold a Dispatchable issue whose declared touch-set intersects an InProgress issue's, retrying once the collider completes), off (disable the check)
            #   overlapGate = "defer";
            #   # the count of running research Dispatches below which a starting daemon slot tries research before work, out of MAX_PARALLEL's pool -- an ordering preference, not a held seat: it never preempts a running child, and the slot is offered to work whenever research cannot start at that moment (nothing queued, rate-limit paused, jam-gated, or its Start budget spent; a stale research count is re-probed first), and either kind bursts into the whole pool when the other has backed off into an empty result; 0 is work-first with research on the leftovers, and a value equal to MAX_PARALLEL is research-first; read by the daemon only, the launcher itself ignores it, and inert when the daemon is restricted to one kind by its positional verb; must not exceed MAX_PARALLEL, which the daemon rejects at startup. Not a tuned final answer -- issue #3541 put the final default out of scope
            #   researchReservation = 1;
            #   retry = {
            #     # jitter seconds added to 429 hold duration to spread re-dispatch
            #     holdJitter = 5;
            #     # fix-agent passes when CI is genuinely red before marking agent-failed; 0 disables self-healing
            #     maxFix = 3;
            #     # rebase-and-retry passes when a green PR conflicts with the base after a sibling merge; 0 disables rebase retries
            #     maxRebase = 3;
            #     # queue-mode `spindrift recover` (no issue number) gives up with one comment after this many attempts per agent-failed issue and outbox bundle; `--include-stranded` parks an issue on agent-failed with one comment on its strand that reaches this count, releasing each earlier strand; between attempts or releases the issue waits TRANSIENT_BACKOFF_SECS times its count; a hand-run `spindrift recover <n>` ignores the bound
            #     maxRecover = 3;
            #     # base backoff seconds per retry for 529/overloaded and network transients
            #     transientBackoff = 30;
            #     # max retries for transient exits (529/network backoff; consecutive 429 holds)
            #     transientMax = 3;
            #   };
            #   security = {
            #     # caps the tokens (input, output, cache-read and cache-creation) completed security runs spend per day, as a backstop (ADR 0083); gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every source enabled in SECURITY_SOURCES (a source dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset); 0 means no limit
            #     dailyTokenCeiling = 0;
            #     # caps security findings filed per day (ADR 0083); gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every source enabled in SECURITY_SOURCES (a source dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset); 0 means no limit
            #     maxFindingsPerDay = 10;
            #     # caps findings one security run may file (ADR 0083), as BUTLER_MAX_FINDINGS_PER_SWEEP does for a butler run: the Box's prompt names the cap, the Signal socket refuses findings past it, and settle drops any that still arrive past it, recording them as `dropped` in the Ledger; a run does not start while fewer than this many remain in the day's SECURITY_MAX_FINDINGS_PER_DAY budget; 0 removes only the per-sweep cap; this value must not exceed SECURITY_MAX_FINDINGS_PER_DAY when that is non-zero
            #     maxFindingsPerSweep = 5;
            #     # caps security findings auto-promoted to the work dispatch label per day (ADR 0083), counted apart from BUTLER_MAX_PROMOTIONS_PER_DAY; as there, 0 means promotion is off (the default), so enabling a source alone never promotes; a finding is promoted only when its class is on SECURITY_SOURCE_CLASSES for its source, it touches no more than BUTLER_PROMOTION_MAX_FILES files, the in-Box reviewer agreed, and this budget has room; any other finding is filed without the label; not a start gate -- a spent promotion budget still lets runs start and file
            #     maxPromotionsPerDay = 0;
            #     # caps security runs started per day (ADR 0083); gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every source enabled in SECURITY_SOURCES (a source dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset); 0 means no limit
            #     maxSweepsPerDay = 8;
            #     # the lowest alert severity a Security source considers (ADR 0083): one of `critical`, `high`, `medium` or `low`, and an alert ranked below it is never rendered, cited or filed, nor does it make its source due; empty (the default) considers every severity, including an alert the forge gives none. Any other value is rejected naming it -- checked at `spindrift security` and daemon startup whenever SECURITY_SOURCES enables a source
            #     severityFloor = "";
            #     # space-separated `<severity>=<label>` entries mapping the forge's alert severity to the priority label the host puts on a finding of that severity, promoted or advise-only (ADR 0083, ADR 0040); a finding covering several alerts takes the label of the highest severity among them, and a severity with no entry (the default leaves `medium`, `low` and an unreported severity unmapped) adds none. Each severity is one of `critical`, `high`, `medium` or `low`, named at most once, and each label one of `agent-priority-critical`, `agent-priority-high` or `agent-priority-low`; an entry that is not is rejected naming it -- checked at `spindrift security` and daemon startup whenever SECURITY_SOURCES enables a source. Setting it replaces the whole default, so restate any entry you want to keep; empty files no priority label. The severity is the forge's own, never the Box's
            #     severityPriorities = "critical=agent-priority-critical high=agent-priority-high";
            #     # space-separated `<source>=<class>[,<class>...]` entries, each Security source's host-side allow-list of finding classes (ADR 0083), the same grammar as BUTLER_CHORE_CLASSES; the auto-promotion trust gate -- still only acts when SECURITY_MAX_PROMOTIONS_PER_DAY > 0; the default allows `dependency-bump` for `dependency` and nothing for `code`, which an Operator may extend with `code-fix`; a class that has nothing for a worker to act on (`no-patch` and `other` for `dependency`; `false-positive` and `other` for `code`, since the host never dismisses an alert) never promotes, and an entry naming one is rejected naming the class, as is a class outside the source's closed class list and a source that is not a built-in; setting it replaces the whole default, so restate any entry you want to keep; each class must be a lowercase slug -- lowercase letters, digits, and '-', not starting with '-', at most 40 characters; a finding promotes only with the in-Box reviewer's concurrence and within BUTLER_PROMOTION_MAX_FILES files, the repo path it names as its dedup term (the manifest for `dependency`, the source file for `code`) -- checked at `spindrift security` and daemon startup whenever SECURITY_SOURCES enables a source
            #     sourceClasses = "dependency=dependency-bump";
            #     # space-separated list of Security sources this Consumer opts into (ADR 0083); empty (default) enables none, and the security kind is then not drawn. The built-in catalog is `dependency` and `code`, enabled independently; a Consumer cannot declare a source, so daemon startup refuses any other name. Each name may appear only once, a duplicate is rejected
            #     sources = "";
            #   };
            # };
            # forge = {
            #   # host path to the bare Accumulation repo (ADR 0033), mounted read-only into the Box and landed into host-side; when CODE_FORGE=local, defaults to .spindrift/accum.git under the launcher's working directory (auto-created and seeded) and an explicit value still overrides it; unused otherwise
            #   accumulationRepoDir = "";
            #   # code-landing backend: github (open PR, watch CI, merge), git (push-only to CODE_FORGE_REMOTE_URL; no PR, CI-watch, or merge gate), local (host-mediated landing onto the Accumulation repo's Integration branch by rebase and fast-forward, never a merge commit; no PR, CI-watch, or network; ADR 0033, issue #1889), forgejo (open PR, watch CI, merge under MERGE_MODE on a Forgejo/Gitea instance through the forgejo Connector, with FORGEJO_TOKEN authorizing Connector requests and git; ADR 0038), or the name of a registered third-party forge Connector whose row declares a Git remote
            #   backend = "github";
            #   # how the Box reaches the Code Forge and Issue Tracker: read-only is the only value, and the default. The Box holds no write token and the launcher host-mediates every write (issue #1914), so it is a third axis orthogonal to CODE_FORGE and ISSUE_TRACKER. It is coherence-checked against the selected forge/tracker's registry capability bits at nix build (Consumer eval) time (issue #2526) — permitted only when the selected forge implements bundle-relay (and host-side draft-PR-create when it has pull requests) and the selected tracker implements host-posted comments, otherwise the build throws naming the missing seam; local, github, and forgejo backends satisfy both sides of the check today, the plain git forge satisfies the forge side by bundle relay alone (issue #6898), and the jira tracker satisfies the tracker side when paired with a github, forgejo, or git forge (issues #6355, #6898) (ADR extending 0032/0033 to github, docs/adr/0034-host-mediated-github-forge-and-issue-access.md); the launcher's own startup gate backstops a runtime override of the backends past what nix already validated. The read-write value was removed in issue #6901: setting it fails at build time, at launch, and in spindrift doctor; see MIGRATING.md
            #   boxAccess = "read-only";
            #   # path to a file the github row's credential source re-reads at each use (the last good token is kept when a read fails or finds it empty) — lets an external minter (e.g. a workflow step re-minting a GitHub App installation token, keeping the App private key in the workflow rather than the launcher) keep the credential fresh across a run that outlives the token's ~1h lifetime (#1027); empty (default) leaves the credential static for the whole run
            #   ghTokenRefreshFile = "";
            #   # when enabled, bot-only review threads (every live comment from an automated reviewer) are read into PR_REVIEW_TEXT under a bot-only heading label instead of dropped (ADR 0082). Off by default: automated reviewers' threads stay dropped. Requires PR_REVIEW_FEEDBACK and a CODE_FORGE whose row is prReviewBotCapable (github only today); mkHarness rejects any other forge
            #   prReviewBotFeedback = false;
            #   # when enabled, a Dispatch whose issue has an open agent PR reads that PR's unresolved review threads and review summaries once and hands them to the Box as PR_REVIEW_TEXT (ADR 0080). Off by default: no review reads. Requires a CODE_FORGE whose row is prReviewCapable (github and forgejo today; Forgejo needs v15 or later, see the PR review feedback section of the reference for its caveats); mkHarness rejects any other forge
            #   prReviewFeedback = false;
            #   # plain git remote URL to clone from and push to (self-hosted git, gitea, GitLab-without-MRs, a bare server repo); required when CODE_FORGE=git, unused otherwise; under read-only the Box never uses it to reach the remote, the host does (issue #6898)
            #   remoteURL = "";
            #   # target repository the agents work on; required unless CODE_FORGE and ISSUE_TRACKER are both local and no ISSUE_ROUTE is set
            #   repoSlug = "owner/repo";
            # };
            # git = {
            #   # default branch agent PRs merge into
            #   baseBranch = "main";
            #   # prefix for agent-cut branches
            #   branchPrefix = "agent/issue-";
            #   merge = {
            #     # comma-separated globs matched against every changed path (added, modified, deleted); a hit downgrades the merge to manual regardless of MERGE_MODE and posts a PR comment naming the match; empty disables the guard (github and forgejo Code Forge merge paths only)
            #     guardPaths = ".github/**,.forgejo/**,**/CLAUDE.md,**/AGENTS.md,.claude/**,.opencode/**,.pi/**,spindrift-connector-routes.json";
            #     # how the final integration commits land on green: merge (merge commit), squash, or rebase; the github and forgejo Connectors merge by rebase only and refuse merge or squash at launch (github and forgejo Code Forge merge paths only)
            #     method = "rebase";
            #     # post-green merge policy: immediate (merge on green), auto (enqueue the forge's native auto-merge on github or forgejo; github needs Allow auto-merge enabled, forgejo needs rebase merges allowed), manual (leave PR open for human approval)
            #     policy = "manual";
            #     # seconds between merge-gate poll iterations; not a rate-limit lever — the gate is one strictly-serialized single-point GraphQL query at a time, only while a PR is actively landing (the cadence-sensitive pollers are the knobless continuous refill ticker and the daemon's Demand probe, overridden by DAEMON_PROBE_INTERVAL), and the interval is reused as four fixed-call-count delays (SUCCESS confirm, check-registration window, merge-blocked retry, fix-pass confirm) that stretch with it for zero rate-limit benefit — see docs/reference.md before bumping (issue #3249)
            #     pollInterval = 30;
            #     # total seconds to wait for CI green before abandoning the merge attempt
            #     pollTimeout = 3600;
            #     # when enabled, the launcher proactively rebases a green PR that is behind its base (no textual conflict) before merging and re-waits for CI on the rebased tree, drawing on MAX_REBASE_ATTEMPTS for its budget (ADR 0026). Off by default: a green-but-behind PR merges as-is, relying on its green CI as the landing gate — this trades the rare cross-PR semantic break ADR 0026 guarded against (two individually-green PRs that break combined) for the throughput of parallel landings that never wait on an extra rebase+CI cycle. WARNING: enabling this on a highly-parallelized fleet without a merge queue in front of the branch invites near-constant rebase+re-CI thrashing (each landing leaves the others behind again), burning CI minutes and tokens — see the Stale-base preflight docs
            #     preflightStaleBase = false;
            #     # how a behind branch is brought current before landing: rebase (linear history) or merge (merge the base in); governs both the preflight-stale-base proactive sync and the reactive on-conflict sync during an immediate merge (github Code Forge PR-landing path only)
            #     syncMethod = "rebase";
            #   };
            #   user = {
            #     # commit identity email; falls back to host git config user.email
            #     email = "";
            #     # commit identity name; falls back to host git config user.name
            #     name = "";
            #   };
            # };
            # infra = {
            #   devShell = {
            #     # which devShell to enter; lets a Target expose a lean headless ci shell distinct from a heavy interactive default
            #     name = "default";
            #     # seconds before the devShell probe is abandoned and the baked toolchain is used
            #     probeTimeout = 300;
            #   };
            #   limits = {
            #     # max memory per agent Box: hard --memory cap under OCI; under bwrap, a per-Box cgroup v2 memory.max when the host delegates a writable cgroup subtree, else best-effort (warns and proceeds uncapped -- ADR 0042); empty string disables the limit
            #     memory = "5g";
            #     # max processes per agent Box: hard --pids-limit cap under OCI; under bwrap, a per-Box cgroup v2 pids.max when delegation is available, else best-effort (warns and proceeds uncapped -- ADR 0042); empty string disables the limit
            #     pids = "2048";
            #   };
            #   network = {
            #     # when non-empty, forces bwrap's network-namespace isolation on (pasta-backed since issue #2666, no longer DNS-breaking); redundant with the new isolate-by-default posture unless paired with NETWORK_MODE=host, which nix eval already rejects -- see network.mode
            #     bwrapUnshare = false;
            #     # Box network posture, rendered per runtime/OCI backend into the right flag/syntax: 'open' (default) isolates bwrap into its own network namespace behind a hardened pasta helper -- working egress, host loopback blocked, podman-rootless parity (issue #2666) -- while applying no flag on OCI (unchanged there, the runtime's own default network); 'host' is a bwrap-only opt-out that deliberately restores the pre-#2666 shared-host-netns posture (no OCI rendering -- falls through to the same no-flag default 'open' renders there, a harmless no-op); 'no-host-loopback' keeps internet egress while denying host-loopback on podman (renders pasta, no --map-gw); on docker/nerdctl it renders their own default bridge network, an inert-but-correct render that does not yet deny host-loopback there -- unsupported on runtime=bwrap (no rendering distinct from the new isolated-by-default 'open' -- throws at eval); 'none' is fully offline, documented test-only since a Driver can't reach its Provider under it. Mutually exclusive at eval time with the raw PODMAN_NETWORK/BWRAP_UNSHARE_NET escape-hatch knobs (network.podman/network.bwrapUnshare) -- setting both throws, there is no precedence rule
            #     mode = "open";
            #     # --network value for podman run; empty applies no flag (podman NAT default); set to 'pasta' to restrict egress
            #     podman = "";
            #   };
            #   nix = {
            #     # a flake attribute (e.g. `checks-inbox`) the bwrap runner builds on the host, at the rev the launcher was built from (the rev a Daemon pinned; never HEAD), rooting its derivation and its direct input derivations under the generation, while preparing a cold closure generation with nix-in-box and before writing its nix-var snapshot, so every Box of that generation sees those outputs as valid paths in its store (ADR 0042); it skips while any Box on the checkout is live, so under a busy pool it mostly does not run; a cold start it does run on pays a host eval of the attribute (about 65 s for `checks-inbox`) unless a marker records the rev as built; a failed build warns and the Box still dispatches; empty disables it; bwrap only
            #     hostPrebuild = "";
            #   };
            #   # path to a TOML routes file declaring registry routes (ADR 0045); each route binds match-host and serves the whole matched host under its prefix -- host-rooted serving (ADR 0047) is the only serving model there is: the route forwards the verbatim remaining path onto the upstream origin, and its requests are checked unconditionally against a path-set the launcher derives host-side from the Target repo's own committed registry config at dispatch time -- a request outside that derived set is answered 403 naming the policy and the route's path-set, before any upstream dial and with no credential attached, and there is no off switch: allow (below) is the only recourse for a path shape the derived set misses; a route therefore needs a snapshot of the Target repo's committed config to derive from, and the launch fails naming the route when none is available -- under CODE_FORGE=local that snapshot is the bare Accumulation repo's own BASE_BRANCH ref (ADR 0033), read host-side before any Box starts -- never a checkout around the launcher's cwd, so a dirty or unpushed working tree can neither widen nor narrow the derived set; under every other Code Forge it is a Target-repo checkout resolved from the launcher's cwd and positively identified against the forge's own remote (ADR 0047 #3310), optional auth-scheme (bearer default; basic and header:<Name>), optional upstream-origin (an absolute http(s) origin -- scheme://host with an optional port, no path, no query or fragment, and no userinfo, rejected at parse time otherwise with an error naming the route -- that overrides the origin the launcher would otherwise derive from the Target repo's committed config; it covers the two things that committed config cannot always supply on its own: a non-default scheme or an explicit port, and a host serving only ecosystems with no committed in-tree config to derive an origin from at all; a declared origin replaces the derived origin only, never the derived path-set, so a route on a host the Target repo does declare a registry on still enforces exactly what was derived for it; a route declaring upstream-origin for a host the Target repo declares nothing on resolves on the strength of that key alone, enforcing exactly its own allow plus its own declared paths -- which is the empty set, and therefore default-deny, when it declares none -- ADR 0047 #3261), one optional [routes.ecosystems.<name>] block per ecosystem this route serves, <name> an ecosystem spindrift knows -- an unknown name is rejected at parse time with an error naming the route and the name (ADR 0048 #3405); every block accepts the one typed key every ecosystem Strategy shares, path, which must be an absolute path with a leading slash and no '.', '..', or empty segment -- any trailing slash is stripped rather than rejected (so '/dl/' is stored as '/dl') -- and must not be the bare root '/' (nor '//', which strips to it) or contain whitespace, a dollar sign, a backtick, a backslash, a '?', a '#', a comma, a '|', or a non-printable character, rejected otherwise with an error naming the route; beyond path, the ecosystem's own Strategy validates any further key its block accepts, cargo's registries being the one such key today: names of the Target repo's [registries.NAME] entries this route serves, each restricted to letters, digits, '-', and '_'; cargo binds to a named registry through source replacement rendered into the Box's $CARGO_HOME/config.toml, keyed off the repo's own un-rewritten .cargo/config.toml -- not a rewrite of that file -- so when registries lists one or more names it restricts which of the repo's declared registries get a replacement stanza on this route, and when it is absent or empty (registries = []) every declared registry whose index host matches this route does; the CARGO_REGISTRIES_<PROXY-SOURCE-NAME>_TOKEN placeholder this produces is keyed to cargo's own replacement source name, not the repo's registry name, since cargo binds credential lookups to the replacement source once a source is replaced -- ADR 0044 #3201 amendment; when the repo's own .cargo/config.toml already claims a declared registry's index URL under its own [source.NAME], the render reuses that name instead of minting spindrift-upstream-<name> so the stanzas merge rather than colliding, and on a repo that also replaces crates-io with that source, a plain crates-io fetch chains crates-io -> that named source -> this route, so the crates-io route's own prefix may see no traffic and this route's credential and enforcement policy govern those fetches -- ADR 0044 #3248 amendment; gradle derives its path-set from the literal maven { url ... } repository URLs in the Target repo's committed settings.gradle(.kts) and build.gradle(.kts) (root and subprojects), so a route on such a host needs no gradle block nor upstream-origin; a declared gradle path is the fallback for URLs the parser cannot read literally (variables, properties, interpolation) and adds its own subtree; Config Binding's init script still redirects every repository onto the one declared path, so omitting gradle's block leaves that redirection inert -- no repository redirection, the build falls back to its own repositories -- while under Intercept Binding no redirection is needed; go has no committed in-tree config to derive a path from -- a go.mod names no registry host -- so an operator declares go's path in its block directly; the declared path joins the route's enforced path-set as operator-owned policy, and when present GOPROXY is bound to the Forwarder URL carrying that full path; omitting go's block leaves it unbound through that route entirely -- no GOPROXY export at all, so go falls back to its own default public proxy rather than to a bare-root URL that was never declared for it), optional allow (empty in the happy path; a list of extra path patterns that extend a route's derived enforced path-set for a path shape the Target repo's own committed config doesn't expose -- e.g. an Artifactory-style sibling download endpoint -- ADR 0047 #3258; each pattern is validated at parse time and must already be in canonical absolute-path form -- a leading slash, no trailing slash, no '.' or '..' segment, and no '?' or '#' -- rejected otherwise with an error naming the route and the offending pattern; the bare root pattern '/' is rejected too, since it would blanket-authorize the whole host, exactly the off switch this key must never be; a request matching an allow pattern forwards with the route's credential exactly like a request matching a derived path, the same 403-or-forward check and code path; allow widens a derived route's enforced set, never a way to disable or narrow enforcement -- there is no enforce = false and this key doesn't add one -- except that on a path-set = 'declared' route the allow prefixes replace the derived set instead, still with no enforce = false), optional path-set ('derived' by default, the same as absent; 'declared' marks a Declared-path route -- a route for an ecosystem with no Ecosystem Strategy, whose path-set is exactly its own non-empty allow prefixes, which the Target repo's committed config never widens -- under Intercept it may pin a host that config names a registry on, its allow prefixes then replacing the derived set rather than adding to it; its upstream is upstream-origin when set, else https://<match-host>; rejected at parse time unless the file's top-level binding is 'intercept' (ADR 0079), and when it carries a [routes.ecosystems.<name>] block; a hand-declared path-set is likely broader than a derived one, and doctor cannot check a declared path-set for drift, though on a Strategy-derived host its row lists the derived subtrees the pin leaves out), and an optional credential source reference (exactly one when present; an absent credential key leaves that route unauthenticated, a plain pass-through) -- a match-host and a credential alone are a complete route; the file carries credential source REFERENCES (env var names, file paths), never secret values; the inbound Authorization header is stripped from every proxied request before any route credential is attached (ADR 0047); unset disables the registry proxy entirely; this is the only declaration surface for registry routes; the proxy routes strictly by a per-route path prefix slugged from each route's match-host -- a request under no known prefix is refused before any upstream is dialed
            #   registryProxyRoutesFile = "";
            # };
            # issues = {
            #   forgejo = {
            #     # Forgejo/Gitea instance base URL, defaulting to Codeberg; used when ISSUE_TRACKER=forgejo or CODE_FORGE=forgejo; must be the origin of the server's `ROOT_URL`, not an internal alias
            #     baseURL = "https://codeberg.org";
            #   };
            #   jira = {
            #     # Jira site base URL (e.g. https://yourcompany.atlassian.net); required when ISSUE_TRACKER=jira
            #     baseURL = "";
            #     # selects the jira Connector's API dialect: cloud (the default) uses Jira Cloud's search APIs; server keeps Server/Data Center's v2 /search; a Server/Data Center site must set server
            #     deployment = "cloud";
            #     # Basic-auth identity the jira Connector's backend row pairs with JIRA_TOKEN: the Jira Cloud account email (Server/Data Center: the username); host-only, never reaches the Box
            #     email = "";
            #     # DEPRECATED no-op: Jira comments always reach the prompt (the last 10, attributed, through the adapter's comment lister) whether or not this is set. Kept so existing configs still evaluate; will be removed
            #     includeComments = false;
            #     # Jira issue type host-side issue filing (PostIssue) creates findings as; it must exist on the project
            #     issueType = "Task";
            #     # how the work lifecycle is kept on Jira: hybrid (the default) moves issues through the JIRA_STATUS_MAPPING statuses and falls back to swapping lifecycle labels for a state that is unmapped or whose transition is unavailable, and reads and the claim check also match the labels; status makes the mapped status the whole work state, so every work state (dispatchable, inProgress, complete, failed, ambiguous) must be mapped, no lifecycle label is ever applied (stale ones are still stripped), and an unavailable transition is commented on the issue and settles as transition-refused. Research states stay on labels in both modes
            #     lifecycle = "hybrid";
            #     # Jira project key issues are read from (e.g. ENG); required when ISSUE_TRACKER=jira
            #     projectKey = "";
            #     # JSON object mapping dispatch states (dispatchable, inProgress, complete, failed, ambiguous) to native Jira status names, e.g. {'inProgress':'In Progress'}, where a value may instead be a {'status':'Done','resolution':'Done'} object whose resolution is sent with the transition; TransitionState performs the matching workflow transition, falling back to swapping the matching lifecycle label when a state is unmapped or its transition is blocked by the project's workflow (JIRA_LIFECYCLE=hybrid only; JIRA_LIFECYCLE=status requires every work state mapped and never falls back); only failed and ambiguous may share a status
            #     statusMapping = "";
            #   };
            #   labels = {
            #     # label the launcher swaps on when CI reaches green (agent is done; merge is separate)
            #     complete = "agent-complete";
            #     # issues carrying this label are dispatchable (the launch button)
            #     dispatch = "ready-for-agent";
            #     # label swapped on when the agent box failed or blocked, or its PR could not land
            #     failed = "agent-failed";
            #     # label swapped on from LABEL when an issue enters the queue
            #     inProgress = "agent-in-progress";
            #   };
            #   # directory scanned for issue files when ISSUE_TRACKER=local; keep it git-ignored so breakout issues stay private
            #   localDir = ".spindrift/issues";
            #   # when enabled and ISSUE_TRACKER=local, the PR body includes a non-auto-closing `Local-issue: <slug>` breadcrumb; default off keeps the private local ticket slug out of the PR body entirely (ISSUE_TRACKER=github is unaffected -- `Closes #ISSUE_NUMBER` stays either way)
            #   localReference = false;
            #   research = {
            #     # JSON array of research verdict objects [{verdict,label,description}], order preserved, defining the research dispatch's verdict vocabulary and each verdict's terminal label (ADR 0022); empty (default) uses the built-in three, with no behavior change (see lib/research-verdicts.nix's defaultVerdicts for the built-in three and their labels). The launcher validates the posted verdict against this set and applies the mapped label on Settle; the research prompt's verdict contract is rendered from it at build time, and the Box renders the same markers at prompt assembly from the forwarded value, so a prompt-dir override that keeps them sees the configured set
            #     verdicts = "";
            #   };
            #   # narrows this instance's slice of the tracker scope (ADR 0075): comma-joined kind=value pairs that must all match, e.g. label=orders-api; the flake option takes the same pairs as an attrset keyed by kind. Each kind must be one the configured ISSUE_TRACKER declares (lib/backends/<name>.nix routeKinds). Empty means no narrowing
            #   route = { };
            #   # IssueTracker backend (ADR 0013): github (through the github Connector, default), local (private Markdown + YAML frontmatter files; see LOCAL_ISSUES_DIR), jira (through the jira Connector, registered in spindrift.connectorData; see JIRA_BASE_URL/JIRA_PROJECT_KEY), forgejo (through the forgejo Connector; Codeberg default via FORGEJO_BASE_URL; see FORGEJO_BASE_URL/FORGEJO_TOKEN), or the name of a registered third-party tracker Connector; the Code Forge (PR/CI/merge) is selected independently by CODE_FORGE
            #   tracker = "github";
            # };
            # END GENERATED SETTINGS EXAMPLE
          };

          # `nix develop` (or `direnv allow` with .envrc) puts the spindrift CLI
          # on PATH. Set forge.repoSlug above, then copy harness.env.example to
          # harness.env and fill in GH_TOKEN and agent auth before the first
          # dispatch.
          devShells.default = pkgs.mkShell {
            packages = [ config.packages.spindrift ];
          };
        };
    };
}
