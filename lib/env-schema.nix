# Registry of every runtime env knob. Generators in lib/mkHarness.nix and
# lib/flakeModule.nix derive all per-knob output from these entries, so one new
# entry reaches the preambles, flake options, entrypoint defaults, BOX_ENV_VARS,
# and harness.env.example with no further edit. Field semantics live with their
# consumers: lib/renderers.nix, lib/nixpath.nix, lib/preambles.nix,
# nix/checks/schema-drift.nix. A registry row may also carry its own `knobs`
# (entries in this shape), which lib/row-knobs.nix folds in; two declarations
# of one env name, or of one key, fail at eval time (ADR 0068 decision 2).
let
  backends = import ./backends/default.nix;
  # Shared by the three butler daily budget knobs below (ADR 0056).
  butlerBudgetGateClause = "gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every Chore enabled in BUTLER_CHORES (a Chore dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset)";
  # Shared by the security daily budget knobs below (ADR 0083).
  securityBudgetGateClause = "gates only starting a run, never stopping one; totals are walked from today's Ledger commits across every source enabled in SECURITY_SOURCES (a source dropped from the list stops counting), over a day that runs midnight to midnight in DAEMON_AWAKE_WINDOW's zone (UTC when unset)";
  # Shared by the four subagent model knobs; mirrors docs/reference.md.
  imageTimeRosterClause =
    subject:
    "baked into the image's AGENTS_JSON_TEMPLATE at eval time, so a change needs a Consumer config change and a rebuild (spindrift build); a dispatch-time value neither retiers, adds, nor drops the ${subject}";
  # Only scout/filer/worker carry a prompt-fragment presence signal
  # (resolveAgentPresenceSignals); the reviewer has none.
  imageTimeModelClause =
    name:
    "Image-time only: ${imageTimeRosterClause "${name} subagent"}, though on an image with no loaded input document it still steers which subagent prompt fragments render, so the two can disagree.";
  # Single source of the built-in Chore catalog (issue #3991).
  choreCatalog = import ./chore-catalog.nix;
  securitySourceCatalog = import ./security-source-catalog.nix;
  withRowKnobs =
    shared:
    (import ./row-knobs.nix).fold {
      inherit shared;
      registries = import ./row-knob-registries.nix;
      sharedSource = "lib/env-schema.nix";
    };
in
withRowKnobs {
  label = {
    env = "LABEL";
    group = "issues";
    flag = "dispatch-label";
    default = "ready-for-agent";
    doc = "issues carrying this label are dispatchable (the launch button)";
    flakeOption = true;
    nixSubPath = "labels.dispatch";
    boxEnv = false;
  };
  issueRoute = {
    env = "ISSUE_ROUTE";
    group = "issues";
    default = "";
    doc = "narrows this instance's slice of the tracker scope (ADR 0075): comma-joined kind=value pairs that must all match, e.g. label=orders-api; the flake option takes the same pairs as an attrset keyed by kind. Each kind must be one the configured ISSUE_TRACKER declares (lib/backends/<name>.nix routeKinds). Empty means no narrowing";
    flakeOption = true;
    # A Consumer sets an attrset of kind -> value (lib/flakeModule.nix types it,
    # lib/issue-route.nix renders it), though the env value stays a string.
    attrsOfStrings = true;
    # Baked by the Consumer's flake only: a per-invocation flag would override
    # the slice the Consumer scoped this instance to. The row stays a knob
    # (flake option, document setting, default) with no CLI flag.
    noFlag = true;
    # New after the legacy settings.<section> snapshot froze (lib/legacy-settings-section.nix).
    legacySettingsExempt = true;
    nixSubPath = "route";
    boxEnv = false;
  };
  issueTracker = {
    env = "ISSUE_TRACKER";
    group = "issues";
    flag = "tracker";
    default = "github";
    doc = "IssueTracker backend (ADR 0013): github (through the github Connector, default), local (private Markdown + YAML frontmatter files; see LOCAL_ISSUES_DIR), jira (through the jira Connector, registered in spindrift.connectorData; see JIRA_BASE_URL/JIRA_PROJECT_KEY), forgejo (through the forgejo Connector; Codeberg default via FORGEJO_BASE_URL; see FORGEJO_BASE_URL/FORGEJO_TOKEN), or the name of a registered third-party tracker Connector; the Code Forge (PR/CI/merge) is selected independently by CODE_FORGE";
    choices = map (r: r.name) (builtins.filter (r: r.validAsTracker or false) backends);
    flakeOption = true;
    nixSubPath = "tracker";
    # Forwarded into the Box (issue #1429): lib/fragments.nix's PR-body
    # reference gates pick their case from the tracker. The launcher reads it
    # directly too, so no boxEnvOnly.
    boxEnv = true;
  };
  baseBranch = {
    env = "BASE_BRANCH";
    group = "git";
    default = "main";
    doc = "default branch agent PRs merge into";
    flakeOption = true;
    boxEnv = true;
  };
  maxParallel = {
    env = "MAX_PARALLEL";
    group = "dispatch";
    default = 3;
    doc = "maximum concurrent agent containers";
    flakeOption = true;
    intKind = "positive";
    boxEnv = false;
  };
  branchPrefix = {
    env = "BRANCH_PREFIX";
    group = "git";
    default = "agent/issue-";
    doc = "prefix for agent-cut branches";
    flakeOption = true;
    boxEnv = true;
  };
  inProgressLabel = {
    env = "IN_PROGRESS_LABEL";
    group = "issues";
    default = "agent-in-progress";
    doc = "label swapped on from LABEL when an issue enters the queue";
    flakeOption = true;
    nixSubPath = "labels.inProgress";
    boxEnv = true;
  };
  failedLabel = {
    env = "FAILED_LABEL";
    group = "issues";
    default = "agent-failed";
    doc = "label swapped on when the agent box failed or blocked, or its PR could not land";
    flakeOption = true;
    nixSubPath = "labels.failed";
    boxEnv = false;
  };
  completeLabel = {
    env = "COMPLETE_LABEL";
    group = "issues";
    default = "agent-complete";
    doc = "label the launcher swaps on when CI reaches green (agent is done; merge is separate)";
    flakeOption = true;
    nixSubPath = "labels.complete";
    boxEnv = true;
  };
  mergeMode = {
    env = "MERGE_MODE";
    group = "git";
    flag = "merge-policy";
    default = "manual";
    doc = "post-green merge policy: immediate (merge on green), auto (enqueue the forge's native auto-merge on github or forgejo; github needs Allow auto-merge enabled, forgejo needs rebase merges allowed), manual (leave PR open for human approval)";
    choices = [
      "immediate"
      "auto"
      "manual"
    ];
    flakeOption = true;
    nixSubPath = "merge.policy";
    boxEnv = false;
  };
  mergeMethod = {
    env = "MERGE_METHOD";
    group = "git";
    default = "rebase";
    doc = "how the final integration commits land on green: merge (merge commit), squash, or rebase; the github and forgejo Connectors merge by rebase only and refuse merge or squash at launch (github and forgejo Code Forge merge paths only)";
    choices = [
      "merge"
      "squash"
      "rebase"
    ];
    flakeOption = true;
    nixSubPath = "merge.method";
    boxEnv = false;
  };
  syncMethod = {
    env = "SYNC_METHOD";
    group = "git";
    default = "rebase";
    doc = "how a behind branch is brought current before landing: rebase (linear history) or merge (merge the base in); governs both the preflight-stale-base proactive sync and the reactive on-conflict sync during an immediate merge (github Code Forge PR-landing path only)";
    choices = [
      "rebase"
      "merge"
    ];
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "merge.syncMethod";
    boxEnv = false;
  };
  mergeGuardPaths = {
    env = "MERGE_GUARD_PATHS";
    group = "git";
    default = ".github/**,.forgejo/**,**/CLAUDE.md,**/AGENTS.md,.claude/**,.opencode/**,.pi/**,spindrift-connector-routes.json";
    doc = "comma-separated globs matched against every changed path (added, modified, deleted); a hit downgrades the merge to manual regardless of MERGE_MODE and posts a PR comment naming the match; empty disables the guard (github and forgejo Code Forge merge paths only)";
    flakeOption = true;
    nixSubPath = "merge.guardPaths";
    emptyDisables = true;
    boxEnv = false;
  };
  effort = {
    env = "EFFORT";
    group = "agents";
    doc = "main/coordinator reasoning-effort level for the agent (zero-rebuild runtime switch); pass-through only, no normalization -- the value must be valid for the active Driver: claude accepts low/medium/high/xhigh/max (appended as --effort <level>), opencode's cross-provider variant selector accepts a provider-specific set (appended as --variant <level>); pi passes the value to --thinking (off/minimal/low/medium/high/xhigh/max); unset emits no argument for any Driver, leaving the Driver's own default effort in place";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "models.effort";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  driverBashTimeoutMs = {
    env = "DRIVER_BASH_TIMEOUT_MS";
    group = "agents";
    doc = "per-call Bash timeout in milliseconds (issue #4409): exported into the Box under the env var names the active Driver's registry entry declares in bashTimeoutEnv (claude: BASH_DEFAULT_TIMEOUT_MS and BASH_MAX_TIMEOUT_MS, the default and maximum a single Bash call may run; opencode: OPENCODE_EXPERIMENTAL_BASH_DEFAULT_TIMEOUT_MS, the default, and spindrift's opencode guard plugin caps a longer model-set per-call timeout at that same value (issue #5381), and, like claude's maximum, leaves a shorter per-call timeout alone); a Driver declaring none ignores it; unset exports nothing and the Driver keeps its own limits (claude: 10-minute maximum; opencode: 2-minute default); a value that is not a positive integer is skipped with a warning in the Box log rather than exported";
    # int-typed with no default, so the type cannot be inferred from `default`.
    kind = "int";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "bashTimeoutMs";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  model = {
    env = "MODEL";
    group = "agents";
    default = "claude-sonnet-5-5";
    doc = "main/coordinator Claude model for the agent (zero-rebuild runtime switch); worker-tier defaults are unaffected";
    flakeOption = true;
    hostConfig = true;
    nixSubPath = "models.default";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  scoutModel = {
    env = "SCOUT_MODEL";
    group = "agents";
    default = "claude-haiku-5-5";
    doc = "scout subagent model tier; empty omits the scout entry from --agents; the flag itself is omitted only when no subagent model is set. ${imageTimeModelClause "scout"} DEPRECATED: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); these per-agent knobs still work but will be removed.";
    flakeOption = true;
    nixSubPath = "models.scout";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  reviewModel = {
    env = "REVIEW_MODEL";
    group = "agents";
    default = "claude-opus-5-5";
    doc = "reviewer subagent model tier; empty omits the reviewer entry from --agents; the flag itself is omitted only when no subagent model is set. Its --agents roster entry, which only the butler keeps (see below), is image-time only: ${imageTimeRosterClause "reviewer entry"}. DEPRECATED as an image-time knob: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); the dispatch-time override below is not deprecated. The code-owned review pass, not an inline reviewer subagent, consumes the roster reviewer entry: it binds its model from this value (captured before the entry is removed from the roster, falling back to the coordinator model when unset); only a kind with its own reviewer prompt (the butler) keeps the entry as an inline reviewer subagent. An explicit dispatch-time --review-model ... sets the review pass's model, overriding even that baked extraction, on an already-built image, no rebuild needed (issue #3171) -- precedence is dispatch-time flag > baked roster reviewer entry > coordinator-model fallback; unset or empty at dispatch leaves the baked chain unchanged. Under a Driver that reads effort from a model suffix (pi) a dispatch-time value ending in a :<level> suffix also sets the review pass's effort to that level unless REVIEW_EFFORT is set.";
    flakeOption = true;
    nixSubPath = "models.review";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  reviewEffort = {
    env = "REVIEW_EFFORT";
    group = "agents";
    doc = "value for the orchestrator's code-owned review pass's own --effort flag (issue #2387); pass-through only, no normalization, same accepted values as EFFORT for the active Driver. Overrides the roster reviewer entry's own effort (rosterDefaults.reviewer.effort by default), regardless of whether the roster is the built-in default or a Consumer-supplied explicit one (lib/mkHarness.nix applies the override post-normalize, issue #2512) -- empty means follow the roster, a non-empty value overrides it. Unlike the four legacy per-agent model knobs (scoutModel/reviewModel/filerModel/workerModel), which an explicit roster arg always wins over, this override applies regardless of roster source (lib/roster.nix). The resolved value reaches the orchestrator via the prompt-assembly Handoff's ReviewEffort field (issue #2512), mirroring how ReviewModel reaches it. Like REVIEW_MODEL, an explicit dispatch-time --review-effort ... overrides the baked value on an already-built image, no rebuild needed (issue #3171) -- precedence is dispatch-time flag > baked roster reviewer entry > coordinator fallback; unset or empty at dispatch leaves the baked chain unchanged (see MIGRATING.md). Under a Driver that reads effort from a model suffix (pi) an explicit value also wins over a :<level> suffix on a dispatch-time --review-model.";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "models.reviewEffort";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  filerModel = {
    env = "FILER_MODEL";
    group = "agents";
    default = "";
    doc = "filer subagent model tier; empty (default) omits the filer entry from --agents and means the filer is not provisioned at all — setting a model is the opt-in (recommended: claude-haiku-5-5). ${imageTimeModelClause "filer"} DEPRECATED: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); these per-agent knobs still work but will be removed.";
    flakeOption = true;
    nixSubPath = "models.filer";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  workerModel = {
    env = "WORKER_MODEL";
    group = "agents";
    default = "claude-sonnet-5-5";
    doc = "implement-capable worker subagent model tier; empty omits the worker entry from --agents. When set, the implementor runs IMPLEMENT as a coordinator and delegates one slice at a time to this subagent (fragments/coordinator.md). ${imageTimeModelClause "worker"} DEPRECATED: superseded by the byName/roster options (agents.drivers.<name>.models.byName for a one-agent override, agents.drivers.<name>.models.roster for the full list; see docs/reference.md); these per-agent knobs still work but will be removed.";
    flakeOption = true;
    nixSubPath = "models.worker";
    driverValued = true;
    boxEnv = true;
    boxEnvOnly = true;
  };
  devShellName = {
    env = "DEV_SHELL_NAME";
    group = "infra";
    default = "default";
    doc = "which devShell to enter; lets a Target expose a lean headless ci shell distinct from a heavy interactive default";
    flakeOption = true;
    nixSubPath = "devShell.name";
    boxEnv = true;
    boxEnvOnly = true;
  };
  devShellProbeTimeout = {
    env = "DEV_SHELL_PROBE_TIMEOUT";
    group = "infra";
    default = 300;
    doc = "seconds before the devShell probe is abandoned and the baked toolchain is used";
    flakeOption = true;
    nixSubPath = "devShell.probeTimeout";
    boxEnv = true;
    boxEnvOnly = true;
  };
  networkMode = {
    env = "NETWORK_MODE";
    group = "infra";
    default = "open";
    doc = "Box network posture, rendered per runtime/OCI backend into the right flag/syntax: 'open' (default) isolates bwrap into its own network namespace behind a hardened pasta helper -- working egress, host loopback blocked, podman-rootless parity (issue #2666) -- while applying no flag on OCI (unchanged there, the runtime's own default network); 'host' is a bwrap-only opt-out that deliberately restores the pre-#2666 shared-host-netns posture (no OCI rendering -- falls through to the same no-flag default 'open' renders there, a harmless no-op); 'no-host-loopback' keeps internet egress while denying host-loopback on podman (renders pasta, no --map-gw); on docker/nerdctl it renders their own default bridge network, an inert-but-correct render that does not yet deny host-loopback there -- unsupported on runtime=bwrap (no rendering distinct from the new isolated-by-default 'open' -- throws at eval); 'none' is fully offline, documented test-only since a Driver can't reach its Provider under it. Mutually exclusive at eval time with the raw PODMAN_NETWORK/BWRAP_UNSHARE_NET escape-hatch knobs (network.podman/network.bwrapUnshare) -- setting both throws, there is no precedence rule";
    choices = [
      "open"
      "no-host-loopback"
      "none"
      "host"
    ];
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "network.mode";
    boxEnv = false;
  };
  memoryLimit = {
    env = "MEMORY_LIMIT";
    group = "infra";
    # #712: one `nix build .#checks-inbox` peaks near 3.7 GiB RSS, so a 4g cap
    # got OOM-killed; 5g leaves real headroom. #2379: the cap only matters where
    # podman runs inside a fixed-RAM VM (macOS/Windows), which is why
    # nix/dogfood-defaults.nix leaves it unset on native Linux.
    default = "5g";
    doc = "max memory per agent Box: hard --memory cap under OCI; under bwrap, a per-Box cgroup v2 memory.max when the host delegates a writable cgroup subtree, else best-effort (warns and proceeds uncapped -- ADR 0042); empty string disables the limit";
    flakeOption = true;
    nixSubPath = "limits.memory";
    boxEnv = false;
    emptyDisables = true;
  };
  pidsLimit = {
    env = "PIDS_LIMIT";
    group = "infra";
    default = "2048";
    doc = "max processes per agent Box: hard --pids-limit cap under OCI; under bwrap, a per-Box cgroup v2 pids.max when delegation is available, else best-effort (warns and proceeds uncapped -- ADR 0042); empty string disables the limit";
    flakeOption = true;
    nixSubPath = "limits.pids";
    boxEnv = false;
    emptyDisables = true;
  };
  registryProxyRoutesFile = {
    env = "REGISTRY_PROXY_ROUTES_FILE";
    group = "infra";
    doc = "path to a TOML routes file declaring registry routes (ADR 0045); each route binds match-host and serves the whole matched host under its prefix -- host-rooted serving (ADR 0047) is the only serving model there is: the route forwards the verbatim remaining path onto the upstream origin, and its requests are checked unconditionally against a path-set the launcher derives host-side from the Target repo's own committed registry config at dispatch time -- a request outside that derived set is answered 403 naming the policy and the route's path-set, before any upstream dial and with no credential attached, and there is no off switch: allow (below) is the only recourse for a path shape the derived set misses; a route therefore needs a snapshot of the Target repo's committed config to derive from, and the launch fails naming the route when none is available -- under CODE_FORGE=local that snapshot is the bare Accumulation repo's own BASE_BRANCH ref (ADR 0033), read host-side before any Box starts -- never a checkout around the launcher's cwd, so a dirty or unpushed working tree can neither widen nor narrow the derived set; under every other Code Forge it is a Target-repo checkout resolved from the launcher's cwd and positively identified against the forge's own remote (ADR 0047 #3310), optional auth-scheme (bearer default; basic and header:<Name>), optional upstream-origin (an absolute http(s) origin -- scheme://host with an optional port, no path, no query or fragment, and no userinfo, rejected at parse time otherwise with an error naming the route -- that overrides the origin the launcher would otherwise derive from the Target repo's committed config; it covers the two things that committed config cannot always supply on its own: a non-default scheme or an explicit port, and a host serving only ecosystems with no committed in-tree config to derive an origin from at all; a declared origin replaces the derived origin only, never the derived path-set, so a route on a host the Target repo does declare a registry on still enforces exactly what was derived for it; a route declaring upstream-origin for a host the Target repo declares nothing on resolves on the strength of that key alone, enforcing exactly its own allow plus its own declared paths -- which is the empty set, and therefore default-deny, when it declares none -- ADR 0047 #3261), one optional [routes.ecosystems.<name>] block per ecosystem this route serves, <name> an ecosystem spindrift knows -- an unknown name is rejected at parse time with an error naming the route and the name (ADR 0048 #3405); every block accepts the one typed key every ecosystem Strategy shares, path, which must be an absolute path with a leading slash and no '.', '..', or empty segment -- any trailing slash is stripped rather than rejected (so '/dl/' is stored as '/dl') -- and must not be the bare root '/' (nor '//', which strips to it) or contain whitespace, a dollar sign, a backtick, a backslash, a '?', a '#', a comma, a '|', or a non-printable character, rejected otherwise with an error naming the route; beyond path, the ecosystem's own Strategy validates any further key its block accepts, cargo's registries being the one such key today: names of the Target repo's [registries.NAME] entries this route serves, each restricted to letters, digits, '-', and '_'; cargo binds to a named registry through source replacement rendered into the Box's $CARGO_HOME/config.toml, keyed off the repo's own un-rewritten .cargo/config.toml -- not a rewrite of that file -- so when registries lists one or more names it restricts which of the repo's declared registries get a replacement stanza on this route, and when it is absent or empty (registries = []) every declared registry whose index host matches this route does; the CARGO_REGISTRIES_<PROXY-SOURCE-NAME>_TOKEN placeholder this produces is keyed to cargo's own replacement source name, not the repo's registry name, since cargo binds credential lookups to the replacement source once a source is replaced -- ADR 0044 #3201 amendment; when the repo's own .cargo/config.toml already claims a declared registry's index URL under its own [source.NAME], the render reuses that name instead of minting spindrift-upstream-<name> so the stanzas merge rather than colliding, and on a repo that also replaces crates-io with that source, a plain crates-io fetch chains crates-io -> that named source -> this route, so the crates-io route's own prefix may see no traffic and this route's credential and enforcement policy govern those fetches -- ADR 0044 #3248 amendment; gradle derives its path-set from the literal maven { url ... } repository URLs in the Target repo's committed settings.gradle(.kts) and build.gradle(.kts) (root and subprojects), so a route on such a host needs no gradle block nor upstream-origin; a declared gradle path is the fallback for URLs the parser cannot read literally (variables, properties, interpolation) and adds its own subtree; Config Binding's init script still redirects every repository onto the one declared path, so omitting gradle's block leaves that redirection inert -- no repository redirection, the build falls back to its own repositories -- while under Intercept Binding no redirection is needed; go has no committed in-tree config to derive a path from -- a go.mod names no registry host -- so an operator declares go's path in its block directly; the declared path joins the route's enforced path-set as operator-owned policy, and when present GOPROXY is bound to the Forwarder URL carrying that full path; omitting go's block leaves it unbound through that route entirely -- no GOPROXY export at all, so go falls back to its own default public proxy rather than to a bare-root URL that was never declared for it), optional allow (empty in the happy path; a list of extra path patterns that extend a route's derived enforced path-set for a path shape the Target repo's own committed config doesn't expose -- e.g. an Artifactory-style sibling download endpoint -- ADR 0047 #3258; each pattern is validated at parse time and must already be in canonical absolute-path form -- a leading slash, no trailing slash, no '.' or '..' segment, and no '?' or '#' -- rejected otherwise with an error naming the route and the offending pattern; the bare root pattern '/' is rejected too, since it would blanket-authorize the whole host, exactly the off switch this key must never be; a request matching an allow pattern forwards with the route's credential exactly like a request matching a derived path, the same 403-or-forward check and code path; allow widens a derived route's enforced set, never a way to disable or narrow enforcement -- there is no enforce = false and this key doesn't add one -- except that on a path-set = 'declared' route the allow prefixes replace the derived set instead, still with no enforce = false), optional path-set ('derived' by default, the same as absent; 'declared' marks a Declared-path route -- a route for an ecosystem with no Ecosystem Strategy, whose path-set is exactly its own non-empty allow prefixes, which the Target repo's committed config never widens -- under Intercept it may pin a host that config names a registry on, its allow prefixes then replacing the derived set rather than adding to it; its upstream is upstream-origin when set, else https://<match-host>; rejected at parse time unless the file's top-level binding is 'intercept' (ADR 0079), and when it carries a [routes.ecosystems.<name>] block; a hand-declared path-set is likely broader than a derived one, and doctor cannot check a declared path-set for drift, though on a Strategy-derived host its row lists the derived subtrees the pin leaves out), and an optional credential source reference (exactly one when present; an absent credential key leaves that route unauthenticated, a plain pass-through) -- a match-host and a credential alone are a complete route; the file carries credential source REFERENCES (env var names, file paths), never secret values; the inbound Authorization header is stripped from every proxied request before any route credential is attached (ADR 0047); unset disables the registry proxy entirely; this is the only declaration surface for registry routes; the proxy routes strictly by a per-route path prefix slugged from each route's match-host -- a request under no known prefix is refused before any upstream is dialed";
    flakeOption = true;
    legacySettingsExempt = true;
    boxEnv = false;
  };
  researchVerdicts = {
    env = "RESEARCH_VERDICTS";
    group = "issues";
    default = "";
    doc = "JSON array of research verdict objects [{verdict,label,description}], order preserved, defining the research dispatch's verdict vocabulary and each verdict's terminal label (ADR 0022); empty (default) uses the built-in three, with no behavior change (see lib/research-verdicts.nix's defaultVerdicts for the built-in three and their labels). The launcher validates the posted verdict against this set and applies the mapped label on Settle; the research prompt's verdict contract is rendered from it at build time, and the Box renders the same markers at prompt assembly from the forwarded value, so a prompt-dir override that keeps them sees the configured set";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "research.verdicts";
    boxEnv = true;
  };
  butlerChores = {
    env = "BUTLER_CHORES";
    group = "dispatch";
    default = "";
    doc = "space-separated list of butler Chore names this Consumer opts into (ADR 0056); empty (default) enables none. The built-in catalog is `bugs`, `refactor`, `docs-drift`, and `tuning` (templates/default/prompts/chores/). `spindrift butler --chore <name>` refuses a name not listed here; each name must contain only letters, digits, '-', and '_', not starting with '-', or `spindrift butler` and daemon startup reject it (issue #4095); each name may appear only once, a duplicate is rejected too (issue #4143)";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "butler.chores";
    boxEnv = false;
  };
  butlerChoreClasses = {
    env = "BUTLER_CHORE_CLASSES";
    group = "dispatch";
    default = choreCatalog.classesDefault;
    doc = "space-separated `<chore>=<class>[,<class>...]` entries, each Chore's host-side allow-list of finding classes (ADR 0056); the auto-promotion trust gate (issue #3880) -- still only acts when BUTLER_MAX_PROMOTIONS_PER_DAY > 0; the default covers the code-scanning built-ins (`bugs`, `refactor`, `docs-drift`); `tuning` never promotes and has no entry, and an entry naming it is rejected whether it is enabled or not; setting it replaces the whole default, so restate any built-in entry you want to keep; a Chore with no entry (for example a Consumer-declared one) has an empty allow-list and never promotes; each built-in Chore's Box classifies findings from a closed class list (lib/chore-catalog.nix), and a class added here joins that Chore's list; each class must be a lowercase slug -- lowercase letters, digits, and '-', not starting with '-', at most 40 characters -- or `spindrift butler` preflight rejects it naming the class and the rule (issue #3986); an entry naming a Chore that is neither in BUTLER_CHORES nor a code-scanning built-in is also rejected (an entry for a code-scanning built-in that is not enabled is accepted rather than rejected as a typo, since the default names it, and stays inert until that Chore is enabled) -- checked at `spindrift butler` and daemon startup whenever BUTLER_CHORES enables a Chore";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "butler.choreClasses";
    boxEnv = false;
  };
  butlerEvery = {
    env = "BUTLER_EVERY";
    group = "dispatch";
    default = "6h";
    doc = "space-separated tokens controlling how often each enabled butler Chore is due: a bare Go time.ParseDuration string sets the default interval for every enabled Chore not otherwise overridden, and a `<chore>=<duration>` token overrides that interval for one Chore, e.g. BUTLER_EVERY=6h docs-drift=168h. The interval is measured from the Chore's last done Ledger commit; 0 means no interval (due whenever there is something to scan). With no bare default token, the default interval is 6h. A catalog Chore may carry its own default interval (tuning: 24h), which a bare token does not change -- only a `<chore>=` override does. An override naming a Chore not in BUTLER_CHORES is rejected. Validated by the launcher at `spindrift butler` and daemon startup whenever BUTLER_CHORES enables a Chore";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "butler.every";
    boxEnv = false;
  };
  butlerClaimTimeout = {
    env = "BUTLER_CLAIM_TIMEOUT";
    group = "dispatch";
    default = "6h";
    doc = "a Go time.ParseDuration string: age past which a butler Chore's Ledger claim is treated as a crashed run's leftover and taken over, carrying lastSwept and cursor forward from the last done; validated by the launcher at `spindrift butler` time";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "butler.claimTimeout";
    boxEnv = false;
  };
  butlerMaxSweepsPerDay = {
    env = "BUTLER_MAX_SWEEPS_PER_DAY";
    group = "dispatch";
    default = 8;
    doc = "caps butler runs started per day (ADR 0056); ${butlerBudgetGateClause}; 0 means no limit";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "butler.maxSweepsPerDay";
    boxEnv = false;
  };
  butlerMaxFindingsPerDay = {
    env = "BUTLER_MAX_FINDINGS_PER_DAY";
    group = "dispatch";
    default = 10;
    doc = "caps butler findings filed per day (ADR 0056); ${butlerBudgetGateClause}; 0 means no limit";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "butler.maxFindingsPerDay";
    boxEnv = false;
  };
  butlerMaxFindingsPerSweep = {
    env = "BUTLER_MAX_FINDINGS_PER_SWEEP";
    group = "dispatch";
    default = 5;
    doc = "caps findings one butler run may file (ADR 0056): the Box's prompt names the cap, the Signal socket refuses findings past it, and settle drops any that still arrive past it (from either carrier), recording them as `dropped` in the Ledger; a run does not start while fewer than this many remain in the day's BUTLER_MAX_FINDINGS_PER_DAY budget; 0 removes only the per-sweep cap -- a run is still capped at the day's remaining BUTLER_MAX_FINDINGS_PER_DAY headroom when that is set; this headroom gate only applies when BUTLER_MAX_FINDINGS_PER_DAY is non-zero, and this value must not exceed it (rejected at preflight)";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "butler.maxFindingsPerSweep";
    boxEnv = false;
  };
  butlerMaxPromotionsPerDay = {
    env = "BUTLER_MAX_PROMOTIONS_PER_DAY";
    group = "dispatch";
    default = 0;
    doc = "caps butler findings auto-promoted to ready-for-agent per day (ADR 0056); unlike the other budgets above, 0 means promotion is off (the default), so enabling a Chore alone never promotes; a finding is promoted only when its class is on BUTLER_CHORE_CLASSES for its Chore, it touches no more than BUTLER_PROMOTION_MAX_FILES files, the in-Box reviewer agreed, and this budget has room; any other finding is filed unlabelled; not a start gate -- a spent promotion budget still lets sweeps run and file";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "butler.maxPromotionsPerDay";
    boxEnv = false;
  };
  butlerMaxPatchesPerDay = {
    env = "BUTLER_MAX_PATCHES_PER_DAY";
    group = "dispatch";
    default = 0;
    doc = "caps butler findings landed as host-applied patch PRs per day (ADR 0057); like BUTLER_MAX_PROMOTIONS_PER_DAY, 0 means the patch rung is off (the default), so enabling a Chore alone never patches; host-only -- the Box never sees this value; not a start gate -- a spent patch budget still lets sweeps run and file";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "butler.maxPatchesPerDay";
    boxEnv = false;
  };
  butlerPatchClasses = {
    env = "BUTLER_PATCH_CLASSES";
    group = "dispatch";
    default = choreCatalog.patchClassesDefault;
    doc = "space-separated `<chore>=<class>[,<class>...]` entries, each Chore's host-side patch allow-list (ADR 0057), a subset of that Chore's BUTLER_CHORE_CLASSES entry; checked only when BUTLER_MAX_PATCHES_PER_DAY > 0; an entry naming a Chore not enabled in BUTLER_CHORES, or a class not on that Chore's BUTLER_CHORE_CLASSES allow-list, is rejected naming the offender; setting it replaces the whole default, so restate any built-in entry you want to keep; the default names only docs-drift, so turning the rung on without enabling docs-drift in BUTLER_CHORES requires overriding this to name an enabled Chore instead";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "butler.patchClasses";
    boxEnv = false;
  };
  butlerPatchPaths = {
    env = "BUTLER_PATCH_PATHS";
    group = "dispatch";
    default = "docs/**,*.md,!docs/adr/**,!**/CLAUDE.md,!**/CONTEXT.md,!**/CONTRIBUTING.md,!**/AGENTS.md,!skills/**,!templates/**,!fragments/**,!.github/**";
    doc = "comma-separated globs (doublestar semantics: `**` any depth, `*` one path segment, so `*.md` matches only root-level Markdown) matched against every path in a patch candidate's diff (ADR 0057); a path is admitted only when it matches at least one plain entry and no `!`-prefixed (deny) entry; setting it replaces the whole default, so restate any built-in deny entry you want to keep; the built-in deny set is `docs/adr/**`, `**/CLAUDE.md`, `**/CONTEXT.md`, `**/CONTRIBUTING.md`, `**/AGENTS.md`, `skills/**`, `templates/**`, `fragments/**`, `.github/**`; the four agent-instruction file names are denied at any depth, including the root, while the directory entries stay root-anchored; host-only -- the Box never sees this value; checked only when BUTLER_MAX_PATCHES_PER_DAY > 0; gates what the host applies as a patch, distinct from MERGE_GUARD_PATHS which still gates what merges -- neither knob absorbs the other";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "butler.patchPaths";
    boxEnv = false;
  };
  butlerPatchMaxFiles = {
    env = "BUTLER_PATCH_MAX_FILES";
    group = "dispatch";
    default = 3;
    doc = "host limit on the files a patch candidate's diff may touch (ADR 0057); checked only when BUTLER_MAX_PATCHES_PER_DAY > 0";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "positive";
    nixSubPath = "butler.patchMaxFiles";
    boxEnv = false;
  };
  butlerPatchMaxLines = {
    env = "BUTLER_PATCH_MAX_LINES";
    group = "dispatch";
    default = 20;
    doc = "host limit on changed lines (added plus removed, across the whole diff) a patch candidate may carry (ADR 0057); checked only when BUTLER_MAX_PATCHES_PER_DAY > 0";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "positive";
    nixSubPath = "butler.patchMaxLines";
    boxEnv = false;
  };
  butlerPromotionMaxFiles = {
    env = "BUTLER_PROMOTION_MAX_FILES";
    group = "dispatch";
    default = 3;
    doc = "host limit on the files (paths named by its dedup/site keys) an auto-promoted butler finding may touch; a finding over it, or naming none, is filed unlabelled even when its class is allow-listed";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "positive";
    nixSubPath = "butler.promotionMaxFiles";
    boxEnv = false;
  };
  butlerDailyTokenCeiling = {
    env = "BUTLER_DAILY_TOKEN_CEILING";
    group = "dispatch";
    default = 0;
    doc = "caps the tokens (input, output, cache-read and cache-creation) completed butler runs spend per day, as a backstop (ADR 0056); ${butlerBudgetGateClause}; 0 means no limit";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "butler.dailyTokenCeiling";
    boxEnv = false;
  };
  securitySources = {
    env = "SECURITY_SOURCES";
    group = "dispatch";
    default = "";
    doc = "space-separated list of Security sources this Consumer opts into (ADR 0083); empty (default) enables none, and the security kind is then not drawn. The built-in catalog is `dependency` and `code`, enabled independently; a Consumer cannot declare a source, so daemon startup refuses any other name. Each name may appear only once, a duplicate is rejected";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "security.sources";
    boxEnv = false;
  };
  securityMaxSweepsPerDay = {
    env = "SECURITY_MAX_SWEEPS_PER_DAY";
    group = "dispatch";
    default = 8;
    doc = "caps security runs started per day (ADR 0083); ${securityBudgetGateClause}; 0 means no limit";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "security.maxSweepsPerDay";
    boxEnv = false;
  };
  securityMaxFindingsPerDay = {
    env = "SECURITY_MAX_FINDINGS_PER_DAY";
    group = "dispatch";
    default = 10;
    doc = "caps security findings filed per day (ADR 0083); ${securityBudgetGateClause}; 0 means no limit";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "security.maxFindingsPerDay";
    boxEnv = false;
  };
  securityMaxFindingsPerSweep = {
    env = "SECURITY_MAX_FINDINGS_PER_SWEEP";
    group = "dispatch";
    default = 5;
    doc = "caps findings one security run may file (ADR 0083), as BUTLER_MAX_FINDINGS_PER_SWEEP does for a butler run: the Box's prompt names the cap, the Signal socket refuses findings past it, and settle drops any that still arrive past it, recording them as `dropped` in the Ledger; a run does not start while fewer than this many remain in the day's SECURITY_MAX_FINDINGS_PER_DAY budget; 0 removes only the per-sweep cap; this value must not exceed SECURITY_MAX_FINDINGS_PER_DAY when that is non-zero";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "security.maxFindingsPerSweep";
    boxEnv = false;
  };
  securitySourceClasses = {
    env = "SECURITY_SOURCE_CLASSES";
    group = "dispatch";
    default = securitySourceCatalog.classesDefault;
    doc = "space-separated `<source>=<class>[,<class>...]` entries, each Security source's host-side allow-list of finding classes (ADR 0083), the same grammar as BUTLER_CHORE_CLASSES; the auto-promotion trust gate -- still only acts when SECURITY_MAX_PROMOTIONS_PER_DAY > 0; the default allows `dependency-bump` for `dependency` and nothing for `code`, which an Operator may extend with `code-fix`; a class that has nothing for a worker to act on (`no-patch` and `other` for `dependency`; `false-positive` and `other` for `code`, since the host never dismisses an alert) never promotes, and an entry naming one is rejected naming the class, as is a class outside the source's closed class list and a source that is not a built-in; setting it replaces the whole default, so restate any entry you want to keep; each class must be a lowercase slug -- lowercase letters, digits, and '-', not starting with '-', at most 40 characters; a finding promotes only with the in-Box reviewer's concurrence and within BUTLER_PROMOTION_MAX_FILES files, the repo path it names as its dedup term (the manifest for `dependency`, the source file for `code`) -- checked at `spindrift security` and daemon startup whenever SECURITY_SOURCES enables a source";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "security.sourceClasses";
    boxEnv = false;
  };
  securityMaxPromotionsPerDay = {
    env = "SECURITY_MAX_PROMOTIONS_PER_DAY";
    group = "dispatch";
    default = 0;
    doc = "caps security findings auto-promoted to the work dispatch label per day (ADR 0083), counted apart from BUTLER_MAX_PROMOTIONS_PER_DAY; as there, 0 means promotion is off (the default), so enabling a source alone never promotes; a finding is promoted only when its class is on SECURITY_SOURCE_CLASSES for its source, it touches no more than BUTLER_PROMOTION_MAX_FILES files, the in-Box reviewer agreed, and this budget has room; any other finding is filed without the label; not a start gate -- a spent promotion budget still lets runs start and file";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "security.maxPromotionsPerDay";
    boxEnv = false;
  };
  securitySeverityFloor = {
    env = "SECURITY_SEVERITY_FLOOR";
    group = "dispatch";
    default = "";
    doc = "the lowest alert severity a Security source considers (ADR 0083): one of `critical`, `high`, `medium` or `low`, and an alert ranked below it is never rendered, cited or filed, nor does it make its source due; empty (the default) considers every severity, including an alert the forge gives none. Any other value is rejected naming it -- checked at `spindrift security` and daemon startup whenever SECURITY_SOURCES enables a source";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "security.severityFloor";
    boxEnv = false;
  };
  securitySeverityPriorities = {
    env = "SECURITY_SEVERITY_PRIORITIES";
    group = "dispatch";
    default = "critical=agent-priority-critical high=agent-priority-high";
    doc = "space-separated `<severity>=<label>` entries mapping the forge's alert severity to the priority label the host puts on a finding of that severity, promoted or advise-only (ADR 0083, ADR 0040); a finding covering several alerts takes the label of the highest severity among them, and a severity with no entry (the default leaves `medium`, `low` and an unreported severity unmapped) adds none. Each severity is one of `critical`, `high`, `medium` or `low`, named at most once, and each label one of `agent-priority-critical`, `agent-priority-high` or `agent-priority-low`; an entry that is not is rejected naming it -- checked at `spindrift security` and daemon startup whenever SECURITY_SOURCES enables a source. Setting it replaces the whole default, so restate any entry you want to keep; empty files no priority label. The severity is the forge's own, never the Box's";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "security.severityPriorities";
    boxEnv = false;
  };
  securityDailyTokenCeiling = {
    env = "SECURITY_DAILY_TOKEN_CEILING";
    group = "dispatch";
    default = 0;
    doc = "caps the tokens (input, output, cache-read and cache-creation) completed security runs spend per day, as a backstop (ADR 0083); ${securityBudgetGateClause}; 0 means no limit";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "nonneg";
    nixSubPath = "security.dailyTokenCeiling";
    boxEnv = false;
  };
  repoSlug = {
    env = "REPO_SLUG";
    group = "forge";
    required = true;
    placeholder = "owner/repo";
    doc = "target repository the agents work on; required unless CODE_FORGE and ISSUE_TRACKER are both local and no ISSUE_ROUTE is set";
    flakeOption = true;
    boxEnv = true;
  };
  ghToken = {
    env = "GH_TOKEN";
    required = true;
    secret = true;
    hostConfig = true;
    placeholder = "fake-token";
    doc = "fine-grained PAT scoped to the target repo — Contents/PR/Issues/Metadata RW; required when CODE_FORGE or ISSUE_TRACKER is github";
    boxEnv = false;
  };
  ghTokenRefreshFile = {
    env = "GH_TOKEN_REFRESH_FILE";
    group = "forge";
    doc = "path to a file the github row's credential source re-reads at each use (the last good token is kept when a read fails or finds it empty) — lets an external minter (e.g. a workflow step re-minting a GitHub App installation token, keeping the App private key in the workflow rather than the launcher) keep the credential fresh across a run that outlives the token's ~1h lifetime (#1027); empty (default) leaves the credential static for the whole run";
    flakeOption = true;
    boxEnv = false;
  };
  claudeOAuthToken = {
    env = "CLAUDE_CODE_OAUTH_TOKEN";
    secret = true;
    hostConfig = true;
    placeholder = "fake-oauth";
    doc = "Claude Code OAuth token (run 'claude setup-token'); set this or ANTHROPIC_API_KEY";
    boxEnv = true;
  };
  opencodeAuthContent = {
    env = "OPENCODE_AUTH_CONTENT";
    secret = true;
    hostConfig = true;
    doc = "opencode github-copilot Provider auth store (JSON) — the whole auth slice opencode reads natively (ADR 0009 amendment, #260); the github-copilot Provider is OAuth-only. Mint once on a host with 'opencode auth login -p github-copilot', then export the github-copilot slice of ~/.local/share/opencode/auth.json (exact jq recipe in docs/reference.md). Required when DRIVER=opencode and any model tier (MODEL, REVIEW_MODEL, WORKER_MODEL, SCOUT_MODEL, FILER_MODEL) is github-copilot/<model>; ignored under the claude and pi Drivers";
    boxEnv = true;
  };
  piAuthContent = {
    env = "PI_AUTH_CONTENT";
    secret = true;
    hostConfig = true;
    doc = "pi auth store (JSON) — the contents of a pi auth.json, which the Box writes to ~/.pi/agent/auth.json before the pi Driver runs. Only GitHub Copilot OAuth entries are accepted (the github-copilot Provider is OAuth-only); an OAuth entry for any other Provider is refused at preflight — use that Provider's API key instead. Mint once on a host by running pi and '/login' for GitHub Copilot, then export the github-copilot slice of ~/.pi/agent/auth.json. Required when DRIVER=pi and any model tier (MODEL, REVIEW_MODEL, WORKER_MODEL, SCOUT_MODEL, FILER_MODEL) is github-copilot/<model>; ignored under the claude and opencode Drivers. Never placed on argv";
    boxEnv = true;
  };
  piModelsContent = {
    env = "PI_MODELS_CONTENT";
    secret = true;
    hostConfig = true;
    doc = "pi Provider config (JSON) — the contents of a pi models.json, which the Box writes to ~/.pi/agent/models.json before the pi Driver runs. Declares custom Providers such as a self-hosted OpenAI-compatible server (llama.cpp, Ollama, LM Studio, vLLM). A Provider it declares under a name no credential rule matches needs no key at preflight; an apiKey that references $VAR resolves only against variables already forwarded into the Box (for a short-lived token use PI_MODELS_TOKEN instead). Ignored under the claude and opencode Drivers. Never placed on argv";
    boxEnv = true;
  };
  opencodeProvidersContent = {
    env = "OPENCODE_PROVIDERS_CONTENT";
    secret = true;
    hostConfig = true;
    doc = "opencode Provider map (JSON) — the value of opencode's `provider` config key, which the Box merges under `provider` into OPENCODE_CONFIG_CONTENT before the opencode Driver runs. Declares self-hosted OpenAI-compatible Providers (llama.cpp, Ollama, LM Studio, vLLM) through @ai-sdk/openai-compatible with a baseURL and a hand-listed models map (each Provider is an object with npm, options.baseURL and models). It merges after project config, so a Target repo's opencode.json cannot redirect a key the operator sets; invalid JSON fails preflight. Unset leaves OPENCODE_CONFIG_CONTENT untouched. Ignored under the claude and pi Drivers. Never placed on argv";
    boxEnv = true;
  };
  piModelsToken = {
    env = "PI_MODELS_TOKEN";
    secret = true;
    hostConfig = true;
    doc = "pi Provider bearer token for a short-lived credential that PI_MODELS_CONTENT references with an apiKey (or header value) of '!cat /credentials/pi-models-token'. The launcher writes it to that read-only file in every Box and, when sourced by PI_MODELS_TOKEN_CMD/--pi-models-token-cmd, re-runs the command every 5 minutes so a long-running pi session never sends an expired token (minters such as gcloud or az return a cached token that may have little life left); a failed refresh keeps the last good value and is retried every minute until one succeeds (then back to every 5 minutes). Never forwarded into the Box environment or placed on argv. The file is written and mounted whatever the Driver, but the claude and opencode Drivers never read it";
    boxEnv = false;
  };
  piSettingsContent = {
    env = "PI_SETTINGS_CONTENT";
    secret = true;
    hostConfig = true;
    doc = "pi settings (JSON) — the contents of a pi settings.json, which the Box writes to ~/.pi/agent/settings.json before the pi Driver runs, e.g. a larger httpIdleTimeoutMs (milliseconds) to lengthen pi's HTTP idle timeout for a slow self-hosted Provider. pi validates the file when it loads settings, so an invalid value (a non-numeric httpIdleTimeoutMs) makes pi throw at startup. Unset writes no file. Ignored under the claude and opencode Drivers. Never placed on argv";
    boxEnv = true;
  };
  anthropicAPIKey = {
    env = "ANTHROPIC_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "Anthropic API key; set this or CLAUDE_CODE_OAUTH_TOKEN. It is also the pi Driver's anthropic Provider key, required when DRIVER=pi and any model tier is anthropic/<model>";
    boxEnv = true;
  };
  openaiAPIKey = {
    env = "OPENAI_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "OpenAI API key for the pi Driver's openai Provider; required when DRIVER=pi and any model tier is openai/<model>; forwarded into every Box when set, whatever the Driver";
    boxEnv = true;
  };
  geminiAPIKey = {
    env = "GEMINI_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "Google API key for the pi Driver's google Provider; required when DRIVER=pi and any model tier is google/<model>; forwarded into every Box when set, whatever the Driver";
    boxEnv = true;
  };
  openrouterAPIKey = {
    env = "OPENROUTER_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "OpenRouter API key for the pi Driver's openrouter Provider; required when DRIVER=pi and any model tier is openrouter/<model>; forwarded into every Box when set, whatever the Driver";
    boxEnv = true;
  };
  groqAPIKey = {
    env = "GROQ_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "Groq API key for the pi Driver's groq Provider; required when DRIVER=pi and any model tier is groq/<model>; forwarded into every Box when set, whatever the Driver";
    boxEnv = true;
  };
  xaiAPIKey = {
    env = "XAI_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "xAI API key for the pi Driver's xai Provider; required when DRIVER=pi and any model tier is xai/<model>; forwarded into every Box when set, whatever the Driver";
    boxEnv = true;
  };
  mistralAPIKey = {
    env = "MISTRAL_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "Mistral API key for the pi Driver's mistral Provider; required when DRIVER=pi and any model tier is mistral/<model>; forwarded into every Box when set, whatever the Driver";
    boxEnv = true;
  };
  deepseekAPIKey = {
    env = "DEEPSEEK_API_KEY";
    secret = true;
    hostConfig = true;
    doc = "DeepSeek API key for the pi Driver's deepseek Provider; required when DRIVER=pi and any model tier is deepseek/<model>; forwarded into every Box when set, whatever the Driver";
    boxEnv = true;
  };
  gitUserName = {
    env = "GIT_USER_NAME";
    group = "git";
    flag = "user-name";
    placeholder = "Test Bot";
    doc = "commit identity name; falls back to host git config user.name";
    flakeOption = true;
    hostDerived = true;
    nixSubPath = "user.name";
    hostGitConfigKey = "user.name";
    boxEnv = true;
  };
  gitUserEmail = {
    env = "GIT_USER_EMAIL";
    group = "git";
    flag = "user-email";
    placeholder = "bot@example.com";
    doc = "commit identity email; falls back to host git config user.email";
    flakeOption = true;
    hostDerived = true;
    nixSubPath = "user.email";
    hostGitConfigKey = "user.email";
    boxEnv = true;
  };
  codeForge = {
    env = "CODE_FORGE";
    group = "forge";
    flag = "forge-backend";
    default = "github";
    doc = "code-landing backend: github (open PR, watch CI, merge), git (push-only to CODE_FORGE_REMOTE_URL; no PR, CI-watch, or merge gate), local (host-mediated landing onto the Accumulation repo's Integration branch by rebase and fast-forward, never a merge commit; no PR, CI-watch, or network; ADR 0033, issue #1889), forgejo (open PR, watch CI, merge under MERGE_MODE on a Forgejo/Gitea instance through the forgejo Connector, with FORGEJO_TOKEN authorizing Connector requests and git; ADR 0038), or the name of a registered third-party forge Connector whose row declares a Git remote";
    choices = map (r: r.name) (builtins.filter (r: r.validAsCodeForge or false) backends);
    flakeOption = true;
    nixSubPath = "backend";
    boxEnv = true;
  };
  boxForgeAndIssueAccess = {
    env = "BOX_FORGE_AND_ISSUE_ACCESS";
    group = "forge";
    flag = "box-access";
    default = "read-only";
    doc = "how the Box reaches the Code Forge and Issue Tracker: read-only is the only value, and the default. The Box holds no write token and the launcher host-mediates every write (issue #1914), so it is a third axis orthogonal to CODE_FORGE and ISSUE_TRACKER. It is coherence-checked against the selected forge/tracker's registry capability bits at nix build (Consumer eval) time (issue #2526) — permitted only when the selected forge implements bundle-relay (and host-side draft-PR-create when it has pull requests) and the selected tracker implements host-posted comments, otherwise the build throws naming the missing seam; local, github, and forgejo backends satisfy both sides of the check today, the plain git forge satisfies the forge side by bundle relay alone (issue #6898), and the jira tracker satisfies the tracker side when paired with a github, forgejo, or git forge (issues #6355, #6898) (ADR extending 0032/0033 to github, docs/adr/0034-host-mediated-github-forge-and-issue-access.md); the launcher's own startup gate backstops a runtime override of the backends past what nix already validated. The read-write value was removed in issue #6901: setting it fails at build time, at launch, and in spindrift doctor; see MIGRATING.md";
    choices = [ "read-only" ];
    # A removed value stays in the flake option's enum so mkHarness can throw
    # this message, instead of the module system's generic enum error naming
    # no migration. The launcher's value-level rejection is generated from it.
    # `removedIn` feeds lib/removed-surfaces.nix.
    removedChoices = {
      "read-write" = {
        removedIn = "0.33.0";
        message = "BOX_FORGE_AND_ISSUE_ACCESS=read-write was removed: read-write Box access was removed in issue #6901 and every Box is now host-mediated (read-only); set it to read-only or delete the setting; see MIGRATING.md";
      };
    };
    flakeOption = true;
    nixSubPath = "boxAccess";
    boxEnv = false;
  };
  maxFixAttempts = {
    env = "MAX_FIX_ATTEMPTS";
    group = "dispatch";
    default = 3;
    doc = "fix-agent passes when CI is genuinely red before marking agent-failed; 0 disables self-healing";
    flakeOption = true;
    intKind = "nonneg";
    nixSubPath = "retry.maxFix";
    boxEnv = false;
  };
  maxRecoverAttempts = {
    env = "MAX_RECOVER_ATTEMPTS";
    group = "dispatch";
    default = 3;
    doc = "queue-mode `spindrift recover` (no issue number) gives up with one comment after this many attempts per agent-failed issue and outbox bundle; `--include-stranded` parks an issue on agent-failed with one comment on its strand that reaches this count, releasing each earlier strand; between attempts or releases the issue waits TRANSIENT_BACKOFF_SECS times its count; a hand-run `spindrift recover <n>` ignores the bound";
    flakeOption = true;
    legacySettingsExempt = true;
    intKind = "positive";
    nixSubPath = "retry.maxRecover";
    boxEnv = false;
  };
  signalCarrier = {
    env = "BOX_SIGNAL_CARRIER";
    group = "dispatch";
    default = "socket";
    doc = "transport for the three mid-run signal channels (comment, PR intent, issue intent) crossing the launcher/Box seam: 'socket' (default) routes those channels over the launcher-owned Signal socket (ADR 0052, docs/adr/0052-mid-run-signals-cross-the-seam-over-a-launcher-socket.md); 'log' restores nonce-guarded marker lines in the Box log and remains selectable (removing it is a separate decision, not yet made; see ADR 0052's Rollout section); unset is treated exactly like an explicit 'socket' request, so where the transport cannot work it fails rather than silently falling back to 'log': under NETWORK_MODE=none it fails at launcher startup naming `--box-signal-carrier log` as the remedy, and under no-host-loopback needing TCP it fails when each Dispatch starts, in the transport probe, whose error does not name the remedy -- pass `--box-signal-carrier log` there too. Not a flakeOption: this is a runtime-only knob the launcher itself reads, so it stays out of the Launcher input document's settings map; the daemon lifts it from its own environment into the child's --box-signal-carrier flag and strips it from the child environment (cmd/launcher/internal/daemon/command.go).";
    choices = [
      "log"
      "socket"
    ];
    # In-box prompt assembly (cmd/launcher/internal/promptassembly) reads this
    # knob to select the log- or socket-variant of each signal fragment, so it
    # must reach the Box environment too (issue #3726).
    boxEnv = true;
  };
  maxRebaseAttempts = {
    env = "MAX_REBASE_ATTEMPTS";
    group = "dispatch";
    default = 3;
    doc = "rebase-and-retry passes when a green PR conflicts with the base after a sibling merge; 0 disables rebase retries";
    flakeOption = true;
    intKind = "nonneg";
    nixSubPath = "retry.maxRebase";
    boxEnv = false;
  };
  maxBudgetTokens = {
    env = "MAX_BUDGET_TOKENS";
    group = "dispatch";
    default = 0;
    doc = "cumulative tokens across every attempt dispatched so far -- the initial run, every fix pass, and any retried attempt within each (issue #2575) -- before selfHealGate stops dispatching further fix passes (issue #2001) and, forwarded into the Box, before the orchestrator's own review loop commits to a terminal land pass instead of a further BLOCK-triggered review round (issue #2694); 0 disables the token budget cap";
    flakeOption = true;
    intKind = "nonneg";
    nixSubPath = "budget.tokens";
    # Forwarded into the Box (issue #2694): the in-Box orchestrator's review
    # loop caps its cumulative token spend against this same bound.
    boxEnv = true;
  };
  markerFormatRetries = {
    env = "MARKER_FORMAT_RETRIES";
    group = "dispatch";
    default = 2;
    doc = "caps formatting-only retries per marker: the Driver's session is resumed with a nudge when the SPINDRIFT_OUTCOME line was rejected or missing, and the review pass's VERDICT line is restated (a fresh reviewer invocation whose prompt carries the review's final message, not a resumed session) only when that final text carried a rejected verdict line (a missing verdict is never restated); 0 disables the retries, so a rejected or missing outcome line goes straight to the backstop and a rejected verdict line to the no-verdict terminal land";
    flakeOption = true;
    intKind = "nonneg";
    nixSubPath = "markers.formatRetries";
    # Forwarded into the Box: box's outcome nudge loop and the in-Box
    # orchestrator's reviewer-verdict restate loop both read this cap.
    boxEnv = true;
    # New after the legacy settings.<section> snapshot froze (lib/legacy-settings-section.nix).
    legacySettingsExempt = true;
  };
  maxBudgetUSD = {
    # The default is a float, not the bare int 0: lib/flakeModule.nix takes the
    # Consumer-facing option type from flagKind, which infers int from an int
    # default, and types.int would reject the fractional caps this knob exists
    # for. Falling through to types.str instead means a Consumer flake sets it
    # quoted, e.g. "4.44".
    env = "MAX_BUDGET_USD";
    group = "dispatch";
    default = 0.0;
    doc = "cumulative cost in USD across every attempt dispatched so far -- the initial run, every fix pass, and any retried attempt within each (issue #2575) -- before selfHealGate stops dispatching further fix passes (issue #2001) and, forwarded into the Box, before the orchestrator's own review loop commits to a terminal land pass instead of a further BLOCK-triggered review round (issue #2694); 0 disables the cost budget cap; give it as a quoted string in flake settings since it may be fractional, e.g. 4.44";
    flakeOption = true;
    nixSubPath = "budget.usd";
    # Forwarded into the Box (issue #2694): the in-Box orchestrator's review
    # loop caps its cumulative USD spend against this same bound.
    boxEnv = true;
  };
  preflightStaleBase = {
    env = "PREFLIGHT_STALE_BASE";
    group = "git";
    default = false;
    kind = "bool";
    doc = "when enabled, the launcher proactively rebases a green PR that is behind its base (no textual conflict) before merging and re-waits for CI on the rebased tree, drawing on MAX_REBASE_ATTEMPTS for its budget (ADR 0026). Off by default: a green-but-behind PR merges as-is, relying on its green CI as the landing gate — this trades the rare cross-PR semantic break ADR 0026 guarded against (two individually-green PRs that break combined) for the throughput of parallel landings that never wait on an extra rebase+CI cycle. WARNING: enabling this on a highly-parallelized fleet without a merge queue in front of the branch invites near-constant rebase+re-CI thrashing (each landing leaves the others behind again), burning CI minutes and tokens — see the Stale-base preflight docs";
    flakeOption = true;
    nixSubPath = "merge.preflightStaleBase";
    boxEnv = false;
  };
  prReviewFeedback = {
    env = "PR_REVIEW_FEEDBACK";
    group = "forge";
    default = false;
    kind = "bool";
    doc = "when enabled, a Dispatch whose issue has an open agent PR reads that PR's unresolved review threads and review summaries once and hands them to the Box as PR_REVIEW_TEXT (ADR 0080). Off by default: no review reads. Requires a CODE_FORGE whose row is prReviewCapable (github and forgejo today; Forgejo needs v15 or later, see the PR review feedback section of the reference for its caveats); mkHarness rejects any other forge";
    flakeOption = true;
    # New after the legacy settings.<section> snapshot froze (lib/legacy-settings-section.nix).
    legacySettingsExempt = true;
    nixSubPath = "prReviewFeedback";
    boxEnv = false;
  };
  prReviewBotFeedback = {
    env = "PR_REVIEW_BOT_FEEDBACK";
    group = "forge";
    default = false;
    kind = "bool";
    doc = "when enabled, bot-only review threads (every live comment from an automated reviewer) are read into PR_REVIEW_TEXT under a bot-only heading label instead of dropped (ADR 0082). Off by default: automated reviewers' threads stay dropped. Requires PR_REVIEW_FEEDBACK and a CODE_FORGE whose row is prReviewBotCapable (github only today); mkHarness rejects any other forge";
    flakeOption = true;
    # New after the legacy settings.<section> snapshot froze (lib/legacy-settings-section.nix).
    legacySettingsExempt = true;
    nixSubPath = "prReviewBotFeedback";
    boxEnv = false;
  };
  maxJobs = {
    env = "MAX_JOBS";
    group = "dispatch";
    default = 0;
    doc = "caps the wave size; 0 means uncapped";
    flakeOption = true;
    intKind = "nonneg";
    boxEnv = false;
  };
  continuousDispatch = {
    env = "CONTINUOUS_DISPATCH";
    group = "dispatch";
    default = false;
    kind = "bool";
    alias = "continuous";
    doc = "when enabled, dispatch runs as a long-running slot-refill loop instead of a single wave (#527): as each Box finishes, the launcher re-discovers the queue and refills the freed slot when the image-freshness probe (#526) reports fresh; a rebuild-needed result stops refilling, lets in-flight Boxes finish, and exits with the new documented code (see the exit-code table in docs/reference.md's Dispatch exit codes section). Off by default; applies to queue discovery only — ISSUE_NUMBER-claimed and selective dispatch ignore it. DEPRECATED: superseded by the daemon (apps.daemon, nix run .#daemon), which holds the pool as one single-Box launcher invocation per slot, each pinned to its own fetched revision, instead of one long-lived launcher process doing all the pool-holding itself (#3547); not removed — it stays available for operators who want no daemon at all";
    flakeOption = true;
    nixSubPath = "continuous.enable";
    boxEnv = false;
  };
  overlapGate = {
    env = "OVERLAP_GATE";
    group = "dispatch";
    default = "defer";
    doc = "declared ## Touches overlap policy: defer (hold a Dispatchable issue whose declared touch-set intersects an InProgress issue's, retrying once the collider completes), off (disable the check)";
    choices = [
      "defer"
      "off"
    ];
    flakeOption = true;
    boxEnv = false;
  };
  daemonApp = {
    env = "DAEMON_APP";
    group = "dispatch";
    default = ".#";
    doc = "flake app attribute the daemon re-invokes for each child Dispatch, pinned to the fetched revision -- the Consumer's own CLI app, e.g. .# or .#dogfood-bwrap; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonAwakeWindow = {
    env = "DAEMON_AWAKE_WINDOW";
    group = "dispatch";
    default = "";
    doc = "daily local-time span the daemon is allowed to start a new Box, as 'HH:MM-HH:MM IANA-zone', e.g. '22:00-06:00 Europe/London'; an end before the start wraps past midnight; empty (default) means always awake; gates only starting a Box -- one already running finishes regardless; the zone is explicit and never inherited from the host; `spindrift butler` also reads its zone, to decide the local day its own budget knobs (e.g. BUTLER_MAX_SWEEPS_PER_DAY) reset in";
    flakeOption = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonSelfApp = {
    env = "DAEMON_SELF_APP";
    group = "dispatch";
    default = ".#daemon";
    doc = "flake app attribute of the daemon itself, which the daemon evaluates at each fetched tip to notice its own build changed and halt -- distinct from DAEMON_APP, the child Dispatch app; a Consumer that re-exports the daemon under another attribute name (e.g. .#dogfood-bwrap-daemon) must set this to match; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonIdleFloor = {
    env = "DAEMON_IDLE_FLOOR";
    group = "dispatch";
    default = "5m";
    doc = "the jam gate's first wait: when a tracker-probed kind (dispatch, research) has open issues but none dispatchable, the wait before the daemon's first re-check, which is also the poll slice size while riding out the jam; each further consecutive check doubles the wait up to DAEMON_IDLE_CAP, and a kind whose child keeps exiting 3 then waits DAEMON_IDLE_CAP between checks; a kind with no tracker Demand probe (a tracker kind whose knobs the daemon can't read) is exit-driven and uses this as its whole no-work backoff instead; the butler sleeps until its next Chore is due (the next_due its last not-due child reported) and uses this only as the fallback backoff when that child reports none (a Chore held by a claim with no recorded claimant has no instant that lifts it, so it reports none and, when it is the only not-due Chore, the butler falls back too); a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonIdleCap = {
    env = "DAEMON_IDLE_CAP";
    group = "dispatch";
    default = "30m";
    doc = "ceiling the jam gate's doubling wait reaches, starting from DAEMON_IDLE_FLOOR, for a tracker-probed kind (dispatch, research); for an exit-driven kind (a tracker kind whose knobs the daemon can't read) it is the ceiling of the whole per-kind no-work backoff, and the butler's ceiling when a not-due child reports no next_due; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonProbeInterval = {
    env = "DAEMON_PROBE_INTERVAL";
    group = "dispatch";
    default = "";
    doc = "overrides every tracker's default Demand probe interval, the pause between the daemon's cheap ready-issue counts that start slots from tracker demand (blank keeps the per-tracker defaults: each tracker adapter declares its own, local 20s, forgejo 3m, github 60s, jira 5m); an override must be at least 1s; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonFailureBackoff = {
    env = "DAEMON_FAILURE_BACKOFF";
    group = "dispatch";
    default = "1m";
    doc = "wait a slot backs off for after an unclassified child failure before refilling itself; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonBreakerThreshold = {
    env = "DAEMON_BREAKER_THRESHOLD";
    group = "dispatch";
    default = 5;
    doc = "pool-wide unclassified failures within DAEMON_BREAKER_WINDOW that trip the circuit breaker and halt the whole daemon; a positive integer, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    intKind = "positive";
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  daemonBreakerWindow = {
    env = "DAEMON_BREAKER_WINDOW";
    group = "dispatch";
    default = "15m";
    doc = "trailing window the circuit breaker counts DAEMON_BREAKER_THRESHOLD unclassified failures within; a Go time.ParseDuration string, validated by the daemon at startup; read by the daemon only, the launcher itself ignores it";
    flakeOption = true;
    launcherIgnores = true;
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  researchReservation = {
    env = "RESEARCH_RESERVATION";
    group = "dispatch";
    default = 1;
    doc = "the count of running research Dispatches below which a starting daemon slot tries research before work, out of MAX_PARALLEL's pool -- an ordering preference, not a held seat: it never preempts a running child, and the slot is offered to work whenever research cannot start at that moment (nothing queued, rate-limit paused, jam-gated, or its Start budget spent; a stale research count is re-probed first), and either kind bursts into the whole pool when the other has backed off into an empty result; 0 is work-first with research on the leftovers, and a value equal to MAX_PARALLEL is research-first; read by the daemon only, the launcher itself ignores it, and inert when the daemon is restricted to one kind by its positional verb; must not exceed MAX_PARALLEL, which the daemon rejects at startup. Not a tuned final answer -- issue #3541 put the final default out of scope";
    flakeOption = true;
    launcherIgnores = true;
    intKind = "nonneg";
    # Postdates the ADR 0037 Pass 2 freeze -- never had a settings.<section>
    # alias to preserve, so no lib/legacy-settings-section.nix row.
    legacySettingsExempt = true;
    boxEnv = false;
  };
  mergePollInterval = {
    env = "MERGE_POLL_INTERVAL";
    group = "git";
    default = 30;
    doc = "seconds between merge-gate poll iterations; not a rate-limit lever — the gate is one strictly-serialized single-point GraphQL query at a time, only while a PR is actively landing (the cadence-sensitive pollers are the knobless continuous refill ticker and the daemon's Demand probe, overridden by DAEMON_PROBE_INTERVAL), and the interval is reused as four fixed-call-count delays (SUCCESS confirm, check-registration window, merge-blocked retry, fix-pass confirm) that stretch with it for zero rate-limit benefit — see docs/reference.md before bumping (issue #3249)";
    flakeOption = true;
    intKind = "nonneg";
    nixSubPath = "merge.pollInterval";
    boxEnv = false;
  };
  mergePollTimeout = {
    env = "MERGE_POLL_TIMEOUT";
    group = "git";
    default = 3600;
    doc = "total seconds to wait for CI green before abandoning the merge attempt";
    flakeOption = true;
    intKind = "nonneg";
    nixSubPath = "merge.pollTimeout";
    boxEnv = false;
  };
  spindriftPromptDir = {
    env = "SPINDRIFT_PROMPT_DIR";
    group = "agents";
    flag = "prompt-dir";
    doc = "host directory mounted over /agent/prompts for zero-rebuild prompt iteration";
    flakeOption = true;
    legacySettingsExempt = true;
    nixSubPath = "promptDir";
    boxEnv = false;
  };
  spindriftSkillsDir = {
    env = "SPINDRIFT_SKILLS_DIR";
    group = "agents";
    flag = "skills-dir";
    doc = "host directory of operator-provided skills for the headless agent, mounted read-only at /operator-skills and merged over the baked skills in the Driver's skills dir at Box startup, so an operator skill overrides a baked skill of the same name without erasing the rest";
    boxEnv = false;
  };
  autoFormat = {
    env = "AUTO_FORMAT";
    group = "agents";
    default = false;
    kind = "bool";
    doc = "when enabled, the implementor auto-detects and runs the project's formatter on changed files before each commit; skips silently when no formatter is found";
    flakeOption = true;
    nixSubPath = "format.enable";
    boxEnv = true;
    boxEnvOnly = true;
  };
  autoLint = {
    env = "AUTO_LINT";
    group = "agents";
    default = false;
    kind = "bool";
    doc = "when enabled, the implementor auto-detects and runs the project's linter on changed files before each commit, applying auto-fix then resolving remaining findings; skips silently when no linter is found";
    flakeOption = true;
    nixSubPath = "lint.enable";
    boxEnv = true;
    boxEnvOnly = true;
  };
  issueNumber = {
    env = "ISSUE_NUMBER";
    group = "issues";
    alias = "issue";
    doc = "dispatch only this issue number, bypassing the LABEL query; empty discovers by LABEL";
    boxEnv = false;
  };
  holdJitterSecs = {
    env = "HOLD_JITTER_SECS";
    group = "dispatch";
    default = 5;
    doc = "jitter seconds added to 429 hold duration to spread re-dispatch";
    flakeOption = true;
    intKind = "nonneg";
    nixSubPath = "retry.holdJitter";
    boxEnv = false;
  };
  transientBackoffSecs = {
    env = "TRANSIENT_BACKOFF_SECS";
    group = "dispatch";
    default = 30;
    doc = "base backoff seconds per retry for 529/overloaded and network transients";
    flakeOption = true;
    intKind = "positive";
    nixSubPath = "retry.transientBackoff";
    boxEnv = false;
  };
  transientRetryMax = {
    env = "TRANSIENT_RETRY_MAX";
    group = "dispatch";
    default = 3;
    doc = "max retries for transient exits (529/network backoff; consecutive 429 holds)";
    flakeOption = true;
    intKind = "positive";
    nixSubPath = "retry.transientMax";
    boxEnv = false;
  };
}
