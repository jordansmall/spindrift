# spindrift reference

Full technical reference for the spindrift harness. For first-time setup see
the [README](../README.md); for vocabulary see [`CONTEXT.md`](../CONTEXT.md).

---

## The `spindrift` CLI

`nix develop` (or `direnv allow`) puts a single `spindrift` binary on your PATH
— it is the primary surface, and everything runs through it:

| command                          | what it does                                                                    |
| -------------------------------- | ------------------------------------------------------------------------------- |
| `spindrift dispatch`             | launch one container per `ready-for-agent` issue, in dependency waves; exits with a distinct exit code (6) before claiming any issue if the required config-check tier fails, rather than silently marking issues agent-failed (issue #2568) |
| `spindrift dispatch 42 57`       | dispatch exactly these issues, bypassing the label/barrier gates                |
| `spindrift dispatch my-slug`     | same, for a local-tracker slug ID — see [Local issue tracker](#local-issue-tracker-issue_trackerlocal) |
| `spindrift dispatch --no-build`  | fail fast if the image is absent instead of building it first (split build/run) |
| `spindrift dispatch --yes`       | skip the confirmation prompt when dispatching unlabeled or off-route issues (alias `--force`)|
| `spindrift dispatch --continuous`| **deprecated**, superseded by [Daemon](#daemon) (issue #3547) — run dispatch as a continuous slot-refill loop; bare-flag alias for the `--continuous-dispatch` bool |
| `spindrift research`             | advise-only research dispatch: launch one container per `agent-research` issue, post a verdict comment, apply the terminal label — see [Research dispatch](#research-dispatch) |
| `spindrift research 42 57`       | research exactly these issues, same selective semantics as `dispatch <nums>`    |
| `spindrift research --self-contained` | review each issue from its body and comments alone, cloning no Target repo and needing no `REPO_SLUG` or `GH_TOKEN`; `dispatch` and `recover` reject it — see [Self-contained research mode](#self-contained-research-mode) |
| `spindrift butler [--chore <name>]` | one-shot butler sweep of the first due enabled Chore (`BUTLER_CHORES` order), or only the one named — claims the Chore's Ledger, scans the next slice of the tree, runs one advise-only Box, files findings (the host, never the Box, may promote a finding to `ready-for-agent` or land it as a patch PR, ADR 0057; both opt-in, off while `BUTLER_MAX_PROMOTIONS_PER_DAY` / `BUTLER_MAX_PATCHES_PER_DAY` stay `0`), writes a done Ledger commit; exits "no work" (2) if none is due — `local`, `github`, or `forgejo` forge, see [Butler](#butler) |
| `spindrift preview [issue...]`   | dry run: show what `dispatch` would pick up, and the wave ordering               |
| `spindrift build`                | realize/load the agent image (or store closures) without running any agent      |
| `spindrift recover <issue>`      | re-run the merge gate for one issue (adopt a stranded `agent-in-progress`, or land a parked relay) |
| `spindrift recover`              | with no issue, land one `agent-failed` issue whose outbox holds a `seam.bundle` from a run that self-reported `status=ready` (from its land pass, if it ran a review loop), has no open PR, has a free host claim, and is outside its backoff and under `MAX_RECOVER_ATTEMPTS` for that bundle; exits 2 when none qualifies, 7 on an operator stop; `github`/`forgejo` only, refused on `local` (ADR 0039) |
| `spindrift doctor`               | run the preflight checks a dispatch depends on — see [`spindrift doctor` checks](#spindrift-doctor-checks) |
| `spindrift reconcile`            | bookkeeping sweep: on any PR-capable Code Forge, record a late merge for each Dispatch Record whose PR was left open at settle and has merged since (see [Stats](#stats)); on a local tracker, also close issues whose recorded `landing` PR merged and reset an orphaned `InProgress` issue to `Dispatchable` (ADR 0029). Also auto-invoked at the end of a `dispatch` run that names no issues (under the daemon, the daemon sweeps instead) — see [`reconcile`: late merges and closing a local issue](#reconcile-late-merges-and-closing-a-local-issue) |
| `spindrift stats [--json] [--reingest] [--root <dir>]... [--since <time>] [--kind <kind>] [--include-inferred=false] [--by <dimension>[,<dimension>...]]` | per-role Dispatch cost summary read from the logs under `.spindrift` (notional API-equivalent USD), optionally grouped by revision, model, driver, agent (subagent), prompt hash, or knob; `--json` emits one Record per line — see [Stats](#stats) |
| `spindrift registry discover <repo-dir> <routes-file>` | write a registry routes file (ADR 0045) by scanning the Target repo's own committed registry config, setup-time only, by the operator — see [Registry route discovery](#registry-route-discovery) |
| `spindrift connectors accept [<baseline-file>]` | write every Connector's current grant (Routes, credential, scheme, base, Git remote, axes) into the Route baseline file, default `./spindrift-connector-routes.json` (ADR 0073) |
| `spindrift --help`               | concise usage: subcommands, common flags, and pointers to the full reference    |
| `spindrift --help --all`         | the full flag reference, grouped by category (the terminal form of `man spindrift`) |
| `man spindrift`                  | the manual page (installed alongside the binary on your PATH)                    |
| `spindrift --version`            | installed version and revision                                                  |

### `spindrift doctor` checks

The checks `spindrift doctor` runs, grouped by what it probes. It also
sweeps orphaned Connector sandboxes first ([Connector
sandbox](#connector-sandbox)); the sweep never changes its verdict.

**Configuration and required knobs**

- Configuration validity: the same required-knob/driver/cross-knob checks
  `dispatch` gates on (issue #2559) — one status line per check, plus a
  remedy line for a failing one, unless its remedy just repeats the error.
- Passed `--butler`, doctor additionally validates the butler's own config
  (a Filer, a `CODE_FORGE` with a Ledger,
  `BUTLER_CHORE_CLASSES`, the sweep-vs-day cap relationship, `BUTLER_EVERY`,
  `BUTLER_CLAIM_TIMEOUT`, `DAEMON_AWAKE_WINDOW`), failing with exit 2 like
  any other required check (issue #3920).

**Repository and runtime**

- `issue-tracker` and `code-forge`, required: forge credentials and
  repository connectivity for the Issue Tracker and the Code Forge. These
  rows fail fast — a failure here ends the report.
- Base-branch protection: fatal if `MERGE_MODE` isn't `manual` and the base
  branch isn't protected, advisory otherwise (issue #2570). A fatal result
  is reported inline and then deferred rather than ending the report, so
  the `recoverable-issues` row, label rows, and interactive create-label
  offer below still run (issue #2798).
- `recoverable-issues`, required: counts the issues wearing the recoverable
  state label and names `spindrift recover <issue>` as the way to land each.
- `repo-name`, advisory: warns when the code forge's canonical repository
  name (GitHub `nameWithOwner`, Forgejo `full_name`) differs from
  `REPO_SLUG`, such as after a rename. The comparison is case-sensitive, as
  git's path match is, so a case-only difference warns. The remedy names
  `REPO_SLUG` / `--repo-slug` / `forge.repoSlug`. The code forge is the
  source because the scoped git credential belongs to it; a tracker probe
  may echo the configured name, and Jira has no slug. Skipped for push-only
  forges (`CODE_FORGE=git`, `local`), whose probe answers no repo slug
  (issue #7467). On GitHub and Forgejo a rename or transfer of the tracker's
  repository instead fails as a connectivity error, not this row, because
  their APIs answer every call for the old path with a redirect (GitHub's
  confirmed live, a 301 to `/repositories/<id>`; Forgejo's read from its
  source, not yet confirmed against a live instance): the `issue-tracker` row
  names `REPO_SLUG`, and the `code-forge` row names the new slug only when
  Forgejo is the code forge alone (a different tracker), as the first failure
  stops the run. Outside doctor, a GitHub REST call on a `/repos/` route
  under the old slug, tracker or forge, fails the same way, naming the likely
  rename and `REPO_SLUG` rather than a bare `status 301` (issue #8030).
- `recover kind`, always ok: reports whether the daemon's recover kind is on
  (`CODE_FORGE` github, forgejo or a third-party forge with a read-only Box,
  which relays the outbox bundle) or off, and when off, the `CODE_FORGE` and
  `BOX_FORGE_AND_ISSUE_ACCESS` in effect and that a stranded issue needs
  `spindrift recover <n>` (issue #4656).
- Container runtime readiness — advisory only (issue #2561).

**Labels**

On a tracker with no label registry (`local`, `jira`) doctor skips this whole
group and offers to create nothing; `--verbose` shows one `label check skipped`
row.

- The four triage labels, required. Also required when the run needs them:
  `agent-review-finding` on a read-only work deployment with a Filer, and the
  butler or research labels under `--butler`/`--research`.
- The seven `agent-research*` labels (ADR 0022, ADR 0041), advisory.
- The three `agent-priority-*` labels (ADR 0040), advisory.
- `agent-ambiguous-spec`, advisory.
- The butler pair `agent-butler-finding` (ADR 0056) and `agent-butler-patch`
  (ADR 0057), advisory unless `--butler` promotes them (`agent-butler-patch`
  only while the patch rung is on: `BUTLER_MAX_PATCHES_PER_DAY` above 0 and a
  `github`/`forgejo` tracker naming the same backend as `CODE_FORGE`).
- `agent-tuning-finding` (ADR 0062), advisory unless `--butler` promotes it,
  and then only while `tuning` is in `BUTLER_CHORES` on a tracker with a
  label registry (`github`/`forgejo`).
- `agent-flake-finding`, advisory. Settle files it when a no-op fix pass's
  single CI re-run at an unchanged head turns green (a CI flake); a re-run of
  a never-started check files none. It is deduplicated on check and test, so
  a repeat comments on the existing issue, and it never carries a dispatch
  label: a human promotes it to `ready-for-agent`.
- When run interactively (TTY attached) and labels are missing, doctor
  offers to create them, with the prompt itself stating the
  required/advisory tier counts and what declining each means; in CI (no
  TTY), missing required labels are fatal.

**Runner-specific rows**

- When the configured runner kind (`RUNNER_KIND`) is bwrap, three
  capability checks — `bwrap-overlay-support`, `bwrap-network-isolation`,
  `bwrap-cgroup-delegation` — each Tier mirroring the real launch-time gate
  for the current config, reporting Required vs Advisory severity for
  operator visibility (these rows are informational only and never affect
  `spindrift doctor`'s exit code), except `bwrap-cgroup-delegation`, which
  is always Advisory since bwrap degrades gracefully without cgroup
  delegation (ADR 0042, issue #2671). `bwrap-network-isolation` does not
  stop at finding `pasta` on PATH: it starts pasta with the exact hardened
  flags a Box launch uses and checks, inside the resulting namespace, for an
  UP non-loopback interface with an IPv4 address carrying an IPv4 default
  route (issue #5983). It fails distinctly when pasta is missing, when pasta
  cannot run the probe in a network namespace at all (a passt that rejects
  the launcher's flags, or a host or enclosing sandbox that bars
  unprivileged user/network namespaces), and when the namespace comes up
  with no usable network, each naming the
  `--network-mode host` opt-out; the launch gate runs the same probe. The
  probe also fails, rather than hangs, when pasta does not exit within 60s
  (the passt SIGCHLD race, issue #7884, where pasta loses its child's exit and never
  exits), naming a patched or newer passt or `--network-mode host` as the
  remedy.
- For every non-bwrap runner kind (never under bwrap), a
  `podman-machine-memory` row, Required tier — unlike the bwrap rows above,
  which stay informational, this row's failure fails `spindrift doctor`
  with exit 2 (issue #3544, issue #3537) — see [Podman machine
  RAM](#podman-machine-ram).

**Launch-gate registry rows**

Doctor renders the ordered launch-gate registry (issue #2942) as
`ok: <name>` / `MISSING: <name>: <error>` pass/fail rows; like every
`ok:` row, a passing gate prints only under `--verbose`. Four always
apply — `read-only-capability`, `network-mode-runtime`,
`pr-review-feedback` (the gate that refuses `PR_REVIEW_FEEDBACK` on a
`CODE_FORGE` whose row is not `prReviewCapable`; see [PR review
feedback](#pr-review-feedback)), and `signal-carrier-network-mode` (the gate that refuses
`--box-signal-carrier socket` — or the flag left unset, which now means
`socket` — under `NETWORK_MODE=none`, the one pairing the socket carrier
can never work under; see [Signal
socket](#signal-socket-box_signal_carriersocket)). These are the same gates
`dispatch`'s bootstrap and `preview` enforce before launching a Box.

**Registry-proxy rows**

- When `REGISTRY_PROXY_ROUTES_FILE` (ADR 0045) is set, a
  `registry-route-credential[<match-host>]` and a
  `registry-route-origin[<match-host>]` row per declared route, so a broken
  credential or a malformed `upstream-origin` names the offending route
  directly.
- An advisory `registry-route-runtime[<match-host>]` row per route, reporting
  the runtime the route's Ecosystem Strategy runs on and whether the Runtime
  trust table covers it (`npm: Node (supported)`), or `no derived ecosystem,
  exempt from Runtime trust` for a Declared-path route, or a host-rooted route
  with its own `upstream-origin` and no derived ecosystem. It reports degraded
  when the route's upstream derivation failed, as when no Target-repo checkout
  is available. It is advisory, and fails only under Intercept Binding when
  the runtime has no row (ADR 0079).
- An advisory `registry-route-drift` row reporting any host the repo names
  that no route covers (ADR 0045) — under `CODE_FORGE=local` sourced from
  the Accumulation repo's own `BASE_BRANCH` ref (ADR 0033), the same
  dispatch snapshot a Box would clone, skipping the row when that repo or
  ref isn't available; under every other Code Forge, only when invoked
  inside a checkout whose `origin` remote matches the configured Target
  repo (the same-repo/dogfood case) (issue #3311) — see [Registry route
  discovery](#registry-route-discovery). Under `CODE_FORGE=forgejo` that
  remote match compares hostnames only and ignores any `FORGEJO_BASE_URL`
  port, since the web and git ports are independent (issue #8019). That
  differs from [the forgejo Connector](#the-forgejo-connector)'s filed-issue
  and PR URL check, where a non-default port must match exactly.
- An advisory `registry-route-profile` row (ADR 0071), read from the same
  Target-repo snapshot as `registry-route-drift`, and skipped whenever that
  row is skipped:
  for each route whose host matches a Host profile by host pattern or by
  the path of the registry URL the repo declares, it warns when the
  route's `auth-scheme` differs from the profile's, or when a profile
  sibling path for an ecosystem the route serves is not admitted by the
  route's derived path-set or `allow`. It makes no network probe and never
  fails doctor, so a deliberate departure from a profile doesn't block a
  launch.
- An advisory `registry-route-declared[<match-host>]` row per Declared-path route
  (ADR 0079), always warning that its `allow` prefixes are not checked for
  drift, since no Ecosystem Strategy reads its ecosystem's config. On a host a
  Strategy derives, it instead names the Strategies and the derived subtrees
  the pin leaves out. It appears even when the drift row is skipped for want of
  a Target-repo snapshot, just without that list.
- A `registry-proxy-transport` row naming which transport (`unix socket` or
  `tcp`) a dispatch would use to reach the launcher-side registry proxy,
  probed through the identical seam a dispatch itself calls (issue #3111)
  so the reported answer can't drift from what a real dispatch does —
  `not configured`, with no probe run at all, when
  `REGISTRY_PROXY_ROUTES_FILE` is unset, and always Advisory, since both
  transports are working outcomes (issue #3114).

**Signal socket transport**

Last of all the rows, when `BOX_SIGNAL_CARRIER` resolves to `socket` —
set to it or left unset, since `socket` is the default; never under an
explicit `log`, where the row does not print at all — a
`signal-socket-transport` row naming the same transport verdict (`unix socket` or `tcp`) probed through the
identical seam a dispatch uses for its Signal socket, always Advisory so it
never affects the exit code, degrading under `NETWORK_MODE=none` regardless
of transport (no probe run at all), under `NETWORK_MODE=no-host-loopback`
when the probe finds no unix socket path, or on an indeterminate probe —
see [Signal socket](#signal-socket-box_signal_carriersocket).

**Connector routes**

For the network Connector row the configured `CODE_FORGE` or `ISSUE_TRACKER`
reads through, a `connector-routes[<name>]` row listing the credential knob it
attaches, that knob's env var and the Route table, and a `connector-routes-widened[<name>]`
row diffing the grant against the accepted baseline. Both are always Advisory
and never affect the exit code (a refused third-party Connector fails
evaluation before doctor runs); see
[Reviewing a widened grant](#reviewing-a-widened-grant).

**Output conventions**

- Every failing row rendered through `Reporter.Results`
  (`cmd/launcher/internal/doctor/report.go`), plus the failing label rows,
  which share the same `rowPrefix` helper, is prefixed `MISSING:` when its
  Tier is Required or `advisory:` when its Tier is Advisory. Every line
  written outside those two paths spells its own prefix or none — for
  example the launch-gate rows above, the runtime row, the label-section
  summary and label-creation lines, and the label-section error a deferred
  repo-state failure re-prints — so a fatal gap reads apart from an
  informational one without waiting for the aggregate summary line (issue
  #2723, issue #3362). The connectivity row the fail-fast path stops on
  writes nothing to stdout at all: its error, carrying the row's remedy
  when it has one, goes to stderr instead (issue #3792).
- The one exception to that prefix rule is a Required-tier check whose
  probe couldn't determine the answer (say, a permission error reaching
  the thing being probed, rather than a definitive absence): that row
  still renders `advisory:` and does not fail the run, because doctor
  never reports a hard failure it isn't sure of (issue #2962).
- Quiet by default (issue #3777): a healthy run writes nothing to stdout
  and exits 0. Without the flag, the only things that still print are
  `MISSING:` rows and their `remedy:` lines, the interactive create-label
  prompt (with the advisory labels it offers re-listed immediately above
  it, since their own rows were suppressed), the `created:` lines, and the
  still-missing-after-creation lines. `ok:` rows and `advisory:` rows —
  including a Required row demoted to advisory by an indeterminate probe
  (issue #2962) — print only under `--verbose` or its short form `-v`.
  Together `--verbose`/`-v` reproduce the full pre-#3777 report; exit
  codes and the on-failure stderr summary are unchanged, so a redirected
  stdout still loses nothing.
- A distinct exit code per failure class — see [exit
  codes](#spindrift-doctor-exit-codes) — and, on any failure, a stderr
  summary that stands alone even with stdout redirected (issue #2569).
- An unrecognised flag or argument is a usage error on stderr with exit 1.

### `spindrift doctor` exit codes

A scriptable, distinct code
per failure class — never a flat 0/1 — so automation can branch without
parsing stderr strings; on any non-zero exit, stderr alone (independent of
stdout, which by default carries only the `MISSING:` rows and the other
still-printed passthrough lines, or the full `ok`/`MISSING`/`advisory` report
under `--verbose`/`-v` — issue #3777) explains the
failure, and, for missing labels, names every missing label. A configuration
problem (exit 2) enumerates every simultaneously-broken required knob, not
just the first — none of those checks are network probes, so doctor runs
every one instead of stopping at the first failure the way `dispatch`'s own
fail-fast gate does, and each enumerated required-row failure carries its
row's indented `remedy:` line too, subject to the same
suppress-if-it-repeats-the-error rule —
`dispatch`'s own fail-fast configuration abort carries that remedy line as
well (issue #2886); the connectivity probes (exit 3) stay fail-fast, since
each is a live network call and a later one is moot once an earlier one has
already failed; the fail-fast scope stops there, though — once connectivity
is confirmed, the branch-protection and recoverable-issue rows both always
run, and a failing branch-protection row is reported inline and then
*deferred* rather than returned immediately, so the
recoverable-issue count, the label rows, and the interactive create-label
offer all still run in the same invocation, letting a first-time-setup
operator fix the labels from the same run that told them the base is
unprotected; the run still exits non-zero for the unprotected base, with the
deferred branch-protection (or recoverable-issue) failure taking precedence
over any later failure in the same run — a missing-label failure or a later
connectivity failure (exit 3) alike — with that later failure still reported
on stdout rather than silently dropped (issue #2798). A bare deferred branch-protection
failure carries no exit-code sentinel of its own, so today it lands on exit 1
("reserved for internal/unclassified errors" below) rather than a
dedicated code:

These codes are scoped to `doctor` alone and deliberately disagree with the
numbers `dispatch`'s own exit codes use for its unrelated exit 2/3/4 (queue
empty, none dispatchable, image stale; see [Dispatch exit
codes](#dispatch-exit-codes)) — the two vocabularies are never compared to
each other, so the collision is not a conflict to resolve.

| exit | meaning |
|------|---------|
| 0    | healthy — required checks passed; advisory findings (missing research/priority/ambiguous-spec/butler labels unless promoted by `--research`/`--butler`, runtime not ready, etc.) are allowed, and their rows print only under `--verbose`/`-v` — except the advisory labels re-listed above the interactive create-label prompt and the still-missing-after-creation lines, which print either way (see [`spindrift doctor` checks](#spindrift-doctor-checks)) |
| 1    | reserved for internal/unclassified errors |
| 2    | configuration invalid — a non-secret knob set in `doctor`'s environment (every other verb exits 6 on it), an `--input` document that cannot be read or parsed (other verbs exit 1), or the same required-knob/driver/cross-knob validation `dispatch` gates on, minus runtime readiness (advisory here, per exit 0 above, even though `dispatch` itself still requires it before launching a Box); also fires when `podman-machine-memory` fails (the podman machine is undersized for `MEMORY_LIMIT` × `MAX_PARALLEL`, issue #3544), since that row is classified alongside the required-knob checks |
| 3    | auth or connectivity — the issue tracker or code forge could not be reached, or a Required label's create call failed (the work tier, or a tier promoted by `--butler`/`--research`; an advisory-tier label create failure does not fail the check and still exits 0; its row prints only under `--verbose`/`-v`) |
| 4    | required checks failed or declined — one or more required labels are missing and were not created (the four triage labels, plus any label the run requires: the `--butler`/`--research` tiers, or `agent-review-finding` on a read-only Filer deployment), whether declined at the interactive prompt, missing in non-interactive (CI) mode, or still missing after a create attempt |

The optional `--butler` flag additionally runs the butler's own config checks
(the same ones `spindrift butler` gates a sweep on — `BUTLER_CHORES`,
`BUTLER_EVERY`, `BUTLER_CLAIM_TIMEOUT`, `DAEMON_AWAKE_WINDOW`, and the rest);
a failure there folds into exit 2 above, same as any other configuration-invalid
case (issue #3920).

Passing `--butler` also promotes `agent-butler-finding` from advisory to
Required (`agent-butler-patch` too, but only while the patch rung is on, since a
zero `BUTLER_MAX_PATCHES_PER_DAY` cap never applies it, and
`agent-tuning-finding` only while `tuning` is in `BUTLER_CHORES` on a tracker
with a label registry), and `--research` does
the same for the research tier, so those missing labels exit 4 like a missing
triage label (create prompt included). The daemon's startup preflight passes
each flag for the kind it runs (issue #4400), except that `--research` is passed
only when the operator explicitly selected the research kind; a plain
`spindrift doctor` keeps both tiers advisory. A read-only work deployment with a
provisioned Filer also requires `agent-review-finding` with no flag, since the
host files the findings the Box relays and its label must exist. An
`ISSUE_TRACKER` with no label registry (`local`, `jira`) adds none of these
extra Required labels: it cannot list or create one ahead of time, so the
label appears on first filing instead (issue #4400). Doctor skips the label
check there entirely — the four triage labels included — and offers to create
none (issue #5460). `agent-butler-patch` is likewise Required only when the
patch rung is on: the tracker and `CODE_FORGE` must be a matching
`github`/`forgejo` pair that can actually land patches.

Every runtime knob is also a `--flag`. Precedence is **flag > flake `settings`
> baked default** (ADR 0020): nix renders the resolved `settings` values (plus
image/agent-file artifacts, and any Connector Driver rows) into one Launcher
input document, passed to the
binary via `--input`; an explicit flag overrides it. A knob env var is no
longer read: the launcher (every verb, `--help` included; only `--version`
still answers) exits 6 (`config-invalid`; `doctor` exits 2)
before doing any work when a non-secret knob is set in its
environment, one line per knob naming the flag and settings path to use
instead (issue #6623, finishing the staging ADR 0020 began with a warning).
Env carries only secrets and internal launcher→Box plumbing (`DRIVER`, the
`SPINDRIFT_*` internals); see [`MIGRATING.md`](../MIGRATING.md).
A set-but-empty bool knob (e.g. `--auto-format=false`) is an explicit off that
beats a document value of on. One rule decides it, and it also decides which
empty env values trip the exit-6 check above: a knob's empty value counts as
set when its kind is bool or its schema entry declares `emptyDisables`
(`MEMORY_LIMIT`, `PIDS_LIMIT`, `MERGE_GUARD_PATHS`); for every other knob an
empty env value still means unset and is ignored (issues #4290, #4398, #5077).
`spindrift --help` stays scannable; the full generated table lives in
`man spindrift` (and `spindrift --help --all` for the same thing in the
terminal). Bare `spindrift` with no subcommand — or an unrecognized
subcommand — prints this concise help instead of dispatching; `dispatch`
remains the sole way to drain the work queue, `research` the sole way to
drain the research queue.

> **Removed in v0.5.0 (see [`MIGRATING.md`](../MIGRATING.md)):** `nix run
> .#run` and `nix run .#build` no longer exist as flake outputs; use
> `spindrift dispatch` / `spindrift build` instead.

If you use **direnv**, the template's `.envrc` (`use flake`) activates the dev
shell automatically on `cd` — no manual `nix develop` needed.

`spindrift build` **realizes** the image derivation and then loads it into your
container runtime. On a host with a Linux builder (any Linux machine, or a Mac
with a Linux builder configured) it realizes the image directly. On a stock Mac
— no Linux builder — it transparently falls back to building the image inside an
**ephemeral Nix container** on the same runtime it already requires, keeping a
named `/nix` volume so rebuilds stay incremental. Either way the result is
`spindrift:latest`, loaded and ready for `spindrift dispatch`. If the host has
neither a Linux builder nor a container runtime, `spindrift build` exits with
instructions.

---

## Configuring the harness

### Option surface

`mkHarness` is the engine; `perSystem.spindrift.*` is a flake-parts shim that
exposes most — not all — of its arguments as declared options (`lib/flakeModule.nix`).
The NixOS module system rejects undeclared options, so the **scope** column
below marks which knobs only exist as `mkHarness` function arguments. Unset
shared options fall through to `mkHarness`'s own defaults. `system` is neither
a declared option nor an `mkHarness`-only argument: it's **auto-supplied** by
flake-parts itself and passed through, so setting
`perSystem.spindrift.system` errors the same way an `mkHarness`-only option
would. For the options the shim does declare, the `spindrift` CLI it
produces is byte-identical to the one from the equivalent direct
`mkHarness` call — the shim forwards them into that same call, and two
checks compare the two resulting store paths for the configs they
instantiate; that guarantee covers the CLI, not every app a harness
exposes.

The table below documents `mkHarness`'s named *parameters*, plus `settings`
— a **flake-module only** option with no `mkHarness` parameter counterpart
(`mkHarness` takes the domain-tree knobs through its `defaults` argument
instead) — together making up the versioned Consumer contract (ADR 0010).
The function's *return value* is a separate surface: only `image`,
`spindrift`, `packages`, and `apps` are in-contract, and everything else
lives under the out-of-contract `internals` attrset (see [Calling
`mkHarness` directly](#calling-mkharness-directly)).

<!-- BEGIN GENERATED OPTION SURFACE TABLE -- nix run .#regen -- DO NOT EDIT -->
| option      | domain path | scope          | type                        | default            | meaning                                                              |
| ----------- | ----------- | -------------- | --------------------------- | ------------------ | -------------------------------------------------------------------- |
| `nixpkgs`   | `perSystem.spindrift.infra.nixpkgs` | shared         | flake input                 | your `nixpkgs`     | locked nixpkgs the image and host commands build from                |
| `system`    | — | **auto-supplied** | string                   | perSystem's system | your host system; mapped to its Linux twin for the image; see the note above (`lib/flakeModule.nix`) |
| `overlays`  | `perSystem.spindrift.infra.overlays` | shared         | list                        | `[]`               | overlays applied to the instantiated nixpkgs                         |
| `config`    | `perSystem.spindrift.infra.config` | shared         | attrs                       | `{ allowUnfree = true; }` | nixpkgs config attrs                                          |
| `packages`  | `perSystem.spindrift.infra.image.packages` | shared         | `pkgs -> [pkg]`             | `[]`               | project build/test tools baked into the image (the toolchain surface)|
| `prefetch`  | `perSystem.spindrift.infra.image.prefetch` | shared         | shell snippet               | `""`               | runs in the work tree after the clone, to warm dependency caches; failures are non-fatal |
| `prompt`    | `perSystem.spindrift.agents.prompt` | shared         | string                      | bundled starter    | agent prompt template baked into the image; changing it requires a rebuild (`spindrift build`). The SPINDRIFT_OUTCOME contract is harness-owned: `spindrift build` appends it automatically if a custom `prompt` omits it (idempotent — a prompt that already has it is untouched) |
| `scoutPrompt` / `reviewPrompt` / `filerPrompt` | — | **`mkHarness` only** | string | bundled starters | system prompts for the read-only scout and reviewer subagents and the opt-in filer subagent (see [Filer](#filer)); not settable on `perSystem.spindrift.*` — override at runtime via `--prompt-dir` regardless of which caller baked the image |
| `skills`    | `perSystem.spindrift.agents.skills` | shared         | list of path/derivation/`{ name; src; }` | `[]`  | skills baked into the image at the fixed `/agent/skills` path alongside the harness-owned skills (e.g. `auto-format`, `auto-lint`, `check-hygiene`, `code-comments`, baked regardless of this list), each as a `<name>/SKILL.md` directory (the only layout Claude Code discovers — a flat `<name>.md` is ignored) so the headless agent can `/invoke` them; a `{ name; src; }` content entry (name + SKILL.md body; the name must match `[A-Za-z0-9._-]+` and not be `.` or `..`, else evaluation fails, issue #5022) is realized with the image's own Linux `pkgs` rather than copied from a pre-built host derivation, keeping the agent-image drvPath host-independent (issue #597); the `box` binary copies both into the Driver's actual runtime skills dir at box startup, then copies `SPINDRIFT_SKILLS_DIR` (staged at `/operator-skills`) over the top so runtime overrides win without erasing the baked set (issue #2489) |
| `settings`  | — | **flake-module only** | submodule, grouped by section (see below) | `{}` | **deprecated** compat shim (ADR 0037): every schema-generated knob is now a first-class option in the domain tree below; this submodule still works pre-1.0 (forwards with an eval warning) but new config should use the domain paths directly |
| `runtime`   | `perSystem.spindrift.infra.runtime` | shared         | `"podman"` \| `"docker"` \| `"rancher"` \| `"bwrap"` | `"podman"` | runner the `spindrift build`/`dispatch` commands drive: an OCI runtime (`rancher` is an alias for Rancher Desktop's containerd mode, driven via `nerdctl`), or the daemonless bubblewrap sandbox (`bwrap`, Linux-only, no image build/load) |
| `driver`    | `perSystem.spindrift.agents.driver` | shared         | string                      | `"claude"`         | **Deprecated** (ADR 0064): set `agents.drivers.<name>` instead; the top-level form still works and warns. The attribute name is the Driver; see [Several Drivers side by side](#several-drivers-side-by-side). The agent CLI Driver baked into the image and threaded to the launcher (ADR 0009); `"claude"` (default), `"opencode"` and `"pi"` are the Drivers today. A non-`claude` Driver realises its own `spindrift-<driver>` image (e.g. `spindrift-opencode`) so per-Driver artifacts never collide. An ambient `DRIVER`, exported or set in `harness.env`, never overrides it: the launcher and daemon warn, naming both values, and use the baked one (issue #5050). To build several Drivers from one flake see [Several Drivers side by side](#several-drivers-side-by-side) |
| `nixInBox`  | `perSystem.spindrift.infra.nix.inBox` | shared         | bool                        | `true`             | bake a usable nix (binary + registered store DB + sandbox-off, `cores = 4`-bounded config) into the box so `nix flake check` / `nix develop` work inside it; set `false` for a lean, nix-free image (ADR 0008); `nixStoreWritable` requires it |
| `nixStoreWritable` | `perSystem.spindrift.infra.nix.storeWritable` | shared  | bool                 | `false`            | self-test mode (ADR 0018): make `/nix/store` itself (not its existing contents) agent-writable so in-box `nix flake check` can substitute/build new paths instead of hitting EACCES; new paths live only in the container's ephemeral copy-on-write layer. Not hermetic — the entrypoint prints a loud `==> WARNING`; both runners support it (ADR 0042) — bwrap overlays an ephemeral tmpfs upper on the store instead. Requires `nixInBox` (`infra.nix.inBox`); setting it without in-box nix is rejected at evaluation (issue #6136) |
| `extraClosures` | `perSystem.spindrift.infra.image.extraClosures` | shared     | `pkgs -> [pkg]`         | `[]`               | extra derivations, as a function of the (Linux) `pkgs` (like `packages`), whose closures are baked into the image and registered in the store DB alongside the runtime closure, so in-box nix sees them as already present (ADR 0018). Pre-warms the OCI image's store only; there the paths' binaries also land on PATH, but only as a side effect not to rely on. A bwrap Box ignores it: the Box already sees the host's `/nix/store` (ADR 0042), so there is nothing to pre-warm, and its agent closure never includes these paths, so they never reach its PATH. A tool meant for PATH belongs in `packages` |
| `nixBuilderImage` | — | **`mkHarness` only** | string        | `"docker.io/nixos/nix@sha256:bf1d938835ab96312f098fa6c2e9cab367728e0aad0646ee3e02a787c80d8fb8"` (pinned reference — the real default lives in `lib/build-constants.nix`) | Nix image `spindrift build` uses as a fallback Linux builder when the host can't realize the image; pinned by digest for supply-chain safety (see [Building on macOS](#building-on-macos)) |
| `imageAttrName` | — | **`mkHarness` only** | string | `"agent-image"` (OCI) / `"agent-closure"` (bwrap) | flake package attribute the image (OCI) or closure (bwrap) is exposed under, and the one the baked freshness probe's `FLAKE_IMAGE_ATTR` names; a second Harness in one flake needs its own so the two do not collide (ADR 0064) |
| `roster`    | `perSystem.spindrift.agents.models.roster` | shared         | list of subagent-entry attrs | `lib/roster.nix`'s `defaultRoster` | **Deprecated** (ADR 0064): set `perSystem.spindrift.agents.drivers.<name>.models.roster` instead; the top-level form still works and warns. See [Several Drivers side by side](#several-drivers-side-by-side); supersedes the four legacy model knobs; see [Subagent roster](#subagent-roster) |
| `byName`    | `perSystem.spindrift.agents.models.byName` | shared         | attrset of `{ model?; effort?; }` keyed by roster entry name | `{}` (this row is the `mkHarness` parameter; the flake option, `agents.models.byName`, defaults to `null`) | **Deprecated** (ADR 0064): set `perSystem.spindrift.agents.drivers.<name>.models.byName` instead; the top-level form still works and warns. See [Several Drivers side by side](#several-drivers-side-by-side); name-keyed model/effort shorthand (issue #2560), forwarded into `defaultRoster`; only takes effect when `roster` is unset; no flat `perSystem.spindrift.byName` alias — see [Subagent roster](#subagent-roster) |
| `drivers`   | `perSystem.spindrift.agents.drivers` | per-Driver map | attrset of Driver entries keyed by Driver name | `{}` | Drivers built side by side (ADR 0064); each entry holds only the Driver-valued settings, at their agents-relative paths; see [Several Drivers side by side](#several-drivers-side-by-side) |
| `defaultDriver` | `perSystem.spindrift.agents.defaultDriver` | shared | string | `null` | the Driver behind `apps.default` and `apps.daemon`; inferred with one declared Driver, required with several |
<!-- END GENERATED OPTION SURFACE TABLE -->

Every knob settable on `perSystem.spindrift.*` — schema-generated run
default or hand-declared structural option alike — is a first-class option
directly under `perSystem.spindrift.<domain>.*` (ADR 0037): `agents`,
`git`, `issues`, `forge`, `dispatch`, `infra`. Every remaining row above
has no domain path, across three different reasons: the **`mkHarness`
only** rows (the combined `scoutPrompt`/`reviewPrompt`/`filerPrompt` row,
`nixBuilderImage`, and `imageAttrName`) aren't reachable from the flake
module at all; **auto-supplied** `system` binds to flake-parts' own
per-system value, not a domain-tree knob; and **flake-module only**
`settings` is itself the deprecated compat shim (ADR 0037) that forwards
*into* the domain tree below, so it has no domain path of its own to
show. The flake surface bakes run knobs into the Launcher input document
the `spindrift` CLI passes to the launcher binary via `--input`; an
explicit `--flag` at dispatch time re-points a value without a rebuild.
Domain names are the same headings as `spindrift --help --all`, so the
flake surface stays in lockstep with the CLI help. Unknown domain or knob
names are rejected at eval time by the NixOS module system.

Every option on the domain tree — schema-generated or structural alike —
has its own entry in [`docs/flake-options.md`](flake-options.md), with its
type, default, and description. The old `settings.<section>.<knob>`
spelling still works pre-1.0 as a deprecated alias (`lib/flakeModule.nix`'s
`settingsOption`, forwarded with an eval warning) but is retired at the 1.0
boundary — new config should use the domain paths directly.

Each binding below sets a domain-tree path under your Consumer flake's own
`perSystem.spindrift`:

```nix
# BEGIN GENERATED SETTINGS EXAMPLE LABELS -- nix run .#regen -- DO NOT EDIT
issues.labels.dispatch   = "ready-for-agent";
issues.labels.inProgress = "agent-in-progress";
issues.labels.failed     = "agent-failed";
issues.labels.complete   = "agent-complete";
# END GENERATED SETTINGS EXAMPLE LABELS
# BEGIN GENERATED SETTINGS EXAMPLE CONFIG -- nix run .#regen -- DO NOT EDIT
git.baseBranch         = "main";
git.branchPrefix       = "agent/issue-";
git.merge.policy       = "manual";
git.merge.guardPaths   = ".github/**,.forgejo/**,**/CLAUDE.md,**/AGENTS.md,.claude/**,.opencode/**,.pi/**,spindrift-connector-routes.json";
git.merge.pollInterval = 30;
git.merge.pollTimeout  = 3600;
dispatch.maxParallel   = 3;
dispatch.maxJobs       = 0;
# END GENERATED SETTINGS EXAMPLE CONFIG
# BEGIN GENERATED SETTINGS EXAMPLE MODELS -- nix run .#regen -- DO NOT EDIT
agents.drivers.claude.models.default = "claude-sonnet-5-5";
agents.drivers.claude.models.scout   = "claude-haiku-5-5";
agents.drivers.claude.models.review  = "claude-opus-5-5";
agents.drivers.claude.models.filer   = "";
# END GENERATED SETTINGS EXAMPLE MODELS
git.user.name  = "bot";
git.user.email = "bot@example.com";
dispatch.retry.maxFix           = 3;
dispatch.retry.maxRebase        = 3;
dispatch.retry.maxRecover       = 3;
dispatch.retry.holdJitter       = 5;
dispatch.retry.transientBackoff = 30;
dispatch.retry.transientMax     = 3;
infra.devShell.name         = "default";
infra.devShell.probeTimeout = 300;
infra.limits.memory  = "5g";
infra.limits.pids    = "2048";
infra.network.podman = "";
infra.network.bwrapUnshare = false;
forge.repoSlug = "owner/repo";
```

#### Discovering flake options

Three paths to discover which options exist and what they do:

1. **Generated reference** — [`docs/flake-options.md`](flake-options.md) lists
   every flake option: schema-generated knobs grouped by domain, with their
   env var, default, and description, followed by a structural-options
   section covering the rest, with their type, default, and doc but no env
   var, since they have none. Both classes are generated and drift-guarded
   by `nix flake check`, so the reference is always in sync.

2. **LSP autocomplete** — `nixd` and `nil` read the module option declarations
   that `lib/flakeModule.nix` generates from the same schema.  Opening your
   Consumer flake in an editor with either LSP gives option completions and hover
   documentation for every flake option inline.

3. **CLI reference** — `spindrift --help --all` (or `man spindrift`) prints the
   full flag table grouped by domain.  Every schema-generated flake option
   maps 1:1 to a `--<flag>` in the same domain heading, so the CLI reference
   doubles as a guide to what is settable in the flake for schema-generated
   knobs. The mapping does not mean every flag acts at the launcher, though:
   a flag whose `--help` text says the launcher itself ignores it is
   daemon-only, accepted and silently inert there, so set that knob through
   `settings` / `perSystem.spindrift.dispatch.*` instead (see
   [Advanced tuning](#advanced-tuning)). Structural options (`roster`,
   `skills`, `driver`, ...) are flake-only and have no CLI flag counterpart;
   conversely some flags (e.g. `--skills-dir`) have no flake option at all.

`issues.labels.inProgress`/`issues.labels.failed`/`issues.labels.complete`
drive the [label lifecycle](#how-a-run-works); `git.merge.policy` is the
post-green [merge policy](#how-a-run-works)
(`manual`/`immediate`/`auto`); `git.merge.guardPaths` is the [merge
guard](#merge-guard)'s glob list, downgrading a green PR to manual
regardless of `git.merge.policy` when it touches a guarded path;
`agents.drivers.<name>.models.default` is the model the in-container
implementor agent runs, threaded into the container as `MODEL` so `--model ...`
switches models at dispatch time with no image rebuild. `agents.drivers.<name>.models.scout`/
`agents.drivers.<name>.models.review` tier the read-only scout and reviewer
subagents, but are baked into the image (a change needs a rebuild; only the
code-owned review pass has a per-run override, see [In-box
orchestrator](#in-box-orchestrator)); each is composed into `--agents`
independently by its own knob, so emptying one drops only that subagent, never
both.
`agents.drivers.<name>.models.filer` is the same shape but opt-in — empty by
default, so the filer is not provisioned at all until a model is set; see
[Filer](#filer). The top-level spellings (`agents.models.default`,
`agents.models.scout`, `agents.models.review`, `agents.models.filer`,
`agents.models.worker`) are **deprecated** (ADR 0064) in favour of the
`agents.drivers.<name>` entry; see [Several Drivers side by
side](#several-drivers-side-by-side) and [MIGRATING.md](../MIGRATING.md).
`models.scout`/`models.filer`/`models.worker` are further superseded by the
structural [`roster`](#subagent-roster) option, which is also set per Driver.
`models.review` is not superseded by it: on the fresh-work path the roster
reviewer entry is superseded by the code-owned review pass, which binds its
model from `agents.drivers.<name>.models.review` instead (falling back to the
coordinator model when unset).

#### Subagent roster

`roster` (issue #264) is a *structural* option, declared as a real
`mkOption` in `lib/flakeModule.nix`, that a flakeModule Consumer sets
directly at its flake path, set per Driver (ADR 0064). The top-level
`agents.models.roster` is the deprecated single-Driver form; the path below
is the spelling to use:

<!-- BEGIN GENERATED ROSTER FLAKE PATH -- nix run .#regen -- DO NOT EDIT -->
`perSystem.spindrift.agents.drivers.<name>.models.roster`
<!-- END GENERATED ROSTER FLAKE PATH -->

`mkHarness` also takes a `roster` argument, forwarded from the Consumer's
value only when the Consumer sets it (`lib/flakeModule.nix`) — unlike
`scoutPrompt`/`reviewPrompt`/`filerPrompt`/`nixBuilderImage`, which
are declared only as `mkHarness` arguments with no flake-module path at
all, `roster` is reachable from the flake module itself, and appears in
[`docs/flake-options.md`](flake-options.md) with its own entry, the same
as every other domain-tree option.
`roster` takes a list of subagent entries, each shaped `{ name; model; mode;
description; tools; spawns; promptFile; prompt; effort }`. It supersedes the
four fixed `scoutModel`/`reviewModel`/`filerModel`/`workerModel` args:
instead of one knob per hardcoded agent, a Consumer flake can pass any
number of roster entries, including a custom Nth agent beyond the
historical four. When
`roster` is omitted, `mkHarness` falls back to `lib/roster.nix`'s
`defaultRoster`, built from the four legacy model args (or their
`agents.drivers.<name>.models.*` defaults) and reproducing today's
scout/reviewer/filer/worker composition exactly, plus a fifth `review-axis`
entry (issue #3447) that has no legacy model arg of its own — see
[ADR 0049](adr/0049-role-capability-profiles-are-provider-neutral.md).

`spawns` is optional: a list of roster entry names the entry may spawn as
subagents. Absent means no declared restriction; the default `reviewer`
declares `[ "review-axis" ]`. Each element must be a valid entry name (a string
matching `[a-z0-9-]+`), else eval fails with the `invalid-spawns-type`
violation. An empty list is deliberate: the entry spawns nothing. The opencode
and pi Drivers enforce it; claude ignores it.

Every roster — explicit or default — passes through `lib/roster.nix`'s
`normalizeRoster` before any Driver renders it, and `normalizeRoster` is
strict (issue #2571): the entry key set is closed, so an unrecognized key
throws at eval time the same way an unknown `defaults` key does. `model`
must be present as a *key* on every entry — an explicit `model = ""` is
still the supported opt-out for dropping that entry (#392, below), but
omitting the `model` key entirely throws. `normalizeRoster` itself only
validates: it never drops the `model = ""` entry, which passes through as
an ordinary, valid entry. The drop is a separate step —
`rosterLib.dropOptedOut` — that `lib/mkHarness.nix` applies once, right
after `normalizeRoster` succeeds and before any Driver ever sees the
roster (see below). `promptFile` must resolve to a
real file on disk under `templates/default/prompts/`, or the entry must
carry a non-null, non-empty inline `prompt`; an entry with neither — a
typo'd `promptFile` and no inline `prompt` — throws instead of silently baking an
agent with no resolvable prompt (issue #2555 user story 23). This applies
to hand-authored `roster` entries as much as to `defaultRoster`'s own
built-in entries, though in practice those always ship a real
`promptFile` under `templates/default/prompts/`.

A non-empty inline `prompt` on an entry whose `promptFile` (explicit, or the
auto-derived default) already exists under `templates/default/prompts/` is
rejected at eval (`inline-prompt-shadows-shipped`): the inline prompt would
overwrite the shipped file. Override a shipped prompt through the `*Prompt`
`mkHarness` args or `SPINDRIFT_PROMPT_DIR` instead, never through a roster
`prompt`. An empty-string `prompt` counts as no inline prompt and falls back to
the `promptFile`.

This promptFile check runs at eval time against the checked-in
`templates/default/prompts/` directory only, so it cannot see a file that's
only ever supplied via a *runtime* prompt-dir override
(`--prompt-dir` flag /
`perSystem.spindrift.agents.promptDir` flake option — see the
`SPINDRIFT_PROMPT_DIR` row further down and the
`scoutPrompt`/`reviewPrompt`/`filerPrompt` row above): that directory
doesn't exist yet at build time. A custom roster entry whose real prompt
file lives only in a runtime prompt-dir override must instead supply an
inline `prompt` (or ship a real file under the checked-in
`templates/default/prompts/`) to pass eval.

The image bake copies inline prompts flat into the prompt directory, so two
more shapes are rejected at eval. An inline prompt whose `promptFile` contains
a `/` (`custom/x.md`, `../x.md`, `/abs/x.md`) throws
`nested-inline-promptfile`, since the bake creates no subdirectory. Two entries
with inline prompts sharing one `promptFile` throw
`duplicate-inline-promptfile`, since the second copy would hit the first's
read-only file. Give each inline prompt its own bare filename. Entries without
an inline prompt are unaffected.

`defaultRoster`'s own roster-native surface for setting models is its
`models` argument (issue #2426): an attrset keyed by roster entry name
(`scout`/`reviewer`/`filer`/`worker`/`review-axis`), e.g. `defaultRoster {
models = { filer = "your-model-id"; }; }`. A name absent from `models`
inherits that agent's `lib/env-schema.nix` default (issue #2434) —
the same default `mkHarness`'s no-roster fallback path resolves through
`mergedDefaults` — so `defaultRoster { }` composes spindrift's own
defaults (scout/reviewer/worker provisioned; `filerModel`'s own schema
default stays empty, so the filer is still opt-in). Setting `models.<name>
= ""` explicitly is a distinct, still-supported opt-out (#392): it drops
that entry's model (see below) even though the name would otherwise
inherit a non-empty schema default — only an *unmentioned* name inherits.
A name in `models` that isn't one of the five roster entries throws at
eval time, the same way an invalid `roster` entry name does. The four
legacy positional knobs still work as a lower-precedence fallback per
name — `models` wins over the matching legacy knob, which wins over the
schema default, when more than one is set for the same name — since
`mkHarness` resolves its deprecated
`scoutModel`/`reviewModel`/`filerModel`/`workerModel` args through
`defaultRoster` unchanged. A caller relying on the old blank-by-default
behavior for an unmentioned name must switch to explicit
`models.<name> = ""`.

`agents.drivers.<name>.models.byName` (issue #2560; the top-level
`agents.models.byName` is the deprecated single-Driver form) is the versioned,
Consumer-facing flake option for the same name-keyed override `models` gives `defaultRoster`
callers directly:

<!-- BEGIN GENERATED BYNAME EXAMPLE -- nix run .#regen -- DO NOT EDIT -->
```nix
perSystem.spindrift.agents.drivers.claude.models.byName = {
  filer = {
    model = "claude-haiku-5-5";
    effort = "high";
  };
};
```
<!-- END GENERATED BYNAME EXAMPLE -->

a single flake edit, no deprecation warning (unlike the legacy
`scoutModel`/`reviewModel`/`filerModel`/`workerModel` knobs documented later
in this same section). Each key must name a roster entry
(scout/reviewer/filer/worker/review-axis); each value is a *closed*
`{ model?; effort?; }` attrset — any other field (and any unknown key) fails
eval.
`mode`/`tools`/`prompt` stay roster-only (only reachable by hand-authoring a
full `roster` list), keeping this a shorthand, not a parallel roster
surface. It also carries `effort`, unlike the older `models` argument, which
is model-only. An explicit `roster` drops `byName` before its unknown-name/
unknown-field validation runs, the same way it drops `models` and the four
legacy knobs — a typo'd key or field in `byName` alongside an explicit
`roster` evaluates clean rather than throwing, since the whole shorthand is
moot once `roster` wins. It's declared as a real domain-tree option in
`lib/flakeModule.nix` (`byNameOption`/`byNameTreeEntries`), forwarded into
`mkHarness`'s `byName` arg, which threads into `lib/roster.nix`'s
`defaultRoster` the same way `agents.drivers.<name>.models.roster` threads its own
`roster` argument in — ignored when an explicit `roster` is supplied (same
precedence the legacy per-agent knobs already have, stated earlier in this
section). Per name, `models.<name>` still outranks `byName.<name>.model`
when both are set — the same precedence order `models` already has over the
legacy per-agent knobs above. `byName.reviewer.effort` is likewise
overridden, after the fact, by the `reviewEffort` legacy knob when that
knob is set (`lib/mkHarness.nix` applies `reviewEffort` as a post-processing
step on the fully resolved roster, downstream of `defaultRoster` and
everything it produces, `byName` included).

An entry with an empty `model` is dropped upstream of every Driver, by
`rosterLib.dropOptedOut` (`lib/roster.nix`), which `lib/mkHarness.nix` applies
once right after `normalizeRoster` succeeds — the same per-agent omission the
four legacy knobs give today (#392), just resolved once before any Driver
sees the roster rather than inside each Driver's own render function.
`lib/drivers/claude.nix` renders the roster it's handed into the `--agents`
JSON flag; `lib/drivers/opencode.nix` renders it into
`.config/opencode/agents/<name>.md` files instead, one per entry, each with
`description`/`mode`/`model` frontmatter plus a `permission:` line derived from
the entry's `tools` list. That line is a one-line JSON map over every
permission key the `rosterToolPermissions` table (top of
`lib/drivers/opencode.nix`) can produce: a key is `"deny"` unless one of the
entry's tools maps to it, in which case it is omitted rather than set to
`"allow"` (`Edit`/`Write`/`MultiEdit` share opencode's single `edit` key). An
agent's permission applies after opencode's global rules, last-match-wins, so
an `"allow"` would override the baked credential deny floor; an omitted key
inherits the floor, then opencode's default allow (issue #7744). The exception
is `task`, which is no credential path: opencode denies a spawned subagent's own
task tool unless its agent carries an explicit `task` rule, so an entry that
grants it without `spawns` renders `task: "allow"`, and one that also declares
`spawns` gets `task` as a map denying `*` and allowing each named entry, so the default
reviewer reaches only `review-axis` and never `worker` (opencode drops a denied
subagent from the task tool's description). A `spawns` target absent from the
roster fails evaluation, naming the agent and the target, because the `*` deny
also hides opencode's built-in subagents and would leave the entry nothing to
spawn. An entry that omits `tools` keeps `task` allowed, so `spawns` alone
renders a `permission:` line setting only `task`, under the same missing-target
failure; `spawns` on an entry whose `tools` has no task-mapped tool grants
nothing and is not checked against the roster. An empty `spawns` on an entry
that allows `task` denies every subagent.
Permission keys outside the table keep opencode's defaults, so the restriction
covers the mapped tools only. An entry with neither `tools` nor `spawns` gets
no `permission:` line and keeps opencode's full tool set, whereas an explicit
empty `tools = [ ]` denies every mapped key (`claude.nix` renders an
omitted list as `[ ]`, so only opencode distinguishes the two); a tool name the table does not map fails
evaluation, naming the agent and the tool, rather than being dropped. opencode
model ids are Provider-namespaced (`<provider>/<model>`), so under opencode a
worker whose model has no `/` (such as the inherited schema default) is
dropped: it is neither baked nor offered to the coordinator. An explicit
namespaced worker model provisions it (issue #5331). Every other entry, and
the default model, must be namespaced too: a non-empty model with no `/` fails
evaluation naming the role (`""` opts an entry out; issue #5355).

An entry may also set `effort` (issue #2242), a pass-through, driver-specific
effort/reasoning-level string — spindrift does not normalize it, so the value
must already be one the target driver accepts (e.g. `"high"`). The claude
Driver emits it as an `"effort"` key beside `model` in the agent's `--agents`
JSON object; the opencode Driver emits it as a `reasoningEffort:` key beside
`model:` in the agent's YAML frontmatter; the pi Driver carries it on the role's
model, folding it into the agent file's `model:` as a `:<level>` suffix (see
[The pi Driver](#the-pi-driver)). Omitting `effort` omits the
key/line entirely on every Driver — the same inherit-session-effort behavior
as today. `byName.<name>.effort = ""` is accepted, not rejected, but is not
an opt-out the way `models.<name> = ""`/`byName.<name>.model = ""` is: it
still overrides `defaultRoster`'s own per-agent default effort with an
empty string, which every Driver then treats as "omit the key/line" the same
as never setting `effort` at all — net effect, an explicit empty string
silently drops that agent's differentiated default effort down to the
target driver's inherited session effort.

`defaultRoster` itself now ships a fixed default `effort` per agent (issue
#2386), from `lib/roster-schema-defaults.nix`'s `rosterDefaults` table:

<!-- BEGIN GENERATED ROSTER EFFORTS -- nix run .#regen -- DO NOT EDIT -->
`scout=medium/reviewer=high/filer=medium/worker=high/review-axis=high`
<!-- END GENERATED ROSTER EFFORTS -->

This is a per-name table lookup on each of `defaultRoster`'s five built-in
entries, not a `normalizeRoster`-level default — a freshly-baked image
that omits `roster` entirely (and so falls back to `defaultRoster`) runs
each subagent at a differentiated effort out of the box, with no Consumer
hand-authoring one. A hand-authored custom `roster` entry still gets no
`effort` injected; it must set `effort` itself to get anything beyond the
target driver's inherited session effort.

The legacy knobs map onto the default roster's entry names:

| Legacy knob    | Roster entry `name` |
| -------------- | -------------------- |
| `SCOUT_MODEL`  | `scout`               |
| `REVIEW_MODEL` | `reviewer`            |
| `FILER_MODEL`  | `filer`               |
| `WORKER_MODEL` | `worker`              |

`scoutModel`/`reviewModel`/`filerModel`/`workerModel` are **deprecated**: they
still work — the default roster derives from them unchanged, as a fallback
under `models` — but a `nix eval` warning fires whenever any of them is set,
whether via the `mkHarness` `defaults` argument or a Consumer's
`agents.drivers.<name>.models.*` (the top-level `agents.models.*` is the
deprecated single-Driver form), pointing at this section. Like adding an
arbitrary Nth custom agent via `roster`, those knobs are a
`mkHarness`/image-time decision: the scout, filer, and worker models are baked
into the image's `AGENTS_JSON_TEMPLATE` at eval time, so setting
`SCOUT_MODEL`/`FILER_MODEL`/`WORKER_MODEL` at dispatch time neither retiers
nor adds/drops that subagent, and changing one needs a rebuild (`spindrift
build`). The one exception is the code-owned review pass: a dispatch-time
`--review-model`/`--review-effort` overrides its baked model and effort per run
with no rebuild (issue #3171; see [In-box orchestrator](#in-box-orchestrator)).

spindrift's own dogfood Consumer config (`nix/dogfood-defaults.nix`) is a
concrete `roster` user, naming the Filer, reviewer, and worker under its
default `agents.drivers.claude` entry:

<!-- BEGIN GENERATED DOGFOOD ROSTER PINS -- nix run .#regen -- DO NOT EDIT -->
`roster = rosterLib.defaultRoster { models = { filer = "claude-haiku-5-5"; reviewer = "claude-opus-5-5"; worker = "claude-sonnet-5-5"; }; };`
with `defaults.model = "claude-opus-5-5";` for the coordinator.
<!-- END GENERATED DOGFOOD ROSTER PINS -->

Filer stays a local pin because it's opt-in by design (`filerModel`'s schema
default is empty) and the dogfood genuinely depends on it for #393's
`agent-review-finding` filing. The reviewer, worker, and coordinator pins run
newer models on the dogfood ahead of the schema defaults. Scout is
unmentioned and so inherits its `lib/env-schema.nix` default (issue #2434)
instead:

<!-- BEGIN GENERATED DOGFOOD MODELS -- nix run .#regen -- DO NOT EDIT -->
`claude-haiku-5-5`.
<!-- END GENERATED DOGFOOD MODELS -->

The dogfood sets the coordinator's `effort` to `high`, but still inherits
`defaultRoster`'s built-in per-agent effort defaults unchanged (issue #2386),
and sets no separate `reviewEffort` knob
(issue #2512): the roster's `reviewer` entry's own effort is what the
orchestrator's code-owned review pass (issue #2387) runs at directly, the
same way it already does for the model (issue #2427) — one mechanism instead
of two.

The **prompt is baked into the image**: changing `prompts/issue-prompt.md`
requires an image rebuild (`spindrift build`). Point `--prompt-dir` at
any directory to override it at runtime for zero-rebuild iteration. The
template an override directory replaces is internal — see
[`VERSIONING.md`](../VERSIONING.md)'s prompt-template carve-out for what that
buys you and what it does not.

Opt-in prompt steps (the skill preamble, the caveman-default narration
directive, `FILE ISSUES`, `AUTO-FORMAT`, `AUTO-LINT`, `CI FAILURE`, and the
`OPEN A PULL REQUEST` ticket-reference line) are each one row in a nix-owned
**Conditional fragment registry**
(`lib/fragments.nix`) — a gate variable, a fragment file under
`prompts/fragments/`, and a substitution variable — which box's prompt
assembly reads as JSON and renders in one pass, so a fragment row names every
variable it reads. Adding an opt-in prompt step that renders through box's
prompt assembly (the one `assemble-prompt` verb shares) is a
nix-only change: one registry row plus one fragment file, no `box` edit.
`conflict-resolve-prompt.md` is the one exception — box's conflict-resolve pass
(`cmd/launcher/box/conflict.go`, package `conflictresolve`) renders it
earlier, before box assembles the prompt, so its `CAVEMAN_STEP`,
`CHECK_HYGIENE_STEP`, `NIX_CHECKS_STEP` and `SKILL_PREAMBLE` gates are computed
by that pass itself rather than by the registry. All
instruction prose — conditional or not — lives with the rest of the prompt
surface rather than as heredocs in a shell script.
`SPINDRIFT_PROMPT_DIR` therefore overrides fragments the same way it
overrides `prompts/issue-prompt.md` itself: a directory that enables a knob
(`AUTO_FORMAT`, `AUTO_LINT`, a filer model, etc.) must ship the matching
`fragments/*.md` file, exactly as it already must ship `filer-prompt.md` when
the filer is configured — box reads the fragment unconditionally once its gate
is on, with no baked-in fallback.
The skill preamble lists only skills a Box can invoke: a skill whose
`SKILL.md` sets `disable-model-invocation: true` is human-only (see
[Dogfood Consumer config](#dogfood-consumer-config)), so it is left out of the
list even though it is baked.

A row may carry an `axis` (`"tracker"`, `"filer"` or `"forge"`, issues #5646
and #5647, [ADR 0068](adr/0068-backends-are-strategy-literals-with-row-owned-knobs.md)):
its `fragment` is then read from `fragments/<folder>/`, so one slot variable
serves every backend without a gate row and a variable each. The folder is
chosen by the signal the axis's gates test, not by the backend's name: the
tracker read arm for `"tracker"`, the tracker Filer arm for `"filer"`, and the
`CODE_FORGE` arm for `"forge"`, with `GH` mapping to `github` and a backend
that rides another's arm (a local tracker's Filer on github's) reading that
folder; `jira` has its own read signal and reads its own `jira` folder. A
folder's files may ship from a Connector
(`spindrift.connectors.<name>.fragments`): evaluation fails, naming the path and
the Connector, on a declared file for a folder not of its row's axis or on a
missing, stray or duplicate file. A third-party Connector's own folder, named
after its row, counts as a folder of each axis the row declares and of no
other ([Authoring a Connector](#authoring-a-connector)). In the baked image a
Connector's declared file is what ships at its path; a `SPINDRIFT_PROMPT_DIR`
override replaces the whole prompts tree, Connector folders included, with no
fallback to the baked files.
mkHarness ships the batteries flake's forgejo fragments for each path the
Consumer's own entries do not declare. A folder with no such file renders an
empty step, unless the row is `shared`, in which case the root-level
`fragments/<fragment>` is read next: one body for every backend, naming the
active one through `${FORGE_DISPLAY_NAME}`, which is the `displayName` of the
backend's row in `lib/backends/`. A backend folder's own file still wins over
the shared one. A fragment variable retired from the
registry is listed in `lib/removed-fragment-vars.nix`, with a
`severity` of `removed` (the default; a prompt still using it fails the build
and prompt assembly) or `deprecated` (it still renders, and warns naming its
`replacement`, at eval time and again at run time). The per-backend variables
the slots replaced, `${ISSUE_READ_GITHUB_STEP}` among them, are removed rows
as of 0.36.2, with no fallback to their old root files. See
[`MIGRATING.md`](../MIGRATING.md) for the full list and the file moves.

The comment-discipline rule is no longer a fragment anchor: `worker-prompt.md`
(issue #3419), and now `issue-prompt.md`, `fix-prompt.md`, and
`conflict-resolve-prompt.md` too (issue #3505), each carry the
`/code-comments` policy body inlined verbatim instead of pointing at a
`${CODE_COMMENTS_STEP}` fragment. A build-time check
(`prompt-code-comments-inlined`, `nix/checks/prompts.nix`)
pins all four against `templates/default/skills/code-comments/SKILL.md` and
fails if any of them drifts from it, and a promptassembly clause contract
fails if any of them still names `/code-comments`. The `/code-comments`
skill itself still bakes into every image and stays invocable — only the
prompt-side delivery changed, from a pointer a coordinator could skip invoking
to prose it cannot skip reading.
`fragments/code-comments-default.md` and the `CODE_COMMENTS_STEP` registry
row are gone; there is nothing left in the Conditional fragment registry for
comment discipline to opt into.

The `OPEN A PULL REQUEST` ticket-reference line is the one row with three
mutually exclusive fragments (`pr-body-closes.md` /
`local/pr-body-issue-ref.md` / `local/pr-body-no-issue-ref.md`) instead of one
on/off pair: `ISSUE_TRACKER`, `CODE_FORGE`, and `LOCAL_ISSUE_REFERENCE`
together turn on at most one gate, so issue-prompt.md concatenates all three
substitution variables and at most one ever renders — see [PR-body ticket
reference](#pr-body-ticket-reference-local_issue_reference) for the cases.

The caveman-default step is keyed on the baked skill itself rather than a
separate knob: whenever `DRIVER_SKILLS_DIR/caveman/SKILL.md` is present at
runtime and not human-only, the issue pass and the fix pass (via the shared
COMMS block, see below), both conflict-resolve prompts, the orchestrator's review pass, and
the research prompts (both the repo-backed and self-contained variants)
direct the agent to use `/caveman` for narration and prose, exempting code,
commands, error messages, and commit messages, plus the machine-parsed
marker grammar (the `SPINDRIFT_OUTCOME` line and its `note=` field, the
`VERDICT:` line, and host-relay signal lines like `SPINDRIFT_PR_INTENT`) —
see `fragments/caveman-default.md`. The scout prompt, a roster subagent
with no Skill tool under the claude Driver, carries no caveman directive,
nor does the worker prompt, whose only output is a final report to the
coordinator (issue #4562).
The review prompt carries the marker-grammar paragraph minus
`SPINDRIFT_ISSUE_INTENT`, which the reviewer agent itself never emits (issue
#2707) — only the Filer subagent it spawns does — plus two additions of its
own (`fragments/caveman-default-review.md`). First, every
`## Blocking`/`## Non-blocking` finding stays full prose, since the
orchestrator hands finding text to a Filer subagent that turns it into a
GitHub issue body verbatim. Second, the `## Probed (APPROVE only)` lines
stay full prose too (issue #3265), on the same tier for the adjacent reason:
no Filer relays those, so the tier is text a human reads cold rather than
text the Filer forwards, and a compressed receipt stops being evidence that
the approving pass ran the hunt it names. The research prompts carry their
own variant too (`fragments/caveman-default-research.md`, issue #2708), for
the opposite reason from the worker prompt: research's posted verdict
comment is the entire human-facing product of the run — a human reads it to
decide whether to promote the issue or close it, and a later worker picks up
the context-for-a-worker section cold — so the exemption both widens and
narrows relative to `fragments/caveman-default.md`: it widens from just the
marker-grammar lines to the whole posted comment (the verdict line and its
rationale, the context-for-a-worker section, the open-questions section, and
the `<!-- spindrift-research -->` machine marker), on top of the
still-exempt `SPINDRIFT_OUTCOME` line and its required shape, but it narrows
too — it never names the `VERDICT:`/`SPINDRIFT_PR_INTENT` lines, since
research never emits either, and it drops the base fragment's commit-message
exemption (`fragments/caveman-default.md` exempts commit messages, always
full human-quality prose — irrelevant here since a research dispatch never
commits). It does name `SPINDRIFT_COMMENT` explicitly, where the base
fragment only reaches it generically, as one instance of "any host-relay
signal line such as `SPINDRIFT_PR_INTENT`": whenever the verdict is relayed
(`RESEARCH_VERDICT_RELAYED`), which is every research dispatch (ADR 0041) —
the box posts nothing itself and relays the
comment through a single `SPINDRIFT_COMMENT` host-relay stdout line under
the log carrier (the socket carrier relays it through the signal socket
instead), making it the sole carrier of the verdict on that path (the
`fragments/research-verdict-relay.md`, `research-verdict-relay-socket.md` and
`fragments/local/research-verdict-relay*.md` fragments). A Consumer that never bakes the skill gets a prompt with zero
mention of it.

A fix box (dispatched when CI comes back red — see [Runtime flow](#how-a-run-works))
receives `FIX_PASS` and runs `prompts/fix-prompt.md` instead: the branch is
already checked out with the prior run's work, so it skips SCOUT and
implement-from-scratch and goes straight to re-running checks, making a
targeted fix, committing, pushing, and waiting for CI — emitting the same
`SPINDRIFT_OUTCOME` grammar. `FIX_PASS` unset (the initial run) is
byte-identical to before this prompt existed.

On genuine-red, `selfHeal` also fetches each failing check's name, its
conclusion or state, and its check-run summary or status description for the
PR's head commit (`forge.PRForge.FailureDetail`), and forwards it into the fix
box as `CI_FAILURE_SUMMARY`. On GitHub that is the check runs' summaries and
the commit statuses' descriptions, read off the same fine-grained-PAT-safe
GraphQL `statusCheckRollup` root `CheckState` reads; on Forgejo it is the
commit statuses' descriptions. Each failing Actions job's log is also fetched
and its tail (capped at `MaxLogExcerptBytes`, with a notice when trimmed, and
preceded by any error lines — `FAIL`, `panic:`, `error:` — from earlier in
the log, within that cap) is appended, since a GitHub Actions check-run summary
is usually empty. `fix-prompt.md` renders it as a `# CI FAILURE` section
ahead of `# CONTEXT`, so the fix agent sees which checks failed and why without
calling a forge CLI or API, then re-runs locally — which alone misses CI-only
failures (flaky, environment-specific, or checks the repo's local CHECK step
doesn't run). When the failure will not reproduce in the Box, `fix-prompt.md`
tells the pass to treat a check that fails identically on every platform leg as
deterministic, to suspect the Box's sandbox-off builds and nix config first, and
to reproduce an intermittent or on-time failure with `check-hygiene`'s
single-copy recipe (one copy pinned to one core beside a few busy loops) and
never by stress-running tests in parallel copies (which can exhaust the Box's
pids or memory limits). The fetch is best-effort: a failure to fetch it never
blocks the fix pass, and `CI_FAILURE_SUMMARY` unset or empty leaves
`fix-prompt.md` byte-identical to the no-detail case; the fix prompt's own CI
read then finds the failing checks.

A fix box also resumes the *same Driver session* the initial run used,
instead of cold-starting a fresh one: the launcher creates an ephemeral,
process-lifetime, per-issue host directory and mounts it writable over the
Driver's declared session-cache dir — `sessionCacheDirRelative` in its
`lib/drivers/` entry (`/home/agent/.claude/projects` for claude, where its
session transcripts live; `/home/agent/.local/share/opencode/spindrift-session`
for opencode, which holds its relocated session database;
`/home/agent/.pi/agent/sessions` for pi), narrow enough that
it can never shadow the baked skills dir above (the only writable host mount
the runner seam has — the prompt/skills mounts above are read-only). A Driver that omits
`sessionCacheDirRelative` has no resumable session state: the launcher
creates no per-issue cache directory and the runner adapters add no mount on
either backend, the same "no cache, cold-start, never an error" degradation
described below. The harness image pre-creates the declared dir owned
`1000:1000` so the OCI runtime reuses the existing directory instead of
fabricating root-owned parent dirs when the volume is mounted; the bwrap
adapter additionally emits `--dir` on the declared dir's parent before the
bind so it is agent-owned in the tmpfs. The launcher only creates, mounts,
and evicts that directory — it never reads, copies, parses, or chmods its
contents. The one mode it sets is on the per-issue directory itself, forced
to `0777` regardless of umask so the Box's uid-1000 user can write it under
rootless uid remapping; the cache root stays `0700`, private to the invoking
user. Eviction removes the Box-created entries through the runner, which
under rootless podman falls back to `podman unshare rm -rf` because those
entries are owned by a remapped subuid.
The persisted session never leaves the host (it is not pushed
to the remote or attached to the PR). The cache is keyed strictly
`<cache>/<issue>`, so a session can only ever be resumed within its own
issue's trust domain; it is evicted as soon as that issue reaches a terminal
state (`agent-complete` or `agent-failed`), and the whole cache is removed
when the launcher process exits. A fresh `spindrift dispatch` — or a crash —
therefore always starts with an empty cache; `spindrift recover <n>` (see
[Runtime flow](#how-a-run-works)) still adopts a stranded PR, just without a
session to resume, so it takes the same cold-context fix flow described
above.

The actual pin/resume verb lives behind the Driver seam (ADR 0009): on the
initial run the claude Driver pins a deterministic session id (derived from
`REPO_SLUG` + `ISSUE_NUMBER`, so no state beyond those two env vars is needed
to recompute it) via `--session-id`. The claude Connector's `SessionFlags`
renders no `--resume`, because a Connector's guest cannot see the transcript
under `HOME` to check that it is present. A claude resume therefore falls back
to the cold-context fix flow above, with no error, for every Consumer: the
claude Connector is the only claude Driver (ADR 0073, issue #6799). The
mounted session directory and the pinned id are unchanged.

opencode cannot pin a session id at creation (`opencode run --session <id>`
only continues an existing opencode-generated `ses_…` id), so its initial run
pins a deterministic *title* instead — `--title spindrift-<32 hex of
sha256("spindrift-session:" + REPO_SLUG + ":" + ISSUE_NUMBER)>`. opencode's
session store is a SQLite database, relocated by `OPENCODE_DB` to
`opencode.db` inside the mounted directory (a dedicated
`spindrift-session` subdirectory, so the mount never shadows the sibling
`auth.json`). A resume — the outcome nudge, the PR-intent nudge, and the fix
box — renders nothing, as claude's does: a Connector's guest cannot read that
database, and nothing else in spindrift does since issue #6877, so the pass
runs cold with no error. `--continue` is never used, since it resumes the last
session rather than this issue's.

pi pins the session id itself: both the initial run and every resume render
`--session-id <id>`, where the id is the same `REPO_SLUG` + `ISSUE_NUMBER`
derived UUID the claude Driver pins. pi opens that session when its file
exists and creates it otherwise, so the Box does no store lookup: a missing
session (an evicted cache, or a first fix pass after a crash) starts a fresh
pi session under that id, with a stderr warning and no error. pi keeps its
sessions under its agent directory, so the mounted directory is
`/home/agent/.pi/agent/sessions`, never the agent directory itself, which
would shadow `auth.json` and the baked skills beside it.

##### Role capability profiles

The [Default models](#default-models) table below says *which* model each
role gets by default.
[ADR 0049](adr/0049-role-capability-profiles-are-provider-neutral.md) says
*what each role's work demands*, in provider-neutral capability terms —
what a Consumer on a non-Anthropic provider maps their own model lineup
onto, since the roster's `model`/`effort` fields stay untyped strings with
no spindrift-owned tier vocabulary. It carries one profile per role —
coordinator, scout, worker, reviewer, filer — each naming whether the tier
is driven by capability, by cost/volume, or by both, and stating the role's
reasoning-effort intent. The profiles live only there, not restated here,
so a fifth roster entry has one place to go stale and a check that catches
it (`nix/checks/roster.nix`).

The reviewer's top tier is a capability floor, not a cost artifact: its
failure mode — a confident wrong APPROVE, or a fabricated finding — is
silent, unlike the worker's, whose mistakes the check gate catches before
they ever reach review. A Consumer substituting models across providers
should retier the reviewer last, not first.

Each profile states an effort *intent*, not a level, because the two
Drivers don't share an effort vocabulary and spindrift normalizes neither
value (claude's `--effort` ladder of `low`/`medium`/`high`/`xhigh`/`max`,
opencode's provider-specific `--variant` set, pi's `--thinking` levels) — see the per-entry `effort`
pass-through described earlier in this section.

##### Default models

<!-- BEGIN GENERATED DEFAULT MODELS -- nix run .#regen -- DO NOT EDIT -->
| Agent | Default model |
| --- | --- |
| `MODEL` (coordinator) | `claude-sonnet-5-5` |
| `scout` | `claude-haiku-5-5` |
| `reviewer` | `claude-opus-5-5` |
| `filer` | *(empty; dogfood pins `claude-haiku-5-5`)* |
| `worker` | `claude-sonnet-5-5` |
<!-- END GENERATED DEFAULT MODELS -->

#### Several Drivers side by side

`perSystem.spindrift.agents.drivers` builds more than one Driver from a single
flake, keyed by Driver name (a `lib/drivers/` registry name: `claude`,
`opencode`, `pi`; [ADR 0064](adr/0064-a-consumer-flake-declares-its-drivers-side-by-side.md)).
Each entry carries only the settings whose valid values depend on the Driver,
and everything else (`packages`, `runtime`, `prompt`, ...) stays shared at the
top level:

```nix
perSystem.spindrift.agents = {
  defaultDriver = "claude";
  drivers.claude.models.default = "claude-sonnet-5";
  drivers.opencode.models = {
    default = "anthropic/claude-sonnet-4-5";
    byName = {
      scout.model = "anthropic/claude-haiku-4-5";
      reviewer.model = "anthropic/claude-sonnet-4-5";
    };
  };
};
```

An entry nests the Driver-valued settings at the same path they have under
`agents`:

<!-- BEGIN GENERATED DRIVER-VALUED PATHS -- nix run .#regen -- DO NOT EDIT -->
- `bashTimeoutMs`
- `models.byName`
- `models.default`
- `models.effort`
- `models.filer`
- `models.review`
- `models.reviewEffort`
- `models.roster`
- `models.scout`
- `models.worker`
<!-- END GENERATED DRIVER-VALUED PATHS -->

The entry has no `driver` field; the attribute name is the Driver. These are the rows marked `driverValued` in
`lib/env-schema.nix` and `lib/structural-options-doc.nix`, so adding a Driver
to the registry needs no change here.

`agents.defaultDriver` picks the Driver behind `apps.default` and
`apps.daemon`. It is inferred when one Driver is declared, required when
several are, and must always name a declared Driver. These fail evaluation,
each naming the fix:

- `agents.drivers` set alongside `agents.driver` or any top-level
  Driver-valued setting;
- a Driver-valued setting at top level while several Drivers are declared;
- several Drivers with no `agents.defaultDriver`;
- an `agents.defaultDriver` that is not a declared Driver.

The single-Driver form, `agents.driver` plus the top-level Driver-valued
settings (`agents.models.*` and `agents.bashTimeoutMs`), is deprecated
(issue #5055). It still builds: it is the one-entry map written the old way,
every output it produced before is unchanged, and it gains the per-Driver
aliases listed under Outputs below, which are the same build under a second
name. Each setting it uses raises one evaluation warning naming its
`agents.drivers.<name>` path; [MIGRATING.md](../MIGRATING.md) maps every old
option to its new place. A later minor release removes it.

Outputs. The default Driver keeps today's names: `apps.default`,
`apps.daemon`, `agent-image` (or `agent-closure` under bwrap), and its OCI
image name. Every declared Driver, the default included, also gets
`.#<driver>` and `.#<driver>-daemon` apps and an `agent-image-<driver>` (OCI)
or `agent-closure-<driver>` (bwrap) package; for the default these alias the
same build. A non-default Driver's Harness bakes its own image attribute into
its freshness probe, and `.#<driver>` / `.#<driver>-daemon` into its Daemon as
the child dispatch target (`DAEMON_APP`) and self reference
(`DAEMON_SELF_APP`), so it never probes or relaunches the default's image. A
top-level `dispatch.daemonApp` / `dispatch.daemonSelfApp` applies to the
default Driver only. Because the default's per-Driver apps are aliases of
`apps.default` and `apps.daemon` rather than a second build, they keep the
default's baked references (`.#` / `.#daemon`, or those top-level `dispatch.*`
overrides), not `.#<driver>` / `.#<driver>-daemon`; both names resolve to the
same Harness, so a Daemon never mixes Drivers. The other Harnesses contribute
just those three outputs.

spindrift's own dogfood declares `claude` (the default), `opencode` and `pi`,
so `nix run .#opencode` and `nix run .#opencode-daemon` dispatch through
opencode (and `.#pi`, `.#pi-daemon` through pi) while `nix run .`,
`nix run .#daemon` and CI stay on claude. The opencode entry inherits
that Driver's limits: a worker is provisioned only when the roster names a
Provider-namespaced worker model (an inherited non-namespaced default is
dropped); every other model must be namespaced or evaluation fails. The pi
entry namespaces every role, the worker included (self-hosted `wadsworth/`
ids), so its worker is provisioned.
Running two Drivers' Daemons at once (`nix run .#daemon` and
`nix run .#opencode-daemon` or `.#pi-daemon`) needs two checkouts, for
example two `git worktree`s, because both take the same per-checkout
**Instance lock** (see [Daemon](#daemon)); from one checkout the second
halts (`halt` event reason `instance-lock`).

Runtime env. With several Drivers declared, each Driver's apps (`.#<driver>`,
`.#<driver>-daemon`, and for the default Driver `apps.default` and
`apps.daemon`) source `$PWD/harness.env` and then, if it exists,
`$PWD/harness.<driver>.env`, both exported. Where both set a key the Driver
file wins. Precedence against your shell env and dispatch-time flags is
unchanged: the Driver file sits in the same tier as `harness.env`, after it,
so it overrides the shell env, and flags still win over both. Another
Driver's file is never read, so `harness.opencode.env` does not reach the
`claude` app. Both files hold secrets only (and `DRIVER`): put credentials
only one Driver needs (its provider key, `OPENCODE_AUTH_CONTENT`) in the
Driver's own file, and keep shared secrets (forge tokens, `*_CMD` credential
commands) in `harness.env`. The wrapper exports whatever the files assign, so
a non-secret knob in either one, such as `MODEL` or `EFFORT`, makes the
launcher exit 6 (`config-invalid`; `doctor` exits 2) before it does any
work; the Driver-valued knobs (the `driverValued` rows in
`lib/env-schema.nix`) belong in each Driver's own `agents.drivers.<name>`
settings, or on the command line as `--model` / `--effort`.

With a single Driver (the `agents.driver` shorthand or a one-entry
`agents.drivers`) no Driver file is read, even if present.
A Daemon's child dispatches re-run the Daemon's `DAEMON_APP`, which re-sources
both files, so a knob assigned in either file halts a multi-Driver Daemon's
children the same way.

#### The pi Driver

This section is the adoption overview for pi: what to declare, and where each
facet is documented. A minimal Consumer entry, beside any other Drivers (see
[Several Drivers side by side](#several-drivers-side-by-side)):

```nix
perSystem.spindrift.agents.drivers.pi.models = {
  default = "github-copilot/claude-opus-5.5";
  byName.scout = { model = "github-copilot/claude-haiku-5.5"; effort = "low"; };
  byName.reviewer.model = "github-copilot/claude-opus-5.5";
};
```

There is no overlay, npm hash or extra flake input: the package is
`pi-coding-agent` from the Consumer's own locked nixpkgs. Model ids are
`<provider>/<model>`, and the Provider needs a credential (below). The facets
are linked here and described in the bullets that follow:

- Roster and per-role effort: [Subagent roster](#subagent-roster) and the first
  two bullets below.
- Provider keys: the `pi` entry in the credential list under the secret knobs
  ([Runtime configuration](#runtime-configuration)); GitHub Copilot: [pi
  Driver: github-copilot Provider
  credential](#pi-driver-github-copilot-provider-credential).
- Hooks: the bridge bullet below, and [Self-inflicted secret reads are denied
  per Driver](#self-inflicted-secret-reads-are-denied-per-driver).
- Project trust: the paragraph after the bullets, and [Merge
  guard](#merge-guard).
- Session resume: the `--session-id` pin in [Subagent
  roster](#subagent-roster), which also covers the `sessions/` mount.
- Known limits: [the list at the end of this section](#pi-known-limits).

`pi` is the nixpkgs `pi-coding-agent` build (locked at 1.1.0), taken from the
Consumer's own nixpkgs. Declaring `agents.drivers.pi` publishes `.#pi`,
`.#pi-daemon` and the `spindrift-pi` image. The Box runs
`pi --print --mode json --no-approve --model <provider>/<model>`, with
`EFFORT` passed to `--thinking` unnormalised (pi accepts `off`, `minimal`,
`low`, `medium`, `high`, `xhigh` and `max`). Model ids are
Provider-namespaced, so the bare-worker gate (issue #5331) and the bare-model
evaluation failure (issue #5355) apply as they do for opencode. The
coordinator, scout and reviewer defaults are bare claude ids, so a pi entry
must name all three models (`default`, `byName.scout` and `byName.reviewer`,
as the example above does; the review axis follows the reviewer). The Filer
is off until given a model, and a bare worker is not provisioned.

What the Driver carries:

- **Roster (issue #5483).** pi has no built-in subagents. The image links the
  locked package's official subagent extension (`examples/extensions/subagent`)
  into `~/.pi/agent/extensions/subagent`, user-level only: the hook bridge
  refuses a `subagent` call whose `agentScope` is `project` or `both`, so pi
  never reads a project `.pi/agents`, and child `pi` processes ignore project
  `.pi/` files as the coordinator does. Each roster entry renders to
  `~/.pi/agent/agents/<name>.md`, so the scout, worker, Filer and reviewer are
  provisioned as under the other Drivers, with the bare-worker gate above.
  The frontmatter holds JSON-quoted `name`, `description`, `model`, `tools`
  and, when the role has an effort, `reasoningEffort`. Claude tool names map to
  pi's: `Read` to `read`, `Bash` to `bash`, `Edit` and `MultiEdit` to `edit`,
  `Write` to `write`, `Glob` to `find` and `ls`, `Grep` to `grep`, `Agent` and
  `Task` to `subagent`; `WebFetch`, `WebSearch`, `TodoWrite` and `Skill` map to
  nothing. An unknown tool name
  fails evaluation, as does a non-empty `tools` list that maps to nothing,
  because an empty `tools` line would grant every tool.
- **Spawns (issue #5809).** The extension spawns any agent by name, so the
  hook bridge enforces `spawns` instead. The image bakes
  `~/.pi/agent/spindrift-spawns.json`, mapping each entry that declares
  `spawns` to its list, and the bridge refuses a `subagent` call from that
  entry naming any other agent in `agent`, `tasks[]` or `chain[]`: the default
  reviewer reaches `review-axis` but never `worker`. A child knows which entry
  it is only from the `prompt-<name>.md` file the extension passes it, so the
  coordinator and entries without `spawns` are unrestricted, and an unreadable
  file blocks a declaring entry's calls. As under opencode, a target absent
  from the roster fails evaluation for an entry that can call `subagent`; so
  does `spawns` on such an entry with a blank `description`, because the
  extension passes no prompt file for a blank body. The gate covers only the
  `subagent` tool: an entry that keeps `bash` (the default reviewer does) can
  still launch `pi` directly, or rewrite `~/.pi/agent/spindrift-spawns.json`
  if home is writable, so this is least-privilege hardening, not a hard
  boundary.
- **Per-role model and effort.** A role's `effort` is sent as a suffix on the
  role's model, `model: "<provider>/<model>:<level>"`, because the extension
  forwards the coordinator's `--thinking` only to agents with no model. The
  file also carries `reasoningEffort: "<level>"`, which the extension ignores;
  the review pass reads it so its `--thinking` matches the suffix rather than
  falling back to the coordinator's effort. `<level>` is one of `off`,
  `minimal`, `low`, `medium`, `high`, `xhigh` or `max`; any other value fails
  evaluation, since pi would read it as part of the model id. Every roster
  entry must set a model anyway, so a role's effort always has one to ride on.
  The rule runs after the `model = ""` opt-out drop, so an opted-out role is
  removed together with its effort. The default roster sets an effort on every
  role, so under pi each one renders with a model suffix. The review pass reads
  `reviewer.md`'s model with its suffix, so pi applies the reviewer's effort
  from it. A model that already ends in one of those levels
  (`github-copilot/some-model:low`), including a default model the role takes
  when the default roster is built, keeps its own suffix: the role's effort is
  dropped and `reasoningEffort` follows the suffix (a role with no effort
  renders no `reasoningEffort` line), so the level is never doubled. The role's
  effort must still be a valid level. A trailing colon segment that is not a
  level (`ollama/llama:8b`) is part of the model id and still takes the effort
  suffix. A dispatch-time `--review-model` ending in one of those levels
  (`--review-model github-copilot/some-model:low`) reaches pi as is, suffix
  included, and its level wins over the baked reviewer `reasoningEffort` and
  the coordinator `EFFORT` fallback, so the review pass's `--thinking` agrees
  with it. Unlike a baked role's effort, which always yields to a suffix, an
  explicit dispatch-time `--review-effort` wins over it, since it is the
  dedicated effort knob. A tail that is not a level (`ollama/llama:8b`) stays
  part of the model id and changes nothing.
- **Usage by role.** The decoder attributes each child's usage to the agent's
  role, read from the child's own messages; the extension's summed per-agent
  totals are ignored.
- **API keys, plus Copilot.** The row declares one `credentials` rule per
  supported Provider (see the `pi` credential list under the secret
  knobs); a key is required only when some model tier names that Provider.
  Keys reach the Box through the environment as the Provider's own
  variable, stay off the bwrap argv, and are in the shared Bash scrub list
  (`agent/credential-vars`),
  which the bridge's scrub hook below enforces on every `bash` call. A
  Provider outside the eight gets no preflight check and its key is not
  forwarded into the Box. GitHub Copilot, which has no API key, takes
  `PI_AUTH_CONTENT` instead; see [pi Driver: github-copilot Provider
  credential](#pi-driver-github-copilot-provider-credential).
- **Hooks through a bridge extension (issue #5482).** pi has no hook config,
  so claude's five tool hooks (credential deny on `read`, `bash`, `edit` and
  `write`, env credential scrub, background-Bash rejection, Bash output tee and
  summary) run
  through `agent/pi-hook-bridge.js`, baked at
  `~/.pi/agent/extensions/spindrift-hooks.js`. Its hook list is generated from
  the `pi` column of `lib/bash-hooks.nix` by `nix run .#regen`. pi's `bash`
  has no `run_in_background` argument, so background rejection detects shell
  backgrounding in the command instead. A hook that fails or prints malformed
  output blocks the call (fail closed); the post-tool summary hook fails open,
  because pi only logs a throwing `tool_result` handler, and the full output
  stays in the log.
- **Identical tool-call loops are broken (issue #6384).** The bridge counts
  consecutive identical tool calls (same tool and arguments, nothing between)
  across every tool, in the coordinator and in each subagent child. The third
  in a row is refused with a reason telling the model to take a different
  action; the fifth, after two refusals, writes one stderr line and exits
  the pi process nonzero, which fails a subagent's result for its coordinator
  and settles a looping coordinator as a failed run. Each refusal and the
  shutdown write a `spindrift-pi-hooks:` stderr line naming the tool and
  count. Any different call resets the count, so only exact repeats are
  caught: re-running a command after an edit never is.
- **Streaming deltas of finished messages are dropped (issue #6066).**
  driver-exec drops the `message_update` `*_delta` events of every assistant
  message that finishes, since its `message_end` repeats the whole message. The
  Pass log omits them, so the Transcript's raw JSONL view no longer shows them.
  A message cut off before `message_end` (stream end or SIGTERM) keeps its text
  as one coalesced delta event per content block. The `*_start`/`*_end`
  markers, and the `tool_execution_update` events of every tool but `subagent`
  (see issue #6383 below), pass through unchanged.
- **Subagent progress updates are collapsed (issue #6383).** A `subagent`
  call's `tool_execution_update` events are cumulative, so driver-exec holds
  only the latest one per call instead of writing each. Once the call's
  `tool_execution_end` carries its children (`result.details.results`), the
  held update is dropped. When the end carries no results (the subagent
  threw), the held update is written ahead of it, as the only record of the
  children. `Flush` writes the update of each call still running, in the order
  the calls were first seen. The Pass log, and so the Transcript's raw JSONL
  view, no longer shows a subagent's intermediate progress, and a process
  killed without `Flush` loses the held update.

Fix passes and nudges resume the first pass's pi session with `--session-id`,
and a missing session starts fresh instead of failing, as the fix box's session
resume notes above describe.

Baked skills land in pi's agent directory, `/home/agent/.pi/agent/skills`,
where pi reads them. pi always runs with `--no-approve`, so it ignores the
Target repo's project-local `.pi/` (settings, extensions, MCP servers, skills,
prompts), while `AGENTS.md` and `CLAUDE.md` are still read (pi loads context
files regardless of trust). A PR adding a `.pi/` path is still merge-guarded
(see [Merge guard](#merge-guard)). Dispatch Records and usage report the
observed model as the bare `<provider>/<model>`, matching the configured model;
the observed thinking level is its own `efforts` field on each Pass. Heartbeat
role headers still show `<provider>/<model>:<thinkingLevel>`, pi's own
model-suffix notation, so the effort in force shows next to the model. The
live status and report model carries the bare id only; the effort shows in the
heartbeat header and the Record's Pass efforts.

<a id="pi-known-limits"></a>
**Known limits.**

- `PI_AUTH_CONTENT` accepts OAuth only for `github-copilot`. Providers that
  rotate the refresh token on each use (Anthropic Pro/Max, ChatGPT
  subscriptions) must use API keys, since pi refreshes inside the Box and the
  host would keep a spent token. Host-side refresh is not supported yet.
- Only the eight API-key Providers in the credential list and Copilot get a
  preflight check and key forwarding; a model on any other Provider cannot
  authenticate.
- `--no-approve` is fixed. There is no opt-in to trust a Target repo's
  `.pi/`, so its settings, extensions, MCP servers, skills and prompts never
  load.
- Only the official subagent extension is provisioned, at user scope. A
  community subagent package, or an `agentScope` of `project` or `both`, is
  not supported.
- `DRIVER_BASH_TIMEOUT_MS` (`bashTimeoutMs`) has no effect under pi: its row
  declares no timeout variable to export it under.
- Each Daemon runs one Driver (`.#pi-daemon`); a pool does not mix pi with
  other Drivers.
- The post-tool Bash summary hook fails open: if it throws, pi only logs it,
  and the full output stays in the log.

#### Authoring a new Driver

A Driver is two halves keyed by one name: a registry row in `lib/drivers/`
(the in-box half: the CLI package, its argv shape, its credentials) and a
Driver Connector (the host half: the wasm that decodes the CLI's Pass log and
answers its session flag). `claude`, `opencode` and `pi` are all three, built
on the SDK's `driver` package (`sdk/driver`), so a fourth Driver is a
copy-and-adapt of the closest one, not a from-scratch design. A Driver outside
core starts from a generated scaffold instead: see [Authoring a Driver
Connector](#authoring-a-driver-connector).

Pick the Connector whose CLI is closest to yours:

- `connectors/claude`: a flag-style CLI (`--agents`) with a stateful decoder,
  heartbeat phase and tool-kind tracking (`driver.Heartbeat`), and run totals
  from the CLI's per-session `result` events (`driver.SessionTotals`). Its
  session flag is `--session-id` with a UUID derived from the repo and issue by
  the SDK's `driver.SessionUUID`, so it stores nothing between runs.
- `connectors/opencode`: a positional-prompt CLI with per-call usage
  (`driver.PerCallTotals`) and the last assistant message as its result
  (`driver.LastMessage`). Its `ResolveExit` turns an unrecovered mid-run
  `error` event, which the CLI hides behind exit 0, into a failure, and it
  pins its session with `--title`, since opencode picks its own session ids.
- `connectors/pi`: a positional-prompt CLI that also unpacks subagent results
  into per-role events, resolves its exit like opencode, and is the one with a
  stream filter (`NewStreamFilter`), which drops the repeated streaming deltas
  from the Pass log before it is written.

Then, in this order:

1. **Copy and rename.** Copy the closest `connectors/<closest>/` to
   `connectors/<name>/` and rename every occurrence of the old name: the Go
   module path in `go.mod`, `Name` in `main.go`, `name` in `flake.nix`, the
   wasm name in `package.nix` (`<name>.wasm`), the `.<closest>` row lookup in
   `row.nix`, and `name` in `data.nix`. Delete the copied `testdata/` and
   `CHANGELOG.md`.
2. **Adapt the Driver-specific parts.** `decode.go` turns each line of your
   CLI's output into canonical events (see [Host-side event
   layer](#host-side-event-layer)); `patterns.go` or `classify.go` hold the
   CLI's own transient and terminal failure text; `session.go` answers
   `SessionFlags` with the flag your CLI uses to pin a session; keep, change or
   delete `ResolveExit`, `Heartbeat` and `NewStreamFilter` by what your CLI
   needs. `main.go` is the one `driver.Strategy` literal that wires them.
3. **Write the registry row.** Add `lib/drivers/<name>.nix` (the fields are
   listed below), list it in `entries` in `lib/drivers/default.nix` and add its
   name to the `connectorHosted` literal list beside it, a plain list of quoted
   names that `ci-changes.sh` parses. `argvShape.sessionFlags` must name the flag
   your `SessionFlags` returns. `connectors/<name>/row.nix` takes this row
   from `core.lib.driverEntries` and adds the wasm as its `module`. Run
   `nix run .#regen` so the Go side's Driver Descriptors
   (`cmd/launcher/internal/driver/descriptor_gen.go`) pick the row up.
4. **Register the Connector.** Add `../connectors/<name>` to
   `nix/connector-dirs.nix`, which registers it for the root flake, and its
   components to `.release-please-config.json` and
   `.release-please-manifest.json`.
5. **Prove it.** Record real CLI output into
   `connectors/<name>/testdata/corpus/<case>/pass.jsonl`, scrubbed of private
   content, and add the six goldens beside it (see [Driver Pass-log
   corpus](#driver-pass-log-corpus)); a stream filter adds its own cases under
   `testdata/streamfilter`. Run `nix run .#connector-dev -- <name> flake
   check -L`, which builds the wasm and runs the Connector's fmt, vet and unit
   tests and the Driver Conformance kit over the corpus. The Connector refuses
   `UPDATE_GOLDENS`, so edit a golden by hand once you have confirmed a change
   is intended. The row's own pins go in `nix/checks/drivers/<name>.nix` with a
   `drivers/<name>` Check row in `nix/checks/helpers/check-rows.nix`
   (`nix/checks/drivers.nix` fails evaluation for a row with no file); the
   `drivers/<name>.nix` files of `claude`, `opencode` and `pi` are the
   models.

An edit under `connectors/<name>/` reruns that Connector's checks in CI's
`connector` lane.

The other adapter families keep per-package Go checks. A runner-family
(`internal/runner/<name>`) or bundled-backend (`internal/forge/<name>`) edit
reruns that adapter's own `runners-<name>-go-test` or `backends-<name>-go-test`;
`launcher-binaries-go-test` (the tests of the packages that link the bundle,
the bundle's own tests, and the registry's cross-adapter guards); and every
derivation built from the whole `cmd/launcher` tree or from the launcher
binaries, such as the binary packages (and so the image, the image-derived
checks and the bats shards), `launcher-go-seam-test` and the cross-build.
`launcher-go-seam-test` stays whole-tree because its seam fixtures name the
image built from the bundle-linking box binary, and several of its
integration-tagged packages (the root, `box`, `driver-exec`, the runner
families and `internal/forge/forgejo`) lie outside the core fileset. None of
that reruns the core checks (`launcher-go-test`, `launcher-go-test-fixtures`,
`launcher-go-fmt` and `launcher-go-vet`), which build from a source without any
runner family, bundled backend, bundle or binary; each adapter's check gofmts
and vets its own package instead. An adapter edit never reruns another
adapter's check either (the bundled backends that build on another, `forgejo`
and `github`, build on the core `git` backend), and a runner-family edit never
reruns a backend check. `runners-go-test-independent` and
`backends-go-test-independent` pin this on file sets: no adapter's go test
source holds another adapter's directory. If the tests import an internal
package missing from that check's fileset, add it to the adapter's `*GoTestShared` list in
`nix/checks/go.nix`. The check vendors from a source without any adapter
directory under `launcherCoreVendorHash`, so an adapter importing a third-party
module no other launcher package uses makes that vendor derivation mismatch the
hash. A module download failure instead fails it with `go mod vendor:
unexpected stderr (likely a module download failure):` and the failing line,
not a hash mismatch. An Ecosystem package (`internal/ecosystem/<name>`) works
the same way: each directory beneath `internal/ecosystem` other than
`ecosystemkit` and `testdata` yields an `ecosystems-<name>-go-test` derivation
with no hand-named attribute, and no other adapter's check holds its directory,
which `ecosystems-go-test-independent` pins. An `ecosystemkit` edit reruns every
ecosystem's check (`ecosystems-go-test-kit-edit-reruns-every-package`), and
`ecosystems-go-test-every-package-has-derivation` fails for a package directory
without one.

`lib/drivers/default.nix` is the registry: the deep module that both
validates and renders every `lib/drivers/` entry (see `claude.nix`), so a
per-Driver file (`claude.nix` itself, and any future sibling) stays pure
data with no validation or rendering logic of its own (issue #624), except
that a Driver may render its own `configFiles` content from shared registry
data (`opencode.nix` expands `lib/credential-paths.nix` and calls
`builtins.toJSON`). A Driver row declares:

- `name`, `package`, `bin`, `flagsCommon`, `agentsJsonTemplate` — the
  fields ADR 0009 already documents. The row declares the session flag
  names core accepts under `argvShape.sessionFlags`; the Connector's
  `SessionFlags` produces the answer (see [Host-side event
  layer](#host-side-event-layer)). The Connector's decoder is the one its
  Pass-log readers share.
- `skillsDirRelative` — where the agent CLI scans for skill files, relative
  to `$HOME`. Required; the harness bakes skill files to the fixed,
  Driver-independent `/agent/skills` path instead (see the `skills` row
  above), and the `box` binary copies them
  (`HARNESS_SKILLS_DIR`, then `OPERATOR_SKILLS_DIR` on top) into
  `$DRIVER_SKILLS_DIR` — rendered from this field — at box startup
  (issue #2489).
- `agentFilesTemplate` — a `{ roster }` function (see [Subagent
  roster](#subagent-roster)) returning an attrset of HOME-relative path →
  file content, for a Driver whose subagents land as on-disk files rather
  than a `--agents` flag (opencode renders
  `.config/opencode/agents/<name>.md`, one per roster entry). Required;
  `claude` returns `{ }` and composes subagents via
  `agentsJsonTemplate` instead, which also takes `{ roster }`.
- `sessionCacheDirRelative` — where the agent CLI's session transcripts
  live, relative to `$HOME`. Optional; a Driver that omits it has no
  resumable session state (see above). When present it must be a non-empty
  `$HOME`-relative path with no leading, trailing or doubled slash and no
  `.`/`..` segment, checked at eval time by `assertShape`.
- `configFiles` — an attrset of `$HOME`-relative path → file content baked
  into the image's home (issue #5345). Optional and unvalidated; a Driver
  whose config lives in hooks (`claude`) omits it. `lib/image.nix` fails the
  build if a path collides with an `agentFilesTemplate` path. opencode uses
  it for `.config/opencode/opencode.json`, its bash credential deny rules.
- `envFiles` — a list of `{ env; pathRelative; }`, for a Driver CLI that
  reads a secret only from a file. Optional. The `box` binary writes each
  set `env` value to `$HOME/<pathRelative>` (mode `0600`, parent `0700`)
  before the first pass, and skips an unset one; preflight owns requiring
  it. `assertShape` requires `env` to be a variable name and `pathRelative`
  a `$HOME`-relative path with no `..` segment or whitespace. pi uses it to
  write `PI_AUTH_CONTENT` to `.pi/agent/auth.json`, `PI_MODELS_CONTENT` to
  `.pi/agent/models.json`, and `PI_SETTINGS_CONTENT` to
  `.pi/agent/settings.json`. Unlike `configFiles`, the value arrives at run
  time, so it can carry a secret; every `envFiles` env joins the Bash scrub
  list and the off-argv set whether or not a credential rule names it.
- `envMerges` — a list of `{ env; into; key; }`, for a Driver CLI whose only
  operator config channel is a baked JSON env var. Optional. Before each pass
  the `box` binary parses the set `env` value as a JSON object and sets it
  under `key` in the JSON-object value of `envCommon.<into>`, leaving the
  rest of the baked value as it was; an unset `env` touches nothing, and a
  non-object fails the pass. `assertShape` requires `env` and `into` to be
  variable names (`into` an `envCommon` key) and `key` non-empty. opencode
  merges `OPENCODE_PROVIDERS_CONTENT` under `provider` into
  `OPENCODE_CONFIG_CONTENT`. Like `envFiles`, every `envMerges` env joins the
  Bash scrub list and the off-argv set, and every `into` var also joins the
  scrub list (not the off-argv set).
- `authContent` — `{ env; oauthProviders; apiKeyProviders?; }`, naming an
  env var that holds a Provider-keyed auth store and the Providers allowed
  an OAuth entry in it. Optional. It renders into the Driver Descriptor,
  and preflight's `driver-credentials` row rejects any other OAuth entry,
  naming the Provider and its API-key variable where spindrift has one,
  else saying the Provider is unsupported. `apiKeyProviders` (string to
  string, default `{}`) maps an OAuth Provider id to the differently
  named Provider its API key is under. pi declares
  `{ env = "PI_AUTH_CONTENT"; oauthProviders = [ "github-copilot" ];
  apiKeyProviders = { "openai-codex" = "openai"; }; }`.
- `argvShape` (ADR 0009, issue #2534) — the Driver's CLI argv-assembly
  shape, an attrset the Go/bash side walks to build the CLI invocation:
  `promptStyle` (`"flag"` or `"positional"`); `promptFlag` (required only
  when `promptStyle` is `"flag"`); `modelFlag`; `modelOmitEmpty` (bool —
  omit the model slot entirely when the model value is empty);
  `agentsFlag` (optional — omit the attribute entirely for a Driver with
  no `--agents` equivalent); `effortFlag`; `sessionFlags`, the list of
  flag names the Driver's session answer may carry (core accepts no
  other; may be empty); and `order`, a permutation of
  the 6 argv slots `prompt`/`model`/`agents`/`session`/`driverFlags`/
  `effort`, restricted to whichever slots actually apply — `agents` is
  excluded from the required permutation when `agentsFlag` itself is
  omitted. See `claude.nix`'s (flag-style, with `--agents`) and
  `opencode.nix`'s (positional-style, without `--agents`) own `argvShape`
  blocks for the two worked examples.
- `providerNamespacedModels` (bool, default `false`) — set when the Driver's
  model ids are `<provider>/<model>`. Optional; today `lib/mkHarness.nix`
  uses it to drop a worker whose model lacks the `/` (issue #5331) and to
  fail evaluation on any other non-empty roster or default model that lacks
  it (issue #5355). It also renders into the launcher's Driver Descriptor
  (`cmd/launcher/internal/driver/descriptor_gen.go`), which the launcher's
  bare-worker gate reads.

The registry validates every entry against this required-attribute list at
eval time (`assertShape` in `lib/drivers/default.nix`): an entry missing one
of the required fields above fails the build with a message naming the
Driver and the missing attribute, before an image is ever produced.
`sessionCacheDirRelative` and, within `argvShape`, `promptFlag`/`agentsFlag`
are the fields this check treats as optional (`argvShape` itself is still a
required top-level attribute); `providerNamespacedModels` is optional too,
and `assertShape` does not check its value. An attribute outside
`requiredAttrs` and `optionalAttrs` (both in `lib/drivers/default.nix`) is
refused, so a misspelt name fails the build; a new Driver attribute is added
to one of those lists. When
`sessionCacheDirRelative` is present, the same check also validates its
shape (above). Cross-half parity with the Go registry
(`cmd/launcher/internal/driver`) stays name-only by design (ADR 0009) —
each half enforces its own entries' completeness independently.

A separate validator, `assertArgvShape`, checks `argvShape`'s internal
structure — `assertShape` above only confirms the attribute is present, not
that its contents are well-formed. `assertArgvShape` requires: `promptStyle`
is `"flag"` or `"positional"`; `promptFlag` is a non-empty string when
required; `modelFlag`/`effortFlag` are non-empty strings; `modelOmitEmpty`
is a bool; `agentsFlag`, when present, is a non-empty string; `sessionFlags`
is a list of distinct non-empty strings; and `order` is
a list containing each applicable slot exactly once, with no missing, extra,
or duplicate slots. Like `assertShape`, it collects every violation it finds
into one `throw` message naming the Driver, rather than failing on just the
first.

The registry also owns rendering: `renderPreamble` turns a validated entry
into the `DRIVER_*` variable block (`DRIVER_NAME` — the launcher selects its
host-side strategy by it — plus `DRIVER_BIN`, `DRIVER_FLAGS_COMMON`,
`DRIVER_SKILLS_DIR`, the last baked as an absolute path under
`/home/agent`, the image's fixed `HOME`) that
`mkHarness` bakes into `agent/entrypoint.sh` ahead of its `exec box` line, instead
of `mkHarness` string-building it inline. The bats harness sources the
exact same rendered bytes (issue #433) before exec-ing the shim, so a
test run and a built image can never drift apart — a bats fixture has no
real `/home/agent` to write skill files into, so `tests/helper.bash`
appends one test-only line *after* the registry-rendered preamble,
redirecting `DRIVER_SKILLS_DIR` at the test's own `$HOME`; the baked
preamble itself renders identically for both. The shim itself
carries no Driver value literals — if the nix-rendered preamble never ran (a
malformed image build), `set -u` fails the `exec box` line on the first unset
`DRIVER_*` value (e.g. `$DRIVER_SKILLS_DIR`), and bash's unbound-variable
message names it, rather than silently impersonating the claude Driver.

`mkHarness` also derives from the two directory declarations above for the
*host*-side half, though the two now diverge (issue #2489). The session
cache half is unchanged: the image bake pre-creates
`sessionCacheDirRelative` agent-owned (so podman/bwrap never fabricate a
root-owned parent when the launcher mounts over it), carried as an
absolute path (`DRIVER_SESSION_CACHE_DIR`, a Launcher input document key
that `runArtifacts` in `lib/preambles.nix` writes and the Go launcher
reads, not the in-box shim) that the Go launcher's OCI and
bwrap adapters mount over directly — no Driver-specific path literal lives
in those runner adapters for session cache. Skills no longer follow this
pattern: `DRIVER_SKILLS_DIR` is carried the same way but is read only by
`box` itself (see the `skillsDirRelative` and `skills`
entries above), not by the Go launcher. The runner adapters instead mount
`SPINDRIFT_SKILLS_DIR` onto a fixed, Driver-independent literal,
`/operator-skills` (`operatorSkillsDir` in
`cmd/launcher/internal/runner/mount.go`), which `box` then copies
into `DRIVER_SKILLS_DIR` at box startup.

The SPINDRIFT_OUTCOME contract — the sections that instruct the agent to
print the `SPINDRIFT_OUTCOME issue=… landing=… status=… note=…` line the
launcher parses to learn the landing reference (a PR URL under
`CODE_FORGE=github`, a branch ref under `CODE_FORGE=git`) — is harness-owned,
not Consumer-tunable. At
`spindrift build` time, a `prompt` that omits the contract gets it appended
automatically (idempotent: a prompt that already has it is left untouched).
A runtime `SPINDRIFT_PROMPT_DIR` override is covered too: `box`
appends the same canonical contract to a rendered issue prompt that omits it,
idempotently, so a runtime-mounted custom prompt can't ship an agent that
never emits the outcome line either.

##### Host-side event layer

A Driver's Strategy does not hand-roll its Pass-log readers. It supplies a
decoder, and the shared readers in `cmd/launcher/internal/driver/driverkit`
turn the decoded stream into the classification, usage report, result text,
transcript and heartbeat ([ADR
0065](adr/0065-drivers-decode-pass-logs-into-canonical-events.md)). The
decoder is a `driver.Decoder` in a Connector (`driverkit.Decoder` on the host): one raw Pass-log line in, zero or more
canonical events (`event.Event`, `driverkit.Event` on the host) out. A line the grammar does not know yields
none; a line outside it yields one `unparsed` event. A decoder may keep
minimal state across lines (say, correlating a tool id to a role), so each
reader takes a `func() Decoder` factory and gets a fresh decoder per scan.

Every decoder must follow the strict/lenient rule `driverkit.Decoder`'s Go doc
states (issue #5418): a malformed strict field costs the whole line for every
reader, even readers that never read that field, and the classifier still
matches it against its terminal markers. Which fields are strict is each
decoder's choice; opencode's cases close this section. Change the Go doc and
this section together.

A Driver's host-side half is one `driver.Strategy` literal
(`spindrift.dev/sdk/driver`), which its Connector registers with
`driver.Register` in `main.go`. The host builds a `driverkit.Strategy` from the
Connector's exports, and `driverkit.New` turns that into the one shared
implementation, `driverkit.Driver`, which satisfies `driver.Driver`, so an
author writes a literal and never calls a reader. The field list below is
`driver.Strategy`'s; `driverkit.Strategy` is the host's mirror of it. Nothing
registers a Driver process-wide: a binary parses its Driver rows
(`driverrows.Parse`) and takes the resulting `driver.Set` from its Connector
runtime. The `driver` package imports no Driver: only the binaries (launcher,
box, driver-exec, orchestrator, quickstart and daemon) import the bundle, which
holds the backend adapters. A library test that needs a Driver builds its own
`driver.Set` from seamtest's compiled-Connector `Strategy()` (the fake
Driver); it never imports the bundle.
`TestOnlyBinariesReachTheBundle` fails on any package outside the binaries
whose tests reach the bundle or a backend adapter other than `git` and `local`
(which core keeps), which is what lets the core `launcher-go-test` check build
from a source holding no github, forgejo or jira adapter (ADR 0066 decision 8,
ADR 0068 decision 7). A library test that needs a tracker or Code Forge uses
`forge.NewFake`, whose reads and writes cross the fixture network
Connector (RelayBundle excepted) and so need
the same `SPINDRIFT_CONNECTOR_FIXTURES_DIR` as `seamtest`. The fields are the
contract:

- `Name` — the Driver identifier; it must match a key in the Nix
  `lib/drivers/` registry.
- `NewDecoder` — builds the CLI's decoder, fresh per scan.
- `TransientPatterns`, `TerminalPatterns` — extra `Pattern`s for the
  classifier, for this CLI's own failure text.
- `Classify` — a `driver.ClassifyOptions`: the policy for an oversized
  line, and `FirstMatch`, which latches the first unrecovered marker instead
  of the last.
- `Totals` — the usage `TotalsSource`. `PerCallTotals` sums every `usage`
  event, for a CLI that reports one tally per call (`opencode`).
  `SessionTotals` sums the `result` events instead, for a CLI whose
  per-session summary is the ground truth for output tokens, cost, turns and
  durations (`claude`); `usage` events then feed only the per-model and
  per-role breakdowns, minus their output tokens: a per-model row's output
  comes from the `result` events' per-model summary (issue #6269), and reads
  `n/a` in the Run usage comment when that summary names no figure for it.
- `WriteTool` — the CLI's file-write tool name; empty tracks no writes.
- `Heartbeat` — a `driver.Heartbeat` opting the heartbeat into
  phase, tool-kind count and model-family labels (`claude` fills it,
  `opencode` leaves it off). Each hook is optional: without `Kind` the
  heartbeat counts no tool calls, so it prints no count lines and never runs
  `Phase`, leaving the phase empty; without `Family` a switch header shows
  the exact model id. `Family` also orders the per-model usage rows.
- `DefaultTopLevelRole` — the heartbeat's role for top-level messages when
  the caller gives none. Empty means the heartbeat attributes no role and
  ignores the caller's too. The transcript always takes the caller's role,
  defaulting to implementor.
- `Result` — how the final message is read: `ResultEvents` (the default)
  reads every `result` event, for a CLI that reports its result as its own
  event; `LastMessage` reads the last assistant message, for a CLI whose
  result is its final message's prose.
- `ResolveExit` — turns the CLI's exit code into the authoritative one; nil
  keeps the exit code unchanged.
- `ResultEvent` — encodes text as one newline-terminated NDJSON event in the
  CLI's grammar, such that `Result` reads it back.
- `SessionFlags` — answers the CLI's session flag and its value for a mode as
  a `SessionFlag{Flag, Value}` (the zero value renders nothing). `Flag` must be
  a name the row's `argvShape.sessionFlags` declares, and `Value` must not
  begin with `-`; the host rejects any other answer, and passes `Flag` and
  `Value` to the CLI as two argv words. An error means the flag could not be
  rendered; the caller must not start the session without it.

Two rules are shared rather than per Driver: a non-empty transcript ends
with a newline, and per-model usage rows sort by the rank `Family` returns,
then by exact model id (by id alone without `Family`). The `claude`
package's decoder is the worked example of a stateful one: it keeps a
task-id to role map, the top-level role a `pass_start` line sets, and a latch
that recognises a `result` line echoing a marker the agent already quoted.

| Kind | Fills (besides `Role`, `MessageID`, `Timestamp` where the line has them) | Read by |
|------|------|------|
| `start` | none; `claude` emits one per assistant or user turn as its progress marker | classifier (progress) |
| `text` | `Text`, and `Synthetic` for a turn the CLI wrote itself | result, transcript, heartbeat; classifier (progress, unless `Synthetic`) |
| `reasoning` | `Text` | classifier (progress) only, never narration or result |
| `tool_call` | `ToolID`, `ToolName`, `ToolInput`, `ToolTarget` | transcript; heartbeat (first call per message, counted and phased only with a `driver.Heartbeat` `Kind` hook); classifier (progress) |
| `tool_result` | `ToolID`, `ToolName`, `ToolTarget`, `ToolOutput`, `IsError`, `Subagent` | transcript; classifier (progress) |
| `usage` | `Tokens`, `Model`, `Effort` | usage (not progress); Pass tallies read `Effort` |
| `model` | `Model`, and `Effort` when the Driver sets it | heartbeat (model change; the role header shows `model:effort` when `Effort` is set) |
| `error` | `Text`, `ResetAt` | classifier (transient markers) |
| `unparsed` | `Text` | classifier (terminal markers only) |
| `result` | `Text`, session totals (`Tokens`, `DurationMs`, `DurationAPIMs`, `NumTurns`) | result (replaces text so far); usage, summed under `SessionTotals`; heartbeat (flushes counts and, once a turn count is known, prints the turn line; a result with no decodable turn count is dropped) |
| `host_op` | `HostOp` | heartbeat (rendered by `FormatSpindriftOp`); the host's own `spindrift_op` lines, in every Driver's stream |

The progress kinds are `driverkit.IsProgress`; opencode's `ResolveExit`
reads the same set to tell a recovered `error` from an unrecovered one.
A per-call usage span runs from the earliest stamped event of any kind to
the last `usage` event.

`driverkit/event.go` holds the field-level contract, including what each
reader does with an event. A few conventions matter to a decoder author.
Decode a CLI's thinking output to `reasoning`, never `text`, or it surfaces in
the verdict scan and heartbeat. Emit one `usage` event per model call, not a
running total. `Role` is a subagent's role or, for a top-level event, the
pass role in force; `""` means the reader's default top-level role, so a CLI
with no subagent attribution leaves it empty throughout. `InSubagent` marks an
event attributed to a subagent: per-role usage keys on it, so a non-subagent
event lands under `usage.MainLoopAgent` whatever pass role it carries. The
transcript renders a tool line from `ToolName`, `ToolTarget`, `ToolOutput`,
`IsError` and `Subagent`, so a decoder fills those rather than formatting the
line itself.

Canonical events never leave the driver packages. The `Driver` interface is
the one seam: no caller outside them decodes a line or sees an `Event`.
`opencode`, `claude` and `pi` are all built on this layer, and every reader,
`claude`'s heartbeat included, runs on it.

###### opencode's strict and lenient fields

opencode reads its tool fields (`callID`, `tool`, `state`) and the `error`
payload leniently (a non-string `error` falls back to its raw JSON), so
`{"type":"tool_use","part":{"callID":"c3","tool":"bash","state":7}}`
still yields a `tool_call` (progress for the classifier), but the transcript
shows it with no target, input or output. Every other field opencode reads is
strict, including the `spindrift_op` payload: a `spindrift_op` line whose
payload fails to decode is likewise one `unparsed` event, while one with no
payload yields none. On lines opencode itself never writes:

- `{"type":"text","timestamp":"soon","part":{"text":"hi"}}` reaches neither the
  transcript nor the result text (nor the heartbeat).
- `{"type":"text","part":{"text":5}}` is progress neither for the classifier
  nor for opencode's `ResolveExit` recovery check, so an earlier error stays
  unrecovered.
- `{"type":"step_finish","part":{"text":5,"tokens":{"input":3}}}` yields no
  `usage`; `step_finish` is never progress either way, so the classifier only
  matches the raw line against its terminal markers.

opencode's `ResolveExit` finds errors with its own narrower decode; see
`isErrorEvent`.

##### Driver Pass-log corpus

Every Driver also carries a corpus of Pass logs under
`connectors/<driver>/testdata/corpus/<case>/pass.jsonl`
(issue #5180), seeded from the synthetic per-Driver fixtures and grown with
scrubbed real logs. The seed logs are frozen copies that deliberately do not
track later edits to those fixtures (the corpus pins behaviour, so a fixture
edit must not move a golden). The Connector's conformance check replays it:
driverrows' `TestCorpus` loads the compiled wasm and calls `conformance.Run`
(`cmd/launcher/internal/driver/driverkit/conformance`) with its Strategy, which
drives the Driver over each log and compares its output to goldens beside it,
under `connector-<driver>-conformance`:
`classification.golden.json` (transient-vs-terminal classification),
`usage.golden.json` (token and cost report),
`heartbeat.golden.json` (heartbeat lines and `OnModel` calls),
`transcript.golden.txt` and `result.golden.txt` (the rendered transcript and
final result), `resolve-exit.golden.json` (exit-code resolution), and, for a
reviewer-role case only, `verdict.golden.json` (what the review verdict scan
returns for the transcript). It also replays each heartbeat in chunks.
A case may add `stdout.raw`, the CLI's unfiltered stdout (else the case's
recorded `pass.jsonl` is the raw input). The kit replays it through
the Driver's stream filter whole, one byte at a time and in seeded random
chunks, flushing at the end, and a second flush must add nothing. A Driver
with a filter matches `stream.golden.txt`; one without must forward the bytes
unchanged and owns no such golden. `conformance.RunStreamFilter` runs this
check alone. The test fails until a Driver has at least one `<case>` log.

The transcript and heartbeat render under the default `implementor` role. A
review-pass case opts in to the reviewer role with a `render.json` beside its
log (`{"topLevelRole":"reviewer"}`, issue #5336), so its transcript golden
shows the `[reviewer]` prefix the verdict scan reads.

The opencode cases `rate-limit-reset`, `recovered-error`, and `unsupported-flag`
(issue #5353) are synthetic, with no real log yet: their shapes come from
opencode v1.18.35's source (`run.ts` `emit()` and the yargs fail handler), and
a scrubbed real capture should replace them when one exists.

The real opencode cases, captured on v1.18.35, pin `LastMessageText`'s
grouping by `part.messageID`: their result goldens hold only the last
message's text, and `TestDecode_CorpusLines` fails if any real text event
lacks a `messageID` (issue #5389).

To add a log, scrub a raw capture, then review it by hand. The scrubber
redacts credential-shaped strings, emails, host home paths (anything under
`/home/<user>` or `/Users/<user>` except the Box's `/home/agent`) and the
`GIT_USER_NAME` value in the `dispatch_start` knobs. It also
blanks the JSON values that carry repo content: tool results and their
output, file bodies in tool inputs (`content`, `old_string`/`new_string` and
the like, plus a subagent's `prompt`), heredoc bodies inside a tool's
`command` (the inline code, file or message a command fed in, keeping the
opener and terminator lines), thinking text, subagent task text, and
`opencode` tool output. It keeps what the readers use, such as `file_path`,
the rest of `command` and `subagent_type`, so the blanks show mainly in the
Transcript golden. A heartbeat phase can also move when a heredoc body was
the only place a phase word like `go test` appeared. Assistant text, the
command lines themselves and result text stay as written, because the
outcome line and heartbeat depend on them. A pi `subagent` result keeps its
`details` (mode, and each child's agent, model, step, exit code, usage and
message structure), blanking only the free text inside; every other pi tool's
`details` is blanked whole. Read those for private content before committing.

```sh
cd cmd/launcher
go run ./internal/driver/corpus/scrub raw.jsonl \
  ../../connectors/<driver>/testdata/corpus/<case>/pass.jsonl
```

Then write its goldens by hand: a Connector's conformance check refuses
`UPDATE_GOLDENS`, and a mismatch names the first differing line. Goldens are
permanent: change them only in a change that deliberately alters a reader's
output (a behaviour fix), never in a Driver's switch to the shared readers
(issue #4944), where an unchanged golden is the proof the switch preserved
behaviour. The kit's `credentials`
subtest rejects any credential-shaped string, email, host home path or
`GIT_USER_NAME` value in the corpus, in CI and the in-box gate. It cannot
recognise repo content, so it does not check that bodies were blanked.

#### Loop/background affordances are stripped, not merely discouraged

A headless Box run has no harness watching for a promised re-invocation:
`ScheduleWakeup`/`CronCreate`/`CronDelete`/`CronList`/`RemoteTrigger`/`Monitor`
each end the Driver's turn trusting a later wakeup the runner never delivers,
and a backgrounded Bash call (`run_in_background: true`) does the same for a
gate the Driver never blocks on (issue #1542 lost a run this way: the Driver
backgrounded its test gate, called `ScheduleWakeup`, and the run ended with
zero work pushed). Issue #1609 makes both structurally impossible rather than
relying on prompt wording alone (issue #1608 hardens that wording, but as
explanation, not enforcement):

- `claude.nix`'s `flagsCommon` carries a `--disallowedTools` entry naming the
  six scheduling tools above, so the claude Driver never sees them in any of
  the three passes that share `flagsCommon` (main run, conflict-resolve, fix)
  — a tool the model can't see, it can't call.
- `run_in_background` is a parameter of the Bash tool call, not a tool name,
  so it can't be stripped the same way. `lib/image.nix` bakes a Claude Code
  `PreToolUse` hook (`agent/reject-background-bash.sh`, registered by a
  `~/.claude/settings.json` the image now ships) that denies any Bash call
  carrying `run_in_background: true`, with a message telling the Driver to
  rerun the command in the foreground and block on it. `run_in_background`
  only sees the structured tool-call parameter, so a foreground Bash call
  can still self-background at the shell level — a trailing or mid-command
  `&`, or `nohup` — without ever setting that parameter. Issue #1620 widens
  the same hook to also parse `tool_input.command` for that: it masks quoted
  and backslash-escaped characters, then denies any standalone `&` control
  operator (as opposed to `&&`, a `>&`/`<&`/`&>` redirection token, or the
  `|&` pipe operator) or a `nohup` invocation. Issue #1635 further widens
  the same hook to also deny `setsid` and bash's `coproc` keyword, two more
  concrete shell-level detachment mechanisms; other detachment tools
  (`disown`, `at`, `systemd-run`, `screen -d`, `tmux new-session -d`, etc.)
  remain a deliberately out-of-scope judgment call for future work. Issue
  #6216 stops the masker treating everything inside double quotes as inert
  text: bash runs command substitution (`$(...)` and backticks) there, so
  the masker scans it as live code and `echo "$(nohup cmd &)"` denies while
  `echo "foo & bar"` still allows. It also honours `\'` inside ANSI-C
  `$'...'` quoting, and a `$(...)`, backtick, or `$'...'` left unclosed at
  end of input fails closed (denies). Issue #6240 makes the masker read
  heredocs: a quoted-delimiter body (`<<'EOF'`, `<<"EOF"`, `<<\EOF`,
  `<<-'EOF'`, `<<$'EOF'`) is inert text, so a signal body quoting
  `sleep 300 &` passes, including inside `"$(cat <<'EOF' ...)"`. A
  heredoc delimiter holding a `$'...'` escape, an unclosed quote, or a
  backslash-newline fails closed, and an unquoted body line ending in a
  backslash joins the next line before the terminator test, as in bash.
  A `<<` in a `#` comment, `${...}`, or arithmetic opens no heredoc, so
  the lines after it are still scanned, and an unclosed `${...}` or
  `$((...))` fails closed too. An unquoted body is still scanned, since bash expands `$(...)` and
  backticks there; `<<<` stays a here-string scanned as code. Two edge
  cases are accepted false positives rather than chased: a literal `&` in
  arithmetic context (`$((3 & 4))`, including inside double quotes), and
  an `&` or keyword in an unquoted heredoc body, which denies a call that
  was actually safe.

Issue #2011 found a second, unclosed vector for the same failure mode:
the async `Agent`/`Task` subagent-launch tool backgrounds *by default*
(unlike Bash, which backgrounds only when explicitly told to) and is covered
by neither of the two controls above — `--disallowedTools` can't strip
`run_in_background` (a parameter, not a tool name, same as Bash's own), and
`reject-background-bash.sh`'s `PreToolUse` matcher is Bash-only. A Driver
launching its own scout/reviewer/filer subagents (the harness's own
prompt-directed workflow) could park its turn awaiting a notification a
one-shot `claude -p` session never receives, exactly like the `#1542`
`ScheduleWakeup` shape. Investigation ruled out the issue's other working
hypothesis — that `reject-background-bash.sh` was somehow inert specifically
under the orchestrator (`cmd/launcher/orchestrator`, then switchable with
the since-removed `ORCHESTRATOR_ENABLED`): the orchestrator
loops `driver-exec` for additional passes, but every pass — direct or
orchestrator-invoked — spawns the same `claude` binary with the same
`$HOME`, the same `--driver-flags` (`DRIVER_FLAGS_COMMON`, byte-identical
across both paths), and no `Env` override in either Go binary's
`exec.Command` call, so `~/.claude/settings.json`'s hooks were never
reachable by one path and not the other. The `#1998` dogfood run's park was
gap (b) alone.

The fix closes gap (b) at the tool-schema level rather than adding a third
`PreToolUse` hook: `CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1`, a `claude`-native
env var with no public doc naming it as of this writing — confirmed instead
by reading the pinned `claude-code` 2.1.204 binary directly (`strings
bin/.claude-wrapped | grep CLAUDE_CODE_DISABLE_BACKGROUND_TASKS` finds it
gating `.omit({run_in_background: true})` on the Bash, Agent/Task, and
PowerShell tool schemas each). That reading is a snapshot, not the durable
guard: `nix/checks/baked-toolchain.nix`'s
`drivers-claude-cli-knows-disable-background-tasks-env` re-greps whichever
`claude-code` build is actually pinned, on every run, so a future version
that renames or drops the var fails CI loudly there instead of leaving the
Driver's export silently inert.

Setting it makes the CLI omit `run_in_background` from the `Bash`, `Agent`/
`Task`, and PowerShell tools'
own input schema entirely, so the Driver can never *request* async
execution from any of them — stronger than a deny hook, which still
requires the model to notice and correctly act on a denial after already
committing to the async framing mid-turn. `lib/drivers/
default.nix`'s `renderPreamble` grew a generic `envCommon` seam (an optional
per-Driver attrset of env vars, alongside `flagsCommon`'s CLI args) so
`claude.nix` can declare this one var without leaking a claude-specific
literal into the shared `lib/image.nix`; it renders as an `export` line in
the same `driverPreamble` text `flagsCommon` already flows through, so it
reaches `claude` under both the direct and orchestrator invocation paths
identically, and reaches both the OCI and bwrap runners identically (the
export lands in the shim's own shell process, which `exec`s `box`, so every
child inherits it, rather than a runner-specific `Config.Env`/`--setenv` list).
Disallowing `Agent`/`Task` outright via `--disallowedTools` was rejected —
scout/reviewer/filer subagent delegation is core to the harness's own
prompt-directed workflow, not a re-invocation promise like `ScheduleWakeup`.
`reject-background-bash.sh` is unchanged and still needed: it's the only
control over a Bash call that self-backgrounds at the shell level (a
trailing `&`, `nohup`, `setsid`, `coproc`), a vector
`CLAUDE_CODE_DISABLE_BACKGROUND_TASKS` doesn't reach since it only ever
governs the structured `run_in_background` parameter.

#### Self-inflicted secret reads are denied per Driver

Spec #1907's problem statement: an operator's direct experience is that the
Driver has read secret-bearing files into its own context despite being told
not to, and once a secret is in the transcript there is no output redaction
— it's effectively leaked into per-issue logs, PR bodies, and issue comments.
Issue #1909 closes this, for the claude Driver, with two Harness-enforced,
always-on defaults inside the Box — no operator configuration, no opt-out.
Issue #1927 replaces the first of the two after a production regression. The
opencode Driver never reads Claude Code's `settings.json`, so neither hook
runs under it directly; its own controls are the last bullet below (issue #5345)
and the guard plugin described after this list (issue #5346):

- **Env-credential scrub hook (issue #1927; supersedes the
  `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1` approach below).** Issue #1909
  originally baked `export CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1` into the
  entrypoint so Claude Code's own subprocess isolation would strip
  `ANTHROPIC_API_KEY` / `CLAUDE_CODE_OAUTH_TOKEN` from every subprocess it
  spawns. Issue #1926 found that feature bundles two effects that make it
  unusable inside the Box: it forces the Driver's permission mode to
  `default` (every Bash call then "requires approval", and a headless Box
  has no interactive approver to give it), and it wraps every Bash
  subprocess in Claude Code's own nested bwrap sandbox — which cannot mount
  `/proc` inside the Box's own outer bwrap sandbox. That second failure was
  reproduced directly (not just inferred from the production postmortem):
  invoking bubblewrap for a nested `--proc /proc` mount inside this
  harness's own bwrap-sandboxed build environment fails with the identical
  `bwrap: Can't mount proc on /newroot/proc: Operation not permitted`,
  across every `--unshare-user`/`--disable-userns` combination tried — the
  constraint is a kernel/capability boundary on nested mount-namespace
  `/proc` mounts, not a bwrap flag this harness can tune away. #1926
  reverted the baked export; #1927 replaces it with a third `PreToolUse`
  hook, `agent/env-credential-scrub.sh`, registered for the `Bash` matcher
  only (the threat is a spawned subprocess's environment, and `Read` never
  spawns one). It rewrites every Bash call, via
  `hookSpecificOutput.updatedInput` — a documented PreToolUse capability,
  independent of `permissionDecision` in Claude Code's own hook-output
  schema, that lets a hook replace a tool call's input before it runs — to
  `unset` every variable in the shared credential list (the variables of
  every credential rule, `envFiles` and `envMerges` row, plus each `envMerges`
  `into` var, `agent/credential-vars`; see
  below) ahead of the Driver's original command, and asserts no
  `permissionDecision` of its own on that path (the same silent,
  no-explicit-opinion posture `reject-background-bash.sh`,
  `credential-deny.sh`, and `bash-output-tee.sh` use for a call they don't
  deny — other hooks share the `Bash` matcher, and an explicit `allow` here
  could read as this hook's opinion overriding a sibling's `deny` on the same call). The
  rewrite is an actual removal from the subprocess's environment, not a
  denylist of dump commands: `env`/`printenv`/`set`/`export -p`/a direct
  `$VAR` expansion all come up empty as a structural consequence, with no
  per-command list to maintain or route around. Two vectors the rewrite
  alone can't close are denied outright instead: reading a *different*
  process's `/proc/<pid>/environ` (most plausibly the Driver's own, which
  legitimately still holds the credential for its own API auth — no
  rewrite of the current call can scrub another process's memory), and
  reading the *current* shell's own `/proc/<pid>/environ` via a pid form
  other than `self`/`thread-self` (`$$`, `$BASHPID`, `$PPID`, a glob) —
  confirmed empirically that `unset` clears what a subprocess forked
  *after* it sees at `/proc/self/environ`, but not the still-alive
  original shell's own environ region for its own lifetime, and the hook
  can't resolve which pid a piece of static command text refers to, so
  every `/proc/.../environ` reference is denied rather than parsed. Unlike
  the reverted mechanism, this hook never touches the Driver's permission
  mode or bash sandbox, so it structurally cannot reproduce either #1926
  failure mode.
- **Guard hooks fail closed (issue #5400).** Claude Code runs the tool anyway
  when a `PreToolUse` hook exits anything but 0 or 2, so each registered
  `PreToolUse` command wraps its hook in an inline `sh` check: a hook that
  cannot run (missing file, bad interpreter, missing or broken `jq`) or
  exits any other code blocks the call with exit 2 and a stderr message
  naming the hook. A hook's own allow, deny JSON, and exit 2 pass through
  unchanged. The wrap covers `bash-output-tee.sh`, so a failure there (for
  example `/tmp` full or read-only) now blocks the Bash call too. A hook
  that hangs would also fail open, since Claude Code treats its own hook
  timeout as a non-blocking error, so the wrapper runs each hook under
  coreutils `timeout -k 2 10` (issue #5413): after 10 seconds the hook is
  sent TERM, then KILL 2 seconds later, and the call is refused as `timed
  out` (or `failed` for a killed hook), matching the opencode plugin's
  10-second bound. A missing `timeout` binary exits 127 and refuses as
  `cannot run`. Each `PreToolUse` entry also sets Claude's own hook
  `timeout` to 30 seconds, above the wrapper's 12-second worst case, so a
  lower Claude default never cuts the wrapper off first.
- **Credential-read deny hook.** A second `PreToolUse` hook,
  `agent/credential-deny.sh`, is baked in and registered in the image's
  `~/.claude/settings.json` alongside `reject-background-bash.sh` (issue
  #1609) — one entry each matched on `Read`, `Bash`, `Edit` and `Write`, all
  pointing at the same script, since a Bash call can `cat` a credential path
  the same way a Read call can open it, and an Edit or Write call can
  overwrite one. Matching is boundary-aware, not a full-string suffix
  check, so it catches the path anywhere in a Bash
  command — piped, redirected, or passed to `cp` — not just when the
  command ends with it. It denies a `Read`/`Bash`/`Edit`/`Write` call naming
  `.claude/.credentials.json`, `.config/gh/hosts.yml`, or a `.env`/
  `.env.<variant>` dotenv file (Edit and Write match under every Driver, so
  an Edit or Write of a template such as `.env.example` in a Target repo is
  refused like a read), home-wide (not gated to any one Driver
  invocation, since every pass sharing the Box's `$HOME` — main run,
  conflict-resolve, fix — should be equally unable to read these paths).
  Implemented as a hook, not a
  `permissions.deny` rule, for the same reason `reject-background-bash.sh`
  is: the Box invokes the Driver with `--dangerously-skip-permissions`,
  which bypasses the permission-rule system entirely, but hooks are their
  own enforcement layer and still fire under that flag.
- **opencode credential deny config (issue #5345).** Under the opencode
  Driver the hooks above do not run directly; the guard plugin below runs
  `credential-deny.sh` on opencode's `bash`, `read`, `edit` and `write` calls.
  The Driver entry (`lib/drivers/opencode.nix`) also carries `permission.read`,
  `permission.edit` and `permission.bash` rules, all literal `"deny"`,
  generated from `lib/credential-paths.nix` (the hook's
  paths, pinned to it by a parity check, including opencode's own auth store,
  `.local/share/opencode/auth.json`) as a floor beneath the plugin. The read
  and edit rules ride in `OPENCODE_CONFIG_CONTENT`, the one source opencode
  merges after project config: it keeps permission keys in first-insertion
  position and matches last-wins, so keys in the baked global file sat before a
  Target repo's `"*": "allow"` and lost to it, while env-merged keys land
  after it (barring the pre-declared-key residual below). The bash rules stay
  in the baked `~/.config/opencode/opencode.json` (`configFiles`), since at
  about 231 KB they exceed the 128 KiB single-argument limit
  (`MAX_ARG_STRLEN`) an env value must fit. A roster agent's `permission:`
  map omits granted keys, so it cannot re-allow these paths (see the roster
  text above). The Box
  runs opencode with `--auto`, which approves only asks that no rule denies,
  and a deny wins over opencode's built-in read defaults because its
  permission evaluation takes the last matching rule and user config follows
  its defaults. Read and edit rules match the worktree-relative path
  (`P` and `*/P`); `permission.edit` gates opencode's edit, write and
  apply_patch tools; the plugin covers edit and write but not apply_patch,
  whose paths live in `patchText` headers, so the floor is apply_patch's only
  guard (the runtime check exercises edit and write, not apply_patch); bash
  rules match each parsed command's text, with the hook's lead/trail boundary
  classes enumerated character by character (a check sweeps them against the
  real hook, and explicit deny cases pin `#`, `[`, `=` and `'`), so
  `config.env`, `.envrc`, and `printenv` stay allowed. The config alone is not
  at parity with the hook, and the plugin covers what it misses: opencode
  builds bash patterns only from simple commands, so a redirect on a compound
  command, a bare `x=$(<file)`, or a `*` or `?` next to the path (`cat .env*`)
  never reaches its matcher, but the hook sees the raw command text and
  refuses all of them. Residuals stay open:
  - Like the hook, it is a text match: a path split across arguments or
    built from a variable escapes it.
  - A Target repo's top-level `permission.read` or `permission.edit` allow
    (`opencode.json` or `.opencode/opencode.json`, string-valued or a `"*"`
    key) no longer widens the floor: `drivers-opencode-credential-deny-runtime`
    exports the env and proves read, edit and write stay denied under each.
    Three forms still widen the config: a project's per-agent
    `agent.<name>.permission` allow, which opencode applies after top-level
    rules; a top-level `permission.bash` allow, which beats the baked bash
    rules; and a top-level `permission.read` or `permission.edit` map that
    itself declares a floor key (say `.env`) before its `"*"`. That key keeps
    the project's earlier position, the env merge changes only its value, and
    the `"*"` wins; the runtime check pins this, while a floor key the project
    did not declare still holds. Only the plugin holds there, and it throws
    before opencode's permission check. The runtime check cannot drive it,
    because `opencode debug agent --tool` skips plugin `tool.execute.before`
    hooks; `opencode-guards-test` covers the plugin's refusal for read, bash,
    edit and write.
  - `apply_patch` has no plugin coverage, and the pinned opencode enables it
    only for `gpt-*` models. Under a per-agent project override that allows
    it, nothing refuses a credential path.
  - A Target repo's own `.opencode/plugin/` (or `.opencode/plugins/`) code
    loads after the global plugin and runs arbitrary code in the Driver
    process, so it could rewrite a call's arguments after the guards ran. No
    in-process guard stops it.
  - If opencode cannot import the plugin at all, it logs `failed to load
    plugin` and runs without it, leaving only this config. Nothing refuses
    the run then; `opencode-guards-test` proves the baked file importable at
    build time instead (see the plugin section below).
  - opencode tools other than `bash`, `read`, `edit` and `write` (such as
    `grep`, `glob` or `apply_patch`) are not guarded by the hook, as under
    claude, whose matchers are `Read`, `Bash`, `Edit` and `Write`.
  - The env-credential scrub has no permission-config equivalent; the guard
    plugin below runs the scrub hook itself on each opencode Bash call.
  - Formatters and LSP servers are subprocesses opencode starts with its full
    environment, credentials included, outside the Bash tool and so outside
    the scrub. Both are off by default in opencode, but a Target repo's
    project config could turn them on, so the Driver pins
    `{"formatter":false,"lsp":false}` in `OPENCODE_CONFIG_CONTENT` (to which an
    operator Provider is merged, see [opencode Driver: self-hosted
    Providers](#opencode-driver-self-hosted-providers)), which
    opencode merges after project config. A Target repo cannot enable them.
    A check starts a project-defined LSP server with the real binary (from
    root `opencode.json` and from `.opencode/`) and reads the formatters'
    state from the resolved config, so an opencode bump that changes that
    merge order fails the build instead of silently reopening the gap.
    Local MCP servers stay a residual: opencode has no global off switch for
    them, so a local MCP server a Target repo defines inherits the full
    environment, credentials included. Severity is low, since the repo
    already controls the commands those servers run.

None of these controls break legitimate agent work: `gh`, `git`, and the
Driver authenticate via environment variables already forwarded into the
Box, so they never need to *read* these files or *dump* their own
environment.

The variables the Bash tool must never inherit live in one baked file,
`/home/agent/.claude/hooks/credential-vars`: every env var a Driver's
credential rules, `envFiles` or `envMerges` name, which `nix run .#regen` renders from the
rows in `lib/drivers/*.nix` (the launcher's shared `OffArgvKeys` takes its
Driver half from the same render), so a new Driver's keys cannot miss either
list. It is
parsed by the sibling `credential-vars-parse`, which both
`env-credential-scrub.sh` and `bash-output-tee.sh` source so the two `unset`
lists cannot drift. The `CREDENTIAL_VARS_FILE` environment variable overrides
the path. A missing or empty list, or a missing helper, fails closed: the
scrub hook denies the Bash call and the tee hook exits 2.

#### The opencode Driver guards Bash and Read through a plugin

opencode never runs Claude Code's `PreToolUse` hooks, so the `opencode` Driver
bakes a plugin instead (issue #5346): `agent/opencode-guards.js`, placed at
`~/.config/opencode/plugins/spindrift-guards.js`, which opencode registers on
its own — no `opencode.json` entry. It is absent from the `claude` image. Its
`tool.execute.before` hook runs the same baked scripts on every `bash` call
(and `credential-deny.sh` on every `read`, `edit` and `write` call, its
`filePath` mapped to the hook's `file_path`), in this order:

<!-- BEGIN GENERATED OPENCODE HOOK ORDER -- nix run .#regen -- DO NOT EDIT -->
1. `reject-background-bash.sh`
2. `credential-deny.sh`
3. `env-credential-scrub.sh`
4. `bash-output-tee.sh`
<!-- END GENERATED OPENCODE HOOK ORDER -->

Running the baked scripts keeps their logic, messages, and the shared
credential list single-sourced. Each hook sees the arguments the hooks above it
rewrote. A hook deny throws the hook's own message, refusing the call; the
scrub's `unset` rewrite is applied to the command. A hook that cannot run or
answer refuses the call rather than letting it through with its credentials
intact or without the tee's log. The same holds when `jq` cannot run (the
hooks allow silently without it) and when a hook row names a tool the plugin
does not map: the plugin refuses every guarded call, or every call when a
tool is unmapped, since opencode skips a plugin whose load throws.
The refusal is a throw in `tool.execute.before`, which precedes opencode's
permission check, so a Target repo's allow rule cannot widen it.

Its `tool.execute.after` hook runs the summary hook (the `PostToolUse` row of
`lib/bash-hooks.nix`) on the same rewritten arguments and replaces the tool output
with the script's `updatedToolOutput`, so the [Bash command-output
interceptor](#bash-command-output-interceptor) bound holds under `opencode` too
(issue #5358), keeping opencode's trailing `<shell_metadata>` block (the timeout
or user-abort notice) after the summary. Unlike a before hook, a failing
summary hook leaves the result unchanged, since the call has already run.

The plugin is plain ESM with `node:` builtins only, since opencode's
background `npm install` into its directory fails offline. If opencode cannot
import the module at all (missing file, syntax error) it logs `failed to load
plugin` and runs without it; only the credential deny config's permission
rules then remain, which still cover the plain forms. The baked file is
fixed, `opencode-guards-test` proves it importable at build time, and
`opencode-guards-plugin-baked-into-image` checks the image carries it. A
Target repo's own `.opencode/plugin/` code loads after this plugin and is not
guarded against (see the residuals above).

### Cold-run toolchain nudge

When a Box runs **without a configured `prefetch`** and the cloned Target
contains a recognized dependency lockfile, `box` logs a one-time
informational hint after the clone:

```
==> hint: go mod project detected; set 'prefetch' to warm dependency caches per run, or 'packages' to bake a toolchain into the image
```

The hint names the detected ecosystem and the two knobs that help:

| knob       | effect                                                                  |
| ---------- | ----------------------------------------------------------------------- |
| `prefetch` | shell snippet that runs in the work tree after each clone; use it to download and cache dependencies so the agent doesn't fetch them cold on every tool invocation; under bwrap it's part of the agent-closure freshness dimension (ADR 0043) |
| `packages` | bakes a toolchain into the image itself; pre-warmed across runs (no per-run network fetch needed) |

Detection covers the following files (first match wins) — a lockfile for most
ecosystems, but Gradle projects don't always commit one, so any of its
build/settings files is enough on its own:

<!-- BEGIN GENERATED LOCKFILE CLASSIFICATION -- nix run .#regen-goldens -- DO NOT EDIT -->
| file(s)                                                                                         | reported ecosystem |
| ----------------------------------------------------------------------------------------------- | ------------------ |
| `Cargo.lock`                                                                                    | cargo              |
| `package-lock.json`, `yarn.lock`, `pnpm-lock.yaml`                                              | npm/pnpm/yarn      |
| `go.sum`                                                                                        | go mod             |
| `build.gradle`, `build.gradle.kts`, `settings.gradle`, `settings.gradle.kts`, `gradle.lockfile` | gradle             |
| `packages.lock.json`                                                                            | dotnet             |
<!-- END GENERATED LOCKFILE CLASSIFICATION -->

Unrecognized ecosystems emit no hint. The hint is suppressed entirely when
`prefetch` is already configured, so it is ignorable once you have acted on it.

### Calling `mkHarness` directly

The flake-parts module is a thin shim over the engine. Any flake — flake-parts
or not — can call the function itself:

```nix
spindrift.lib.mkHarness {
  inherit (nixpkgs) ...;      # pass your locked nixpkgs input + system
  nixpkgs = inputs.nixpkgs;
  system = "aarch64-darwin";
  packages = p: [ p.go ];
}
# => { image, spindrift, packages, apps, internals }
# packages.spindrift is the CLI; add it to a devShell so `spindrift` is on PATH.
```

`internals` bundles every check-only output (contract files,
`driverExecBin`, `roster`, …); only `image`, `spindrift`, `packages`, and
`apps` are the versioned Consumer contract (ADR 0010).

`mkHarness` takes the locked *nixpkgs input* (not a pre-built `pkgs`) so it can
map a darwin `system` to its Linux twin and re-instantiate for the OCI image —
keeping the agent's toolchain and your dev shell from one pin (ADR 0002).

A harness built from `perSystem.spindrift.*` and one built by calling
`mkHarness` directly with the same arguments are byte-identical.
`flakemodule-equivalence` and `flakemodule-fixture` in
`nix/checks/equivalence.nix` enforce that: the first compares this repo's own
module config against the equivalent direct call, the second a minimal
flake-parts consumer that imports the shim — evaluated in-repo through a
nested `mkFlake`, so an out-of-tree consumer's own locked import of the module
is not itself covered. Both compare the two `packages.spindrift` wrapper
store paths, and only because those already match does the wrapper's
`--input` run document — the direct call's own — stand in for both when the
baked image store path is grepped out of it; the guarantee is therefore
about what the CLI is rather than about every app a harness exposes, and the
daemon wrapper path still has no equivalence seam (issue #3701).

### Calling the roster helpers directly

`spindrift.lib.rosterLib` (issue #2560) is part of that same versioned
Consumer contract. It's a curried function: call it with your own `lib` to
get `{ normalizeRoster; dropOptedOut; defaultRoster; }`. `defaultRoster` is what
`mkHarness`'s no-explicit-roster fallback path uses internally to build the
five-agent scout/reviewer/filer/worker/review-axis roster — a Consumer can
call it directly to build a custom roster without hand-authoring all five
entries.

```nix
perSystem = { inputs, lib, ... }: {
  spindrift.agents.drivers.claude.models.roster =
    (spindrift.lib.rosterLib { inherit lib; }).defaultRoster {
      byName.reviewer.model = "claude-opus-5";
    };
};
```

The other two functions in the returned attrset are `dropOptedOut` and
`normalizeRoster`. `normalizeRoster` is the same validation/`promptFile`-default
pass `mkHarness` runs on every roster before handing it to a Driver (issue
#2152 slice A), useful to a Consumer building an entirely hand-authored
`roster` list who wants it caught at eval time rather than downstream.
`dropOptedOut` is the #392 opt-out step: it drops any entry whose `model` is
the explicit `""` sentinel, the step `mkHarness` runs after `normalizeRoster`
and right before handing the roster to a Driver.

### Connector subflake shape

A Connector (ADR 0073) is a subflake that adds backend or Driver rows from
outside core. This section covers the Nix shape and, under [Driver rows on a
Connector](#driver-rows-on-a-connector) and [Backend rows on a
Connector](#backend-rows-on-a-connector), how a row reaches the binaries. The
root flake registers six Connectors, `connectors/claude`,
`connectors/github` (see [The github Connector](#the-github-connector)),
`connectors/jira` (see [The jira Connector](#the-jira-connector)),
`connectors/forgejo` (see [The forgejo Connector](#the-forgejo-connector)),
`connectors/opencode`, the opencode Driver's host half, and `connectors/pi`,
the pi Driver's host half. Both are the only implementation of their Driver
(issues #6877 and #6878 deleted the native Strategies) and take neither
`shadow` nor `primary`; what the other registered facts mean at runtime is
issue #6751. The worked example is the fixture Connector in
[`nix/fixtures/connector/`](../nix/fixtures/connector/).

- **Entry point.** `default.nix` is a plain-Nix file that exports
  `lib.connector`, a `callPackage`-style function. It takes `{ core }` and
  returns the Connector's `data`, so one Connector evaluates against
  whichever core the caller holds:

  ```nix
  { lib.connector = { core }: { data = import ./data.nix { inherit core; }; }; }
  ```

  A Connector that compiles to wasm also exports `package`, a function of the
  caller's `pkgs` returning the build (`connectors/claude` returns
  `$out/claude.wasm`). A Connector that ships prompt fragment files also
  exports `fragments`, the `{ name; dir; shipped }` contribution its data
  carries as `fragments`, which becomes `spindrift.connectors.<name>.fragments`
  (`connectors/jira`, `connectors/forgejo`).
- **Registration.** A Connector has no flake module of its own. A Consumer
  registers it by listing its data, the flake's `connectorData` output, in the
  flake-level option `spindrift.connectorData`, and core builds the row
  `spindrift.connectors.<name>` from that list alone (ADR 0073, decision 11;
  issue #7562). A name has one definer, however it is expressed. A second
  registration of a name fails evaluation with a `Connector '<name>' is
  registered twice` error naming both definers' files; importing a Connector
  twice no longer dedups. An override stronger than the default (`lib.mkForce`,
  `lib.mkOverride` below 100) of the list is refused. A registration weaker
  than the default (`lib.mkDefault`, `lib.mkOverride 1500`, any priority above
  100) is silently dropped whenever any default-priority definition exists,
  because the module system filters it out before core's merge sees it
  (issue #7623). The root `flakeModules.default`'s own github and forgejo
  registration counts as one, so write a plain list. A
  definition of `spindrift.connectors.<name>` sets none of the row's keys,
  neither by assignment nor by `lib.mkForce` of the whole row or of one field
  (any such definition fails evaluation naming the Connector, the file and the rule), so
  a Consumer cannot adjust or replace a Connector's row. A data key core does
  not know fails with the unknown-key message, which is why data cannot set a
  Box image, hooks or prompts.
  The `shadow`, `shadowEvery` and `primary` switches are retired (issue
  #6879): every Driver and backend is Connector-only, with no native
  implementation to shadow or replace, so a definition of
  `spindrift.connectors.<name>.shadow`, `.shadowEvery` or `.primary` fails
  evaluation naming the switch (see [Backend
  Connectors](#backend-connectors)). A row with neither a `driver` nor a
  `backend` is refused. Every Consumer of the root
  `spindrift.flakeModules.default` carries the github row, and a plain row
  answers every github read and write.
- **Registering as data.** A Connector declares itself as plain data (ADR
  0073, decision 11; issues #7557 and #7562), the only way to register one. Its
  `lib.connector` entry exposes `data`, a flat attribute set, built over the
  `core` it is handed:

  ```nix
  {
    lib.connector =
      { core }:
      {
        data = import ./data.nix { inherit core; };
      };
  }
  ```

  [Authoring a Connector](#authoring-a-connector) describes the keys field by
  field. Core builds the `spindrift.connectors.<name>` row itself, so the data
  declares only its own row and sets no other option. An unknown key, a wrongly
  typed field, or a backend field without `module` fails evaluation with a
  message naming the Connector and the key; the deeper checks (Route rules,
  scheme, credential ownership) stay with the row's types and validators.
  Core's own readers, such as the knob and fragment folds, read `data`
  directly. `core.lib.connectorModule`, which once turned data into a flake
  module, is gone. The fixture Connector
  ([`data.nix`](../nix/fixtures/connector/data.nix)), github
  ([`data.nix`](../connectors/github/data.nix)), forgejo
  ([`data.nix`](../connectors/forgejo/data.nix)), jira
  ([`data.nix`](../connectors/jira/data.nix)), claude, opencode and pi register
  this way, as do the tracker, forge and Driver templates (issue #7561).

- **Row-owned knobs.** A row's `knobs` attrset has the shape of a core row's
  (ADR 0068), keyed by env-schema key with an env-schema entry as value. The
  knobs fold into `spindrift.envSchema` on top of lib/env-schema.nix. Only that
  schema sees them for now: the perSystem options, Go codegen, and generated
  docs still read lib/env-schema.nix (issue #6751). A knob
  that reuses an env name or key already claimed by core or another Connector
  fails when `spindrift.envSchema` is evaluated, and the message names both
  sources.

  ```nix
  spindrift.connectors.fixture.knobs.fixtureGreeting = {
    env = "FIXTURE_GREETING";
    group = "dispatch";
    default = "hello";
    doc = "...";
    flakeOption = false;
    boxEnv = false;
  };
  ```

- **Route table.** A tracker or forge Connector's row may carry `routes`, a
  list of `{method, host, path}` submodules (default `[ ]`): the only HTTP
  traffic its `http_request` Host call may send (see Network Connectors under
  [Connector protocol](#connector-protocol)). `method` is one of `GET`, `HEAD`,
  `POST`, `PUT`, `PATCH` or `DELETE`, `host` an exact `host[:port]`, and `path`
  a subtree root, where a `*` segment matches exactly one request segment (as
  in `/jobs/*/logs`) but never leads the path (that would blanket the host).
  `{repo}` in a `path` stands for the repository's `owner/name` slug, which
  `connectortracker.Routes` fills at run time because the slug is config,
  not something the Connector's package can know. The option is a declaration
  only: the host validates the table when it loads the Connector, and no binary
  loads one from this option yet. A backend row's table is `backend.routes`
  instead ([Backend rows on a Connector](#backend-rows-on-a-connector)),
  and there a route may also carry `requestHeaders` and `responseHeaders`,
  lists of header names that widen the fixed header sets, and a `POST` route
  may carry `documents`, an attrset from a name to the exact GraphQL query
  text its body may hold, and such a route refuses any URL query string
  (see Network Connectors under [Connector protocol](#connector-protocol)):

  ```nix
  { method = "GET"; host = "{base}"; path = "/api/v1/repos/{repo}";
    requestHeaders = [ "X-Api-Version" ];   # a header the guest may send
    responseHeaders = [ "X-Total-Count" ];  # a header the guest may read
  }
  { method = "POST"; host = "api.github.com"; path = "/graphql";
    documents.viewer = "query { viewer { login } }";  # the only query it may send
  }
  ```
- **`flake.nix`.** The Connector's own flake pins core with
  `inputs.core.url = "github:jordansmall/spindrift?dir=core"` and exposes its
  data as the top-level `connectorData` output. That pin is for building the Connector
  standalone only. The batteries root plain-imports each Connector's entry
  point and passes its own `core`, so a Consumer never evaluates two cores.
  The root's list of Connector directories is
  [`nix/connector-dirs.nix`](../nix/connector-dirs.nix); `connectors/claude`
  is the first, and it builds
  `package` (the compiled wasm) from the SDK source core exports as `lib.sdkSrc`,
  not a path out of its directory. It also exposes `checks`, built from
  `core.lib.connectorChecks`: the Connector's Go fmt, wasip1 vet and unit
  tests, and the launcher's Driver or backend conformance test against its
  wasm (and, for a backend, its Route table; one named after no core backend
  row runs the tracker and forge contracts its registered capabilities select,
  against a scripted backend, and may add a `script` to its entry), as
  `connector-<name>-go-fmt`, `-go-vet`, `-go-test` and `-conformance`. Its
  conformance check also fails if a tracker or forge capability it declares has
  a method that gives no real answer. They live only in the subflake: core's root `checks` carry none (bar the
  test-only fixtures'), and the root's
  `backends-<name>-go-test` skips its Connector conformance tests. `nix run
  .#connector-dev -- <connector> flake check` runs them, CI's `connector` lane
  runs it per touched Connector or Connector core package
  `cmd/launcher/internal/{forge,driver}/<name>/` (every first-party Connector
  when a contract path changes), and the `connector-checks-parity` check fails
  on a Connector without them. They build the Connector against core's SDK,
  repointing its go.mod's `spindrift.dev/sdk` replace there. A Driver
  Connector named after no core Driver gets Driver conformance over its own
  `testdata/corpus` (one `<case>/pass.jsonl` plus goldens per case); a Driver
  row without the first-party mark is still refused at Box run time (ADR 0073).
- **Iterating.** Build or check a Connector against the local core with
  `nix run .#connector-dev -- <connector> <nix-args...>`. `<connector>` is a
  path if it contains `/` or is `.` or `..`; any other word is a bare name
  under `connectors/`, never a directory of the same name in your working
  directory. The wrapper runs `nix` from inside the Connector and overrides
  its `core` input with your checkout, so the Connector never silently tests
  against the published core it pins; a `core` override of your own is
  superseded by the wrapper's. It never writes the Connector's `flake.lock`.
  For example, on the fixture:

  ```sh
  nix run .#connector-dev -- nix/fixtures/connector flake check -L >"$TMPDIR/connector.log" 2>&1; echo "exit=$?"
  grep -nE 'error|FAIL' "$TMPDIR/connector.log" || tail -n 40 "$TMPDIR/connector.log"
  ```

  The override is a `git+file` flake, so it sees tracked files only: `git add`
  a new core file before the first run that needs it.
- **Release and ownership.** Each Connector is its own release-please package
  with its own CODEOWNERS entry, enforced by the `connector-ownership` check.
  The "Adding a Connector" checklist in
  [CONTRIBUTING.md](../CONTRIBUTING.md#adding-a-connector) lists the pieces.

#### Driver rows on a Connector

A Connector row may carry `driver`, a Driver row in the `lib/drivers/*.nix`
shape (its `name` is the Driver's name and must equal the Connector's name;
`mkHarness` throws otherwise), and a Harness selects it as its
Driver like any core one (`agents.drivers.<name>` keeps working). The flake
module hands every such row to `mkHarness` as `driverRows`, keyed by
Connector name. A Driver outside the core registry also sets `module`, a
function of `pkgs` returning its Driver Connector's wasm file
(`module = pkgs: "${drv}/driver.wasm";`).

`mkHarness` renders the rows outside the core registry (the Descriptor facts
plus the module path) into the Launcher input document's `drivers` section and
into a rows file the Box entrypoint passes as `--driver-rows-file`
(`DRIVER_ROWS_FILE` in the driver preamble); the handoff carries it on to the
orchestrator and driver-exec. In the binaries, the `driverrows` package
overlays those rows on the generated Driver Descriptors, and a row's Driver
loads lazily through the Connector host.

`claude`, `opencode` and `pi` have no native Strategy (issues #6799, #6877,
#6878), so each one's Connector is its Driver for every Consumer. `mkHarness`
always renders those three rows, the Consumer's own `driverRows.<name>` if it
sets one and otherwise the batteries flake's, into both the input document and
the Box rows file, whichever Driver the Harness selects, and `DRIVER_ROWS_FILE`
is always in the driver preamble. A host that cannot evaluate a row's module
fails evaluation naming the row. A Connector that fails to load fails the run
with `DRIVER "<name>": ...`, with no fallback, and a binary given no row for it
fails with `DRIVER "<name>": no Driver row supplies its Connector module`.
Quickstart has no input document, so it checks `DRIVER` against the generated
Descriptors alone (`descriptor_gen.go`).

`mkHarness` fails evaluation on a row that:

- is outside the core registry and has no `module`;
- shares a core Driver's name but whose Descriptor facts differ from core's,
  since the Go registry would then disagree with Nix;
- names a credential env (in `credentials`, `envFiles` or `envMerges`) outside the set
  generated from the core rows, because the Box's scrub list and the
  runner's off-argv set render from core rows only.

A Driver row never sets `firstParty`; a row that does fails evaluation naming
`driverRows.<name>`. `mkHarness` derives the mark: the wire row carries
`"firstParty": true` only when its `module` evaluates to the same wasm store
path the batteries flake itself builds for a Connector of that name (the list
in `nix/connector-dirs.nix`). Overriding `module` on the public `claude` row, or
renaming it, yields no mark. The mark rests on that store path, so on the Nix
store and its substituters.

The mark has one purpose. A Driver Connector decodes in-process inside the Box,
which holds the agent's model credential and the repo; it has held no forge
token since #6757. The Box entry (`connectorruntime.InProcess`, which
driver-exec, the orchestrator and the box build from the Box's row file) still
accepts an unmarked module row, but loading that Driver fails with
`driverrows.ErrNotFirstParty`, and there is no in-process fallback. The Box's
other Drivers run normally, and an unmarked row is skipped with that
reason and never fails the run. So a Consumer's outside Driver row reaches the
Launcher and is refused only when the Box loads it; third-party Driver Connectors wait for a design that decodes somewhere
empty. The mark does not touch the Launcher: host-side `Hosted` is ungated,
Backend Connectors (`github`, `jira`) carry none, and the mandatory Connector
sandbox (#6763, not yet landed) will take every Launcher-hosted Connector with
no first-party exception (ADR 0073 amendment, issue #7019).

The `hooks` column (`lib/bash-hooks.nix`) is core-only, so an outside Driver
gets no per-Driver guard hook rows yet. Runners stay outside the Connector
seam (ADR 0073 point 8).

`nix/checks/connectors.nix` pins the registry: the fixture's row registers,
its knob reaches `spindrift.envSchema`, a Consumer without a Connector
leaves the registry empty and the schema at `lib/env-schema.nix`, the
fixture takes the core it is handed, a row name
registered twice fails, and a knob that reuses a core env fails naming the
Connector. `nix/checks/connector-driver-rows.nix` pins the Driver rows: each
refusal above fails evaluation. `nix/checks/connector-driver-rows-linux.nix` pins
that the fixture's row reaches the input document and the Box rows file.

`nix/checks/connector-escape-guard.nix` keeps a Connector self-contained. It
fails when any `*.nix` under `connectors/<name>/` or the fixture Connector
holds a relative path that resolves outside that Connector's directory,
naming the file and the reference. A first-party Connector therefore reaches
core only through the `core` argument, as a third-party one must. The guard
scans every directory under `connectors/` with no per-Connector edit. It is
text-based, so a `../` in a comment or string counts too. It does not see
absolute paths (an absolute flake `path:/…` input included), `<nixpkgs>`
lookups, a path after `/` or `}` (an interpolation tail or URL), paths built
with `+`, or symlinks that point outside the Connector.

#### Backend rows on a Connector

A Connector row may carry `backend`, a network backend's row (ADR 0073). The
fixture Connector's, as the row core builds from its
[`nix/fixtures/connector/data.nix`](../nix/fixtures/connector/data.nix):

```nix
spindrift.connectors.fixture.backend = {
  module = pkgs: "${drv}/network.wasm";
  routes = [ { method = "GET"; host = "api.fixture.test"; path = "/repos"; } ];
};
```

`module` is a function of `pkgs` returning the Connector's wasm file and
`routes` its Route table (see Network Connectors under [Connector
protocol](#connector-protocol)). The row's secret (bearer token) is its
credential, and who names it depends on whose row it is. A first-party row
(github, forgejo, jira) names its own backend's credential with `credential`,
the env-schema key of a knob that is secret and `boxEnv = false`. A
third-party Connector's credential variable is `<NAME>_TOKEN` from the row
name, upper-cased with `-` mapped to `_` (the fixture's `FIXTURE_TOKEN`); its
row names no `credential`, and one it names is refused (issue #7560). An own
knob that is secret and host-only, with that env, shows as the row's
`credentialKnob`; a core knob is never a Connector's credential, so it never
gets core's forge token (ADR 0073). The flake module hands every such row to
`mkHarness` as `backendRows`, keyed by Connector name.

`mkHarness` derives the first-party mark: a row is first-party only when its
`module` is the batteries flake's own build of that name, and no row can claim
it (a row that sets `firstParty` is refused). The mark is rendered nowhere.

Three optional fields serve a tracker on the Consumer's own site, such as Jira.
`scheme` is `"bearer"` (default) or `"basic"`; `basic` pairs the credential (the
API token) with `identity`, the key of another of the Connector's own host-only
knobs holding the username, or, for a Connector whose own core backend
declares one, that backend's identity knob (jira's core `JIRA_EMAIL`), which
need not be secret, and bearer refuses an `identity`. `base` names any env-schema knob,
core or the Connector's own, holding the site's https base URL; a Route whose
`host` is exactly `{base}` resolves at launcher load to that URL's host, with
the URL's path prefix prepended to the route path (a route path of `/` maps to
the bare prefix, such as `/jira`; a base URL carrying an escaped path, `%2F`,
is refused at load). An accepted baseline route resolves the same way, from the
same base URL as the live routes, so repointing the base knob at a different
host moves both tables together and doctor shows no diff; only its `; host
from <ENV>` suffix hints at the change. A `{base}` route without `base` fails
evaluation. They render into the row as `credentialScheme`, `identityEnv` and
`baseEnv`, only when set (a bearer row with no `base` renders as before). A
`base` knob left unset, or set to anything but a bare https URL with a
canonical path, leaves the row unapplied; every backend is Connector-only, so the run fails
naming the https requirement, and github's reads fail with `ErrNoRoute` (issue
#6811).

A Code Forge row (github, forgejo, or a forge Connector) also declares
`gitRemote`, where core derives the clone URL from: a literal https origin with
no path (github's `https://github.com`) or the env-schema key of a knob holding
the forge's https web base URL (forgejo's `forgejoBaseURL`). It renders as
`gitRemote` or `gitRemoteEnv`; evaluation fails naming the Connector on a forge
row with none, or one in neither form. A tracker-only row may omit it. The
github row's `gitRemote` must sit on the `GH_HOST` host (`github.com` by
default), else its PR reads, PR writes, and the Ledger fail closed.

Evaluation fails, naming the Connector and the route, on a Route table the host
would refuse at load: a method outside `GET`, `HEAD`, `POST`, `PUT`, `PATCH`
and `DELETE`, a bad `host[:port]`, or a path that is not canonical, is the
blanket `/`, or holds `?` or `#` (the registry-route rules). It also fails on a
declared header the host never admits (a request `Host`, `Cookie`,
`Authorization`, `Forwarded`, `Via`, `X-Real-IP`, `X-Forwarded-*` or `Proxy-*`;
a response `Set-Cookie` or `Set-Cookie2`), on a header name that is not a valid
token, and on a name declared twice on one route, naming the header. It also
fails on a
row named `git` or
`local`, which stay built in, on a third-party row that names a `credential`,
on a derived credential variable (`<NAME>_TOKEN`) that is a core knob's env
(such as `GH_TOKEN`) or another backend row's variable, naming the row, on an
own knob with the derived env that is not secret and host-only, and on a row
missing its `module` or `routes`, on a `basic` scheme without an `identity` (or
an `identity` on bearer), and on an `identity` that is not one of the
Connector's own host-only knobs or a `base` that is no env-schema knob.
One exception to the own-knobs rule: a first-party row names its own backend's
`credential`, a core token knob such as github's `GH_TOKEN` (issues #7498 and
#7560); that knob is checked as an own one is.

`mkHarness` renders each row into the Launcher input document's `backends`
section as `{name, module, routes, acceptedRoutes, acceptedGrant, credentialEnv,
credentialKnob, credentialScheme, identityEnv, baseEnv, gitRemote,
gitRemoteEnv, axes}` (`acceptedGrant`, the five fields after `credentialKnob`
and `axes` optional; only a third-party row carries `axes`); `credentialKnob`
is the Consumer knob that names `credentialEnv`, and doctor shows it. The launcher and the daemon
decode the rows once (the `backendrows` package: `Decode` validates the rows
whole and exits `config-invalid` on a bad one) and hand the resulting `Set` to
the runtime. `Set.Lookup` finds a row and
`Load` binds its module to its Route table through the Connector host. The
routed backends ([Backend Connectors](#backend-connectors)) call them. The host
reads the credential from its own environment at each request and attaches it
on a route match; the module never sees it. The Box's binaries read no backend
rows, since the Box never brokers a forge credential.

A backend without a row is built from the generated registry as before, except
jira, which has no native backend and needs its Connector row, and a
binary with no document, Quickstart included, has no rows. With no backend row
the document is byte-identical to before. Only jira is selected through its
row: `ISSUE_TRACKER=jira` builds the tracker from the Connector, and no other
backend is selected by its Connector alone yet (issue #6807).

`nix/checks/connector-backend-rows.nix` pins the rows: the fixture's reaches the
input document with `FIXTURE_TOKEN` derived from its name, a bad credential (a
credential named by a third-party row, a derived variable that is a core knob's
env or another row's, or an own knob with the derived env that is not secret or
not host-only), a blanket route or a row missing a field fails evaluation, and
the launcher test applies that Nix-rendered document and sends a declared
request through the host. A github, forgejo or jira row built from the
batteries module and naming its own token evaluates, while a `firstParty` mark
on any row, another backend's token or a non-token core knob on a github row
fails. The refusal text of a core knob is pinned on the pure
`backendKnobError`.

##### Reviewing a widened grant

A Connector's Route table and credential wiring are a permissions manifest (ADR
0073), so `spindrift doctor` diffs each network Connector's grant against an
accepted baseline and prints two Advisory rows per Connector. The rows appear
only for a Connector the run reads through: the one the configured `CODE_FORGE`
reads its forge through, or the configured `ISSUE_TRACKER` reads its tracker
through (issue #7383). `connector-routes[fixture]` lists the table:

```
connector-routes[fixture] (credential knob fixtureToken (env FIXTURE_TOKEN); routes: GET api.fixture.test /repos)
```

`connector-routes-widened[fixture]` prints `(within the accepted baseline)`, or
fails with `grant beyond the accepted baseline:` followed by a `routes:` heading
with one `+ METHOD host path` line per added route (only when routes were
added), then one `<part>: <declared> (accepted: <accepted>)` line per differing
part the row declares that the baseline lacks or holds differently: the
credential variable, the authorization scheme, the base and the Git remote. A
third-party row's `axes` are a grant part too: each declared axis the baseline
lacks shows as `axis: <axis> (accepted: none)`. A part the row declares absent
is skipped, so a narrowing is silent, as it is for routes. Its remedy reads `review the widened grant, then run "spindrift
connectors accept" in the Consumer flake's root and commit the
spindrift-connector-routes.json diff (ADR 0073)`. For a first-party Connector
it is a report only: it never makes `validateConfig` exit 2. A third-party
backend Connector is refused at evaluation instead, below.

The baseline is `spindrift-connector-routes.json` at the Consumer flake's root.
It is read from the flake's own source, never from an option, so a Connector's
module cannot accept its own grant, and it must be git-tracked, since flakes
only see tracked files. It is an object keyed by Connector name. Each value is
an object recording the whole grant:

```json
{
  "fixture": {
    "credentialEnv": "FIXTURE_TOKEN",
    "credentialScheme": "bearer",
    "baseEnv": "FIXTURE_BASE_URL",
    "gitRemote": "https://fixture.test",
    "axes": ["tracker"],
    "routes": [
      { "method": "GET", "host": "api.fixture.test", "path": "/repos" }
    ]
  }
}
```

| Key | Accepts |
|---|---|
| `credentialEnv` | the environment variable the host reads the credential from |
| `credentialScheme` | the authorization scheme, `bearer` or `basic`; always written |
| `baseEnv` | the variable the `{base}` route host resolves from; omit for a fixed-host row |
| `gitRemote` | the fixed Git remote URL; omit when the row has none |
| `gitRemoteEnv` | the variable the Git remote URL is read from; omit when the row has none |
| `axes` | a third-party row's axes, a list drawn from `tracker` and `forge`; omit for a first-party row |
| `routes` | the Route table, one `{method, host, path}` per route, `followRedirect`, `documents`, `requestHeaders` and `responseHeaders` where set |

Every key is a string except `axes`, a list of strings, and `routes`. A part
the entry omits is accepted as absent, so a row that declares it shows the part
as widened; an axis the entry's `axes` lacks is an added axis. The older shape,
a bare list of routes, still loads and is read as Routes only: doctor compares
the routes and none of the other parts until the entry is regenerated. An
unknown key, a non-string value, an `axes` that is not a list of `tracker` and/or
`forge`, a `credentialScheme` other than `bearer` or `basic`, or both
`gitRemote` and `gitRemoteEnv` fails evaluation.

For a first-party Connector, a missing file or key accepts nothing, so every
route shows as added. That is how a first-party Connector newly arriving, or an
existing one whose table grew in a `flake.lock` bump, reaches the operator. With
no entry, doctor lists its added routes but names no other part until the first
`connectors accept`. A live route is covered when an accepted one has the same
method and host (compared literally) and its path is equal or an ancestor of
the live path, and it sets `followRedirect` whenever
the live one does, and it names every `requestHeaders` and `responseHeaders`
entry the live one does (names compared case-insensitively), and, if it declares
`documents`, each of the live one's under the same name with the same text. A new
host, method or path, a new `followRedirect`, a newly declared request or
response header, or a broader path (accepted `/repos/x`, live `/repos`), is a
widening; so is a new document, a document whose text changed, and a live route
that drops the `documents` its accepted one declared, since a route with none
admits any body. An accepted route that declares none already admits any body,
so a live one that declares some is narrower and shows nothing. Doctor shows a
route's declarations as `(sends <names>)`, `(reads <names>)` and
`(documents <name@hash>)`, the hash being the first eight hex digits of the
text's SHA-256, so an edited document shows under its unchanged name. A
narrower or unchanged table shows nothing, and stale baseline entries are
harmless. A non-empty `routes` must pass the Route-table rules above, so `/`
or a non-canonical path fails evaluation; an empty list is fine.

A third-party backend Connector, one whose wasm is not the batteries build,
gets no such advisory: one that declares more than its entry, or has no entry,
fails evaluation of the `spindrift` package (`apps.default`) and of
`apps.daemon`, so nothing from it runs before the Operator accepts it. The
error names the Connector and lists each added Route (`added Route GET host
/path`, with `(followRedirect)` where set) and each added or changed credential
variable, authorization scheme, base, Git remote or axis (`added <part> <value>`, or
`changed <part> <value> (accepted: <value>)`).
The compare is stricter than doctor's: an entry in the legacy Routes-only
shape records no grant, so every grant part the row declares counts as added.
A first-party Connector is never refused; doctor reports its widening as above.

To accept a widening, review the doctor lines, then run `spindrift connectors
accept [<baseline-file>]` in the Consumer flake's root and commit the diff. The
verb writes every backend row of the Launcher input document into the file
(default `./spindrift-connector-routes.json`) from the Route table and credential
wiring the rows declare now, and a third-party row's `axes`, with the scheme
always written. It replaces the whole file, so a hand-added entry or a stale one is dropped, and it prints
`wrote <file>; review its diff, then commit it`. Doctor then reports `within
the accepted baseline`, and a refused third-party Connector evaluates again.
The CLI itself will not evaluate while a Connector is refused, so the same
verb runs through an ungated flake app, `nix run .#connectors-accept --
[<baseline-file>]`, over the same input document; the refusal's last line names
it. The file is on the default merge guard paths ([Merge guard](#merge-guard)),
so an Agent cannot land an acceptance: a human merges it. A direct `mkHarness`
caller passes `acceptedRoutes` and `acceptedGrant` on its `backendRows` entry.
A row without `acceptedRoutes` has no entry, which a third-party row is refused
for; `acceptedRoutes = [ ]` is an entry accepting no routes.

#### The github Connector

`connectors/github` is the github backend's tracker and forge read paths as a
network Connector: it serves `tracker.listIssues`, `tracker.issue`,
`tracker.nativeDeps`, `tracker.blocks`, `tracker.searchIssues` and
`tracker.labeled` over GitHub REST, `tracker.comments` over GraphQL, and
`forge.prsForBranch`, `forge.pr`, `forge.checks` and `forge.ciRun` over REST plus
one GraphQL rollup query, through `http_request`;
the host attaches the credential. It also serves the forge branch and PR
primitives (open, merge, compare, comment, branch lookup and delete, branch
protection), declared as protocol 0.4.x, through nine further write-half
routes, each pinned to `{repo}`: `POST` and `PUT /pulls`, `POST /issues`,
`GET /compare`, `/git/matching-refs/heads`, `/branches` and `/rules/branches`,
`DELETE /git/refs/heads`, and `POST /actions/runs/*/rerun-failed-jobs`, which
serves `forge.rerunFailedCI` and is the Connector's only Actions write. The
tracker write primitives (add and remove a
label, post a comment, file an issue, close an issue, list and create the
repository's labels) ride `POST /issues` (label add, comment, issue filing) and
`POST /graphql` (label removal, as `gh issue edit --remove-label` does: REST
removes by `DELETE /issues/{n}/labels/{name}`, whose escaped `/` in a name such
as `agent/ready` the host refuses; and the issue close, a `closeIssue`
mutation with `stateReason: COMPLETED`, since no REST close route is declared),
plus two more routes: `GET` and `POST /labels`.
Its read Route table is four routes on `api.github.com`: `GET
/repos/{repo}/issues` (the list, issue, `dependencies/blocked_by` and
`blocking` reads), `GET /repos/{repo}/pulls` (branch lookup, one PR), `POST
/graphql` (the check rollup, the CI run link and the issue comments) and `GET
/repos/{repo}/actions/jobs/*/logs` (a failing job's log, `forge.jobLog`, for the fix
pass's `CI FAILURE` detail; issue #6893). The last sets `followRedirect`,
because GitHub answers a log read with a 302 to a pre-signed blob URL on a host
that varies; the host follows that one hop with no credential, and doctor shows
the opt-in as `(follows redirect)` on the route. Two more read routes are not
pinned to `{repo}`. `GET /installation/repositories` serves an App installation
token's push permission to the Connector write gate, and it lets any
load of the Connector list every repository the installation reaches, with its
permissions.
`GET /search/issues` serves the issue search; a Route restricts no query string,
so its path cannot name `{repo}`, which is acceptable because the route is
read-only and the Connector always adds a `repo:` qualifier, quoting the
caller's text so it cannot add one. The Route model (ADR 0047: subtree roots,
with a `*` segment for exactly one) makes the table the narrowest, not an exact
one: `/issues` also admits `GET /issues/comments/*` and `/issues/events`, none
of which a read uses; a Route restricts no body to a repository, so no Route
can pin `POST /graphql` to it. It does
declare documents, so the host refuses any query text but the eleven the
Connector sends: the rollup, the issue-comments query, the repository-identity
and token-grant queries, the ready-for-review, convert-to-draft and auto-merge
mutations, the issue-id and label-id queries, the label removal mutation and
the issue-close mutation (issues #6808, #6881, #6882, #6887, #7566). Label
removal runs one fixed lookup per name, with the name only in variables. The
variables are not restricted, so a declared mutation can still be aimed at any
object the token reaches. The write roots over-admit too: `POST /pulls` also admits review and
review-comment creation, and `PUT /pulls` update-branch. It skips pull
requests in the REST issues list.

It advertises `tracker.comments`, read over GraphQL because REST reports no
minimized state: a Connector that advertises the capability attests that it
reports each comment's `minimized` faithfully, so the launcher still drops a
maintainer-minimized comment. The Connector is github's default backend: the
row is registered unconditionally, so every Consumer of the root
`spindrift.flakeModules.default` has it, and every covered read and write
(see [Backend Connectors](#backend-connectors)) goes through it with no
`gh` fallback. The native github adapter is deleted (issues #6811 for reads
and #6888 for writes): a read or write that finds no routed row fails with
`ErrNoRoute` naming the cause, and never falls back to `gh`. There are three
such causes. A Consumer flake with no github row (one importing core's module
directly) has none. Under a `GH_HOST` other than `github.com` the row is
dropped, since its Routes pin `api.github.com`, so GitHub Enterprise is not
served until the Connector's Routes cover it, and no connector token is read.
The row's `gitRemote` must also sit on the `GH_HOST` host (`github.com` by
default): a remote on another host fails every github PR read, PR write, and the
Ledger with `ErrNoRoute` naming both hosts, before any credential is sent.
Core runs no `gh` at all: the Box's
open-PR question is answered by the Launcher (issue #6902). The ADR 0073 migration window is closed and its all-or-none rule is in
force: the Bundle registers no native network backend, and a Go test fails if
it registers one; the pin that held forgejo's native tracker is empty (#6868
deleted the forge, #7122 the tracker). The Connector is held to
the tracker read contract (`forgetest.RunTrackerReadContract`, with a
`StateSeeder` standing in for the writes a read-only tracker lacks) and the PR
forge read contract (`forgetest.RunPRForgeReadContract`), which the Connector's
subflake check `connector-<backend>-conformance` runs against it, through
`SPINDRIFT_BACKEND_CONNECTOR_WASM` and `SPINDRIFT_BACKEND_CONNECTOR_ROUTES`.
Its tracker write primitives are held to the tracker contract
(`forgetest.RunTrackerContract`), the host-posted-comment contract
(`forgetest.RunHostPostedCommentContract`) and the issue-filer contract
(`forgetest.RunIssueFilerContract`), which
`cmd/launcher/internal/forge/github/connector_trackerwrites_test.go` runs
against the compiled Connector behind the host.

The host's checks follow the same rule (issue #6884). With a `github` backend
row that is routed (under `github.com`), the
repository probe (`forge.probe`), branch protection (`forge.branchProtection`),
the `MERGE_MODE=auto` preflight (`forge.autoMerge`), the issue list by dispatch
state (the core tracker list, which doctor's recoverable-issue row and dispatch
both read), the label list (`tracker.labels`), the daemon's demand count
(`tracker.count`), recover's prior-claim read (`tracker.removedLabels`) and
the write gate's token introspection (`forge.tokenGrant`) go through the
Connector and never run `gh`. They share one loaded Connector per repository
for the life of the process; token introspection loads its own, with the
candidate token as its credential. A Connector that does not declare one
of those capabilities makes that read unsupported, which doctor reports as
`unsupported` rather than falling back to `gh`. The label list and a classic
token's grant ride `POST /graphql`; an App installation token's grant reads `GET
/installation/repositories`, the one Route these checks add. Quickstart, which
runs before any Consumer flake, bakes the github Connector into its package
and applies it as a row whose credential is `GH_TOKEN`; a `go run` of
quickstart bakes in nothing, so its probe and token audit fail with
`ErrNoRoute`, as they do under a `GH_HOST` other than `github.com`, since
the baked Routes target `api.github.com`. Quickstart installs no Connector
sandbox, so its token scope audit and finish-line checks say they are deferred
to `spindrift doctor` instead of loading the Connector.

#### The jira Connector

`connectors/jira` is the jira backend's tracker path as a network
Connector on protocol 0.4: it serves `tracker.listIssues`, `tracker.issue`,
`tracker.comments`, `tracker.nativeDeps`, `tracker.blocks`, and doctor's and
the daemon's reads (`tracker.probe`, `tracker.statuses`, `tracker.createMeta`
and `tracker.count`, re-asked every five minutes) over Jira REST
through `http_request`, with project-key ids (`tracker.ids.projectKey`) and the
`dialect` (`cloud` or `server`) taken from the target. It advertises
`tracker.comments` because Jira has no minimized comments, so `minimized` is
faithfully always false. It returns the dedup and research markers from entity
properties rather than splicing them into text. A `tracker.listIssues` row
carries no description, so its `body` is empty and core appends only the dedup
marker: a Dispatchable read lists up to `forge.DispatchablePoolLimit` issues in
one call, under the host's per-call output cap, and core never reads a listed
Jira body. `tracker.issue` and `tracker.labeled` carry the description, which
the agent's prompt and the dedup scan read. Its count is Cloud's
approximate count or, on Server, the total of a zero-row search, over the same
query as `tracker.listIssues`. It also performs the writes core asks for:
`tracker.transition` (a workflow transition, with the mapped resolution when
the transition's screen has a resolution field), `tracker.editLabels`,
`tracker.listLabels`, `tracker.comment` (wiki markup, the research marker as the
`spindrift-research` comment property) and `tracker.fileIssue` (an issue of the
requested type, its dedup marker as the `spindrift.dedup` issue property,
answering the issue's browse URL); `tracker.createLabel` is a no-op, as Jira has
no label registry. Its Route table is `GET` routes on the `{base}` host,
`/rest/api/2/search`, `/rest/api/2/issue`, `/rest/api/2/label`,
`/rest/api/2/myself` and `/rest/api/2/project/{repo}/statuses`, `PUT` and `POST`
on `/rest/api/2/issue` (the label edit; a transition, a comment and an issue
create), and
`POST /rest/api/3/search/approximate-count`. The writes and the label read widen
the table beyond a Consumer's accepted baseline, so doctor's
`connector-routes-widened[jira]` row lists them as `+` lines until the
Consumer runs `spindrift connectors accept` and commits
`spindrift-connector-routes.json`. Its row authorizes
with Basic credentials from core's host-only `JIRA_TOKEN` and `JIRA_EMAIL`,
with `JIRA_BASE_URL` as the base. The row takes no `shadow` or `primary`:
the Connector answers every jira call ([Running jira through its
Connector](#running-jira-through-its-connector)).

The Connector also ships jira's tracker-axis fragment folder,
`connectors/jira/fragments/jira/`, through
`spindrift.connectors.jira.fragments`.

#### The forgejo Connector

`connectors/forgejo` is the forgejo backend's forge and tracker paths as a
network Connector on protocol 0.4. Its forge half serves `forge.prsForBranch`,
`forge.pr`, `forge.checks` and `forge.jobLog` over Forgejo's REST API through
`http_request`, plus the branch and PR primitives (branch lookup and delete,
open, merge, compare, files, draft flip, comment, auto-merge, branch
protection, and the repository probe). It advertises `forge.prs`,
`forge.draftPRs`, `forge.autoMerge`, `forge.branchProtection` and
`forge.probe`, and none of `forge.ciRun`, `forge.ciRerun` or
`forge.tokenGrant`. A failing
job's log comes from the Actions API Forgejo 16 added, since web routes ignore
API tokens: the status link's run number resolves to a run, its job index to a
job, and then the job's log is read; an older instance answers 404 and the
failure detail carries no log. Forgejo has no draft flag, so a draft is a `WIP:`
title; a merge uses the rebase style and deletes the branch; auto-merge asks
`merge_when_checks_succeed` when the repository allows rebase merges. A
transient merge failure is retried by core, not the Connector.

Its tracker half serves `tracker.listIssues`, `tracker.issue`,
`tracker.comments`, `tracker.nativeDeps` and `tracker.blocks`, and the probe,
count, labeled-scan and text-search reads, and performs the writes core asks
for, advertising `tracker.transition`, `tracker.editLabels`,
`tracker.comment`, `tracker.fileIssue`, `tracker.closeIssue`, `tracker.labels`
(`tracker.listLabels` and `tracker.createLabel` ride on it), `tracker.probe`,
`tracker.count`, `tracker.labeled` and `tracker.searchIssues`. It
advertises `tracker.comments` because Forgejo has no minimized comments, so
`minimized` is faithfully always false. Forgejo has no issue statuses, so
`tracker.transition` always answers unmapped and core swaps labels itself;
`tracker.editLabels` reads the issue and puts its whole label set by name.
`tracker.fileIssue` resolves label names to ids against the repository's labels
and the owner's org labels, and applies them by name when the org lookup is
refused.

Its Route table is the `{base}` host with
`GET /api/v1/repos/{repo}/actions/jobs/*/logs` (a failing
job's log, with `followRedirect` set: Forgejo serves the log directly, and the
opt-in is what hands a log over the response cap back as its tail rather than
failing the read), `GET /api/v1/repos/{repo}` (the subtree root, which admits
every other read under the repository), `POST` and `PATCH` on `.../pulls`,
`POST`, `PUT` and `PATCH` on `.../issues`, `POST .../labels` and
`DELETE .../branches`, plus an unpinned read-only `GET /api/v1/orgs` for org
labels, since core substitutes only `{repo}`; the write roots admit more than
the Connector sends, as `connectors/forgejo/routes.nix` explains. Its row
authorizes with the host-only `FORGEJO_TOKEN` (the core `forgejoToken` knob),
with `FORGEJO_BASE_URL` as the base.
`connector-forgejo-conformance` holds the forge half to the CodeForge, PRForge
and host-mediation contracts, and the tracker half to the tracker,
host-posted-comment and issue-filer contracts, in
`cmd/launcher/internal/forge/forgejo`. The row
is registered, and the grant is baselined in
`spindrift-connector-routes.json` (by `spindrift connectors accept`) so
doctor's `connector-routes-widened[forgejo]`
row reports it as accepted.

`FORGEJO_BASE_URL` must be an https URL: the row's routes are https only, and a
plain row whose base is unset or not https is dropped, so the forge build
fails with `ErrNoConnectorRow` carrying the base error. The deleted native
forge accepted `http`.

It must also be the origin of the Forgejo server's `ROOT_URL`, the host Forgejo
builds `html_url` from, not an internal alias or another hostname: a filed
issue's URL or a PR URL on a different host is refused. The default https port
is implied for filed-issue and PR URLs, so `https://h` and `https://h:443` match;
any other port must match exactly.

The Connector also ships the forgejo fragment folder,
`connectors/forgejo/fragments/forgejo/` (`filer-dedup.md` and `fix-ci-read.md`),
through `spindrift.connectors.forgejo.fragments`. The Box reads each at
`prompts/fragments/forgejo/<name>.md`, as before. A `forgejo/<name>.md` in a
`SPINDRIFT_PROMPT_DIR` still takes effect, but an override directory gets no
fallback to the baked files, so it must carry each Connector-owned file it
needs, copied from `connectors/<connector>/fragments/<connector>/` in the
spindrift repository. A copy of `templates/default/prompts` lacks them, and
under the fragment-folder rules in [Subagent roster](#subagent-roster) a
missing forgejo file renders its step empty with no warning (see
[`MIGRATING.md`](../MIGRATING.md)).

The forgejo Code Forge and tracker are always the Connector's, in every launcher process
that builds them (dispatch, research, the daemon, reconcile, recover and doctor;
quickstart defers to `spindrift doctor`), with core's own git doing every git
operation. There is no native forgejo forge: a Consumer whose forgejo row is
absent fails to build either with `ErrNoConnectorRow`, and
every Consumer of the root `spindrift.flakeModules.default` carries the row.
The forgejo issue tracker is the Connector's too, since the native tracker was
deleted (issue #7122). The row takes no `shadow` or `primary`: a forgejo row
that sets one fails evaluation (see [Backend
Connectors](#backend-connectors)). A forgejo Consumer config that never set
them evaluates unchanged.

- `FORGEJO_TOKEN` is the one credential of a forgejo run. It authorizes the
  Connector's requests (tracker and forge) and core git (push, bundle relay,
  mirror seed, Ledger), is resolved by the launcher and the daemon like any
  secret knob (the value, `_CMD`, or `SECRET_CMD`), and never reaches the Box.
  It is read at each use from the row's credential source in the Connector
  runtime, so a `_CMD` the daemon re-runs every 30 minutes reaches the next
  request and push; the launcher runs a `_CMD` once at launch. With no token
  set, core's git fails naming `FORGEJO_TOKEN` rather than cloning anonymously.
  `SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` was
  removed (issue #7500).
- `MERGE_METHOD` must be `rebase` or unset: the Connector merges by rebase only,
  and the launcher refuses to build the forge for `squash` or `merge` rather
  than ignore the knob.
- There is no fallback. A Connector that fails to
  load, or a request its Route table refuses, fails the operation with the
  Connector's own error, and the native adapter never answers instead. The
  Connector writes the same per-process record pair as github and jira
  (`connector-forgejo-<stamp>-<pid>`, see [Backend
  Connectors](#backend-connectors)): its audit lines and its failed calls.
- Every tracker operation goes through the Connector: reads,
  the claim and every transition, label edits and creation, comments (the
  agent-facing and the host-posted ones), filed findings, and native
  dependencies. The tracker requires the Connector to advertise the writes
  `tracker.transition`, `tracker.editLabels`, `tracker.labels`,
  `tracker.comment`, `tracker.fileIssue` and `tracker.closeIssue`, and the reads
  `tracker.comments`, `tracker.nativeDeps`, `tracker.blocks`, `tracker.probe`,
  `tracker.count`, `tracker.labeled` and `tracker.searchIssues`; one missing
  fails the build with `forgejo Connector lacks required capabilities: ...`.
  The Connector
  credential therefore covers issue writes as well as pull requests.

The [forgejo integration harness](#forgejo-integration-harness) runs its
lifecycle through the Connector when `SPINDRIFT_BACKEND_CONNECTOR_WASM` and
`SPINDRIFT_BACKEND_CONNECTOR_ROUTES` name a built Connector, fronting the
harness Forgejo with a TLS proxy because the Connector refuses a non-https
base.

#### Backend Connectors

A backend row's Connector answers in place of a native backend (issues #6998,
#7127, #7128), in every launcher process that builds the adapter (dispatch,
research, the daemon, recover and doctor). No backend keeps a native adapter, so
the row needs no switch: every Consumer of the root
`spindrift.flakeModules.default` carries the github row (issue #7139), and it
routes through its Connector with no setting. There is no native github adapter
to fall back to (issues #6811 and #6888): a flake with no github row at all and
a run under a `GH_HOST` other than `github.com` (the Connector's Routes pin
`api.github.com`, so the row is dropped and no connector token is fetched or
sent) each fail every read and write with `ErrNoRoute` naming the cause. The
github row routes every read and, since the first two write
switches (issues #6883 and #6885), these writes, with no `gh` fallback: the
claim, un-claim and reclaim and the settle transitions (`TransitionState`),
research verdicts (`CompleteVerdict`), the butler's label adds (`AddLabels`,
over `tracker.editLabels`), label creation (`CreateLabel`), every host-posted
issue comment (`Comment`), and host-posted issue filing (`PostIssue`, over
`tracker.fileIssue`: the filer's, research's, the butler's and relayed review
findings). Since switch 3 (#6886) it also routes PR writes (`MarkReady`,
`MarkDraft`, `CommentPR`, and host-side `CreateDraftPR`, which adopts the
branch's open PR when a create fails) and branch delete (`DeleteBranch`,
the butler patch path's) over the Connector, and runs push (`PushBranch`),
the read-only bundle relay (`RelayBundle`, `CommitSubjects`), `Rebase`,
the read-only Box's mirror seed and the butler Ledger push in core's git
against the Connector's clone URL with the row's credential, never `gh auth
git-credential`. The Connector's rebase syncs onto `BASE_BRANCH`, because the
Connector's PR read carries no base. Since switch 4 (#6887) it also routes
`Merge`, which then deletes the PR's head branch through the Connector as `gh
pr merge --delete-branch` did, `EnqueueAutoMerge` under `MERGE_MODE=auto`, and
the close of a merged issue (`CloseMergedIssue`, over `tracker.closeIssue`),
so every `MERGE_MODE` settles through the Connector. The Connector merges
by rebase only: a github row refuses any other `MERGE_METHOD`
with `ErrRoutedMergeMethod` when it builds the Code Forge, as the forgejo
row does with `ErrMergeMethod`. A transient merge failure is retried by core's
merge loop, and a head-branch delete that fails after the merge landed is
recorded and warned, never a failed merge. The switches cover launcher-side
writes only: the CI claim and release label swaps in
`.github/actions/agent-setup/action.yml` and
`.github/workflows/agent-dispatch.yml` still run `gh issue edit` and are not
leaks of the switches. The jira row routes the whole tracker
([Running jira through its Connector](#running-jira-through-its-connector)).
The forgejo row replaces the whole Code Forge and the whole tracker, reads and
writes, always; it is [documented with its
Connector](#the-forgejo-connector). The rest of this section describes
github's. On github, no read or write stays on `gh`.

A Connector row that sets `shadow`, `shadowEvery` or `primary` fails evaluation
(issue #7456): ``Connector '<name>': `<switches>` cannot be set: the switch is
retired, since <name> is Connector-only, with no native implementation to
shadow or replace. Delete the setting from spindrift.connectors.<name>.``
Delete the line.

There is no fallback. A Connector that fails to load, or a request its Route
table refuses, fails the read or write with the Connector's own error and the
caller handles it as it would a `gh` failure. That is the point of the stage: a
failure that a fallback would hide is counted instead. A call that fails
fatally (its time budget or memory cap, a trap, malformed output, a refused
request) closes the shared Connector and fails its read with no retry; the next
read loads a fresh one (issue #7096), in the Connector sandbox, where the dead
one's session is released. A failed load is retried by the next
read until three loads have failed in a row, then at most once a minute.

A github run takes one credential, `GH_TOKEN` (issue #7499): the row names
core's `ghToken` knob as its credential, and the Connector runtime owns the
credential source for it, read at each use by a Connector request and by core's
git alike. A token that `--gh-token-refresh-file` (`GH_TOKEN_REFRESH_FILE`)
rotates therefore reaches the next request and the next git op (see [GitHub App
installation token](#github-app-installation-token-recommended)); nothing
writes the rotated token into `GH_TOKEN`. It can come
from a vault like any core secret, through `GH_TOKEN_CMD` or the `SECRET_CMD`
template (see [Runtime configuration](#runtime-configuration)); the template
applies only while github is the active `CODE_FORGE` or `ISSUE_TRACKER`. The
launcher runs the command once; the daemon re-runs it every 30 minutes in place
(see [Daemon](#daemon)). `SPINDRIFT_GITHUB_CONNECTOR_TOKEN` was removed, and setting
it fails evaluation and launch ([MIGRATING.md](../MIGRATING.md)).

`GH_TOKEN` must write, so every github run needs it write-capable: issues, PRs
and branches through the Connector, and core's own git (push, relay, rebase,
mirror seed and Ledger push) presents it too. Both run host-side; the Box never
holds it. Use a fine-grained personal access token scoped to the one repository
with the repository permissions in [GitHub token
permissions](#github-token-permissions), the canonical table.

The Route table admits `POST /graphql`, but only for the documents it declares
(see Network Connectors under [Connector protocol](#connector-protocol)), so
a misbehaving Connector can send only the GraphQL operations the github
Connector ships. GraphQL variables stay free: a declared mutation such as
`closeIssue` can still target any issue the token reaches. So the Connector can
exercise a credential that can push to the repository, not only write issues
and PRs, and the token's scope is the barrier on what those operations touch.
[ADR 0073's #7209 amendment](adr/0073-backends-and-drivers-are-trust-no-one-wasm-connectors.md#amendment-issue-7209-a-primary-github-connector-holds-a-push-capable-credential)
records the trade-off.

The `connector-write-github` gate checks the credential at startup when
`ISSUE_TRACKER` or `CODE_FORGE` is `github`, but
it is advisory for most credentials. It refuses (config invalid, for launch,
`doctor` and the daemon's
doctor preflight) a classic token (`ghp_`, `gho_`) whose scopes lack `repo` or
`public_repo`, naming `GH_TOKEN` and the write the
Connector needs, and, as a connectivity failure, a token whose introspection
itself fails outright. It only warns for the recommended fine-grained PAT,
which cannot be introspected; for an App installation token (`ghs_`), whose
introspection reports repository push (Contents write), not the Issues or Pull
requests permissions; for a Connector that declares no `forge.tokenGrant`, so
introspection is unsupported. An unset credential passes silently (the backend
credential check refuses it first). The gate checks the credential from the
row's source, a `GH_TOKEN_REFRESH_FILE` included. The refusal and
every warning name the permission set above when `CODE_FORGE` is `github`; with
only `ISSUE_TRACKER` on `github`, the Connector carries no PR writes, so they
name Issues write and drop Pull requests and Contents. `spindrift doctor`
reports the same.

The host classifies a 403 or 429 itself for the audit line and the reset, and
the github Connector applies the same rules to class its own error (every
github Route declares `X-RateLimit-Remaining` for it). The audit line's
`rate_limit` is `primary` when
`x-ratelimit-remaining` is `0` and `secondary` when the response has a
`Retry-After` header or a "secondary rate limit" body, and `retry_after`
carries that header verbatim. A 429 that is not primary counts as secondary,
with or without those signals.

Each launcher process writes its own record pair under `.spindrift/logs/`, the
directory CI uploads, once it makes its first Connector read (a daemon writes one
pair for its whole life). The stem is `connector-<backend>-<UTC stamp>-<pid>`,
with the stamp as `20060102T150405Z`. Opening `<stem>.audit.jsonl` is part of
loading the Connector: a file that cannot be opened, in an unwritable log
directory say, fails the load with an error naming its path, before the
Connector sends any request, so a run never proceeds unrecorded.

- `<stem>.audit.jsonl` holds the Connector's [audit lines](#connector-protocol),
  token introspection's included. `"decision":"refused"` marks a request the
  Route table refused. The process also appends one totals line (github only,
  #7116) as it closes the sandbox, on a failed bootstrap too,
  `{"sandbox_start_ns":N,"sandbox_calls":N,
  "sandbox_host_calls":N,"sandbox_hop_ns":N}`: `sandbox_start_ns` is runner
  start through the connector host's hello, `sandbox_calls` and
  `sandbox_host_calls` count exchanges and `http_request` Host calls plus
  refused Host-call frames across the pipe, and `sandbox_hop_ns` is their wall
  time less the Launcher's Host-call handling, guest execution included. It has
  no `decision`, and it is written only when a sandbox started and the file
  exists. Totals are run-wide, summed over every sandbox the run started.
- `<stem>.log` gets one JSON line, `{"op":"<verb>","error":"<err>"}`, per
  failed routed read or write (`op` is its verb, such as `count demand`), a load
  failure included; doctor and daemon reads record the same way. A github or
  forgejo claim that loses its race (`forge.ErrAlreadyClaimed`) is an expected
  outcome, not a failure, and is not recorded, so an empty `.log` still marks
  a clean run. A github read that replaces a Connector a failed
  call closed adds
  `{"op":"reload the Connector","error":"<that failure>"}`. A jira row records
  every failed operation, a write included, with `op` the guest RPC method
  (such as `tracker.list` or `tracker.transition`) and `load the Connector` for
  a first-load failure; a failed reload is recorded under the method that
  needed it, with no `reload the Connector` line. A forgejo row records the
  same way for its tracker and its Code Forge (such as `forge.probe`), plus
  `compose the Code Forge` when a loaded Connector cannot be composed into a
  Code Forge. A record that
  cannot be written goes to stderr. A process whose reads all succeeded writes
  none.

A run is **clean** when its `.audit.jsonl` holds at least one entry and no
`refused` decision, and its `.log` is absent or empty. Only lines with a
`decision` are entries, so the sandbox totals line never counts. An audit file
with no entries means the process made no Connector request that run, so it
proves nothing and counts dirty. A process whose pid is still running is a run in
flight, and the recipe skips it. The recipe checks the pid with `kill -0` on
the host it runs on, so for records fetched from CI, which have all ended, set
`finished=1`. On the live host a reused pid of a dead launcher still reads as in
flight, and `kill -0` fails when the recipe runs as a different user from the
launcher, so run it as the daemon's user. The github row cut over (#6811, which
deleted the native github read path) after 20 consecutive clean dogfood runs.
The recipe counts them from the newest record back, ordering by the stamp:

```sh
# connector=github
logs=.spindrift/logs
row=github
finished=
for f in "$logs"/connector-"$row"-*; do
  case $f in *.audit.jsonl | *.log) ;; *) continue ;; esac
  stem=${f%.audit.jsonl}; echo "${stem%.log}"
done | sort -u | while read -r stem; do
  name=${stem##*/connector-"$row"-}; stamp=${name%%-*}; pid=${name##*-}
  live=
  [ -n "$finished" ] || { kill -0 "$pid" 2>/dev/null && live=1; }
  if [ -n "$live" ]; then verdict=skip
  elif [ -s "$stem.log" ]; then verdict=dirty
  elif [ -e "$stem.audit.jsonl" ] && jq -Rse '
      [split("\n")[] | fromjson? | objects | select(has("decision"))]
      | length > 0 and all(.[]; .decision != "refused")' \
      "$stem.audit.jsonl" >/dev/null
  then verdict=clean
  else verdict=dirty; fi
  printf '%s\t%s\n' "$stamp" "$verdict"
done | sort -r | awk -F'\t' '
  $2 == "skip" { next }
  $2 != "clean" { exit }
  { n++ }
  END { print n + 0, "consecutive clean runs (cut-over bar: 20)" }'
```

##### Running jira through its Connector

The jira Connector builds every `ISSUE_TRACKER=jira` tracker: reads, the claim,
transitions under both `JIRA_LIFECYCLE` modes, labels, comments, the comments
the host posts and filed findings. Lifecycle policy (the status and resolution
mapping, which transition a verdict takes) stays in core; the Connector only
performs the operations. No native jira adapter remains (issue #6858), so there
is no fallback: a Connector that fails to load, or a request its Route table
refuses, fails that operation. A Connector that died is reloaded by the next
operation. The row sets no `shadow` or `primary`: jira is Connector-only, and a jira
row that sets either fails evaluation, because there is no native backend of
the same name to shadow or replace.

The batteries flake (`spindrift.flakeModules.default`) carries no jira
Connector, so add an input on its subflake and register its data in the
Consumer:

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
imports = [ spindrift.flakeModules.default ];

spindrift.connectorData = [ inputs.jira.connectorData ];
```

`core` follows `spindrift` (not `spindrift/core`: the root flake has no `core`
input, and its outputs serve as core), so the lock graph holds one core. The
[Quickstart wizard](../README.md#quick-start) writes this stanza when you pick
jira as the tracker.

Set `JIRA_BASE_URL` to the site's https URL and `JIRA_PROJECT_KEY`, and set the
row's two host-only credentials, core's own `JIRA_TOKEN` and `JIRA_EMAIL`:

```sh
export JIRA_TOKEN=...   # API token (Cloud) or password or token (Server/DC)
export JIRA_EMAIL=...   # account email (Cloud) or username (Server/DC)
```

**A Server/Data Center site must also set `JIRA_DEPLOYMENT=server`**
(`issues.jira.deployment = "server"`). `JIRA_DEPLOYMENT` selects the API
dialect, `cloud` (the default) or `server`, and an unset value means Cloud, so
a Server/Data Center site that leaves it unset talks to Jira Cloud's search
APIs and fails.

Without the module a run fails with `ISSUE_TRACKER=jira needs the jira
Connector`, and a `JIRA_BASE_URL` that is not an https URL is refused the same
way: the Connector never speaks plain http. The launcher and the daemon read
the token on every jira run and resolve it like any secret (`JIRA_TOKEN_CMD`
and `SECRET_CMD` included); the host attaches both credentials per request, and
the Connector never holds them. The row always authorizes with Basic, so a
Server/Data Center site needs a username and password or token in those two
variables, not a Bearer PAT, which the Basic row cannot express. The API
dialect follows `JIRA_DEPLOYMENT`, not `JIRA_EMAIL`: `cloud` (the default) uses
Jira Cloud's search APIs, `server` keeps Server/Data Center's v2 `/search`.
`SPINDRIFT_JIRA_CONNECTOR_TOKEN` (and its `_CMD` form) and `SPINDRIFT_JIRA_CONNECTOR_EMAIL` are
removed knobs that fail at launch, naming `JIRA_TOKEN` (`JIRA_TOKEN_CMD`) and `JIRA_EMAIL` (see
[MIGRATING.md](../MIGRATING.md)). Each process appends the Connector's audit lines to
`.spindrift/logs/connector-jira-<stamp>-<pid>.audit.jsonl` and every failed
load or call to the matching `.log`.

### Authoring a Connector

A new tracker, forge or Driver Connector outside core starts from a generated repository,
not a copy of `connectors/jira`, `connectors/forgejo` or `connectors/opencode` (a Driver that joins core copies one instead: see [Authoring a new Driver](#authoring-a-new-driver)).
This section is the walk from empty directory to a checked build, for a tracker
or forge and then for a Driver
([Authoring a Driver Connector](#authoring-a-driver-connector));
[Connector subflake shape](#connector-subflake-shape) is the reference for what
the pieces mean.

The wire contract a Connector speaks is written down once, in
[`lib/connector-protocol`](../lib/connector-protocol), and rendered into a JSON
Schema
([`protocol.schema.json`](../cmd/launcher/internal/connectorprotocol/protocol.schema.json))
and the SDK's Go types. A Go author gets those types from `spindrift.dev/sdk`;
an author in another language reads the schema
([Connector protocol](#connector-protocol)).

**Generate.** In an empty directory:

```sh
nix run github:jordansmall/spindrift#new-connector -- <kind> <name> [<dir>]
```

`<kind>` is `tracker` or `forge` here; `driver` is the third kind, below.

`<dir>` defaults to the working directory. The command refuses a directory that
is not empty, a `<name>` that does not match `^[a-z][a-z0-9]*$`, and a `<name>`
that is a core backend row's name, a Nix keyword, or the placeholder
`connectorname`. The output is a standalone flake that pins core, with a
skeleton that already passes the generic conformance contract against a
scripted backend: stub functions for a tracker, a working forgejo-shaped REST
client for a forge.

**Implement.** `main.go` registers the tracker reader with `tracker.Register`;
add a `tracker.Writer` with `tracker.RegisterWrites` covering `transition`,
`editLabels`, `comment` and `fileIssue` (a Connector missing any is refused at
load). Replace the stub functions with calls to your tracker's API through
`http_request`. `routes.nix` is the whole
of the Connector's network authority: list every method, host and path subtree
it requests and no more, with `{base}` for the tracker's base URL and `{repo}`
for the project. `data.nix` declares the Connector as data (below): the
`<name>ConnectorToken` knob (env `<NAME>_TOKEN`, the credential variable core
derives from the row name), the `<name>ConnectorBaseURL` knob, the `scheme`
(`bearer` by default; `basic` needs an extra identity knob) and the backend row
that names the wasm and the routes. Prompt fragment files go under
`fragments/<name>/`, listed in `fragments.nix`.

A forge skeleton's `main.go` instead registers the forge reader with
`forge.Register`, the branch primitives with `forge.RegisterBranches` and the
PR primitives with `forge.RegisterPRs`, all written against a forgejo-shaped
REST API: make each speak your forge's API and declare the routes it calls. It
leaves `forge.PRs.Open` unset, so set it to let the host open the PR for a
branch it pushed itself. Its `<name>ConnectorBaseURL` knob names the forge's
base URL.

**The admit rule.** What a Route admits is a case table, not prose: the
protocol description's `admitCases` (`lib/connector-protocol/default.nix`)
lists each rule with the requests it admits and refuses and the exact refusal
reason, and regen renders it below. Core's Network host and the SDK fake host
(`connector.NewFakeHost`) each run every case in a generated test,
`cmd/launcher/internal/connectorhost/admitcases_gen_test.go` and
`sdk/connector/admitcases_gen_test.go`, so a side that breaks a written case
fails its own test. The cases pin the two only where written: the conformance
run against the real host stays the backstop. A rule nobody wrote cases for
shows as `(no cases)`.

The fake host checks the method, URL and path rules, the request headers (the
fixed set plus the Route's declared `requestHeaders`; any other, `Authorization`
included, is refused as not declared by the Route), the GraphQL documents of a
Route that declares them, and the response headers: an answer's
`connector.Response.Header` reaches `connector.ResponseHeader` only for the
fixed set plus the Route's declared `responseHeaders`, and never `Set-Cookie`.
It does not apply address policy, which only the real host checks, and it does
not validate the Route table at load: the real host rejects a never-declarable
header declaration there, where the fake refuses that header at request time.

<!-- BEGIN GENERATED CONNECTOR ADMIT CASES -- nix run .#regen -- DO NOT EDIT -->
The routes the cases run against:

- `GET jira.example.com/rest/api/2`
- `POST jira.example.com/rest/api/2/issue`
- `GET jira.example.com/rest/api/3/issue/*/comment`
- `GET other.example.com:8443/`
- `POST api.example.com/graphql`; sends `X-Api-Version`; reads `X-OAuth-Scopes`; documents `viewer`

| Rule | Request | Verdict |
|---|---|---|
| **`methodSet`**: A request's method must be one of GET, HEAD, POST, PUT, PATCH, DELETE, compared case-sensitively. | `TRACE https://jira.example.com/rest/api/2` | refused: `method is not one of GET, HEAD, POST, PUT, PATCH, DELETE` |
|  | `get https://jira.example.com/rest/api/2` | refused: `method is not one of GET, HEAD, POST, PUT, PATCH, DELETE` |
|  | `GET https://jira.example.com/rest/api/2` | admitted |
| **`exactMethod`**: A method matches a route's method exactly, so another route's method is refused. | `POST https://jira.example.com/rest/api/2` | refused: `no route admits POST jira.example.com/rest/api/2` |
| **`httpsOnly`**: Only an https url is admitted, and one that does not parse is refused. | `GET http://jira.example.com/rest/api/2` | refused: `GET jira.example.com/rest/api/2: only https urls without userinfo or fragment are allowed` |
|  | `GET https://jira.example.com/%zz` | refused: `GET: unparseable url` |
| **`noUserinfoOrFragment`**: A url carrying userinfo or a fragment is refused. | `GET https://u:p@jira.example.com/rest/api/2` | refused: `GET jira.example.com/rest/api/2: only https urls without userinfo or fragment are allowed` |
|  | `GET https://jira.example.com/rest/api/2#f` | refused: `GET jira.example.com/rest/api/2: only https urls without userinfo or fragment are allowed` |
| **`canonicalPath`**: A path must be canonical: no dot segments, trailing slash, empty segment, escaped slash or empty path. | `GET https://jira.example.com/rest/api/2/a/../b` | refused: `no route admits GET jira.example.com/rest/api/2/a/../b` |
|  | `GET https://jira.example.com/rest/api/2/` | refused: `no route admits GET jira.example.com/rest/api/2/` |
|  | `GET https://jira.example.com/rest/api/2/a//b` | refused: `no route admits GET jira.example.com/rest/api/2/a//b` |
|  | `GET https://jira.example.com/rest/api/2/a%2Fb` | refused: `no route admits GET jira.example.com/rest/api/2/a/b` |
|  | `GET https://jira.example.com` | refused: `no route admits GET jira.example.com` |
| **`caseInsensitiveHost`**: A host matches a route's host without regard to case, and its port is significant. | `GET https://JIRA.example.com/rest/api/2` | admitted |
|  | `GET https://other.example.com/x` | refused: `no route admits GET other.example.com/x` |
|  | `GET https://evil.example.com/rest/api/2` | refused: `no route admits GET evil.example.com/rest/api/2` |
| **`pathPattern`**: A route admits its path and everything beneath it on a segment boundary, and the query is not part of the path. | `GET https://jira.example.com/rest/api/2` | admitted |
|  | `GET https://jira.example.com/rest/api/2/issue/X-1` | admitted |
|  | `GET https://other.example.com:8443/anything/at/all` | admitted |
|  | `GET https://jira.example.com/rest/api/2?x=1` | admitted |
|  | `GET https://jira.example.com/rest/api/2issuefoo` | refused: `no route admits GET jira.example.com/rest/api/2issuefoo` |
|  | `POST https://jira.example.com/rest/api/2/issuefoo` | refused: `no route admits POST jira.example.com/rest/api/2/issuefoo` |
| **`wildcardSegment`**: A `*` path segment matches exactly one non-empty request segment, and what follows it in the pattern stays a subtree. | `GET https://jira.example.com/rest/api/3/issue/X-1/comment` | admitted |
|  | `GET https://jira.example.com/rest/api/3/issue/X-1/comment/9` | admitted |
|  | `GET https://jira.example.com/rest/api/3/issue/comment` | refused: `no route admits GET jira.example.com/rest/api/3/issue/comment` |
|  | `GET https://jira.example.com/rest/api/3/issue/X-1` | refused: `no route admits GET jira.example.com/rest/api/3/issue/X-1` |
|  | `GET https://jira.example.com/rest/api/3/issue/X-1/other` | refused: `no route admits GET jira.example.com/rest/api/3/issue/X-1/other` |
| **`semicolon`**: A path containing a semicolon is not matched, so a path parameter or a `..;` segment cannot slip past a route. | `GET https://jira.example.com/rest/api/2/..;/x` | refused: `no route admits GET jira.example.com/rest/api/2/..;/x` |
|  | `GET https://jira.example.com/rest/api/2/issue;x=1` | refused: `no route admits GET jira.example.com/rest/api/2/issue;x=1` |
| **`requestHeaders`**: A request header is sent only if it is in the fixed set or the route declares it, so a credential header such as Authorization, which no route may declare, is refused. | `GET https://jira.example.com/rest/api/2` + header Accept | admitted |
|  | `POST https://api.example.com/graphql` + header X-Api-Version + body `{"query":"query { viewer { login } }"}` | admitted |
|  | `POST https://api.example.com/graphql` + header x-api-version + body `{"query":"query { viewer { login } }"}` | admitted |
|  | `GET https://jira.example.com/rest/api/2` + header X-Api-Version | refused: `GET jira.example.com/rest/api/2: request header "X-Api-Version" is not declared by the route` |
|  | `GET https://jira.example.com/rest/api/2` + header Authorization | refused: `GET jira.example.com/rest/api/2: request header "Authorization" is not declared by the route` |
| **`responseHeaders`**: A response header reaches the guest only if it is in the fixed set or the route declares it, and Set-Cookie never does. | `POST https://api.example.com/graphql` + served ETag, Set-Cookie, X-OAuth-Scopes, X-Secret + body `{"query":"query { viewer { login } }"}` | admitted; guest reads ETag, X-OAuth-Scopes |
|  | `GET https://jira.example.com/rest/api/2` + served Content-Length, Content-Range, Content-Type, Date, ETag, Last-Modified, Link, Location, Retry-After, Set-Cookie, X-OAuth-Scopes, X-Secret | admitted; guest reads Content-Type, Content-Length, Content-Range, Date, ETag, Last-Modified, Link, Location, Retry-After |
| **`documents`**: A route that declares documents admits a request only if its body is a JSON object with a declared query, nothing else but variables and operationName, and no query string. | `POST https://api.example.com/graphql` + body `{"query":"query { viewer { login } }"}` | admitted |
|  | `POST https://api.example.com/graphql` + body `{"operationName":"Viewer","query":"query { viewer { login } }","variables":{}}` | admitted |
|  | `POST https://api.example.com/graphql` + body `{"query":"query { viewer { id } }"}` | refused: `POST api.example.com/graphql: query is not a document the route declares` |
|  | `POST https://api.example.com/graphql?query=x` + body `{"query":"query { viewer { login } }"}` | refused: `POST api.example.com/graphql: a route that declares documents admits no query string` |
|  | `POST https://api.example.com/graphql` + body `not json` | refused: `POST api.example.com/graphql: body is not a JSON object with a string "query"` |
|  | `POST https://api.example.com/graphql` + body `{"variables":{}}` | refused: `POST api.example.com/graphql: body is not a JSON object with a string "query"` |
|  | `POST https://api.example.com/graphql` + body `{"extra":1,"query":"query { viewer { login } }"}` | refused: `POST api.example.com/graphql: body key "extra" is not allowed` |
<!-- END GENERATED CONNECTOR ADMIT CASES -->

**The data.** `data.nix` is a function of `core` returning a flat attribute
set. It sets no other spindrift option: core builds the
`spindrift.connectors.<name>` row from it, so the author writes no module.
An unknown key, a wrongly typed field or a backend
field without `module` fails evaluation naming the Connector and the key; the
deeper checks (Route rules, scheme, credential ownership) stay with the row's
types ([Connector subflake shape](#connector-subflake-shape) has the
semantics). The fields:

| field        | type                            | meaning |
| ------------ | ------------------------------- | ------- |
| `name`       | string, required                | the row's name in `spindrift.connectors` |
| `module`     | function of pkgs                | the wasm's path; declares a [backend row](#backend-rows-on-a-connector) |
| `routes`     | list, with `module`             | the Route table, the Connector's whole network authority |
| `axes`       | list, third-party backend row   | the axes the row serves, a non-empty subset of `tracker` and `forge`; refused on a first-party row |
| `displayName`| string, third-party backend row | the backend's human-facing name, which reaches the Box as `BOX_TRACKER_DISPLAY_NAME`; refused on a first-party row |
| `credential` | string, with `module`           | a first-party row's token knob; a third-party row names none |
| `scheme`     | string                          | how the token authorizes: `bearer` (default) or `basic` |
| `identity`   | string or null                  | the knob for the account name a `basic` scheme sends |
| `base`       | string or null                  | the knob for the backend's base URL, the `{base}` of a Route |
| `gitRemote`  | string or null                  | a forge's clone origin: a base knob or a literal `https://host` |
| `knobs`      | attribute set                   | the row's env-schema knobs, keyed by env-schema key |
| `fragments`  | attribute set or null           | the prompt fragments, by axis |
| `driver`     | row, function of `lib`, or null | a Driver row, or a function of nixpkgs `lib` returning one |

`routes` is required once `module` is set, and `axes`, `displayName`,
`credential`, `scheme`, `identity`, `base` and `gitRemote` belong to the
backend row, so they need `module`. `driver` takes a function when the row builds on core's
(`lib: (core.lib.driverEntries { inherit lib; }).<name> // { module = …; }`).
A tracker's `data.nix`:

```nix
{ core }:
{
  name = "<name>";
  module = pkgs: "${import ./package.nix { inherit pkgs core; }}/<name>.wasm";
  routes = import ./routes.nix;
  axes = [ "tracker" ];
  displayName = "<Name>";
  scheme = "bearer";
  base = "<name>ConnectorBaseURL";
  knobs = {
    <name>ConnectorToken = {
      env = "<NAME>_TOKEN";
      group = "dispatch";
      secret = true;
      doc = "API token the backend row authorizes its calls with";
      flakeOption = false;
      boxEnv = false;
    };
    <name>ConnectorBaseURL = {
      env = "SPINDRIFT_<NAME>_CONNECTOR_BASE_URL";
      group = "dispatch";
      doc = "https base URL of the tracker; the `{base}` host of its Routes";
      flakeOption = false;
      boxEnv = false;
    };
  };
  fragments = import ./fragments.nix;
}
```

A forge's differs in having no `scheme` (bearer is the default) and in naming
its clone origin; its `knobs` and `fragments` are the same shape:

```nix
{ core }:
{
  name = "<name>";
  module = pkgs: "${import ./package.nix { inherit pkgs core; }}/<name>.wasm";
  routes = import ./routes.nix;
  axes = [ "forge" ];
  displayName = "<Name>";
  base = "<name>ConnectorBaseURL";
  gitRemote = "<name>ConnectorBaseURL";
  knobs = { /* the token and base URL knobs, as for a tracker */ };
  fragments = import ./fragments.nix;
}
```

A third-party row names no `credential`: core derives its credential variable,
`<NAME>_TOKEN` with `-` mapped to `_`, from the row name (issue #7560), and the
template's `<name>ConnectorToken` knob carries that env.

**Axes and display name.** A third-party backend row declares `axes` and
`displayName` and nothing else about what it is: the rule is that core gives
every third-party row one fixed, host-mediated descriptor, the same for all of
them, with its signal derived from the row name as the credential variable is
(its Box side is the Box's arm below, and selecting it as
`ISSUE_TRACKER` or `CODE_FORGE` is the tracker and forge selection below). The capability facts are
core's to set, so the data holds none (ADR 0073, issue #7647). Both
fields are required on a third-party row. `mkHarness` fails evaluation naming
the row on a missing or empty one, on an `axes` that is no list or names an
axis other than `tracker` and `forge`, and on a `displayName` that is no
string. A first-party row (github, forgejo, jira) takes both from core's
backend row facts, so one that sets either is refused. A third-party row may
not take a first-party name either: `github`, `forgejo` and `jira` always mean
the first-party Connector. The declared `axes` are part of the accepted
baseline ([Reviewing a widened grant](#reviewing-a-widened-grant)), so adding
an axis is a widening the Operator accepts, as adding a Route is.

**Tracker selection.** `ISSUE_TRACKER` may name a registered third-party
Connector whose row declares the `tracker` axis. Evaluation, `spindrift
doctor`, preflight and the daemon's demand scan accept the name, and the
Launcher serves it through one generic backend built from the Connector's
tracker session. The Connector must advertise the tracker capability plus
`transition`, `editLabels`, `comment` and `fileIssue` (the row claims host posting,
which the read-only gate trusts), or the load fails with `ErrTrackerAxisUncovered`
naming the row. The row gets core's fixed descriptor: host-mediated like jira,
its signal derived on every axis, and no route kinds, so `ISSUE_ROUTE` is
refused beside it. The Launcher reads the derived `<NAME>_TOKEN` at each
request, and `doctor` skips the label check. A name no row registers is refused
with the valid names listed, and a registered row without the `tracker` axis is
refused by name.

**Forge selection.** `CODE_FORGE` may likewise name a registered third-party
Connector whose row declares the `forge` axis; a first-party name always selects
the first-party Connector. Such a Connector must declare a Git remote
(`gitRemote`, a bare https origin or an env-schema knob key), or evaluation
refuses the row by name: core builds the clone URL from it plus the repo slug
and runs the git work itself, and its git credential answers only for that
exact repository URL. The Connector must advertise `forge`, `forge.branches`,
`forge.probe`, `forge.prs` and `forge.draftPRs`, or the load fails with
`ErrForgeAxisUncovered` naming the row. The row gets core's fixed forge
descriptor: relay-capable like forgejo, so a read-only Box hands its branch off
through the host and `recover` is on, with its forge signal derived from the
name. Core cannot tell whether such a forge parses `Closes #N`, so, as for any
other pairing under the closing keyword rules, the PR body carries no closing
keyword. A name no row registers is refused with the valid names listed, and a
registered row without the `forge` axis is refused by name.

**The Box's arm.** A name no first-party row owns is third-party; only an
empty `ISSUE_TRACKER` or `CODE_FORGE` means github. Its signal is the row name
upper-cased with `-` mapped to `_`. Its fragments come from `fragments/<name>/`
on each axis. The Box places it from the name and ignores github-shaped
forwarded axis facts. The arm is host-mediated: the Box holds no client or
credential for it. Filing and comments go through the host relay, and the
tracker is unwritable from the Box. Linked-issue reads and searches use only
the Signal-socket verbs, when the host forwards them. The forge always takes
the relayed draft-PR step and the outbox-bundle push. No github, forgejo or
local gate fires, and the PR body takes no bare `Closes #N`. The declared
`displayName` reaches the Box as `BOX_TRACKER_DISPLAY_NAME` and
`BOX_FORGE_DISPLAY_NAME`, and names the backend in shared fragments.

**Fragments.** The Connector's own fragment folder, `fragments/<name>/`, is
accepted on each axis the row declares and refused on any other. Declaring an
axis also means shipping every fragment of that axis that has no shared root
fallback, so the prompt never renders an empty step for it: `filer-dedup.md`,
`pr-body-issue-ref.md` and `pr-body-no-issue-ref.md` for `tracker`, and
`fix-ci-read.md` for `forge`. That holds for a Connector that registers no
fragments at all. `mkHarness` checks each Connector's fragment contribution
and fails evaluation naming the Connector and the fragment, such as `acme/fix-ci-read.md:
the acme Connector declares axis forge, but ships no fix-ci-read.md, which has
no shared root fallback`.

**Check.** `nix flake check -L` in the generated repository runs
`core.lib.connectorChecks`: Go fmt, wasip1 vet and unit tests, and
`connector-<name>-conformance` on the generic path; a forge Connector's
conformance runs the branch and PR contracts against the scripted backend. It
is green before you write any logic, so a red check afterwards is yours. The
`go.mod` replaces `spindrift.dev/sdk` with
`github.com/jordansmall/spindrift/sdk` at the spindrift commit the generator was
built from, so `go build`, `go test` and gopls work
outside Nix (run `go mod tidy` once to record `go.sum`). The Nix build and
checks repoint the replace at core's SDK source. The pin resolves only
for a commit pushed to `jordansmall/spindrift`, as `nix run
github:jordansmall/spindrift#new-connector` builds. A generator run from an
uncommitted tree leaves a placeholder version in `go.mod`, and one built from a
local or fork commit pins a version Go cannot fetch; set the version by hand in
both cases.

**Wire into a Consumer.** Add the Connector as a flake input that follows the
Consumer's core and list its `connectorData` output in the flake-level
`spindrift.connectorData`, as
[`templates/core-connector/flake.nix`](../templates/core-connector/flake.nix)
does for github. A name has one definer, so listing the same Connector twice
fails evaluation. A Connector not named after a core backend can be selected as
`ISSUE_TRACKER` once its row declares the `tracker` axis, and as `CODE_FORGE`
once it declares the `forge` axis (see Tracker selection and Forge selection
above).

**Hand it to a Consumer.** `nix run github:jordansmall/spindrift#quickstart --
-connector <flake-ref>` does this wiring from your Connector's flake reference
and offers the Connector on the axes it declares. It also writes its knobs into
`harness.env` and asks the Operator to accept its grant into
`spindrift-connector-routes.json`; see [Quickstart and a third-party
Connector](#quickstart-and-a-third-party-connector).

For maintainers: the templates are
[`templates/connector-tracker/`](../templates/connector-tracker/) and
[`templates/connector-forge/`](../templates/connector-forge/), with
`connectorname` and `CONNECTORNAME` as their placeholder tokens. The
`connector-scaffold` and `connector-scaffold-forge` checks pin their layouts to
`connectors/jira` and `connectors/forgejo`. All three scaffold checks, the
Driver template's `connector-scaffold-driver` included, also pin the data form:
`data.nix` present, no `module.nix`, and a Consumer registering the template's
`data` gets the row. The `connector-scaffold-builds` check builds both templates'
wasm. CI's `connector` lane runs `nix run .#connector-dev --
templates/connector-<kind> flake check` for each, which generates it under two
names and checks each.

#### Authoring a Driver Connector

A Driver Connector is a Driver's host half: the wasm that decodes the CLI's
output stream and shapes its result. Generate it the same way, with `driver` as
the kind:

```sh
nix run github:jordansmall/spindrift#new-connector -- driver <name> [<dir>]
```

The refusals match the tracker's, except that the name may not be a core
Driver row's (`lib/drivers/default.nix`) rather than a core backend's. The
layout follows `connectors/opencode`.

**Implement.** `main.go` registers a `driver.Strategy` with `driver.Register`:
`NewDecoder` turns each output line into events, `ResultEvent` renders the
final result, `SessionFlags` returns the CLI's session flag and value, and `Result`
picks the answer text (`driver.LastMessage` by default). The stub decodes every
line as text; decode the CLI's own stream instead. `row.nix` is the whole
Driver row, since no core row names it: the CLI `package`, its `bin`, the
`argvShape` and the `credentials` it needs. `data.nix` registers the row as
data with only `name` and `driver` (the row `row.nix` returns), so a Driver
Connector has no backend row and sets none of the other
[fields](#authoring-a-connector):

```nix
{ core }:
{
  name = "<name>";
  driver = import ./row.nix { inherit core; };
}
```

**Check.** `nix flake check -L` runs `core.lib.connectorChecks`, whose
`connector-<name>-conformance` runs the Driver Conformance kit over
`testdata/corpus/<case>/`. A case holds a `pass.jsonl`, the CLI's recorded
output with private content scrubbed, and six goldens: `classification`,
`heartbeat`, `resolve-exit` and `usage` (JSON), `result` and `transcript`
(text). Add a case by adding its directory with all six. The Connector cannot
regenerate goldens (it refuses `UPDATE_GOLDENS`); a mismatch names the first
differing line, so edit the golden by hand to the produced output once you
have confirmed the change is intended.

**Limitation.** The scaffold proves conformance, not runnability. A Driver
Connector without the first-party mark is refused when a Box loads it, with
`driverrows.ErrNotFirstParty`: `mkHarness` derives the mark only for the
batteries flake's own Connectors and no row can set it. Third-party Driver
Connectors wait for a later design that decodes somewhere empty ([ADR
0073](adr/0073-backends-and-drivers-are-trust-no-one-wasm-connectors.md#amendment-issue-7019-first-party-marks-gate-only-the-box)).

For maintainers: the template is
[`templates/connector-driver/`](../templates/connector-driver/), with
`connectorname` as its one placeholder token. The `connector-scaffold-driver`
check pins its layout to `connectors/opencode`, and
`connector-driver-template-conformance` and
`connector-driver-template-golden-drift` check the template, under its
placeholder name, in the gate. Only CI's `connector` lane checks generated
output: `nix run .#connector-dev -- templates/connector-driver flake check`
generates the scaffold under two names and checks each.

### Connector protocol

The protocol, not the SDK, is the contract between core and a Connector
([ADR 0073](adr/0073-backends-and-drivers-are-trust-no-one-wasm-connectors.md)).
This is protocol version **0.4.0**. The host is
[`connectorhost`](../cmd/launcher/internal/connectorhost/connectorhost.go).

The protocol is described once as data, in
[`lib/connector-protocol`](../lib/connector-protocol): that description is the
source, and neither Go module is. `nix run .#regen` renders it into the
[`connectorprotocol`](../cmd/launcher/internal/connectorprotocol/protocol_gen.go)
package (the version, capability, method, error-class, limit and event
constants, and a method table), into the SDK's `protocol_gen.go` files
(`sdk/{connector,event,forge,tracker,driver}`: the same constants and the wire
structs), and into
[`protocol.schema.json`](../cmd/launcher/internal/connectorprotocol/protocol.schema.json),
the machine-readable contract for a Connector author not writing Go: each
method's `params` and `result` under `methods`, the shared shapes under
`$defs`. The `regen-clean` check fails when any rendered file, the generated
admit-case tests included, is stale.
Core's own hand-written types are pinned to the same description by agreement
tests against `connectorprotocol`, so a protocol change is one edit to the
description and a regen.

- **Module.** A Connector is a WebAssembly reactor module built with the
  stock Go toolchain (no TinyGo):
  `GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared`. The host runs its
  `_initialize` export, which runs package inits, and never `_start` or
  `main`.
- **Sandbox.** The host runs the module on wazero's interpreter and grants it
  nothing. It satisfies only the `wasi_snapshot_preview1` imports Go's wasip1
  runtime needs: no preopened directories, an empty environment and argument
  list, no stdio, a fake clock and a deterministic random source. There are no
  sockets or subprocesses. `Load` grants no Host calls beyond WASI, so a
  module that imports anything else is refused at load with the handshake
  error. A Driver Connector is loaded this way and stays granted no Host
  calls. Only a network Connector, loaded with `LoadNetwork`, gets one more:
  `http_request` (see Network Connectors below).
- **Handshake.** The module exports `connector_handshake`, which takes no
  parameters and returns one `i64`, `ptr << 32 | len`, locating the result
  bytes in the module's memory export named `memory`. The result is:

  ```json
  {"protocolVersion": "0.4.0", "capabilities": []}
  ```

  `capabilities` is an array of strings, `[]` when empty; both fields are
  required, and a handshake missing either (or `null`) is malformed.
- **Encoding.** Arguments and results cross the boundary as bytes, UTF-8
  JSON.
- **Calls.** A Connector that serves methods exports
  `connector_alloc(size i32) -> i32`, which returns a buffer for the request,
  and `connector_call(ptr i32, len i32) -> i64`, which returns the response
  as `ptr << 32 | len`. The request is `{"method": "...", "params": {...}}`;
  the response is `{"result": ...}` or `{"error": "...", "class": "..."}`, and
  an unknown method is an `error`. A raw request, which a method opts into
  (today `driver.decodeRaw`), is instead the bytes `"<method>\n<payload>"`:
  the method name, one newline, then the payload as-is with no JSON decode.
  The guest reads any request whose first byte is not `{` as raw; the host's
  JSON envelope always starts with `{`. The response is the same envelope. A
  module with neither export still loads; a call to it fails with
  `ErrExport`. A Connector is safe for concurrent use: the host
  makes one call at a time into the module. Every failed call wraps `ErrCall`
  and, for a guest failure, the specific error under Limits too, so
  `errors.Is` matches both. A Connector-reported `error` is an answer: it
  wraps `ErrCall` alone and the Connector stays usable; see Error class.
- **Error class.** Every `error` response carries a canonical `class`, on
  every primitive of both axes, and the Connector reports it while core
  decides on retries. The six values: `transient` (a retry may clear it: a
  timeout, a 5xx, a dropped connection), `rate-limited` (refused for sending
  too much), `not-found` (the subject does not exist), `auth` (the credential
  was refused or lacks standing), `not-mergeable` (a forge refused a merge
  because the PR is not mergeable as it stands: a conflict, a missing required
  check or review, a draft, closed or merged PR), `permanent` (anything
  else). A missing `class` (a 0.2 Connector) or an unknown one reads as
  `permanent`: core never retries a class it does not know. Tracker and
  forge calls share one path (`connectorcall`): core retries `transient`
  with linear backoff, except on each axis's non-idempotent methods
  (`forge.merge`, `forge.openPR`, `forge.comment`; `tracker.comment`,
  `tracker.fileIssue`, `tracker.createLabel`, `tracker.transition`), which
  it calls once. It returns every other class at once, mapping
  `rate-limited` to `forge.ErrRateLimit` for core's own rate-limit holds
  and `auth` to `forge.ErrAuthFailure`; a `not-mergeable` merge refusal
  makes `Merge` re-read the PR to tell a conflict from a check block (see
  the forge axis). The host surfaces the class on a `*CallError` under
  `ErrCall`, and `ErrorClass(err)` reads it (empty for a host-side failure
  such as `ErrBudget`). The Go SDK's `connector.Errorf(class, ...)` attaches
  a class, `ClassForStatus` maps an HTTP status to one, and an error with no
  class reports `permanent`.
  The `*forge.RateLimitError`'s `Reset` comes from the host, not the
  Connector: it reads the Call's last `http_request` response (`Retry-After`,
  else `X-RateLimit-Reset` once `X-RateLimit-Remaining` is 0), capped at one
  hour. When the host saw the Call's last `http_request` as a rate limit (not
  whatever caused the failure), it reports the
  failure as `rate-limited` whatever class the Connector named, so GitHub's
  403 primary limit reads as a rate limit, not `auth`.
- **Limits.** Every call into the module runs under a wall-clock budget:
  30 seconds for `_initialize`, 5 seconds for the handshake, and one budget
  shared by a call's `connector_alloc` and `connector_call`. The budget
  measures guest work, not the backend's latency: its clock stops while the
  guest is blocked in a host `http_request` (in-process, and under the
  Connector sandbox, where the Launcher and the sandbox's own engine each
  pause theirs), and each `http_request`'s response bytes add 60 seconds per
  MiB to what is left, since the guest must decode them, up to 32 MiB of
  responses per call (at most 32 minutes of credit). The network wait is
  bounded instead, per request: each `http_request` has a 60-second timeout
  covering the send, a followed redirect hop and the body read. A request
  past it is a send failure, never a budget overrun: the guest gets the
  status-0 send-failure reply, the Connector stays usable, and the audit
  entry's `reason` names the timeout. One call may make at most 128
  `http_request`s and spend at most 5 minutes in them in total; the 129th is
  refused, and the request in flight when the 5 minutes run out is cut off,
  each failing the call closed with `ErrHTTPRequestLimit` ("connector call
  exceeded its http_request limit"), so a looping guest is bounded in CPU
  time by the budget and in network wait by those 5 minutes, so one call's
  worst-case wall clock is 5 seconds plus 32 minutes of credit plus 5
  minutes of network wait, about 37 minutes (8 minutes more for a request at
  the 8 MiB cap). A request URL is capped at 8 KiB, checked right after the
  request decodes and before it is parsed or routed: a longer one is refused
  without being echoed into the refusal or the audit entry. The method must
  be one of `GET`, `HEAD`, `POST`, `PUT`, `PATCH` or `DELETE`, matched
  exactly (case-sensitive); any other is refused unrouted and left out of
  the audit entry's `method`; a Route's `method` is held to the same set.
  A followed redirect hop that fails is reported by its host only, since the
  hop URL's signed query is a secret. Module memory
  is capped: a declared minimum above 64 MiB is refused at load, and growth
  past the cap fails the call. A method call's limits grow with its request,
  since a correct Connector's time, memory and output grow with its input:
  its budget is 5 seconds plus 60 seconds per MiB of request, its memory cap
  64 MiB plus 16 bytes per request byte, and its response cap 8 MiB plus 6
  bytes per request byte (a `\u00XX` escape is the most one byte becomes).
  The handshake sends no request and gets these bases. The host encodes a
  request without HTML escaping and refuses one over 8 MiB with
  `ErrRequestTooLarge` before the guest sees it, so the scaled limits top out
  at 5 seconds plus 8 minutes, 192 MiB of memory and 56 MiB of response. That
  ceiling is a fixed bound, reached only by a request at the 8 MiB cap, and a
  correct Connector needs it (decode runs at 4 to 11 s per MiB under the
  interpreter). The Connector stays usable: a Driver's `decode` line over the
  cap becomes an unparsed event, and a `resolveExit` log whose request would
  pass it is cut to the newest whole lines that fit, skipping any single line
  too large to fit alone and keeping older lines behind it. The memory cap
  never drops: a call is allowed the highest cap any call so far had, since
  grown memory stays grown. The sizes a module declares
  are capped too, and checked at load before the module is compiled: table
  minimums total at most 65536 entries, a function frame (parameters,
  declared locals and the most operands its stack holds, read off its
  instructions) takes at most 2048 slots, the module declares at most
  1,048,576 locals, and a vector count larger than the bytes left in its
  section is refused. The reference-types, SIMD and multi-value proposals are
  off, so a module that uses any of their instructions does not compile. The
  handshake result and a call response are each checked against their cap
  before the bytes are read, and must be valid UTF-8 JSON. Each failure has
  its own error: `ErrBudget`, `ErrTrap`, `ErrMemoryCap` (memory only),
  `ErrDeclaredSize` (a declared size over its cap, refused at load),
  `ErrOutputTooLarge`, `ErrRequestTooLarge` (the request, over 8 MiB),
  `ErrMalformedOutput` (a pointer outside module memory, invalid UTF-8 or
  JSON, a response that is not a `{result, error}` envelope, or a result that
  does not decode into the caller's value) and `ErrExport` (an export, the
  `memory` export included, that is missing or has the wrong signature, or a
  start section, which would run unbudgeted at load: init goes in
  `_initialize`). A load failure wraps `ErrHandshake` and a call failure
  wraps `ErrCall`. After any failed guest call, `ErrExport` and
  `ErrRequestTooLarge` aside, the Connector is closed and refuses further
  calls with `ErrUnusable`.
  A Connector-reported error's text, and any guest string a Driver-call error
  embeds, is cut to 256 bytes on a rune boundary, ending ` [truncated]` when
  cut, whatever the response cap allows. Control characters, ANSI escapes,
  format (Cf) characters and line or paragraph separators are stripped and
  tabs and newlines become spaces, so the text is one safe line to print, log
  or post. The error's class is unaffected.
- **Driver capabilities.** A Driver Connector advertises
  capability `"driver"`, meaning it serves the first six methods below, and
  optionally `"driver.resolveExit"`, `"driver.toolPhase"`, `"driver.toolKind"`,
  `"driver.modelFamily"`, (0.3.0) `"driver.decodeBatch"`, `"driver.decodeRaw"`
  and (0.1.1) `"driver.streamFilter"`. The first five
  each serve the method of the same name; `driver.streamFilter` serves the four
  stream methods. The
  host's `DriverStrategy` builds a
  `driverkit.Strategy` from them, so everything above the Strategy is
  unchanged. It calls only `driver.describe` when building the Strategy; the
  rest are called at first use, which is where a missing or failing one
  surfaces.

  | Method | Params | Result |
  |---|---|---|
  | `driver.describe` | `{}` | `{name, transientPatterns, terminalPatterns, writeTool, classify, totals, defaultTopLevelRole, result, kindOrder, kindPlurals}`; a pattern is `{substr, reason}`, `classify` is `{chunkOversized, firstMatch}`, `totals` is `"perCall"` or `"session"`, `result` is `"events"` or `"lastMessage"`, and `kindOrder` and `kindPlurals` are the count line's kind vocabulary |
  | `driver.newDecoder` | `{now}` (optional) | `{decoder}`, an opaque handle |
  | `driver.decode` | `{decoder, line}` | an array of canonical events |
  | `driver.freeDecoder` | `{decoder}` | `null` |
  | `driver.resultEvent` | `{text}` | `{event}`, one log line |
  | `driver.sessionFlags` | `{mode, repoSlug, issue, home}` | `{flag, value}`, each optional; `flag` must be one of the row's `argvShape.sessionFlags`; a `value` beginning with `-` is refused |
  | `driver.resolveExit` (optional) | `{log, exitCode}` | `{exitCode}` |
  | `driver.toolPhase` (optional) | `{tool, input}`, `input` the call's raw JSON | `{phase}` |
  | `driver.toolKind` (optional) | `{tool}` | `{kind}` |
  | `driver.modelFamily` (optional) | `{model}` | `{label, rank}` |
  | `driver.decodeBatch` (optional, `driver.decodeBatch`) | `{decoder, lines}` | an array with one event array per line |
  | `driver.decodeRaw` (optional, `driver.decodeRaw`) | raw: `"driver.decodeRaw\n<decoder>\n"` then each line followed by `\n` | an array with one event array per line |
  | `driver.newStreamFilter` (optional, `driver.streamFilter`) | `{}` | `{filter}`, an opaque handle |
  | `driver.streamWrite` (optional, `driver.streamFilter`) | `{filter, data}` | `{data}` |
  | `driver.streamFlush` (optional, `driver.streamFilter`) | `{filter}` | `{data}` |
  | `driver.freeStreamFilter` (optional, `driver.streamFilter`) | `{filter}` | `null` |

  `driver.newDecoder` takes `now`, the host's wall clock as RFC 3339, which
  the decoder resolves a relative time such as "resets 3pm" against: a guest's
  own clock is a fixed fake epoch. A guest given no `now` uses its own clock;
  a malformed `now` fails the call.

  The decode output is the canonical event schema of [ADR
  0065](adr/0065-drivers-decode-pass-logs-into-canonical-events.md).
  `spindrift_op` host lines are passed to `driver.decode` so a decoder's state
  can follow passes (the SDK's `driver.HostLine` parses one); core decodes them
  itself and discards the guest's answer, and a guest cannot emit that kind.
  The host decodes guest events strictly
  (an unknown field or kind rejects the batch), and a rejected or failed
  `driver.decode` becomes one `unparsed` event carrying the line, so the
  classifier still sees it. `driver.decodeBatch` decodes many lines in order on
  one decoder, and the host uses it where the Connector advertises the
  capability, one line per call otherwise. Requests are packed under the 8 MiB
  request cap. A
  `spindrift_op` line in a batch decodes as core's host op. A failed batch
  request, or an answer that is not one element per line, makes each of its
  lines one `unparsed` event; a rejected element makes only its own line one.
  `driver.decodeRaw` is `driver.decodeBatch` with the lines sent as raw bytes
  (see Calls) rather than a JSON array of escaped strings, so the guest reads
  them in place. Its answer, limits and failure handling are the same, and the
  host prefers it, for a batch and for the live heartbeat's one line, whenever
  the Connector advertises it, falling back to `driver.decodeBatch` or
  `driver.decode`. It alone is enough for the host to decode in batches; the
  Connector need not also advertise `driver.decodeBatch`. A line holding a
  newline cannot be framed: the host never sends it and decodes it as one
  `unparsed` event. Every SDK Driver advertises it. It arrived within 0.3.z as
  an additive capability, so it takes no version bump and no tag above.
  `driver.resolveExit` gets the Pass log's content,
  not a path: the host reads the file, because a Connector has no filesystem.
  The log crosses as a JSON string, so invalid UTF-8 in it reaches the guest
  as U+FFFD and the content is not byte-exact. A log whose request would pass
  8 MiB is cut to the newest whole lines that fit, since a resolver judges the
  end of the log. A single line too large to fit alone is skipped, as the
  native resolvers skip an oversized line, and older lines behind it are kept.
  The host refuses an answer that turns a non-zero exit into 0, keeping the
  original exit code and returning an `ErrCall` error: a failing exit is never
  resolved to success.
  Every `describe` field after `writeTool` is optional: an absent one is the
  zero value, and an unknown `totals` or `result` name is refused with
  `ErrCall`. The heartbeat's `Phase`, `Kind` and `Family` are set only when
  their capability is advertised. They have no error return, so a failed call
  yields an empty phase, an empty kind, or the model id as its own label at
  the last rank.
  The stream filter arrives in 0.1.1 and is additive. It rewrites the CLI's
  stdout on its way to the Pass log. A core that predates it ignores the
  capability and keeps driverkit's identity filter, and a Connector without it
  gets the identity too. One guest filter serves one stream and is freed
  once the host drops it and it is garbage-collected, like a Decoder handle.
  `data` is base64, so the stream is byte-exact, and each result is what
  the filter wrote during that call. The host sends a write in pieces of at
  most 4 MiB raw, so the encoded request stays under the 8 MiB request cap.
  Each call is bounded by the per-request limits, which scale with the request;
  a flush, whose request is tiny, gets only the base limits. A flush that
  writes back a large held tail therefore fails closed once its base64 result
  passes 8 MiB (about 6 MiB of raw bytes), and a primary filter's flush that
  does fails the Pass. The filter fails closed. The first failure (a trap, a
  spent budget or memory limit, an output over the cap, a Connector error, or
  a failed `driver.newStreamFilter`) returns an `ErrCall` error wrapping its
  own sentinel, such as `ErrTrap` or `ErrOutputTooLarge`. It is sticky: every
  later write and flush returns it and nothing more reaches the Pass log. A
  live Pass of a primary Driver fails on that error, with no native fallback
  (issue #7001). The Conformance kit checks a filter against a case's
  `stdout.raw` and `stream.golden.txt` (see Driver Pass-log corpus).
- **Network Connectors.** `LoadNetwork` links one Host call, imported as
  `spindrift.http_request(reqPtr, reqLen, respPtr, respCap i32) -> i64`. The
  request is JSON `{"method", "url", "headers", "body"}`. The result is
  `status << 32 | n`, with the `n` response body bytes at `respPtr`. The host
  checks each request against the Connector's **Route table**: a method, a
  `host[:port]` and a path pattern per route. Path patterns follow the
  registry-route rules (`registryvocab.CheckPathPattern`): canonical absolute
  paths, no blanket `/`, no `?` or `#`. The host itself
  (`ErrRouteWildcardRoot`) and the Nix declaration check also refuse a leading
  `*` segment, which would blanket the whole host. The host sends only an
  `https` URL whose canonical, unescaped path a route admits. It attaches the
  credential itself, admits only allowed request headers (see Header sets
  below), never follows a redirect (unless the route sets `followRedirect`:
  GET only, one hop, sent without the credential or the guest's headers,
  asking for the tail with a `Range` suffix and bounded to half of what
  remains of that request's 60-second timeout (or of the caller's deadline, if
  sooner), failing non-fatally past it; the target host in the audit
  `redirect_host`), and caps the body at 4 MiB (or `respCap`, if smaller; a
  `followRedirect` route keeps the last bytes of a larger body instead of
  failing). The host resolves each destination itself and dials only a
  **public** address (global unicast; not loopback, RFC 1918, `fc00::/7`,
  link-local such as `169.254.169.254`, `0.0.0.0/8`, `100.64.0.0/10`,
  `192.0.0.0/24`, `198.18.0.0/15`, `240.0.0.0/4`, the IPv4-compatible `::/96`,
  NAT64's local-use `64:ff9b:1::/48`, site-local `fec0::/10`, or the
  IPv4-embedding 6to4 `2002::/16` and Teredo `2001::/32`; an IPv4-mapped or
  NAT64 `64:ff9b::/96` address is judged by the IPv4 inside it). The dial goes
  through the HTTP client's own dialer, so its timeouts and keep-alive hold.
  This covers a host the Connector declared as a literal and every redirect
  hop, whatever named the first host. A host a Route takes from an
  operator-set knob (`{base}`) is exempt, so a self-hosted forge or Jira on a
  private address works. A refusal is `ErrRouteRefused`, fatal like any other,
  and its audit `reason` names the address; a refused redirect names the
  redirect host, never the signed URL. Behind an environment proxy
  (`HTTP_PROXY`/`HTTPS_PROXY`) the host never sees the address dialled, so the
  check cannot apply: the request proceeds and `address_check` says `not
  applied: proxy`, on a knob-named host's line too. A client whose transport
  is not an `*http.Transport` cannot be checked, so a production binary
  refuses to load a Connector with one; only a test binary may. An unmatched
  or malformed request is refused unsent with `ErrRouteRefused`, naming the
  Connector, method, host and path. A request header outside the allowed set
  is refused the same way, and audited. A refusal, an oversized body
  (`ErrResponseTooLarge`) and a pointer outside module memory fail closed: the
  call fails and the Connector is closed. A transport failure is not fatal:
  status `0` hands the guest a fixed reason, never the error detail. The
  detail (the unset credential variable, the transport's error) stays
  host-side: when the call then fails, `Call`'s error carries it, and so does
  a Connector's `.log`. The response body is arbitrary upstream bytes: the
  host checks only its size and the status/length framing, while the
  Connector's result is schema-checked as for any call. A route does not
  restrict the query string, except that a route declaring documents admits
  none, since a GraphQL server may read `?query=` on a `POST` and run a
  document the host never matched. A `POST` route may restrict the body with
  `documents`, a non-empty attrset from a name (a letter, then letters, digits
  and underscores) to a non-empty query text, no two names sharing a text. The
  host sends the request only if the body is one JSON object whose `query`
  string is byte-identical to a declared text. The body walk is strict,
  because the server's JSON parser is not Go's: only the exact keys `query`,
  `variables` and `operationName` are allowed, none twice, and nothing may
  follow the object; anything else is refused unsent. Nothing parses GraphQL
  and `variables` stay unchecked, so a declared mutation can still be aimed at
  any object the credential reaches. A route that declares no documents admits
  any body. Each Host call writes one JSON line to the audit log, with
  `connector`, `route`, `method`, `host`, `path`, `query`, `status`, `size`
  and `decision` (`sent`, `refused` or `failed`), plus `reason` on a refusal
  or failure, `body_sha256` (the hex SHA-256 of the request body the guest
  supplied, absent whenever no body was decoded: a request too malformed to
  carry one, and a line the host writes without a request), `document` (on a
  route that declares documents, the matched name), `address_check` (`public`,
  `refused: not public`, `not applied: proxy`, `not applied: proxy lookup
  failed` (the lookup erred, so the request is not dialled directly and the
  error surfaces) or `not applied: custom transport`; absent for a knob-named
  host whose request is neither proxied nor took a redirect hop; it describes
  the last dial, so a followed hop's outcome replaces the first request's),
  `redirect_host` and `redirect_status` (the redirect hop's host and the 3xx
  that led to it, also set when the hop is refused, whether for its address or
  for a non-https or userinfo location with a host; once the hop is sent,
  `status` is its answer), and, when set, `headers` (the sorted canonical
  names of every header the host set on the request, the guest's plus the
  credential's `Authorization`, never a value; headers the transport adds,
  such as `User-Agent`, are not listed), `rate_limit` (`primary` or
  `secondary`, on a 403 that carries a rate-limit signal or on any 429) and
  `retry_after` (the `Retry-After` header, on a 403 or 429; [Backend
  Connectors](#backend-connectors) has the classification); a request the log
  cannot record fails closed (`ErrAudit`) and leaves no line. Any failed call
  of a network Connector whose failure no Host call already audited adds a
  `failed` line naming the Connector. The SDK's `connector.HTTPRequest` wraps
  the import. A second, additive import,
  `spindrift.http_response_header(namePtr, nameLen, outPtr, outCap i32) ->
  i64`, reads one header of the last `http_request`'s response (the SDK's
  `connector.ResponseHeader`); a Connector that never imports it is unchanged.
  The name is case-insensitive and repeated values join with `, `. The result
  is `found << 32 | n`: `found` is 1 for a present header (an empty value is
  present) and 0 for an absent one, `n` is the value's full length, and at
  most `outCap` bytes are written at `outPtr`, so a short buffer asks again.
  `Set-Cookie` is never served, and a refused, failed or oversized request
  leaves every name absent. A guest reads only the fixed response headers and
  the matched route's `responseHeaders`; any other name is absent (the host's
  own rate-limit classification still sees the whole response). **Header
  sets.** A guest may send, on any route, `Accept`, `Accept-Language`,
  `Cache-Control`, `Content-Type`, `If-Match`, `If-Modified-Since`,
  `If-None-Match` and `If-Unmodified-Since`, and read `Content-Type`,
  `Content-Length`, `Content-Range`, `Date`, `ETag`, `Last-Modified`, `Link`,
  `Location` and `Retry-After`. A route declares an extra with
  `requestHeaders` or `responseHeaders` (names, any case). Never declarable,
  since the host owns the credential and the connection's identity: request
  `Host`, `Cookie`, `Authorization`, `Forwarded`, `Via`, `X-Real-IP`,
  `X-Forwarded-*` and `Proxy-*`; response `Set-Cookie` and `Set-Cookie2`.
  Evaluation fails on one, and the host refuses such a table at load. The
  github Connector declares `X-GitHub-Api-Version` on every route,
  `X-RateLimit-Remaining` (response) on every route, and `X-OAuth-Scopes`
  (response) on `POST /graphql`; forgejo declares
  `X-Total-Count` (response) on its repository route. A credential taken from
  `GH_TOKEN_REFRESH_FILE` reaches a request without touching `GH_TOKEN`: the
  Connector runtime's credential source for the github row re-reads the file
  on every request, so the first request after a rotation carries the new
  token and none is dropped; every rotation must replace the file by rename,
  as `gh-token-refresher` does. A backend Connector row declares its Route
  table under `backend` ([Backend rows on a
  Connector](#backend-rows-on-a-connector)), checked at evaluation with the
  same path rules; a tracker or forge Connector declares its own with the
  `routes` option (see **Route table** under [Connector subflake
  shape](#connector-subflake-shape)).
- **Tracker capabilities.** A tracker Connector advertises `"tracker"`,
  meaning it serves `tracker.listIssues` and `tracker.issue`, and optionally
  `"tracker.comments"`, `"tracker.nativeDeps"`, `"tracker.blocks"`,
  `"tracker.probe"`, `"tracker.statuses"`, `"tracker.createMeta"`,
  `"tracker.count"`, `"tracker.removedLabels"`, `"tracker.searchIssues"`,
  `"tracker.labeled"`, `"tracker.transition"`, `"tracker.editLabels"`,
  `"tracker.comment"`, `"tracker.fileIssue"`, `"tracker.closeIssue"`,
  `"tracker.route"` (see `route` below) and
  `"tracker.labels"`, serving the method of the same name (`"tracker.labels"`
  serves `tracker.listLabels` and `tracker.createLabel`; `"tracker.route"`
  serves `tracker.matchesRoute`), and one that serves no method,
  `"tracker.ids.projectKey"` (see **Issue
  ids**). Advertising `"tracker.comments"` attests that each comment's
  `minimized` and `minimizedReason` are faithful; a Connector whose API cannot
  report minimized state leaves it out, and core reads comments from its native
  adapter. Every `params` carries `target`, `{api, repo, dialect}`: the https
  API base URL without a trailing slash, the `owner/name` slug or project key,
  and the tracker's API dialect (`""` for a tracker with one, `"cloud"` or
  `"server"` for Jira).
  The Connector reads and returns raw data and performs only the write core
  asks for; every lifecycle decision stays in core.
  `route`, where a method's params list it, is an optional list of
  `{kind, value}` selectors that core sends only to a Connector advertising
  `"tracker.route"` whose backend row declares those kinds, and refuses a route
  unsent otherwise. The Connector ANDs every selector into the read (or stamps
  it on the issue it files) and errors on a kind it cannot honour.

  | Method | Params | Result |
  |---|---|---|
  | `tracker.listIssues` | `{target, label, status, limit, route}`; an open issue matches when it carries `label` or is in `status`, an empty one ignored, both empty for every open issue | `{issues}` |
  | `tracker.issue` | `{target, number}` | an issue |
  | `tracker.comments` (optional) | `{target, number}` | `{comments}`, oldest first |
  | `tracker.nativeDeps` (optional) | `{target, number}` | `{ids}`, the issues `number` is blocked on, in the API's order |
  | `tracker.blocks` (optional) | `{target, number}` | `{ids}`, the issues `number` blocks, in the API's order |
  | `tracker.probe` (optional) | `{target}` | `{status}`, the HTTP status of one authenticated read; an error only when the request could not be sent |
  | `tracker.statuses` (optional) | `{target}` | `{statuses, categories}`: the name of every status in the project's workflows, and `categories` (optional, omitted when empty) mapping a status name to its category, `done` marking a terminal one |
  | `tracker.createMeta` (optional) | `{target, issueType}` | `{issueTypes, fields}`: every issue type the project offers, and the create fields (`{fieldId, name, required, hasDefaultValue}`) of `issueType`, none when it is not offered |
  | `tracker.count` (optional) | `{target, label, status, limit, fresh, route}`, selecting as `tracker.listIssues` does; `limit` is how many issues core will use (it clamps every Connector's answer to it, a Jira server total included, so the count need not walk past it), `fresh` asks the Connector to bypass any conditional-request cache (core sets it after a count a child contradicted) | `{count}`, possibly approximate |
  | `tracker.countInterval` (with `tracker.count`) | `{}` | `{seconds}`, at least 1: how often core re-asks `tracker.count` |
  | `tracker.removedLabels` (optional) | `{target, number}` | `{labels}`: the names removed from the issue, oldest first |
  | `tracker.searchIssues` (optional) | `{target, text, state, label, limit}`, `label` `""` for any | `{issues}`, in match order |
  | `tracker.labeled` (optional) | `{target, label, state, limit, cursor, route}`, `state` `open` or `closed`, `cursor` an opaque string, `""` for the first page | `{issues, next}`, `issues` carrying `label`, newest first, `closedAt` and `closedNotPlanned` filled for closed ones; `next` is the opaque cursor of the following page, `""` at the end. Core's finding dedup scan reads it, closed issues included: per label it repeats the call with `next` as `cursor` until `next` is empty, so a Connector that never sets `next` gets one call. A repeated `next`, or a page whose issues were all read already, fails that label closed, and a walk past core's page or byte bound keeps what it read and stops with a warning |
  | `tracker.transition` (optional) | `{target, number, state, mapping}`: `state` is the Dispatch state's canonical name (`dispatchable`, `in-progress`, `complete`, `failed`, `ambiguous`) and `mapping` is core's whole table, `{<state>: {status, resolution}}`, for every state that names a status; the Connector looks up `mapping[state]`, applies the rule that only `failed` and `ambiguous` may share a status (an error otherwise) and sends the resolution when it is non-empty | `{outcome, status, offered}`: `status` is the native status the Connector resolved `state` to (`""` when unmapped); `outcome` is `moved` (the native transition ran), `unavailable` (the workflow offers no transition to `status` from the issue's current status; `offered` names the statuses it does offer) or `unmapped` (`mapping` holds no non-empty status for `state`); an error for anything else, including a screen field the transition requires and the request does not fill |
  | `tracker.editLabels` (optional) | `{target, number, add, remove}` | `{}`; one edit that adds and removes the named labels |
  | `tracker.comment` (optional) | `{target, number, body, research}`: `body` is canonical Markdown without the research marker line, and `research` says the comment carries that marker | `{}`; one comment, the marker kept where the tracker can report it as `researchMarker` |
  | `tracker.fileIssue` (optional) | `{target, title, body, labels, dedupMarker, issueType, route}`: `body` is canonical Markdown without the dedup marker line, `dedupMarker` that line verbatim (`""` for none), and `issueType` the type core files as | `{url}`, the new issue's browse URL; the marker kept where `tracker.issue` returns it as `dedupMarker` |
  | `tracker.closeIssue` (optional) | `{target, number}` | `{}`; closes the issue as completed, never as not planned; core calls it only on an open issue |
  | `tracker.listLabels` (optional, capability `tracker.labels`) | `{target}` | `{labels}`, every label the tracker knows |
  | `tracker.createLabel` (optional, capability `tracker.labels`) | `{target, name, description, color}` | `{}`; a no-op where the tracker has no label registry |
  | `tracker.matchesRoute` (optional, capability `tracker.route`) | `{target, number, route}` | `{matches}`: whether issue `number` matches every selector in `route`, answered however the tracker allows (Jira ANDs the issue's key into the route's JQL); core asks it of an issue it was handed by number, since `tracker.issue` is not narrowed by a route and core sends it only for a non-empty route |

  An issue is `{number, title, body, state, labels, closedAt, closedNotPlanned,
  dedupMarker, status}`. `number` is a string id and `state` is `"open"` or `"closed"`; a
  `tracker.listIssues` answer may leave `body` and `state` empty (every listed
  issue is open); native github's list leaves only `state` empty.
  `closedAt` is RFC3339, `""` when the issue is open or the date is unknown;
  core ignores it and `closedNotPlanned` for an open issue. `status` is the
  workflow status name, `""` for a tracker without one. `dedupMarker` is
  the raw dedup marker line when the tracker keeps it in a side store (a Jira
  entity property), `""` otherwise; it is never part of `body`, and core
  restores it. A comment is `{author, createdAt, body, minimized,
  minimizedReason, association, researchMarker}`; `researchMarker` reports that
  the comment carries the research marker in a side store, `body` excludes it,
  and core restores it.

  **Issue ids.** Core accepts one id grammar per Connector, because ids become
  branch names, and fails closed on any `number` or dependency id outside it.
  The default is a positive canonical decimal integer. A Connector that
  advertises `"tracker.ids.projectKey"` returns `ENG-12` instead: an upper-case
  project key, a hyphen and a positive canonical integer. The SDK's
  `Reader.IDs` selects the grammar.

  Core keeps the policy, writes included. `tracker.transition` and
  `tracker.editLabels` are primitives: core's `TransitionState` and
  `CompleteVerdict` decide the hybrid label fallback when a transition is
  `unavailable` or `unmapped`, the status-only refusal
  (`forge.TransitionRefusedError`, carrying the status read back from the
  issue), the already-claimed check before a claim, the settled-label strip
  before a native claim, and the verdict guard that the in-progress label is
  present; research stays label-only because its dispatch-kind row maps no
  status. The Connector holds no lifecycle mode. Core resolves its host-posted
  commenter and issue filer from `tracker.comment` and `tracker.fileIssue`
  alone, lifting the research and dedup markers out of the body before the
  call.
  [`connectortracker.New`](../cmd/launcher/internal/connectortracker/connectortracker.go)
  builds core's tracker reads from such a Connector: it resolves the dispatch
  label and status of a Dispatch state, orders by issue id, applies the page
  cap, rejects an unknown `state` or an id outside the grammar, and
  deduplicates native deps. A state with neither a label nor a status lists
  nothing, without a guest call. Advertised comments flow into the existing
  `IssueText` trust handling, so a comment the Connector marks `minimized` is
  dropped as for a native adapter. Doctor's and the daemon's checks are judged
  in core with jira's rules: a `tracker.probe` status of
  401 or 403 is an auth failure and any other non-2xx an unreachable tracker;
  the mapped statuses missing from `tracker.statuses` fail the status-mapping
  row; `tracker.createMeta` feeds the issue-type rows; and `tracker.count`
  answers the Demand probe at the cadence `tracker.countInterval` gave once, at
  construction. Those three optional checks come from the handshake alone: one
  the Connector leaves out is absent, never answered by the native adapter, so
  doctor skips its rows and the daemon has no Demand source. Recover's
  prior-claim read follows the same rule: core maps the last removed label
  named like the Complete or Failed label to that state, and a Connector
  without `tracker.removedLabels` offers none. Probe and the label list are
  part of every tracker, so without `tracker.probe` or `tracker.labels` they
  fail as unadvertised. The jira row's handshake must advertise
  `tracker.transition`, `tracker.editLabels`, `tracker.labels`,
  `tracker.comment`, `tracker.probe`, `tracker.fileIssue` and
  `tracker.labeled`, and one missing fails the run. The SDK's
  `tracker.Register(tracker.Reader{...})` serves the methods. A 0.1
  Connector predates the `status` selector, `tracker.blocks` and project-key
  ids: core never sends it a `status`, ignores those two capabilities, and
  fails a read whose Dispatch state has only a status selector. The
  jira row and the github and forgejo rows use `connectortracker` in
  production.
- **Forge capabilities.** A forge Connector advertises `"forge"`, meaning it
  serves the first three methods below. Every `params` carries `target`,
  `{api, repo}`, as for the tracker. The Connector only translates: it returns
  raw data and performs the forge call, and every landing and merge-gate
  decision stays in core.

  | Method | Params | Result |
  |---|---|---|
  | `forge.prsForBranch` | `{target, branch}` | `{prs}`, every PR whose head is `branch`, any state, newest first |
  | `forge.pr` | `{target, number}` | a PR |
  | `forge.checks` | `{target, number}` | `{state, checks}`, the rollup of the PR's head commit |
  | `forge.jobLog` | `{target, jobId, tail, errorLines}` | `{log}`, the last `tail` bytes of a job's log, preceded by the error lines of the head it cut, up to `errorLines` bytes (none when `errorLines` is absent or 0); optional |

  A PR is `{number, url, state, merged}`, plus, for a PR-capable forge,
  `{draft, head, headSha, mergeable, mergeCommit, crossRepo}` (each omitted
  when empty; `mergeable` is `MERGEABLE`, `CONFLICTING` or `UNKNOWN`;
  `crossRepo` is true when the PR's head lives in a different repository than
  its base, and absent means same-repo); a check is
  `{kind, name, conclusion, summary, jobId, neverStarted}`, with `kind` `"CheckRun"` or `"StatusContext"`, and `jobId`
  (omitted when empty) naming the job whose log `forge.jobLog` reads.
  `neverStarted` (omitted when false, so absent decodes as started) is true
  when the check was cancelled before any runner ran a step; the GitHub
  Connector sets it for a cancelled CheckRun with no steps, and core reads it
  only for a forge that declares `forge.ciRerun`. A
  Connector without `forge.jobLog`, or whose log read fails, still serves
  failure detail, only without logs. Core keeps the policy, including how much
  of a log to keep: it asks for twice `forge.MaxLogExcerptBytes` as `tail`
  plus `forge.MaxLogExcerptBytes` of `errorLines`, so a cause near the log's
  start survives the cut as it does natively, and cuts the rest. An error
  line is a whole line matching `FAIL`, `panic:` or `error:`.
  [`connectorforge.NewReader`](../cmd/launcher/internal/connectorforge/connectorforge.go)
  builds core's PR reads from such a Connector: it pins PR URLs to the
  forge's web host and the target repository, refuses an unknown rollup
  `state`, filters failing conclusions with the native adapter's sets, and
  renders and caps failure detail. The SDK's
  `forge.Register(forge.Reader{...})` serves the methods. The github and forgejo rows use
  `connectorforge` in production.

  **Branch primitives.** A forge Connector advertises `"forge.branches"` to
  serve three more methods, on the same `target`, and `"forge.pushOnly"` when
  its forge has no pull-request concept, so core composes a push-only Code
  Forge from it.

  | Method | Params | Result |
  |---|---|---|
  | `forge.probe` | `{target}` | `{repo}`, the repository's `owner/name`: one cheap authenticated read |
  | `forge.branchExists` | `{target, branch}` | `{exists}` |
  | `forge.deleteBranch` | `{target, branch}` | `{}`; deletes `branch` from the forge |

  `forge.deleteBranch` is a write, but only of a branch: core refuses the base
  branch and an option-shaped name before the call. Every git operation (push,
  merge, rebase) stays in core's own git plumbing against the derived clone URL
  below, with core's credential, which the Connector never sees.
  [`connectorforge.Compose`](../cmd/launcher/internal/connectorforge/pushonly.go)
  builds the Code Forge and refuses a Connector without `"forge.branches"` or
  `"forge.probe"`, declaring neither `"forge.pushOnly"` nor `"forge.prs"`, or
  declaring both. Core derives the clone URL `<web base>/<owner>/<name>.git`
  from the forge's Git remote declaration (its backend row's `gitRemote`) and
  the Target repository, and the web host PR URLs are pinned to from the same
  declaration, subpath included; core never asks the Connector for either, so
  the git credential goes only to the derived repository URL. A Probe calls
  `forge.probe`, which reaches the backend. The SDK's
  `forge.RegisterBranches(forge.Branches{...})` serves the methods, and its
  `Probe` is required.

  **PR primitives.** A forge Connector that advertises `"forge"`,
  `"forge.branches"` and `"forge.prs"` is PR-capable: `Compose` builds a PR
  forge from it, under the PR Lander. `Compose` and conformance both refuse a
  Connector that also advertises `"forge.pushOnly"`. Each primitive needs the
  forge's API; whatever core can derive, it derives, so the PR's state,
  mergeability, head commit and merge commit come from `forge.pr`, and
  failure detail from `forge.checks` and `forge.jobLog`.

  | Method | Params | Result |
  |---|---|---|
  | `forge.behind` | `{target, number}` | `{behindBy}`, commits the base has that the head lacks |
  | `forge.prFiles` | `{target, number}` | `{files}`, every path the PR changes |
  | `forge.setDraft` | `{target, number, draft}` | `{}` |
  | `forge.comment` | `{target, number, body}` | `{}` |
  | `forge.merge` | `{target, number}` | `{}` |

  Seven more are optional, each declared by its own capability. Without one,
  the composed forge lacks that surface, exactly as a native forge without the
  API does: no capability lookup or type probe finds it.

  | Capability | Methods | Without it |
  |---|---|---|
  | `forge.autoMerge` | `forge.autoMergeAllowed` (`{target}` → `{allowed}`), `forge.enqueueAutoMerge` (`{target, number}` → `{}`) | auto-merge reads as disallowed |
  | `forge.ciRun` | `forge.ciRun` (`{target, number}` → `{url}`) | no CI run link |
  | `forge.branchProtection` | `forge.branchProtected` (`{target, branch}` → `{protected}`) | doctor's `branch-protection` row is not applicable |
  | `forge.ciRerun` | `forge.rerunFailedCI` (`{target, number}` → `{}`; runs once, a write) | a fix pass that pushes no commit ends `fix-no-op` without re-running CI, and a never-started check gets a fix pass like any red |
  | `forge.draftPRs` | `forge.openPR` (`{target, pr: {title, body, base, head, draft}}` → a PR) | no draft-PR creation, host-side branch push, bundle relay or commit subjects: the forge cannot host-mediate a read-only Box (see Host mediation) |
  | `forge.reviewThreads` | `forge.reviewThreads` (`{target, number}` → `{threads, reviews}`; each thread with its id, path, line, original line, diff hunk, outdated and resolved flags, and comments; each review summary with its id, author, state, body, dismissed and minimized flags, the commit it was left on and its submission time) | no PR review text: [`PR_REVIEW_FEEDBACK`](#pr-review-feedback) reads nothing |
  | `forge.threadReply` | `forge.threadReply` (`{target, number, thread, body}` → `{}`; `thread` is the review thread's node id; runs once, a write; posts a reply and never resolves the thread) | no in-thread replies: Settle posts nothing for the Box's thread dispositions |

  Core pins every PR URL to the remote's web host, fails closed on an unknown
  `mergeable` value, and rebases a PR by reading its `head` and running the
  rebase in its own git plumbing. The Lander pins that rebase to the agent
  branch it derives from `BRANCH_PREFIX` and the issue number: a `head`
  naming any other branch, the base or `release` included, is refused with
  `ErrAnswer` and audited under `forge.pr` before git runs, and the PR
  is left unmerged, blocked, with the issue still `agent-complete` (issue
  #6961). A plain, unpinned `Rebase` on a composed Connector forge is refused
  with `ErrAnswer` too, before the guest is asked. A failed `forge.merge`
  is classified in core: `transient` matches `forge.ErrMergeTransient`,
  so the Lander retries it as for a native forge, and `not-mergeable`
  re-reads the PR (pausing for a second read when the first reads
  conflicting) and maps its `mergeable` state onto the same conflict and
  blocked-by-checks errors the native adapters return. Every other class,
  and a host-side failure with no class, returns as it came after one
  Connector call and no PR read. A merge the Connector aims at a path its
  Route table does not declare is refused unsent and audited, and returns
  `connectorhost.ErrRouteRefused` unclassified. The SDK's
  `forge.RegisterPRs(forge.PRs{...})` serves the methods.

  **Host mediation.** A Connector declaring `forge.draftPRs` can serve a
  [read-only Box](#read-only-box-box_forge_and_issue_accessread-only), the Box
  that cannot push: core's git, not the Connector, carries the Box's work to
  the forge, so the Connector never sees the bundle, git or the credential.
  Core pushes a branch it built itself, relays the Box's outbox bundle and
  reads the bundle's commit subjects, each in its own clone of the URL it
  derives from the row's Git remote, with its own credential. The relay and the
  subjects are offered whenever the Connector declares `forge.draftPRs`, since
  Settle reads a relay as "the Box handed off a bundle". Only the draft-PR
  create crosses the Connector, as `forge.openPR`. A create that fails adopts
  the branch's open PR, if there is one, as not created: adopt is the result a
  retried hand-off needs, so no forge-specific status code or error class
  stands for it.
  Without `forge.draftPRs` the forge cannot host-mediate, and Settle blocks a
  read-only hand-off as it does for a native PR forge without bundle relay.

  **Local-only interfaces stay out.** The protocol carries only what needs a
  forge's API. The Integration tip (`LandingRef`), landing containment
  (`LandingContainmentQuery`), `LandingRepair` and branch protection on the
  Accumulation repo are interfaces of the local forge's own repository and
  never enter it: they stay with the Built-in backends, and a Connector forge
  neither declares nor is asked for them. `forge.branchProtection` is a PR
  forge's protection of its base branch, a different question.

  The forge axis is final at these methods and capabilities: `forge`
  (`prsForBranch`, `pr`, `checks`, optional `jobLog`), `forge.branches`
  (`probe`, `branchExists`, `deleteBranch`), `forge.pushOnly` or `forge.prs`
  (`behind`, `prFiles`, `setDraft`, `comment`, `merge`), and the optional
  `forge.autoMerge`, `forge.ciRun`, `forge.ciRerun`, `forge.branchProtection`,
  `forge.draftPRs`, `forge.reviewThreads` and `forge.threadReply`. A new forge
  surface would be a new optional capability, additive within its protocol
  version and so no bump, as `forge.ciRerun`, `forge.reviewThreads` and
  `forge.threadReply` were within 0.4.0.

  Every forge Connector call core makes, the reads above included, retries a
  `transient` failure, three attempts with a 2-second linear backoff (see Error
  class), except `forge.merge`, `forge.openPR`, `forge.comment`,
  `forge.rerunFailedCI` and `forge.threadReply`, which are
  not idempotent and run once. A `forge.deleteBranch` retry that answers
  `not-found` counts as done: the earlier attempt deleted the branch and only
  its answer was lost. A `rate-limited` failure maps onto core's
  `forge.RateLimitError`, which feeds its rate-limit hold, and `auth` onto
  `forge.ErrAuthFailure`; `connectorhost.ErrorClass` still reads the class
  from either. A `transient` `forge.merge` failure becomes
  `forge.ErrMergeTransient`, the Lander's merge retry, and a `not-mergeable`
  one re-reads the PR (see the forge axis above). Any other class returns as it
  came. No backend is selected through `Compose` yet.
- **Versioning.** The protocol version is `0.y.z` and independent of
  spindrift's release version. A `0.y` bump is breaking; a `0.y.z` bump is
  additive. Protocol 0.3 has not shipped in a release, so moving
  `forge.openPR` behind `forge.draftPRs`, giving `driver.newDecoder` an
  optional `now`, giving `tracker.labeled` an optional `cursor` and `next`,
  giving `tracker.listIssues`, `tracker.count`, `tracker.labeled` and
  `tracker.fileIssue` an optional `route` behind `tracker.route`, adding
  `tracker.matchesRoute` behind `tracker.route`, giving a
  PR an optional `crossRepo`, or adding the `not-mergeable` error class within
  0.3 takes no bump. An older Connector ignores `cursor` and sends no
  `next`, so core reads its one page as before. An older Connector advertises
  no `tracker.route`, so core refuses a route rather than send it. An older
  Connector that reports a real not-mergeable refusal as
  `permanent` now fails the merge at once instead of polling for checks,
  which fails fast and loses nothing. The `tracker.statuses` reply also gained
  an optional `categories` map (status name to category); an older Connector
  sends none, so core reads an empty category and the routed daemon's
  Done-category warning stays silent. Within 0.4.0, giving a `forge.checks`
  check an optional `neverStarted` takes no bump either: an older Connector
  sends none, so core reads every check as started and a cancelled check gets
  a fix pass as before. Core
  accepts its current `0.y` and the one before it, so today 0.4.z and 0.3.z,
  except that a 0.3 Connector declaring a forge-axis or Driver-axis
  capability is refused at the handshake: the 0.4.0 forge axis dropped
  `forge.remote` and requires `forge.probe` with `forge.branches`, and a
  Driver answers `driver.sessionFlags` as `{flag, value}`. A 0.3 tracker
  Connector still loads.
  That overlap is what protects a third-party Connector, not core's CI, which
  runs only first-party Connectors' conformance: a third-party Connector has
  one `0.y` bump to move before core refuses it.
  Any other version is refused at load with
  `connector protocol "<version>" is outside core's supported range 0.3.x to 0.4.x (core speaks 0.4.0); rebuild it against the current SDK or upgrade core to match`,
  naming the Connector's version, core's range and core's own version; a
  Connector loaded from a row is named `connector "<name>"`. The
  refused 0.3 forge or Driver Connector gets `connector "<name>" declares protocol "<version>" on the <axis> axis, which changed in 0.4.0: core needs 0.4.x; rebuild it against the current SDK`. A
  module that is not valid wasm, imports something ungranted, declares sizes
  over the caps above, lacks the export or the `memory` export, has the wrong
  signature, returns malformed JSON or runs past its time budget (its own
  work, not its network waits) or the caller's context deadline fails the handshake instead, and the error also
  matches `ErrHandshake`.
- **Go SDK.** Module `spindrift.dev/sdk` under [`sdk/`](../sdk/), separate
  from the launcher module. A Connector calls `connector.Register(capabilities...)`
  from `init()` and serves methods with `connector.Handle(method, fn)`, or a
  raw method (see Calls) with `connector.HandleRaw(method, fn)`, whose `fn` gets
  the payload bytes in place and must not keep them past the call. A Driver
  instead calls `driver.Register(driver.Strategy{...})`, which
  registers its capabilities and every method above. Package `event` is a
  published copy of the canonical event vocabulary ([ADR 0065](adr/0065-drivers-decode-pass-logs-into-canonical-events.md)).
  The SDK's protocol constants and wire structs live in each package's
  generated `protocol_gen.go`, rendered from the description (see above), not
  hand-kept in step with core.
  For native `go test`, `connector.NewFakeHost(routes)` stands in for the
  `http_request` Host call: it applies the Route admit rule, with request headers, GraphQL documents and
  the response-header allowlist (see the admit rule above), to the table
  `connector.LoadRoutes` reads from `SPINDRIFT_BACKEND_CONNECTOR_ROUTES` (which
  a Connector's checks export), refusing with core's reason, records each
  request sent, and reports the declared Routes no test used. It is a test
  aid, not a control: it does not apply the address policy, which only the
  real host checks, and the real host stays the authority on every request.
  `connector.HostileInputs()` is the shared corpus of hostile ids, labels and
  branch names (`.`, `..`, slashes, percent-encodings, `;`, control characters,
  non-ASCII, a value past `MaxHTTPURL`) a Connector's tests run through its
  methods under the fake host: each request stays inside a declared Route or the
  Connector refuses it, and `HTTPRequest` itself refuses a URL over
  `MaxHTTPURL`.
  `(*FakeHost).CheckDeclared(t, samples)` calls, through the fake host, every
  required method of each capability the Connector registered (the generated
  capability-to-methods table; a method the protocol marks optional, like
  `forge.jobLog`, is not required) with the `connector.Sample` supplied for it,
  and fails unless the answer is a non-null result: a declared capability with
  no handler, no sample, an error answer or a capability the tracker and forge
  protocol does not define all fail.
  Three small helpers cover what HTTP-backed Connectors each rewrote.
  `connector.SendJSON(req, in, out)` sends through `HTTPRequest` with `in`
  JSON-encoded and decodes a 2xx answer into `out`; it classes a failed send
  `transient` (even an unresolvable credential) and a non-2xx status by
  `ClassForStatus`, and still returns the `Response` so a caller can read the
  status itself. `connector.PathSegment(s)`
  escapes one URL path segment in the canonical form the host requires, and
  refuses `""`, `.`, `..`, and any `/` or `;`. `connector.Pages(limit, first,
  fetch)` walks a paged listing by the Connector's own next-page rule and fails
  past `limit` pages. They are a convenience, not a control: they run in the
  guest, and the host enforces every guarantee whether or not a Connector uses
  them.
- **Conformance.** `conformance.RunConnector(t, wasmPath, corpusDir)`
  (`cmd/launcher/internal/driver/driverkit/conformance`) loads a compiled
  Driver Connector and runs the same suite over the same corpus as
  `conformance.Run` does for a host-side Strategy. The seamtest fake Driver is
  compiled from
  [`nix/fixtures/connector-wasm/seamtest-driver`](../nix/fixtures/connector-wasm/seamtest-driver),
  and `seamtest.Strategy()` loads it as the one Driver every core test runs
  against; no native twin exists. `conformance.RunConnector` also runs
  `conformance.CheckDecodeRaw` when the Connector advertises
  `driver.decodeRaw`: its raw answers must equal the JSON fallback's. Test
  binaries load it under wazero's compiler with a per-user compilation cache
  (`connectorhost.LoadCompiled`), while the launcher stays on the interpreter. The claude Connector (`connectors/claude`)
  is proven the same way by `connector-claude-conformance` in its subflake,
  which sets `SPINDRIFT_DRIVER_CONNECTOR_WASM`.

#### Connector sandbox

Every Connector the Launcher hosts, first-party included, loads into a
sandbox container on every runner family, which the `connector-host` binary
serves over the container's stdio, one session per Connector. There is no
knob: `CONNECTOR_SANDBOX` and the flake option `infra.connector.sandbox` were
removed (issue #7022), and a leftover setting fails preflight like any removed
knob. Each credential-holding Connector gets a sandbox of its own (issue
#7550): the Connector runtime starts one per backend row, lazily on that row's
first load, and reuses it across the row's Targets and reloads. Token
introspection loads the row under the token it inspects, so that load gets a
sandbox of its own too. Driver Connectors, which make no Host call, share one
sandbox. A command that loads no Connector starts none. A process with no
sandbox installed refuses every Connector load with `ErrNoConnectorSandbox`,
never falling back to its own process.

- **The pipe names the speaker.** The Launcher keeps one pipe per sandbox, and
  a frame's Connector is the one that pipe serves. The session id inside a
  frame, which the sandbox process writes, only picks among that pipe's own
  sessions: a frame for a session never opened on its pipe fails the pipe as
  malformed output, so an escaped module cannot speak as a sibling and have
  the sibling's Route table and credential applied to its request. A frame
  for a session that already ended is dropped. A Host call from the shared
  Driver sandbox is refused, since no Driver session holds a Host grant, and a
  network Connector never loads into that sandbox. The Drivers share one pipe,
  so there the session id still picks among the Driver sessions: an escaped
  Driver could feed a sibling Driver's session forged chunks and results, but it
  holds no credential and gets no Host call.

- **Isolation.** The sandbox image is built minimal, holding only
  `connector-host`, and carries no `Env`. On an OCI runtime the Launcher runs
  it as `run -i --rm --name spindrift-connector-sandbox-<owner>-<pid>-<nanos>
  --network=none --pull=never --cap-drop=all --security-opt=no-new-privileges
  --read-only --pids-limit=128 --memory=512m sha256:<id>`: no `-t` (a tty
  would corrupt the frame stream), no env, no host volumes or bind mounts
  (podman adds its default in-memory tmpfs under a read-only root), no
  network. These are fixed, not the Box's knobs, so nothing a Box is
  configured with reaches it. The image is run by its content-addressed ID
  (under nerdctl, the containerd target digest, the one its `run` resolves),
  never its tag, and never pulled: the Launcher loads it from its Nix archive
  when absent, then reads the ID with `image inspect`. An image still missing
  after that fails the start, naming the image, rather than letting the
  runtime fetch whatever answers to the tag.
- **Isolation under bwrap.** There is no image: the Launcher runs `bwrap
  --unshare-all --clearenv --cap-drop ALL --new-session --die-with-parent
  --proc /proc --dev /dev --ro-bind <host> <host> --remount-ro / --seccomp 3
  -- <host>/bin/connector-host`, where `<host>` is the static `connector-host`
  store path from the run document's `CONNECTOR_HOST` (realized from
  `CONNECTOR_HOST_DRV` when absent). Only that one store path is bound, never
  the whole `/nix/store` a Box sees, and the ADR 0054 seccomp filter is
  required: without it the sandbox does not start. The root bwrap builds is a
  tmpfs; `--remount-ro /` makes it read-only once every mount point is in
  place, so the Connector can write nowhere. It runs in its own cgroup, so
  `ListRunning` lists it under its `spindrift-connector-sandbox-` name, with
  the same fixed `pids.max` 128 and `memory.max` 512 MiB caps as above, not
  the Box's knobs. Those caps are best-effort under bwrap, as a Box's are: a
  host that does not delegate a writable cgroup subtree, or one whose
  `pids.max` and `memory.max` stay unwritable (a user systemd scope that does
  not delegate those controllers), warns and starts the sandbox uncapped.
- **Failure.** A sandbox that cannot start fails that load with
  `ErrConnectorSandboxStart`, naming the runner and its stderr, and in a run
  fails the run too; there is no in-process fallback, though the next load
  tries again. On a bwrap host that denies unprivileged user namespaces,
  bwrap exits at once and its message is the stderr named.
- **Restart.** A sandbox whose host died is restarted by the next load, which
  starts the new one at once and closes and reaps the dead one in the
  background, so a host whose `Kill` fails does not block a load. Sessions
  open on the dead one fail and are not moved to the new one. A failed
  restart is a failed start (see **Failure**). A closed sandbox is never
  restarted: a load after the close fails and starts nothing.
- **Lifetime.** A run's sandboxes last no longer than its run; the daemon's
  own sandboxes, which serve its demand probe, last as long as the daemon
  process and restart as above after a crash. On every exit path
  (success, a failed or blocked run, a Launcher error, SIGINT/SIGTERM, the
  shutdown gate, and daemon shutdown with runs in flight, where each daemon
  child is its own run with its own sandboxes) the Launcher closes every
  sandbox the run started, including one whose row failed to load (a restart
  stops the dead one in the background): it closes each one's
  stdin, then calls the runner's `Kill` on its name as the backstop, logging
  `==> stopped Connector sandbox: <name>` once it succeeds.
  A failed `Kill` logs a warning instead and is retried by the next exit step;
  the close also kills every restart's dead sandbox still being reaped, once,
  up front, and waits for those reaps and the current sandbox's own stop only
  until its context ends. The current stop, if still running then, is killed
  once more, and every stop still running gets one short grace, shared, past
  that context to reap: the waits end at most that long after it. A stop
  still running after that is reported still stopping by name and left for the
  **Orphans** sweep. A `Kill` that failed after a reap returned is not
  retried, also left to the sweep.
  The sandbox outlives an interrupted run's settle: the runner starts it in a
  process group of its own, so a terminal Ctrl-C reaches the Launcher but not
  the sandbox, and the close comes only after the settle's tracker writes
  (issue #7302).
- **Orphans.** Only a hard kill of the Launcher or the runtime CLI leaves a
  sandbox running. The sandbox sits outside the terminal's process group, so a
  terminal hangup or group-wide kill does not reach its client directly: a
  Launcher that dies that way closes the sandbox's stdin, and the sandbox
  normally ends on that EOF; the sweep below covers one that does not. The
  next Launcher start (ahead of its token, network and push gates), or a
  daemon's start through its `doctor` preflight (so any `spindrift doctor`
  too), lists running sandboxes by the `spindrift-connector-sandbox-` prefix
  and kills each one
  whose `<owner>` is this Launcher's own and whose `<pid>`, the Launcher that
  started it, is no longer alive, logging `==> reaped orphaned Connector
  sandbox: <name>`. An orphaned sandbox is killed rather than left for
  inspection: it holds no work worth inspecting. `<owner>` is a 12-hex-digit
  digest of the Launcher's identity: on Linux its boot id and pid namespace,
  on macOS its boot session UUID. A sandbox whose `<owner>` differs was
  started by a Launcher in another pid namespace or on another host sharing
  the runtime daemon, and the sweep skips it silently, since its `<pid>`
  means nothing here. A sandbox with no
  owner identity, named by an older Launcher (`<pid>-<nanos>`) or with the
  `unowned` token a Launcher that could not read its identity uses, is
  skipped too, printing `note: skipped Connector sandbox with no owner
  identity (remove it by hand if orphaned): <name>` on each sweep while it
  runs; remove a genuine leftover with `docker rm -f` or `podman rm -f`, or
  under bwrap by killing the processes in its `spindrift-<name>` cgroup. A
  sweep that cannot read its own identity, or runs on a host with none,
  reaps nothing. Box names never match the prefix, so the sweep never
  touches a Box. Under bwrap, `Kill` reaches a sandbox or Box an earlier
  Launcher started through its cgroup, and the same sweep removes a dead
  Launcher's empty leftover sandbox cgroup dirs, logging `==> removed leftover
  Connector sandbox cgroup: <name>`; a cgroup that holds a process is kept, and
  an empty one with no owner identity is noted and left for removal by hand.
- **What stays in-process.** Only the Box's first-party Driver Connectors
  (`driver-exec` loads them in the Box's own process and refuses any other)
  and test binaries, which install the in-process engine from
  `connectorsandboxtest`. The Launcher and the daemon each build one
  Connector runtime per process through the same constructor, which gives the
  runtime a sandbox over the same runner and artifacts as the Launcher's
  children; the daemon's serves its own demand counting. Nothing installs a
  sandbox process-wide: a runtime built without one fails every load with
  `ErrNoConnectorSandbox`. Sandboxes start on a
  Connector's first load, so a command that loads none starts none. Closing
  the runtime records each backend's sandbox totals, so the daemon too may
  append one totals line to the github audit file, only when that file already
  exists. Quickstart can start no sandbox, so it loads no Connector: its
  token scope audit and finish-line doctor are deferred to `spindrift doctor`.
- **Testing.** The `seamtest` podman and bwrap fakes check a sandbox's argv
  against the isolation above, refusing one that weakens it, then exec the real
  `connector-host`. The `RefuseSandbox` field of `PodmanConfig` and
  `BwrapConfig` scripts a start failure. The forge Conformance contracts and
  the Driver Conformance kit run with the host inside each
  (`launcher-go-seam-test`).
- **Escape tests.** WASI already keeps a Connector from files, sockets and
  the environment, so the second layer is tested with a `connector-host` built
  under the `escapeprobe` tag (`.#connector-host-escapeprobe`, and the
  `.#connector-sandbox-image-escapeprobe` image around it). Its test-only
  `spindrift_escape` host module reads or writes a path, dials a socket or
  dumps the environment from the host process, standing in for a wazero
  escape. The integration-tagged tests in `internal/runner/{bwrap,oci}`
  start it in a real sandbox and assert the operator's home, SSH keys,
  runtime control sockets, the rest of `/nix/store`, a write under `/`, every
  network target and every Launcher variable are out of reach, and that an
  undeclared route is refused into the Launcher's audit log; a control in
  `runnertest/escape` proves the same probes succeed unsandboxed. The
  `connector-host-escapeprobe-absent-from-release` check keeps the tag out of
  the Launcher, the daemon, the Box's binaries, the release `connector-host`
  and the release sandbox image.

#### Pinned wazero

The sandbox is only as sound as wazero, so `cmd/launcher/go.mod` pins
`github.com/tetratelabs/wazero` to an exact release `vX.Y.Z`, and the
`wazero-pin-guard` check fails on a pseudo-version, a pre-release, an
indirect-only requirement, or a `replace` or `exclude` that names it.

- **Tracking security releases.** Watch the wazero repository's releases and
  security advisories on GitHub (Watch, Custom, Releases and Security
  alerts), and run `nix run .#govulncheck`. It scans the launcher module's
  dependencies, wazero included, against the Go vulnerability database and
  passes extra flags through (`-show verbose`); it exits 3 when it finds a
  vulnerability your code calls.
- **Why an app, not a check.** The database is a live feed at vuln.go.dev
  that a Nix build cannot reach, and a pinned snapshot would only know what
  was known at the last lock bump.
- **Bumping the pin.** Run `go get github.com/tetratelabs/wazero@vX.Y.Z` then
  `go mod tidy` in `cmd/launcher`, refresh the vendor hashes in
  `lib/build-constants.nix` (each `*VendorHash`: set it to `lib.fakeHash`,
  build, copy the hash Nix reports), and run the gate.
- **Fuzzing the host.** Nine targets in `cmd/launcher/internal/connectorhost`
  cover what the host takes from a guest and what crosses the out-of-process
  pipe; run them after bumping the pin, since wazero decodes and compiles every
  module the host loads.
  `FuzzHandshake`, `FuzzCall` and `FuzzStreamFilterResult` (`fuzz_test.go`) feed
  the handshake result, `connector_call` responses, and the base64 `data` a
  guest stream filter returns (it must decode to exactly those bytes or fail
  with `ErrMalformedOutput`).
  `FuzzLoad` (`load_fuzz_test.go`) feeds arbitrary module bytes through `Load`
  (declared-size pre-scan, compile, instantiate, `_initialize`, handshake) on
  the interpreter; every input must load or fail with `ErrHandshake` or
  `ErrProtocolUnsupported`. Its seeds run in the normal `go test` lane: the
  fixture Connectors from `SPINDRIFT_CONNECTOR_FIXTURES_DIR` plus hand-built
  modules that lie about table, frame, local and vector sizes. To fuzz, run
  `go test ./internal/connectorhost/ -run '^$' -fuzz '^FuzzLoad$' -fuzzminimizetime=0 -parallel=4`
  from `cmd/launcher` with that variable set; keep `-parallel` low on
  many-core hosts.
  `FuzzServe` and `FuzzRemoteReply` (`wire_fuzz_test.go`) fuzz both ends of the
  `connector-host` frame stream. `FuzzServe` feeds the host arbitrary bytes as
  the Launcher's stream: it must end the serve without panicking or hanging, and
  write back only whole frames the Launcher can decode. `FuzzRemoteReply` feeds
  the Launcher arbitrary bytes as a hostile host's reply to a load, handshake or
  call: an answer must pass the output checks, and a failure must name its
  sentinel. Their seeds run in the normal `go test` lane.
  `FuzzSessionsDemux` (`sessions_fuzz_test.go`) feeds the Launcher's session
  layer arbitrary bytes as a hostile host's stream after a valid hello: the demux
  must end, fail the host and leave no open session able to block a read or a
  wait.
  `FuzzHTTPRequest` (`http_request_fuzz_test.go`) feeds `http_request`
  arbitrary bytes as the guest's request, against a stub transport: only an
  `https` request to a Route's host with a method in the fixed set may reach
  it, and an oversized URL or unknown method must be refused without being
  echoed into the error or the audit entry.
  `FuzzDecodeRaw` (`driver_raw_test.go`) checks the raw-line path against the
  JSON path: the answers must match, and a line holding a newline must be
  refused, never split.

### Targeting repos that define their own devShell toolchain

If the Target repos define their own build toolchain in a `flake.nix` devShell,
the Consumer can keep `packages` minimal and let each Target's devShell drive
checks at runtime — one Consumer image serves many differently-toolchained
Target repos.

```nix
{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-parts.url = "github:hercules-ci/flake-parts";
    spindrift.url = "github:jordansmall/spindrift";
  };

  outputs = inputs@{ flake-parts, spindrift, ... }:
    flake-parts.lib.mkFlake { inherit inputs; } {
      systems = [ "aarch64-darwin" "aarch64-linux" "x86_64-linux" ];
      imports = [ spindrift.flakeModules.default ];
      perSystem = _: {
        spindrift = {
          # Minimal toolchain — shared utilities only.
          # The Target repo's own devShell drives the real build/test commands.
          infra.image.packages = p: [ p.git p.gnused ];

          agents.prompt = builtins.readFile ./prompts/issue-prompt.md;

          # infra.nix.inBox is true by default — nix is already in the box,
          # no override needed for the devShell probe to work.
        };
      };
    };
}
```

**How this works.** The Consumer image is built once from the Consumer's locked
nixpkgs and is Target-agnostic: the Target repo's `flake.nix` is never evaluated
at image-build time (ADR 0001, ADR 0002). After the Target repo is cloned inside
the box, `box` probes for a devShell:

1. If `flake.nix` is present in the cloned repo and `nix` is on PATH (it is,
   because `infra.nix.inBox = true` is the default per ADR 0008),
   `box` runs `nix develop ".#<DEV_SHELL_NAME>" --command true` under a
   `DEV_SHELL_PROBE_TIMEOUT`-second timeout (default 300 s, baked from
   `lib/env-schema.nix`).
2. If the probe succeeds, the prefetch hook and the Driver (claude invocation)
   run inside `nix develop ".#<DEV_SHELL_NAME>" --command bash -c ...` so
   the agent operates in the Target's exact pinned environment — tools, env
   vars, and shellHook included. If `nix develop` fails to exec the Driver
   (nix rc ≠ 0 and empty stream), `box` relaunches once in the baked
   env rather than dying. That relaunch logs one line to the box's own
   stderr; it's an in-box observability detail, not itemized here alongside
   the operator-facing behavior.
3. If `flake.nix` is absent, `nix` is unavailable, the probe fails, or the
   timeout fires, the box degrades gracefully to the baked toolchain.

**`infra.nix.inBox` interplay.** The probe requires a working `nix` CLI
inside the box, which `infra.nix.inBox = true` (the default, [ADR
0008](adr/0008-nix-is-a-first-class-default-in-the-box.md)) provides.
Setting `infra.nix.inBox = false` (see [option surface](#option-surface))
produces a lean, nix-free image — there is no in-box `nix`, so the devShell
probe is skipped and only the baked `packages` toolchain is available.
**The devShell pattern requires `infra.nix.inBox = true`.**

**Practical upshot.** Keeping `packages` to a minimal set (`git`, `gh`, and the
like) means the Consumer image stays small and works across Target repos with
different language stacks. The `DEV_SHELL_PROBE_TIMEOUT` guard (default 300 s,
overridable at runtime via env var) ensures a broken or unusually heavy devShell
eval cannot stall the box. See the `nixInBox` [option](#option-surface) and
[ADR 0008](adr/0008-nix-is-a-first-class-default-in-the-box.md) for the full
rationale and the lean-image escape hatch.

---

## Runtime configuration

The target, secrets, and commit identity are set at **dispatch time** — never
baked as Nix options — so one image drives any Target repo without a rebuild
(ADR 0001). Secrets stay **runtime env** (`harness.env` or your shell, never
the flake); every other knob below is a flake `settings.*` value or a
`--flag` (ADR 0020) — the env var column only names the knob: setting one in
the launcher's environment exits 6 (`config-invalid`; `doctor` exits 2;
issue #6623). When you build several Drivers from one flake, each Driver's
apps also read an optional `harness.<driver>.env` after `harness.env`; see
[Several Drivers side by side](#several-drivers-side-by-side).

A secret knob is any knob declared `secret = true` in `lib/env-schema.nix`
or on a backend row in `lib/backends/` — `GH_TOKEN`,
`CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`, `OPENCODE_AUTH_CONTENT`,
each pi Provider key, `JIRA_TOKEN`, and `FORGEJO_TOKEN`,
among others; `spindrift --help --all` lists every one. Every secret knob
can also be sourced from an external command instead of a plaintext value —
**the preferred, highly encouraged way to supply secrets**, since it keeps
live credentials out of any file at rest on the host. Set `<SECRET>_CMD`
(e.g. `GH_TOKEN_CMD="rbw get spindrift-gh-token"`) in `harness.env`, your
shell, or direnv, or pass a one-off `--<secret>-cmd` flag; the mechanism is
tool-agnostic and works with `rbw`, `op`, `pass`, `vault`, or any command
that prints the secret on stdout. The launcher execs the command and
captures its stdout into memory, trimming a trailing newline the same way
`--<secret>-file` does — the secret never touches disk. Resolution
precedence, first non-empty wins:
`--<secret>-cmd` flag > `<SECRET>_CMD` env > `--<secret>-file` flag >
`<SECRET>` direct env > `--secret-cmd`/`SECRET_CMD` template — so a `_CMD`
variant overrides a direct value, and migrating to a vault is a matter of
adding the command, not first removing the old value. Supplying both
`--<secret>-cmd` and `--<secret>-file` for the same secret is a configuration
error. A failing or empty command aborts the launch with a named, value-free
error: the message names the knob and, on a non-zero exit, the exit code,
plus a generic, tool-agnostic remediation hint ("your vault may be locked;
unlock it (e.g. `rbw unlock`) and re-run") — never the command string, its
captured stdout, or its captured stderr. The fetched value is never logged,
baked into the nix store, or written to the launcher input document — only
the command string itself (which reveals a vault item name, not the
secret) may appear in host-side logs. The plaintext direct-value and
`--<secret>-file` forms remain fully supported and are not deprecated;
with this in place, `harness.env` is expected to hold fetch recipes
rather than live credentials. The github row's credential is core's `GH_TOKEN`
and the forgejo row's is core's `FORGEJO_TOKEN`; each resolves through its
`<ENV>_CMD` (`--gh-token-cmd`, `--forgejo-token-cmd`) as any core secret does:
`<ENV>_CMD`, then the plain env var, then the `SECRET_CMD` template. The
template applies only to a row this run reads through: its backend is the
active `CODE_FORGE` or `ISSUE_TRACKER`. An explicit `<ENV>_CMD` runs
regardless. The jira row's credential is core's own `JIRA_TOKEN`, resolved by
the ordinary secret chain above; its paired identity, `JIRA_EMAIL`, is not a
secret and gets no `_CMD` or template resolution. A failing command or template
fails startup naming the env var, not the command. See `spindrift --help --all` for the full
`--<secret>-cmd`/`--<secret>-file` flag list. When the launcher's own stdin
and stderr are both TTYs, an interactive vault unlock prompt passes through
instead of being discarded — see [Secret exposure
model](#secret-exposure-model) for the TTY-gated exception.

One vault under a uniform item-naming scheme (e.g. every item named
`spindrift-<kebab-case-env>`, the convention `harness.env.example` already
documents per secret above) can skip the per-secret repetition: `--secret-cmd`
/ `SECRET_CMD` sets a single templated fetch command, tried as the lowest-
precedence fallback for any secret above that has none of the four forms set.
`{name}` substitutes that secret's env name in kebab case (`GH_TOKEN` ->
`gh-token`), so `SECRET_CMD="rbw get spindrift-{name}"` reproduces every
per-secret `_CMD` example above in one line. A per-secret `<SECRET>_CMD`
(env or flag), file flag, or direct env value still wins over the template.
With one exception (the `opencode` bullet below), the template is attempted
only for a secret this run actually needs — e.g. `JIRA_TOKEN` only when
`ISSUE_TRACKER=jira`, `FORGEJO_TOKEN` only when `CODE_FORGE` or
`ISSUE_TRACKER` is `forgejo` — so an operator who doesn't use those
features never gets an unwanted vault lookup for them.
The active Driver's credential is likewise the only one fetched; a
credential outside the Driver's set is never looked up, so a vault missing
it is never an error. This list mirrors the `credentials` rules on each
Driver row in `lib/drivers/<name>.nix`, and a launcher test fails when
it drifts from them:

- `claude` (also an empty or default `DRIVER`): `CLAUDE_CODE_OAUTH_TOKEN`
  and `ANTHROPIC_API_KEY`, fetched as a unit —
  `CLAUDE_CODE_OAUTH_TOKEN` first, then `ANTHROPIC_API_KEY` only if that
  fetch fails, so an OAuth-only (or API-key-only) vault works; it is an
  error only when both fetches fail.
- `pi`: one Provider credential per `<provider>/` model prefix —
  `ANTHROPIC_API_KEY` (`anthropic/`), `OPENAI_API_KEY` (`openai/`),
  `GEMINI_API_KEY` (`google/`), `OPENROUTER_API_KEY` (`openrouter/`),
  `GROQ_API_KEY` (`groq/`), `XAI_API_KEY` (`xai/`), `MISTRAL_API_KEY`
  (`mistral/`), `DEEPSEEK_API_KEY` (`deepseek/`), `PI_AUTH_CONTENT`
  (`github-copilot/`). A miss is an error only
  when `MODEL` or a per-tier `*_MODEL` (`REVIEW_MODEL`, `WORKER_MODEL`,
  `SCOUT_MODEL`, `FILER_MODEL`) uses that Provider. Like opencode, the
  lookup still runs for each key that has no value (a tier baked into the
  image may select it), a miss for a Provider no tier visibly uses is
  ignored, and a hit is passed into the Box anyway. `PI_MODELS_CONTENT`
  (custom Providers; see [pi Driver: self-hosted
  Providers](#pi-driver-self-hosted-providers)) is not a credential rule:
  it is never required, and a Provider it declares under a name no
  credential rule matches needs no key. Nor is `PI_SETTINGS_CONTENT` (see
  [Lengthening pi's HTTP idle
  timeout](#lengthening-pis-http-idle-timeout)), which is never required.
- `opencode`: `OPENCODE_AUTH_CONTENT`. A miss is an error only when `MODEL`
  or a per-tier `*_MODEL` (`REVIEW_MODEL`, `WORKER_MODEL`, `SCOUT_MODEL`,
  `FILER_MODEL`) is `github-copilot/<model>`. When no tier visibly needs it
  the lookup still runs (a tier baked into the image may select
  github-copilot), a miss is ignored, and a hit is passed into the Box
  anyway; a locked vault on a TTY may prompt for unlock.
  `OPENCODE_PROVIDERS_CONTENT` (self-hosted Providers; see [opencode Driver:
  self-hosted Providers](#opencode-driver-self-hosted-providers)) is not a
  credential rule: it is never required, and `driver-credentials` only
  rejects a value that is not a JSON object.

When a vault's naming isn't uniform, fall back to the per-secret
`<SECRET>_CMD` forms above for the exceptions.

| var                       | default                | meaning                                  |
| ------------------------- | ---------------------- | ---------------------------------------- |
| `REPO_SLUG`               | — (required unless `CODE_FORGE` and `ISSUE_TRACKER` are both `local` and no `ISSUE_ROUTE` is set; baked via `forge.repoSlug`) | target repo, `owner/repo` |
| `GH_TOKEN`                | — (required unless `CODE_FORGE` is `local` or `forgejo`, and `ISSUE_TRACKER` is not `github`) | GitHub token the Launcher uses on the host; never reaches the Box (secret; env only) |
| `GH_TOKEN_REFRESH_FILE`   | — (baked via `forge.ghTokenRefreshFile`) | path the github row's credential source re-reads at each use to stay current past an installation token's ~1h lifetime, so a rotation reaches Connector requests and core git ([Network Connectors](#connector-protocol)) — see [GitHub App installation token](#github-app-installation-token-recommended) |
| `CLAUDE_CODE_OAUTH_TOKEN` | — (one auth required)  | from `claude setup-token` (secret; env only) |
| `ANTHROPIC_API_KEY`       | —                      | alternative to the OAuth token (secret; env only) |
| `GIT_USER_NAME`           | host `git config`; baked via `git.user.name` | commit author name (applied repo-locally inside the Box — see [Hermetic git config](#hermetic-git-config); the `github` Code Forge's host-side Rebase also pins it on its throwaway clone) |
| `GIT_USER_EMAIL`          | host `git config`; baked via `git.user.email` | commit author email (applied repo-locally inside the Box — see [Hermetic git config](#hermetic-git-config); the `github` Code Forge's host-side Rebase also pins it on its throwaway clone) |
| `CODE_FORGE`              | `github` (baked)       | code-landing backend: `github` (open PR, watch CI, merge), `git` (push-only to `CODE_FORGE_REMOTE_URL`; no PR, CI-watch, or merge gate — see [ADR 0013](../docs/adr/0013-issue-tracker-and-code-forge-are-independent-seams.md)), `local` (host-mediated landing onto the Accumulation repo's Integration branch; no PR, CI-watch, or network — see [ADR 0033](../docs/adr/0033-host-mediated-local-code-forge.md)), `forgejo` (open a PR, watch the CI rollup, and merge under `MERGE_MODE` on a Forgejo/Gitea instance through the forgejo Connector, with `FORGEJO_TOKEN` authorizing Connector requests and git — the second full `PRForge` backend beside `github`; see [ADR 0038](../docs/adr/0038-the-forgejo-backend-decision-set.md)), or the name of a registered third-party forge Connector whose row declares the `forge` axis and a `gitRemote` (see [Authoring a Connector](#authoring-a-connector)) |
| `CODE_FORGE_REMOTE_URL`   | — (required when `CODE_FORGE=git`) | plain git remote URL to clone from and push to (self-hosted git, gitea, GitLab-without-MRs, a bare server repo) |
| `CODE_FORGE_ACCUMULATION_REPO_DIR` | `.spindrift/accum.git` under the launcher's working directory when `CODE_FORGE=local` (auto-created and seeded); an explicit value overrides it | host path to the bare Accumulation repo, mounted read-only into the Box and landed into host-side |
| `BOX_FORGE_AND_ISSUE_ACCESS` | `read-only` (baked; issue #6899)   | a third axis, orthogonal to `CODE_FORGE`/`ISSUE_TRACKER` (issue #1914): `read-only` is the only value, and the default: the Launcher host-mediates every write — see [Read-only Box](#read-only-box-box_forge_and_issue_accessread-only). `read-write` was removed in issue #6901 and is rejected at build, dispatch, daemon start and `spindrift doctor` (see [MIGRATING.md](../MIGRATING.md)). The selection is coherence-checked against the selected forge/tracker's registry capability bits at `nix build` (Consumer eval) time (issue #2526) — the selected forge must implement bundle-relay (and host-side draft-PR-create when it has pull requests) and the selected tracker must implement host-posted comments; `local`, `github`, and `forgejo` satisfy both sides of the check today, the plain `git` forge satisfies the forge side by bundle relay alone (issue #6898), and the `jira` tracker satisfies the tracker side (paired with a `github`, `forgejo`, or `git` Code Forge, issues #6355, #6898); a Go startup gate remains only as a backstop for a runtime override past what nix already validated |
| `BOX_FORGE_CREDENTIAL` | unset (baked via `forge.boxForgeCredential`) | REMOVED (issue #6902): every Box holds no forge credential (issue #6900), so there is nothing to opt in or out of. Setting it fails at build and launch; delete it (see [MIGRATING.md](../MIGRATING.md)) |
| `BOX_SIGNAL_CARRIER`     | `socket` (per-run only; not bakeable) | transport for the three mid-run signal channels (comment, PR intent, issue intent) crossing the launcher/Box seam: `socket` (the default — routed over a launcher-owned Signal socket, see [ADR 0052](adr/0052-mid-run-signals-cross-the-seam-over-a-launcher-socket.md) and [Signal socket](#signal-socket-box_signal_carriersocket) below) or `log` (the opt-out — nonce-guarded marker lines in the Box log, as before; stays selectable through the whole 0.22 minor). Unset counts as `socket`, so it fails at launcher startup under `NETWORK_MODE=none`, and when each Dispatch starts under `no-host-loopback` where the transport needs TCP; pass `--box-signal-carrier log` there (the daemon reads `BOX_SIGNAL_CARRIER` from its own environment and forwards it to each child as that flag) |
| `LABEL`                   | `ready-for-agent` (baked) | issues to pick up                     |
| `ISSUE_NUMBER`            | — (empty = discover)   | dispatch only this one issue, bypassing the `LABEL` query (per-run only; not bakeable) |
| `ISSUE_ROUTE`             | — (empty = no narrowing; baked via `issues.route`) | narrows this instance to one slice of its tracker: comma-joined `kind=value` pairs, e.g. `label=orders-api`, or the attrset `{ label = "orders-api"; }` in the flake option (ADR 0075). `local`, `github` and `forgejo` declare `label`, and `jira` declares `label` and `component` (Jira filing sets the route's labels and `fields.components`); no other tracker declares a route kind today, and a kind the tracker has not declared fails evaluation. It narrows the work and research queues, the Daemon demand count, and the findings dedup index, and stamps every issue the instance files; reads of one issue by key (blockers included) and the Box's issue search stay unrouted, as does the reconcile scan of open issues for landings (it reads the whole scope; a foreign issue's landing is simply not found in this repo). Selective dispatch (`spindrift dispatch <n>...`) checks each named issue against the route and confirms an off-route one like an unlabeled one: a prompt naming it on a terminal, a refusal without one unless `--yes`. Turning a route on for an existing instance drops earlier findings filed without the route's label or Component out of the dedup index, so one may be refiled once. A routed Daemon runs each queue's routed query once at startup: a tracker rejection halts it (`config-invalid`, naming the route), and success logs how many issues the route matches, zero included, and it warns, without halting, when the tracker reports that the status `complete` maps to (`JIRA_STATUS_MAPPING`) is in the Done category, since closing on a green PR releases cross-route dependents before the PR merges; a resumed self-update rolls back instead of halting, and a route the tracker does not declare is not probed (the Daemon warns the kind has no Demand source and schedules it from child exits). A set route requires `REPO_SLUG` even on a fully local run (an explicitly empty `repoSlug` fails evaluation), and the routed Box is told that repo as the boundary of its change; a spec needing changes outside it halts through the pre-implement gate as `agent-ambiguous-spec`, with a request to split the ticket into per-repo routed tickets linked as blockers |
| `ISSUE_TRACKER`           | `github` (baked)       | IssueTracker backend: `github`, `local` (private Markdown + YAML frontmatter files — see [Local issue tracker](#local-issue-tracker-issue_trackerlocal)), `jira`, `forgejo` (see [Issue Tracker backends](#issue-tracker-backends)), or the name of a registered third-party tracker Connector (see [Authoring a Connector](#authoring-a-connector)) |
| `LOCAL_ISSUES_DIR`        | `.spindrift/issues` (baked) | directory scanned for issue files when `ISSUE_TRACKER=local`; git-ignored by default |
| `BASE_BRANCH`             | `main` (baked)         | branch to cut from and PR into           |
| `MAX_PARALLEL`            | `3` (baked)            | concurrent containers                    |
| `BRANCH_PREFIX`           | `agent/issue-` (baked) | branch name = prefix + issue number      |
| `IN_PROGRESS_LABEL`       | `agent-in-progress` (baked) | label a dispatched issue is swapped to |
| `FAILED_LABEL`            | `agent-failed` (baked) | label an issue gets when its Box fails or its PR can't merge |
| `COMPLETE_LABEL`          | `agent-complete` (baked) | label the launcher swaps on when CI reaches green (agent is done; the merge is a separate step) |
| `MERGE_MODE`              | `manual` (baked)       | post-green merge policy: `manual` (leave the green PR for a human), `immediate` (rebase-merge on green), `auto` (enqueue the forge's native auto-merge — meaningful on any `PRForge` backend, `github` or `forgejo`; on `github` the repo must have auto-merge enabled, on `forgejo` the repo must allow rebase merges). Under `CODE_FORGE=git`, `manual`/`immediate` map to remote pushes instead (leave the pushed branch / push straight to the target branch); `auto` has no meaning off a `PRForge` backend and fails fast at startup. Under `CODE_FORGE=local`, only `immediate` relays the seam bundle into the Accumulation repo — `manual`/`auto` have no meaning under `local` and fail fast at startup. |
| `MERGE_METHOD`            | `rebase` (baked)       | how the final integration commits land on green: `merge` (merge commit), `squash`, or `rebase`; the `github` and `forgejo` Connectors merge by rebase only and refuse `merge` or `squash` at launch (`github` and `forgejo` Code Forge merge paths only) |
| `SYNC_METHOD`             | `rebase` (baked)       | how a behind branch is brought current before landing: `rebase` (linear history) or `merge` (merge the base in); governs both the preflight-stale-base proactive sync and the reactive on-conflict sync during an immediate merge (`github` Code Forge PR-landing path only; the sync commits as `GIT_USER_NAME`/`GIT_USER_EMAIL`) |
| `MERGE_GUARD_PATHS`       | `.github/**,.forgejo/**,**/CLAUDE.md,**/AGENTS.md,.claude/**,.opencode/**,.pi/**,spindrift-connector-routes.json` (baked) | comma-separated globs; a green PR touching a matched path downgrades to manual regardless of `MERGE_MODE` (`github` and `forgejo` Code Forges only; empty disables — see [Merge guard](#merge-guard)) |
| `MODEL`                   | (baked; see [Default models](#default-models)) | main/coordinator Claude model the in-container agent runs (worker-tier defaults are unaffected) |
| `EFFORT`                  | — (empty, no baked default) | main/coordinator reasoning-effort level, passed straight through to the Driver with no normalization — the value must be valid for the active `DRIVER`: on `claude` it becomes `--effort <level>` (`low`/`medium`/`high`/`xhigh`/`max`), on `opencode` it becomes `--variant <level>` (opencode's cross-provider variant selector), on `pi` it becomes `--thinking <level>` (`off`/`minimal`/`low`/`medium`/`high`/`xhigh`/`max`); unset emits no flag either way, so the Driver's own default effort applies |
| `DRIVER_BASH_TIMEOUT_MS`  | — (empty, no baked default) | per-call Bash timeout in milliseconds (flake option `agents.drivers.<name>.bashTimeoutMs`, issue #4409; the top-level `agents.bashTimeoutMs` is deprecated), exported in the Box under the env var names the active `DRIVER`'s registry entry declares in `bashTimeoutEnv` — on `claude`, `BASH_DEFAULT_TIMEOUT_MS` and `BASH_MAX_TIMEOUT_MS`; on `opencode`, `OPENCODE_EXPERIMENTAL_BASH_DEFAULT_TIMEOUT_MS` (issue #5351), which sets opencode's default, and spindrift's opencode guard plugin caps a longer model-set per-call `timeout` at that same value (issue #5381), and, like Claude Code's maximum, leaves a shorter per-call `timeout` alone; unlike that maximum, the cap holds only while opencode loads the plugin, which it skips with a logged error if the import fails. A Driver declaring none (pi) ignores it. Unset exports nothing, so the Driver keeps its own limits (Claude Code: a 10-minute maximum; opencode: a 2-minute default); a value that is not a positive integer is skipped with a warning in the Box log |
| `SCOUT_MODEL`             | (baked; see [Default models](#default-models)) | scout subagent model tier (empty drops the scout entry from `--agents`); image-time only — a change needs a rebuild, and a dispatch-time value neither retiers nor drops the baked scout. **Deprecated** — superseded by the [`roster`](#subagent-roster) option |
| `REVIEW_MODEL`            | (baked; see [Default models](#default-models)) | reviewer subagent model tier (empty at image time drops the reviewer entry from `--agents`; empty at dispatch sets no override and leaves the baked roster unchanged); the `--agents` reviewer entry is image-time only — a change needs a rebuild, and a dispatch-time value neither retiers, adds, nor drops the `--agents` reviewer entry itself. **Deprecated as an image-time knob** — superseded by the [`roster`](#subagent-roster) option; the dispatch-time override below is not deprecated. The code-owned review pass, not an inline reviewer subagent, consumes the roster reviewer entry: it binds its model from this value (falling back to the coordinator model when unset); only a kind with its own reviewer prompt (the butler) keeps the entry as an inline reviewer subagent. An explicit dispatch-time `--review-model ...` overrides the baked roster value per run, no rebuild needed (issue #3171) — precedence is dispatch-time flag > baked roster reviewer entry > coordinator-model fallback. Under the `pi` Driver a dispatch-time value ending in a `:<level>` suffix also sets the review pass's effort to that level unless `REVIEW_EFFORT` is set (see [The pi Driver](#the-pi-driver)) |
| `REVIEW_EFFORT`           | — (empty, no baked default) | value for the code-owned review pass's own effort argument to the Driver; pass-through only, no normalization, same accepted values as `EFFORT` for the active Driver. Reaches the review pass via the handoff document's `ReviewEffort` field (issue #2975), not a direct flag — `driver-exec assemble-prompt` extracts it from the roster's `reviewer` entry, and `driver-exec` applies it only on the reviewer-role pass (see the code-owned review pass discussion under [In-box orchestrator](#in-box-orchestrator)). Overrides the roster reviewer entry's own effort (`rosterDefaults.reviewer.effort` by default) the same way `REVIEW_MODEL` overrides the reviewer's model — empty means follow the roster, a non-empty value overrides it. Like `REVIEW_MODEL`, an explicit dispatch-time `--review-effort ...` overrides the baked value per run, no rebuild needed (issue #3171) — precedence is dispatch-time flag > baked roster reviewer entry > coordinator fallback; unset or empty at dispatch leaves the baked chain unchanged. Under the `pi` Driver an explicit value also wins over a `:<level>` suffix on a dispatch-time `--review-model` |
| `FILER_MODEL`             | (baked; see [Default models](#default-models)) | filer subagent model tier; empty (default) means the filer is not provisioned — setting a model is the opt-in (recommended: the same model as the `scout` default, see [Default models](#default-models)); see [Filer](#filer). Image-time only — a change needs a rebuild, and a dispatch-time value neither provisions, retiers, nor drops the baked filer. **Deprecated** — superseded by the [`roster`](#subagent-roster) option |
| `WORKER_MODEL`            | (baked; see [Default models](#default-models)) | implement-capable worker subagent model tier (empty drops the worker entry from `--agents`); when set, the implementor runs IMPLEMENT as a coordinator and delegates one slice at a time to it. Image-time only — a change needs a rebuild, and a dispatch-time value neither provisions, retiers, nor drops the baked worker. **Deprecated** — superseded by the [`roster`](#subagent-roster) option |
| `SPINDRIFT_PROMPT_DIR`    | baked prompt store path | host directory mounted over `/agent/prompts` for zero-rebuild prompt iteration; declaratively configurable via the `perSystem.spindrift.agents.promptDir` flake option or `settings`, or hot-overridden at dispatch time via `--prompt-dir` (the env var exits 6 like any knob env var). The knob itself is a versioned surface; the template an override directory replaces is not — see [`VERSIONING.md`](../VERSIONING.md)'s prompt-template carve-out |
| `SPINDRIFT_SKILLS_DIR`    | baked skills store path | hot-override skills at dispatch time with `--skills-dir` (the env var exits 6): mounted to `/operator-skills` and merged over the baked `/agent/skills` set at box startup (not bakeable) |

Every `settings`-baked knob above can be re-pointed at dispatch time with its
`--flag` (see `spindrift --help --all` / `man spindrift`) — except
`SCOUT_MODEL`/`FILER_MODEL`/`WORKER_MODEL`, whose models are baked into the
image's subagent roster and need a rebuild (on an image with no loaded input
document, a dispatch-time value still steers which subagent prompt fragments
render, so they can disagree with the baked roster); a knob env var is not
read and exits 6 (`doctor` exits 2; ADR 0020, issue #6623) — see
[`MIGRATING.md`](../MIGRATING.md) for the flag/settings equivalents. `(baked)` marks knobs whose defaults are baked into the Launcher
input document via `settings`; `(not bakeable)` marks knobs deliberately kept
off the flake surface (secrets, per-run overrides, and dev-iteration host-path
mounts, though the latter are still flags — see the full reference). Commit
identity is **required**: an override wins, else the host's `git config
user.name`/`user.email` is inherited; if neither is set, `spindrift dispatch`
exits rather than committing under an arbitrary identity.

> **`--agents` needs a recent `claude-code`.** Whenever any subagent model
> above (`SCOUT_MODEL`/`REVIEW_MODEL`/`WORKER_MODEL`/… or the [`roster`](#subagent-roster))
> is non-empty — the default — the launcher passes the subagent roster to the
> claude Driver as `--agents <json>`. That flag needs a recent `claude-code`
> — it is present on **2.1.204** (older builds may predate it). A Consumer
> whose `nixpkgs` input pins an older `pkgs.claude-code`
> (the [`default` template](../templates/default/flake.nix) does not `follow`
> spindrift's `nixpkgs`, so its version floats with the Consumer's own pin)
> fails *every* issue with `error: unknown option '--agents'`. The launcher
> classifies that failure as `reason=unsupportedFlag` (not the generic
> `taskFailed`) so the dispatch log names the cause. The fix: bump the
> Consumer's `nixpkgs` input so `pkgs.claude-code` is current, or blank the
> subagent model knobs (`models.scout`/`models.review`, etc., or the `roster`)
> in the Consumer config and rebuild (`spindrift build`) to drop the roster and
> stop emitting `--agents`. Blanking the subagent models at dispatch
> time does not: the roster is baked into the image.

### opencode Driver: github-copilot Provider credential

The opencode Driver's `github-copilot` Provider is OAuth-only (ADR 0009
amendment, issue #260, empirically validated on opencode 1.17.15): there is
no API-key form, and the credential is a single long-lived GitHub OAuth
token (`gho_…`) minted once by opencode's device flow, stored verbatim in
both the `refresh` and `access` fields of opencode's auth store with
`expires: 0`. That device flow is interactive and cannot run headless
inside the Box — the `github-copilot` analogue of `claude setup-token` — so
it is a one-time **host** step:

```sh
opencode auth login -p github-copilot
```

This writes `~/.local/share/opencode/auth.json` on the host, keyed by
Provider. opencode itself never reads that file inside the Box: it loads
its whole auth store from the `OPENCODE_AUTH_CONTENT` env var (parsed by
`Auth.all()` before opencode ever touches `auth.json`), so no file mount is
needed — only the `github-copilot` slice of the store, extracted with:

```sh
OPENCODE_AUTH_CONTENT=$(jq -c '{"github-copilot": .["github-copilot"]}' ~/.local/share/opencode/auth.json)
```

`OPENCODE_AUTH_CONTENT` is a secret knob like `CLAUDE_CODE_OAUTH_TOKEN` above
— set it in `harness.env`, source it from a vault via
`OPENCODE_AUTH_CONTENT_CMD`/`--opencode-auth-content-cmd` (the preferred
route — see [Runtime configuration](#runtime-configuration)), or pass
`--opencode-auth-content-file`; it never belongs on argv, and the launcher
threads it into the Box the same way it does every other secret
(it is in the launcher's shared `OffArgvKeys`, which keeps it in the process
environment under bwrap and passes it as a bare `-e`/`--env` under the OCI
runners).

Point `MODEL` (and any per-tier `*_MODEL`) at a Provider-namespaced model id
to select `github-copilot`, e.g. `--model github-copilot/<model>`. Copilot
serves its own drifting catalog (`claude-sonnet-4`, `claude-opus-4`,
`gpt-4o`, …) that is disjoint from the Anthropic-API model ids and shifts
over time, so obtain a currently-served `<model>` from Copilot's live
catalog — `opencode models`, filtered to the `github-copilot` provider —
rather than copying a literal id that will rot. The launcher's
`validate()` (and `doctor`'s `driver-credentials` row, the same check)
requires `OPENCODE_AUTH_CONTENT` only when `DRIVER=opencode` *and* some
model tier (the knobs `MODEL`, `REVIEW_MODEL`, `WORKER_MODEL`, `SCOUT_MODEL`,
`FILER_MODEL`, each set by its `--<flag>` or setting, never the env var)
carries the `github-copilot/` prefix, so a config that points only a subagent
tier (e.g. `--review-model github-copilot/…`) at the Provider is still caught. A tier baked into the image is invisible to the
launcher, so set the credential whenever *any* selected tier resolves to
`github-copilot`. Under the opencode Driver, the claude
credentials (`CLAUDE_CODE_OAUTH_TOKEN` / `ANTHROPIC_API_KEY`) are not
required at all — the claude Driver and the opencode Driver's
`github-copilot` Provider each own their own credential, and validation
never demands both at once. A self-hosted Provider needs no credential: see
[opencode Driver: self-hosted Providers](#opencode-driver-self-hosted-providers).

A `github-copilot` model id that Copilot no longer serves — an unsupported or
deprecated id — is rejected without a distinct signal: opencode collapses it
into the **same** opaque `{"type":"error",…,"name":"UnknownError"}` /
"Unexpected server error. Check server logs for details." envelope a
missing or expired credential produces, with no "model not found" in the
NDJSON stream. So if a Copilot run fails with that bare envelope, check the
`<model>` against the live catalog above — it is a distinct failure mode from
a missing/expired `OPENCODE_AUTH_CONTENT`, not just an auth problem.

### pi Driver: github-copilot Provider credential

pi's `github-copilot` Provider is OAuth-only, like opencode's. Unlike
opencode, pi has no env-native auth store: it reads credentials only from
`auth.json` in its agent directory. So `PI_AUTH_CONTENT` carries the contents
of a pi `auth.json`, and the Box writes it to `/home/agent/.pi/agent/auth.json`
(mode `0600`) before the Driver runs, through the pi row's `envFiles` (see
[Authoring a new Driver](#authoring-a-new-driver)). The per-issue session mount
takes `.pi/agent/sessions`, so it never shadows the file.

Log in once on a **host**: run `pi`, enter `/login`, and pick GitHub Copilot.
That writes `~/.pi/agent/auth.json`, keyed by Provider. Export only the
`github-copilot` entry:

```sh
PI_AUTH_CONTENT=$(jq -c '{"github-copilot": .["github-copilot"]}' ~/.pi/agent/auth.json)
```

`PI_AUTH_CONTENT` is a secret knob like `OPENCODE_AUTH_CONTENT` above: set it
in `harness.env`, source it with `PI_AUTH_CONTENT_CMD`/`--pi-auth-content-cmd`
(preferred), or pass `--pi-auth-content-file`. It never reaches argv, the
generated config, completions or the `dispatch_start` knobs, and it is in the
Bash scrub list (`agent/credential-vars`). The written file is on the
credential-deny list (`lib/credential-paths.nix`), so the agent's own `read`
and `bash` calls cannot open it. Preflight requires it only when
`DRIVER=pi` and some model tier is `github-copilot/<model>`.

**Why only Copilot OAuth.** pi refreshes an expired OAuth access token itself,
inside the Box, and writes the new tokens back to the Box's `auth.json`. For
Copilot that is harmless: the refresh token is a stable GitHub token that does
not change on refresh, so the host's copy stays valid. A Provider that rotates
its refresh token on every use (Anthropic Pro/Max, ChatGPT subscriptions)
would leave the host holding a spent token after one run. So the pi row's
`authContent.oauthProviders` lists `github-copilot` alone, and preflight's
`driver-credentials` row rejects an OAuth entry for any other Provider, naming
it and its API-key variable where spindrift has one, else calling the
Provider unsupported (for example, `set ANTHROPIC_API_KEY for anthropic
instead`). A ChatGPT-subscription `openai-codex` entry, whose Provider id
differs from the one its API key is under, maps through
`authContent.apiKeyProviders` and gets `set OPENAI_API_KEY for openai
instead`. `api_key` entries in `PI_AUTH_CONTENT` are accepted for any
Provider. Host-side refresh for rotating Providers is a later decision (ADR
0009's pi amendment).

### pi Driver: self-hosted Providers

pi can talk to a self-hosted OpenAI-compatible server (llama.cpp, Ollama, LM
Studio, vLLM) once it knows the Provider. `PI_MODELS_CONTENT` carries the
contents of a pi `models.json`, and the Box writes it to
`/home/agent/.pi/agent/models.json` (mode `0600`) before the Driver runs, the
same `envFiles` path `PI_AUTH_CONTENT` takes. Set it to JSON, never a path:

```sh
PI_MODELS_CONTENT='{"providers":{"llm":{"api":"openai-completions","apiKey":"dummy","baseUrl":"http://192.168.1.50:8080/v1","models":[{"id":"my-model","contextWindow":131072,"input":["text"],"reasoning":true}]}}}'
```

Then name the Provider in a model tier as `<provider>/<model>`, e.g.
`--model llm/my-model` for one dispatch, or
`agents.drivers.pi.models.default = "llm/my-model"` to keep it. The JSON is
operator-controlled host-side content and is never read from the Target repo.
Editing it takes effect on the next dispatch with no image rebuild. Unset,
nothing is written and preflight is unchanged.

A Provider declared here under a name no credential rule matches needs no key
at preflight; one that reuses a known Provider name (`openai`, `openrouter`,
...) still needs that Provider's key. If its `apiKey` is a `$VAR` reference,
pi resolves it only against variables already forwarded into the Box, so the
variable must be one spindrift forwards (for example a pi Provider key). The
endpoint must also be reachable from the Box's network. Under the bwrap
default a server on the spindrift host itself is not (and under
`NETWORK_MODE=none` no server is); one on another LAN host is, but only by IP literal in
`baseUrl`, since the Box has no hosts file and its resolver does not know LAN
hostnames. See [Reaching a local/self-hosted model server under egress
restriction](#reaching-a-localself-hosted-model-server-under-egress-restriction).

`PI_MODELS_CONTENT` is a secret knob because a literal `apiKey` in it is a
credential: set it in `harness.env`, source it with
`PI_MODELS_CONTENT_CMD`/`--pi-models-content-cmd` (preferred), or pass
`--pi-models-content-file`. It never reaches argv, and it is in the Bash scrub
list (`agent/credential-vars`). The written file is on the credential-deny
list (`lib/credential-paths.nix`), so the agent's own `read` and `bash` calls
cannot open it. It has no flake option, since secrets are never baked into
the image.

#### Short-lived Provider tokens

pi reads `models.json` once, at startup, so a token written into
`PI_MODELS_CONTENT` is frozen for the life of the session: one that expires
(a 60-minute token, say) fails a long run with 401s. Carry such a token in
`PI_MODELS_TOKEN` instead and point the Provider's `apiKey` (or a header
value) at the file the launcher keeps it in:

```sh
PI_MODELS_TOKEN_CMD='gcloud auth print-access-token'
PI_MODELS_CONTENT='{"providers":{"llm":{"api":"openai-completions","apiKey":"!cat /credentials/pi-models-token","baseUrl":"https://llm.example.com/v1","models":[{"id":"my-model"}]}}}'
```

pi runs a leading-`!` `apiKey` as a command on every request, uncached, so
each request reads the current file. The launcher writes the token to a
per-process directory under `.spindrift/credentials/` (mode `0755` inside a
`0700` root, so a rootless Box uid can read it and other host users cannot)
and mounts it read-only at `/credentials` in every Box it starts. Each run
also holds an advisory lock on a `run-*.lock` file beside its directory, and
on start the launcher removes any earlier run's directory whose lock is no
longer held, so a token left by a killed or crashed launcher does not stay
on disk. A directory with no lock file (left by a launcher version that
predates run locks) is kept, with a note naming it, for you to remove by
hand. Under the OCI runner a Box can outlive a SIGKILLed launcher, and the
next start removes that Box's `/credentials` directory too; its token
stopped refreshing when the launcher died and expires anyway. If the
filesystem does not support the lock (for example ENOLCK), a
launch with a token set fails rather than run without one. When the token
comes from `PI_MODELS_TOKEN_CMD`/`--pi-models-token-cmd`, the launcher
re-runs the command every 30 minutes and swaps the new value in by rename,
reaching both a later Box and the pi already running. A failed refresh keeps
the last good token, prints a warning that never contains it, and is retried
every 5 minutes, so a 60-minute token gets about five more attempts before
it expires; a success returns to the 30-minute cadence. A literal or
`--pi-models-token-file` value is written once and never refreshed.

`PI_MODELS_TOKEN` never enters the Box environment or argv, and
`/credentials/pi-models-token` is on the credential-deny list, so the agent's
own `read` and `bash` calls cannot open it; pi's own `!cat` is not an agent
tool call and is not blocked.

#### Lengthening pi's HTTP idle timeout

pi aborts a request that receives no bytes for `httpIdleTimeoutMs`
milliseconds (default 300000, five minutes) and reports it as a network
transient. A self-hosted server streams nothing before its first token, so a
long cold prefill (a large prompt on a slow or shared GPU can take a quarter
of an hour) is dropped that way. `PI_SETTINGS_CONTENT` carries the contents of
a pi `settings.json`, and the Box writes it to
`/home/agent/.pi/agent/settings.json` (mode `0600`) before the Driver runs,
the same `envFiles` path as the two knobs above. Set it to JSON, never a path:

```sh
PI_SETTINGS_CONTENT='{"httpIdleTimeoutMs":3600000}'
```

pi validates the file when it loads settings, so a non-numeric
`httpIdleTimeoutMs` makes pi throw at startup. The JSON is operator-controlled
host-side content and is never read from the Target repo. Unset, nothing is
written, preflight is unchanged, and no credential rule applies.

It is sourced like `PI_MODELS_CONTENT`: `harness.env`,
`PI_SETTINGS_CONTENT_CMD`/`--pi-settings-content-cmd`, or
`--pi-settings-content-file`. It never reaches argv, it is in the Bash scrub
list (`agent/credential-vars`), and it has no flake option. Unlike the two
knobs above, the written file is not on the credential-deny list: pi's
`settings.json` carries no credential, so the agent's own `read` and `bash`
calls may open it.

#### Server quirks

Two settings in a model's `models.json` entry fix what some servers do with
pi's requests (both seen on the dogfood's servers, issue #6049):

- **`compat.supportsDeveloperRole: false`.** pi sends its system prompt with
  the `developer` role, which some servers reject. FastFlowLM answers `400
  invalid_value`. With the flag, pi sends a `system` message instead.
- **`thinkingLevelMap`.** pi sends a tier's effort as `reasoning_effort`, and
  what a server does with each value depends on its chat template.
  GLM-5.3-Flash's template reads only `low` and `high`, treats any other
  value as its slowest `max` setting, and cannot turn thinking off. A map such
  as `{"minimal":"low","low":"low","medium":"high","high":"high"}` keeps an
  unpinned or `medium` tier off `max`.

### opencode Driver: self-hosted Providers

opencode can talk to a self-hosted OpenAI-compatible server (llama.cpp,
Ollama, LM Studio, vLLM) once its config declares the Provider.
`OPENCODE_PROVIDERS_CONTENT` carries the value of opencode's `provider` config
key, and the Box merges it under `provider` into the Driver's baked
`OPENCODE_CONFIG_CONTENT` once at start-up, before every pass. Set it to JSON,
never a path:

```sh
OPENCODE_PROVIDERS_CONTENT='{"wadsworth":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://10.0.1.68:8080/v1"},"models":{"glm-5.3-flash":{"limit":{"context":131072,"output":16384}}}}}'
```

Then name the Provider in a model tier as `<provider>/<model>`, e.g. `--model
wadsworth/glm-5.3-flash`, or `agents.drivers.opencode.models.default` to keep
it. The `models` map is hand-listed, with `limit.context` and `limit.output`:
none of Ollama, LM Studio or llama.cpp's server supports model auto-discovery
through the AI SDK. The value must be a JSON object; anything else fails
preflight (the `driver-credentials` row) and, past it, the Box pass with
`OPENCODE_PROVIDERS_CONTENT must be a JSON object`. Editing it takes effect on
the next dispatch with no image rebuild. Unset, `OPENCODE_CONFIG_CONTENT` is
byte-identical to the baked `{"formatter":false,"lsp":false}`.

The merge is the Driver registry's `envMerges` axis (see [Authoring a new
Driver](#authoring-a-new-driver)), not a global `opencode.json`, because
`OPENCODE_CONFIG_CONTENT` is the one source opencode merges after project
config: a Target repo's own `opencode.json` cannot redirect an operator
Provider, and a file under `~/.config/opencode` would lose to it. opencode
deep-merges Providers, so an operator scalar such as `baseURL` wins, but a key
only the project sets (an extra model under the same Provider, say) survives.
That is the same precedence the formatter and LSP pins rely on (see [The
opencode Driver guards Bash and Read through a
plugin](#the-opencode-driver-guards-bash-and-read-through-a-plugin)).

A Provider declared here needs no key at preflight, and a tier that names only
self-hosted Providers needs no `OPENCODE_AUTH_CONTENT`: only a
`github-copilot/<model>` tier does (see [opencode Driver: github-copilot
Provider credential](#opencode-driver-github-copilot-provider-credential)), so
an all-self-hosted roster dispatches with no credential at all. The
`@ai-sdk/openai-compatible` package is bundled with opencode and loads with no
npm registry reachable, which a check proves against the real binary
(`opencode-openai-compatible-bundled`); the Box needs no registry route for it.

The endpoint must be reachable from the Box's network, with the same rules as
for pi: use an IP-literal `baseURL` (the Box has no hosts file and its resolver
does not know LAN hostnames), and note that a server on the spindrift host
itself is unreachable under the bwrap default (and under `NETWORK_MODE=none`
no server is). See [pi Driver: self-hosted
Providers](#pi-driver-self-hosted-providers) and [Reaching a local/self-hosted
model server under egress
restriction](#reaching-a-localself-hosted-model-server-under-egress-restriction).

`OPENCODE_PROVIDERS_CONTENT` is a secret knob because an `options.apiKey` in it
is a credential: set it in `harness.env`, source it with
`OPENCODE_PROVIDERS_CONTENT_CMD`/`--opencode-providers-content-cmd`
(preferred), or pass `--opencode-providers-content-file`. It never reaches
argv, it is in the Bash scrub list (`agent/credential-vars`), and it has no
flake option: the knob is a runtime value precisely so a LAN address stays out
of the flake and the image, and changing it costs no rebuild. Once merged, a
literal `apiKey` also sits in `OPENCODE_CONFIG_CONTENT`, so the scrub list
names that var too and the key never reaches the agent's Bash calls. A server
with no authentication needs none.

### pi on the bwrap runner

`nix run .#dogfood-bwrap-pi` and `nix run .#dogfood-bwrap-pi-daemon` are the
twin of `.#dogfood-bwrap` with the pi Driver and the dogfood pi Roster (issue
#6064; see [Dogfood Consumer config](#dogfood-consumer-config)). They exist
only where the `agent-closure-pi` package does. Running them as a service
takes four things:

- **Secrets go through `harness.env`.** Set `PI_MODELS_CONTENT_CMD` and
  `PI_SETTINGS_CONTENT_CMD` there (see [pi Driver: self-hosted
  Providers](#pi-driver-self-hosted-providers)). The daemon's only operator
  flags are `--input`, `--check-only`, `--restart-in-place` and
  `--feature-branch`, plus an optional kind, so it rejects the
  `--pi-*-content-file` flags.
- **`bwrap` and `pasta` must be on the service unit's `PATH`.** The launcher
  execs both by bare name, and a systemd user manager's default `PATH` has
  neither. Add them to the unit's `Environment=PATH=` line (see
  [Daemon](#daemon), **Service unit**).
- **Use an IP-literal `baseUrl`.** The Box has no `/etc/hosts`, and its
  resolver does not know LAN hostnames.
- **A model server's reachability turns on `NETWORK_MODE`.** Under the default
  `open`, a server on another LAN machine is reachable by IP literal; one on
  the daemon's own host is not. Reaching that one takes `host` mode, which
  gives up the Box's network isolation. Bake it as `infra.network.mode`
  (`defaults.networkMode` in `mkHarness`); a `NETWORK_MODE` line in
  `harness.env` exits 6 (`config-invalid`; `doctor` exits 2). See [Network mode](#network-mode-network_mode) and [Reaching a
  local/self-hosted model server under egress
  restriction](#reaching-a-localself-hosted-model-server-under-egress-restriction).

### opencode on the bwrap runner

`nix run .#dogfood-bwrap-opencode-local` and
`nix run .#dogfood-bwrap-opencode-local-daemon` are the opencode twin of
`.#dogfood-bwrap-pi`, on the same self-hosted Roster (issue #6050): every tier
runs `wadsworth/glm-5.3-flash`, with the same effort pins as pi (see
[Dogfood Consumer config](#dogfood-consumer-config)). They exist so live
primary-mode runs need no Copilot credits, and only where the
`agent-closure-opencode-local` package does. The Copilot opencode runners are
unchanged. Running them as a service takes the same things as pi:

- **Secrets go through `harness.env`.** Set `OPENCODE_PROVIDERS_CONTENT_CMD`
  there (see [opencode Driver: self-hosted
  Providers](#opencode-driver-self-hosted-providers)); the daemon rejects the
  `--opencode-providers-content-file` flag, as it does pi's. No
  `OPENCODE_AUTH_CONTENT` is needed, since no tier is `github-copilot`.
- **`bwrap` and `pasta` must be on the service unit's `PATH`**, and the
  `baseURL` must be an IP literal, with reachability turning on
  `NETWORK_MODE`, exactly as under [pi on the bwrap
  runner](#pi-on-the-bwrap-runner).

### Advanced tuning

These knobs are rarely changed. All except `SPINDRIFT_SKILLS_DIR` and
`ISSUE_NUMBER` can be baked via `settings` (see
[Option surface](#option-surface)); all except the daemon-only knobs below —
every row whose meaning says the launcher itself ignores it — can
additionally be overridden at dispatch time via `--flag` (a knob env var
exits 6, `doctor` exits 2 — ADR 0020, issue #6623). The launcher does
generate a `--flag` for those daemon-only knobs as well, to hold the 1:1
flake-option/flag parity (issue #3567), but never reads the value — passing
one is accepted and silently inert. Set them through `settings` /
`perSystem.spindrift.dispatch.*` instead, which the daemon resolves for
itself. See `lib/env-schema.nix` for the authoritative list. The
`launcher-ignores-doc-consistency` check pins which rows below carry
that clause to the schema's `launcherIgnores` axis, and requires each such
row to also say "(its `--flag` is accepted but inert)" (issue #3855).

| var                    | default | `settings` section | meaning                                                |
| ---------------------- | ------- | ------------------ | ------------------------------------------------------ |
| `MAX_JOBS`             | `0`     | `concurrency`      | caps the wave size (`0` = uncapped); a capped drain resolves blockers per candidate in priority order and stops once the cap is met, while `0`, preview, and selective dispatch resolve the whole blocker graph first |
| `CONTINUOUS_DISPATCH`  | `` (off) | `concurrency`     | **deprecated**, superseded by [Daemon](#daemon) (issue #3547) — opt-in slot-refill dispatch mode: refills each freed slot from a live re-discovery, gated by the freshness probe before every launch; exits with a new documented code when the probe finds the loaded image or the loaded host launcher stale (see the [exit-code table](#dispatch-exit-codes)) |
| `DAEMON_APP`           | `.#`    | — (post-freeze; no legacy alias — set `dispatch.daemonApp`) | flake app attribute the daemon re-invokes for each child Dispatch, pinned to the fetched revision — the Consumer's own CLI app, e.g. `.#` or `.#dogfood-bwrap`; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `DAEMON_AWAKE_WINDOW`  | `` (always awake) | — (post-freeze; no legacy alias — set `dispatch.daemonAwakeWindow`) | daily local-time span the daemon may start a new Box in, `HH:MM-HH:MM IANA-zone` (e.g. `22:00-06:00 Europe/London`); gates only starting a Box, not one already running; the zone is explicit and never inherited from the host; read by the daemon, and by `spindrift butler` for the zone its daily budgets reset in — see [Daemon](#daemon) |
| `DAEMON_SELF_APP`      | `.#daemon` | — (post-freeze; no legacy alias — set `dispatch.daemonSelfApp`) | flake app attribute of the daemon itself, evaluated at each fetched tip to notice its own build changed and halt — distinct from `DAEMON_APP`, the child Dispatch app; a Consumer that re-exports the daemon under another top-level attribute (e.g. spindrift's own `.#dogfood-bwrap-daemon`) must set this to match, or the check would evaluate a different harness's daemon and report a permanent, spurious change; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `RESEARCH_RESERVATION` | `1`     | — (post-freeze; no legacy alias — set `dispatch.researchReservation`) | the count of running research Dispatches below which a starting daemon slot tries research before work — an ordering preference that never preempts a running child or holds a slot open; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `DAEMON_IDLE_FLOOR`    | `5m`    | — (post-freeze; no legacy alias — set `dispatch.daemonIdleFloor`) | the jam gate's first wait: when a tracker-probed kind (dispatch, research) has open issues but none dispatchable, the wait before the daemon's first re-check, which is also the poll slice size while riding out the jam; each further consecutive check doubles the wait up to `DAEMON_IDLE_CAP`, and a kind whose child keeps exiting 3 then waits `DAEMON_IDLE_CAP` between checks; a kind with no tracker Demand probe (a tracker kind whose knobs the daemon can't read) is exit-driven and uses this as its whole no-work backoff instead; the butler sleeps until its next Chore is due (the next_due its last not-due child reported) and uses this only as the fallback backoff when that child reports none (a Chore held by a claim with no recorded claimant has no instant that lifts it, so it reports none and, when it is the only not-due Chore, the butler falls back too); a Go time.ParseDuration string, validated by the daemon at startup, which refuses to start on a bad value; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `DAEMON_IDLE_CAP`      | `30m`   | — (post-freeze; no legacy alias — set `dispatch.daemonIdleCap`) | ceiling the jam gate's doubling wait reaches, starting from `DAEMON_IDLE_FLOOR`, for a tracker-probed kind (dispatch, research); for an exit-driven kind (a tracker kind whose knobs the daemon can't read) it is the ceiling of the whole per-kind no-work backoff, and the butler's ceiling when a not-due child reports no next_due; a Go time.ParseDuration string, validated by the daemon at startup, which refuses to start if the cap is below the floor; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `DAEMON_PROBE_INTERVAL` | `` (per-tracker defaults) | — (post-freeze; no legacy alias — set `dispatch.daemonProbeInterval`) | overrides every tracker's default Demand probe interval, the pause between the daemon's cheap ready-issue counts that start slots from tracker demand (blank keeps the per-tracker defaults: each tracker adapter declares its own, local 20s, forgejo 3m, github 60s, jira 5m); an override must be at least 1s; a Go time.ParseDuration string, validated by the daemon at startup, which refuses to start on a bad value; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `DAEMON_FAILURE_BACKOFF` | `1m`  | — (post-freeze; no legacy alias — set `dispatch.daemonFailureBackoff`) | wait a slot backs off for after an unclassified child failure before refilling itself; a Go time.ParseDuration string, validated by the daemon at startup, which refuses to start on a bad value; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `DAEMON_BREAKER_THRESHOLD` | `5` | — (post-freeze; no legacy alias — set `dispatch.daemonBreakerThreshold`) | pool-wide unclassified failures within `DAEMON_BREAKER_WINDOW` that trip the circuit breaker and halt the whole daemon; validated by the daemon at startup, which refuses to start on a non-positive value; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `DAEMON_BREAKER_WINDOW` | `15m`  | — (post-freeze; no legacy alias — set `dispatch.daemonBreakerWindow`) | trailing window the circuit breaker counts `DAEMON_BREAKER_THRESHOLD` unclassified failures within; a Go time.ParseDuration string, validated by the daemon at startup, which refuses to start on a bad value; read by the daemon only, the launcher itself ignores it (its `--flag` is accepted but inert) — see [Daemon](#daemon) |
| `MAX_FIX_ATTEMPTS`     | `3`     | `selfHealing`      | fix-box passes when CI is genuinely red before `agent-failed` (`0` disables self-healing) |
| `MAX_REBASE_ATTEMPTS`  | `3`     | `selfHealing`      | rebase-and-retry passes when a green PR conflicts with the base after a sibling merge (`0` disables rebase retries); also caps the opt-in [Stale-base preflight](#stale-base-preflight)'s rebase budget |
| `MAX_RECOVER_ATTEMPTS` | `3`     | — (post-freeze; no legacy alias — set `dispatch.retry.maxRecover`) | queue-mode `spindrift recover` (no issue number) attempts per agent-failed issue and outbox bundle before it gives up with one comment; between attempts the issue waits `TRANSIENT_BACKOFF_SECS` times its attempt count; a hand-run `spindrift recover <n>` ignores the bound |
| `MAX_BUDGET_TOKENS`    | `0`     | `selfHealing`      | cumulative tokens (every pass and every retried attempt within it) before stopping self-heal short of `MAX_FIX_ATTEMPTS` (`0` disables the token budget cap); also forwarded into the Box, where the orchestrator's own review loop applies the same threshold to its own fresh, Box-local sum (implement/fix/review passes plus dispatched workers in *this* Box only, not the host's cross-Box figure) to commit to a terminal land pass instead of a further BLOCK-triggered review round |
| `MAX_BUDGET_USD`       | `0`     | `selfHealing`      | cumulative cost in USD (every pass and every retried attempt within it) before stopping self-heal short of `MAX_FIX_ATTEMPTS` (`0` disables the cost budget cap); quote fractional values in flake settings, e.g. `"4.44"`; also forwarded into the Box for the orchestrator's own review-loop budget cap, same as `MAX_BUDGET_TOKENS` (same threshold, same fresh-per-Box sum, not the host's own cross-Box one) |
| `MARKER_FORMAT_RETRIES` | `2`    | — (post-freeze; no legacy alias — set `dispatch.markers.formatRetries`) | caps formatting-only retries per marker: the Driver's session is resumed with a nudge when the `SPINDRIFT_OUTCOME` line was rejected or missing, and the review pass's `VERDICT` line is restated (a fresh reviewer invocation whose prompt carries the review's final message, not a resumed session) only when that final text carried a rejected verdict line (a missing verdict is never restated); `0` disables the retries, so a rejected or missing outcome line goes straight to the backstop and a rejected verdict line to the no-verdict terminal land; forwarded into the Box, where `box`'s outcome nudge and the orchestrator read the same cap |
| `PREFLIGHT_STALE_BASE` | `` (off) | `selfHealing`    | opt-in: proactively rebase a green-but-behind PR (no conflict) and re-green it before merging — see [Stale-base preflight](#stale-base-preflight); off by default merges a green-but-behind PR as-is |
| `MERGE_POLL_INTERVAL`  | `30`    | `branches`         | seconds between CI-status polls in the merge gate. Not a rate-limit lever: the gate issues one strictly-serialized, single-point GraphQL query at a time, only while a PR is actively mid-landing, bounded by `MERGE_POLL_TIMEOUT` — it never bursts. The cadence-sensitive poller is the *continuous refill* ticker (runs for the launcher's whole lifetime and bursts outside its ticker) — slow that in a rate-limit sweep, not this knob. The interval is also reused as four fixed-call-count delays (the `SUCCESS` confirm re-poll, the `3 ×` check-registration window, the merge-blocked-by-checks retry, and the fix-pass no-op confirm), so raising it stretches every landing for zero rate-limit benefit (issue #3249) |
| `MERGE_POLL_TIMEOUT`   | `3600`  | `branches`         | seconds to wait for CI green before abandoning the merge — at the default, a merge that rides out the full deadline can outlive an installation token's ~1h lifetime when `GH_TOKEN_REFRESH_FILE` is unset (see [GitHub App installation token](#github-app-installation-token-recommended)) |
| `OVERLAP_GATE`         | `defer` | `concurrency`      | declared `## Touches` overlap policy: `defer` (hold a Dispatchable issue whose declared touch-set intersects an in-progress issue's, retrying once the collider completes) or `off` (disable the check — see [Declared touch-set overlap](#declared-touch-set-overlap)) |
| `TRANSIENT_RETRY_MAX`  | `3`     | `selfHealing`      | retries for transient box exits (529/network backoff; consecutive 429 holds); also bounds the retries of a host-side bundle relay for a read-only Box (issue #4649) and of the host-side draft PR create after it (issue #5146); once the `status=ready` landing relay or a fix-pass relay exhausts them the issue parks `agent-failed` (issues #4651, #6074), while the conflict-resolve relay never parks |
| `TRANSIENT_BACKOFF_SECS` | `30`  | `selfHealing`      | base linear backoff per transient retry; also the backoff between host-side bundle relay retries for a read-only Box (issue #4649) and between draft PR create retries (issue #5146) |
| `HOLD_JITTER_SECS`     | `5`     | `selfHealing`      | jitter added to a 429 hold-until-reset before re-dispatch |
| `DEV_SHELL_NAME`       | `default` | `sandbox`        | which devShell to enter; set `ci` to use a lean headless shell distinct from the interactive `default` |
| `DEV_SHELL_PROBE_TIMEOUT` | `300` | `sandbox`        | seconds before the in-box devShell probe is abandoned for the baked toolchain |
| `MEMORY_LIMIT`         | `5g`    | `sandbox`          | memory cap: hard `--memory` cap under OCI; under bwrap, a per-Box cgroup v2 `memory.max` when the host delegates a writable cgroup subtree, else best-effort — warns and proceeds uncapped rather than refusing to launch (ADR 0042); empty disables |
| `PIDS_LIMIT`           | `2048`  | `sandbox`          | process-count cap: hard `--pids-limit` cap under OCI; under bwrap, a per-Box cgroup v2 `pids.max` when the host delegates a writable cgroup subtree, else best-effort — warns and proceeds uncapped rather than refusing to launch (ADR 0042); empty disables |
| `NETWORK_MODE`         | `open`  | — (post-freeze; no legacy alias — set `infra.network.mode`) | Box network posture: `open` (default; isolates bwrap into its own netns behind a hardened pasta helper — working egress, host loopback blocked, issue #2666 — OCI unchanged, no isolation there), `host` (bwrap-only opt-out restoring the pre-#2666 shared-host-netns behavior; no-op on OCI), `no-host-loopback` (keep egress, deny host-loopback on podman; inert-but-correct on docker/nerdctl, same as `open` there — unsupported on `runtime=bwrap`, eval error), `none` (fully offline — documented test-only, a Driver can't reach its Provider) — see [Network mode](#network-mode-network_mode) |
| `PODMAN_NETWORK`       | —       | `sandbox`          | raw `--network` escape hatch for podman run; mutually exclusive with `NETWORK_MODE` at eval time |
| `BWRAP_UNSHARE_NET`    | —       | `sandbox`          | raw `--unshare-net` escape hatch for bwrap, now pasta-backed (issue #2666); redundant with the isolate-by-default posture unless paired with `NETWORK_MODE=host`, which nix eval already rejects; mutually exclusive with `NETWORK_MODE` at eval time |

The Box's own long-lived Go programs (`box`, `driver-exec`, `orchestrator`)
bound `GOMAXPROCS` to 2 in-process, so their OS threads stay well inside
`PIDS_LIMIT`; a positive `GOMAXPROCS` in the Box environment wins, and the
bound is never exported, so the agent, hooks, and `go` commands size
themselves from their own environment.

`MEMORY_LIMIT`/`PIDS_LIMIT` degrading without cgroup delegation (above) no
longer costs `is-running`, `list-running`, and `reap` their visibility:
under bwrap those resolve a Box through the same per-Box cgroup v2
subtree, but that subtree — and the `ErrAlreadyRunning` collision guard
alongside it — survives
whenever a delegated cgroup directory can be created at all; an
unwritable `pids.max`/`memory.max` degrades only that one cap, not the
whole cgroup (ADR 0042). They report "nothing running" only when no
directory can be created at either place the launcher would put one: the
delegation anchor the walk resolves, or — where no ancestor qualifies —
the launcher's own cgroup. That is a host with no unified cgroup v2 mount
(a cgroup v1/hybrid host), a wholly read-only cgroup filesystem, or, the
commoner case, a filesystem writable to root but with no directory on the
launcher's own cgroup path writable by the user it runs as (a
non-delegated, non-systemd host). A writable ancestor whose
`cgroup.subtree_control` lacks a controller a configured limit needs is
not a valid anchor, so it does not rescue visibility on such a host.

#### Network mode (`NETWORK_MODE`)

`NETWORK_MODE` (`perSystem.spindrift.infra.network.mode`) is the primary
network-posture knob — one of `open`, `host`, `no-host-loopback`, or `none`,
rendered into the right per-runtime flag by the launcher:

- **`open`** (default) — bwrap isolates into its own network namespace
  behind a hardened pasta helper (`pasta -t none -T none -u none -U none
  --no-map-gw`, ADR 0042) configured with `--config-net` so the namespace
  gets an address and default route: general egress works, host loopback
  is blocked — podman-rootless parity (issue #2666). OCI runtimes are
  unchanged: no `--network` flag, so the runtime's own default network
  (podman/docker/nerdctl bridge, general egress, no host-loopback
  isolation) applies.
- **`host`** — bwrap-only documented opt-out. Deliberately restores the
  pre-#2666 behavior of sharing the host's network namespace as-is (no
  pasta helper, host loopback reachable). Has no OCI rendering — falls
  through to the same no-`--network`-flag default `open` already renders
  there, a harmless no-op, not an eval error.
- **`no-host-loopback`** — keeps internet egress while denying
  host-loopback, **on podman**: renders `--network=pasta` (no `--map-gw`),
  which genuinely denies host-loopback by default. **On docker/nerdctl**
  this mode currently renders `--network=bridge` — but `bridge` is
  docker's/nerdctl's own *default* network, byte-identical to what `open`
  already renders there (no `--network` flag at all falls back to the same
  default bridge). Docker's/nerdctl's default bridge does **not** deny
  host-loopback: a host service bound to `0.0.0.0` stays reachable from
  inside the container via the bridge gateway IP (e.g. `172.17.0.1`, or
  `host.docker.internal` where wired), regardless of this mode. So on
  docker/nerdctl, `no-host-loopback` is currently an inert-but-correct
  render — right backend syntax, no stronger isolation than `open` — not
  yet a functional guarantee; podman is the runtime this mode's guarantee
  actually holds on today.
  **Unsupported on `runtime=bwrap`**: since issue #2666, bwrap's default
  `open` posture already isolates the network namespace via pasta with host
  loopback blocked, so `no-host-loopback` would render byte-identical to
  `open` there — a distinct choice with no distinct effect, which would
  mislead a Consumer into thinking they get something `open` doesn't
  already give them. It stays rejected: a Consumer flake combining
  `NETWORK_MODE=no-host-loopback` with `runtime=bwrap` fails at `nix eval`,
  and a runtime `NETWORK_MODE` override fails the launch gate, with one
  message naming the modes the runner family supports — use `open` instead.
  Each family's supported modes are the `networkModes` list on its row in
  `lib/runners/`.
- **`none`** — fully offline. Renders `--network=none` on OCI runtimes and
  bare `--unshare-net` on bwrap (no pasta helper — the one mode that skips
  it). This is **documented test-only**: a Driver cannot reach its own
  Provider (the Anthropic API, GitHub Copilot, etc.) under `none`, so it's
  only useful for tests that don't need a live model call or a
  network-dependent assertion — not a real dispatch configuration.

Setting both `NETWORK_MODE` and a raw knob (`PODMAN_NETWORK` /
`BWRAP_UNSHARE_NET`, i.e. `infra.network.podman` / `infra.network.bwrapUnshare`)
on the same Consumer flake is an eval error — there is no precedence rule
between them, pick one.

On the pasta chain (`open`), a bwrap Box's run does not wait on pasta
forever. The launcher watches pasta's `/proc` children for the Box command
and, once it has stayed absent for 5s of checks (or none shows up within 60s
of pasta starting, as when it exits before the first check) while pasta is
still running (the passt SIGCHLD race, issue #7884), prints a warning, kills
pasta, and fails the run with an error saying pasta lost the Box's exit
status; run a patched or newer passt. A check that finds the command, or cannot
tell, restarts the 5s. On a kernel without `CONFIG_PROC_CHILDREN` or `NSpid`
in `/proc/<pid>/status` (or a non-Linux host) the watcher cannot tell and the
wait stays unbounded.

#### Reaching a local/self-hosted model server under egress restriction

A local/self-hosted Provider (opencode's is declared through
[`OPENCODE_PROVIDERS_CONTENT`](#opencode-driver-self-hosted-providers), pi's
through [`PI_MODELS_CONTENT`](#pi-driver-self-hosted-providers), and both meet
the same netns rules) — Ollama, LM Studio, or a llama.cpp server (Tier 5; [ADR
0009](adr/0009-agent-cli-is-a-pluggable-driver.md)'s issue-#269 amendment) —
is an OpenAI-compatible endpoint on the host loopback or LAN
(`http://localhost:11434/v1`, `http://127.0.0.1:1234/v1`,
`http://127.0.0.1:8080/v1`, or `http://192.168.1.50:8080/v1` on another
host). Whether the Box can reach it turns on
[`NETWORK_MODE`](#network-mode-network_mode) (or, on a Consumer that still
sets a raw knob instead, `PODMAN_NETWORK`/`BWRAP_UNSHARE_NET`), and the two
runners differ:

- **`open` (default), OCI — already reachable, unchanged.** The OCI
  runtime's own default bridge permits general egress, so a
  host-loopback/LAN model server is reachable with no extra wiring.
  Selecting a local Provider opens nothing new; the reachability is already
  latent. This did not change with issue #2666.
- **`open` (default), bwrap — same-host server blocked, LAN host reachable by
  IP (issues #2666, #6049).** As of issue #2666, `open` isolates bwrap into
  its own network namespace behind a hardened pasta helper, which blocks host
  loopback by design (the whole point of the issue). pasta also copies the
  host's own address into the namespace and `--no-map-gw` leaves no route
  back to the host, so a model server on the spindrift host itself, by
  loopback or by that address, is **not** reachable under the default. A server on *another* LAN host is reachable by
  IP literal (verified in issue #6049); its LAN hostname does not resolve,
  because bwrap builds `/etc` from an empty directory (no hosts file) and
  `resolv.conf` names pasta's DNS forwarder, which only answers names the
  host's upstream resolver serves. Put the IP literal in `baseUrl`. To
  deliberately reopen the same-host case, pass `--network-mode host` (or set
  `infra.network.mode` to `host`) — the documented bwrap-only opt-out that
  restores the pre-#2666 shared-host-netns behavior — at the cost of losing
  the isolation this issue adds for the whole Box, not just the model-server
  path.
- **`no-host-loopback`, podman — reopen it with the raw escape hatch.**
  `NETWORK_MODE=no-host-loopback` renders plain `--network=pasta`, which
  denies host-loopback. For a backend that needs both restricted egress
  *and* a reopened host-loopback hole, drop down to the raw
  `infra.network.podman` setting (`--podman-network` at dispatch) instead —
  it's passed verbatim to `--network` and accepts a compound value
  `network.mode` can't express, such as `pasta:--map-gw` or
  `slirp4netns:allow_host_loopback=true`. (Leave `infra.network.mode` unset
  when you use it: the two settings are mutually exclusive at `nix eval`,
  where even an explicit `open` beside the raw knob throws.)
  Plain-default host-loopback reach is rootless-podman-version/
  `containers.conf`-dependent — verify it against your podman rather than
  assume it.
- **`no-host-loopback`, bwrap — unsupported, rejected at eval.** This is the
  exact cell `NETWORK_MODE=no-host-loopback` formally rejects at `nix eval`
  when `runtime=bwrap` (see [Network mode](#network-mode-network_mode)):
  since issue #2666, `open` already isolates bwrap the same way
  `no-host-loopback` would (pasta-backed, egress works, host loopback
  blocked), so the distinct choice has no distinct rendering to reject into.
  A same-host local Provider is reachable under neither `open` nor
  `no-host-loopback` on bwrap; reopen it with `--network-mode host` (or
  `infra.network.mode` set to `host`) instead (see the `open`, bwrap bullet
  above), which also reopens general
  host-loopback/LAN reachability, not just for a local Provider.

Reopening host loopback under a restricted-egress config is a deliberate
weakening of that posture — treat it as an explicit opt-in, never something a
Provider selection implies silently.

#### Syscall filter

Every bwrap Box runs under a compiled BPF seccomp filter attached via
bwrap's own `--seccomp FD` flag ([ADR 0054](adr/0054-bwrap-boxes-run-under-a-compiled-syscall-denylist.md),
issue #2670). It is unconditional — no `settings` toggle, no env knob — and
built at nix eval time from `lib/seccomp.nix`.

The filter is a curated **denylist**, not a podman-style full allowlist: it
denies exactly the following syscalls (`SCMP_ACT_ERRNO(EPERM)`) and allows
everything else —

`acct`, `add_key`, `bpf`, `clock_adjtime`, `clock_settime`, `create_module`,
`delete_module`, `finit_module`, `fsconfig`, `fsmount`, `fsopen`, `fspick`,
`get_kernel_syms`, `init_module`, `ioperm`, `iopl`, `kexec_file_load`,
`kexec_load`, `keyctl`, `lookup_dcookie`, `mount`, `mount_setattr`,
`move_mount`, `nfsservctl`, `open_by_handle_at`, `open_tree`,
`perf_event_open`, `pivot_root`, `process_vm_readv`, `process_vm_writev`,
`ptrace`, `query_module`, `reboot`, `request_key`, `settimeofday`, `stime`,
`swapoff`, `swapon`, `syslog`, `umount2`, `ustat`, `vm86`, `vm86old`.

A denylist is deliberately the opposite risk profile from podman's own
allowlist default: enumerating every syscall an arbitrary Driver's or
Consumer's toolchain might legitimately need is unverifiable, and a false
negative in an allowlist silently breaks a Dispatch outright. A denylist can
only ever be too narrow — a documented gap to close later, not an outage.

**Known limitations.** `clone`, `unshare`, `setns`, and `personality` are
**not** denied, even though podman's own default profile applies nuanced,
argument-based restrictions to some of them — bare `clone(2)` backs ordinary
thread creation everywhere, and scoping a deny to just the dangerous flag/
value combinations needs argument-aware BPF rules this cut does not attempt.
The filter also covers the compat ABIs (i386 and x32 on x86_64, AArch32 on
aarch64) with the same denylist as the native one, so 32-bit processes are
filtered rather than killed. The list names the compat-only aliases (`umount`,
`clock_settime64`, `clock_adjtime64`) so those cannot slip past it. Only a
truly foreign architecture hits libseccomp's kill default.

**Failure posture.** If the compiled filter file is missing or unreadable,
the launcher warns and proceeds without it rather than refusing to launch
the Box — the same degrade-don't-lie precedent ADR 0042 already applies to
missing cgroup delegation: the filter is defense-in-depth on top of bwrap's
existing namespace/mount isolation, not the sandbox's sole isolation
mechanism.

### Claude Code output caps

Unlike every knob above, `BASH_MAX_OUTPUT_LENGTH` and `MAX_MCP_OUTPUT_TOKENS`
are fixed constants baked straight into the image's `config.Env` by
`lib/image.nix` — Claude Code's own output-cap knobs, not a spindrift
`settings.*` surface: there is no spindrift `--flag` for either, only the
container runtime's own `-e`/`--env` override of a baked `config.Env` entry,
same as any other OCI image env var (issue #1987).

Only `BASH_MAX_OUTPUT_LENGTH` is derived, from `lib/output-caps.nix`'s single
`bashMaxOutputLength` attribute: the research-verdict prompt budget reads it,
`nix/checks/image.nix` reads it to cross-check its own hand-typed pin, and the
docs check below greps this section's prose against it — and a second reader
is what earns a constant the hoist (issue #3669). `MAX_MCP_OUTPUT_TOKENS` has
no second reader, so despite the plural file name it stays hand-typed as a
literal beside the derived line in `lib/image.nix`, and that is the file to
edit to change it.

Cost of a dispatch run is ~99% cache-read, and cache-read scales with
context size times turn count: every token in the conversation is re-read on
every later turn. The bulk of that context is verbose tool output (`nix
build`, `nix flake check`, `go test`, `git log`) accumulating inline. Claude
Code's documented behavior past `BASH_MAX_OUTPUT_LENGTH` chars is to write a
Bash command's full output to a file in the session directory and hand the
model back only a path plus a short preview, with nothing lost on disk — but
the stock default (30,000 chars / 25,000 tokens) is high enough that it
rarely engages. The Box lowers both knobs so that early truncation kicks in
at all:

- `BASH_MAX_OUTPUT_LENGTH=8192` — bash tool output past 8 KB stops reaching
  the model whole: the documented spillover above if the client behaves as
  documented, a hard cut on a dispatch run (see below). High enough that a
  short `git log`/`git status` still returns inline, low enough to catch the
  `nix build`/`go test` firehoses this ticket's cost data (see #1987) flags
  as the dominant cache-read cost.
- `MAX_MCP_OUTPUT_TOKENS=2000` — the documented file-plus-preview spillover
  described above, applied to MCP tool output rather than bash, not an error,
  once a result exceeds the threshold (a server-declared
  `anthropic/maxResultSizeChars` tool still overrides this per-tool). Spindrift
  has no MCP server configured today, so there's no live traffic to size this
  against; picked deliberately far below the 25,000-token default since a
  future MCP addition should default to file-based inspection for a large
  result rather than growing the transcript, with headroom to raise it
  per-server via the annotation above if a legitimate large-result tool shows
  up.

**What a `--output-format stream-json` run actually records is a hard cut,
not a spillover.** On a Box log — verified on issue #3605's — the
`tool_use_result.stdout` of an overflowing Bash call is exactly 8192
characters long and ends mid-token, with no spill-file path and no
truncation notice of any kind. Whether the interactive client behaves as
documented above is untested here; what a dispatch run gets is the cut.
That matters beyond cost, because some Bash results are load-bearing rather
than merely informative: under the `log` Signal carrier (the opt-out;
`socket` is the default), every host-relay control signal —
`SPINDRIFT_PR_INTENT`, `SPINDRIFT_ISSUE_INTENT`, `SPINDRIFT_COMMENT` —
rides back to the launcher as a base64 line the host parses out of the
echoed output, so the cap is each one's size limit too. The `socket`
carrier, the default, moves all three channels off the log entirely (see
[Signal socket](#signal-socket-box_signal_carriersocket) below), so the
cap is not their size limit there at all. On the `log` carrier, the
intent lines stay well under it in practice; the research verdict is the
one that does not, since a read-only research Box hands a whole comment
body back on a single `SPINDRIFT_COMMENT` line, so it is the case this
budget text is written for — 8192 characters less the 51 the marker and
nonce take, leaving 8141 characters of base64 and 6105 bytes of Markdown
before encoding (issue #3669). Every `log`-carrier verdict fragment that
carries a `SPINDRIFT_COMMENT` line states that budget, and two checks in
`nix/checks/prompts.nix` derive the numbers — the fragments' via
`research-verdict-comment-line-fragments-state-carrier-and-payload-budget`
and this paragraph's via
`research-verdict-budget-numbers-in-reference-docs-match-the-baked-cap` —
from `lib/output-caps.nix`, so neither can drift from the baked cap.

Both are asserted directly on the built image's `config.Env` by
`nix/checks/image.nix`'s `output-cap-env-marker` check, the same
way `nix-store-writable-env-marker` verifies `NIX_STORE_WRITABLE` above.
That check pins both values by hand: it does not read
`BASH_MAX_OUTPUT_LENGTH` from `lib/output-caps.nix`, so it stays an
independent assertion about the *built* image rather than a restatement
of `lib/image.nix`'s own import. That pin is instead cross-checked
against `lib/output-caps.nix` at eval time, so drift throws instead of
the check passing on a stale number.

Under the `log` Signal carrier, the `-e` override above is a runtime knob
only: it changes what the Box's Bash tool cuts, not what the fragments
say, so overriding `BASH_MAX_OUTPUT_LENGTH` leaves them quoting the
build's numbers. A lowered cap can also move the cut onto a payload
length that *is* a multiple of four, where a truncated payload decodes
cleanly and half a verdict posts as though it were whole. Changing
the cap therefore means editing `lib/output-caps.nix` and rebuilding,
which re-derives the numbers above and re-asserts that invariant in
`nix/checks/prompts.nix` — and also updating `output-cap-env-marker`'s
hand-typed pin in `nix/checks/image.nix` to match, which the eval-time
throw above forces rather than leaving to be remembered.

### Bash command-output interceptor

The output caps above only engage once a command's output crosses the
threshold, and what they leave is the start of the output — the wrong end
for a build error. Issue #1988 adds a uniform, error-oriented interceptor
on top: a PreToolUse/PostToolUse hook pair, baked
into the image alongside `reject-background-bash.sh` and the other hooks
described in [Self-inflicted secret reads are denied per
Driver](#self-inflicted-secret-reads-are-denied-per-driver), that applies
to *every* Bash call, not just the ones that overflow, and hands back a **tail**
of the output rather than a head — build/test failures sit near the end.

- **`agent/bash-output-tee.sh`** (`PreToolUse`, `Bash` matcher) rewrites
  every Bash call, via the same `hookSpecificOutput.updatedInput` mechanism
  `env-credential-scrub.sh` uses, to wrap the original command in a group
  that tees its combined stdout+stderr to a per-command log file under
  `/tmp/spindrift-bash-output/`, then re-exits with the original command's
  own status (captured via `PIPESTATUS` before `tee`'s own exit status would
  otherwise shadow it) — both back to Claude Code and into a `<log>.exit`
  sidecar file for the PostToolUse hook to read. The log directory lives
  under `/tmp`, so it doesn't outlive the Box container itself; a single
  run's total log volume is bounded by however many Bash calls that run
  makes, not by anything longer-lived.
- **`agent/bash-output-summary.sh`** (`PostToolUse`, `Bash` matcher) recovers
  the log path by parsing the `} 2>&1 | tee -- "<path>"` line out of
  `tool_input.command` (the two hooks are separate processes with no shared
  state, so the rewritten command text is the only channel between them) —
  anchored on that full line, and on the last match, so a user command that
  happens to contain its own `tee -- "..."` text can't be mistaken for the
  wrapper's own marker. A log under the inline bound (default 4096 bytes) is
  left untouched — no needless round-trip to read a file back for output
  that already fits. Past the bound, the hook replaces the tool result via
  `hookSpecificOutput.updatedToolOutput` with the exit code, the log file
  path, and the last N bytes of the log — the full output stays on disk the
  whole time; the agent greps/reads the file directly for anything the tail
  doesn't cover.

One other PreToolUse hook already shares the `Bash` matcher and rewrites
`tool_input` independently (`env-credential-scrub.sh`; `credential-deny.sh`
only ever denies, it never rewrites). Claude Code does not document how
multiple hooks' `updatedInput` responses for the same call compose when more
than one rewrites it, so rather than risk `env-credential-scrub.sh`'s own
credential `unset` rewrite silently losing to
this one, `bash-output-tee.sh` duplicates that same `unset` as the first line
inside its own wrapped command — redundant if both hooks' rewrites do compose,
but correct either way.

Under the `opencode` Driver the [guard
plugin](#the-opencode-driver-guards-bash-and-read-through-a-plugin) runs the same two
scripts, so the tail bound (`BASH_OUTPUT_SUMMARY_TAIL_BYTES`) is the same.

### Declared touch-set overlap

An issue body may declare the paths it expects to change in a `## Touches`
section — a bullet list of path globs, parsed the same way regardless of
`ISSUE_TRACKER` (unlike dependency edges, where the `jira` adapter resolves
native issue links and the `github` adapter prefers its own native
issue-dependencies relationships, both falling back to `## Blocked by` prose
only where applicable — see [Issue Tracker backends](#issue-tracker-backends)):

```markdown
## Touches

- lib/env-schema.nix
- cmd/launcher/*.go
```

With the overlap gate at `defer` (the default), dispatch holds a Dispatchable
issue whose declared touch-set intersects the touch-set of any currently
`agent-in-progress` issue (its declared `## Touches` plus the files changed in
its open PR), retrying once the colliding issue completes. An issue with no
`## Touches` section, or one whose touches never intersect an in-progress
issue's, dispatches immediately — the gate only ever delays dispatch, it never
fails an issue. A claimed issue (`spindrift dispatch
--issue-number`, as `agent-dispatch.yml` runs it) has already left the
Dispatchable label, so instead of holding it the launcher writes the
blocked-claim marker naming the collider and the workflow releases it to
`ready-for-agent` for a human re-trigger. Advise-only kinds (research, butler)
skip the gate. Pass `--overlap-gate off` (or set `dispatch.overlapGate` to
`off`) to disable the check entirely.

This bounds wasted work from parallel issues that rewrite the same generated
surface (schema-derived artifacts, a shared config file) and collide
repeatedly at rebase time — the same drift-bounding spirit as the [Merge
guard](#merge-guard), making no adversary-proofing claims: a `## Touches`
section is declared by whoever files the issue, not verified against the
diff it eventually produces.

The gate only compares a candidate against issues already `agent-in-progress`
— two Dispatchable issues in the same batch with overlapping declared
touches, neither yet in progress when the check runs, still dispatch
together.

**Inferred touch-sets (v2, `PRForge` backends).** A declared `## Touches`
section only bounds what its author thought to write down. On a `PRForge`
backend (`github` or `forgejo`), the gate augments each in-progress issue's
declared touch-set with the actual changed files of its open PR (fetched once
per wave, alongside the declared touches), so a candidate still holds against
files the in-progress issue never declared. An in-progress issue with no open
PR yet contributes only its declared touch-set — no error, no over-blocking.
Off a `PRForge` backend (`git` or `local`), and for any in-progress issue
whose PR-file fetch fails, the gate falls back to declared-only behavior
exactly as above. Conversely, a failed fetch of an in-progress issue's own
declared touches (e.g. a transient `gh issue view` error) falls back to its
open PR's changed files only, printing a diagnostic naming the issue so the
gap is visible rather than silent — the check itself never errors.

---

## How a run works

### Runtime flow

```
spindrift dispatch   (the nix-built Go launcher, host-side)
  └─ gh issue list --label ready-for-agent        (find the work)
     └─ for each issue, up to MAX_PARALLEL at once:
        podman run  spindrift:latest               (disposable box)
          └─ /agent/entrypoint.sh   (generated shim: nix preambles, then exec box)
             └─ box  (cmd/launcher/box)
                ├─ git clone <REPO_SLUG>  +  git checkout -b agent/issue-N
                ├─ run PREFETCH (optional cache warm-up)
                ├─ assemble the prompt/--agents JSON into the handoff
                ├─ orchestrator                (N passes, the first Driver run onward)
                │  └─ driver-exec × N, one fresh Driver session per pass,
                │     │  seeded from a run-state handoff file — see [In-box
                │     │  orchestrator](#in-box-orchestrator)
                │     └─ claude -p "<prompts/issue-prompt.md>" --dangerously-skip-permissions
                └─ then the outcome and PR-intent nudges, outcome backstop,
                   already-resolved demotion, lockfile scan, bundle-out —
                   and exit with the run's code
                (inside a Driver pass itself:)
                implement → check → commit → push → self-review (reviewer subagent)
                   → open PR as a draft
                   → print  SPINDRIFT_OUTCOME issue=N landing=<url> status=ready
        │
        └─ back on the host, the launcher runs the MERGE GATE for that issue:
           ├─ poll CI on the PR head until green (or red, or timeout)
           ├─ green → flip the PR out of draft (a flip that keeps failing
           │          settles agent-failed, reason mark-ready-failed), apply
           │          MERGE_MODE, then swap issue to agent-complete once the
           │          landing path settles:
           │           manual    → leave the green PR for a human (default)
           │           immediate → rebase-merge the PR now (rebase-retry and
           │                       an agent conflict-resolve box keep the
           │                       issue agent-in-progress until this settles)
           │           auto      → enqueue the forge's native auto-merge
           ├─ red   → capture each failing check's name, state + summary/
           │          description (best-effort), then dispatch fix boxes (up
           │          to MAX_FIX_ATTEMPTS, each driving prompts/fix-prompt.md
           │          instead of issue-prompt.md — the branch is already
           │          checked out and CI_FAILURE_SUMMARY names the failing
           │          checks, so the box skips SCOUT and re-implementation,
           │          reads those checks' logs, and goes straight to
           │          check/fix/commit/push), then re-gate
           ├─ stale base, no conflict (immediate) → merge as-is by default;
           │                                        only when PREFLIGHT_STALE_BASE
           │                                        is on, preflight-rebase and
           │                                        re-wait for green first
           │                                        (up to MAX_REBASE_ATTEMPTS)
           ├─ merge conflict (immediate) → flip the PR back to draft (a
           │                               visible not-mergeable signal),
           │                               rebase the PR (up to
           │                               MAX_REBASE_ATTEMPTS), and once the
           │                               resolved head re-reaches green,
           │                               flip it back to ready before the
           │                               retried merge — a failed flip back
           │                               to ready settles agent-failed like
           │                               the draft-out-at-green flip above;
           │                               a rebase that cannot force-push
           │                               restores ready first (issue #7224)
           └─ post an aggregate usage/cost comment to the issue
```

Before assembling the prompt, the launcher reads the subject issue's body
plus its last-10-comment snapshot host-side (comments a maintainer has
minimized on GitHub are dropped first, and each drop is logged to the
host's stderr) and forwards it into the Box as the `ISSUE_TEXT` env var
(issue #3445) — the Box never fetches its own subject issue from the
tracker any more. `promptassembly` renders it into a
fenced `# ISSUE TEXT` section (a short preamble marking it authoritative and
untrusted, then the text itself inside a CommonMark-safe fence) and appends
that section to the assembled prompt and to the review prompt, after
everything else; it is also available as the `${ISSUE_TEXT}` substitution
var in any template, fragment, or agent prompt file that references it
directly (only `scout-prompt.md` does, since the scout is the one subagent
prompt assembled outside that automatic append). The host-side text is
capped at `forge.maxIssueTextBytes` (64KB); a truncated thread ends with an
explicit `[truncated: ...]` marker line rather than being silently cut.
`ISSUE_TEXT` travels through the runner process's own environment, never on
its argv — a bare `-e ISSUE_TEXT` under OCI, no `--setenv` under bwrap at all
— the same route credentials take (`OffArgvKeys`), since a command line is
world-readable via `ps`/`/proc` for the Box's whole lifetime while a process
environment is owner-readable only (issue #3470).

The split is deliberate: the **Box** owns implementing the issue and opening the
PR, but the **launcher** (host-side, the Go binary) owns the CI-green decision,
the merge, and the terminal label swap — a Box cannot approve or merge its own
PR, and keeping merge authority outside the throwaway container is what makes
branch protection meaningful. `agent-complete` marks the landing path settled
— CI is green **and** `MERGE_MODE` has run its course (merged, auto-merge
enqueued, handed off, or merge-blocked-with-note) — so the label never claims
"nothing left to do" while a rebase-retry or conflict-resolve box might still
be running. **Which of those outcomes happened is the `MERGE_MODE` policy**,
decoupled so the same run can land PRs automatically or hand green PRs to a
human reviewer. The
Box's last line is a machine-readable `SPINDRIFT_OUTCOME` line (grammar in
`cmd/launcher/internal/outcome`) that tells the launcher which PR to gate.

The harness never touches the Target repo's working tree on your host — it all
happens through fresh clones inside containers — so it can drive **any** GitHub
repo you point `REPO_SLUG` at. `Closes #N` in the PR description closes the issue
when the PR merges — by the launcher (`immediate`), by GitHub (`auto`), or by a
human (`manual`).

**`CODE_FORGE=git`** (push-only, [ADR 0013](../docs/adr/0013-issue-tracker-and-code-forge-are-independent-seams.md))
replaces everything from *open PR* onward: the Box returns its branch as a
bundle, prints `SPINDRIFT_OUTCOME ... landing=agent/issue-N status=ready`, and
the launcher pushes the branch to `CODE_FORGE_REMOTE_URL` —
no PR, no CI-watch. The launcher skips the CI-poll entirely (there is
nothing to poll) and swaps the issue straight to `agent-complete`, then
applies `MERGE_MODE` as a plain push: `manual` leaves the branch as pushed,
`immediate` merges it onto the target branch. `auto` has no meaning off
a `PRForge` backend and is rejected at startup.

`immediate`'s merge-and-push to `CODE_FORGE_REMOTE_URL` runs on the
**launcher host** (a throwaway local clone, not inside a Box), reusing
`GIT_USER_NAME`/`GIT_USER_EMAIL` as the merge commit's identity. The host
needs its own push credentials for that remote (e.g. an SSH key or
credential helper covering `CODE_FORGE_REMOTE_URL`) — separate from the
launcher's `GH_TOKEN`, which only covers the Issue Tracker. A push auth failure
surfaces as a `merge-blocked` comment on the issue, not a crash.
Userinfo on an http(s) `CODE_FORGE_REMOTE_URL` (`oauth2:<token>@`, or a
bare `<token>@`) also works: the launcher splits it off and runs every
host-side git call against the bare URL, handing git the credential
through an environment-only credential helper, so the token reaches no
argv, no clone's `remote.origin.url`, and no error text (issue #6860).
That helper answers only for the exact repository URL, path included,
so git never asks it for the credential of an LFS endpoint, another
repository on the same host, or the target of a redirect. For that
URL git also does not follow a redirect at all, so a renamed or
transferred repository fails with an error naming the configured
Target repo: update the configured URL (issue #7466).
Userinfo replaces any ambient credential helper for that call, so a URL
whose password lives in a helper should carry no userinfo (put the
username in the helper's config instead). The Forgejo backend's host-side
git calls authenticate with `FORGEJO_TOKEN` the same way, read at each git
use from the row's credential source so a refreshed token reaches the next
push.

Under `BOX_FORGE_AND_ISSUE_ACCESS=read-only` the same `git` forge is
host-mediated (issue #6898): the Box holds no credential for
`CODE_FORGE_REMOTE_URL`, and only the host ever uses it, with the host
credential above. Before each Pass the launcher clones every branch of the
remote into a bare mirror under `.spindrift/mirror-*/repo.git` (re-seeded
every Pass, removed when the launcher exits) and mounts it read-only at
`/repo`. Like a credentials directory, each mirror directory holds a lock on
a `mirror-*.lock` file beside it, so the next start removes a mirror that a
killed or crashed launcher left behind, and notes one with no lock file
instead. The Box clones that
mirror, with no userinfo in its
`CODE_FORGE_REMOTE_URL` (the launcher strips it). The Box commits, writes
`seam.bundle` to the outbox, and prints `landing=agent/issue-N
status=ready`; the launcher clones the remote, imports the bundle, and
force-pushes the agent branch, then applies `MERGE_MODE` exactly as above
(`immediate` pushes it onto the target branch, `manual` leaves it). There is
no PR to open, so `git` is bundle-relay-capable but not `outboxRelayCapable`,
and the daemon's `recover` kind stays off for it. A `GH_TOKEN` is optional here when the Issue
Tracker is not GitHub, since the Box has no other credential to carry. See
[Read-only Box](#read-only-box-box_forge_and_issue_accessread-only).

### In-box orchestrator

`box` hands the assembled prompt, the handoff and the Driver's session flags
to `orchestrator` (`cmd/launcher/orchestrator`) — a second in-box Go binary,
built the same hermetic way as the launcher itself ([ADR
0007](adr/0007-runtime-logic-is-a-nix-built-go-binary.md)) — which loops
`driver-exec` for as many passes as the implementor's own review verdicts and
two numeric caps call for
([ADR 0035](adr/0035-the-in-box-orchestrator-loop-is-a-go-program-above-driver-exec-not-entrypoint-prose.md)).
It is the only path: the `ORCHESTRATOR_ENABLED` switch and the direct
single-pass `driver-exec` path were removed in issue #4291;
[MIGRATING.md](../MIGRATING.md) covers the upgrade path, though a leftover
setting no longer fails preflight now that its removal window has closed
(issue #7853). The generated shim `entrypoint.sh` `exec`s
`box` (`cmd/launcher/box`) before anything else runs; `box` clones the Target
repo (issue #4302), recovers the branch and assembles the prompt/`--agents`
handoff, then runs the first Driver pass (issue #4293) and owns the outcome
and PR-intent nudges, the outcome backstop, demotion, the lockfile scan and
bundle-out (issue #4292).
`box`'s seam test pins the orchestrator invocation it makes — argv, session
flags and environment — to goldens captured from the bash path
(`cmd/launcher/box/testdata/driver-invocation/`), so a later phase move cannot
change what the Driver sees without a visible diff.

Each pass after the first runs the Driver **sessionless** (no `--resume`,
ever) — only the very first pass carries the box's initial session pin
verbatim — so continuity across passes comes from a compact run-state
artifact, not a growing transcript:

- **Run-state handoff.** A JSON file (`/tmp/run-state.json` by default,
  outside the repo like `/tmp/brief.md`) records the last reviewer verdict,
  the reviewer's own findings text, the scout-brief path (`--scout-brief-path`,
  default `/tmp/brief.md`), the most recent pass's own pass-summary path
  (`--pass-summary-path`, default `/tmp/pass-summary.md`), the most recent
  fix pass's own dispositions path (`--dispositions-path`, default
  `/tmp/dispositions.md`, issue #2550), the append-only decisions log path
  (`--decisions-path`, default `/tmp/decisions.md`, issue #2695), and the
  reviewed-commit anchor (`ReviewedCommitAnchor`, issue #2551) — the repo
  workdir's own `HEAD` commit SHA, recorded via one `git rev-parse HEAD`
  invocation right after each review pass completes. That recording is
  best-effort: an `os.Getwd` or `git` failure, or `git` output that doesn't
  look like a real commit SHA once trimmed, just logs to stderr and leaves
  the anchor at whatever a prior review pass already recorded (or empty, on
  the first pass), never errors the run. It also carries dispatch-internal
  bookkeeping unrelated to any seeded prompt: the done/remaining slice lists
  (`DoneSlices`/`RemainingSlices`). Each pass reads it before running and writes it back after, through
  a temp-file-then-rename so a mid-write kill can never leave a half-written
  file behind. A missing or corrupt file degrades to a cold start, never an
  error.
- **Seeded prompts.** Before any pass whose run-state carries prior data (in
  practice every pass after the first, though a warm-started state file would
  seed pass 1 too), the orchestrator appends a "Run-state handoff" section —
  last verdict, reviewer findings, scout-brief path, pass-summary path,
  decisions log — to the original prompt, so a fresh implementor pass knows
  where a prior pass left off without reading its transcript. This order
  matters because prompt caching matches on a byte prefix: a per-pass block
  kept as a suffix leaves the template body cacheable across passes (issue
  #3445).
- **Round-N review-prompt seeding.** A round-N (N>1) review pass gets its own,
  narrower seeded section instead, also appended after the original prompt:
  its own prior verdict message plus the append-only dispositions log's
  content, both verbatim, framed as claims to verify against the diff —
  nothing else from the implementor (no pass summary, no scout brief, no
  worker findings) reaches this prompt. Round 1's review prompt is always
  unseeded. A missing dispositions log degrades to seeding the prior verdict
  alone, never an error.
- **Delta focus.** When the run state's reviewed-commit anchor looks like a
  real git commit SHA (7 to 64 lowercase hex characters, covering both a
  SHA-1 and a SHA-256 repo), the same round-N review prompt also gets a
  "### Delta focus" section naming the range since that anchor — `git diff
  <anchor>..HEAD` and `git log <anchor>..HEAD --oneline` — as where to
  concentrate the hunt (issue #2551). The full branch diff stays available
  throughout; this narrows where the reviewer spends its attention, never
  what it's allowed to see, and territory outside that range (assumed
  already covered by the prior review pass) is re-examined only where a new
  commit actually touches it. The section also requires the reviewer to
  re-skim the FULL diff's shape end to end before it may issue APPROVE,
  regardless of the delta focus above — delta review must never
  narrow final approval's own coverage. A missing or invalid-looking anchor
  omits the section entirely, degrading to the unchanged full-review prompt,
  never an error.
- **Dispositions log.** Each fix pass's own fresh `--dispositions-path` file
  is appended, one "## Round N" section at a time, to a per-run,
  append-only log (`DispositionsLogPath`) — an earlier round's won't-fix
  entry is never dropped or collapsed just because a later
  round wrote its own dispositions file, so a round-N reviewer sees every
  disposition decided so far. This stays safe only because each entry is a
  terse reference (a commit SHA, a `file:line`, an issue number) rather than
  restated diff/file/transcript content: a round whose mean estimated
  tokens-per-entry, or whose total estimated tokens across every entry,
  exceeds a fixed ceiling is flagged loudly (a `run_state_error` op with
  `phase: dispositions_budget`) as a tripwire for an entry restating
  content instead of referencing it — the total check is what actually
  catches a pasted diff hunk or file excerpt, many individually-short
  lines that would keep the mean check alone from ever tripping — never a
  budget the agent is meant to trim into.
- **Decisions log.** Each implement/fix pass's own fresh `--decisions-path`
  file (default `/tmp/decisions.md`) is appended, one "## Round N" section at
  a time, to a per-run, append-only log (`DecisionsLogPath`) — the same
  append-only shape, reference-only contract, and token-budget tripwire
  (flagged as a `run_state_error` op with `phase: decisions_budget`) as the
  dispositions log above. Unlike the dispositions log, which seeds only the
  round-N *review* prompt, the decisions log seeds every *implement/fix*
  pass's prompt (pass N>1). A missing or unreadable decisions log degrades to
  an unseeded prompt, never an error.
- **Code-owned caps.** `--max-review-rounds`/`--max-slices` are
  `driver-exec assemble-prompt`'s own flags (issue #2975): assemble-prompt
  folds them straight into the handoff document's `Caps.MaxReviewRounds`/
  `Caps.MaxSlices` fields, and the orchestrator reads them off the loaded
  handoff rather than taking either as its own flag — neither `orchestrator`
  nor plain `driver-exec` declares a `-max-review-rounds`/`-max-slices` flag
  of its own any more. `--max-review-rounds` (default 3) caps additional
  passes a `BLOCK` verdict may trigger; `--max-slices` (default 9) caps the
  implement/fix/review invocation count regardless of verdict; either set to
  `0` disables that cap. Every `driver-exec` invocation this loop makes —
  implement, fix, review, and the terminal land pass alike — increments the
  same pass counter, but `--max-slices` only bounds the passes that precede
  the cap firing: the case fires once that counter reaches `--max-slices`,
  and rather than stopping there it commits the run to one further pass
  beyond the cap — the terminal land pass (issue #2457) — so a run whose
  `--max-slices` cap fires makes `--max-slices + 1` total `driver-exec`
  invocations, not `--max-slices`. `--max-review-rounds` tracks a separate
  `reviewRounds` counter that only increments when a review pass's verdict is
  `BLOCK`. On the legacy single loop, any pass whose log carries a terminal
  `SPINDRIFT_OUTCOME` line stops the loop the instant it ends —
  unconditionally, ahead of either cap. With the code-owned review pass
  enabled (the default), a review pass's outcome line is never consulted, and
  an implement, fix, or land pass's outcome line stops the loop ahead of
  either cap, save one case (issue #5972): a `status=ready` an implement or
  fix pass prints before a review pass has returned `APPROVE` is premature, so
  the loop follows it with a review pass, or with the terminal land pass once
  `--max-slices` has fired.

  Because both counters advance over the same pass sequence,
  `--max-review-rounds` can only actually reach `N` rounds — rather than
  being silently shadowed by `--max-slices` firing first — if `--max-slices`
  is large enough, and the minimum depends on which driver loop is running.
  With the code-owned review pass enabled (the handoff's `ReviewPromptFile`
  field non-empty, the default — see below), implement and review are
  separate `driver-exec` invocations, so the minimum is `2N + 3`: 1 initial
  implement pass + (`N`+1) review passes + `N` fix passes + 1 terminal land
  pass. Without a review pass (the legacy single-loop path, reached only
  when `ReviewPromptFile` is empty), each pass folds its own review in
  inline instead of splitting implement/review into separate invocations,
  so the minimum is one less than half: `N + 2`. When the handoff's
  `AdvisoryReviewer` field is set (the butler, whose
  inline reviewer only advises), the legacy loop reads no verdict at all: a
  pass without an outcome stops with "no verdict", `--max-review-rounds`
  never fires, and the cap-pair warning is skipped (issue #3925). The
  shipped defaults sit exactly at the review-pass loop's minimum for
  `N=3`: `--max-slices=9` is `2*3+3`. When both caps are non-zero and `--max-slices` falls below
  whichever minimum applies, the orchestrator surfaces the incoherence as a
  warning printed to stderr naming the minimum `--max-slices` the given
  `--max-review-rounds` needs — the run still proceeds, with
  `--max-slices` shadowing `--max-review-rounds` exactly as it would have
  gone unwarned before.

  A third cap, `--max-budget-tokens`/`--max-budget-usd` — also
  `assemble-prompt`'s own flags now, folded into `Caps.MaxBudgetTokens`/
  `Caps.MaxBudgetUSD` the same way as the two caps above (issue #2694; both
  default `0`, disabled) — bounds the review-pass loop's own review-round
  decision by cumulative spend instead of a pass or round count: once
  cumulative token or USD usage across every pass *this Box has run so far*
  (implement, fix, and review passes alike, plus any dispatched worker's
  own spend) would meet or exceed the configured cap, a further
  `BLOCK`-triggered review round instead commits the run to one terminal
  land pass, the same terminal-land mechanism `--max-review-rounds`/
  `--max-slices` already use. This sum is fresh per Box invocation, not the
  host launcher's own cross-Box `selfHealGate` figure (`dispatch.
  CumulativeUsage`, which sums every attempt's log across the whole issue,
  including a prior fix-pass Box) — a run whose implementor loop spans
  several fix-pass Boxes gets a fresh budget in each one, not one shared
  total. Either dimension alone can trip it; a negative or malformed value
  degrades to `0` (disabled) rather than erroring, mirroring the host
  launcher's own tolerance for the identical `MAX_BUDGET_TOKENS`/
  `MAX_BUDGET_USD` env vars (`NonnegInt`/`NonnegFloat` in `internal/inputdoc`). The CLI wrappers
  that parse the raw strings — `box`'s and `driver-exec assemble-prompt`'s own
  `--max-budget-tokens`/`--max-budget-usd` flags — degrade a malformed value
  silently, the same as the host launcher: neither has an operator-facing
  diagnostics channel to log to. Only `orchestrator`'s own defense-in-depth
  clamp against an already-loaded handoff's typed (`int`/`float64`) `Caps.MaxBudgetTokens`/`Caps.MaxBudgetUSD`
  fields — reachable only via a hand-edited or otherwise corrupted handoff
  file, since every producer already rejects a negative value before writing
  one — logs one stderr line naming the degraded value, since the Box has no
  other channel back to an operator. Unlike
  `--max-review-rounds`/`--max-slices` — both consulted by the
  legacy single-loop path too — `--max-budget-tokens`/`--max-budget-usd` is
  consulted only by the code-owned review pass's own decision: the legacy
  loop (`ReviewPromptFile` empty) still receives the same `Caps.MaxBudgetTokens`/
  `Caps.MaxBudgetUSD` values off the handoff but never reads them, so a run
  on that path spends past a configured budget cap with no warning at all.
  Forwarded from the same `MAX_BUDGET_TOKENS`/
  `MAX_BUDGET_USD` knobs the [Advanced tuning](#advanced-tuning) table's
  `selfHealing` group already documents — see that table for the
  operator-facing env var/`settings` surface.

**Code-owned review pass (issue #2037).** The review pass is enabled whenever
the handoff document's `ReviewPromptFile` field is non-empty (issue #2975):
`box` sets it (as does the `driver-exec assemble-prompt` verb, via its
`--review-prompt-output` flag) to the path it wrote the rendered
`review-prompt.md` text to, and only when that pass's `Assemble` call
actually rendered one. `box` always asks for the file, in its one
assembly call, regardless of research/`FIX_PASS`.
The real gate lives inside `Assemble` itself: `Result.ReviewPromptText` is
populated only when this is a fresh-work (not advise-only) dispatch and
`FixPass == 0`, so the file is always requested but the one named is only
ever non-empty under those conditions — there is no sub-knob: every such
dispatch drives the review pass. The orchestrator itself takes no
review-prompt flag of its own; it reads `ReviewPromptFile` straight off the
loaded handoff, the same way `driver-exec` does for the pass whose
`--top-level-role` is `reviewer`.
The review pass's own model/effort travel the same way, as the handoff's
`ReviewModel`/`ReviewEffort` fields — but unlike `ReviewPromptFile`, neither
is a passthrough of an `assemble-prompt` flag: `Assemble` itself extracts
them from the `reviewer` entry of the `AGENTS_JSON_TEMPLATE` environment
variable the shim exports (the nix-baked roster reflecting
`REVIEW_MODEL`/`REVIEW_EFFORT` — see the table above)
before stripping that entry from what becomes `--agents`, so the review pass
never provisions its own `reviewer` subagent. An operator's explicit
dispatch-time `--review-model`/`--review-effort` — forwarded by the launcher
as `BOX_REVIEW_MODEL_OVERRIDE`/`BOX_REVIEW_EFFORT_OVERRIDE` only when actually
passed, never a baked default — binds over the extracted
values last (issue #3171), so a per-run override needs no image rebuild. `driver-exec`'s role-aware
resolution applies `ReviewModel`/`ReviewEffort` only on the reviewer-role
pass, overriding the coordinator's own `Model`/`Effort` field by field: an
empty `ReviewModel` falls back to the coordinator model, matching the
pre-#2277 behavior, and an empty `ReviewEffort` means the review pass follows
the roster reviewer entry's own effort rather than the coordinator's, a
non-empty value overriding either (issue #2512).
An implement/fix pass's own REVIEW section is stripped to a deferral
(`review-loop-orchestrator.md`) that stops the turn right after COMMIT unless
the seeded run-state above it already shows an `APPROVE` verdict, and the
`reviewer` entry is dropped from `--agents` entirely (verdict authority moves
fully to the review pass). The loop this drives is implement → review →
(`BLOCK`) fix → review → … → (`APPROVE`) land, where "land" is its own
distinct terminal role reached via an `APPROVE` verdict (or a cap), not
another fix-role pass — `scanReviewLog` (not `scanPassLog`) reads the review
pass's own verdict and Blocking/Non-blocking findings text, both carried
into the next fix or land pass's seeded prompt via run-state. Each pass's
`pass_start` marker carries its role (`implement`, `review`, `fix`, `land`,
or `delta-review`) so telemetry can tell them apart. That pass number,
carried by both `pass_start` and `pass_usage`, is manifest-anchored and
keeps counting up across a nudge resume, unlike the process-local
counter `passmachine`'s caps and session-reuse logic measure, which
restarts at 1 each re-invocation (issue #3091). Cost is not assumed
lower than the inline loop — a review pass re-reads the diff cold instead
of sharing the implementor's warm cache — the win this pass is scoped for
is review quality and code-owned termination.

Right after each pass's own log is read — before the next pass
truncates it — the orchestrator emits a `pass_usage` marker (issue
#3156) carrying that pass's number and the same role vocabulary as
`pass_start` (empty on the legacy single-loop path, which
distinguishes no roles). Its payload carries the pass's distinct
API-call count and its uncached-input/output/cache-read/
cache-creation token totals, plus a per-agent breakdown: the main
loop (`main`) first, then each spawned subagent keyed by its
`subagent_type`, ordered costliest first so a single expensive
worker is identifiable at a glance. The uncached-input/cache-read/
cache-creation totals are summed over the per-agent rows,
deduplicated by `message.id` — a multi-content-block assistant
message is re-emitted once per block with byte-identical usage, so a
raw event sum double-counts. This deliberately does not reconcile
with the result-event header figure (`usage.Report`'s own `Totals`)
— the deduplicated per-message sum is the one that matches billed
usage. The output-token figure is the one exception: the stream's
per-message `output_tokens` is a placeholder, not ground truth
(issue #3213) — summing it under-counts by roughly two orders of
magnitude on a real run — so `output` is sourced from the pass's own
result events instead. Under `claude` the `main` row carries the
result's main-loop `usage.output_tokens`, each named subagent row
shows `0` since no per-role figure exists, and a `(subagents)` row
carries the rest of the session output the result's per-model summary
(`modelUsage`) reports, so `output` covers the whole pass. A result
with no per-model summary contributes only its main-loop figure. The
result's `modelUsage`, cost and API time are cumulative per session
and carry through `--resume`, so the orchestrator's `--usage-baseline-file`
(the Box keeps it beside the Driver's session cache; an `initial` session
clears it) holds each session's last cumulative result and a resumed
pass books only its increment (issue #6706).
opencode's stream carries real per-call output, so its `out` column
is summed per call like the other columns. That driver's payload is built from
its decoded usage events by the shared reader, deduplicated by message
id like the above: one `main` row (opencode attributes no subagent
roles), so the pass's API-call count reaches
`spindrift stats --by role`. A pass that crashed
or produced no usage events emits a zero-valued summary rather than
nothing, so the marker is present for every pass.

Between a pass's `pass_start` and its first Driver line, `driver-exec`
emits a `pass_model` marker (issue #6270) naming the exact model id and
effort it hands the Driver, after the reviewer pass's `ReviewModel`
override, and nothing when the pass runs on the Driver's default model.
It goes to stdout only, never the pass's own log. opencode's stream never
names a step's model, so its decoder attributes each step's usage to the
model this marker announced until the next `pass_start`, and takes the role
from that `pass_start`, so the host reports a review pass's model under
`reviewer`. The heartbeat prints no line for the marker; the role header
carries `model:effort`. A log from before the marker existed still
attributes opencode usage to `unknown`.

Right after the terminal land pass returns, the orchestrator emits a
`land_delta` marker (issue #3244) carrying what landing changed relative to
the tree the reviewer APPROVEd (`runstate.ReviewedCommitAnchor`, issue
#2551), computed rebase-invariantly: if the land pass rebased the branch
onto a base that moved during review, comparing the branch's own patch
content on each side of the rebase — rather than diffing straight across it
— keeps base movement out of the count. A missing or invalid anchor, or any
git failure along the way, degrades to an explicit "unknown" delta rather
than an error, the same fail-open contract as the anchor itself; a delta of
zero is also stated explicitly rather than omitted, so a reader never has to
wonder whether the marker is simply missing. The same delta is recorded on
the pass manifest's land entry (`land_delta`, alongside `pass`/`kind`/
`verdict`/`outcome_found`/`usage`) and, host-side, appended as a trailing
one-line section of the PR body settle opens or adopts — "known", zero, and
"unknown" all render there, and a manifest with no land entry (an older Box)
appends nothing.

The delta also records, per changed path, the changed-line ranges the land
pass touched (issue #3503): each Range is a pre-image hunk from the
anchor-to-HEAD diff, deliberately kept in the reviewed anchor's own
coordinates — the same review pass that set the anchor also recorded
the findings whose `path:line` citations already live in that space,
so a pre-image range is directly comparable to a finding's line while a
new-side range would not be. `count == 0` marks a pure insertion, landed
immediately after old line `start`, distinguishing an insertion from a
modification. `post_count` records the hunk's post-image line count (issue
#3532), so a one-line insertion and a long one stay distinguishable; it is
omitted when zero — a pure deletion, or a post side the header regex
could not read. A path whose pre-image hunks cannot be determined is
simply absent from the ranges — a binary file, say; a mode-only change,
which numstat counts as `0 0 <path>` while the `-U0` diff renders only the
mode lines and no hunk at all; on a rebased branch, a path the moved base
also changed, whose anchor-to-HEAD hunks mix the land pass's edits with
the base's and cannot be told apart in the anchor's coordinates; a renamed
path, which numstat reports as a composite key (`d/{old.txt => new.txt}`
when the two paths share a directory, `old.txt => new.txt` when they do
not) that no diff header's own path can match — and which, at 100%
similarity, yields no hunks either way; or a path git renders quoted
(`core.quotePath`, e.g. non-ASCII), a shape the header regexes don't
match. Such a path still counts in
`files`, `insertions`, `deletions` and `paths`, which the rebase-invariant
numstat comparison answers outright. The ranges are absent entirely from
an unknown delta, the same degradation the rest of the delta already
takes.

Once the terminal land pass reaches its own `status=ready` outcome — after
its own markers above are emitted, before the host applies the landing —
the orchestrator runs one more bounded gate (issue #3246): does anything
that actually landed need a human's eyes before this run is allowed to
settle? The gate fires at most once and is itself terminal, never a loop,
so a run that fires it spends exactly one extra pass, never a lap back
through fix/review. It fires on either of two inputs: the land pass's own
fresh `/tmp/decisions.md` (issue #3245) declaring gate-discovered work —
read from that pass's own fresh decisions file, not the accumulated
across-passes decisions log, so an earlier pass's own mention of the phrase
can never false-fire it — or a recorded land delta (issue #3244) whose
touched lines land outside what the approving round's own findings vouch
for (issue #3504): a finding's `path:line` citation vouches for that line,
widened by a small tolerance window, not the whole file, so the gate fires
when the delta touches lines beyond those windows — a hunk counts as
many lines as its longer side, `count` or `post_count`, so a block
inserted beside a cited line fires once it runs past the window rather
than counting as the one line it anchors to (issue #3532); under the
±2-line window, any insertion longer than five lines beside a cited line
fires; a finding that names a path with no line still vouches for the
whole path; and a path the delta touched but whose pre-image ranges aren't
determinable — the same dropout cases enumerated above — fails open
rather than firing, the same posture an unknown delta takes. A delta whose
touched lines fall within what the findings already cover, the common
case, fires nothing and costs the run nothing. An unknown delta — the
same "unknown" case the `land_delta` marker above already renders
explicitly — does not fire on its own either: there is nothing to
compare it against, so the gate degrades rather than escalates, the same
fail-open posture every other place this anchor is consulted already
takes.

Firing still costs nothing when the run is already at a cap:
`--max-slices` or a token/USD budget that would fire skips the extra pass
outright rather than deferring it, since the run is already committed to
landing and there is no later pass to defer to. A `delta_review_trigger`
marker carries the fire-or-skip decision and its reason on both the fire
and the skip path, so the gate's reasoning is visible even when it never
spends the extra pass. A gate that does fire emits its own
`pass_start`/`pass_usage` markers under role `delta-review` and appears in
the pass manifest with that same kind, its own verdict, and its own usage,
counted like any other pass. An `APPROVE` verdict settles the run exactly
as it would have without the gate; `BLOCK` appends a corrective
`status=blocked` outcome line, carrying the findings as its note, to the
land pass's stream log, where box's outcome scan reads it in
place of the ready line, and the finding is posted to the tracker for a
human to triage, never a further fix lap. The delta review writes its own
log, so an `APPROVE` leaves the land pass's outcome in the stream log
untouched. A pass that produces no verdict at all fails open and settles
too, so a malfunctioning gate can never strand a branch the review pass
already approved.

Every implement/fix/land pass's own COMMIT section also carries one more
fragment, unconditional like the review loop's own
(`commit-rework-orchestrator.md`, issue #2698) — the review pass itself
has no COMMIT section to carry it. It renders on every implement/fix/land
pass alike, including the first, but branches in prose on the seeded
handoff: once that handoff shows a `Last reviewer verdict:` line, this
overrides the shared "several small focused commits" preference and
tells the pass to fold each finding fix into the commit it belongs to
instead; the implement pass authoring the first slice, seeded with no
verdict yet, keeps the unmodified preference.

The land pass — reached via an `APPROVE` verdict — carries its own fixed work
order, also unconditional
(`land-pass-order-orchestrator.md`, issue #3214), scoped in prose to a seeded
`Last reviewer verdict: APPROVE` since one prompt serves every pass: rebase
onto the base first, then fold the kept non-blocking fixes, then run the
repo's full check gate once, then finish the pass. That work order also
bounds what step 2 may fold (issue #3245): a fold traces back to a
reviewer's own listed non-blocking finding, or to the mechanical churn a
rebase conflict or a formatter/linter run leaves behind, and anything else
the gate turns up is gate-discovered work — whose default is file, don't
fix, with an inline fix owing a declaration in both the outcome note and
the pass's own `/tmp/decisions.md`. The fragment carries the rule in full;
issue #3221's land pass landing a gate-discovered test-setup commit the
reviewer never saw is the motivating case.

The Driver stays pluggable ([ADR 0009](adr/0009-agent-cli-is-a-pluggable-driver.md)):
the turn's Driver/model/effort/argv-shape/devshell facts all ride the shared
handoff document instead of a per-pass flag surface (issue #2975,
[ADR 0046](adr/0046-the-turn-configuration-crosses-the-box-seam-as-one-handoff-document.md)).
`--handoff-file` is the one flag both `orchestrator` and `driver-exec`
require; `--prompt-file`/`--session-file`/`--log-path` remain genuinely
per-pass flags on both (falling back to the handoff's own `PromptFile` when
`--prompt-file` is omitted), and `--agents-file` no longer exists at all —
the roster rides the handoff's own `AgentsFile` field instead.

### Scout brief

When a `scout` is provisioned, its brief is persisted to `/tmp/brief.md` —
outside the repo, deliberately never a file in the working tree, and a
deliberate departure from issue #3157's original "in the workspace" wording
(a workspace file would need a gitignore entry and still risk a stray
`git add -A`, defeating the requirement that the brief never reach the
branch, diff, or PR) — so it survives session context compaction. The
`scout` writes that file itself before returning (`scout-prompt.md`); the
session that dispatched it only reads the file back from disk before it
starts work, and never writes or appends to it
(`fragments/scout-delegate.md`). That fragment is deliberately
delegation-free: it renders on `SCOUT_PROVISIONED` alone, so its wording
has to stay true on a scout-present, worker-absent roster, where nothing
is ever delegated (issue #3163). When a `worker` is provisioned too,
the coordinator quotes the brief's Map entries, Invariants & gotchas, and
Suggested-approach step for that slice into the delegation verbatim — scoped
to the slice, never the whole brief (`fragments/coordinator-scout-brief.md`,
gated on `COORDINATOR_SCOUT_BRIEF`, worker && scout && the default dispatch
kind) — and the worker's own prompt directs it to work from that quoted
excerpt first, opening the full brief at `/tmp/brief.md` only when the
excerpt is missing, wrong, or silent (`fragments/worker-scout-brief.md`), so
a delegated worker starts from the scout's map instead of re-deriving it.
The verbatim excerpt is deliberate insurance: a few KB in a worker's small
starting context is far cheaper than exploration turns late in a long
worker run, each of which replays the worker's whole accumulated context.

Issue #3216 pushes that same excerpt format one step upstream, into the
brief itself: every load-bearing Map claim — a seam, signature, invariant,
or gotcha a coordinator decision rests on — now carries a cited verbatim
excerpt, the file's own lines quoted under a `path:line` anchor, trimmed to
the decision-rich lines. `## Invariants & gotchas` cites each entry the same
way, and `## Suggested approach` cites any step that rests on a specific
signature or line (`scout-prompt.md`). The evidence the coordinator quotes
into a delegation is then the same evidence it verified the claim from,
quoted once by the scout rather than re-quoted per audience. The coordinator
verifies the scout's claims from those citations already in the brief,
reserving a tree read for spot-checking a citation that looks wrong or is
missing, never as a standing sweep
(`fragments/coordinator-scout-brief.md`); `fragments/scout-delegate.md`
carries the matching instruction to the scout itself, and narrows the
"wrong/missing pointer" that triggers a coordinator re-search to a citation
that is itself wrong or missing. The fix targets a measured cost:
in the #3183 dogfood run, the pass-1 coordinator spent 11 of its 44 calls
re-grepping ground the scout had just mapped, loading ~50K chars of tool
results into the run's longest-lived context — re-paid as a cache read on
every one of the ~35 calls that followed.

Issue #3449 moves the brief off the scout's return message and onto disk. The
scout writes the brief directly, so its cited excerpts reach `/tmp/brief.md`
byte-exact by construction rather than transiting the coordinator's context
and being retyped — a transcription slip there would silently break the
evidence chain that the coordinator's verification and every worker
delegation rest on, and nothing would catch it. The scout appends each
excerpt straight from its source file
(`sed -n '<range>p' <file> | sed 's/^/> /' >>/tmp/brief.md`) and, before
returning, verifies each citation block by block: a `path:line` anchor names
exactly the lines quoted beneath it, so re-running that anchor's own range
and `diff`ing it against the block catches a wrong range as well as altered
text, which a per-line grep of the whole file would not (`scout-prompt.md`).
The scout's return message is now a short pointer — the path, its line
count, and a line or two on what the change touches — not the brief's text,
so the coordinator no longer spends output tokens on the run's most
expensive model reproducing content it already holds. The ~60-line brief
budget is deliberately unchanged: the coordinator still reads the whole
brief, so a longer one would inflate the run's most expensive context.
Uncapping only becomes safe once the coordinator can read the brief
selectively, which is separate work.

A roster with no `scout` entry degrades gracefully rather than dangling a
reference to a brief that was never written:

- `scoutProvisioned = lib.any (e: e.name == "scout") finalRoster`
  (`lib/mkHarness.nix`) is forwarded to the Box as `BOX_SCOUT_PROVISIONED`,
  read into `Env.ScoutProvisioned` (`cmd/launcher/internal/promptassembly`).
  Like `FILER_ENABLED` and `WORKER_PROVISIONED`, this reads `finalRoster`
  directly rather than `agentsJsonTemplate`'s parsed keys: opencode
  provisions scout via `agentFilesTemplate`, not `agentsJsonTemplate` (which
  stays `""` for opencode regardless of roster), so a check keyed off the
  parsed JSON would wrongly read false for an opencode box that does carry
  scout.
- The `# SCOUT` section's `SCOUT_PROVISIONED` gate and its paired
  `SCOUT_ABSENT` arm (`fragments/scout-absent.md`) are mutually exclusive: off,
  the implementor is told to map the repo itself, and no prompt anywhere
  references `/tmp/brief.md`. The orchestrator's run-state handoff is guarded
  by existence, not by roster: it emits its own Scout brief bullet whenever
  the recorded `ScoutBriefPath` names a file that is actually there, and omits
  it otherwise. Run-state must keep recording the configured path for a run
  that does write the brief, so the bullet's absence is evidence about the
  file, not about the roster.
- The coordinator's own brief guidance is separately gated on
  `COORDINATOR_SCOUT_BRIEF` (`WorkerProvisioned && ScoutProvisioned &&
  DispatchKind == "work"`), so a worker-only or scout-only roster never sees
  a delegation naming a brief that doesn't exist. The worker's own directive
  is gated on `WORKER_SCOUT_BRIEF` (`ScoutProvisioned && DispatchKind ==
  "work"`) with the same work-only restriction: a research dispatch never
  delegates a scout or writes a brief
  (`cmd/launcher/internal/promptassembly/gates.go`).

A long-running worker replays its whole accumulated context on every turn, so
cache-read cost grows with the run's length. `fragments/coordinator.md` has
the coordinator size each slice for a bounded run and state the turn budget
per delegation, rather than a fixed number baked into the prompt. Per
`worker-prompt.md`, a worker nearing that budget stops cleanly and returns a
remaining-work checkpoint alongside its normal report — rather than a new
on-disk path that would need its own parity guard alongside
`TestScoutBriefPathMatchesPromptProse` — and the coordinator hands the
remainder to a fresh worker seeded from it. The same replay cost is why
a worker composes a group's already-determined edits into one patch file
and applies it with a single `git apply --recount -C1 --reject`, verifying
once for the group rather than checking after every line. That invocation
lets a worker write the patch without first reading the file to get line
numbers right: `--recount` derives the hunk counts from the patch body,
`-C1` needs only one line of context to place a hunk despite drift, and
`--reject` writes anything it cannot place to a `.rej` file to repair from
instead of blocking the whole apply. The directive names only git, which
every Box bakes (`patch` is not among `lib/image.nix`'s harnessPackages),
and stays in shell and file terms so it holds the same across Drivers. Two
guards keep the batch from costing more than it saves: never re-read a
file solely to construct a patch — a full-file read is permanent prefix
inflation, charged on every remaining turn — and never group a change
whose content depends on another change in the same group.

Whether the Driver bounds a check or build command's output was the open
question behind issue #3419's check-output criterion, and the answer is
that it needs no prompt-level fix: the `agent/bash-output-tee.sh` /
`agent/bash-output-summary.sh` hook pair described in [Bash command-output
interceptor](#bash-command-output-interceptor) already tees every Bash
call's combined output to a log file and hands the model back only a
bounded tail, uniformly for every command and every role. Telling a worker
to redirect output by hand would have asked it to rebuild a guarantee the
Box already gives it, so the criterion took its brief-note arm:
`worker-prompt.md` carries a short reminder that the full log is on disk
and should be grepped for whatever the tail cut off, never read whole —
the one half of the interceptor's contract a worker still has to act on.
(`driverkit/read_transcript.go`'s `resultTextMaxLen` bounds the host-side rendered
transcript line rather than what the agent replays, so it is not what makes
this safe.)

### Prompt contract build-time/runtime parity

The Box's own contract with the launcher/host — e.g. a read-only research
run's verdict must reach the launcher via a `SPINDRIFT_COMMENT` marker, a
fresh-work run's review pass must emit a `VERDICT:` line — is declared
once, as data, in `lib/prompt-contract.nix`'s `validateMarkers` registry
(id/marker/carrier/severity/`when`-gate/`message` per row). `severity` is
"reject" for a row whose omission is unrecoverable (both current reject rows
are narrow and condition-gated, so a miss there is unambiguous), and "warn"
for a row whose omission still has a real, exercised fallback that gets the
work recorded anyway (`pr-intent`, `issue-intent`, `research-issue-intent`) —
a deliberate, standing choice rather than an unfinished promotion to
"reject" (issue #2996). Two independent arms resolve that same registry into
a verdict:

- **Build time** (Nix): `buildTimeRejectVerdicts` folds each `severity ==
  "reject"` row into `ok`/`reject`/`advise` from whatever gate/content
  knowledge is available while `mkHarness` renders the prompt — `reject`
  fails the build outright; `advise` defers to the runtime arm below when a
  gate or its content isn't yet knowable.
- **Runtime** (Go): `box`'s prompt assembly
  re-checks the same rows against the fully-rendered prompt just before the
  Driver runs, once every gate is a resolved boolean — there's no build
  time's "unresolved" state, so it only ever blocks (`exit 1`) or doesn't.

Because these are two hand-written implementations of the same predicate,
`lib/prompt-contract.nix`'s `parityFixtures` (one record per `validateMarkers`
row × gate × marker-present combination) pins the semantic mapping between
them: a Nix `reject` verdict must correspond to the runtime validator
blocking; `ok`/`advise` must both correspond to it not blocking. A reject
row's fixtures are pre-resolved via the real `buildTimeRejectVerdicts`; a warn
row's are fixed at `advise`. `TestValidatorMatchesParityFixtures`
(`cmd/launcher/internal/promptassembly/prompt_contract_parity_integration_test.go`)
drives the same fixtures — rendered to JSON as the seam fixture
`prompt-contract-parity-fixtures.json` — through the real validator and
asserts it blocks exactly when the verdict is `reject`.
`nix/checks/prompt-contract-parity.nix` pins the fixtures' verdicts to the
gate and marker semantics on the Nix side alone, which the Go test cannot: it
would pass if both sides drifted together. A future row added to
`validateMarkers` is picked up by both without further edits.

### Prompt composition report

`driver-exec assemble-prompt`'s `--composition-output <path>` (`-` for
stdout) reports which pass kind's prompt is made of what, and how much of it
two pass kinds share — without dispatching a Box, the same standalone seam
`--prompt-output` already runs through (issue #3444). Internally it's
`promptassembly.Compose`, sharing `assemblePromptBodies` with `Assemble`
itself so the report can never drift from what the Driver actually receives.

A cell reports one `PassComposition` per pass kind it renders: a
fresh-work cell reports five — `implement`/`fix`/`land` sharing the
base-prompt body, `review`/`delta-review` sharing the review-prompt body —
while a warm-fix (`FIX_PASS` > 0) cell reports a single
`legacy` pass, and a research dispatch reports a single `research` pass.
Passes the orchestrator drives without a template of their own — a `settle`
pass, say — have no pass kind here and so never appear. The issue body,
unlike in a pre-#3445 report, is no longer an unattributed run-time fetch:
the launcher reads it host-side at dispatch and every reported pass's
`sources` carries it as a `var` source named `ISSUE_TEXT`.

Each pass breaks its prompt down into `sources`, one entry per distinct
source — a source referenced twice contributes one row summing both runs,
not a row per run — tagged by where its bytes came from: `template` (the
base or review-prompt template file), `fragment` (a conditional fragment the
registry gated in), `contract` (a comms/check/outcome contract file
substituted verbatim), `var` (a `${NAME}` substitution the allowlist fills
in, e.g. `ISSUE_TITLE` or `CI_FAILURE_SUMMARY`), or `carried` (a
`--composition-carried` block, below). `var` and `carried` are deliberately
separate kinds: a carried block named after a substitution variable is a
different origin from the variable itself, and collapsing the two would
merge their byte counts into one row. Each pass also reports its own `bytes`
total and a `remainder` — the gap between `bytes` and the sum of
`sources[].bytes`. It is structurally zero, since both sides are computed
from the same segments; it is a self-check on that accounting, not a
reconciliation against the dispatched prompt. What pins the report against
the real thing is `TestComposeReconcilesAgainstAssemble`, which diffs
`Compose`'s totals against `Assemble`'s own output.

The report's `diffs` array holds one `PassDiff` per unordered pair of
reported passes, partitioning each pair's sources into `shared` (the
smaller of the two sides' byte counts per source, e.g. two passes rendering
the same fragment identically), `onlyA`, and `onlyB`. Each side's partition
holds exactly: `sharedBytes` plus the sum of `onlyA[].bytes` equals
`a.bytes`, and likewise for `b`. The shared portion is a per-source byte
minimum — position-insensitive and content-blind — so it answers "how much
of these two prompts comes from the same places", not "how long a common
prefix would a prompt cache hit on". Two passes sharing every source but
ordering them differently still report the same `sharedBytes`; measuring
cache-prefix overlap would need a prefix-level comparison this report does
not attempt.

`--composition-carried [<pass>:]<name>=<path>` (repeatable) feeds text a
later stage appends to the pass prompt at pass time — the orchestrator's
own run-state handoff, e.g. reviewer findings or the decisions record —
into the report as a `carried` source, since `Assemble` itself never sees
those bytes and so can't count them. Omitting the `<pass>:` prefix carries
the block into every reported pass. A block is never silently dropped: an
unreadable file, a value missing `=`, an empty `<name>` or `<pass>`, or a
`<pass>` naming a kind this cell does not render all fail the whole
invocation (exit 1), the last of them listing the pass kinds the cell does
render. A `:` or `=` inside `<path>` is safe — the pass prefix is whatever
precedes the first `:` that itself precedes the first `=`.
`--composition-carried`'s value is validated at flag-parse time regardless;
only the file read and the `<pass>`-name check are deferred to a run that
sets `--composition-output`.

`--run-state <path>` derives those blocks from the orchestrator's run-state
file (the Box's `--run-state-file`, forwarded to each orchestrator pass as
`--state-file`) instead of hand-extracted text. It counts the bytes the
orchestrator appends, not the raw files the state points at: both build the
block through one shared `internal/seedblock` implementation, so the
separator, headers, fencing, and the inline `ReviewFindings` text are all
included, and a recorded path whose file is missing drops its bullet just as
it does at pass time. The handoff block rides as `run-state-handoff` on every
pass the cell renders except `review` and `delta-review` (`implement`, `fix`,
and `land`, or the single `legacy` or kind pass of a cell with no review
prompt), the review block on `review` as
`run-state-review` (what a round-2-or-later review pass carries; round 1
runs unseeded), each only when the state yields one. `delta-review` gets
nothing from it — its seeder also needs land-delta and trigger data the
file does not hold — so carry that one with `--composition-carried`, which
works alongside `--run-state` for anything the file doesn't cover. Derived
blocks precede manual ones in `sources`. The report is a snapshot of the
file as written to disk: the orchestrator persists the terminal-pass and
cap-fired flags with the next pass's state write, so the snapshot lags its
in-memory state by one pass. A missing file reads as an empty state, with a
one-line notice on stderr; a corrupt one fails the invocation (exit 1).
Like `--composition-carried`, it is read only when `--composition-output`
is set.

```sh
driver-exec assemble-prompt \
  --prompts-dir ./prompts \
  --registry registry.json --validate-markers-registry validate-markers.json \
  --prompt-output /dev/null --agents-json-output /dev/null --handoff-output /dev/null \
  --composition-output -
```

`driver-exec assemble-prompt`'s `--fragments-output <path>` writes
`Result.Fragments` — the sorted, de-duplicated fragment names that reached
the prompt, review prompt, or `--agents` JSON — one per line (an empty file
when none did). Production never passes it; `TestPromptAssemblyGoldens`
pins it per golden cell as `<cell>.fragments.txt` in
`cmd/launcher/internal/promptassembly/testdata/prompt-assembly-golden/`
(issue #3838).

Fragment authors: every `lib/fragments.nix` fragment must appear in some
golden cell's `<cell>.fragments.txt` or sit on the allowlist in
`nix/checks/prompt-assembly-golden-coverage.nix`, each entry's value naming
the test that covers it. A new fragment with neither, or an allowlist entry that is
now covered or names no registry fragment, fails `prompt-assembly-golden-coverage`.

### Hermetic git config

`box` sets `GIT_USER_NAME`/`GIT_USER_EMAIL` as **repo-local** git
config on the cloned workspace (`git config user.name`, no `--global`), not
global config. CI's hermetic `nix flake check` sandbox has no global git
config, so keeping the Box's global surface empty too means a test that
shells out to git behaves the same in both places — no environment-sensitive
test can pass in the Box and fail in CI (or vice versa) because of an ambient
global git setting the Box has and CI lacks.

### Label lifecycle

`spindrift dispatch` uses labels on the Target repo as the dispatch state of each
issue, which is what makes re-running it safe. It queries only `LABEL`
(`ready-for-agent`), so the labels below are what keep an issue from being picked
up twice:

```
ready-for-agent ──dispatch──▶ agent-in-progress ───landing settles───▶ agent-complete
   (launch button)              (a Box is running,                     (agent done; CI was
                                 CI is polling, or the                  green and MERGE_MODE
                                 landing path — rebase-retry,           has run its course:
                                 conflict-resolve, post-force-          merged, auto-merge
                                 push-wait — is still running)          enqueued, or handed off)
                                       │
                                       ├─ Box exits ≠0 (after retries) ─┐
                                       ├─ CI red after MAX_FIX_ATTEMPTS ─┤
                                       │  or merge otherwise fails       │
                                       └─ green PR still a draft after ──┤
                                          ready-flip retries             ▼
                                                                    agent-failed
                                                                    (human triage;
                                                                     re-label to retry)
```

- **Dispatch is idempotent.** As `dispatch` hands each issue to a container it
  swaps `ready-for-agent` → `agent-in-progress`. Because the issue query matches
  only `ready-for-agent`, re-running `dispatch` while PRs are still in the merge
  gate re-dispatches nothing — in-progress issues are no longer selected.
- **`agent-trigger` is the CI entry point.** Applying it fires one CI dispatch
  run (`.github/workflows/agent-dispatch.yml`), whose claim swaps
  `agent-trigger` and `ready-for-agent` for `agent-in-progress` (it also strips
  any stale `agent-recover`, `agent-complete`, `agent-failed`, or
  `agent-ambiguous-spec`). `agent-ambiguous-spec` means the pre-implement gate
  halted on a contradictory spec and posted questions: resolve them, then
  re-apply `agent-trigger` to retry (see [Create the ambiguous-spec
  label](#create-the-ambiguous-spec-label-on-the-target-repo)).
- **Green is labelled only once the landing path settles; merge is a separate
  policy.** When CI confirms green the launcher applies `MERGE_MODE` first:
  `immediate` rebase-merges the PR (retrying rebase conflicts, dispatching an
  agent conflict-resolve box, and re-waiting for CI on the new head as needed
  — the issue stays `agent-in-progress` throughout), then verifies it really is
  merged; `auto` enqueues the forge's native auto-merge (`github` or
  `forgejo`); `manual` (the default) leaves the green PR open for a human.
  Only once that settles does the merge gate swap `agent-in-progress` →
  `agent-complete` — the agent's work is done. `Closes #N` in the PR body
  closes the issue whenever the PR merges. The flip out of draft comes first,
  before the hold checks and `MERGE_MODE`: a transient failure (a 5xx or network
  error from GitHub, through `gh` or a Connector, or from Forgejo) is retried
  on the `TRANSIENT_RETRY_MAX` budget, while a refusal such as a token-scope
  403 is not retried. A failure that persists or is refused
  settles `agent-failed` with reason `mark-ready-failed` and a comment that
  marking the PR ready failed after green CI — it is still a draft, so it was
  neither merged nor handed off. This holds under every `MERGE_MODE` and under
  a merge-guard or tuning hold, and for the flip that restores a PR to ready
  after a conflict force-push (issue #1863) and for the one that restores it
  when the conflict response could not force-push — rebase budget spent
  (`MAX_REBASE_ATTEMPTS=0` included), transient push retries exhausted, or a
  non-conflict rebase failure (issue #7224). A PR that is already ready and
  then fails to merge keeps `agent-complete` with the merge-blocked note, so a
  merge-blocked hand-off is always a ready PR, never a draft.
  The settle retries share that budget's shape and are logged as progress
  statuses: `mark-ready-transient-retry` for the flip, `merge-transient-retry`
  for the merge, and `check-state-transient-retry` for the CI watch. A
  Connector-backed CI-status poll that fails transiently (5xx, timeout, dropped
  connection) is retried on its own `TRANSIENT_RETRY_MAX` budget with linear
  backoff, one line per retry (`attempt=N/Max  !! <error>`). Backoff counts
  toward the `MERGE_POLL_TIMEOUT` deadline, so a backoff that runs past it ends
  the watch as an ordinary timeout; only an exhausted budget or a
  non-transient error (a 401 or 403) ends it as `ci-check-error`. An operator
  stop during a backoff abandons the run rather than failing it.
  A post-force-push re-wait that ends red takes a fix pass from the same
  `MAX_FIX_ATTEMPTS` budget as a pre-merge red, and a head the fix turns green
  re-enters the merge gate afresh; the issue ends `agent-failed` only when that
  budget is spent, the re-wait times out, or the conflict-resolve dispatch or
  its relay fails.
  (Dependency ordering keys off the PR actually being merged, not this label —
  see [`Readiness.Ready`](../cmd/launcher/internal/waves/blocker.go).)
  The conflict-resolve box runs under the repo's devShell when the
  still-conflicted tree evaluates one (the main run re-probes the resolved
  tree, issue #5115) and, after `git rebase --continue`, runs the scoped
  in-Box check and fixes what it surfaces (issue #5096). It publishes even
  if a check is still red — only an unfinished rebase aborts — and narrates
  the agent's final message, naming any still-red check, into the Box log as
  `==> conflict-resolve pass summary:` (each line prefixed `  | `, so no
  summary line can forge a host-scanned `SPINDRIFT_` line); the
  post-force-push fix pass owns whatever repair remains.
- **A relay that exhausts its retries parks the issue.** When a Box
  prints `status=ready` but the Launcher's host-side bundle relay still fails
  (anything but a missing bundle or the Workflows-permission refusal below)
  after `TRANSIENT_RETRY_MAX` retries, settle swaps `agent-in-progress` →
  `agent-failed` and comments `bundle relay failed: <err>` with the work
  preserved in the outbox (issue #4651). This holds on the PR-shaped path and
  on the push-only `CODE_FORGE=local` path alike; the conflict-resolve relay
  does not park. Run `spindrift recover <n>` on the host holding the outbox to
  relay and land the bundle (opening the PR and driving the merge gate on a
  PR-shaped forge); landing strips the stale `agent-failed`, leaving
  `agent-complete`. A fix pass's relay parks too, with reason `relay-failed`
  and a `fix pass <k>'s bundle relay failed: <err>` comment, instead of
  misreading the unmoved head as `fix-no-op` (issue #6074); its PR is already
  open, so the daemon's recover kind skips it and `spindrift recover <n>`
  re-gates it rather than relaying that bundle. A relay refused for lack of
  the Workflows permission (the change touches `.github/workflows/*`) skips
  the retry budget: the first refusal parks at once, with no
  `TRANSIENT_BACKOFF_SECS` wait. Either park is otherwise the same, label swap
  and comment alike, except that the comment names the Workflows-permission
  remedy in place of the recover hint (see
  [Read-only Box](#read-only-box-box_forge_and_issue_accessread-only)).
  Under `ISSUE_TRACKER=jira` with a status mapping, a workflow lacking a
  Failed→Complete transition falls back to adding the `agent-complete` label
  while the native status stays Failed (the gap recovering after red CI
  already has). On the PR-shaped path a relay that succeeds but whose
  host-side draft-PR create then fails retries the create on the same bound
  and backoff, on GitHub and Forgejo alike, adopting instead any open PR a
  timed-out create made on the branch (issue #5146); once those retries run
  out it parks the issue the same way, with reason `draft-pr-failed` and a
  `draft PR create failed: <err>` comment (issue #5144); `spindrift recover
  <n>` opens the PR from the preserved bundle. A missing bundle, a wiring
  error, or a missing PR intent with no fallback still posts "merge blocked"
  and leaves the issue `agent-in-progress`.
- **A run that skipped the land pass never lands.** A review-loop run
  whose `status=ready` did not come from its land pass never cleared
  review: the pass manifest's last implement, fix, or land entry is not
  `land`, or that land pass and every pass after it printed no outcome.
  Settle swaps `agent-in-progress` → `agent-failed` with reason
  `unreviewed`, lands nothing (no PR is marked ready or merged), and
  comments that a human can re-apply `ready-for-agent` to re-run it; any
  relayed bundle stays in the outbox. When the land pass or a pass after it
  printed an outcome line the Box rejected (and `MARKER_FORMAT_RETRIES` ran
  out), the reason is `marker-rejected` instead, and the comment quotes the
  last rejected line and why it failed. The relayed-branch adopt paths
  decline it too, and recover skips it. Legacy-loop and advise-only runs
  write no such entries and are unaffected, and a land pass reached by a
  cap counts as reviewed. The manifest is Box-written, so this guards
  against model mistakes, not an adversarial Box (issue #5973). A run
  with no success self-report (none at all, or a blocked or ambiguous
  one), such as a Box killed by a signal, is judged by where its loop
  stopped: if the last implement, fix, or land entry is not `land`, a
  hand-run `spindrift recover <n>` declines its bundle instead of landing
  it. On `CODE_FORGE=local`, settle swaps a signal-killed run of that shape
  that left a bundle in the outbox to `agent-failed` with reason
  `unreviewed` rather than marking it Recoverable. A land pass killed
  mid-check already cleared review, so recover still lands its bundle, and
  a manifest with no such entries still trusts the bundle alone
  (issue #5984).
- **Red CI self-heals before it fails.** If CI goes genuinely red, the launcher
  dispatches up to `MAX_FIX_ATTEMPTS` fix boxes on the same branch and re-gates
  after each (a check that never started re-runs CI instead; see **A check that
  never started re-runs CI without a fix pass** below). Only once those are
  exhausted (or a fix box exits non-zero after transient retries) does it swap
  to `agent-failed` and stop. There are
  **no automatic re-dispatches from `ready-for-agent`**: a human inspects
  `.spindrift/logs/issue-<n>.log` and re-labels to retry. A fix box's transient
  exits get the same in-session retry as the initial run — a 429 mid-fix-pass
  holds until the reset time and re-dispatches rather than burning one of the
  `MAX_FIX_ATTEMPTS` slots. The settle's own warnings sit beside that log in
  `.spindrift/logs/issue-<n>.warnings` (butler:
  `issue-butler-<chore>.warnings`), one per line: the initial run's, then each
  fix pass's (prefixed `fix pass N:`). A settle replaces an earlier run's
  file and removes it when there are none; an adopted settle (`recover`, `reconcile`)
  has no initial batch, so the original run's file stays until a fix pass records
  warnings, whose first batch then replaces it. They are never appended to the Box
  log, which is re-scanned for outcome lines.
- **A fix pass that changes nothing re-runs CI once.** When a fix pass pushes
  no new commit and the forge declares `forge.ciRerun`, settle comments `fix
  pass N produced no new commit; re-running failed CI jobs once`, re-runs the
  head's failed CI jobs (progress status `ci-rerun`) and returns to the CI gate,
  which distrusts a terminal failure until it sees a non-terminal state or the
  check registration window elapses. The re-run costs no `MAX_FIX_ATTEMPTS`
  slot and happens once per head SHA: a second no-op on that head, a forge
  without the capability, or a failed re-run ends `fix-no-op` (the last names
  the error in the comment). A re-run that goes green at the same head is a
  CI flake: settle files an `agent-flake-finding` issue per failing check
  naming the check, its platform leg, the first failing Go or bats test the
  log names, and the captured log excerpt, deduplicated on the check and test
  so a repeat comments on the existing finding instead. Filing is
  best-effort and never changes the PR's or the work issue's lifecycle.
- **A check that never started re-runs CI without a fix pass.** When the head
  is red and any failing check never started (cancelled before a runner ran a
  step; an aggregate such as `ci-ok` fails alongside it) and the forge declares
  `forge.ciRerun`, settle comments `check(s) <names> never started; re-running
  failed CI jobs (re-run n of 3)`, re-runs the head's failed CI jobs (progress
  status `ci-rerun`) and returns to the CI gate. No fix box runs and no
  `MAX_FIX_ATTEMPTS` slot is spent, so it works with a zero fix budget or an
  unclaimed PR; a PR with a genuine failure beside the never-started check
  spends one extra CI cycle before its fix pass. It happens at most 3 times
  per head SHA: still red with a never-started check after the third ends the
  landing as `agent-failed` (landing-failed) with `landing failed: check(s)
  <names> never got a runner after 3 CI re-runs at this head — no green PR
  exists at the current head`, and no fix pass. A green after such a re-run
  files no `agent-flake-finding`. A re-run request that errors comments the
  error and falls through to the usual fix-pass path, and that head asks for no
  further never-started re-run; a forge without the capability falls through
  silently.
- **The fix box is told which checks failed, not left to guess.** At the
  moment genuine-red is declared, `selfHeal` fetches each failing check's name,
  its conclusion or state, its check-run summary or status description, and a
  capped tail of each failing Actions job's log for the PR's head commit, and
  forwards it into the fix box as `CI_FAILURE_SUMMARY`. The fix box reads
  the failure from that excerpt and calls no forge CLI or API; a check with
  no excerpt it reproduces locally. The fetch is best-effort — a fetch
  failure never blocks the fix pass, it just leaves the summary empty.
- **`agent-complete` also covers an already-resolved issue, closed as
  completed where the tracker can close it.** When a Box finds, after scouting, that the issue's change is
  already on the fetched default branch, it prints `status=already-resolved`
  naming the resolving commit or PR — no commits, no PR — and settle posts
  that note in a closing comment, swaps `agent-in-progress` straight to
  `agent-complete`, and closes the issue itself where the tracker supports a
  close, since there is no PR to carry `Closes #N` — with reason `completed`
  on `github`, a plain close on `forgejo`, which has no close reason. It is
  the opposite of the research lifecycle's `agent-research-reject`, which
  closes an issue as **not planned**. Under `ISSUE_TRACKER=local` settle
  closes the issue itself too, setting the local `closed:` axis directly
  and stamping `closedat:` on a first close (issue #4017) — nothing
  landed for reconcile to observe, so ADR 0029's reconcile-only rule for
  `closed:` has this one exception. Under
  `ISSUE_TRACKER=jira` settle does not close the issue itself — the Jira
  adapter implements no close — so the issue closes only when the
  `complete` entry of `JIRA_STATUS_MAPPING` moves it to a Done-category
  status (see [Issue Tracker backends](#issue-tracker-backends) below).
  With that entry unmapped or its transition unavailable, the issue stays
  open wearing `agent-complete`, even though settle's comment says it is
  closing it.
  The claim only stands with no work behind it. If the branch carries
  commits ahead of its base, the Box's harness demotes it to
  `status=blocked` ("agent reported already-resolved but N commits exist on
  `<branch>`") and preserves the commits the way any blocked run's are,
  pushed or bundled; an outbox bundle arriving with the claim demotes it
  host-side too. Either way the issue settles `agent-failed`, stays open,
  and gets the corrective note as a comment.
- **A bare `agent-in-progress` label is never adopted automatically.** It
  carries no liveness signal — it cannot tell an issue a crashed launcher
  stranded apart from one a live runner (another Box, or an overlapping local
  run) is actively committing to right now. `spindrift dispatch` never adopts
  on the strength of the label alone. The unstick is the `agent-recover` label
  (`agent-recover.yml` → `spindrift recover <n>`): an operator's explicit
  assertion that the issue is no longer owned by a live runner, re-running the
  merge gate on its open PR (draft or not). The one automatic path is the
  [daemon](#daemon)'s `recover` kind, which runs bare `spindrift recover`
  (issue #4656). It touches only `agent-failed` issues, on evidence the label
  never supplied: a relayable outbox bundle, a genuine `status=ready`
  self-report in the run's logs (from the land pass, when the run ran a
  review loop), no open PR, and the per-issue host claim as
  its liveness proof (issues #4654, #4656; ADR 0029's amendment). A hand-run
  bare `spindrift recover` follows the same rules.
- **A terminal recover failure never downgrades an already-successful issue.**
  The claim above strips whatever terminal label the issue carried (including
  `agent-complete`) before `spindrift recover` ever runs, so a recover attempt
  that then fails to find anything to adopt — leaving no open PR and no
  recoverable self-report — reads the issue's timeline for the terminal label
  that claim just removed. When that was `agent-complete`, recover restores
  it and comments that a recover was attempted and declined to change
  anything, rather than letting the workflow's unconditional park step demote
  the issue to `agent-failed` (issue #2477). An issue with no prior terminal
  label, or whose prior label was `agent-failed`, still parks `agent-failed`
  exactly as before. The claim also strips `agent-ambiguous-spec`, which
  recover does not restore (`PriorClaimState` reads back only
  `agent-complete`/`agent-failed`), so a recover on an ambiguous-spec issue
  that adopts nothing parks on the last terminal label its timeline shows
  removed, else `agent-failed`.

Rename any of these with the `inProgress` / `failed` / `complete`
knobs under `issues.labels` (baked) or the
`IN_PROGRESS_LABEL` / `FAILED_LABEL` / `COMPLETE_LABEL` knobs (runtime flags).

#### Issue Tracker backends

Per [ADR 0013](adr/0013-issue-tracker-and-code-forge-are-independent-seams.md),
the Issue Tracker (where issues live) and the Code Forge (where code and CI
live) are independent axes. `ISSUE_TRACKER` selects the tracker and
`CODE_FORGE` the forge, so pairings like Jira issues with GitHub PRs work.
To run several instances against one tracker scope, one per Target repo,
see [Routed deployments](#routed-deployments).

The [Quickstart wizard](../README.md#quick-start) asks for the issue tracker
and the code forge separately. A remote on a host a row's `quickstart` block
lists (github.com, codeberg.org) pre-selects both and you can override either;
otherwise each defaults to `github`. It offers a row on an axis when it can
collect that row's credential: `github`, `forgejo` and `local` on both axes,
`git` as a forge only, and `jira` as a tracker only. A jira pick also adds the
jira Connector's flake input and `spindrift.connectorData` entry to the generated
`flake.nix` (see [Running jira through its Connector](#running-jira-through-its-connector)).
A third-party Connector is offered the same way through `-connector`; see
[Quickstart and a third-party Connector](#quickstart-and-a-third-party-connector).

- **`github`** (default) — the label lifecycle described above.
- **`local`** — a private, file-based tracker; see [Local issue
  tracker](#local-issue-tracker-issue_trackerlocal) below.
- **`jira`** — dispatch state maps to the project's native workflow via a
  configurable status mapping. `JIRA_STATUS_MAPPING` is a JSON object from
  canonical dispatch state to Jira status name, e.g.:

  ```json
  { "dispatchable": "To Do", "inProgress": "In Progress", "complete": "Done", "failed": "Blocked", "ambiguous": "Blocked" }
  ```

  A value may instead be an object naming the status and a resolution to
  send with the transition:

  ```json
  { "complete": { "status": "Done", "resolution": "Done" } }
  ```

  `status` is required and `resolution` is optional; the object takes no
  other fields, and a malformed one fails the eval-time parse and launcher
  startup alike. Use the object form when the transition into that status
  has a screen that requires Resolution, as Done transitions in
  company-managed workflows often do: a bare transition POST gets a 400
  there, which the label fallback cannot absorb. Before posting any
  transition the adapter reads its field metadata, and if a required field
  without a default is still unset it fails naming the field(s), posting
  nothing and **not** falling back to a label: only an unavailable
  transition falls back. A mapped `resolution` on a transition whose screen
  has no Resolution field fails the same way, since Jira would reject it. The resolution also matters
  for what the adapter later reads back: its closed-not-planned reading
  (the tuning cooldown, closed-finding dedup) comes from the issue's
  resolution (`Won't Do`, `Won't Fix`, `Declined`). Reads (`ListIssues`,
  the Demand count) match the status name from either form, and plain
  string values behave as before.

  `JIRA_LIFECYCLE` picks how much of the work lifecycle the mapping owns.
  The default, `hybrid`, is described next; `status` is [described
  below](#jira-lifecycle-status). The knob governs the work states only.

  Under `hybrid`, `TransitionState` performs the matching workflow
  transition. When a state has no entry in the mapping, or the mapped
  transition is not available on the issue's current workflow (its
  next-status editor screen doesn't offer it), the launcher **falls back to
  swapping the same lifecycle label**
  (`ready-for-agent` / `agent-in-progress` / `agent-complete` / `agent-failed`,
  same knobs as the `github` tracker) so the lifecycle always makes progress
  even on an unmapped or restrictive workflow. `ListIssues` matches either the
  mapped status or the fallback label, so issues stuck on the label are never
  lost, and orders results by Jira's `created` timestamp (the canonical order
  for this backend, in place of GitHub's issue-number order).

  The `ambiguous` key moves the card on an ambiguous-spec halt
  (`status=ambiguous`); under `hybrid`, unmapped, or with the transition
  unavailable, the halt applies the `agent-ambiguous-spec` label as on `github`. There is no
  `recoverable` key: settle never reaches that state on any forge Jira pairs
  with. Two keys may map to the same status only if they are `failed` and
  `ambiguous`, since both terminals mean a human must act (one Blocked
  column). Any other duplicate (status names compared case-insensitively;
  startup folds Unicode like the claim check, the eval-time check ASCII only)
  fails at eval and at launcher startup, naming both keys: `dispatchable`
  sharing with `inProgress` would make every ready card look claimed. Listing
  either of the two on a shared status returns both, as `ListIssues` matches
  by status; nothing in the dispatch loop needs to tell them apart.
  Recover's `Failed` listing also returns ambiguous cards on a shared status;
  they drop out only because an ambiguous halt has no landable bundle and no
  ready self-report, so recover relies on its eligibility check.

  The adapter implements no close, so for a merged PR and an
  already-resolved outcome alike the `complete` entry decides whether the
  issue closes. Map it to a Done-category status and the transition closes
  the issue. Map it to a status outside the Done category (say
  `"In Review"`) and the issue moves there and stays open, without
  `agent-complete` — a successful native transition adds no fallback
  label. Under `hybrid`, leave it unmapped, or its transition unavailable,
  and the label fallback above leaves it open wearing `agent-complete`.

  Dependencies resolve from **native Jira issue links** (the built-in
  `Blocks` link type's "is blocked by" direction) rather than prose parsing.
  The `github` tracker resolves the same way in principle — native
  issue-dependencies relationships first — but falls back to its
  `## Blocked by` / `depends on #N` body conventions when the native lookup
  is empty or unavailable (older GHES, missing token scope, API error); Jira
  has no such fallback.

  A cross-repo blocker is a real blocker, never read as a same-repo issue
  number. The `github` tracker accepts it as a `## Blocked by` bullet
  `owner/repo#N`, an issue or PR URL, or a Markdown link (judged by its URL's
  repo), and as a native cross-repo dependency, which the Connector reports as
  `owner/repo#N`. A URL on the tracker's own host reads like `owner/repo#N`.
  A URL on any other host, or on a tracker that names no host, holds the
  dependent and prints `unresolvable blocker https://host/owner/repo#N: on
  another host (host), not this tracker's; holding`, even when its path is
  the Target repo's. A ref that names the Target repo itself yields the local
  number. An inline `depends on other/repo#7` still yields nothing. The
  blocker is satisfied only when its issue is closed, and held while it is
  open; a PR ref (`/pull/N`) is read through the issues endpoint, so it
  resolves by its closed state, with no merge check. This instance does not
  dispatch the other repo, so the agent-PR lookup and the seed-branch check
  do not apply. The read uses the tracker's own credential, so a repo it
  cannot see holds the dependent, with an `unresolvable blocker
  owner/repo#N: <error>; holding` notice. The read returns only the issue's
  state: a foreign title, body, or label never reaches a prompt. A
  Connector-backed tracker judges a URL's host against its API host, so
  where that differs from the web host (for example `api.github.com`), even
  an issue URL on the web host holds as unresolvable; use the short
  `owner/repo#N` or `#N` form there. A dependent in another repo is
  not dispatched here, so a native dependency in that direction is dropped
  with a warning.

  Only `github` can read another repo's issues. A tracker that cannot holds
  the dependent and prints `unresolvable blocker owner/repo#N: this tracker
  cannot read another repo's issues; holding`. Forgejo native cross-repo
  dependencies, and any `owner/repo#N` bullet on Forgejo or `local`, take
  this path. Jira's native cross-project links (`OTHER-123`, within one site)
  are read like any other Jira issue. `local` has no cross-project concept.
  See [ADR 0078](adr/0078-a-cross-repo-blocker-resolves-closed-only-through-a-read-only-session.md).

  Every operator-facing blocker rendering — `preview`'s blocker annotations,
  a selective dispatch's blocked-skip notices, and the blocked-claim marker
  (and the release comment posted from it) — tags each ref with the source
  it resolved from: `(native)` for a tracker's native relationship, `(body)`
  for a body-text ref. `jira` refs always render `(native)`; `local` refs
  (no native concept) always render `(body)`; `github` renders whichever the
  precedence above actually used for that issue, so drift between a stale
  body section and changed native links is visible instead of silent.

  The agent's prompt input is the issue's summary, its description, and the
  last 10 comments, attributed, through the adapter's comment lister, the same
  as `github` and `forgejo`. `JIRA_INCLUDE_COMMENTS` is a deprecated no-op: it
  once inlined an unattributed copy of the thread into the description, which
  was removed (issue #3747), and it no longer changes what the agent sees.
  Jira comments carry no author association, so once the vetted-transcript
  filter (#382) applies none of them will reach the agent: answer an
  `agent-ambiguous-spec` or `agent-research-unclear` question by editing the
  description (see the [Threat model](#threat-model)).

  The adapter files issues host-side, so a finding relayed to the host (a
  Filer's or a butler Chore's) lands in the Jira project, not the GitHub
  repo (it implements `PostIssue`). Each one is created in `JIRA_PROJECT_KEY`
  with the issue type `JIRA_ISSUE_TYPE` (default `Task`), the finding's title
  as the summary, its body converted to wiki markup as the description, and
  exactly the labels the caller asked for. The type must exist on the
  project: a create Jira rejects, for an unknown type or a required field
  spindrift does not fill, is an error, and settle records the finding as
  `(filing failed)` with its body kept. Spindrift fills project, summary,
  issue type, description and labels; Jira defaults the reporter.

  The dedup marker (the body's last `<!-- spindrift-dedup: ... -->` line)
  is not left in the description, where a human would see it. The adapter
  moves it into the issue property `spindrift.dedup`, set in the same
  create request, and every read of an issue or the backlog (both search
  APIs) requests that property and puts the marker back as the body's last
  line. The dedup index and the tuning hold therefore see the body as they
  do on `github`. Setting the property on create and reading it in search
  results are confirmed against Jira Cloud's API reference only; Server/Data
  Center is untested.

  Config: `JIRA_BASE_URL` (site base URL), `JIRA_PROJECT_KEY`,
  `JIRA_ISSUE_TYPE`, `JIRA_STATUS_MAPPING`, and `JIRA_LIFECYCLE` (`hybrid`
  by default, or `status`) are non-secret, set via
  `issues.jira`
  (baked) or their env vars (runtime) — see the [flake options
  reference](flake-options.md). The jira Connector does every call
  ([Running jira through its
  Connector](#running-jira-through-its-connector)), authenticating with
  `JIRA_TOKEN` (a secret env var) and `JIRA_EMAIL`, Basic: a Cloud API token
  and account email, or a Server/Data Center password or token and username,
  not a Bearer PAT. `JIRA_DEPLOYMENT` (`cloud` by default, or `server`;
  `issues.jira.deployment`) selects the Connector's API dialect: `cloud` is
  Jira Cloud's search APIs, listing pages `GET /rest/api/2/search/jql` by
  `nextPageToken`; `server` keeps Server/Data Center's `/rest/api/2/search`
  paged by `startAt`. A Server/Data Center site must set `server`; unset means
  Cloud. `JIRA_EMAIL` does not affect the dialect.
  `spindrift doctor`'s `Probe()` check validates Jira auth and reachability
  independently of the GitHub Code Forge probe. Two more rows read the
  project's create metadata: `issue-type` (required) fails when
  `JIRA_ISSUE_TYPE` is not offered by the project, naming the types that
  are; if the metadata cannot be read at all (a permission gap, say) it
  reports degraded instead. `issue-type-required-fields` (advisory) warns
  and lists any required create-screen field with no default that
  spindrift does not fill, since filing would fail on it. A third row,
  `status-mapping` (required), reads the project's workflow statuses and
  fails when `JIRA_STATUS_MAPPING` names a status the workflow lacks
  (compared case-insensitively), in either `JIRA_LIFECYCLE` mode; an
  unreadable statuses endpoint reports degraded instead, and an empty mapping
  makes no call.

  Several instances can share one Jira project through `ISSUE_ROUTE`;
  see [Routed deployments](#routed-deployments), which also covers why
  `complete` should map to a status outside the Done category.

  <a id="jira-lifecycle-status"></a>With `JIRA_LIFECYCLE=status` the
  mapped status is the whole work state, for a board that wants no
  spindrift labels on its cards:

  - Every work state (`dispatchable`, `inProgress`, `complete`, `failed`,
    `ambiguous`) must be mapped. A mapping that leaves any out fails the
    eval-time check and launcher startup alike, naming them
    (`JIRA_LIFECYCLE=status: JIRA_STATUS_MAPPING must map every work state;
    unmapped: ...`); an unknown mode fails the same way.
  - `ListIssues`, the daemon's Demand count and the claim's already-claimed
    check match the mapped status only, never a label.
  - No lifecycle label is ever applied. A claim and a successful transition
    still strip stale lifecycle labels, best-effort, so a board migrating
    off `hybrid` sheds them as its cards move.
  - A mapped transition the workflow does not offer is a refusal, never a
    fallback. Settle posts `spindrift could not move this issue: issue X
    could not move from status "A" to "B": the workflow offers transitions
    to "C", "D"` as a comment on the issue and settles the Record with
    reason `transition-refused`, whose note keeps the reason and note it
    displaced (see [Stats](#stats)). A refused claim and a refused move back to
    `dispatchable` (an abort) post the same comment. A
    dispatch process comments an unchanged claim refusal once, but a
    wave, one-shot or daemon-spawned run starts fresh, so each such run
    posts it again until the workflow offers the transition. Only a
    successful claim clears that memory, so a card that leaves the
    dispatchable listing and returns with the same refusal is not
    commented again. The `doctor` `status-mapping` row catches a mapped
    status the workflow lacks ahead of time.

  To migrate, map every work state, then set `JIRA_LIFECYCLE=status`
  (`issues.jira.lifecycle = "status"` in the flake). Research states are
  unaffected.

  A [research dispatch](#research-dispatch)'s states — its queue, its claim,
  and its verdict terminals (`recommend` / `reject` / `unclear`) — ride the
  label-fallback mechanism in both `JIRA_LIFECYCLE` modes: they match and swap the
  `agent-research-*` labels, never a Jira workflow status. The research
  tracker is built without `JIRA_STATUS_MAPPING`, so the work mapping never
  moves a researched issue's status or pulls work issues into the research
  queue (issue #4919). `JIRA_STATUS_MAPPING` has no research-state keys,
  and none are planned: jira-native workflow-status mapping for research
  states is deferred until a Jira user exists (ADR 0022). The `local`
  tracker maps research states the same way it maps work states, through
  its frontmatter `state` field.

  A research verdict on Jira is host-posted, as on every tracker. The Box
  has no Jira client and the Connector's credentials never reach it, so the
  verdict relays through the Launcher (`SPINDRIFT_COMMENT`, OUTCOME
  `landing=none`), and a run whose relayed verdict is missing fails to
  `agent-research-failed` instead of applying a bare verdict label (issue
  #5245). Linked Jira issues are read through `driver-exec signal issue`
  like any other tracker's (issue #6894).

  A blocked work run's progress comment is host-posted on Jira too: the IF
  BLOCKED step tells the agent to put what's done and what remains in the
  `SPINDRIFT_OUTCOME` `note=` field, and settle posts that note to the Jira
  issue (issue #5263).

  Because comments and issue filing both post host-side, the `jira` row
  carries `hostPostingCapable`, so `BOX_FORGE_AND_ISSUE_ACCESS=read-only`
  is legal with Jira when paired with a `github` or `forgejo` Code Forge
  (issue #6355; see [Read-only
  Box](#read-only-box-box_forge_and_issue_accessread-only)), or the plain
  `git` Code Forge (issue #6898).

  Every comment body the adapter posts (research verdicts, blocked-run
  notes, settle comments) is converted from Markdown to Jira wiki markup
  first, since the v2 API renders wiki markup. Constructs outside the
  supported subset pass through as text. Code-span contents have Jira's
  markup characters backslash-escaped and backslashes sent as `&#92;` so
  they render literally, though that rendering is not yet checked against a
  live Jira instance (issue #6358). `<!-- spindrift-... -->`
  marker lines pass through verbatim (issue #6348), except the research
  marker: wiki markup has no comment syntax, so it would render as text.
  The adapter strips that line and posts it as a `spindrift-research`
  comment property instead; reading comments requests
  `expand=properties` and restores the marker as the first line of any
  comment carrying the property (issue #6351). Comments without it read
  back unchanged.

- **`forgejo`** — a Forgejo/Gitea REST API adapter; Codeberg is the default
  instance, set via `FORGEJO_BASE_URL` (default `https://codeberg.org`, so a
  self-hosted Forgejo/Gitea instance just re-points it). `FORGEJO_TOKEN` is a
  secret env var, a Forgejo/Gitea API token used with the Bearer/`token`
  auth scheme; `GH_TOKEN` is needed only when the other side of the pairing
  is GitHub or the forge is tokenless. Label pre-checks also resolve labels
  defined on the repo's owning org, not just the repo itself, which needs
  the token's `read:organization` scope; without it, org-only labels go
  unseen and the launcher warns once per client. Quickstart installs no
  Connector sandbox, so for forgejo it probes the token against the tracker
  alone and defers its finish-line checks to `spindrift doctor`, as for
  `github`.

  Dispatch state uses the same label lifecycle as `github` (`ready-for-agent`
  / `agent-in-progress` / `agent-complete` / `agent-failed`, same
  `LABEL`/`IN_PROGRESS_LABEL`/`FAILED_LABEL`/`COMPLETE_LABEL` knobs) — Forgejo
  has no native workflow-status concept to prefer over labels, unlike Jira's
  status mapping.

  Dependencies resolve from Forgejo's native issue-dependencies API first,
  falling back to the `## Blocked by` / `depends on #N` body-text convention
  when the native lookup is empty or unavailable — the same precedence and
  `(native)` / `(body)` source tagging as the `github` tracker.
  A dependency into another repo holds the dependent as unresolvable, because
  `forgejo` cannot read another repo's issues yet.

  Config: `FORGEJO_BASE_URL` is non-secret, set via `issues.forgejo.baseURL`
  (baked) or its env var (runtime) — see the [flake options
  reference](flake-options.md). `spindrift doctor`'s `Probe()` check
  validates the token and instance reachability independently of the GitHub
  Code Forge probe.

  Forgejo comments carry no author association, so once the vetted-transcript
  filter (#382) applies they count as untrusted and never reach the agent
  (see the [Threat model](#threat-model)). From then on, answer an
  `agent-ambiguous-spec` or `agent-research-unclear` question by editing the
  issue body, not in a comment.

  The Forgejo adapter refuses a PR URL whose owner/repo differs from the
  configured repo (compared case-insensitively; the host is ignored), so a
  Record or in-flight run holding a pre-rename/transfer `html_url` errors
  instead of resolving by index; settle's late-merge sweep warns and skips it.

#### Quickstart and a third-party Connector

`nix run github:jordansmall/spindrift#quickstart -- -connector <flake-ref>`
sets up a Consumer with a third-party Connector from its flake reference (see
[Authoring a Connector](#authoring-a-connector)). Quickstart evaluates the
flake's exported `connectorData`, so the Connector needs no output of its own
for this. It refuses, naming the cause, before it prompts or writes anything:

- a flake that exports no `connectorData`
- a row under a first-party backend name (`github`, `forgejo`, `jira`, `git`, `local`, or any other first-party backend name)
- a row with no backend (a `module` only)
- invalid `axes` (empty, unknown, or a duplicate axis), or a name that does not match `^[a-z][a-z0-9-]*$`
- a name that is an input the Consumer flake already declares (`nixpkgs`, `flake-parts`, `spindrift`, `self`)
- an `identity` that names no knob the Connector owns, or a `base` or knob-key `gitRemote` that names neither one of its knobs nor a core knob a Consumer configures, a flake setting or a secret (Core resolves any env-schema key, the Box-internal ones included; quickstart refuses one a Consumer cannot configure)
- a forge-axis Connector that declares no Git remote
- a knob whose `env` is not a shell variable name (`^[A-Z_][A-Z0-9_]*$`), since `harness.env` is shell-sourced
- a control or format character (a bidi override, say) in `displayName`, `scheme`, `gitRemote`, or a knob default, since quickstart prints that text and writes it into the shell-sourced `harness.env`

The Connector is offered, and pre-selected, on each axis its row declares and
no other: a tracker-only Connector is not offered as the Code Forge. Its
credential variable is core's `<NAME>_TOKEN`; quickstart reuses it from the
environment or asks for it masked. It writes:

- the flake input, `url = <flake-ref>` with `inputs.core.follows = "spindrift"`,
  and `spindrift.connectorData = [ inputs.<name>.connectorData ];` in
  `flake.nix`
- the Connector's knobs in `harness.env`, the credential filled in and each
  defaulted knob commented out
- a core knob its `base` or `gitRemote` names: a settings knob goes in
  `flake.nix`'s `spindrift` settings block at its path, under the Connector's
  backend header and commented out at its default (for example
  `# issues.forgejo.baseURL = "https://codeberg.org";`), and one with no
  default (`issues.jira.baseURL`) must be set there before the row applies; a
  secret goes in `harness.env` as a blank line to fill in. A settings knob never goes
  in `harness.env`, since the launcher refuses one set in the environment
  (exit 6)

The first-party stanzas stay generated as before. After writing, quickstart
prints the Connector's whole grant: its Routes with their headers and
documents, the credential variable and scheme, identity, base, Git remote and
axes. It then asks `Accept this grant into spindrift-connector-routes.json?
[y/N]`. Yes merges the Connector's entry into the baseline, keeping every other
Connector's entry, and the closing `git add` reminder names the file. No leaves
the setup written, skips the image build and names `nix run .#connectors-accept`
as the way to accept it later ([Reviewing a widened
grant](#reviewing-a-widened-grant)).

#### No in-Box forgejo tooling

The Box carries no forge CLI: the image ships neither
[`fj`](https://codeberg.org/Cyborus/forgejo-cli) (forgejo-cli) nor `gh`, and
`box` runs no CLI setup. A Box holds no forge token (issue #6900), and no
shipped fragment tells the agent to run a forge CLI (the [in-Box forge CLI
allowlist](in-box-forge-cli.md) is empty). Every forgejo read and write is
host-side: the launcher reads the issue, linked issues and duplicate searches
for the Box through the Signal socket, relays its comment, verdict and PR
intents, and opens the draft PR itself.

The launcher opens the PR with a `WIP: ` title prefix, a draft it flips ready
on CI green, then handles per [`MERGE_MODE`](#runtime-configuration) and the
[merge guard](#merge-guard) (the forgejo PRForge surface, [ADR
0038](../docs/adr/0038-the-forgejo-backend-decision-set.md)).

`forgejo/filer-dedup.md` searches through the Signal socket's
`issue-search` verb rather than REST (issue #6895); the host drops results that
do not carry a closed search's label, because Forgejo ignores a `labels=` name
the repo does not define.

#### Forgejo integration harness

The httptest contract suite (the Connector's conformance check) pins
the adapter's behaviour against a fake that mirrors their own expectations back
at them — fast, hermetic, and part of the default gate, but structurally unable
to catch an adapter drifting from Forgejo's *real* wire format, because the fake
drifts along with it. The **integration harness** closes that gap: it boots a
throwaway Forgejo from its published OCI image, seeds a repo, an issue, and
both label families, and drives one real dispatch loop — claim, work, PR, merge,
complete — through the real IssueTracker and CodeForge/PRForge, asserting the
canonical lifecycle at each step. A deliberate API-shape regression in the
Connector (a renamed JSON tag, a changed REST path)
fails the harness where the contract suite stays green.

It is **opt-in**: it lives behind the `integration` build tag, so a plain
`go test ./...` never compiles it, and it self-skips wherever no container
daemon is reachable (including this repo's own dogfood Box, which has none).
`nix build .#checks-inbox` does compile the tag, but only through
`launcher-go-seam-test` (below), where this test skips like any other. Run it
explicitly, **pre-release or on demand**, on a host with `podman` or
`docker` and network egress to pull the image:

```sh
wasm=$(nix run .#connector-dev -- forgejo build --no-link --print-out-paths)/forgejo.wasm
routes=$(nix eval --impure --json --expr '((import ./connectors/forgejo).lib.connector { core = import ./core; }).routes')
cd cmd/launcher
SPINDRIFT_BACKEND_CONNECTOR_WASM=$wasm SPINDRIFT_BACKEND_CONNECTOR_ROUTES=$routes \
  go test -tags integration -run TestForgejoIntegration ./internal/forge/forgejo/
```

Run it from the repository root. The two Connector variables name the built
forgejo Connector and its Route table, as `connectors/forgejo`'s
`connector-forgejo-conformance` check exports them. The test needs them, since
the tracker and the Code Forge are both the Connector's (see [The forgejo
Connector](#the-forgejo-connector)). Without the variables it skips and the run
reports green having tested nothing.

The one `go test` run boots, seeds, runs the loop, asserts, and tears the
container down — no external service and no credential beyond the throwaway
admin account the test itself creates inside the disposable, localhost-only instance. The image
defaults to `codeberg.org/forgejo/forgejo:11`; set `SPINDRIFT_FORGEJO_IMAGE` to
pin a different tag or a local mirror.

##### Seam tests

Seam tests (issue #4280) are `integration`-tagged Go tests that read the
artifacts Nix renders (`nix/seam-fixtures.nix`: the run-input document, the
contracts, the preambles) instead of hand-written copies. The `seamtest`
package resolves them from `SPINDRIFT_SEAM_FIXTURES_DIR`, else by running
`nix build .#seam-fixtures`, so `go test -tags integration ./...` from
`cmd/launcher` in the devshell builds them automatically and skips where `nix` is absent. `nix flake
check` and the in-box `nix run .#gate` (the same set as `nix build
.#checks-inbox`) both run them through
`launcher-go-seam-test`, which sets the variable to the built store path. The
bats checks export the same variable and `tests/helper.bash` reads the
contracts and preambles from it, so both suites test one set of bytes.
`seam-fixtures-names-match-resolver` pins the Nix names against
`cmd/launcher/internal/seamtest/fixtures.json`. There is no `code-comments`
contract fixture: that policy was inlined into the prompts (#3505), so no
rendered file exists to read.

The `piseam` package (issue #5478) is a second kind of seam: it runs the
locked `pi` binary against a stub OpenAI-compatible Provider and asserts the
facts the pi Driver depends on (invocation flags, effort suffix, session
resume, trust, the subagent extension, exit and retry behaviour). `pi` comes
from `SPINDRIFT_PI_BIN`, which `launcher-go-seam-test` sets, else from `nix
build` of the flake's locked `nixpkgs#pi-coding-agent`; with neither the tests
skip. Setting `SPINDRIFT_PI_CAPTURE_DIR=<dir>` makes each run write pi's raw
JSON event stream to `<dir>/<TestName>.jsonl` (subtest slashes become `_`; a
later run in the same test is `<TestName>.<n>.jsonl`),
which is how Pass logs are captured from the locked version.

#### Routed deployments

A Jira team with N repos runs N spindrift instances, one per repo, each
with its own `issues.route` (`ISSUE_ROUTE`) and all against one Jira
project ([ADR
0075](adr/0075-one-tracker-scope-feeds-many-target-repos-through-an-issue-route.md)).
The [`ISSUE_ROUTE`](#runtime-configuration) row has the exact semantics;
this section is the setup checklist.

- **Route kinds.** Every first-party tracker declares `label`, and Jira
  adds `component`. Selectors in one route combine with AND: a ticket must
  match every pair.
- **Disjoint routes.** No ticket may match two instances' routes. The
  Jira claim is read-then-write, not atomic, so overlapping routes can
  double-claim a ticket.
- **Every ticket needs a routing value.** A ticket that matches no route
  sits unclaimed, and nothing reports it. Check each instance's startup
  log line, `daemon: <kind>: ISSUE_ROUTE "<route>" matches <n> ready
  issue(s)`; it prints zero too, so a `0` for a queue you expected to
  hold work means the route value is wrong or unused.
- **Startup probe.** Before the runner starts, a routed Daemon runs each
  queue's routed query once. A tracker rejection is fatal: the Daemon
  halts as `config-invalid` with `<kind>: ISSUE_ROUTE "<route>":
  tracker rejected the ready query: <error>` (a resumed self-update
  rolls back instead). An empty route skips the probe, and only queues
  counted by a tracker probe run it; a queue with no Demand source is
  not probed, gets the Daemon's warning saying so, and is scheduled from
  child exits.
- **Status mapping.** Map `complete` in `JIRA_STATUS_MAPPING` to an In
  Review-style status, and let Jira's GitHub integration plus Automation
  close the ticket on merge. The agent branch is `BRANCH_PREFIX` plus
  the issue key (default `agent/issue-ENG-123`), so Jira's GitHub
  integration links the PR with no extra setup. If `complete` maps to a
  status in the Done category, the Daemon warns at startup (`the
  complete status is in the Done category`) and does not halt: a green PR
  still awaiting review then closes the ticket and releases cross-route
  dependents before it merges. A tracker that cannot report status
  categories skips the check silently, and a failed read logs `could not
  check the complete status's category` instead, so no warning does not
  by itself prove the mapping is outside Done.
- **Cross-route blockers.** A blocker is read by key, unrouted, and
  satisfied only when its issue closes, not when the other instance
  moves it to `complete`. A ticket blocked on another route's ticket
  waits for that ticket to close, which is why `complete` must not close
  the ticket early.
- **Cross-repo work.** The routed Box is told its Target repo
  (`REPO_SLUG`). A ticket whose spec needs changes in another repo halts
  the way the pre-implement gate does, possibly after scouting, as
  `agent-ambiguous-spec` (the mapped `ambiguous` status under
  `JIRA_LIFECYCLE=status`), asking a human to split it into per-repo
  routed tickets linked as blockers.

#### Merge guard

Between CI going green and the merge itself, the launcher checks the PR's
changed file paths against `MERGE_GUARD_PATHS` — a comma-separated glob list,
matched against every added, modified, and deleted path. A hit **downgrades
that merge to manual, regardless of `MERGE_MODE`**: no merge happens, a PR
comment names the matched path(s) and the knob, and the issue lands at
`agent-complete` with a merge-blocked-style note — the same outcome as a
merge failure after green, and no demotion to `agent-failed` unless the
guarded PR's ready flip keeps failing (`mark-ready-failed`). The guard
downgrades, it never blocks: the cost of a hit is one human read.

The default is:

```
.github/**,.forgejo/**,**/CLAUDE.md,**/AGENTS.md,.claude/**,.opencode/**,.pi/**,spindrift-connector-routes.json
```

— CI config for both forges plus the instruction surface (`CLAUDE.md`, `AGENTS.md`,
`.claude/`, `.opencode/`, `.pi/`), and the Consumer's accepted Route baseline
`spindrift-connector-routes.json` (ADR 0073). The CI config and instruction
files are a cross-run persistence vector: a poisoned instruction file merged
once feeds every future Agent as trusted input on its next fresh clone, so the
default set is deliberately broad. Editing the baseline accepts a Connector's
wider grant on the Operator's behalf, so that is a human's call too.
Setting `MERGE_GUARD_PATHS` replaces the whole default: a Consumer who
overrides it must restate `spindrift-connector-routes.json` in the list, or
the baseline goes unguarded. Setting `MERGE_GUARD_PATHS=""` disables the guard
entirely — an explicit opt-out; the operator owns the consequences.

**Tuning-provenance hold.** A second, independent check runs after the path
guard: the launcher reads the issue the PR closes, and if it is a finding
of a Chore whose catalog row sets `mergeByHand` (ADR 0070) — today only
tuning, whose findings wear `agent-tuning-finding` (ADR 0062) — the merge
downgrades to manual regardless of `MERGE_MODE`, `MERGE_GUARD_PATHS`, and the
paths touched, immediate and auto alike. The outcome matches a guard hit: the
PR is flipped ready, the issue lands at `agent-complete`, and a comment on the
PR names the label and says that removing it is the override. The Record
settles with reason `tuning-provenance`. On a tracker where a missing label
is not authoritative (`local`) the Chore's `chore=<name>` term
(`chore=tuning`) in the issue body's last `<!-- spindrift-dedup: ... -->`
marker line holds as well. Everywhere else (`github`, `forgejo`, and `jira`, whose issues
wear labels though it has no label registry) the label alone decides, and
removing it is the deliberate override: the PR then merges normally
even if the body still carries the marker. If the closing issue cannot be
read, the merge is held as a precaution (with a comment on the PR) and
settles `merge-guard-check-error`. Either check alone holds the merge. See
[Create the tuning-finding
label](#create-the-tuning-finding-label-on-the-target-repo).

**Handed off conflict-free under `immediate`.** Under `MERGE_MODE=immediate`,
once a green PR is flipped ready for a human (a path hit, the tuning hold, or
the check error of either), the launcher asks the Code Forge whether it still
merges into its base. An unknown answer gets a short bounded wait, a few
polls `MERGE_POLL_INTERVAL` apart; still unknown, or unreadable, hands the PR
off without the check, and the log says so. A conflicting answer must repeat
on a re-read one `MERGE_POLL_INTERVAL` later, since Forgejo also reports a PR
unmergeable while its asynchronous conflict check runs; the re-read gets the
same bounded wait. Otherwise the PR is handed off unchanged, and the log says
so. A confirmed conflict gets the response an immediate
merge gives one: the PR is demoted to draft, rebased onto the base, the
conflict-resolve Box dispatched if the rebase conflicts, and the new head
awaited until green (a red head draws the post-force-push fix budget), then
restored to ready. The hold's comment follows and the issue is marked
`agent-complete` with the hold's settle reason. A failed response settles as
it would on the merge path: a failed conflict-resolve Box or a resolved head
out of fix budget fails the landing (`agent-failed`, never `agent-complete`),
while a rebase that cannot force-push (`MAX_REBASE_ATTEMPTS=0`,
exhausted push retries, or a non-conflict rebase failure)
restores the PR to ready (issue #7224), posts the merge-blocked comment and
the hold's own guard or tuning comment together, and settles `merge-blocked`;
a restore that keeps failing settles `agent-failed` with reason
`mark-ready-failed` instead.
A PR that is merely behind its base is not rebased here (though on Forgejo a
conflict check outlasting the re-read wait also reads as a conflict), and
drift after the hand-off is not handled.
`manual` and `auto` hand off without the check.

The changed-path list is read **host-side**, the same way the merge gate
reads CI state — never from anything the Box produced — so an injected
Agent following its normal flow cannot make the guard see a clean diff. It
bounds drift, not adversaries. Under the `github` Code Forge, [the launcher — never the Agent — owns the merge
decision](#how-a-run-works). The Agent holds no forge token and the Box ships
no forge CLI, so it cannot run `gh pr merge` itself. The gap the guard does
not cover is a host-side holder of the token (the token that opens the PR can
also merge it) or a misbehaving Connector, either of which can merge without
passing the launcher-side check. See
[ADR 0016](adr/0016-merge-guard-bounds-drift-not-adversaries.md) for that
boundary and the retired two-actor-separation hard mode.

The guard exists on the `github` and `forgejo` Code Forge merge paths (both
implement `PRForge`). The push-only `git` forge has no launcher in the merge
path and therefore no guard at all.

Configure it via `git.merge.guardPaths` (baked) or the
`MERGE_GUARD_PATHS` env var (runtime) — see the [flake options
reference](flake-options.md) for the full knob surface.

#### Two-actor separation (retired)

Two-actor separation (ADR 0016) was the opt-in hard mode that closed the gap
the merge guard cannot: a second machine user for the Box, with a repository
ruleset (GitHub) or branch-protection rule (Forgejo) barring that user from
updating the base branch. It existed because a `read-write` Box held a token
that could merge its own green PR. Issue #6901 removed `read-write`, and no
Box holds a forge token (issue #6900), so there is no Box actor to split from
the launcher's and nothing for a ruleset to rule out. The Box token knobs
(`BOX_GH_TOKEN`, `BOX_FORGEJO_TOKEN`) are removed (issue #6902); see
[MIGRATING.md](../MIGRATING.md). A ruleset on the base branch is still good hygiene
against any other writer, but spindrift no longer needs it.

#### Forgejo Actions dispatch templates

`.forgejo/workflows/agent-dispatch.yml`, `agent-recover.yml`,
`agent-research.yml`, and `agent-research-close.yml` are the Forgejo Actions
mirror of the
`.github/workflows/` control plane described in the [Label
lifecycle](#label-lifecycle) section and the [GitHub App installation
token](#github-app-installation-token-recommended) / [Research
token](#research-token-least-privilege-optional) sections above — same
`issues: labeled` trigger, same label vocabulary (`agent-trigger` fires
dispatch, `agent-recover` fires recover, `agent-research-trigger` fires
research, `agent-research-reject` closes the rejected issue; the same
lifecycle and research label families apply unchanged). What
differs is authentication: Forgejo has no GitHub App model, so there is no
worker-App mint and no `gh-token-refresher` on this backend ([ADR
0038](adr/0038-the-forgejo-backend-decision-set.md)) — each workflow
authenticates with a single, non-expiring `FORGEJO_TOKEN` **repository
secret**, read directly rather than minted per run. Each launcher invocation
selects the forgejo backend on both axes with flags (`--tracker forgejo
--forge-backend forgejo`) and passes `--forgejo-base-url` (falls back to
`https://codeberg.org` via `vars.FORGEJO_BASE_URL || 'https://codeberg.org'`
when the repo variable is unset), since a knob env var exits 6; a job-level
`env:` block sets only `FORGEJO_TOKEN` from the secret.

**Setup steps:**

1. **Enable Actions on the repository.** Codeberg (and most Forgejo
   instances) ship Actions disabled by default — opt in under Settings →
   Actions before any label can fire a run.
2. **Register a self-hosted runner** labelled `self-hosted` (Settings →
   Actions → Runners). Codeberg's shared runners cannot build the agent
   image — it needs Nix and the build is heavy/long — so a self-hosted
   runner is required; provision it with Nix build capability plus `curl`
   and `jq` on `PATH` (the up-front claim, the blocked-release, and the
   park-on-failure steps all talk to the Forgejo REST API through the
   `forgejo-label-swap` composite, and the research-reject close through
   `forgejo-issue-close`, both of which shell `curl`/`jq`, because no forge
   CLI is guaranteed on the runner). If your runner
   carries a different label, edit each workflow's `runs-on: self-hosted`
   to match.
3. **Create the `FORGEJO_TOKEN` repository secret** (Actions secret) — the
   token the workflows read directly, scoped the same as the Forgejo
   backend token documented above (Contents/Pull requests/Issues/Metadata
   RW). Also create the `CLAUDE_CODE_OAUTH_TOKEN` secret, and the
   `AGENT_GIT_USER_NAME` / `AGENT_GIT_USER_EMAIL` repository variables
   (`vars.*`, optionally `FORGEJO_BASE_URL` too) — same secrets/variables
   the `agent-setup` composite action (`./.github/actions/agent-setup`,
   which Forgejo resolves from the checked-out tree the same as GitHub)
   consumes on the GitHub set. The forgejo workflows call it with
   `forge: forgejo`, which skips agent-setup's GitHub-only rate-limit smoke
   (`gh api rate_limit`) and `gh issue edit` claim — both target
   api.github.com, which a Forgejo token cannot authenticate against — and
   claim the issue through `forgejo-label-swap` before the build instead.
4. **Ensure the label families exist** on the repo: the four triage labels
   for dispatch/recover, and — if using research — the `agent-research*`
   family; see [Create the research
   labels](#create-the-research-labels-on-the-target-repo) and `spindrift
   doctor`.

Because Forgejo PATs don't expire, a long run never needs to re-mint: unlike
the GitHub set's App-token machinery, there is no mint step and no
background refresher here — the single `FORGEJO_TOKEN` secret is read once
at job start and used for the whole run.

`.forgejo/**` is already part of the default `MERGE_GUARD_PATHS` glob (see
[Merge guard](#merge-guard) above), so a PR that edits these templates
matches it the same way an edit to `.github/workflows/**` does.

#### Stale-base preflight

A green PR can still be **behind** its base: main may have advanced past a
just-merged sibling whose changes the PR's tested tree never saw, even
though the PR itself carries no textual conflict. GitHub's mergeability check
(`Mergeable`/`ErrMergeConflict`, driving the existing rebase-retry above)
only catches content conflicts, so two individually-green, non-conflicting
PRs can still combine into a broken tree once both land — exactly what
happened when #670 and #672 merged ~90 seconds apart: `f8d9e9b` deleted a
symbol `a463411`'s concurrently-merged tests still referenced, and no check
ever compiled the two together before `launcher-go-vet` failed on `main`
(issue #936).

This preflight is **opt-in via `PREFLIGHT_STALE_BASE`, off by default** (ADR
0028). By default a green-but-behind PR merges as-is — the launcher does not
rebase it, and does not even run the `behind_by` check — trading the rare
cross-PR semantic break above for the throughput of parallel landings that
never pay an extra rebase + CI cycle. The freshness burden instead sits with
the implementor Box, which rebases onto the latest base immediately before
every push. Turn the knob on for deployments that prefer to pay the tax.

> **⚠️ With the preflight on, expect thrashing under high parallelism.** Every
> landing advances `main`, which leaves the other in-flight PRs behind, so each
> one that reaches green gets rebased and re-runs CI — and may be behind *again*
> by the time that CI finishes, triggering yet another rebase. Under enough
> concurrent landings this degrades into near-constant rebase + re-CI churn
> that burns CI minutes and tokens and starves throughput. The durable fix is a
> **merge queue** (GitHub's, or an external one), which serializes and batches
> the "test against the current tip, then land" step so each combined tree is
> built once instead of repeatedly. This is the main reason the preflight is
> off by default: if you run many issues in parallel and cannot put a merge
> queue in front of the branch, leave it off and rely on the worker's pre-push
> rebase, accepting the residual cross-PR-break risk.

When `PREFLIGHT_STALE_BASE` is set, then under `MERGE_MODE=immediate`, before
the first `Merge` attempt, the launcher compares the PR's branch against its
base via GitHub's REST compare API (`behind_by`) — a plain git-ancestry count
between two refs, not GitHub's GraphQL `mergeStateStatus` field, which only
reports `BEHIND` when branch protection requires branches to be up to date
before merging (a setting this project's fine-grained PAT cannot even read, let
alone rely on being enabled). A `behind_by > 0` hit **proactively rebases the
branch and re-waits for CI to confirm green on the rebased tree** (its own
attempt budget off `MAX_REBASE_ATTEMPTS`, independent of the reactive
conflict-retry loop's counters) before merging — so a PR whose rebase no longer
compiles against a freshly-merged sibling is blocked at that point instead of
landing on the strength of its stale green result. A query error is logged and
swallowed rather than blocking the merge; the ordinary `Merge` call surfaces
any real problem through its already-tested error handling.

This is a launcher-side sanity check, not an adversary-proof gate, and it
exists on the `github` and `forgejo` Code Forge merge paths for the same reason
the merge guard does — see [ADR
0026](adr/0026-preflight-stale-base-before-merge.md) for the root-cause
writeup and the trade-off against gating GitHub branch protection or
downgrading every stale PR to manual, and [ADR
0028](adr/0028-stale-base-preflight-is-opt-in.md) for why it is now opt-in.

#### PR review feedback

`PR_REVIEW_FEEDBACK` (flake option `forge.prReviewFeedback`) opts the
launcher into reading a PR's review threads and review summaries as
feedback. It is **off by default** and **GitHub only**: it needs a
`CODE_FORGE` whose backend row sets `prReviewCapable`, and only the
`github` row does today. Turning it
on with `forgejo`, `git`, `local`, or any other forge fails the
Consumer's `nix build` in a `mkHarness` assert, and the
`pr-review-feedback` launch gate rejects a runtime override (the env var
or `--pr-review-feedback`) the same way at launcher startup.

With the knob on, an issue-keyed Dispatch whose issue has an open agent
PR, the one the launcher names to the Box for branch recovery, reads
that PR's review threads and summaries once through `forge.reviewThreads`
and hands them to the Box as `PR_REVIEW_TEXT`. Fix passes reuse that snapshot.
Each item is in one of three states:

- **Open**: an unresolved thread whose last surviving comment does not end
  with the `<!-- spindrift-thread-reply -->` marker. It needs a disposition.
  An outdated thread is kept, marked outdated, with the diff hunk it was left
  on. Resolved threads are dropped.
- **Awaiting reviewer**: an unresolved thread whose last surviving comment
  ends with the marker, so spindrift already replied. It is kept as context,
  labelled, and needs no disposition. A human comment after the marker makes
  it open again. "Surviving" means after the minimized-comment drop: a human
  reply after the marker that a maintainer then minimized leaves the thread
  awaiting reviewer, because the agent never sees the hidden comment.
- **Fresh summary**: a review summary left on the PR's head commit at
  dispatch. It needs a disposition, and it is the only kind of summary Settle
  answers. A summary left on an earlier head is tagged stale and is context
  only. Dismissed, minimized and blank-bodied summaries are not rendered.

A thread block is a heading with the thread's `path:line` (the original line
when the thread is outdated) and its labels, a `Thread id:` line, the
original diff hunk in a fence when outdated, then the comments oldest first as
`author (created-at): body`. A summary block is a
`### Review summary (fresh|stale ...)` heading, a `Review id:` line, and
`author (state, submitted-at): body`. Summaries and threads form one list,
oldest first. Each thread's comments go through the same trust step as issue
comments: minimized comments are dropped, and there is no author filter yet
(#382 will cover both). Comments past a thread's first hundred are paged
in, not dropped. A thread longer than 5,000 comments still fails the read,
and so the Dispatch. The text is capped at 96 KiB: over the cap the newest
items are kept, the oldest dropped first, and a leading line says how many
items were dropped. It stays off argv like `ISSUE_TEXT`, and the main and
reviewer prompts render it in its own fenced `# PR REVIEW` section, marked
untrusted. With the knob off no review read happens.

The `Thread id:` and `Review id:` lines name the id to answer. The prompts
require a disposition per open thread and fresh summary through
`driver-exec signal thread-reply` (see [the signal socket
carrier](#signal-socket-box_signal_carriersocket)), and the reviewer blocks
the review pass on an item left unanswered. At Settle, once the branch push or
relay has succeeded (on the ready path and the adopt path alike), the Launcher
posts one reply per thread disposition other than `no-response-needed` through
`forge.threadReply`, each ending with the `<!-- spindrift-thread-reply -->`
marker. An `addressed` reply ends with "Addressed in <head sha>.": the Launcher
stamps the relayed bundle's tip, the commit it pushed, and the Agent does not
supply it. Settle replies only to threads it reads on that PR through
`forge.reviewThreads`; a thread id from any other PR gets no reply and is named
in the issue note. A failed push posts nothing and drops the buffered
dispositions, and so does blocked work, even when its branch is relayed. A reply
that fails to post is logged and named in one note on the issue; the Settle does
not fail. A Connector without the `forge.threadReply` capability posts nothing
and writes no note, and neither does one that declares it without
`forge.reviewThreads`. Spindrift never resolves a thread: the reviewer does.

A review summary has no thread to reply in, so after the thread replies Settle
posts one PR conversation comment, through the forge's ordinary PR comment
write (`CommentPR`), answering every summary disposition other than
`no-response-needed` whose review id belongs to a fresh summary of the
dispatch-time snapshot. For each answered review, in disposition order, the
comment carries `@<author>'s review summary:`, the review body quoted line by
line, the Agent's body, and for `addressed` `Addressed in <head sha>.` stamped
as for thread replies. A horizontal rule, a footer saying that spindrift does not read
replies to the comment and to answer inline on the code or on the issue, and
the `<!-- spindrift-thread-reply -->` marker come last. The quote is taken from
the snapshot, never from the Agent. A summary id that is not a fresh summary of
the snapshot (stale, dismissed or from another PR) is never answered and is
named in the issue note. Nothing is posted when every summary is
`no-response-needed` or there are none, when the push failed, or when the work
was blocked. A comment that fails to post is logged and named in one note on
the issue; the Settle does not fail. A Connector that returns unsupported for
the comment posts none, and the note names only the summary ids Settle refused
to answer. Settle never reads conversation comments: the push that carries the
answer moves the PR head, so the review stops being fresh and is answered at
most once.

An inline review thread is a sharper injection vector than an issue
comment, since it is pinned to a line and phrased as a change request.
Until #382 lands, whoever applies the dispatch label vouches for every
reviewer on the PR. The summary comment re-quotes reviewer text on the PR.
The reply quotes each answered review body verbatim, so any `@user` or `@team`
mention in it notifies again from spindrift's account; a reviewer can use that
to re-ping people, but only on a PR they can already review.
The `<!-- spindrift-thread-reply -->` marker is a hidden comment anyone can
copy: a human comment ending with it makes its thread read as awaiting
reviewer until someone comments again, a first-pass trade-off [ADR
0080](adr/0080-a-re-dispatch-reads-the-open-prs-review-threads-and-answers-them-in-thread.md)
accepts.

#### Filer

An opt-in subagent, alongside the scout and reviewer, that turns the
non-blocking findings a review surfaces into tracked issues — but only the
ones the work loop escalated for a human, not the whole Non-blocking section.
Off by default; the current, non-deprecated way to opt in sets
`perSystem.spindrift.agents.drivers.<name>.models.roster` (see [`roster`](#subagent-roster))
to `lib/roster.nix`'s `defaultRoster` with `models.filer` set, e.g. in a
Consumer flake:

```nix
perSystem = { inputs, lib, ... }: {
  spindrift.agents.drivers.claude.models.roster =
    (import "${inputs.spindrift}/lib/roster.nix" { inherit lib; }).defaultRoster {
      models.filer = "your-model-id";
    };
};
```

Setting `models.filer` opts the filer in while leaving scout/reviewer/worker
at their defaults. Setting `roster` itself to a hand-authored list instead of
going through `defaultRoster` replaces the whole default roster, not just the
filer entry, so a literal `roster = [ { name = "filer"; ... } ]` silently
drops scout/reviewer/worker too; reach for that only when authoring a full
custom roster. Setting `FILER_MODEL` (empty by default; recommended: the same
model as the `scout` default, see [Default models](#default-models)) is the
older, **deprecated** opt-in — it still works but is superseded by `roster`.
Either way, when neither is set, that's zero behavior change and zero prompt
residue in the rendered issue prompt.

The work loop triages Non-blocking findings before the filer ever
runs. It fixes inline, in the same effort and regardless of round, every
finding whose fix is cheap and in scope for the issue's own acceptance
criteria and the slice as originally authored — nits, smells, dead
code, misleading names, and doc updates for a surface the *original*
slice touches. Lines this branch itself touched in an earlier round's
own absorbed fix count as that surface: they are this branch's own work,
so a finding about them is in scope at every round. What stays out of
scope is surface this branch never touched at all — that pin, not the
round number, is what bounds where the in-scope surface can grow: it
widens with this branch's own fixes, never onto code this branch never
wrote, so round 2 does not simultaneously file more and fix less. It
drops, without filing, a finding that is correct but trivial and out
of scope for the slice, where the floor is worth rather than certainty
(issue #3610), and escalates what genuinely needs a human — a design
trade-off, out-of-scope work, or a change too large to fold in. Scope
decides which outcomes are available at all: on a surface the branch
never touched there is no inline fix to weigh, so a finding it is
merely unsure about is filed rather than fixed, at every round
(issue #3816). Only the tiebreak for an *ambiguous* finding inside the
surface the branch already touched is round-aware (issue #2701): on the
first review round it still fixes inline; from the second review round on
it escalates only when the fix would widen the diff — new behaviour,
a new surface, or an edit large enough to need its own review — and
keeps fixing inline an ambiguous finding whose fix is small and stays
inside what the branch already touches (issue #3611). Deferring is the
safer failure mode where a silently widened diff is the alternative,
and only there; elsewhere filing costs more than the nit does. This
keeps the filer from turning every nit into churn: one issue closed
should not spawn five more. Missing or inadequate tests for new logic are
Blocking, not filer fodder — they are fixed in the current work, never
deferred to an issue. The one exemption is a pure relocation, refactor,
or comment/doc change whose behaviour is already covered under test:
that is Non-blocking (issue #2696), and it goes through the same triage
as any other Non-blocking finding above — it needs neither an inline
fix nor a human, so it is dropped rather than escalated to the filer.

The round-2 tiebreak's narrowing (issue #3611) was calibrated against
measurement, not intuition; the before/after record, including the
after arm's failed `fix`-tier guard (issue #3821), lives in
[issue #3611's round-2 escalation flip
recalibration](measurements/3611-round-2-escalation-flip.md).

When enabled, after the final `APPROVE` verdict and before opening the PR,
the main agent delegates only those escalated findings to the filer. The
filer:

- ensures the `agent-review-finding` label exists on the Target repo
  (idempotent — it creates the label itself, and the host also ensure-creates
  it when it files a relayed finding; this label is separate from the
  four triage labels `spindrift doctor` manages; doctor requires it only for a
  read-only work deployment with a provisioned Filer, where the host files the
  relayed findings);
- searches **all open issues, regardless of label** and skips findings that
  already match — an open issue means the problem is already tracked,
  whether human-filed, `ready-for-agent`, filed via `/to-tickets`, or from a
  prior Filer run;
- additionally treats **closed** issues carrying `agent-review-finding` or
  `agent-research-reject` as suppressing matches — a closed finding is a
  human triage decision (won't-fix, duplicate, already fixed), and a closed
  research rejection is the same class of deliberate dismissal
  (false-positive, not-worth-doing, duplicate) — and is closed for you, by
  [`agent-research-close.yml`](#closing-a-rejected-research-issue), the moment
  the verdict lands; neither is ever refiled. A
  plain closed issue carrying neither label does **not** suppress filing — a
  problem that was fixed and later regressed can still be refiled;
- files one issue per surviving finding (merging only findings that are the
  same change), each with a conventional title, the finding's file:line refs
  and reviewing rationale, a provenance line, and an acceptance-criteria
  checklist. The branch form, `Found by review during #<issue> (branch
  <name>)`, is the primary case — filing happens before the PR opens, and
  `CODE_FORGE=git` / `CODE_FORGE=local` runs never open one at all. The PR
  form, `Found by review during #<issue> (PR <url>)`, is used only when the
  delegation actually supplied a PR URL — the filer never synthesizes one.
  Nor does it invent a branch name: when the delegation omits it, the filer
  reads it from the checkout with `git rev-parse --abbrev-ref HEAD`.

Filed issues carry `agent-review-finding` and **never** the dispatch label
(`LABEL` / `ready-for-agent`) — a human promotes them, the same launch-button
rule that gates every other issue. The PR body then lists the filed issue
URLs instead of the raw findings.

Filing is strictly best-effort: a filer failure or timeout never blocks the
PR or changes the outcome line — the main agent falls back to pasting the
escalated findings into the PR body, exactly as when the filer is off.

The filer's write mechanism is a relay (issue #2019; unconditional since
#4291 removed the orchestrator switch, and since #6901 removed the direct
`gh issue create` path along with `read-write` Box access): the Box can't
create labels or issues, so it prints one nonce-guarded, base64-encoded
`SPINDRIFT_ISSUE_INTENT` stdout line per issue to file, and reports `QUEUED`
rather than `FILED <url>` — the issue isn't filed until the Launcher relays
it, host-side, once the Box exits, so no URL is known yet. The Launcher
re-derives the destination repo (implicit in its own tracker instance) and
always applies the fixed `agent-review-finding` label itself, never the
payload's own `labels` field (the same do-not-trust-the-agent-target
invariant issue #1949 established for the PR-intent/comment-intent
channels). Everything upstream of the write mechanism — the Filer's own
site-key search, conventional-commit titling, merge-vs-split judgment — is
unchanged; only how the filed issue actually reaches GitHub differs, plus one
added host-side backstop described below (`dedupTerms`, issue #3609): before
filing, the Launcher re-checks each intent against the backlog itself — open
and closed alike (issue #3873, since a closed finding was already filed once
and must never be refiled just because it was since closed) — and skips a
repeat that survived the Filer's own search.

The relayed payload's JSON may also carry an optional `type` key, one of the
closed set `bug` | `enhancement` | `chore` (issue #2594, ADR 0041) — the
Filer names a *type*, never a label; the Launcher owns the type→label
mapping and ensure-creates the mapped label best-effort before applying it
alongside whichever provenance label the caller supplies
(`agent-review-finding` on the work path, `agent-research-finding` on the
research path).
The host ensure-creates that provenance label (and `agent-butler-patch` on
the patch rung) too, create-then-recheck like the type label, before posting
the issue. Unlike the type label, a failure here is not best-effort: if the
label still cannot be created (a token without label-create rights), it stays
requested and the filing counts as failed (`failed:<N>`) rather than landing
unlabeled.
Omitting `type`, or naming anything outside the closed set, still files the
issue — just untyped, never rejected — and a label ensure-creation failure
is itself non-fatal, the same best-effort guarantee as the rest of this
channel. Extending the enum is a host-side-only change; the Box can never
smuggle an arbitrary label through this field.

The relayed payload may also carry an optional `dedupTerms` array — one or
more site keys (issue #3609). Unlike `labels`, which stays host-derived,
`dedupTerms` is Box-supplied, the same as `type`. A term is normalized
(trimmed, internal whitespace collapsed, lowercased, and runs of `.`, `:`,
`#`, `/`, `_` folded to a single `:`, so `Type.Field` and `Type:Field` key
the same site; whitespace touching a separator is absorbed into the fold
too, so `Type. Field` also keys as `type:field`; and any leading or
trailing separator is trimmed, so a separator-only term normalizes to
empty, and a term with no letter or digit at all, e.g. `-` or `!!`, also
normalizes to empty) and dropped if it's empty, contains `,` (the marker
line's own field separator), or contains
`--` (which would close the `<!-- spindrift-dedup: ... -->` HTML comment
early) — an intent carrying no usable term after that filter has an empty
key set and never matches, and the run warns on stderr that the intent files
without dedup. Before filing, the Launcher builds a dedup index once per run
— and only once some intent actually carries a usable key, since a payload
with none can match nothing — from the backlog: a tracker that implements
the optional `LabeledBacklogLister` capability (every real adapter — github,
forgejo, jira, local — does) is asked directly, closed then open, for
issues wearing any dispatch kind's finding label (`agent-review-finding`,
`agent-research-finding`, `agent-butler-finding`) or one of the further
labels `doctor.ButlerLabelNames()` adds (`agent-butler-patch`,
`agent-tuning-finding`) or `doctor.FlakeLabelNames()` adds
(`agent-flake-finding`), each with bodies and newest-first; the github
adapter caps each label at a larger scan limit than plain
`ListOpenIssues()` allows, while forgejo, jira and local read every
matching issue; a tracker without the capability (a test fake) falls back
to `ListOpenIssues()` itself, open only, unchanged from before
issue #3873. The closed and the open lookup can each fail independently
without blocking the other — a failed lookup warns and contributes
nothing, the other's issues still index. Each backlog issue's
keys are only the terms recorded in its hidden
`<!-- spindrift-dedup: ... -->` marker line — written by the Launcher itself
at filing time — never its title: two distinct findings can share a
formulaic conventional-commit title, and keying on prose would merge
them. Findings filed before issue #3609 carry no marker, so only the Filer's
own search matches them — a permanent, bounded gap, not a transition period,
and deliberately not backfilled (a guessed key could skip a new finding
without filing anything a human would triage). The marker records the folded form (e.g.
`pkg:file:go:type:field`), so a literal body search for the raw site key
— the Filer prompt's own body search (the Signal socket's `issue-search` verb on
GitHub and Forgejo under `socket`, none on `local`, on Jira, or under the `log`
carrier, where the host's dedup over relayed intents is the whole
check) — may not
match the marker text; the Launcher's host-side dedup is the backstop.
The Launcher appends that marker line to every issue it files,
empty (`<!-- spindrift-dedup:  -->`, which reads back as no keys) when
the intent carried no usable term: the last marker line in a body wins,
so always writing its own is what stops a finding that quotes the marker
format in prose from speaking for the issue's key set. Each intent's keys
are likewise only its own normalized `dedupTerms`, never its title.

Dedup is per site, not per intent (issue #3808): a multi-site finding
carries one key per site, so a hit on one of them proves only that site
is tracked. The Launcher therefore skips an intent — it is never filed —
only when every one of its keys is already covered, and prints one line
on stdout naming every existing issue that covers them — more than one
when the finding's sites are spread across separate backlog issues. An
intent only some of whose keys are covered still files, since the
uncovered site is tracked nowhere else; that partial overlap prints its
own line instead, naming the already-tracked keys and every issue
covering them, and counts as `ok` in the tally below rather than
`skipped`, since it did reach the tracker. The issue it files carries
the already-covered keys in its own marker too, so that site is briefly
named by two issues and the index's last write wins; both are
valid "already tracked" answers, and the next run sees full coverage
and skips, so this converges rather than refiling forever.
The index also grows as the run files its own intents, so two intents in
the same payload that collide dedup against each other too, not only
against the backlog, which is what stops the two review axes from filing
the same defect twice. Within one run only, two keys naming the same file
with overlapping line specs (e.g. `…go:80-83` and `…go:80`) also count as
one site, so the second aliases the first instead of filing again (issue
#4108). An aliased key joins the run's own keys in turn, so the aliasing
chains: `…go:80`, then `…go:80-83`, then `…go:83-90` all collapse onto
the first filing, however long the chain of overlapping ranges grows. Two
keys of the same intent never chain onto each other, though; only keys
from earlier intents count. This aliasing never reaches into the
backlog: two findings a few lines apart in a long-lived file are
distinct there and both still file.

Backlog matching is exact, so a `file:<line>` key is only as stable as
the line it names, and goes stale across runs two ways (issue #3812). A
defect whose line shifts after an unrelated edit gets a new key that
misses the backlog issue's, so it files twice. An unrelated new defect
landing on a line an open or closed finding issue's key already claims
matches exactly, so that key is treated as already tracked: a single-key
intent is dropped, while a multi-site intent still files, covering its
uncovered sites (the per-site rule above). On the two direct filing
paths (`gh`, Forgejo), the Filer's open-issue search is likewise keyed
on the literal line. This is an accepted limitation: there is no fuzzy
or context-hash backlog matching, following #4108's decision that line
aliasing never reaches into the backlog. The mitigation is in the Filer
prompt, which keys on the nearest enclosing symbol (a Markdown site on its
nearest heading's anchor, `file.md:<anchor>`, with each run of spaces and
hyphens folded to one hyphen and a repeated heading taking a `-1`, `-2`
suffix; text above a file's first heading keys on the bare path
`file.md`) and uses a bare line only when none exists. A docs-drift
finding keys its doc site alongside its code site, never instead of it; a
`wrong-code-comment` finding keys on the commented symbol alone, never on the
files it cites as evidence of the contradiction, and a comment that documents
no symbol (a package doc comment, a file header) keys on the bare `.go` path.

The two direct filing paths (`gh`, Forgejo) never reach the Launcher,
so their dedup stays entirely the Filer's own: it runs the open-issue
search above itself (the `issue-search` verb under `socket`; none under
`log`), keyed on the finding's site rather than its prose,
and appends the same marker line to the body it files, keeping the
marker format identical across both write mechanisms.

##### Filing volume on the status output

Every settle that reaches the filing step prints one tally line on the run's
own status output, work path and research path alike:

```
    #1234  filed=ok:2,failed:1,skipped:1,unusable:0
```

`ok` counts the issues actually filed; `failed` counts the filing attempts
that errored, so a run that tried and failed does not read as a quiet run;
`skipped` counts an intent the Launcher's own dedup index caught before it
ever reached the tracker (issue #3609) — a duplicate that never became an
API call, so it belongs in neither of the other two; `unusable` counts an issue the
tracker filed but whose returned URL failed core's check, so it exists and is
never refiled, and is not a failure. The line prints even
when nothing was filed (`filed=ok:0,failed:0,skipped:0,unusable:0`), which is what
makes "reached filing, filed nothing" distinguishable from a run that never
got that far and prints no tally line at all. That makes the
findings-per-run rate readable straight off a dogfood log or a dispatch
summary, without querying the tracker (issue #3608). The value is a
comma-joined set of `name:count` pairs, parsed by name, never by position —
which is exactly what let `skipped` slot in here as one more pair rather
than a breaking format change, and lets the next added count do the same.

##### Research filing

The Filer also backs the research Dispatch kind (see [Research
dispatch](#research-dispatch)): whenever a research run — ordinary or
`--self-contained` — has
the Filer provisioned (same `models.filer` roster switch as above, no
separate research knob), both research prompts render a filing step letting
the researcher hand any finding worth tracking, beyond the issue's own
verdict, to the filer subagent. Research filing is relay-only, like the work
path's. The filer emits one
`SPINDRIFT_ISSUE_INTENT` line per finding; the Launcher files each host-side
after the Box exits, applying `agent-research-finding` (not
`agent-review-finding`) and a `Filed from research on #<N>` backlink to the
filed issue's body.

Once the Filer is provisioned, the research verdict comment relays through
the Launcher (`SPINDRIFT_COMMENT`) as well, as it does without one. The
Launcher files each intent first, appends a "Filed issues" section
listing the real URLs — or, for a filing that failed, an inline
title-and-summary bullet — right after the comment body, then posts the
combined comment host-side in one call, so the researcher never fabricates
an issue URL itself. An intent the host-side dedup check (dedup.go, issue
#3609) matches against an already-filed finding — open or closed (issue
#3873) — is never filed at all, and gets its own "## Skipped
(deduplicated)" section instead, naming every reference it matched, possibly
several and of either kind in one line — matched issue numbers, and/or
titles of peers this same run filed moments earlier — so a run where every
finding dedups still says so in the posted comment, rather than appending
nothing (issue #3811); the work path posts that same section as a
standalone comment of its own, since gate.go has no filed-issues comment to
append it to, so a dedup skip is visible in the tracker artifact on both
paths. Without the Filer provisioned, the filing step and its "plus, when
the Filer is provisioned" closing reference both vanish from both research
prompts, and the verdict comment still relays through the Launcher, with no
"Filed issues" section.

Override the filer's system prompt the same way as `scoutPrompt`/
`reviewPrompt`: the `filerPrompt` `mkHarness` argument (image rebuild), or
`--prompt-dir` at runtime (zero-rebuild, works regardless of which
caller baked the image).

#### Create the labels on the Target repo

`gh issue edit` cannot invent a label, so all four must already exist on the
Target repo. `spindrift doctor` checks this and, in interactive mode, offers to
create any missing labels. To create them manually:

```sh
gh label create ready-for-agent   --repo owner/repo --color 0075ca --description "Fully specified; ready for an AFK agent"
gh label create agent-in-progress --repo owner/repo --color e4e669 --description "An AFK agent is actively working this issue"
gh label create agent-complete    --repo owner/repo --color 0e8a16 --description "Agent work merged and green"
gh label create agent-failed      --repo owner/repo --color d93f0b --description "Box failed or blocked, or its PR could not land; needs human triage"
```

#### Create the research labels on the Target repo

The standing-queue, in-progress, and crash-triage labels (`agent-research`,
`agent-research-in-progress`, `agent-research-failed`) are a fixed,
non-configurable vocabulary — `agent-research.yml` keys off
`agent-research-trigger` plus these names directly. The three
verdict-terminal labels below them are the compiled *default* vocabulary;
see [Configuring the research verdict vocabulary
(`RESEARCH_VERDICTS`)](#configuring-the-research-verdict-vocabulary-research_verdicts)
to change the verdicts and their labels. `spindrift doctor` checks and, in
interactive mode, offers to create these too, but treats them as advisory:
unlike the four triage labels above, a missing research label never fails
the check unless `--research` promotes the tier (the daemon's startup
preflight does when the research kind is explicitly selected), so CI `doctor` runs stay green for
deployments that don't use research yet. `agent-research-trigger` is a
separate case: doctor never checks or creates it at all — like `agent-trigger`, it is repo-local
Actions trigger vocabulary, not a doctor-managed label — so create it
manually below for the CI path. To create the default set manually:

```sh
gh label create agent-research-trigger     --repo owner/repo --color e99695 --description "Apply to fire one research run in CI"
gh label create agent-research             --repo owner/repo --color fbca04 --description "Standing research queue; spindrift research and the daemon draw from it"
gh label create agent-research-in-progress --repo owner/repo --color bfd4f2 --description "A Box is reviewing this issue"
gh label create agent-research-recommend   --repo owner/repo --color 2cbe4e --description "Relevant and enriched — promote it"
gh label create agent-research-reject      --repo owner/repo --color e11d21 --description "False positive, not worth it, or a duplicate — close it"
gh label create agent-research-unclear     --repo owner/repo --color d4c5f9 --description "Needs a human answer — answer, then re-apply agent-research"
gh label create agent-research-failed      --repo owner/repo --color b60205 --description "Box crashed or produced no verdict; needs human triage"
gh label create agent-research-finding     --repo owner/repo --color c5def5 --description "Filed from a research finding"
```

If a custom `RESEARCH_VERDICTS` set is configured, create its labels
instead of (or alongside, if some overlap) the three above. `spindrift doctor`
checks for (and in interactive mode offers to create) the configured set's
labels in place of the defaults.

`agent-research-finding` is a provenance label, not a dispatch label: when a
research dispatch's Filer is provisioned, the Launcher applies it, host-side,
to every issue it relays on the Filer's behalf (ADR 0041; see
[Filer](#filer) for the relay mechanics) — same contract as
`agent-review-finding` on the work path, a human promotes the filed issue to
`ready-for-agent` like any other. `spindrift doctor` already checks and, in
interactive mode, offers to create it alongside the rest of the research
family above.

#### Create the priority labels on the Target repo

The `agent-priority-{critical,high,low}` labels (ADR 0040) are a fixed,
non-configurable vocabulary that `ResolvePriority` matches by exact name.
`spindrift doctor` checks and, in interactive mode, offers to create these
too, but treats them as advisory: like the research labels above, a missing
priority label never fails the check. To create them manually:

```sh
gh label create agent-priority-critical --repo owner/repo --color d73a4a --description "Drop everything — highest dispatch priority"
gh label create agent-priority-high     --repo owner/repo --color ff8c00 --description "Dispatch ahead of normal-priority issues"
gh label create agent-priority-low      --repo owner/repo --color 8a9ba8 --description "Dispatch behind normal-priority issues"
```

Priority orders the whole Dispatchable pool (up to 1000 issues) before
discovery cuts it to the 100-issue candidate window, so a large backlog of old
`agent-priority-low` issues never hides newer Normal or High ones; past the
1000-issue bound the order is inexact and discovery warns.

#### Create the ambiguous-spec label on the Target repo

The `agent-ambiguous-spec` label (issue #2275) is a single fixed,
non-configurable label the pre-implement gate applies when an issue is
internally contradictory rather than merely hard, or, on a routed ticket,
needs changes outside its Target repo (ADR 0075) — a distinct terminal from
`agent-failed`, since the Box halted deliberately rather than crashing.
`spindrift doctor` checks and, in interactive mode, offers to create it too,
but treats it as advisory: like the research and priority labels above, a
missing `agent-ambiguous-spec` label never fails the check. To create it
manually:

```sh
gh label create agent-ambiguous-spec --repo owner/repo --color e0cffc --description "An internally-contradictory issue; needs a human decision — not a crash"
```

#### Create the butler-finding label on the Target repo

The `agent-butler-finding` label (ADR 0056) is a single fixed,
non-configurable provenance label the one-shot butler run's Filer applies to
every Chore finding it files — the butler kind's counterpart to
`agent-research-finding`. `spindrift doctor` checks and, in interactive mode,
offers to create it too, but treats it as advisory: like the labels above, a
missing `agent-butler-finding` label never fails the check unless `--butler`
promotes the butler tier. The host also creates it at filing time if missing.
To create it manually:

```sh
gh label create agent-butler-finding --repo owner/repo --color f9d0c4 --description "Filed from a butler Chore finding"
```

#### Create the butler-patch label on the Target repo

The `agent-butler-patch` label (ADR 0057) is a single fixed,
non-configurable provenance label the host adds alongside
`agent-butler-finding` when it lands that finding itself as a patch PR rather
than leaving it for a worker to promote. `spindrift doctor` checks and, in
interactive mode, offers to create it too, but treats it as advisory: like
the labels above, a missing `agent-butler-patch` label never fails the
check unless `--butler` promotes the butler tier, and even then only while
the patch rung is on (`BUTLER_MAX_PATCHES_PER_DAY` above 0 and a matching
`github`/`forgejo` tracker and forge). The host also creates it at
filing time if missing. To create it manually:

```sh
gh label create agent-butler-patch --repo owner/repo --color 5319e7 --description "Butler finding the host landed as a patch PR (ADR 0057)"
```

#### Create the tuning-finding label on the Target repo

The `agent-tuning-finding` label (ADR 0062) is a single fixed,
non-configurable provenance label on a finding a tuning Chore files. A PR
closing an issue wearing it merges by hand. On `local`, where a missing label
is not authoritative, a `chore=tuning` term in the issue body's dedup marker
holds it too; `jira` has no label registry but its issues wear labels, so
it is judged by the label. `spindrift doctor` checks and, in interactive mode,
offers to create it, but treats it as advisory: like the labels above, a
missing `agent-tuning-finding` label never fails the check unless `--butler`
promotes the butler tier, and even then only while `tuning` is in
`BUTLER_CHORES` on a tracker with a label registry (`github`/`forgejo`). It is
never required on `local`, where the body marker carries the fact, or on
`jira`, which has no label registry to create it in. To create it
manually:

```sh
gh label create agent-tuning-finding --repo owner/repo --color 1d76db --description "Filed from a tuning Chore finding; a PR closing it merges by hand (ADR 0062)"
```

#### Create the flake-finding label on the Target repo

The `agent-flake-finding` label is a single fixed, non-configurable provenance
label on a finding settle files when a no-op fix pass's single CI re-run at an
unchanged head goes green (not for a never-started check's re-run). It never
carries a dispatch label; a human promotes it to `ready-for-agent`. `spindrift
doctor` checks and, in interactive mode,
offers to create it, but treats it as advisory: a missing
`agent-flake-finding` label never fails the check. To create it manually:

```sh
gh label create agent-flake-finding --repo owner/repo --color 006b75 --description "Filed from a CI check that failed then passed on a re-run at the same head"
```

#### Configuring the research verdict vocabulary (`RESEARCH_VERDICTS`)

By default the research kind's verdict terminals are the fixed three above:
`recommend` → `agent-research-recommend`, `reject` → `agent-research-reject`,
`unclear` → `agent-research-unclear`. `RESEARCH_VERDICTS` (flake option
`issues.research.verdicts`, schema key `researchVerdicts`) makes
that vocabulary — and each verdict's label — operator-configurable instead,
per [ADR 0022's amendment for issue
#2201](adr/0022-research-is-a-dispatch-kind.md#amendment-issue-2201-the-verdict-vocabulary-and-label-mapping-are-configurable-via-research_verdicts).
The default is the empty string, which is exactly the built-in three above
with no behavior change — this knob only matters once set.

The value is a JSON array of objects, **order preserved**, each with a
`verdict` token, the issue-tracker `label` its Complete transition swaps to,
and a one-line `description` of what it means (rendered into the research
prompt's verdict contract):

```json
[
  { "verdict": "approve", "label": "agent-research-approve", "description": "relevant; promote it." },
  { "verdict": "decline", "label": "agent-research-decline", "description": "not worth doing." }
]
```

The launcher (`forge.ParseResearchVerdicts`) validates the value at startup:
the array must be non-empty; every `verdict` and `label` must be non-empty;
verdict tokens must be unique and contain no whitespace; and no verdict
token may be the reserved `blocked` status, which stays the escape hatch for
"the Box crashed or produced no verdict" regardless of configuration. A
malformed value aborts startup rather than silently falling back to the
default. The same five rules are also enforced at nix eval time
(`lib/research-verdicts.nix`'s `parse`), so a malformed `RESEARCH_VERDICTS`
fails the flake build itself rather than only surfacing at launcher startup.

On Settle, the launcher parses the posted outcome line's verdict against
this configured set and applies the mapped label. An unrecognized verdict —
one not in the configured set, the reserved `blocked` token, or a missing
outcome line entirely — is never silently mapped to some label anyway; it
routes the issue to `agent-research-failed`, the same crash/no-verdict path
a genuinely absent verdict already takes.

The vocabulary is not launcher-only: the research prompt's machine-checkable
verdict contract — the VERDICT bullet list, the verdict enumeration, and the
`status=<...>` outcome-line alternation — is rendered from the same
configured set at build time (`lib/research-verdicts.nix`, wired through
`lib/mkHarness.nix`), so a custom set reaches both what the launcher accepts
and what the Box is told to emit. This is a `flakeOption` like the label
knobs, so changing the baked prompt's vocabulary requires an image rebuild.
The prompt's surrounding *guidance* prose (for example, the "Open questions —
mandatory when the verdict is `unclear`" step, which names specific default
verdicts by name) is not rewritten from a custom set — only the
machine-checkable contract and each verdict's label render dynamically;
rewriting the per-verdict semantic guidance itself is out of scope here and
applies equally to the self-contained research mode's own baked prompt — see
[Self-contained research mode](#self-contained-research-mode).

The launcher also forwards the configured `RESEARCH_VERDICTS` into the Box,
and prompt assembly renders the same three markers at runtime (issues #4159,
#2630) — `<!-- RESEARCH_VERDICT_BULLETS -->`, `` `<RESEARCH_VERDICT_ENUM>` ``
and the `${RESEARCH_STATUS_ENUM}` inside `status=<...>` — in
`forge.VerdictLabels.RenderPrompt`, a Go port of the build-time renderer that
a parity test keeps byte-identical. The baked prompt has no markers left, so
this changes nothing for it. It matters for a `SPINDRIFT_PROMPT_DIR` override
of `research-prompt.md` / `research-self-contained-prompt.md`: a copy of the
checked-in template that keeps its markers renders from the configured set
with no rewriting or rebuild. An override may instead hand-write its own
VERDICT section with no markers; that still works, but it will not track the
configured set.

#### Caveat: a killed launcher can strand an issue

The label swaps are best-effort. If the launcher is killed mid-run (Ctrl-C, a
crashed host, a laptop closing) an issue can be left in `agent-in-progress` with
no container running. `spindrift dispatch` never reconciles this on its own —
a bare `agent-in-progress` label is indistinguishable from an issue a live
runner is still working, so automatic adoption would risk force-pushing or
merging over that runner's in-flight commits (#600). Recovery is always an
explicit, opt-in operator action:

- **An open PR already exists (draft or not)** — label the issue
  `agent-recover`. `agent-recover.yml` claims it and runs `spindrift recover
  <n>`, driving that PR through the same adopt-and-gate path (flipping a
  draft to ready before re-running the merge gate).
- **No PR was opened yet** — there is nothing to adopt. Move it back to
  `ready-for-agent` to re-dispatch (or to `agent-failed` to park it).

```sh
gh issue edit <n> --repo owner/repo --add-label ready-for-agent --remove-label agent-in-progress
```

### Local issue tracker (`ISSUE_TRACKER=local`)

`ISSUE_TRACKER=local` swaps the GitHub-backed Issue Tracker for a private,
file-based one (per [ADR 0013](adr/0013-issue-tracker-and-code-forge-are-independent-seams.md)):
issues are Markdown files with YAML frontmatter in `LOCAL_ISSUES_DIR` (default
`.spindrift/issues/`, git-ignored by default — see the template's
`.gitignore`), scanned host-side by the launcher. There is no webhook, no CI
trigger, and nothing about a local issue is ever published; this is how a
solo developer drives agents from private breakout issues without polluting a
shared tracker. The Code Forge (PR/CI/merge, or push-only) is a separate axis
and still needs a real git remote — pair `ISSUE_TRACKER=local` with a `git`
Code Forge for the fully private loop, or with `github` to keep opening PRs
against a real repo while keeping the issue backlog itself private.

A local issue has no in-box reachability — there's no server to reach, and
the Box holds neither a forge CLI (issue #6902) nor a forge token (issue
#6900) to reach one with. Neither the subject issue's own body nor its linked
issues need an in-box read any more: the launcher resolves the subject issue's
whole `## Blocked by`/`parent` link chain host-side at dispatch, transitively,
and renders it into the prompt's `# ISSUE TEXT` section as a `## Linked issues`
block after the subject body (issue #3469), following on from the subject-issue-only injection (issue
#3445). Each linked issue in that block carries its status and body; an
unresolved reference and any entry omitted for size are listed too, all
within one 64KB injection budget, and a linked issue the launcher can't read
degrades to an unresolved entry rather than failing the dispatch — the
numeric-slug footgun above is exactly why this is a host-side resolve
instead of a live in-box lookup by number. The Box never gets a mount of
`LOCAL_ISSUES_DIR` at all: with both the subject issue and its linked
issues injected host-side, the read-only `/issues` bind ADR 0032 originally
required is retired, and `LOCAL_ISSUES_DIR` is read only host-side, by the
Launcher, to build `ISSUE_TEXT` — see [ADR
0050](adr/0050-local-issue-reads-cross-the-seam-as-host-injected-text.md).
This retires only the issue-plane exception to zero-shared-host-filesystem;
under `CODE_FORGE=local` the read-only Accumulation repo mount and the
writable outbox ([ADR 0033](adr/0033-host-mediated-local-code-forge.md))
remain documented exceptions. `github` (and `jira`) Dispatches are
unchanged — the Box reads anything beyond the subject issue through the
host-answered `driver-exec signal issue` verb, and the Launcher does every write.

Each issue is one file, named `<slug>.md`, where `<slug>` is the issue's ID
(used anywhere the GitHub backend would use an issue number — dependency
refs, branch names, log file names). The ID must be a bare filename directly
inside `LOCAL_ISSUES_DIR`; one that resolves into a subdirectory or outside
the directory (e.g. `../../x`) is rejected with an error rather than
sanitized:

```markdown
---
title: Fix the thing
state: ready-for-agent
labels: [bug, priority-high]
created: "2026-07-09T12:00:00Z"
parent: some-upstream-slug
landing: "https://github.com/owner/repo/pull/123"
---
## What to build

...

## Blocked by

- some-other-issue-slug
```

(`closed:` is omitted above since this issue is open — the default — see below.)

- `title`, `labels`, `created` (RFC 3339) mirror the GitHub adapter's fields.
- `state` is the dispatch-state marker the launcher swaps in place —
  `ready-for-agent` / `agent-in-progress` / `agent-complete` / `agent-failed`
  by default (same names as `LABEL`/`IN_PROGRESS_LABEL`/`COMPLETE_LABEL`/
  `FAILED_LABEL`, which still apply — the local adapter uses them as the
  frontmatter value instead of a GitHub label). Two further, fixed values can
  appear: `agent-ambiguous-spec` after a `status=ambiguous` stop, and the
  local-only `agent-recoverable` marker when a push-only run
  (`CODE_FORGE=local` or `git`) on this tracker that self-reported success (or
  was killed by a signal) leaves a bundle in the outbox for `spindrift
  recover` (ADR 0039), unless its review loop stopped before its land pass
  finished (`agent-failed`, reason `unreviewed`).
- `parent` is optional. A `parent:` naming another local slug is resolved
  host-side, like a `## Blocked by` entry (see above): that issue's body,
  plus its own link chain, renders into the prompt's `## Linked issues`
  block. Linkage to an upstream tracker (a GitHub URL, a Jira key) is out of
  scope (ADR 0013): spindrift queries no upstream tracker, so a value naming
  no local issue is listed under `### Unresolved references`. Under
  `CODE_FORGE=local`, `parent` doubles as the seam's broad-ticket key
  (ADR 0033): the issue lands onto `integration/<sanitized-parent>` in
  the Accumulation repo, sanitized to a git-ref-safe token (lowercased,
  each run of non-`[a-z0-9]` characters collapsed to a single dash,
  leading/trailing dashes trimmed). A parentless issue lands on
  `integration/<own-sanitized-slug>` instead — a parentless seam is its own
  broad ticket.
- `closed` is a boolean, local-only open/closed axis (ADR 0029), independent
  of `state`: absent or `false` means open; `true` excludes the issue from
  both `ListOpenIssues` and `ListIssues`, so it is never re-dispatched or
  shown as outstanding. `reconcile` (below) sets `closed: true` for every
  landed issue; the one exception is settle closing an already-resolved
  issue directly at settle time, since an already-resolved outcome has
  nothing landed for reconcile to observe (issue #4017).
- `closedat` (RFC 3339) and `closedreason` record when and why a closed
  issue closed, for the tuning cooldown (`BUTLER_TUNING_COOLDOWN`). Every
  close the launcher makes stamps `closedat` and writes no reason, which
  reads as completed; `closedreason: not-planned` is a human edit. Both are
  ignored while `closed` is absent or `false`.
- `landing` is the immutable landing reference (a PR URL, or a push-only
  branch ref under `CODE_FORGE=git`) the launcher writes only from its own
  evidence (a PR it opened or adopted, a merge it performed, a push-only
  branch it relayed), never from the work outcome line's Box-controlled
  `landing=` value (issue #5005). It's a plain pointer, not
  cached merge-state — a later `reconcile` re-checks the forge live rather
  than trusting this field for anything beyond "where did this land."
  `reconcile` (below) also writes it itself when it discovers a PR by agent
  branch for an issue with no recorded `landing`.
- `abandoned` is a boolean, local-only flag (ADR 0029) `reconcile` (below)
  sets when the issue's `landing` PR was closed without merging — a human
  rejected it. The issue stays open (`abandoned` never implies `closed`), so
  it keeps showing up in `ListOpenIssues` as something needing attention,
  rather than waiting forever on a merge that will never come.
- **Canonical order is ascending `created`** — the local analogue of GitHub's
  ascending issue-number order.
- **Dependencies** come from a `## Blocked by` section: one issue slug per
  bullet, no `#N` refs (local issues aren't numbered).
- `spindrift doctor` skips its label-presence check for the local
  adapter — there is no separate label registry to check; the five dispatch
  markers above (the four configurable ones plus `agent-ambiguous-spec`)
  always exist as values the `state` field can take. `agent-recoverable` is
  local-only and never part of the label-presence check.
- **Selective dispatch by slug**: `spindrift dispatch <slug>` (and
  `preview`/`research`) takes the same selective path as a numeric ID list
  like `spindrift dispatch 42 57` — every positional is an opaque issue ID
  regardless of tracker, so a single list can mix slugs and numbers in any
  order — bypassing the label/barrier gates and dispatching exactly the
  issues named.

#### `reconcile`: late merges and closing a local issue

`spindrift reconcile` is the bookkeeping sweep. On every tracker it records
late merges (below); on a local tracker it is also the authority that closes
a local issue once it has landed (ADR 0029). (Settle closes an
already-resolved local issue directly, since that outcome has nothing landed
for reconcile to observe — issue #4017.) It is observational — it never lands
code. On a tracker the Box can reach (`github`, `jira`), the standalone
`spindrift reconcile` prints a plain "no issues to close" line for its issue
bookkeeping instead of acting, and the end-of-`dispatch` sweep skips that
bookkeeping silently. On a local tracker, a `dispatch` run that names no issues
on the command line also runs that bookkeeping as its final step, so the common
loop (dispatch → immediate-merge → issue closes) needs no extra command.

On every tracker, reconcile first records late merges when the Code Forge
has PRs (`github`, `forgejo`): for each Dispatch Record claimed in the last
14 days and settled `complete` with its PR left open (`manual`,
`auto-merge-enqueued`, `merge-guard-hit`, `tuning-provenance`,
`merge-guard-check-error`, `merge-blocked`) whose PR has merged since, it
appends a second `dispatch_settled` with reason `merged` and the note
`merged after settling <reason>` to the Record's primary log, then prints `reconcile: recorded N
late merge(s): <record ids>`. The 14-day window bounds the Code Forge calls
each sweep makes: a Record claimed more than 14 days before a sweep runs, or
with no claim time (an older log without a claim stamp), is not checked, so a
merge no sweep observed within 14 days of the claim stays uncounted. A PR
closed unmerged, a Record whose primary log is gone, and a PR URL that is not an
absolute `http(s)` URL are left as stored. A butler patch PR (ADR 0057)
settles without a Dispatch Record, so its later merge is never recorded. A
late-merge failure never skips the issue bookkeeping below: `spindrift
reconcile` still runs it, then exits non-zero. A `dispatch` run that names
no issues on the command line (one-shot, continuous, or a single
`ISSUE_NUMBER`) records late merges as its final step too, silently unless
it recorded one, and only warns if that fails. Such a run sweeps at most once
per 15 minutes per working directory, gated by the lock-and-stamp file
`.spindrift/late-merge-sweep.lock`; `spindrift reconcile` always sweeps.
Under the [daemon](#daemon) the pool's children (each a `dispatch` naming no
issues) skip the sweep, though they still run the local-tracker issue
bookkeeping: the daemon sweeps itself, beside its pool and holding no slot,
under the same lock, so one sweep covers the whole pool instead of each child
asking the Code Forge about every candidate Record in the 14-day window. A
daemon sweep failure, rate limit included, only warns in the daemon's log. On
GitHub, a rate-limited Code Forge ends the sweep at the first rate-limit error:
the `reconcile` verb then exits non-zero, a `dispatch` run only warns.
`spindrift dispatch <n>...`, `recover`, and research or butler runs do not,
so run `spindrift reconcile` after those.

Per open local issue carrying a recorded `landing`, reconcile asks the Code
Forge whether that PR merged and, if so, sets `closed: true`; an issue whose
`landing` PR is still open (green-and-mergeable, or in approval limbo) is
left untouched. For an open issue with **no** recorded `landing` — the Box
died after opening a PR but before its outcome line was parsed — reconcile
discovers the PR by the issue's agent branch (the same branch→PR resolution
`PRForge.PRForBranch` gives every other call site), records it as `landing`,
then closes the issue if that discovered PR already merged; if it's still
open, reconcile records the landing and leaves the issue for a later sweep.
A recorded bare branch counts only when it is the issue's own agent branch;
any other branch prints `landing-unverifiable` and leaves the issue open.
When a `landing` PR (recorded or freshly discovered) was closed **without**
merging, reconcile sets `abandoned: true` instead of closing — a human
rejected it, so there's no merge left to wait on. The exception is a
`landing` recorded as a bare branch rather than a PR URL: if the branch's
PR is closed unmerged, reconcile prints
`status=landing-unverifiable`, records nothing, and does not flag the
issue (issue #5006). No forge call ties a PR to a dispatch attempt and the
agent branch is reused each attempt, so that closed PR may be a prior
attempt's rather than the latest run's. An open or merged PR under a bare
branch is still recorded, and a merged one closes the issue. Running it
twice never double-acts: a closed issue drops out of `ListOpenIssues`, and an
already-`abandoned` issue is skipped on later sweeps, so neither is ever
revisited.

Against a push-only `local` Code Forge, reconcile parses the recorded
`landing` string instead of asking for a PR. An integration-ref landing closes
the issue on a confirmed merge, as a PR does. A bare branch already contained
in its Integration branch means the merge landed but the post-merge upgrade
never ran: reconcile rewrites the record to the integration-ref form and
closes the seam. A branch not contained prints `status=stuck` naming it and
leaves the issue open (issue #1809).

On a local tracker whose Code Forge has PRs (`github`, `forgejo`), reconcile
also resets an orphaned `InProgress` issue to `Dispatchable`, so a later
dispatch picks it up again; a Code Forge without PRs (`local`, `git`) skips
the reset. It resets an issue only when all of these hold: no PR in any
state for its agent branch (a PR closed unmerged also blocks the reset, so
rejected work is not re-dispatched), no pushed agent branch, a Box log last
written over 3 hours ago (or no log at all), and, when the container runtime
answers, no running Box container — an unreachable runtime does not block
the reset. An issue the gates keep `InProgress` stays for the explicit
`spindrift recover <n>`. Each sweep that completes prints
`reconcile: reset N issue(s): <issues>` or `reconcile: no issues reset.`;
`reconcile: no issues reset.` also prints when the reset was skipped, so on
its own it does not show the gates ran. See
[ADR 0029](adr/0029-local-issue-lifecycle-and-reconcile.md) for the
rationale.

#### PR-body ticket reference (`LOCAL_ISSUE_REFERENCE`)

`ISSUE_NUMBER` is the ticket's file slug when `ISSUE_TRACKER=local`, and a
slug can be numeric (`.../42.md` → slug `42`). An unconditional
`Closes #${ISSUE_NUMBER}` in the PR body — the `github`-tracker default — would
therefore risk silently closing real GitHub issue #42 on the Target repo, on
top of leaking a private ticket slug into a PR body on the shared remote. To
avoid both, the PR-body reference is a conditional fragment (see the
Conditional fragment registry above) keyed on `ISSUE_TRACKER`, `CODE_FORGE`,
and the `LOCAL_ISSUE_REFERENCE` global setting (grouped settings surface, ADR
0015; `issues.localReference`). `Closes #${ISSUE_NUMBER}` is asked for only
when the Code Forge shares the tracker's issue namespace — the tracker and
the forge are the same backend and that backend has pull requests
(`backend.ClosesRef`), so the merge's auto-close lands on the right issue:

- `ISSUE_TRACKER=github`, `CODE_FORGE=github`: the PR body MUST contain
  `Closes #${ISSUE_NUMBER}`, and the host appends one if the agent left it
  out (in read-only mode, the default).
- `ISSUE_TRACKER=forgejo`, `CODE_FORGE=forgejo`: the PR body MUST contain
  `Closes #${ISSUE_NUMBER}`, and the host appends one if the agent left it
  out (in read-only mode, the default); Forgejo's own keyword auto-close is
  what closes the issue when a human or the forge merges the PR.
- Any other pairing — a `github` or `forgejo` tracker on the other forge, or
  on a `git` forge, which opens no PR: no closing keyword. The issue number is
  a foreign namespace to the forge, so `Closes #42` would close an unrelated
  issue there. The host's `Closes` backstop reads the same pairing, so it
  appends none either; the issue closes through the tracker's `MergeCloser`
  when the PR merges.
- `ISSUE_TRACKER=jira`: no closing keyword. No forge parses a key like
  `ENG-123`, so a `Closes` line would close nothing.
- `ISSUE_TRACKER=local`, `LOCAL_ISSUE_REFERENCE` off (**default**): the PR
  body has no reference to the ticket at all — no slug, no `Closes`/`Fixes`.
- `ISSUE_TRACKER=local`, `LOCAL_ISSUE_REFERENCE` on: the PR body carries
  `Local-issue: <slug>` — a plain, non-auto-closing breadcrumb for
  correlating a PR back to its private ticket — never a `Closes`/`Fixes`
  keyword, so a numeric slug can never trigger GitHub's issue auto-close.

Default off, because the local tracker's whole premise is a private ticket
folder (see above); opt in only if you want that traceability and have
weighed the slug leaking into the (shared, `github` Code Forge) PR body.

### Local code forge (`CODE_FORGE=local`)

`CODE_FORGE=local` is the code-plane mirror of [Local issue tracker
(`ISSUE_TRACKER=local`)](#local-issue-tracker-issue_trackerlocal) above — the
two host-mediated `local` planes (ADR 0033, ADR 0032): a local backend is
host-mediated because it isn't reachable from inside the Box, on the issue
plane and now the code plane alike. Pair the two for the fully private,
fully offline loop, or mix `CODE_FORGE=local` with `ISSUE_TRACKER=github` (or
vice versa) to keep only one plane private. See [ADR
0033](adr/0033-host-mediated-local-code-forge.md) for the full design and
[ADR 0032](adr/0032-host-mediated-local-issue-content.md) for the issue-plane
precedent it mirrors.

**Accumulation repo.** Code accumulates in a bare repo the launcher owns —
`.spindrift/accum.git` under the launcher's working directory by default,
overridden by `CODE_FORGE_ACCUMULATION_REPO_DIR`. The launcher auto-creates
it and seeds its base ref from `BASE_BRANCH` in the operator's own checkout,
offline, at launch and again before every Pass, so a fix pass clones the base
as it stands then rather than as of launch (issue #6896). There is no
operator setup step.

**Seeding is cross-process locked (issue #2441).** Seeding force-pushes the
base branch into the Accumulation repo — a full mirror, including a rewind
if the operator's checkout moved backwards. Within one launcher process
seeds are serialised, so they never race each other, and a rewind needs
the operator to move their own checkout backwards mid-run; across two
processes nothing serialises them: a second, independent `spindrift`
process (e.g. a `research` run and a `dispatch` run against the same
`CODE_FORGE_ACCUMULATION_REPO_DIR`) seeding while the first process still
has a Box mounted against it could rewind the ref out from under that Box
mid-flight. The launcher guards this with a non-blocking exclusive file lock
(`<accum-repo-path>.lock`), held from seeding through the end of the whole
process's run — every Box it dispatches, not just the initial seed. A
second process that tries to seed the same Accumulation repo while the
first still holds the lock fails fast with a clear error naming the repo
path, rather than blocking or silently racing the first process's mount;
the operator re-runs once the first process exits. The lock is advisory
and per-`CODE_FORGE_ACCUMULATION_REPO_DIR` path, but that default resolves
to one shared `.spindrift/accum.git` under the launcher's working directory
(not one per ticket) — so, by default, two unrelated tickets dispatched
from the same checkout now contend for the same lock too, serializing what
used to run concurrently; give each its own `CODE_FORGE_ACCUMULATION_REPO_DIR`
to keep them independent.

Edge cases:

- **The lock file is never deleted.** `AcquireAccumulationLock` creates
  `<accum-repo-path>.lock` on first use and only ever unlocks/closes it on
  release — a leftover `accum.git.lock` sitting next to `accum.git` between
  runs is normal, not a sign of a stale or crashed process. `rm -rf
  .spindrift/accum.git` removes the repo but leaves its sibling `.lock` file
  in place; that's harmless, since the next run reopens and re-locks the
  same file.
- **A killed process can't strand the lock.** `SIGKILL` or a crash never
  runs `Release`, but the kernel drops the underlying `flock` when the
  holding process's file descriptors close on exit either way, so the next
  acquire succeeds immediately — there is no stale-lock recovery step for an
  operator to run.
- **Self-contained research and the remote Code Forges take no lock at
  all.** `--self-contained` research and `CODE_FORGE=github`/`git` never
  call `seedAccumulationRepoIfHostSeeded`'s seeding path, so nothing acquires the
  lock for them; only non-self-contained runs under `CODE_FORGE=local` do.
- **`flock` is advisory-only, and unreliable over a network filesystem.**
  A process that doesn't check the lock can still write through it, and on
  NFS or similar, `flock` semantics aren't guaranteed at all — this
  serialization assumes `CODE_FORGE_ACCUMULATION_REPO_DIR` lives on a local
  filesystem, the same assumption ADR 0033's host-mediated design already
  makes for the Accumulation repo itself.

**Code-in / code-out.** The launcher RO bind-mounts the Accumulation repo
into the Box at `/repo`; the agent clones it read-only and works in the
tmpfs work dir, exactly as it would clone a real remote. The Box can't push
back through a read-only mount, so it emits its branch instead as a `git
bundle` (`seam.bundle`) written to a small, writable `/outbox` mount — the
code-plane analog of ADR 0032's stdout comment block. The launcher relays
that bundle host-side, fetching it into the Accumulation repo.

**Landing.** The launcher rebases the relayed branch onto
`integration/<parent>`'s current tip and fast-forwards the Integration branch
there — one Integration branch per broad ticket, always linear, never a merge
commit (issue #1889; this is unconditional, not a knob — the remote `git`/
`github` Code Forges keep their own merge-commit landing unchanged).
`<parent>` comes from *that seam's own* local issue's
`parent:` frontmatter, sanitized to a git-ref-safe token (lowercased, each
run of non-`[a-z0-9]` characters collapsed to a single dash, leading/trailing
dashes trimmed); an issue with no `parent:` set falls back to its own
sanitized slug instead, so a parentless seam is its own broad ticket rather
than sharing one collapsed branch. A clean rebase-and-fast-forward **is** the
landing — no PR, no CI, no network — and closes the seam through the same
`reconcile` path (above); a seam that cannot rebase cleanly onto the current
Integration tip leaves the seam unlanded and blocked instead, the Integration
branch untouched — there is no PR or dispatcher on this path to auto-resolve
it, so a rebase conflict simply blocks the seam.
`landing:` records `<integration-branch>@<sha>`, the immutable ref + commit
the land produced.

**`MERGE_MODE=immediate` only.** `CODE_FORGE=local` requires
`MERGE_MODE=immediate` — the rebase-and-close described above *is* the
"immediate" behavior. `manual` and `auto` have no meaning under `local`
(there is no PR to leave open, no GitHub auto-merge to enqueue); either one
would strand the relayed bundle unlanded in the outbox, so the launcher
fails fast at startup instead.

**Chaining is the `## Blocked by` graph, not a knob.** How seams compose
across a broad ticket is not a separate mode: it falls out of the `##
Blocked by` graph the operator already authors, driven by the existing
`waves` scheduler — independent seams fan out in parallel, dependent seams
wait on their blockers, and all converge on the one Integration branch. For
`local`, "blocker met" reduces to a local frontmatter fact — the blocker
seam's issue is closed on disk — so the whole DAG schedules fully offline,
with no remote PR query in the loop.

**Auto-surface (#1730).** Once a broad ticket's seams are all landed and
closed, the launcher fast-forwards `integration/<parent>`'s current tip into
the operator's own checkout as a local branch named after the ticket — the
parent key itself for a parented ticket, or the issue's own sanitized title
for a parentless one — a host-side fetch that creates or fast-forwards only
that branch ref, never
switches the operator's currently checked-out branch, and never pushes to
`origin`. Nothing is surfaced for an incomplete ticket, and an
already-surfaced unchanged branch is a no-op. Surfacing the assembled branch
locally is as far as spindrift goes — there is no `finalize` verb yet; the
operator still publishes the team PR manually with the `git push origin
<branch>` / `gh pr create` gestures they already know.

A broad ticket may itself be a tracked issue, but it is never one of its own
seams: an issue is the broad ticket rather than a seam of itself exactly when
its resolved key equals its own sanitized slug *and* at least one other issue
resolves to that same key — unless excluding every such colliding issue
would leave the group with none left, in which case none is excluded (issue
#3439). An excluded issue neither gates the surface nor counts toward the
surfaced seam count, and it is left open and untouched — closing a landed
issue's `closed:` field is `reconcile`'s job, so the operator never has to
hand-set `closed:` on a broad ticket to get a surface. The surfaced branch
still takes the sanitized parent key regardless of where the broad-ticket
issue falls in `created:` order relative to its seams.

The exclusion holds even when the excluded broad-ticket issue was itself
dispatched and its own landing is stuck: that landing never becomes a
`held — stuck landing` verdict, so once every real seam has landed and
closed Surface prints the ordinary `surfaced → branch <name>` verdict.
(A stuck landing on one of the group's *real* seams still holds the
surface, as does a real seam still open.) That is deliberate, not an
oversight (issue #3440) — Surface's verdict reports on a broad ticket's
seams, and the excluded issue is not one of them. The stuck landing is
not lost: `reconcile`'s own per-issue sweep prints `status=stuck` for it,
as it does for any open issue whose recorded landing never merged into
its Integration branch, so the operator sees it there.

### Read-only Box (`BOX_FORGE_AND_ISSUE_ACCESS=read-only`)

`BOX_FORGE_AND_ISSUE_ACCESS=read-only` brings the `github` Code Forge and
Issue Tracker to parity with the host-mediated model `local` has always used
(ADR 0032, ADR 0033, and [ADR
0034](adr/0034-host-mediated-github-forge-and-issue-access.md) for the
`github` extension). It is the only value of the knob and the default: issue
#6901 removed the `read-write` mode, in which the Box held a token and wrote
in-box, and `read-write` is now rejected at build, dispatch, daemon start and
`spindrift doctor`. The Box holds **no forge credential** (issue #6900; see
[Read-only Box token](#read-only-box-token)), and every write it would
otherwise make instead travels out as a stdout block or a bundle for the
Launcher to apply with its own, separately-scoped write token:

| write            | how the Box hands it off |
| ---------------- | ------------------------- |
| get the code (not a write) | clone the read-only `/repo` mirror the Launcher fetched host-side for this Pass; the clone needs no forge credential |
| land the branch   | `seam.bundle` written to the outbox; the Launcher relays it (ADR 0033's mechanism, reused) |
| open the PR       | a nonce-guarded, base64-encoded `SPINDRIFT_PR_INTENT` stdout line; the Launcher opens the draft PR host-side |
| post a comment     | a single nonce-guarded `SPINDRIFT_COMMENT` line; the Launcher verifies the nonce, decodes it, and posts it host-side (ADR 0032's mechanism, reused) |
| file an issue (Filer, opt-in) | one nonce-guarded, base64-encoded `SPINDRIFT_ISSUE_INTENT` stdout line per issue; the Launcher files each one host-side (issue #2018) — see [Filer](#filer) |

A Box does not clone the forge at all. Before every Pass the Launcher fetches
the Target repo host-side with its own credential (the clone the bundle relay
already uses) into a fresh per-Pass `.spindrift/mirror/pass-*/repo.git`,
mounts it read-only at `/repo` on both runners, and removes it once that
Pass's Box exits. The Box clones `/repo`, so the clone takes
no forge URL, and a private repo works. The clone keeps
a credential-free `forge` remote beside `origin` (the mount), made the push
default, and the read-only guard points its pushurl at a decoy. A failed fetch fails the Pass (`seed mirror: host-side
fetch of the <forge> Target repo: ...`) before the Box starts. `local`
already worked this way, its Accumulation repo being the mirror, and so does
the `git` forge, over one mirror re-seeded per Pass.

The forge must implement the bundle relay, and the tracker must post comments
host-side; the build throws naming the missing seam otherwise (see the
`BOX_FORGE_AND_ISSUE_ACCESS` row under [Runtime
configuration](#runtime-configuration)). [MIGRATING.md](../MIGRATING.md)
lists what a Consumer that never set the knob, or set it to `read-write`,
must check.

The set of ways a shipped prompt tells a Box to run a forge CLI is empty, and
is pinned empty by the allowlist described in [In-Box forge CLI
uses](in-box-forge-cli.md).

#### Credential-free read-only Box

A Box holds no forge credential (issue #6900), whatever the backend, and the
image ships no forge CLI (`gh`, `fj`) to use one with (issue #6902). The
Launcher sets neither `GH_TOKEN` nor `FORGEJO_TOKEN` in it.
The Box clones the host-seeded mirror, reads the parent and linked issues and searches for
duplicates through host-answered [Signal
socket](#signal-socket-box_signal_carriersocket) verbs (`driver-exec signal
issue` and `issue-search`), and gets CI detail injected into its prompt as
`CI FAILURE`. Under the `log` carrier the issue-read verbs are unavailable and
the prompts render their `*-unreadable` fragments. Branch recovery's open-PR
question is answered by the Launcher before the Box starts (issue #7146): it
forwards `BOX_HOST_OPEN_PR` as `open` (adopt and rebase the existing branch),
`none` (reset it and start fresh), or `unknown` when its lookup failed, which
aborts recovery as a failed `gh pr list` would. The
`in-box-forge-cli-allowlist` check pins that no shipped template instructs a
forge CLI.

There is no Box token to provision, verify or report: `BOX_GH_TOKEN`,
`BOX_FORGEJO_TOKEN` and `BOX_FORGE_CREDENTIAL` (issue #7140's opt-in) are
removed knobs that fail at build and launch (issue #6902; see
[MIGRATING.md](../MIGRATING.md)), and the `read-only-token-<backend>` launch
gates (issue #1950) no longer exist.

A Connector-backed forge host-mediates the same way when it declares
`forge.draftPRs`: core relays the bundle in its own git and only the draft-PR
create crosses the Connector (see [Connector protocol](#connector-protocol),
Host mediation).

The three `SPINDRIFT_*` stdout lines in the table are the `log` carrier's
form. By default (`BOX_SIGNAL_CARRIER` unset, i.e. `socket`) the same
signals cross the seam over the [Signal
socket](#signal-socket-box_signal_carriersocket) instead, and the Launcher
still performs the write host-side at settle.

If the `status=ready` "land the branch" relay still fails after
`TRANSIENT_RETRY_MAX` retries (any forge, including `local`), the issue parks
`agent-failed` with the bundle kept in the outbox;
`spindrift recover <n>` relays and lands it (issue #4651). On a PR-shaped
forge a relay that succeeds but whose host-side draft-PR create then fails
past the same retries (issue #5146, GitHub and Forgejo alike) parks the same
way, reason `draft-pr-failed`, routed to the same `recover`
(issue #5144). Bare `spindrift
recover` finds and lands one such issue itself, moving it `agent-failed` →
`agent-in-progress` and ending `agent-complete` on a land or back on
`agent-failed` otherwise (issue #4654). The [daemon](#daemon) runs it as its
`recover` kind where enabled (issue #4656). Queue mode refuses
`CODE_FORGE=local`; a local Recoverable issue stays manual, `spindrift
recover <n>` (ADR 0039). Only `ISSUE_TRACKER=local` marks a push-only run's
salvaged bundle Recoverable; on any other tracker (including under
`CODE_FORGE=git`) the issue parks `agent-failed`, reason `relay-failed`, with a
comment naming `spindrift recover <n>` (issue #8010).
Eligibility reads the run's last driver self-report, the same evidence
`recover <n>` trusts. A ready from a review-loop pass other than the land
pass is not eligible, though: recover reads the run's pass manifest, the
same evidence settle reads, rather than the persisted settle reason, and
skips such a run silently before touching the bundle or the tracker (settle
already commented on the issue). A hand-run `spindrift recover <n>` declines
it too, whether or not its branch has an open PR, printing `status=skipped`
and leaving the issue `agent-failed`. So a run whose land
pass reported ready and whose later pass crashed still qualifies, while
one whose implement pass reported a premature ready and whose review or
land pass then crashed does not (issue #5973). A land pass reached by a
cap still counts as reviewed.

Queue mode keeps a per-issue attempt record beside the issue's log
(`.spindrift/logs/issue-<n>.recover.json`): the failure count, the last
attempt's time, the last failure's cause, and a hash of the bundle it tried
(issue #4655). After a failed attempt the issue is skipped until
`TRANSIENT_BACKOFF_SECS` times its failure count has passed. The failure that
reaches `MAX_RECOVER_ATTEMPTS` (default 3) posts one comment saying
auto-recover gave up, naming the last failure's cause (kept from an
earlier attempt when the last failure has none; generic wording only when no
cause was ever recorded, as for a record written before the cause was kept)
and `spindrift recover <n>`; earlier failures post none. A new bundle (a new Box
run) starts the count over, and a queue-mode attempt that opens the PR removes
the record, whether or not the PR then merges. Once the give-up comment posts
and the record saves, queue mode never picks the issue again for that bundle,
even if `MAX_RECOVER_ATTEMPTS` is later raised. If the comment fails to post, a
later queue pass retries it; lowering `MAX_RECOVER_ATTEMPTS` below a record's
count posts it on the next pass. If the record cannot be saved, the run
exits 1. A relay rejected for lack of the Workflows permission (the change
touches `.github/workflows/*`; [off by default](#github-token-permissions))
is permanent: that first failure posts the give-up comment at once,
whatever `MAX_RECOVER_ATTEMPTS` is, naming the cause and the remedy (land the
change by hand, or grant Workflows permission temporarily and run `spindrift
recover <n>`). A hand-run `spindrift recover <n>` ignores the record; when the
relay or draft PR creation fails it prints `status=failed note=<cause>`
rather than `no open PR`; that includes an outbox with no bundle on a
relay-capable forge, which surfaces as a relay failure.

Queue mode re-checks just before the claim and skips an issue no longer on
`agent-failed`, so a relabel made while it worked earlier candidates is usually
left alone (issue #4679); the check narrows the window, it does not close it. A
drain stop (the first signal) lets the attempt in hand finish settling, parks a
failed landing back on `agent-failed` (counting the attempt), and then exits 7;
an abort (the second signal) reclaims to `ready-for-agent` an issue still in
flight and not yet labelled `agent-complete`; an abort that reclaims nothing
(the settle already finished, or already landed it) is handled like a drain
stop. If putting `agent-failed` back fails, the run
exits 1, so an issue stranded on `agent-in-progress` is visible.

After a successful land (merged, including a hand-run `spindrift recover
<n>`), the Launcher deletes the issue's `seam.bundle` from the outbox. A
blocked, failed, or left-open-for-a-human landing keeps it, and a failed
deletion is logged and never fails the landing (issue #4653).

A stray `git push` in the "land the branch" row above — the agent guessing at
a direct-push workflow — fails locally instead of reaching the forge and
403ing there (issue #2463): the Box repoints `origin`'s push URL at a
throwaway local repo and installs a `pre-push` hook that always refuses, so
the failure is instant and names the actual hand-off instead of a bare 403.
This guard installs for `github`, `local`, `forgejo`, and `git` — every
CODE_FORGE choice permitted under read-only today has a genuinely relay-based
hand-off: `github`, `forgejo`, and `git` are `relayCapable` (issue #2927 gave
`forgejo` the bit `github` already had; `git`, issue #6898, relays the bundle
to the plain remote with no PR), and `local` carries `hostMediatedRemote`
instead. No backend registered today leaves a real
`git push` as its read-only hand-off; that shape exists only as latent guard
infrastructure for a hypothetical future backend.

The other three rows above need no local guard: the image ships no `gh` or
`fj` (issue #6902; earlier, issue #2465, shimmed them), so the only way to
open a PR, comment or file an issue is the relay line the prompt names.

The Filer always uses the relay under `read-only` (issue #2019; it was once
gated on the since-removed `ORCHESTRATOR_ENABLED`, whose off state kept a
degraded `gh issue create` attempt that failed and fell back to pasting the
findings into the PR body).

This is checked by capability, not by `CODE_FORGE`/`ISSUE_TRACKER` value
alone: the selected forge must implement bundle-relay (and host-side
draft-PR-create when it has pull requests), and the selected tracker must implement host-posted
comments. mkHarness's `readOnlyCapabilityOk` eval assert (issue #2526)
enforces this at `nix build` (Consumer eval) time, before an image can ever
exist, reading the same backend-registry capability bits the launcher's own
`checkReadOnlyCapabilityGate` checks; a mismatched combination throws at
build time naming the missing seam. The launcher's Go-level gate survives
only as a backstop against a *runtime* override of
`BOX_FORGE_AND_ISSUE_ACCESS`/`CODE_FORGE`/`ISSUE_TRACKER` past what nix
already validated — it exits with a startup error naming the missing seam in
that case. `local` satisfies the check by construction (there is no other
way for it to work); `github` satisfies it as of issue #1919; `forgejo`
satisfies it via the `relayCapable`/`hostPostingCapable` registry bits this
issue (#2526) itself added to its backend row. The `jira` tracker satisfies the
tracker side as of issue #6355, via `hostPostingCapable` on its row, but only
alongside a `github`, `forgejo`, or `git` forge (the plain `git` forge
satisfies the forge side as of issue #6898, bundle relay only, no draft PR).
The check is unconditional since issue #6901 removed the `read-write` mode
that was exempt from it.

Every Box has no write path to begin with, so there is no write-enabled flag
to forward: the prompt fragments render the host-relayed arms
unconditionally (`BOX_WRITE_ENABLED` is gone), and an unset or garbled value
can never fall open into a write-capable path.

Read-only gets the guarantee [two-actor
separation](#two-actor-separation-retired) used to provide — a Box that
cannot unilaterally land on the base branch — by capability alone: the Box
holds no forge credential, so it cannot open a PR or merge one in the first
place, at the cost of the Launcher doing more host-side work per issue.

### Signal socket (`BOX_SIGNAL_CARRIER=socket`)

Since 0.22 (issue #4376) the three mid-run signal channels
(`SPINDRIFT_COMMENT`, `SPINDRIFT_PR_INTENT`, `SPINDRIFT_ISSUE_INTENT`) cross
the Box seam over a per-Dispatch Signal socket by default, for every
Dispatch kind (work, research, butler), under `spindrift dispatch`,
`spindrift research` and the daemon alike ([ADR
0052](adr/0052-mid-run-signals-cross-the-seam-over-a-launcher-socket.md)).
`--box-signal-carrier log` is the opt-out: it restores the older carrier,
nonce-guarded marker lines in the Box's stdout log, exactly as it behaved
before, and stays selectable for the whole 0.22 minor (removing it is a
separate, later decision). The socket closes the defect the log carrier
can't: the `BASH_MAX_OUTPUT_LENGTH`
Bash output cap (see [Claude Code output caps](#claude-code-output-caps))
truncates a large payload before the marker line ever reaches the log,
silently losing the signal.

The Launcher starts the listener before the container comes up and mounts
it read-write at the in-Box path `/signal-socket.sock`, beside the registry
proxy's own socket. It hands the Box `SIGNAL_SOCKET_ENDPOINT`
(`unix:///signal-socket.sock`, or `http://host:port` on the TCP fallback)
and, on the TCP fallback only, `SIGNAL_SOCKET_SECRET` — a secret minted
independently of `RUN_NONCE` and kept off argv. The listener closes at Box
exit; its accepted buffer stays readable after that, until settle has
consumed it.

The transport is decided by the same per-Dispatch
`RegistryProxyTransport` probe the registry proxy itself consumes
(`cmd/launcher/internal/dispatch/box.go`) — one probe serves
both seams — and returns one of three verdicts: a unix socket,
its TCP fallback, or an indeterminate/unavailable answer.
`spindrift doctor` surfaces this ahead of time: when the carrier resolves to
`socket` (set to it, or unset) it adds an Advisory
`signal-socket-transport` row (the row renders only for `socket`;
nothing prints under an explicit `log`) reporting `unix socket` or `tcp`. Three cases degrade that row, each
with a message naming the mode: `NETWORK_MODE=none`, which
degrades regardless of the transport and without running the probe at
all (loopback is torn down outright, so there is nothing to check);
`NETWORK_MODE=no-host-loopback` with a runtime that cannot pass the unix
socket, where the probe itself fails (it refuses the TCP fallback this mode
denies) and the row degrades with the probe's error; and an indeterminate
probe answer. The row's own TCP-under-`no-host-loopback` message is a
backstop kept for defence in depth: neither a live probe nor the [probe
cache](#registry-transport-probe-cache) reaches it (issue #3775).
Advisory means the row never fails `spindrift doctor` itself, it just
tells the operator before dispatch what the Dispatch-level gate below
would otherwise only surface mid-run.

Requesting `socket` where the transport can't work fails closed, never a
silent fallback to `log`, and an unset knob is such a request: it
is treated exactly like an explicit `socket`, with no mode-dependent
default. So `NETWORK_MODE=none` fails at launcher
startup (the socket transport needs the loopback this mode tears down), and
`NETWORK_MODE=no-host-loopback` fails when each Dispatch starts, before the
Box container, because the per-Dispatch transport probe refuses the TCP
fallback under that mode (the Signal-socket gate on a TCP verdict is a
backstop kept for defence in depth, which neither a live probe nor the
probe cache reaches, issue #3775). Both errors name the mode, and the `none`
startup gate's message names the remedy, `--box-signal-carrier log`; the probe
error under `no-host-loopback` does not, so set it there yourself.
A Consumer that runs under one of these modes and has not set the knob
therefore sees the error after upgrading to 0.22 and must set `log`
explicitly.

The three log scanners still run under `socket` mode, but only to warn if a
marker line is still present in the log; such a line contributes no data —
no fallback, no double delivery. Put together, the rule is: a marker line
under `socket` mode is ignored with a warning and never contributes data,
and a `socket` request the transport cannot serve is always a startup or
Dispatch error, never a quiet fall back to `log`.

`BOX_SIGNAL_CARRIER` takes exactly two values, `log` or `socket`; the
default, when unset, is `socket` — see the knob's
own row in [Runtime configuration](#runtime-configuration). This is a
runtime-only knob — no `spindrift.*` setting and no flake option — so the
launcher takes it as `--box-signal-carrier log|socket` (a launcher with
`BOX_SIGNAL_CARRIER` in its environment exits 6), while the daemon reads it
from its own environment and forwards it to each child as that flag.
There is no live toggle: `BOX_SIGNAL_CARRIER=log nix run
.#daemon` opts every child the daemon starts from that point forward back
onto the log carrier, and a restart is the only way to change it again —
see [Daemon](#daemon). The in-Box front for `socket` mode is the `driver-exec
signal comment|pr-intent|issue-intent|thread-reply|status|issue` verb (issue #3724), which
reads `SIGNAL_SOCKET_ENDPOINT` and errors when it is unset — so it serves
the socket carrier only; under `log` the front stays what it has always
been, a nonce-guarded marker line the Box prints. `box` and in-Box
prompt assembly still read an empty carrier as `log`; that
covers an older host launcher that forwards nothing, and the current
launcher always forwards the resolved value.

Each subcommand takes its body from stdin or `-body-file`, never argv —
argv is world-readable through `/proc`, and a signal body can run to tens
of KB. `-title`, `-type` and `-dedup` stay flags: all are short enough
that neither concern bites. `pr-intent` requires `-title`; `issue-intent`
requires `-title` and `-type` (`bug`, `enhancement` or `chore`), and
accepts a repeatable, optional `-dedup <site key>` per dedup term (issue
#3609), plus a repeatable `-cite <digest anchor>` and a `-metric <slug>`
that the Box requires whenever `CHORE_INPUT` is set (a tuning finding,
issue #4952) and that other Chores omit; `status` takes no flags. The
command's exit code is the acceptance: exit 0 prints a receipt —
`signal <kind> accepted: <n> bytes, <hash>, sequence <n>` — and the signal
is taken; a non-zero exit
prints `signal <kind> rejected (<status>): <reason>` and the signal was
NOT taken, so the agent can never mistake a rejection for success. A
usage failure the verb catches itself — an unknown flag, a stray
positional argument, a missing
`-title` or `-type` — ends on that same shape, `signal <kind> rejected
(usage): <reason>`, after any usage dump, so it survives a truncating
pipe; the verb also reports it on the socket's diagnostics-only
`/<kind>/usage` route, which the host only mirrors into the driver log
as a `usage` signal event (issue #3867). An explicit `-h`/`-help` is a
help request, not a usage failure, so it skips both the rejected line and
the report; with no kind at all — no args, or an unrecognised kind word —
the line drops the kind, `signal rejected (usage): <reason>`, and reports
on the kindless `/usage` route instead. The
socket carries a body whole — no marker line, no base64 — up to a hard
ceiling of 65536 bytes per field (`title`, `body`, `type` and each
`dedupTerms` entry alike); a body over that ceiling is refused outright,
never truncated, so an oversize send costs a retry rather than posting a
truncated verdict.

`driver-exec signal thread-reply -target <id> -kind thread|summary
-disposition addressed|declined|no-response-needed [-body-file <file>]`
posts to the `/thread-reply` route the Box's disposition on one PR review
item (issue #8154; see [PR review feedback](#pr-review-feedback)). `-target`
is the id the review text prints (`Thread id` for a thread, `Review id` for a
summary); the body, from stdin or `-body-file`, is the reply text and is
required, as the reason, for `declined`. A repeat for the same target
replaces the earlier one: the latest per target wins, in first-arrival
order. A reply naming a new target once `signalwire.MaxThreadReplyTargets`
(128) distinct targets are buffered is rejected (`thread_reply_cap`, 429; the
log carrier drops the line and counts it malformed). Under `log` the same
payload rides a
`SPINDRIFT_THREAD_REPLY <nonce> <base64 JSON {"target_id", "target_kind",
"disposition", "body"}>` marker line, validated and de-duplicated identically.
Both carriers fill `Result.ThreadDispositions` on the Dispatch result for
Settle, which posts the thread replies through `forge.threadReply` (issue
#8155; see [PR review feedback](#pr-review-feedback)). Settle answers the
fresh review-summary dispositions in one PR comment (issue #8156; see [PR
review feedback](#pr-review-feedback)).

`driver-exec signal issue <ref>` is the socket's one read of another
issue (issue #6894): it prints the issue's title, state, labels, body and
most recent comments in the shape of the subject issue's ISSUE TEXT,
bounded to 64 KiB of text with a `[truncated: issue exceeded 64KB or its
comments could not be read]` line when the cap cut something or the
comment fetch failed. `<ref>` is an issue number, `#number`,
`<scope>#number` or `KEY-number`; the host reads only the Dispatch's own
tracker and rejects a ref naming another repository or project (`signal
issue rejected (foreign_ref): ...`), so the verb is a canonical read, not
a `gh` passthrough. It takes exactly one positional ref and no flags
(anything else is a usage failure reported on `/issue/usage`), and works
over both the unix and the TCP+secret carriers.
The work, research and scout issue-read fragments instruct it only when
the host built an issue reader for a `socket`-carrier dispatch and
forwarded `BOX_SIGNAL_ISSUE_READ` (issue #6924), so no prompt offers a
verb the socket would answer `501`; otherwise, and always under `log`,
they render their `*-unreadable` sibling, and `local` keeps its
host-injected linked issues.

`driver-exec signal issue-search [-state open|closed] [-label <label>]
<text...>` is the matching search (issue #6895), for a dedup check before
filing: it prints one `#<number> [<state>] <title> (labels: ...)` line per
hit, `no matching issues` when nothing matches, and a final
`[results capped ...]` line when the 20-result cap or the title cap cut
something. `-state` defaults to `open`; the remaining arguments are joined
with single spaces as the text, so quoting is optional. `-label` takes only
one of `agent-review-finding`, `agent-research-reject`,
`agent-research-finding` and `agent-butler-finding`; the host refuses any
other value, `-state` value or query key (`signal issue-search rejected
(invalid_query): ...`), and the client pre-validates none of it. The search
is scoped to the Dispatch's own tracker with no repo or owner parameter, and
the text reaches GitHub quoted, so a qualifier such as `repo:x/y` cannot
widen it. It is served on GitHub and Forgejo trackers, and through a tracker
Connector that advertises `tracker.searchIssues` (otherwise the native
adapter answers); a tracker that cannot search answers `501 unsupported`,
and a Connector's Route table that does not allow the search answers `403
refused`. The audit log records it as a read, with the reply's hash and
size. Empty text is a usage failure reported on `/issue-search/usage`.

The Filer's dedup step runs the six searches (site key and all open issues,
then closed issues under each of the four provenance labels) through this verb
whenever the host built a searcher for a `socket`-carrier dispatch and
forwarded `BOX_SIGNAL_ISSUE_SEARCH` (issue #6924). A tracker that cannot
search and any tracker under the `log` carrier, which has no socket, render
the no-search fragment instead and rely on the host's site-key dedup (so under
`log` an open issue matching the subject or a closed provenance issue no
longer suppresses filing in-Box; the host-side site-key and line-range dedup
still applies); a `rejected (...)` reply is treated the same way.

The prompts instruct the verb under `socket` (issue #3726): prompt assembly
picks each of the three signal fragments — the research verdict comment, the
PR intent, and the Filer's issue intent — from the carrier at run time, so a
socket-mode agent is told to run `driver-exec signal <kind>` with explicit
fields and to read the command's exit code as the acceptance, with no nonce,
no base64 and no "print exactly one line" wording anywhere in its prompt.
Both variants of every fragment bake into the image, so flipping the knob
takes no rebuild. The in-Box marker gate (`box`, `cmd/launcher/box`) — the
post-driver resume nudge for a `ready` outcome with no PR intent — asks the socket's status route under `socket` instead of
re-scanning the Box log.

---

## Security

### Secret exposure model

The pieces below — two structural controls, the residual they don't close,
and the strongest posture available today — compose into the
operator-facing secret posture. Together they target a specific threat:
**self-inflicted context contamination** — the
Driver reading a secret into its own transcript, which then leaks out through
a legitimate sink (a per-issue log, a PR body, an issue comment) because
there is no output redaction. None of them claim to defend a compromised Box
against an attacker exfiltrating data over the network — that is a different
threat; see [Threat model](#threat-model) below for what the isolation
boundary does and does not promise.

1. **External-vault sourcing is the preferred, highly encouraged way to
   supply secrets.** `<SECRET>_CMD` / `--<secret>-cmd` (see [Runtime
   configuration](#runtime-configuration)) fetches a secret from an
   operator-controlled command — `rbw`, `op`, `pass`, `vault`, or anything
   that prints a value to stdout — at launch time, and holds it only in
   Launcher memory; the fetched value itself never lands on the host disk.
   The plaintext direct-value and `--<secret>-file` forms remain fully
   supported for operators without a vault and are not deprecated. Once a
   secret has a `_CMD` variant set, `harness.env` is expected to hold a
   fetch *recipe* (a vault item reference) rather than a live credential.
   A locked vault or a pinentry prompt needs somewhere to put its prompt and
   read its unlock input, so this is TTY-gated: when the launcher's own
   stdin and stderr are both real terminals, the secret command inherits
   them as raw file descriptors — no PTY allocation, no stream proxying —
   so a master password flows terminal → vault tool without transiting
   Launcher memory. Stdout is unaffected either way: it is always captured
   as the secret and never printed. Non-interactively (CI, a pipe, a
   redirect), behaviour is unchanged from before this gate existed — stderr
   discarded, stdin not attached, so a vault tool can't block the run
   waiting on input that will never come. A command that still fails —
   non-zero exit, or empty stdout — aborts the launch with a message that
   names the knob, the exit code (non-zero exit only), and a generic,
   tool-agnostic remediation hint ("your vault may be locked; unlock it
   (e.g. `rbw unlock`) and re-run"); the command string, its captured
   stdout, and its captured stderr never appear in that message or in a
   log.
2. **The Box can't read its own credentials (per Driver).** Under the claude Driver, a
   `PreToolUse` hook (`env-credential-scrub.sh`, issue #1927) rewrites every
   Bash call to `unset` every variable in the shared credential list
   (the variables of every credential rule, `envFiles` and `envMerges` row,
   `agent/credential-vars`) before it runs, so a spawned subprocess never
   inherits a credential, and a second `PreToolUse` hook (`credential-deny.sh`) denies any
   `Read`/`Bash`/`Edit`/`Write` call targeting a known credential path. Both are always-on Harness
   defaults, no operator configuration. The opencode Driver never runs
   Claude's hook registration; a baked plugin (issue #5346) runs the path
   deny on its `bash`, `read`, `edit` and `write` calls and the scrub on
   `bash`, and an opencode permission config denies the same paths as a floor
   (issue #5345). A Target repo's own opencode config can widen parts of that
   floor but not the plugin's refusal; a Target repo's own opencode plugin could still
   rewrite a call after the guards ran, and if opencode cannot import the
   baked plugin it runs without it, leaving only the floor.
   The Driver also pins formatters and LSP servers off so a Target repo
   cannot start them with the full environment, but a Target-defined local
   MCP server still inherits it —
   see [Self-inflicted secret reads are denied per
   Driver](#self-inflicted-secret-reads-are-denied-per-driver).
3. **`GH_TOKEN` never reaches the Box.** `GH_TOKEN` is vault-sourceable like
   any other secret (point 1 above), but sourcing only controls how the
   *Launcher* gets it: no Box receives a forge token (issues #6900 and
   #6901), so a `Bash(env)` call in the Box shows no forge credential and
   there is no residual to cap. Two-actor separation (#380), which capped the
   blast radius of a token the Box held, is retired — see [Two-actor
   separation](#two-actor-separation-retired).
4. **The strongest available posture is zero GitHub token in the Box, and
   it is the default.** A `read-only` Box holds no forge credential (issue
   #6900), and `CODE_FORGE=local` + `ISSUE_TRACKER=local` (ADR 0033, ADR
   0032) work the same way: the repo and issue content arrive as read-only
   mounts, commits leave as a bundle the host relays, and every GitHub call
   happens Launcher-side. See [Local issue
   tracker](#local-issue-tracker-issue_trackerlocal) and [Local code
   forge](#local-code-forge-code_forgelocal).

### GitHub token permissions

The `agent-dispatch.yml` and `agent-recover.yml` workflows now authenticate via
a short-lived **GitHub App installation token** (see [GitHub App installation
token](#github-app-installation-token-recommended) below) rather than this PAT.
The permission table here is still the canonical list of scopes the harness
needs, host-side — the App is granted the same set — and the fine-grained PAT
remains in use for the host-side `spindrift dispatch` CLI and as the research
fallback.

Use a **fine-grained personal access token** with access to **only the Target
repository**. The token never reaches the Box (see [Read-only Box
token](#read-only-box-token)). Its only users are the Launcher (core's own git
push, relay, rebase, mirror seed and Ledger push, and `spindrift dispatch`
listing issues) and the github Connector, which presents it through the
host-attached credential and can use it only on the Routes in
`connectors/github/routes.nix`. The one-repo scoping bounds what a stolen host
token, or a misbehaving Connector, can touch. Routes limit endpoints, not
target repos, so the Connector can aim a declared GraphQL mutation at anything
the token reaches, which is why the one-repo scoping matters. It does not
bound the agent, which holds no token. A classic token needs the `repo` scope
(`public_repo` for a public repository).

| Permission | Access | Why |
|---|---|---|
| Metadata | read | repository lookup; GitHub grants it to every token |
| Issues | read and write | issue comments, labels, the claim and settle transitions, research verdicts, filed issues, the per-issue usage/cost comment; PR comments, which post through the issue comments endpoint |
| Pull requests | read and write | draft PR creation, the PR reads, the rebase merge (`PUT /pulls/{number}/merge`, with Contents write) and enabling auto-merge |
| Contents | read and write | the ready/draft flip: GitHub refuses `markPullRequestReadyForReview` and `convertPullRequestToDraft` to a fine-grained PAT without it, even with Pull requests write; the rebase merge; branch deletes; also core's own git (push, relay, rebase, mirror seed, Ledger push) |
| Checks | read | the CI state reads |
| Commit statuses | read | the CI state reads |
| Actions | read and write | **optional**: read lets the Connector fetch CI job logs (`GET /actions/jobs/{id}/logs`) for the failure excerpt; without it the excerpt is silently dropped. Write lets self-heal re-run failed CI jobs once when a fix pass pushed no commit, and for a check that never started; without it the re-run is refused (403 or 404): a no-commit fix pass ends `fix-no-op` with the error in the comment, and a never-started check's refused re-run comments and falls through to a fix pass |
| Administration | read | **optional**: doctor's `branch-protection` row reads the classic protection rule (`GET /branches/{branch}/protection`). Without it the classic rule stays unread, so only a repository ruleset is definitive and a classic-only repo reports an error, never "unprotected" |
| Workflows | read and write | **off by default**: grant only when an issue edits `.github/workflows/*`. Agent branches run in-repo, so `pull_request` events carry repository secrets, and the Launcher pushes the agent-authored branch: with this permission an injected agent's commits touching `.github/workflows/*` get pushed and can rewrite CI or exfiltrate those secrets; without it the push is refused |

### Read-only Box token

Under [`BOX_FORGE_AND_ISSUE_ACCESS=read-only`](#read-only-box-box_forge_and_issue_accessread-only)
the Box holds no forge token at all (issue #6900) and the image ships no forge
CLI (issue #6902), so there is no read-scoped Box token to provision: the Box
clones the host-fetched mirror and reads the issue through host-answered
Signal-socket verbs, and the Launcher applies every write with its own
`GH_TOKEN`, scoped by the table above. A fully injection-steered Box cannot
open a PR, push a branch, or comment, because it holds nothing that could.
`BOX_GH_TOKEN`, `BOX_FORGEJO_TOKEN` and `BOX_FORGE_CREDENTIAL` are removed
knobs; setting one fails (see [MIGRATING.md](../MIGRATING.md)).

### GitHub App installation token (recommended)

`agent-dispatch.yml` and `agent-recover.yml` do not read `SPINDRIFT_GH_TOKEN`.
Each run instead mints a short-lived **GitHub App installation token** with
`actions/create-github-app-token`, feeding the same `gh-token` input the
composite `agent-setup` action already consumed. Nothing downstream changed —
the whole token seam is `gh` reading `GH_TOKEN` from the environment, so this
is a source-only swap at the mint step.

Provision a **worker App** installed on **only the Target repository**, granting
the same scopes [the PAT table](#github-token-permissions) lists, and store its
App ID as a repository variable and its private key as a repository secret:

| name                                       | kind     | value                              |
| ------------------------------------------ | -------- | ---------------------------------- |
| `SPINDRIFT_AGENT_WORKER_APP_ID`            | variable | the App's numeric App ID           |
| `SPINDRIFT_AGENT_WORKER_APP_PRIVATE_KEY`   | secret   | a generated private key (PEM body) |

The workflows read the ID as `vars.SPINDRIFT_AGENT_WORKER_APP_ID`, so an ID
stored as a secret reads as empty and the mint step fails.

Why an App instead of the PAT: every App installation gets its **own rate-limit
bucket**, isolated from every personal PAT on the account. The
dispatch / CI-polling / merge burst that was tripping GitHub's 403 / secondary
rate limits now draws on that dedicated bucket. Confirm from a run with `gh api
rate_limit` — the calls should draw down the installation's quota, not the
user's. Like the PAT's one-repo scoping, the single-repo installation bounds
what a stolen installation token, or a misbehaving Connector, can touch:
nothing but the one repo the App is installed on. The agent holds no
installation token.

**Token lifetime on long runs.** An installation token expires **~1h after
minting**, which used to mean a run exceeding that window would fail at `gh pr
merge` on a stale token (issue #1027). `agent-dispatch.yml` and
`agent-recover.yml` now pair the mint step with the `gh-token-refresher`
composite action (`.github/actions/gh-token-refresher`): it re-mints a fresh
installation token every 45 minutes for the rest of the job — directly against
the App's installation-token endpoint, signing its own short-lived JWT with the
App private key — and writes it to a file in `$RUNNER_TEMP`, exported as
`GH_APP_TOKEN_FILE`. The private key stays in that backgrounded loop's
memory and a runner-temp file removed when the job ends; only the resulting
~1h tokens ever touch disk, and neither the key nor the launcher's own
`GH_TOKEN` reaches the Box.

The launcher's `--gh-token-refresh-file` flag (`GH_TOKEN_REFRESH_FILE` knob)
points at that file: once set, the github row's credential source in the
Connector runtime (`credsource.File`) re-reads it at each use and keeps the last
good token when a read fails or finds it empty. A Connector request and each
core git op (push, relay, rebase, merge, mirror seed, Ledger push) draw on
whatever the refresher most recently minted rather than the token captured at
job start; no process environment variable carries the rotation. The knob is
optional and off by default — an unset `GH_TOKEN_REFRESH_FILE` leaves `GH_TOKEN`
static for the whole run, as before (the fine-grained-PAT path, and any
deployment that doesn't wire up a refresher, are unaffected). Only the
launcher and the daemon read the file: `agent-setup` freezes the initial token into
`GH_TOKEN` for every later step, so the workflows' own shell `gh` steps after
the launcher (the dispatch blocked-release, the recover park) re-read
`$GH_APP_TOKEN_FILE` before calling `gh` (issue #5259).

**Refresh intervals.** Two intervals drive the refresher loop, and both are
picked against the ~1h installation-token lifetime it exists to stay ahead of.
The **45m refresh cadence** re-mints roughly a quarter-hour before the live
token would expire — long enough not to hammer the mint endpoint, short enough
to leave slack if one attempt runs slow. The **5m failure backoff** retries a
transient mint failure (a network blip, a transient API error) without waiting
out the full 45m cycle, so a single miss still leaves several more attempts
inside that same hour. Both values are the `sleep_secs` literals in
`.github/actions/gh-token-refresher/action.yml`, which `agent-dispatch.yml` and
`agent-recover.yml` use through the action.

### Research token (least-privilege, optional)

The research dispatch kind (ADR 0022) authenticates with a second, separately
scoped **GitHub App**, kept disjoint from the work App (a distinct App, or a
distinct installation) so the advise-only scope can never widen to the work
scope. Provision the App with the three permissions below, install it on the
Target repo, and store its App ID as the `SPINDRIFT_AGENT_RESEARCH_APP_ID`
repository variable and its private key as the
`SPINDRIFT_AGENT_RESEARCH_APP_PRIVATE_KEY` repository secret;
`agent-research.yml` mints a short-lived installation token from them per run
(via `actions/create-github-app-token`) and hands it to the shared
`agent-setup` seam:

| permission        | level     | why                                       |
| ----------------- | --------- | ------------------------------------------ |
| Contents          | Read      | clone the repo to review it — never push   |
| Issues            | Read and write | read the issue; write the verdict comment and swap research labels |
| Metadata          | Read      | mandatory baseline, auto-selected          |

This is the enforcement boundary that makes advise-only real: with Contents
read-only, neither the Launcher nor anyone holding a stolen research token can
push a branch, open a PR, or merge, whatever an injection-steered researcher's
output asks for. The researcher itself holds no token ([Read-only Box
token](#read-only-box-token)), so the blast radius collapses to a bad comment
a human reads anyway. The installation token is short-lived (expires ~1h after
minting) and draws on the research installation's own rate-limit bucket,
isolated from the work App and any personal PAT.

The research App is optional. Leave the `SPINDRIFT_AGENT_RESEARCH_APP_ID`
variable unset and `agent-research.yml` skips the mint step and falls back to
the `SPINDRIFT_GH_TOKEN` PAT (the [GitHub token
permissions](#github-token-permissions) table above) — research still works,
but gives up the read-only guarantee: the Launcher then holds a token that can
push a branch or open a PR, so a stolen token or a Launcher bug reaches further
than the research flow ever needs. An App ID stored as a secret instead of a
variable reads as empty, exactly like an unset one, and silently takes the same
fallback. Configure the dedicated App
when the blast radius matters more than one extra repo variable and secret to
manage.

### Threat model

The isolation story leaves a few trust assumptions on the repo side. They are
deliberate, not oversights — write them down so you can honour them:

1. **The label is the launch button.** Anyone who can apply the label on the
   Target repo dispatches an Agent whose output the Launcher pushes with a
   repo-write token. GitHub requires the triage role to label, so treat every
   label-applier (triage and up) as a trusted operator — the label *is* the
   authorization step.
2. **Issue body and comments are attacker-writable input.** Reading the issue is
   the Agent's whole job, so prompt injection is inherent to the design, not a
   bug to patch. The label gates *which* issues get dispatched — but once
   labeled, the issue body and **every comment from any GitHub user** feed the
   agent as prompt input. The trust boundary is the label, not the issue or
   comment author. The launcher drops comments a maintainer has minimized on
   GitHub from the transcript it renders, but that is a mitigation for that
   transcript only: the agent still fetches parent and linked issues itself
   through the host-answered `driver-exec signal issue` verb, minimized
   comments included. With `PR_REVIEW_FEEDBACK` on, the open agent PR's
   unresolved review threads and review summaries from **any reviewer** feed
   the agent the same way, so the label-applier vouches for every reviewer on
   the PR until #382's filter covers both (see [PR review
   feedback](#pr-review-feedback)). What bounds the blast radius is the host-mediated
   relays and nothing more, because the Box holds no forge token and has no
   host access.
   Decided comment-trust policy, not yet enforced (the vetted-transcript filter
   is #382; until it lands, every comment reaches the agent on every tracker):
   the filter will keep only comments whose GitHub `author_association` is
   `OWNER`, `MEMBER`, or `COLLABORATOR`. `CONTRIBUTOR` stays untrusted — one
   merged PR earns it. Forgejo and Jira comment payloads carry no association,
   so those trackers cannot attest a commenter's standing and their comments
   count as untrusted: unknown means untrusted (fail closed). Once the filter
   applies, a Forgejo or Jira transcript carries the issue body but no
   comments, so answering an `agent-ambiguous-spec` or `agent-research-unclear`
   question in a comment will not reach the agent — edit the issue body
   instead. No per-tracker escape hatch
   ships yet: a Forgejo collaborator probe
   (`GET /repos/{owner}/{repo}/collaborators/{login}`) or an explicit
   unknown-association entry in #383's trust allowlist are deferred until
   #382/#383 give them a consumer, so until then the issue-body workaround
   applies. The policy lives in one place, `forge.CommentTrusted`
   (`cmd/launcher/internal/forge/issuetext.go`); SECURITY.md, CLAUDE.md, and
   the Jira and Forgejo tracker entries summarize it — change them together.
3. **Branch protection is a hard prerequisite, not a nicety.** The token needs
   Contents RW to push its `agent/issue-N` branch, and that same scope permits
   pushing directly to the base branch — bypassing the PR flow entirely. Without
   branch protection **the harness is not safe to deploy**. Enable it on the
   base branch: block direct pushes (the PR is the only path in); require CI
   status checks to pass before merge; **do not require an external approving
   review** — a bot cannot approve its own PR, so that rule deadlocks autonomous
   self-merge. In repository settings, enable rebase merge to keep a linear
   history. Branch protection requires a public repo or a paid GitHub plan —
   **do not point the harness at a private repo on GitHub Free** where branch
   protection is unavailable.
4. **A fine-grained single-repo PAT is required, not recommended.** The token
   is host-only: the Launcher and the github Connector use it, and the Box
   never holds it. A broadly-scoped classic PAT or a multi-repo fine-grained
   PAT lets a stolen host token, or a misbehaving Connector, write to every
   repo the token reaches. Use a fine-grained PAT restricted to the single
   Target repo with the permissions in the [token permission
   table](#github-token-permissions), which also covers why Routes do not
   bound the target repo. That restriction bounds a stolen token or a
   misbehaving Connector to "anything, to one repo."
5. **Workflows:RW is off by default and carries elevated risk.** Agent PR
   branches live in-repo (not forks), so `pull_request` workflow events run
   with repository secrets. With Workflows:RW the Launcher pushes an injected
   agent's `.github/workflows/*` commits, which can rewrite CI to auto-pass
   status checks or exfiltrate Actions secrets. Grant it only
   when an issue explicitly edits `.github/workflows/*`, and treat that grant
   as escalated trust. See the [token permission table](#github-token-permissions)
   above. Without it, a push touching `.github/workflows/*` is refused; a
   read-only Box's relay failure parks the issue with the remedy, and
   queue-mode recover gives up at once (see [Read-only Box](#read-only-box-box_forge_and_issue_accessread-only)).

---

## Building on macOS

OCI images are Linux-only, so the `agent-image` package is a *Linux* derivation
even on a Mac. The launcher commands (`spindrift build`/`dispatch`) are native
and only *reference* the image path, so `nix flake check` never forces a Linux
build. Realizing the image is `spindrift build`'s job, and it handles the Mac
case for you:

- **Out of the box**: with no Linux builder, `spindrift build` builds the image
  inside an **ephemeral Nix container** on your `podman`/`docker` runtime (the
  machine that can *run* the Box can always *build* it), reusing a named `/nix`
  volume so rebuilds are incremental. Nothing to configure beyond the runtime
  you already need — just run it from your Consumer flake's directory.
- **Faster with a real Linux builder** (skips the container round-trip):
  - **nix-darwin**: enable `nix.linux-builder.enable = true;` (a small Linux VM
    nix uses automatically). `spindrift build` then realizes the image directly.
  - **Remote builder**: point nix at any Linux box via
    `nix.buildMachines` / `--builders`.
  - **Just build on Linux / CI** and load the result on the Mac.

The Nix container image the fallback uses is pinned by digest (default — a
pinned copy of the value rooted in `lib/build-constants.nix`:
`docker.io/nixos/nix@sha256:bf1d938835ab96312f098fa6c2e9cab367728e0aad0646ee3e02a787c80d8fb8`).
Digest pinning is a supply-chain safety measure: the container runs with the
consumer's working tree bind-mounted read-write, so an unpinned `:latest` tag
would be a silent code-execution vector. Override with the `nixBuilderImage`
parameter in your `mkHarness` call.

**Bumping the pin:** pull the image you want, inspect its digest, and update
`lib/build-constants.nix`, then both places the digest is copied into this
file — the `nixBuilderImage` row in the [option surface](#option-surface)
table and the pinned reference just above this section:

```bash
podman pull docker.io/nixos/nix:latest
podman image inspect --format '{{index .RepoDigests 0}}' nixos/nix
# → docker.io/nixos/nix@sha256:<new-digest>
```

---

## Customizing the template

The starter is a minimal Go example. To retarget it:

- **`packages` in `flake.nix`** — the toolchain baked into the image is one line
  (`p: [ p.go ]`), straight from nixpkgs. Swap it for your node/python/rust
  stack; add an `overlays` entry and matching input only if your stack needs one
  (e.g. `rust-overlay` for pinned Rust channels). The engine carries nothing
  language-specific (ADR 0003).
- **`prompts/issue-prompt.md`** — tune the agent's workflow (test commands,
  commit conventions, PR etiquette). If the Target repo ships a `commit` skill
  or `CLAUDE.md`, the agent picks it up from the clone automatically.
- **`prompts/fix-prompt.md`** — the warm-fix counterpart run on a
  CI-red fix box (`FIX_PASS` set); tune it in step with `issue-prompt.md`'s
  test commands and commit conventions.

---

## Design notes & ADRs

The harness reproduces the part that matters for isolation — *containerize the
runner, launch one box per issue* — and leans on nix for the toolchain instead
of a Dockerfile. The trade-offs:

- **Simpler & fewer deps**: nix + a container runtime + Claude Code. The
  orchestration is a small, nix-built Go binary (`cmd/launcher`, ADR 0007),
  including the in-box `box` program (ADR 0058); the only bash left is the
  generated shim that `exec`s it. No orchestration library, no Node
  runtime to import.
- **Cross-issue dependency ordering within a run.** For the `github` tracker,
  the launcher resolves each issue's blockers from GitHub's native
  issue-dependencies relationships first, falling back to parsing
  `depends on #N` / `blocked by #N` (inline or a `## Blocked by` list) from the
  issue body only when the native lookup yields nothing or errors — native
  wins whenever it returns any relationships, body text is never merged in.
  The launcher dispatches in dependency waves from the resolved edges, holding
  a dependent until each blocker's agent PR merges or, with no open agent PR,
  the blocker issue closes (see
  [`Readiness.Ready`](../cmd/launcher/internal/waves/blocker.go)); a blocker in
  another repo is satisfied only when its issue closes; a cycle aborts the run.
  Independent issues still run concurrently up to
  `MAX_PARALLEL`. A declared `## Touches` section gets the same wave-and-retry
  treatment when it overlaps an in-progress issue's (`OVERLAP_GATE`, default
  `defer`) — see [Declared touch-set overlap](#declared-touch-set-overlap).
- **Reproducible toolchain by construction** via the pinned flake, rather than a
  floating language-runtime base image.

See [`docs/adr/`](adr/) for the full architectural decision records,
including the Go launcher ([ADR 0007](adr/0007-runtime-logic-is-a-nix-built-go-binary.md)),
the pluggable OCI/bwrap runner ([ADR 0006](adr/0006-box-isolation-is-a-pluggable-runner.md)),
and nix-in-the-box ([ADR 0008](adr/0008-nix-is-a-first-class-default-in-the-box.md)).

An ADR's four-digit number is its identity: no two files under
`docs/adr/` may share one, so "ADR 0045" resolves to exactly one document
and a bare citation in code or prose needs no grep to follow.
`nix/checks/adr-numbers.nix` enforces it at Nix evaluation time —
`adr-numbers-unique` fails on a shared prefix and
`adr-numbers-well-formed` fails on an entry that is not a regular file
named `NNNN-<slug>.md`, without which a badly named ADR would escape the
uniqueness pin: that pin is handed only the well-formed regular files, so
a malformed name is filtered out before the pin rather than caught by it.
Both reach the gate through `sourceChecks`, so `nix build .#checks-inbox`
and `nix flake check` both carry them. Renumbering an ADR leaves a
header note naming its old number: `CHANGELOG.md` is
release-please-generated and is left as shipped, so its release notes
keep citing whatever number the ADR was published under.

**Glossary entry shape.** `nix/checks/context-entry-shape.nix` enforces, at
evaluation time, `CONTEXT.md`'s no-issue-number clause plus a 40-line cap of
its own: `context-entry-shape` fails on an entry longer than 40 lines or one
citing an issue number, naming the entry and the rule. An entry starts at a
`**Term**:` line standing alone after a blank line, so a one-line
`**Term**: text` entry, or a term line with no blank line before it, is read
as part of the previous entry. File paths and function names stay unchecked,
because no precise rule detects them. It reaches the gate through
`sourceChecks` in `nix/checks/default.nix` and the docs lane through its Check
row's `docsLane`.

**Check rows.** Every check file under `nix/checks` has one row in
`nix/checks/helpers/check-rows.nix`, keyed by its path without `.nix` (a
Driver's file is `drivers/<name>`). A row states what the file guards in one
sentence (`guards`), who depends on that property (`dependsOn`: one of
`Consumer`, `Box` or `CI`), and how many checks it defines (`attrs`). A file
that takes more than the shared `common` bundle also lists those arguments in
`extraArgs`. `nix/checks/default.nix` imports a file only through its row, so
adding a check file is writing a row.
Evaluation fails, naming the file, when a file has no row, a row names a
file that is not on disk, a row has no `guards` sentence or a `dependsOn`
outside those three, a row's `attrs` is missing or not an integer, a row's
`extraArgs` names an argument `default.nix` does not provide, a file defines
more checks than its `attrs` budget, two files define the same check name, a
lane field is empty or not a string, or a nested `drivers/<name>` row carries
one.
Lowering a budget needs no ceremony; raising one is a one-line diff a
reviewer sees ([ADR 0077](adr/0077-tests-carry-a-stated-purpose-and-a-counterweight.md)).
A row may also carry `imageOnly` (`checks-inbox` drops the file's checks),
`linuxOnly` (a darwin evaluation drops them, and the system-independent stamp
classifier reads it), `docsLane` (CI's docs lane builds the module's checks) or
`docsGuardExempt` (the docs-readers coverage guard skips the module), each
holding the reason as its value. `default.nix` derives every lane from them,
so no list there needs editing.

**Testdata budget.** `nix/checks/testdata-budget.nix` commits one number: the
total bytes of tracked files under any `testdata/` directory. The
`testdata-budget` check sums them in its build, from a store copy of the
source tree, so evaluating the checkset never walks the tree. It fails, naming both
numbers, when the total exceeds the budget. Lowering the budget needs no
ceremony; raising it is a one-line diff a reviewer asks about
([ADR 0077](adr/0077-tests-carry-a-stated-purpose-and-a-counterweight.md)).

**System-independent checks.** A literal `runCommand "<name>" { } "touch $out"`
stamp that provably reads no per-system input cannot differ between systems,
so `nix/checks/default.nix` exposes it under `checks.x86_64-linux` only. A
stamp qualifies when its `nix/checks` module (not `nix/checks/drivers`) takes
only system-free arguments, has no `@` header, uses `pkgs` for nothing but
`lib` and `runCommand`, names no token `platformTokenRe` matches, is stamped
in that module alone, and is not a linux-only check. Each member is evaluated
from its module re-imported with only those arguments, once per flake system
with a data-only `runCommand` that looks like a derivation but reports that
system, so a read of anything per-system, or of the platform through
`runCommand`, fails to evaluate or makes the stamp differ. The member itself
is then built directly as the literal stamp. `aarch64-linux` and
`aarch64-darwin` drop the members from `checks`, `checks-inbox` and
`checks-inbox-set`, so an aarch64-linux Box's `nix run .#gate` no longer runs
them; CI's x86_64-linux leg does. `checks-docs` keeps them on every system,
since the docs lane builds on aarch64-linux. `nix eval
.#legacyPackages.x86_64-linux.checkSystemSplit --json` lists
`systemIndependent` and, for every check kept on all systems,
`platformDependent` with the reason. The set (180 names) is smaller than
issue #7721's audit figure of about 576 because the audit judged verdicts by
hand and the derivation admits only stamps that provably read no per-system
input. `system-independent-checks-on-one-system` and
`system-independent-checks-read-no-platform` pin the split. The CI eval-stats
report shows the drop as the `Checks on x86_64-linux only` row beside the
per-system `Checks (<system>)` rows. The trade-off: members that match regexes
at evaluation, such as `builtins-compat`, `prompt-contract` and
`prompt-inject`, now run only under Linux's evaluator, so any divergence in
darwin's libc++ regex engine from libstdc++ goes uncaught.

---

## Background realize process isolation

Why does the image-freshness background realize run in a process group of
its own, and why does that make Ctrl-C orphan a `nix build` rather than kill
it? The answer sits in `NixRealizer`
(`cmd/launcher/internal/runner/nixrealize.go`), the launcher's only nix
invocation behind the runner seam. It shells out to `nix build` against a
hermetic `git+file` flake reference pinned to a specific rev — no checkout,
no pull, no working-tree mutation — and the wait function it returns wraps
any non-nil error with that flake reference and the child's bounded stderr.

**The fork/wait split.** `NixRealizer.Start` blocks only long enough to
fork/exec the `nix build` child (`cmd.Start`, never `cmd.Run`); it does not
wait for the build itself to finish. The returned wait function does that
waiting, separately, whenever the caller chooses to call it. The split is
the seam's requirement rather than this implementation's choice — see
`freshness.Realizer`'s own doc comment for why it is required to avoid
racing `os.Exit`. A realize surviving the launcher's own exit falls straight
out of this split: the child keeps running in the background regardless of
what happens to the launcher process afterward. That survival is the premise
[ADR 0019](adr/0019-dispatch-exits-at-the-wave-boundary.md) relies on —
dispatch can exit at a wave boundary while a background realize keeps the
single-user nix store's lock held for the build's full duration, on a
lifetime independent of the launcher process's own.

**Setpgid.** `Start` places the `nix build` child in its own process group
(`syscall.SysProcAttr{Setpgid: true}`) rather than letting it inherit the
launcher's. This is a narrower, separate concern from the fork/wait split
above: it isolates the child from signals delivered to the launcher's
process group for the child's *whole* lifetime, including while the
launcher is still running, not only after the launcher has already exited.
Without it, any signal delivered to the launcher's process group — after
the launcher has already exited (container/session teardown, a shell
delivering job-control signals to its foreground process group, ...), or at
the very moment such a signal is what's terminating the launcher — would
reach the still-running `nix build` child too and kill it mid-build, even
though the whole point of starting it in the background is for it to
outlive the launcher's own exit (again, the case ADR 0019 relies on).

**Why it can't be scoped away.** Setpgid is set once, at fork time, before
it's known what will eventually terminate the launcher — there is no later
point at which the code could decide "this termination is the ordinary
post-exit case, so isolate" versus "this termination is something else, so
don't." That single fork-time decision has to cover every subsequent
termination path uniformly.

**In practice, not just in theory.** `freshness.RealizeTip` fires
synchronously from the `fresh` closure inside `waves.RunContinuous` (the
closure itself is defined in `main.go`), so the launcher is usually still
alive, mid-wave, when Ctrl-C lands — the SIGINT is what terminates the
launcher, not something arriving after it's already gone. (The stale-image
path is the exception: `main.go` can exit on `ErrImageStale` within seconds
of a multi-minute realize starting, in `waves/continuous.go`, putting a
later Ctrl-C in the ordinary post-exit case instead.)

**The accepted cost: Ctrl-C.** A bare Ctrl-C at a terminal running the
launcher directly — as opposed to the two-stage signalled-stop latch a
driving loop or the daemon relies on (see [Dispatch exit
codes](#dispatch-exit-codes)) — is a hard abort: the shell's own job
control sends SIGINT to the whole foreground process group. Because
Setpgid already detached the `nix build` child from that group at fork
time, the SIGINT does not reach it: the child survives orphaned, still
holding the single-user nix store lock, rather than dying alongside the
launcher and the rest of the foreground group. This is accepted, not fixed,
because the very same fork-time Setpgid is what protects the ordinary
post-exit case `NixRealizer` exists for, and it can't be scoped to spare
Ctrl-C specifically, for the fork-time reason given above.

**A mitigation considered, not wired up.** A later, signal-delivery-time
fix could still forward the launcher's own SIGINT into the child's group
with `syscall.Kill(-pgid, syscall.SIGINT)` before the launcher exits. That
isn't wired up today: `Start`'s `(func() error, error)` return signature
exposes no pid or pgid to forward against, so this would need a seam change
first. The launcher's own SIGINT/SIGTERM registration,
`stopsignal.Notify` (behind `main.go`'s `installStopSignal` seam), is held
by the headless dispatch paths (the daemon holds its own), but its relay only
closes stop/abort channels; it has no hook that forwards a signal into a child's
group. So the orphaned-build cost of the Ctrl-C case is a deliberate,
currently-unmitigated cost, not one that's impossible to avoid.

---

## Review-prompt tuning measurements

[`docs/measurements/`](measurements/) holds writeups for changes that
calibrate the reviewer's own rubric. [Issue #3611's round-2 escalation
flip recalibration](measurements/3611-round-2-escalation-flip.md)
records both a before and an after arm; [issue #2696's
coverage-severity calibration](measurements/2696-coverage-severity.md)
records only its baseline, its after arm abandoned because later
rubric changes leave no window that isolates it.

---

## Research dispatch

`spindrift research` (and the selective `research <nums>` form, mirroring
`dispatch <nums>`) is a second, advise-only Dispatch kind (ADR 0022): each
container reviews one posted issue from inside a fresh clone of the Target
repo, then posts a single structured comment carrying a verdict — it never
edits the issue body, never closes it, and never promotes it to
`ready-for-agent`, with one narrow exception: filing a finding worth tracking
through the Filer, which stays relay-only and host-mediated in every mode
(see [Filer](#filer)), so the Box itself never writes to the tracker even for
this. A human always acts on the verdict.

Research shares the launcher's four canonical Dispatch states with `dispatch`,
but maps them to its own disjoint `github` label family — claiming an issue
never touches `ready-for-agent`/`agent-in-progress`/`agent-complete`, so an
issue can legitimately wear both a work label and a research label at once:

| label | meaning |
|-------|---------|
| `agent-research-trigger` | applying it fires one research run in CI; the claim strips it, so it self-clears and never re-fires on its own |
| `agent-research` | the standing research queue — `spindrift research` and the daemon (`nix run .#daemon -- research`) draw from it; every claim (CI's or the launcher's) strips it too, so a claimed issue drops out of the queue while a Box works it |
| `agent-research-in-progress` | a Box is reviewing the issue |
| `agent-research-recommend` | relevant and enriched — promote it |
| `agent-research-reject` | false positive, not worth doing, or a duplicate (named in the comment) — applying it closes the issue as not planned, automatically (see [Closing a rejected research issue](#closing-a-rejected-research-issue)) |
| `agent-research-unclear` | relevance needs an answer only a human has — answer, then re-apply `agent-research-trigger` (CI) or `agent-research` (daemon / `spindrift research` queue) |
| `agent-research-failed` | the Box crashed or produced no verdict — a human triage queue, distinct from `agent-research-reject` (a *successful* "this is a false positive" conclusion is `Complete`, never `Failed`) |
| `agent-research-finding` | filed by the Filer from a research finding (ADR 0041) — never carries a dispatch label; a human promotes it to `ready-for-agent` like any other issue |

Settle is strictly one-shot: parse the Outcome line, apply exactly one
terminal label, done — no CI watch, no self-heal fix passes, no merge, since
research never lands code. Retry is the same gesture as `dispatch`:
re-applying `agent-research-trigger` (CI) or `agent-research` (daemon /
`spindrift research` queue). Research dispatches also ignore blocker edges
entirely (enriching an issue is useful *especially* while it waits on a
blocker) and are homogeneous in kind — `research` and `dispatch` never mix
issues within one invocation. See the **Dispatch kind** / **Research
dispatch** glossary entries in [`CONTEXT.md`](../CONTEXT.md) for the full
vocabulary.

On GitHub, `.github/workflows/agent-research.yml` mirrors `agent-dispatch.yml`:
applying `agent-research-trigger` to an issue fires exactly one research
dispatch, claiming the issue (the trigger, the standing `agent-research`,
and the verdict/failed labels above — a work lifecycle label like
`ready-for-agent` survives the claim untouched), building, then
running `spindrift research` against that issue. It serializes per
`agent-research-<issue-number>`, so re-labeling the same issue queues behind
itself but a research run on an issue never queues behind (or blocks) a work
run on the same issue. It takes an optional second least-privilege token — see
[Research token](#research-token-least-privilege-optional) for the scopes and
what the fallback gives up. Labels must exist on the Target repo before first
use — see [Create the research labels](#create-the-research-labels-on-the-target-repo).

### Closing a rejected research issue

`agent-research-reject` is the one verdict with a mechanical next step, and
`.github/workflows/agent-research-close.yml` takes it: applying the label
closes the issue **as not planned** — never as completed, since research lands
no code and nothing was built. Nothing else about the verdict changes; the
label stays on the issue as the record of why it closed, and the researcher's
verdict comment stays as the record of what it found.

Automating the close is not tidiness. The Filer treats a *closed* issue
carrying `agent-research-reject` as a suppressing match and never refiles a
finding that matches one (see [Filer](#filer)), so while the close depended on
a human remembering, every still-open rejection left the same false positive
free to be filed again.

The workflow is deliberately thin: one `gh issue close --reason "not planned"`
on the built-in `GITHUB_TOKEN`, with `issues: write` and nothing else. It
claims no issue, builds no image, and needs neither the worker App nor
`SPINDRIFT_GH_TOKEN` — and because `GITHUB_TOKEN` events never trigger further
workflow runs, it cannot loop. Re-applying the label to an already-closed issue
is a no-op, not a reopen-and-reclose. The trust boundary is the same one the
rest of the control plane uses: the label, not the labeler — whoever can apply
`agent-research-reject` (a triage-role human, or the research App token writing
the verdict) gets the close.

`.forgejo/workflows/agent-research-close.yml` is the Forgejo Actions mirror,
closing over REST through the `forgejo-issue-close` composite action on the
`FORGEJO_TOKEN` secret. One platform difference: Forgejo issues have no
`state_reason`, so the close cannot be marked *not planned* there — the label
left on the issue carries that meaning instead.

### Self-contained research mode

`spindrift research --self-contained` (issue #2202) is a sub-mode of the
research kind for issues that are already self-contained — everything
needed to judge and enrich them lives in the issue body and its comments,
with no repository to read against. The flag clones no repo and runs none of
the ordinary research pass's repo-exploration steps: box skips the clone,
branch recovery, its toolchain nudge, devShell probe, and prefetch
entirely, standing up only an empty working directory before prompt
assembly. Because there's nothing to clone, this mode also needs
neither `REPO_SLUG` nor `GH_TOKEN` — startup validation relaxes the
otherwise-unconditional requirement for both when `--self-contained` is
paired with the research kind, so the natural pairing is a local issue
tracker (`ISSUE_TRACKER=local`) supplying the self-contained content, with
no forge repo configured at all.

The Box is driven by a distinct baked prompt,
`research-self-contained-prompt.md`, rather than the ordinary
`research-prompt.md` — it drops the EXPLORE-the-repo step and judges
relevance from the issue content alone. Like the ordinary research prompt,
it's overridable at runtime via the same
`--prompt-dir` prompt-directory override (issue #2200) for zero-rebuild
iteration — a custom prompt directory ships
`research-self-contained-prompt.md` alongside `research-prompt.md` to
override both. As with the ordinary research prompt, an unmodified copy of
the checked-in template renders its verdict markers at prompt assembly under
this override (see [Configuring the research verdict
vocabulary](#configuring-the-research-verdict-vocabulary-research_verdicts)).
Its machine-checkable verdict contract renders from the same
[`RESEARCH_VERDICTS`](#configuring-the-research-verdict-vocabulary-research_verdicts)
configured set as the ordinary prompt (issue #2201), so a custom vocabulary
reaches both. Settle is unchanged: self-contained research still posts
exactly one required verdict comment through the same configurable-verdict
path and applies exactly one terminal label — no repo means no code to
explore, not a different verdict contract or a looser one-comment rule.

`--self-contained` is meaningful only on the `research` subcommand;
`dispatch` and `recover` reject it outright rather than silently ignoring
it, since a no-repo work dispatch would have nothing to branch from or land
a PR onto. See [ADR 0022's amendment for issue
#2202](adr/0022-research-is-a-dispatch-kind.md#amendment-issue-2202-a-self-contained-no-repo-research-sub-mode)
for the full rationale.

## Butler

`spindrift butler [--chore <name>]` (and `--no-build`, mirroring the other
dispatch-family verbs) is a third Dispatch kind (ADR 0056): a one-shot sweep
of one standing Chore, keyed by chore name rather than by issue. Unlike
`dispatch`/`research`, nothing labels a Chore into being — each invocation
runs at most one Chore, and only one named in `BUTLER_CHORES` (schema key
`butlerChores`), a space-separated allowlist that defaults to none; the
built-in catalog ships four Chores, `bugs`, `refactor`, `docs-drift`,
and `tuning` (`templates/default/prompts/chores/`; `tuning` is
[records-scoped](#the-tuning-chore)). Naming a Chore in `BUTLER_CHORES`
with no matching `<name>.md` prompt in the chores directory fails the
Consumer's flake evaluation (`nix flake check`, or any build of the
harness), naming the Chore. Butler runs under
`CODE_FORGE=local`, `github`, or `forgejo`; `spindrift butler` refuses to
run under `git`.

The command evaluates every `BUTLER_CHORES` entry in order, or only the one
named by `--chore <name>`, and runs the first one **due** (issue #3877): its
interval (`BUTLER_EVERY`/`butlerEvery`, a bare default plus optional
`<chore>=<duration>` overrides; with no bare default the interval is `6h`,
and an override naming a Chore not in `BUTLER_CHORES` is rejected; `tuning`
carries its own `24h` default that only a `tuning=` override changes) has
elapsed since its last done commit, there is something new to scan, and no
other run holds a live claim on it. If none is due, or another run wins the race to claim it, the command
exits "no work" (exit code 2, the same signal `dispatch` gives an empty
queue) and prints why on stderr, e.g. `interval not elapsed` or `nothing to
scan`, per candidate Chore.

When the whole run ends not due, it also writes one `not_due` record per
not-due Chore to the daemon's report pipe, `{"event":"not_due","chore":"<name>","next_due":"<instant>"}`
(issue #4581). `next_due` is when that Chore's blocking reason lifts: for an
interval not yet elapsed, its last done commit plus its `BUTLER_EVERY`
interval; for a live claim, the moment the claim goes stale
(`BUTLER_CLAIM_TIMEOUT` after it was taken); for a spent daily budget, the
next midnight in the `DAEMON_AWAKE_WINDOW` zone; and `on_tip_move` for
"nothing new to scan", which only a moved branch tip lifts. An instant is
RFC3339 UTC. A daemon with the butler kind starts one butler child after
start-up to learn this, then sleeps the kind until the earliest `next_due`
(or until the tip moves, for `on_tip_move`) instead of re-running the
child on a backoff; it never reads the Ledger itself. A butler child
that reports no `not_due` record leaves the daemon on its
`DAEMON_IDLE_FLOOR`..`DAEMON_IDLE_CAP` backoff. See [Daemon](#daemon)'s
**Child-reported due**.

A Consumer adds its own Chore, or overrides a built-in one's prompt, by
shipping `<name>.md` at the root of mkHarness's `choresDir` and naming
it in `BUTLER_CHORES`. Setting `choresDir` replaces the whole built-in
catalog, so copy in any built-in Chore you still enable. Alternatively,
ship `chores/<name>.md` in a `SPINDRIFT_PROMPT_DIR` override directory
— but that override shadows all of `/agent/prompts`, so it must carry
the full prompt tree, not only `chores/`. No Chore is enabled by
default. Before it claims anything, the command checks every
`BUTLER_CHORES` entry (and `--chore`): a name outside `[A-Za-z0-9_-]`
or starting with `-`, a name listed more than once (issue #4143), or a
Chore with no `<name>.md` (under the `SPINDRIFT_PROMPT_DIR` override
when set, else in the image's baked `choresDir`, carried as the run
document's `CHORE_CATALOG`), exits 6
as a config error rather than leaving a claim standing for
`BUTLER_CLAIM_TIMEOUT` (issue #3905).
This prompt-file check is skipped when the run document carries no
`CHORE_CATALOG` (no `--input`, or a wrapper generated before this
change), so such a run keeps the old stale-claim behavior until the
wrapper is regenerated.

Every butler config failure exits 6 (config-invalid): a missing Filer, a
`CODE_FORGE` with no Ledger, an `ISSUE_TRACKER` that cannot file issues
host-side (the Filer relays findings only through host-side issue filing, so
they would be lost; issue #6343), a
malformed `BUTLER_CHORE_CLASSES`, a sweep cap above the day cap, a malformed
`BUTLER_EVERY`/`BUTLER_CLAIM_TIMEOUT`/`DAEMON_AWAKE_WINDOW`, and the
prompt-file check above. `spindrift doctor --butler` runs the same checks
and exits 2 instead (see [`spindrift doctor` exit
codes](#spindrift-doctor-exit-codes)). A
daemon with the butler kind in play — a bare invocation with a non-empty
`BUTLER_CHORES`, or an explicit `butler` selector — passes `--butler` to its
own startup doctor preflight and refuses to start when the butler cannot
run or its labels are missing — `agent-butler-finding`, plus
`agent-butler-patch` only while the patch rung is on
(`BUTLER_MAX_PATCHES_PER_DAY` above 0 and a matching `github`/`forgejo`
tracker and forge), plus `agent-tuning-finding` only while `tuning` is in
`BUTLER_CHORES` on `github` or `forgejo`; the
host still ensure-creates them when it files a finding. See the
[Daemon](#daemon) section's **Startup preflight** description
(issue #3920).

`BUTLER_CHORE_CLASSES` (schema key `butlerChoreClasses`) holds each Chore's
host-side allow-list of finding classes — the trust gate for auto-promotion
(issue #3880, below); the default covers the three code-scanning
built-ins (`tuning` never promotes), and a Chore with no entry never
promotes. The Box never controls this list: it only
ever sees it read-only, as `CHORE_CLASSES`, and only while today's
promotion budget still has room left (never while promotion is off or
the day's promotions are spent), so a Box whose findings can never
promote never spends reviewer turns on candidates it cannot win.
`BUTLER_PATCH_CLASSES` (issue #4072, ADR 0057) mirrors this: the Box sees
it read-only as `CHORE_PATCH_CLASSES`, and only while today's patch
budget still has room left (never while the patch rung is off or the
day's patches are spent). The butler prompt's patch instructions (issue
#4073) render only when `CHORE_PATCH_CLASSES` is non-empty, so a run with
no patch room carries no patch prose at all.
Each built-in Chore also carries a closed **class list** in
`lib/chore-catalog.nix` (issue #4766; that file is the source of the lists),
and the Box classifies each finding into
exactly one of them rather than inventing a slug. The host hands the list
over read-only as `CHORE_CLASS_LIST`: the catalog's list plus any extra
classes you configured for that Chore in `BUTLER_CHORE_CLASSES`, so a
promotion class you add can still be chosen. Unlike `CHORE_CLASSES`, it is
sent whether or not promotion has budget left, and `CHORE_CLASSES` keeps
meaning only the promotion subset the prompt shows as candidates. A
Consumer-declared Chore has no catalog entry, gets no `CHORE_CLASS_LIST`,
and keeps free-form slug classes. While `CHORE_CLASS_LIST` is set,
`driver-exec signal issue-intent -class` on the socket carrier rejects a
missing or off-list class, naming the valid ones, so the Box picks again; the
log carrier has no such check. The check is Box-side help only —
`BUTLER_CHORE_CLASSES` stays the sole trust gate, and the host never
checks or coerces a finding's class against the list. The catalog's default
promotion and patch classes must sit on the Chore's list, or flake
evaluation fails.
Every class, configured or Box-reported, shares one grammar (issue #3986):
a lowercase slug of letters, digits, and `-`, not starting with `-`, at most
40 characters; a configured class that isn't one fails `spindrift butler`
preflight (and `spindrift doctor --butler`) naming the class and the rule.
On the log carrier, settle re-validates each finding with the same rules the
socket enforces on receipt, and a finding that fails — a non-slug class
included — is skipped, with a host stderr line naming the rejection,
rather than filed with the bad field cleared (issue #3992).

A run claims the Chore's **Ledger** — its durable record, kept as a chain of
commits on `refs/spindrift/butler/<chore>` in the Target repo, never on a
branch. On the local forge that ref lives in the bare Accumulation repo and
moves with `git update-ref`. On `github` and `forgejo` it lives on the
Target repo's remote: the host fetches the Ledger refs once per run into
a throwaway scratch clone (alongside a shallow fetch of the base branch
the run scans), reads the Ledger from that copy, builds each state commit
there, and pushes it with `--force-with-lease` on the tip it read,
authenticated with the launcher's own credential (the `gh` CLI's for
GitHub, `FORGEJO_TOKEN` for Forgejo).
That push has its own refspec — it never goes through the bundle relay and
never touches `refs/heads/` — and a lost lease is a lost claim, not an
error. `git log refs/spindrift/butler/<chore>` (after `git fetch origin
'+refs/spindrift/butler/*:refs/spindrift/butler/*'` on a hosted forge) is
the Chore's full run history: every claim, every done commit's `lastSwept`
(the base branch revision), `cursor` (where in the tree the next run picks
up; a Record ID for `tuning`), `filed` (issues opened), and `usage`. The
claim itself guards against two runs working the same Chore at once — a live claim makes the next
invocation exit as "no work"; a claim older than `BUTLER_CLAIM_TIMEOUT`
(schema key `butlerClaimTimeout`, default `6h`) is treated as a crashed
worker's leftover and taken over, carrying `lastSwept` and `cursor` forward
from the last done commit so the takeover resumes the sweep rather than
restarting it. A run that itself crashes leaves the claim standing and exits
non-zero, so the next invocation's staleness check is the only recovery path
— there is no separate `recover` for butler. A sweep whose findings all fail
to file (typically a missing provenance label) counts as such a crash: the run
is marked failed, writes no Done commit, leaves the cursor and claim where they
were so the next run re-finds the findings, and exits non-zero so the daemon's
breaker counts it. A finding the tracker reports filed but with an unusable
URL never counts toward this: the issue exists, so the sweep finishes, logs a
`status=filed-unusable-url` line, and does not refile it. Such a finding still
counts as filed and spends its promotion or patch slot (it wears those labels),
recorded in the Ledger as a placeholder entry; a patch finding opens no PR, as
there is no issue number to open it against. The daemon surfaces
the all-failed sweep as a `settled` event with
`state=failed` and a note starting `all N finding(s) failed to file` (see
[Daemon](#daemon)); watch for that event. Because the claim stays live for
`BUTLER_CLAIM_TIMEOUT`, the breaker sees at most one such failure per Chore
per timeout, so with the default threshold and window one stalled Chore
cannot trip it alone. The breaker counts failures across the whole pool,
though, so other failures in the same window (other Chores, work, or
research) add to that one.

Four budget knobs (ADR 0056) cap a day of butler activity, summed across
every Chore currently listed in `BUTLER_CHORES` (drop a Chore from the list
and it stops counting): `BUTLER_MAX_SWEEPS_PER_DAY` (default `8`) caps runs
started, `BUTLER_MAX_FINDINGS_PER_DAY` (default `10`) caps findings filed,
and `BUTLER_DAILY_TOKEN_CEILING` (default `0`) caps the tokens completed runs
spent, as a backstop. `BUTLER_MAX_FINDINGS_PER_SWEEP` (default `5`) caps one
run: the Box's prompt names the cap, the Signal socket refuses findings
past it, and settle drops any that still arrive past it — from either
carrier — recording them as `dropped` in the Ledger. A run does not start
while fewer than that remain in the day's finding budget — bounding one
run's contribution, though two Chores claimed on separate slots at once can
each pass that check and jointly overshoot the day's budget. This headroom
gate only applies when `BUTLER_MAX_FINDINGS_PER_DAY` is non-zero, and
`BUTLER_MAX_FINDINGS_PER_SWEEP` must not exceed it — `spindrift butler`
rejects that combination up front. With the defaults (day `10`, sweep `5`),
a day that has already filed `6` or more refuses to start any further run,
so part of the day's budget can go unused. `0` means no limit. For
`BUTLER_MAX_FINDINGS_PER_SWEEP`, that only removes the per-sweep cap — a
run is still capped at the day's remaining `BUTLER_MAX_FINDINGS_PER_DAY`
headroom when that is set. Budgets gate only starting a run; a run already
under way is never stopped. The totals are walked from today's Ledger
commits once per run, with no second store, and "today" runs midnight to
midnight in `DAEMON_AWAKE_WINDOW`'s zone (UTC when that knob is unset).

Each run of a code Chore scans two things (`tuning` scans Records instead; see
[below](#the-tuning-chore)): `lastSwept..HEAD` of the base branch (what changed
since the last sweep) and the next slice of the tracked tree starting at
`cursor` (40 paths per run, so a large repo is swept incrementally across
many runs rather than all at once). It then runs exactly one advise-only Box
against that scope, driven by the Chore's prompt
(`templates/default/prompts/butler-prompt.md`, composed with the named
Chore's own prompt file). Like research, butler is advise-only: any finding
the Box relays is filed as its own issue through the Filer, carrying the
`agent-butler-finding` label and naming the Chore and the files involved.
By default that is the whole story, same as every other agent-filed issue
(see [Filer](#filer)) — but butler carries one opt-in exception to that
rule: auto-promotion (below). See the **Butler** / **Chore** / **Ledger**
glossary entries in [`CONTEXT.md`](../CONTEXT.md) for the full vocabulary.

The butler Box runs the read-only posture like every Box: it holds no forge
credential, and box installs the read-only git push hook on a
bundle-relaying forge. Treat the guard as defense in
depth on top of the prompt and the Filer relay; the real enforcement is that
the Box holds nothing that could write.

Auto-promotion (ADR 0056, issue #3880) adds `ready-for-agent` (or your
configured `LABEL`) to a finding at settle, host-side, when every one of
four gates holds: the finding's Box-tagged class is on
`BUTLER_CHORE_CLASSES` for this Chore (the trust gate above); it names
between 1 and `BUTLER_PROMOTION_MAX_FILES` (schema key
`butlerPromotionMaxFiles`, default `3`) file paths, counted off the
finding's dedup/site keys — a count of what the Box *claims*, not files
verified against the tree, which is what the in-Box reviewer's
"confined" check is for; a fresh in-Box `reviewer` subagent — spawned
only for allow-listed candidates, a quality filter rather than a trust
boundary — agreed (`butler-prompt.md`'s PROMOTION CANDIDATES step relays
its concurrence as plain text), running under `butler-review-prompt.md`,
which judges the finding handed to it rather than a branch diff, and
which the butler keeps in `--agents`, since an
advise-only run never gets the code-owned review pass that otherwise
replaces it; and today's `BUTLER_MAX_PROMOTIONS_PER_DAY` (schema key
`butlerMaxPromotionsPerDay`, default `0`) budget has room, part of the
same once-per-Sweep `chore.Room` the budgets above are walked into
(issue #3994), not a second Ledger walk at settle, so promotions another
run lands during a long run go uncounted here. Default `0` means promotion
is off — unlike every other butler budget, where `0` means no limit — so
enabling a Chore, or listing classes in `BUTLER_CHORE_CLASSES`, never
promotes anything by itself; it is not a start gate either, and a spent
promotion budget still lets sweeps run and file. A promoted finding's body
carries a visible **Auto-promoted** note naming the class, the file count
against the limit, and the reviewer's own concurrence quoted as literal
code-span text — so Box-written mentions, links, and formatting in it don't
render — and its URL lands in the Ledger done commit's `promoted` list
alongside the sweep's full `filed` list. Before filing, settle reserves the
slots it means to spend in a Ledger commit of their own (issue #3926), so a
done commit that never lands (a claim takeover, or a failed Ledger push) still
counts those promotions against the day's budget; a run that cannot
write the reservation files every finding plain, with no promotion and no
patch. A running butler Box never mutes the daemon's `jam` event
(issue #3922), so with promotion on, a jam can fire shortly before a
promoted finding makes dispatch runnable again.

The patch rung is a second opt-in step, judged before promotion but not
dependent on it: a finding whose diff clears every patch gate below is
landed by the host as a PR instead of promoted, even with promotion off;
one that fails any gate falls through to the promote/skip decision above.

The Ledger and `chore.Room` count a `patched` total alongside `filed`
and `promoted` (ADR 0057), and two host-only knobs configure the rung that
spends it: `BUTLER_MAX_PATCHES_PER_DAY` (schema key `butlerMaxPatchesPerDay`,
default `0`) caps butler findings landed as host-applied patch PRs per day,
same shape as `BUTLER_MAX_PROMOTIONS_PER_DAY` — `0` means the rung is off,
so enabling a Chore never patches anything by itself, and it is not a start
gate either. The same reservation commit also carries the patch slots settle
means to spend (issue #4111), so a patch PR opened ahead of a done commit
that never lands still counts against this budget. A patch candidate whose
class also clears the promotion allow-list is held eligible for a promotion
slot too, capped by the run's remaining room, so a lost done commit after
a landed patch can over-count that day's promotions but never leaves a
slot uncounted; a patch candidate outside the promotion allow-list never
holds one. `BUTLER_PATCH_CLASSES` (schema key `butlerPatchClasses`, default
`docs-drift=stale-reference`) is each Chore's host-side patch allow-list, in
the same `<chore>=<class>[,<class>...]` grammar as `BUTLER_CHORE_CLASSES`,
and is checked only when `BUTLER_MAX_PATCHES_PER_DAY > 0`: every entry's
classes must be a subset of that Chore's `BUTLER_CHORE_CLASSES` allow-list,
and every entry's Chore must be enabled in `BUTLER_CHORES` — either
violation is rejected at `spindrift butler`/daemon startup preflight,
naming the offending chore or class.

Three more host-only knobs bound what the rung will apply (issue #4075).
`BUTLER_PATCH_PATHS` (schema key `butlerPatchPaths`) is a comma-separated
glob list matched against every path in the diff: a path is admitted only
when it matches at least one plain entry and no `!`-prefixed entry. Its
default, `docs/**,*.md,!docs/adr/**,!**/CLAUDE.md,!**/CONTEXT.md,!**/CONTRIBUTING.md,!**/AGENTS.md,!skills/**,!templates/**,!fragments/**,!.github/**`,
admits documentation and root-level Markdown and denies the
agent-instruction files and directories (`**/CLAUDE.md`, `**/AGENTS.md`,
`skills/**`, and the rest of the built-in deny set); the four
agent-instruction file names are denied at any depth, matching
`MERGE_GUARD_PATHS`' `**/CLAUDE.md` style, while the directory entries stay
root-anchored. Setting the knob replaces the whole default, deny entries
included.
`BUTLER_PATCH_MAX_FILES` (schema key `butlerPatchMaxFiles`, default `3`)
caps the files a diff may touch, and `BUTLER_PATCH_MAX_LINES` (schema key
`butlerPatchMaxLines`, default `20`) caps its changed lines, added plus
removed, across the whole diff.
`BUTLER_PATCH_PATHS` gates what the host applies; `MERGE_GUARD_PATHS` still
gates what merges, and neither knob stands in for the other. A patch
candidate clears the rung only when every gate holds, checked in this order:
its class is on `BUTLER_PATCH_CLASSES`; the diff parses and every file in it
is a plain modification (no add, delete, rename, mode change, or binary
content); the file cap; the line cap; every path clears
`BUTLER_PATCH_PATHS`; every path is one of the finding's own site keys; the
in-Box reviewer concurred; and the day's patch budget has room. The first
gate that fails is logged at settle as `status=patch-skipped`, naming the
gate, and the finding is then judged exactly as if it carried no patch. A
diff that clears every gate but that `git apply` reads differently from
the gates' own parse, or that fails to apply to the scanned commit or the
current base head, logs `status=patch-apply-failed` instead, and the finding
falls through to the same promote/skip decision. A filed finding that
promotion then skips — including one whose patch failed to apply or land
and fell back to promotion — logs `status=promote-skipped`, naming the
first promotion gate that failed: `class not allow-listed`, `file count
outside host limit`, `touches a path the push credential cannot write` (a
dedup term names a file under `.github/workflows/`, which the push
credential lacks the Workflows permission to write), `no reviewer
concurrence`, or `no room` (the day's promotion budget is spent). With
promotion off for the Chore (no `BUTLER_MAX_PROMOTIONS_PER_DAY` budget, no
`LABEL`, or an empty `BUTLER_CHORE_CLASSES`), settle instead logs one
`status=promotion-off` line per sweep, when at least one finding filed,
rather than one per finding. A promoted or patched finding logs no
`promote-skipped` line (the sweep-level `promotion-off` line can still
appear with promotion off).

For a finding the patch rung accepts, settle apply-checks the finding's
own diff against the commit the run scanned, then re-fetches the base
branch's current head from the same scratch clone the run's Ledger and
scan share, applies the diff to that fresh tip, and — only once all
of that succeeds — commits it on top under the launcher's own identity
(`GIT_USER_NAME`/`GIT_USER_EMAIL`). It then files the finding issue as usual
(carrying both `agent-butler-finding` and `agent-butler-patch`, never a
dispatch label), pushes the committed patch to that issue's agent branch
with the launcher's own push credential — create-only: the push refuses
the base branch outright and any branch that already exists on the Target,
so it never overwrites a branch a human or a work Box pushed (issue #4104)
— and opens a **draft** PR closing the finding whose body opens with
a visible **Patched** note quoting the allow-listed class and the in-Box
reviewer's concurrence, then the finding issue's URL, then `Closes #N`,
recording the PR's URL in the Ledger done commit's `patched` list alongside
`filed` and `promoted`. Any failure along that path — a diff that does
not apply to the scanned commit or the fresh tip, a failed or refused push,
or a failed PR create — never fails the run; settle instead falls back to
judging the finding exactly as the promotion path would (spending a promotion
slot, not a patch slot). For a push/PR-create failure that means adding the
work label to the already-filed issue rather than repeating `PostIssue`,
so that issue keeps `agent-butler-patch` with no patch PR behind it —
always possible here, since the same PatchForge that pushed the branch also
carries `forge.IssueLabeler` (issue #4074). A failed PR create is checked
first, though, since a timeout or 5xx can arrive after the forge already
made the PR: if an open PR exists for the agent branch, settle treats it as
a landed patch instead (recorded under `patched`, handed to the merge gate,
never promoted). Only when no PR exists does settle delete the branch it
just pushed, best effort — a failed delete is logged as
`status=patch-branch-cleanup-failed` and promotion still happens — and a
failed lookup keeps the branch, since deleting a PR's head branch closes
that PR (issue #4112). On `ISSUE_TRACKER=local` the
rung is off before any of this: `butlerPatchForge` (`cmd/launcher/butler.go`)
never builds a PatchForge for a tracker that lacks `IssueLabeler`, so a local
finding is judged for promotion exactly as it would be with no patch at all
— never filed with the patch label to begin with. The patch rung therefore
needs a Code Forge that can both push a branch and open a draft PR host-side
(`github` and `forgejo`, same as auto-promotion needs a Ledger) and, since
issue #4074, an `ISSUE_TRACKER` that can add labels to an already-filed
issue: neither `CODE_FORGE=local` nor `git` backs the forge half, and
`ISSUE_TRACKER=local` can't label after filing, so a patch candidate on
those trackers/forges always falls back to promotion (or plain filing, when
promotion is off too). `ISSUE_TRACKER` must also name the same backend as
`CODE_FORGE` (`github`+`github` or `forgejo`+`forgejo`): `Closes #N` and the
`agent/issue-N` branch name an issue number in the forge's own namespace, so
a mismatched pairing — e.g. `ISSUE_TRACKER=forgejo` with `CODE_FORGE=github`
— would reference an unrelated issue, and the rung stays off there too.

A patch PR that did open lands through the work merge gate once the Done
commit is in (or once it is lost, below): the host hands it to the gate's
adopt entry point (`settle.SettlePatch`) with no Dispatcher, and the
butler kind's settle config sets `settle.Config.Unclaimed`, which forces
`MaxFixAttempts` to `0` (issue #4076). The gate polls CI to green, marks
the PR ready, applies the usual merge guard (`MERGE_GUARD_PATHS` downgrades
it back to manual), then follows `MERGE_MODE` exactly as for a work PR:
manual leaves it for a human, auto queues it at the forge, immediate merges
it host-side behind the existing stale-base preflight. A red run or a
CI-poll timeout leaves the PR in draft and adds a `landing failed: ...`
comment to the finding instead — no fix pass, no Box, no `agent-failed`;
the issue keeps only its two labels, sitting in the butler triage queue for
a human to promote or close. A clean merge closes the finding and marks it
`agent-complete` like any landed work PR. On the success path the gate runs
after the Done commit, so a crash mid-poll never leaves the Chore's claim
standing, and neither the Outcome's `patched` count nor the Ledger changes
because of how the gate resolves. The daemon's butler slot stays held while
the gate polls CI — idle time by construction, since the butler is the
idle-priority kind (`dispatchkind.PriorityIdle`).

If the Done commit is lost instead — a claim takeover wins the CAS, or the
Ledger push fails — the host logs `status=ledger-finish-failed` and still
hands every patch PR it already opened to the same gate, so none is left
open with no CI watch (issue #4118). Gating there cannot strand a claim the
Done commit would have released: after a lost CAS a rival already owns the
Chore, and after any other failure this run's claim stands until a
stale-claim takeover either way. The sweep still reports `ClaimLeft`, so the
Outcome's `patched` count stays `0` even though the gate may merge the PR;
the patch's Ledger reservation still counts it against the day's budget.
The Ledger's `LastSwept` and `Cursor` do not advance either, so the next
sweep re-reports the same finding, and only host dedup on the filed issue's
`spindrift-dedup` marker keeps it from landing a second patch PR.

### The tuning Chore

The fourth built-in Chore, `tuning` (ADR 0062), is the one **records-scoped**
Chore: it reads the root's Dispatch Records store (`.spindrift/dispatch-records.db`,
the same one `spindrift stats` reads) rather than the tree, so the Box never
sees the Records itself. It reuses the Ledger, claim, budgets, filing, and
dedup unchanged, with three differences.

**Due.** The `tuning` interval defaults to `24h` — a catalog default, so a bare
`BUTLER_EVERY` token does not move it; only `BUTLER_EVERY tuning=<duration>`
does. It is also due only when at least `BUTLER_TUNING_MIN_RECORDS` (schema key
`butlerTuningMinRecords`, default `20`) settled Records are newer than its Ledger
`cursor`, which for this Chore is a Record ID rather than a commit; the
no-work reason is `too few new settled records`.
While too few have settled, a daemon re-checks the store hourly (failed and
unmerged Dispatches move no branch tip, so a tip move would never lift it). The
window is the Records settled since the cursor Record, in the order the store
saw them settle (not claim order, so a long-running Dispatch claimed earlier
still lands in a later window); a cursor the store no longer holds restarts the
window from every settled Record, so the next sweep is due at once with the
whole store history as its window and an empty baseline. One way the cursor goes
unknown is a forced re-parse (`--reingest`) that changes a Record's ID, which
deletes the old row. A root with no store, or an empty one, is never due. A
live claim and the daily sweep, finding, and token budgets apply as for any
Chore. Dispatches launched on CI runners never reach a root's store, so only
Dispatches run from this root are counted.

**Digest.** Before launch the host renders a fixed markdown digest from the
store and hands it to the Box as the fenced `# CHORE INPUT` section
(`CHORE_INPUT`; a code Chore gets no such section). It covers the window from
the cursor to the latest settled Record — the Record count and notional cost —
as a summary plus a per-role table, each figure set beside the same figure over a
trailing 7-day baseline with a Δ. Every row carries its sample size `n` and a
stable anchor, and a row whose `n` is under `BUTLER_TUNING_MIN_SAMPLE` (schema key
`butlerTuningMinSample`, default `15`) is marked thin; the prompt tells the Box not
to argue from a thin row except as an `evidence-gap`. The figures come from the
same aggregation as `spindrift stats`, and the host computes every number. The
summary, each role, and each split value also carry a `reverted` row (the
reverted share of merged work) and a `churn` row (mean 14-day churn); their `n`
counts only matured Records, so they read `—` and thin until a Record matures.

`## Splits` adds a `revision`, `model`, and `prompt:<role>` sub-table, each
shown only when the window and baseline together hold more than one labelled
value (a Record with no value is not a value). Each value gets the summary rows
under anchors `<dim>:<value>:<metric>`, the value sanitized to letters, digits,
and `. _ + -`. `## Outliers` lists every failed, blocked, or ambiguous window
Record, then the 5 most expensive of the rest (anchor `record:<id>`).
`## Evidence` quotes each blocked review verdict and fix disposition in the
window under a host-written header (anchor
`evidence:<id>:<ordinal>:verdict|dispositions`); the Box-written text is
wrapped with promptfence so it cannot close its fence, and the prompt treats it
as data, never instructions. `## Prior findings` lists the last 10 tuning
findings, newest first (found by the `chore=tuning` term in their dedup marker,
so `local` and `jira` work too), each under anchor `finding:<number>` with a
state of `open`, `closed-completed`, `closed-not-planned`, `merged`, or
`merged-reopened`. A merged finding (the latest work Record for its issue
settled merged, or its PR was held at settle and the PR forge says a human has
since merged it) shows its PR's merge commit as Revision plus Before, After,
and Δ (after minus before) for its metric: the aggregate row its issue body's
Evidence table cites for that metric (else `summary:<metric>`), recomputed over
the Records settled after the merging Record (the held Record, for a later
human merge) as After against those settled before it (claimed within 7 days
of it) as Before. `n` is the after-side count, thin under
`BUTLER_TUNING_MIN_SAMPLE`; other states carry no Δ. A merged finding whose
issue was reopened after it closed (GitHub only, from the issue's `REOPENED`
state reason) shows `merged-reopened` instead, with the same Revision and Δ; a
reopened finding that never merged shows `open`. No settle time is stored, so a
Dispatch claimed before the merge but settled after it counts as after.
Closed-not-planned is told apart on the GitHub, Jira, and `local` trackers
(`Issue.ClosedNotPlanned`); on Forgejo a not-planned close renders
`closed-completed`. The tuning Chore's own butler Records count in the window
like any other kind's, so it can flag its own cost as `cost-waste`. A
`finding:` anchor is not an aggregate row and never counts toward the sample
floor.
`BUTLER_TUNING_DIGEST_BYTES` (schema key
`butlerTuningDigestBytes`, default `49152`) caps the digest: over it, Evidence
items drop first, then Outliers (cost outliers, then failures once those are
gone), then Prior findings (oldest first), and a closing line counting what was
omitted is written when it fits under the cap. The aggregate tables are never
trimmed, so a cap below them is exceeded. The digest knobs are host-only; the
Box never sees them.

**Findings.** The Box classifies each finding into one of six classes
(`cost-waste`, `quality-regression`, `prompt-gap`, `model-fit`, `knob-tuning`,
`evidence-gap`). The Chore never promotes and never patches: it has no default
`BUTLER_CHORE_CLASSES` or `BUTLER_PATCH_CLASSES` entry, and an entry naming it
is rejected at preflight. Each finding is filed with `agent-butler-finding` and
`agent-tuning-finding` (the host creates the label if missing) and carries the
`chore=tuning` term in its dedup marker; a PR closing it merges only by hand
(see [Merge guard](#merge-guard)). The finished sweep's Done commit moves the
cursor to the latest Record it covered.

`BUTLER_TUNING_COOLDOWN` (schema key `butlerTuningCooldown`, default `720h`, a
Go `time.ParseDuration` string -- there is no day unit) is how long a tuning
finding closed as not planned keeps suppressing a refile of the same pattern,
keyed `<class>:<target file>:<metric>`; after it the pattern may be filed
again. An open or closed-completed match always suppresses, and code Chores
keep permanent suppression. `0` means a not-planned close never suppresses; a
negative value is rejected at `spindrift butler` time and by `spindrift
doctor`. GitHub, `jira` and `local` report a close reason and time, so a
not-planned close there stops suppressing after the cooldown; `forgejo` has
no close reason, so every closed tuning finding keeps suppressing
permanently. On `jira` not planned means a Won't Do, Won't Fix or Declined
resolution. On `local` it is a human edit: add `closedreason: not-planned` to
the closed issue file (`closedat:` is stamped when settle or reconcile closes
it; add an RFC3339 `closedat:` to a hand-closed file, since a missing one never
expires).
Like the digest knobs it is host-only.

**Snapshot and validation.** The host stores the rendered digest in the Dispatch
Records store's `snapshots` table, keyed by the Chore and the sweep's Record ID,
before it launches the Box; the Ledger's Done commit carries only `snapshot:
{sweep, sha256}`, so the digest itself is never pushed. A tuning finding
names the digest anchors it argues from (a repeatable `-cite <anchor>`,
or `"cites"` on the log carrier) and the one metric it concerns (`-metric
<slug>`, a lowercase slug, or `"metric"`). Only the socket carrier enforces
this in the Box: `driver-exec signal issue-intent` requires both whenever
`CHORE_INPUT` is set and rejects a finding without them. On the log carrier
(`SPINDRIFT_ISSUE_INTENT` lines) nothing checks them in the Box; the host drops
a finding with no cites at settle, but does not check that a metric is present,
so a log-carrier finding with no metric is still filed. The target file is the
path part of each `-dedup path:Symbol` term. At settle the host checks each
finding against the stored snapshot and drops it, recording it in the Ledger's
`drops` (title and reason) and counting it in `dropped`, when:

- `unknown-cite`: a cite is not an anchor in the digest the sweep was served, or
  the finding has no cites;
- `missing-target`: a target file is missing or not tracked at the scanned
  HEAD, or the finding's dedup terms name no path;
- `thin-evidence`: none of the cited aggregate rows has `n` of at least
  `BUTLER_TUNING_MIN_SAMPLE`; only Summary, Roles and Splits rows count, so a
  finding citing only `record:` or `evidence:` anchors drops here. Class
  `evidence-gap` is exempt, since it argues that data is missing.

An upstream cause does not exempt a finding from `missing-target`: it still
targets the Target-repo knob, model choice, or prompt override where the
symptom shows and names the upstream cause in its body. With no such target the
agent files nothing, since filing upstream from a Consumer repo is out of scope
(PRD #4794, ADR 0062).

Each surviving finding that cites an aggregate row gets a host-appended
`## Evidence` section that re-renders those rows from the stored snapshot, so
a reader sees the host's figures rather than the Box's transcription of them.

## Stats

`spindrift stats [--json] [--reingest] [--root <dir>]... [--since <time>]
[--kind <kind>] [--include-inferred=false] [--by <dimension>[,<dimension>...]]` (ADR 0061) reports what past
Dispatches cost, read entirely from the Pass logs already on disk. It reads the
checkout the Dispatches ran from: the current directory, unless `--root` names
others (see Filters and roots below). It never contacts the tracker or the
forge. Parsing a log loads its Driver's Connector, so it needs a working podman
or bwrap runner for the [Connector sandbox](#connector-sandbox); on a host with
none, every log it would parse is skipped with a `skipping unreadable log`
warning.

**The stamp.** The host writes a `dispatch_start` `spindrift_op` as the first
line of every Pass log a Dispatch creates: each attempt's fresh log (a retry
rotates the previous one to `<path>.N`), each host fix pass
(`issue-<key>-fix-N.log`), and conflict-resolve. All carry the same Record ID,
minted at claim; a Dispatch that reaches a fix or conflict-resolve pass
without a claim (recover adopting an open PR) continues the primary log's
stamped Record ID and claim time, minting one on first use only when no
stamped primary log survives (an unreadable primary log also mints fresh,
splitting the Record, and the host warns with a `??` line on stderr). The
line is `{"type":"spindrift_op","spindrift_op":{"op":"dispatch_start","dispatch_start":{...}}}`
with `record_id`, `kind`, `dispatch_key`, `claim_time`, `started` (this log's
creation time), `revision`, `role_models` (role to model), `driver`,
`driver_version`, `knobs`, and `host_token`, a random value minted fresh for
each log and never handed to the Box (see the settled outcome below). The host
writes it, so a Box cannot forge it.
`knobs` is the effective value of every env-schema knob not marked `secret`;
secret knobs never appear, URL userinfo is stripped, and
`BOX_FORGE_AND_ISSUE_ACCESS` reads `read-only` for a kind that always runs
read-only (the butler). Other non-secret values, such as `GIT_USER_EMAIL` or
`JIRA_EMAIL`, appear as set, and CI uploads `.spindrift/logs/` as an Actions
artifact. `role_models` is the baked roster (run artifact
`ROLE_MODELS`) plus `main` from the effective `MODEL` and `reviewer` from a
dispatch-time `--review-model`; `driver_version` is run artifact
`DRIVER_VERSION`, the Driver CLI package version.

**Prompt template hashes.** The host forwards the Record ID into every Box it
starts for the Dispatch as `RECORD_ID`. After assembling the prompt, the Box
writes one `prompt_hashes` `spindrift_op` onto its Pass log:
`{"type":"spindrift_op","spindrift_op":{"op":"prompt_hashes","prompt_hashes":{"record_id":"...","roles":{...}}}}`.
`roles` maps each pass role the Box can run to the SHA-256 (lowercase hex) of
that role's template: `implement`, `fix`, `land`, `review`, and
`delta-review` for a fresh work Box; `legacy` for a host fix-pass Box, which
runs one fix-prompt pass; the kind name (`research`, `butler`) for a kind with
its own prompt. A Box started without a Record ID (an older host) writes none,
and neither does a conflict-resolve Box, which renders its own fixed prompt
rather than assembling one.
The template hash is the role's prompt assembled a second time with every
per-Dispatch variable replaced by a fixed placeholder (`${NAME}`), so two
Dispatches with the same harness setup hash equal whatever issue they worked,
while a template, fragment, gate, or knob change that alters the prompt moves
the hash. A substitution variable is per-Dispatch when its value is a fact of
the Dispatch rather than of the harness setup. The set is declared once, as
`perDispatchVars` in `cmd/launcher/internal/promptassembly/assemble.go`,
beside the substitution variables: `ISSUE_NUMBER`, `ISSUE_TITLE`,
`ISSUE_TEXT`, `BRANCH`, `DISPATCH_KEY`, `RUN_NONCE`, `CI_FAILURE_SUMMARY`, and
the Chore's sweep scope and budget (`CHORE_HEAD`, `CHORE_DIFF_RANGE`,
`CHORE_SLICE`, `CHORE_CLASSES`, `CHORE_PATCH_CLASSES`, `CHORE_MAX_FINDINGS`) and
the Chore input (`CHORE_INPUT`, the tuning digest): the fenced "# CHORE INPUT"
section's fixed prose is hashed, the digest inside it masked, and a Chore
with no input renders no section.
A new variable carrying a Dispatch fact must be added there, or its value
splits cohorts per issue; every other substitution variable is declared setup
in `setupVars` beside it. A test fails on any substitution variable in neither
list or in both, and on a listed name that is no longer one; a registry row's
rendered fragment variable is in neither list on purpose. The Chore's
identity (`CHORE_NAME`, its prompt, `CHORE_CLASS_LIST`) is setup and stays in
the hash. Masking replaces values
only; gates still see the real values, so a presence-gated section (for
example the CI failure section, or the patch section on a non-empty
`CHORE_PATCH_CLASSES`) still counts toward the hash. Two known cohort splits
follow: a fix pass whose CI failure detail could not be fetched hashes apart
from one that has it, and a butler run whose day's patch budget is spent
hashes apart from one with patch room left. Subagent prompts in the
`--agents` roster and run-time carried text (run-state handoff, review
findings) are not part of a role's template hash. Unlike the stamp, the hashes
are Box-reported, so an adversarial Box could forge them; treat them as a
cohort hint, not an attestation.

**The settled outcome.** When settle flushes its terminal decision, the host
appends one `dispatch_settled` `spindrift_op` to the Dispatch's primary Pass
log (`issue-<key>.log`), as
`{"type":"spindrift_op","spindrift_op":{"op":"dispatch_settled","dispatch_settled":{...}}}`
with `record_id`, `state` (`complete`, `failed`, `recoverable`, or
`ambiguous`), `reason`, `note`, `pr_url`, `merge_commit` (the forge's merge
commit for a PR settled `merged`, on `github` and `forgejo` when the forge
reports it, including a late-merge re-settle; empty otherwise), and `host_token`. Every terminal
settle path writes it: the work settle path, a Box that failed before settle,
research, the butler Chore, and recover. The write is best-effort and never
creates a missing log. A path with no Dispatch that ran (recover) settles the
prior work Dispatch's Record: a Dispatcher that never ran takes the Record ID
from the primary log's `dispatch_start` stamp, and one whose adopted PR needed
a fix or conflict pass continues that Record, its fix and conflict logs
carrying the prior stamp rather than a fresh ID. The last `dispatch_settled`
in the log wins, so a recover that lands turns a failed Record complete, and
`reconcile`'s late-merge sweep turns a PR left open into `merged` once it
merges (see [`reconcile`](#reconcile-late-merges-and-closing-a-local-issue)).
The upgrade overwrites the Record's structured reason with `merged`; the
original settle reason survives only in the note (`merged after settling
<reason>`), so counting late merges by original cause means reading the note. A
recover that adopts an orphan PR, or one from a log directory predating the
lineage marker, has its primary log quarantined; a fix pass then mints a fresh
Record that lives only in the fix logs. Settle never creates the missing primary log, so
that Record receives no `dispatch_settled` and stays `outcome: unknown`. A
Dispatch that failed before minting its Record ID (a claim error, for one)
appends nothing and warns: the stamp in its log names an earlier Dispatch's
Record, which it must not rewrite. The butler patch gate's settle of a finding
issue's patch PR appends nothing either: the finding issue has no Record of its
own, and the Chore's Record already settled. Research's `comment-post-failed`
and `verdict-apply-failed` stops are not terminal settles: the issue stays
`agent-research-in-progress`, no op is appended, and the Record stays
`outcome: unknown`. The Box's stdout shares the log and the Box knows its
Record ID, so it can print a well-formed op of its own. The host copies the
stamp's `host_token` into every op it appends, and the ingester accepts an op
only when its `record_id` and `host_token` both equal the stamp's, ignoring one
that names another Record. A Box-printed op lacks the token and is ignored as
forged, even as the log's last line. That rests on the Box never reading its
own Pass log: no runner mounts `.spindrift/logs` into it. The ingester also
ignores an op that anything but further `dispatch_settled` ops follows, since
the host appends only after the Box exits. A log stamped before `host_token`
existed has only that ordering rule, so a forged op as its last line still
counts. A launcher built before `host_token` existed appends ops without it,
so a tokened log it settles (an older `spindrift recover`, say) reads
`outcome: unknown` too. `reason` is the class of the decision:

- `complete`: `merged`, `manual` (a green PR left open for a human),
  `auto-merge-enqueued`, `merge-guard-hit`, `tuning-provenance` (the PR
  closes an `agent-tuning-finding` issue, so a human merges it),
  `merge-guard-check-error` (the changed paths or the closing issue could not
  be read), `merge-blocked` (the merge or the auto-merge enqueue failed after green; the PR stays open),
  `already-resolved`, `verdict` (research posted its verdict), `findings-filed`
  (a butler Chore filed its findings), and `recover-declined`;
- `failed`: `landing-failed`, `mark-ready-failed` (the green PR could not be
  marked ready, so it was neither merged nor handed off), `gate-terminal`,
  `ci-red` (CI red with no fix pass budget), `fix-exhausted`,
  `budget-exhausted`, `fix-failed`, `fix-no-op`,
  `relay-failed` (also recover's park, and salvage's park on a non-local
  tracker), `draft-pr-failed` (the relay landed, the draft-PR create failed),
  `blocked`, `no-outcome` (the Box printed no outcome line), `merge-unverified`
  (a merge `verifyMerged`'s reads contradicted; a read that keeps failing never
  produces it), `no-pr`
  (`status=merged` named a branch with no PR to verify), `box-failed` (the Box
  failed before settle), `research-failed`, `chore-failed`,
  `ledger-finish-failed`, `stopped`, `unreviewed` (the review loop
  stopped before its land pass finished, so nothing landed: a `status=ready`
  from another pass, or a signal-killed `CODE_FORGE=local` run with no
  success self-report and a bundle in the outbox whose loop stopped in
  implement or fix), and `marker-rejected` (no pass from the land pass on
  printed an accepted outcome line, and at least one printed a line the Box
  rejected, and `MARKER_FORMAT_RETRIES` ran out; the note quotes the last
  rejected line and why it failed);
- `ambiguous` and `recoverable` each name their own state;
- `in-progress`: `off-script` (the Box printed a status outside the outcome
  grammar) and `handoff-blocked` (relaying the blocked hand-off or opening its
  draft PR failed with nothing for `spindrift recover` to land). Never
  recorded: no op is appended and the issue stays in progress; the
  run's caller reads them, and the all-finished banner prints each as its
  row's banner word (`in-progress` and `merge-blocked`);
- `transition-refused` can accompany any terminal state, and replaces the
  path's own reason: with `JIRA_LIFECYCLE=status`, the tracker's workflow
  offered no transition to the mapped status, so the card stayed put. The issue
  carries a comment naming the from and to statuses and the transitions the
  workflow did offer, and the op's `note` repeats that text and names the
  reason and note it displaced.

A Record's `outcome` comes only from that op, and `outcome_source` says so:
`dispatch_settled`, or `none` when no log carried one. `box_status` is the
Box's own last `SPINDRIFT_OUTCOME` status in the primary log, kept separately
and never standing in for the outcome: a Box that said `ready` whose CI stayed
red is `outcome: failed`, `box_status: ready`.

**What it ingests.** Each Pass log under `.spindrift/logs` (a name matching
`issue-<key>.log...`). One that opens with a stamp joins its Record by Record
ID: `issue-<key>.log`, its fix-pass, conflict-resolve, and rotated
`issue-<key>.log.N` attempt logs, and the `.prior-run.N` quarantines of each
(a later Dispatch of the same key moves the earlier log aside, so these are
earlier runs, not copies), so a fix pass's spend counts toward its Dispatch.
A log without a stamp predates it and is read by inference: each
`issue-<key>.log` and each of its `.prior-run.N` quarantines starts one
Record. A research Dispatch and the work Dispatch that followed it on the same
issue are two such files, so they become two Records. Unstamped fix-pass
(`issue-<key>-fix-N.log`) and conflict-resolve
(`issue-<key>-conflict-resolve.log`) logs, with their `.N` retry siblings and
`.prior-run.N` quarantines, are folded into a Dispatch by time window: each
joins the Record of the same key with the latest claim time at or before its
own first timestamp, so a Dispatch's cost includes them. One with no such
Record (its primary log was deleted, or has not been ingested yet) becomes a
Record of its own, so the totals still match what was spent; it moves onto a
Dispatch of its key that turns up later and started before it. Unstamped
`issue-<key>.log.N` retry-attempt logs (an earlier attempt rotated aside within
one Dispatch) are skipped. Because an unstamped attempt is only read while it
is still `issue-<key>.log`, whether an earlier attempt within one Dispatch is
counted depends on whether a `stats` run happened before the retry rotated it
aside: if one did, it stays as its own Record; otherwise its spend is not
counted.

**Records.** A Record is one Dispatch: a Dispatch key, a claim time (the
stamp's; for an inferred Record the first timestamped event in the log, or the
file's mtime when it carries none, which makes the Record provisional), and its
passes with their role, models, USD, token counts, API calls, turns,
durations, and, for review passes, the verdict and the pass's final result
text (`verdict_text`), and, for fix passes, the dispositions the fix agent
wrote (`dispositions`). Its ID is
`<kind>:<Dispatch key>@<claim time>`, the claim time in UTC to the
millisecond (`work:42@2026-05-01T09:30:00.123Z`). A Record from a stamped
log is `attribution: stamped`: its ID, kind, and claim time are the stamp's,
and it carries the stamp's `revision`, `driver`, `driver_version`,
`role_models`, and `knobs`, and also `prompt_hashes` (role to template hash)
when the Dispatch's Boxes reported them. Only a `prompt_hashes` op whose
`record_id` matches its log's stamp counts, and the Record holds the union
across its logs (the attempt log's roles plus a fix pass's `legacy`). Any
other Record is `attribution: inferred`, carries none of those, and its kind
is inferred from the log by the first rule that matches:

1. a `butler-*` key is `butler`;
2. a log whose first Box start line (`==> claude <verb> ...`) carries a
   kind's announce verb other than work's `implementing` (in practice
   research's `researching`) is that kind, whatever its outcome status, so
   a research run that ends `blocked`, with no outcome line, or with a
   custom `RESEARCH_VERDICTS` verdict is `research`;
3. a log whose last agent-written `SPINDRIFT_OUTCOME` line (a host
   `synthetic=true` line does not count) carries a status only one kind
   emits is that kind: research's `recommend`, `reject`, `unclear`, or
   work's `ready`, `ambiguous`, `already-resolved` (`blocked` is both);
4. a log announcing `implementing`, or whose first `pass_start` event
   names a role, is `work`;
5. a log with no role-naming `pass_start` whose outcome status is
   `blocked` is a pre-orchestrator single-pass run, so `work`;
6. anything else is `unknown`.

Logs written before issue #734 announce a research run as `implementing`
too. Rule 3 still files such a log under `research` when it carries a
research-only status, but one that ended `blocked` or with no outcome
line cannot be told apart from work and counts as `work`.

An `unknown` Record is still stored and still counted. A Record is
`outcome: unknown` when no log carried a `dispatch_settled` op, as an
inferred Record's never does. A log that died before the agent's first turn
(no `result` event, or only plain startup output) is still a Record, with
zero cost, so crash frequency stays visible; only an empty file yields no
Record until it gains output.

**The store.** Records are cached in `.spindrift/dispatch-records.db`, a
SQLite database in the checkout. `.spindrift/` is git-ignored, so it is never
committed. The schema version lives in `PRAGMA user_version`; migrations only
move forward, and a binary refuses a database whose version is newer than its
own. The current schema is version 14. Version 2 added the `verdict_text` and
`dispositions` columns to passes. An older store opens, migrates, and keeps
its rows; the migrations also mark every ingested log as changed, so the first
plain `stats` after the upgrade re-parses every log still on disk and fills in
its Record's evidence. A Record whose log is gone keeps empty evidence.
Version 3 keys passes per source log as well, so re-ingesting a renamed
(quarantined) log does not double-count. Version 4 adds the `prompt_hashes`
table, keyed per source log like passes. Version 5 adds the settled-outcome
columns. Version 6 records each pass's source log name and each ingested
log's start, so an unstamped fix or conflict-resolve log can join its
Dispatch. Version 7 adds each pass's source log to its key and names the
satellite log that minted an orphan Record. Version 8 adds `merge_commit` and
the post-merge `reverted` and `matured_at` columns (see Reverts below),
upgrading a store in place with them empty. Version 9 adds the post-merge
`churn_14d` column (see Churn below) and clears every earlier `matured_at`
but keeps the `reverted` verdict, so the next pass judges churn and
re-judges it where it can. Version 10 adds the `settled_seq` column, the
store's monotonic settle order: the upsert assigns it the first time a row is
written as settled and never changes it, so it orders Records by when the host
settled them, which claim time cannot (a long-running Dispatch claims early and
settles late). Rows settled before the migration have no recorded settle time,
so the migration backfills them in claim order. `spindrift stats` JSONL carries
it as `settled_seq` (omitted until the Record is settled). Version 11 adds the
`tuning_snapshots` table (sweep Record ID, SHA-256, rendered digest, creation
time) holding the digest a tuning Chore sweep was served; it is host-private
and never pushed, since the Ledger carries only the Record ID and hash.
Version 12 adds the `pass_agents` table of per-pass, per-agent usage.
Version 13 replaces `tuning_snapshots` with a `snapshots` table keyed by Chore
and Record ID, so every records Chore stores the digest it was served;
tuning's rows carry over. Version 14 adds the `efforts` column to passes and
re-reads every log still on disk, so pi's Pass models become bare ids; a
Record whose log was already pruned keeps its suffixed ids, so `stats by model`
can still mix suffixed and bare ids for that history.
The store uses WAL journaling, so another process can read it while `stats`
writes. Because Records are kept in the database, they survive deleting the
logs they came from. Deleting the database instead loses every Record whose
log is gone: a re-run rebuilds only from the logs still on disk.

**Ingest at settle.** The host keeps the store current without a `stats`
run. Right after appending `dispatch_settled` to a Dispatch's primary Pass
log, it runs the same incremental ingest over that Dispatch's own logs in that
checkout's `.spindrift/logs` (the primary log, its rotated prior attempts, and
its fix and conflict-resolve logs), so the settled Record, its fix and
conflict-resolve passes included, is in the store as soon as the Dispatch
settles. Other Dispatches' logs, such as those of in-flight Daemon slots in
the same checkout, are left alone rather than re-parsed. This holds for
every Dispatch kind, under the Daemon and a manual `spindrift dispatch`
alike. Several Daemon slots settling at once each ingest through their own
connection; WAL journaling and immediate write transactions make them wait on
each other rather than fail, so every Record lands. Each ingest re-checks a
log's size and mtime under the write lock and discards its parse if the log
changed since it was read, so a slower ingest (a concurrent `stats` run, say)
never overwrites a fresher one; a log still being written can lag one ingest
behind. The ingest is best-effort: a failure (an unwritable store, or one of
the Dispatch's logs being unreadable, say) prints a `could not ingest` warning
on stderr and the Dispatch settles, reports, and exits exactly as it would
have. A later settle of the same Dispatch key or any `stats` run picks up
whatever it missed. A settle that appends no `dispatch_settled` op ingests
nothing.

**Pruning logs.** Ingest before you delete. A Record keeps only what was
ingested, so run `spindrift stats` (and `spindrift stats --reingest` after
upgrading the binary) before pruning `.spindrift/logs`. A log deleted before
any ingest is lost, and so is anything a later parser could have extracted
from it.

A store written before per-agent rows existed re-reads every log still on disk
on its next ingest to fill them in, with no `--reingest` needed; a Record whose
log is gone keeps no agent rows.

**Incremental ingest.** Each run first parses only the logs that are new or
changed. A log is skipped, unopened, when its path, size, and mtime match what
was recorded at its last ingest. A re-parsed log replaces its Record's passes
(an upsert by Record ID). A Record is replaced by a different ID in only three
cases, all when its still-present log re-parses to one: it was provisional
(a timestamped event appeared, or its mtime moved while it was still
provisional), `--reingest` found the log's size and mtime unchanged (a
parser change), or the log re-parses to the same start under a new ID (only
its inferred kind changed, as when it was ingested under an older store
schema or while still being written). The Record previously
ingested from that path is then dropped rather than kept beside it. A
timestamped Record stays in place when its path is reused by a new Dispatch, so
the new Dispatch gets its own Record. Any Record
stays in place when its log is deleted, and the next run forgets the deleted
path, so a later reuse starts a new Record. The one gap: a provisional log
deleted and its path reused with no run in between reads as the same Dispatch
growing, so its earlier Record is replaced. A log emptied in place keeps its
earlier Record, and whatever it later grows into is a new Record. Each run
reads every changed primary log before any fix or conflict-resolve log, so a
fix log finds the Dispatch it started under, and whenever a Record appears or
is dropped, every fix or conflict-resolve log of its key re-windows in the same
run, so the result does not depend on the order the logs were ingested in (a
primary that shows up later, or an empty one that gains output, picks up a
fix log first ingested as a Record of its own). A fix log that starts in the
same millisecond as its Dispatch's claim joins that Dispatch, and both logs
keep their passes. A fix log's passes are keyed by the file's own start and
name, so one renamed to `.prior-run.N` by the next Dispatch re-parses into the
same passes rather than doubling them, and an unstamped fix log whose
mtime-derived start slides past a later Dispatch's start moves there whole,
leaving no passes behind. The store records which fix or conflict-resolve log
minted an orphan Record, by that log's name. Such a log owns only a Record it
minted, and that is the only Record it leaves when it re-windows; a Record that
merely shares its ID, because a Dispatch claimed in the same millisecond, is
not its own. A renamed log carries its segment and that ownership with it, even
when a new log reuses its old name. Two different logs of one name stem (such
as `issue-42-fix-1.log.prior-run.1` and a fresh `issue-42-fix-1.log`) that
start in the same millisecond on one Record look like a rename, so whichever
is read last replaces the other's passes. A log from an older launcher
(unstamped) that is ingested while still being written, and whose inferred kind
later changes with the same key and claim time (`unknown` to `work`, or `work`
to `research` once its final `SPINDRIFT_OUTCOME` appears), replaces its stale
Record, and the fix or conflict-resolve logs joined to it re-window onto the
replacement. Logs the current launcher writes are stamped and unaffected. One
residual remains: if an orphan's owning log is deleted, a live peer that joined
it stays on the orphan Record after a primary that starts earlier appears (a
fix log at 11:00 and a conflict-resolve log at 12:00 ingested, the fix log
deleted, then a primary at 10:00 arrives, leaves the primary alone on its
Record and the conflict-resolve log on the orphan's), so the Dispatch stays
split, though each pass is still counted once.

Upgrading a store built by an older `stats` re-parses the logs still on disk
under the current rules. A Record whose log was already deleted keeps the kind
it was ingested with (for example `unknown`), with no fix or conflict-resolve
cost folded in. The upgrade infers which fix or conflict-resolve log minted
each orphan Record by the old rule (the log starts at the Record's claim
time), so a Record whose primary log was already deleted, and whose passes
predate per-log tracking, can be taken for an orphan.

A log ingest cannot read (a permissions or I/O error) is skipped with a
`warning: skipping unreadable log` line on stderr naming it. `stats` still
reports every other Record and exits 0. The skipped log is not recorded as
ingested, so the next run tries it again. A store failure, unlike an
unreadable log, still aborts with exit 1.

**Filters and roots.** `--root <dir>` is repeatable and names a checkout whose
`.spindrift` store to read; it defaults to the current directory. Each root
keeps its own store, and one query merges them: every Record carries its
`root` (the absolute path), and the merged Records are ordered by claim time,
then root, then ID. A root named twice, even through a symlink, is read once.
`--since <time>` (RFC 3339, or `YYYY-MM-DD` as UTC midnight) keeps Records
claimed at or after it, `--kind <kind>` keeps Records of exactly that kind (a
Dispatch kind or `unknown`; any other value is an error), and `--include-inferred=false` drops Records whose
attribution is `inferred` (default `true`). The
filters apply after the merge, to the table and to `--json` alike.

**Grouping.** `--by <dimension>[,<dimension>...]` splits the filtered, merged Records into
groups, each summarised on its own. `role` (the default) is the single table
described under Output. The others:

- `revision`: the Record's stamped `revision`. An inferred Record has none
  stamped, so it takes the revision on the latest `initial` `box` event of its
  kind and key at or before its claim time in the Daemon's event stream
  (unless an earlier Record of that key claimed after that event). That is
  computed at query time under `--by revision` only, never stored, and only
  when the root is the top of its own git checkout. An event stream that
  cannot be read, or a `git` that cannot run, is a warning on stderr, and
  those Records fall to `(none)`.
- `prompt:<role>`: that role's template hash from `prompt_hashes`. A role the
  Box cannot run is an error listing the valid ones.
- `knob:<NAME>`: the knob's value in the Record's snapshot. `NAME` must be a
  non-secret env-schema knob; a secret one is rejected, as it is never recorded.
  A stamped Record whose value is empty groups as `(empty)`; one with no
  snapshot of the knob (inferred, or stamped before it existed) as `(none)`.
- `model`: the Pass's models, sorted and joined with `+`.
- `driver`: the Record's stamped Driver. An inferred Record, or one stamped
  before Driver stamping existed, has none and lands in `(none)`.
- `agent`: the agent a Pass's tokens belong to, `main` for the main loop or a
  subagent role such as `worker` or `review-axis` (see Output). A Record is
  copied into every agent group one of its Passes names, each Pass projected
  onto that agent, so its token and API-call figures become that agent's row.
  USD, durations, turns, and the verdict cannot be split per agent: they stay
  whole on the `main` projection and are zero or cleared on a subagent's, so
  they sum across agent groups to the ungrouped total, as do output tokens and
  API calls. Input and cache tokens sum to the agent rows instead, which can
  exceed it: `claude`'s result usage, which supplies a Pass's own input and
  cache token totals, covers the main loop only, so its subagents' input and
  cache tokens appear in agent rows but never in the ungrouped totals. Under
  `claude` a subagent's output cannot be split per role: its rows show 0
  output, and the session output beyond the main loop's lands in a
  `(subagents)` group instead. A Pass
  with no agent rows (no usage, or a log no longer on disk to re-read) lands
  whole in `(none)`. Groups run `main` first, then by first appearance,
  `(none)` last.

`revision`, `driver`, `prompt:<role>`, and `knob:<NAME>` group whole Records,
while `role`, `model`, and `agent` are per Pass: a Record is split across the
groups its Passes fall in, and one with no Passes lands whole in `(none)`. Landed keys
count per group, so a split Record counts in every group it appears in. A
Record lacking the dimension (an inferred Record under `driver`, `prompt:`, or
`knob:`, a Pass with no model) lands in `(none)`. An unknown dimension, prompt
role, or knob, an empty name, an empty element, or a repeated dimension prints
an error and usage and exits 1.

`--by` takes one or more dimensions separated by commas, such as `--by
driver,role` or `--by role,agent`; whitespace around a comma is ignored. They nest in the order
given: the first dimension's groups, each split by the next, so a Pass-level
dimension after another sees only its group's Passes. Each group's header joins
one `<by> = <key>` pair per dimension with `, `, such as `role = implement,
model = opus`. `--by role` alone is the plain table; `role` in any longer list
groups as usual.

**Re-ingest.** `--reingest` re-parses every log still on disk, including those
whose path, size, and mtime match their last ingest, and upserts the result.
Run it after upgrading to a binary with a parser fix, to repair whatever
history is still on disk. If a parser fix changes the ID a log derives and
the log's size and mtime are unchanged, the stale Record is dropped, and any
fix or conflict-resolve logs that had joined it re-parse and rejoin the
replacement Record, so no pass is counted twice. A Record
whose log is gone is left exactly as stored: a parser fix cannot reach it.

**Output.** The default text output is a summary line (Records, passes, total
notional USD, the landed Dispatch keys, notional USD per landed key, and the
share of matured merges that were reverted, `Reverted: 67% of 3`, or `Reverted: —`
when none has matured, the mean 14-day churn, `Churn: 8% of 3`, or `Churn: —`,
and the outcome-source mix), followed by a
table with one row per pass role, in
pipeline order (`implement`, `review`, `fix`, `land`, `delta-review`, then any
other role alphabetically, and `(none)` for a pass logged without a role):
`PASSES`, `USD`, `AVG_USD`, `AVG_MIN`, `API_CALLS`, and `BLOCK_RATE`. The block
rate, the share of verdict-bearing passes that ended in `BLOCK`, is shown only
for `review` and `delta-review`; other roles show `-`. USD is the
API-equivalent list price of the tokens used, not money spent: on a
subscription plan you are not billed per token.

When any pass carries agent rows, the summary (plain and every `--by` group)
adds a second table after the role table, one row per agent: `AGENT`,
`PASSES`, `API_CALLS`, `INPUT`, `OUTPUT`, `CACHE_READ`, and `CACHE_WRITE`,
with `main` first, then descending total tokens, ties by name. It has no USD
column: Drivers report no per-agent cost. The rows are read through the
Driver named in `dispatch_start`: one for the main loop (`main`) plus one per
subagent role. They are additive per call (deduped by message id), so the
`main` row never includes subagent usage. A Driver that does not attribute
subagents (`opencode` today) shows only `main`. Under `claude` output tokens
come from the result event, so `main`'s output is the main loop's alone and
named subagent rows show 0 output. A `(subagents)` row holds the rest of the
session's output, which the result's per-model summary reports but cannot
attribute to a role; it has no API calls or input, and the totals include it.
A result whose per-model output sum is below its own `usage.output_tokens`
keeps the main-loop figure (no negative residual), so the totals can then
exceed the per-model output sum.

Text output prints the role and agent table cells, and every `--by` group key,
as recorded unless the label is empty, starts or ends with a space, or holds a
character that needs escaping (a control character, terminal escape sequence,
non-printable rune, invalid UTF-8, `"` or `\`), since a label such as a
subagent role comes from the Box. Such a label prints as a Go double-quoted
string with escapes (`"\x1b[2J"`, `"a\tb"`, `""`), so distinct group keys
never print as the same string. Quoting cannot split values that grouping has
already merged, though: a Box-authored agent named literally `main` or
`(none)` shares a row with the main loop or with Passes that ran no agent, and
under `--by knob:<NAME>` a recorded value of literally `(none)` or `(empty)`
shares a group with the absent or empty knob. Printable look-alikes (a
combining mark, say) still print as recorded; `--json` keeps the recorded
value. The `warning:` lines `spindrift stats` writes to stderr instead get
tabs and line breaks turned into spaces and other control characters and
terminal escape sequences removed, with or without `--json`, since a log path
or git's own stderr can carry any byte.

A landed key is a distinct (kind, Dispatch key) pair with at least one
Record settled `complete` with reason `merged`: a PR left open (`manual`,
`auto-merge-enqueued`, `merge-guard-hit`, `tuning-provenance`,
`merge-guard-check-error`, `merge-blocked`), `already-resolved`, a research
verdict, and filed butler findings are not landings. A PR settled
`auto-merge-enqueued` under `MERGE_MODE=auto`, or left for a human to merge, counts once `reconcile` (run
at the end of a `dispatch` that names no issues, or as `spindrift reconcile`)
observes the merge, within 14 days of the claim,
and re-settles its Record `merged`; a butler patch PR has no Record to
re-settle. `stats` itself never asks the Code Forge, so a merge
since the last reconcile is not yet counted, and a Record whose primary log
is gone is never upgraded. `USD per landed key` is the total
notional USD across all Records, failures included, divided by the landed
keys, so it reads as the headline cost of landing an issue; it is `-` when
nothing landed. `Outcome source` counts Records per `outcome_source`
(`dispatch_settled`, then `none`), so it shows how much of the cohort has a
host-recorded outcome rather than `unknown`.

**Reverts.** A Record settled `merged` with a `merge_commit` is judged for
whether the change stuck. During ingest, when the root is itself the top of a
git checkout (a Target clone), `stats` fills the Record's `reverted` and
`matured_at` once 14 days have passed since the merge commit's committer time
and the clone's base tip (`origin/HEAD`, else `HEAD`) has itself reached that
point. `reverted` is true when a commit on the base branch within that window
carries `git revert`'s `This reverts commit <sha>` trailer or is the exact
inverse of the merge's diff, whitespace included. For a rebase merge the
recorded merge commit is the last rebased commit, so a trailer-less revert of a
whole multi-commit PR is not caught. `stats` never fetches, so keep the clone
current: a stale clone leaves Records unfilled rather than recording a false
"not reverted". The `Reverted` field of the summary line, in every `--by` group
too, is the share of filled Records whose `reverted` is true, out of the filled
ones; an unfilled Record (not yet matured, no `merge_commit`, merge commit not
in the clone or off the base branch, or, when a later commit might be a revert,
its parent cut off by a shallow clone)
is never counted as zero, and the field is `—` when none is filled. A root that
is not a checkout leaves every Record unfilled and is not an error; git failing
to run or an unusable clone prints a `warning:` line on stderr and leaves the
affected Records unfilled (a Record whose own check fails stays unfilled, the
rest are still filled).

**Churn.** The same pass fills `churn_14d`, the share of the lines a merge
added that other commits rewrote or removed within its 14-day window, as a
fraction from 0 to 1. Added lines are the merge's net diff against its first
parent, so lines a multi-commit PR rewrote among its own commits never count.
`stats` blames each file the merge added lines to along the first-parent line
of the base branch as it stood at the window's end (the last first-parent
commit no later than it), and a line survives while blame still credits it to
the merge; a rewrite after the window does not count. A file the PR itself
renamed counts only its changed lines as added, so a pure rename adds nothing.
A later rename inside the window is followed to the file's new path, so a move
rewrites nothing; content split or copied across files, a rename below git's
default 50% similarity, or a move where a new file takes the old path still
counts as rewritten. A file a later commit deleted or replaced with a
directory or submodule inside the window counts as wholly rewritten, and for a
rebase merge only the last rebased commit's lines are judged. `reverted`,
`churn_14d`, and `matured_at` fill together or not at all, and a merge that
added no lines, or only submodule pointers or binary files, whose parent a
shallow clone cut off, or that is not on the base branch's first-parent line
at the window's end (it arrived as a later merge's second parent, or nothing
on that line predates the window's end) matures with no `churn_14d`. The
`Churn` field of the summary line, in every `--by` group too, is the mean
`churn_14d` of the Records that carry one, out of that count, and is `—` when
none does: before 14 days, without a Target clone, or when every matured
merge has no `churn_14d`.

`--json` skips the table and prints one Record per line, ordered by claim
time, then root, then ID, with the fields `record_id`, `root`, `kind`,
`dispatch_key`, `claim_time`, `attribution`, `outcome`, `outcome_source`,
`passes`, and, on Records with a settled outcome (omitted when empty),
`reason`, `note`, `pr_url`, `merge_commit` (merged Records where the forge
reported it), and `box_status`, and, once filled, `reverted`, `churn_14d`
(omitted when the merge matured with none; see Churn), and `matured_at`,
and, on stamped Records only
(omitted when inferred), `revision`, `driver`, `driver_version`,
`role_models`, `knobs`, and `prompt_hashes` (omitted when no Box reported
any). Each pass carries `ordinal`, `role`, `models`, `efforts` (the observed
reasoning-effort levels, sorted; empty when the Driver's per-call usage
events carry none), `usd`,
`input_tokens`, `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`,
`api_calls`, `turns`, `duration_ms`, `api_duration_ms`, (when present)
`verdict`, `log`, the base name of the log file it was read from, and
(when not empty) `agents`, an array of `{agent, api_calls, input_tokens,
output_tokens, cache_read_input_tokens, cache_creation_input_tokens}` objects
(`input_tokens` is uncached), the main loop first, then the costliest
subagent. Review
and delta-review passes also carry `verdict_text`, and fix passes
`dispositions`, when present. Passes run in the order their log files began,
and `ordinal` numbers them 1..n across the whole Record. The
`verdict_text` of a pass is its final result text, verbatim. The
`dispositions` are the content of the fix agent's last successful `Write` to
`/tmp/dispositions.md`, recovered from the transcript and verbatim. A `Write`
the tool rejected (or whose result the log never recorded) is not recovered,
and neither is a file written any other way, such as an `Edit` or a shell
redirect. Dispositions are recovered only from that default path, so a run
using the orchestrator's `--dispositions-path` override records none.

Both fields are untrusted prose written by a Box, which can put anything
there. Treat them as data: never feed them to an agent or a shell unfenced,
and do not rely on them for cohort or outcome decisions.

With an explicit `--by` (`role` included), `--json` prints one line per
(group, Record) instead, each carrying top-level `"group"` and `"group_keys"`
fields and, for a per-Pass dimension, only that group's Passes. Without `--by`
it is unchanged. `"group_keys"` is the group's keys as an array of strings in
`--by` order (such as `["claude", "implement"]`; one element for a single
dimension), with the same `(none)`/`(empty)` placeholders as the text output.
`"group"` is those keys joined by `, ` (such as `"claude, implement"`), a
display label only: a key that itself contains `, ` (a knob value, say) makes
it ambiguous, so parse `"group_keys"`. For any `--by` but `role`
alone, the text output is, per group, a header line followed by that group's
own summary line and role table. Groups come in order of first claim time,
except that a `role` level follows pipeline order, with `(none)` last at each
level.

## Registry route discovery

`spindrift registry discover <repo-dir> <routes-file>` (ADR 0045) writes a
registry routes file without hand-transcription: it scans the Target repo's
own committed registry config for declared hosts, base URLs, and cargo
registry names, then matches each host to a credential across the operator's
own credential stores:

<!-- BEGIN GENERATED REGISTRY DISCOVERY SOURCES -- nix run .#regen-goldens -- DO NOT EDIT -->
- Config files read from the Target repo: `.cargo/config.toml`, `.npmrc`, `.yarnrc.yml`, `pnpm-workspace.yaml` at the repo root; (all of `settings.gradle`, `settings.gradle.kts`, `build.gradle` and `build.gradle.kts`), `nuget.config` or `NuGet.config` or `NuGet.Config` in any directory
- Credential stores, searched **in this order**: `netrc` (`~/.netrc`), `npmrc` (`~/.npmrc`), `cargo-credentials` (`~/.cargo/credentials.toml`), `gradle-properties` (`~/.gradle/gradle.properties`)
<!-- END GENERATED REGISTRY DISCOVERY SOURCES -->

A host that carries more than one registry — say, one Artifactory instance
serving both an internal cargo mirror and a crates.io passthrough — still
collapses to a single route, since matching is host-keyed. `discover` stops
at the first store that has a credential for that host, then probes the
upstream base URL and reads its `WWW-Authenticate` response header to guess
the auth scheme (`bearer` or `basic`). When the registry is unreachable or
answers with neither, a matched Host profile (ADR 0071) fills the scheme
and the route gets a comment naming the profile: Artifactory is recognised
from an `/artifactory/api/` path in the declared registry URL, a
`*.jfrog.io` hostname, or the `X-Artifactory-Id` header the probe received.
A scheme the registry did announce always wins, except a `basic` answer
on a store-matched route: every credential store yields a bare token, never
the `user:secret` that `basic` needs, and the proxy refuses a colon-less
`basic` credential at startup. There a profile's bare-token scheme wins
instead (Artifactory's is `bearer`; its access tokens work as Bearer despite
the Basic challenge), and without one `discover` keeps `basic` under a
comment that the credential must be `user:secret`, for example from an
`env` source. An unprofiled host still defaults to `bearer`.
The profile's advice does not depend on the
probe: for a route on a profiled host, discovery also merges the
profile's sibling paths for the ecosystems declaring that host into the
route's `allow`, each joined onto the declared registry path (a join
that lands on the bare root `/` is dropped), and writes comments beside
the route naming the profile and giving its `basic` username convention
and credential-helper hint. The Artifactory profile's only sibling is
cargo's `../v1/crates`, because Artifactory's cargo `config.json`
points `dl` at `<repo>/v1/crates`, beside the declared `<repo>/index`.
Only the scheme fill is gated on the probe being silent.
A public-default host (crates.io, registry.npmjs.org, proxy.golang.org,
nuget.org (`api.nuget.org`), and for Gradle Maven Central
(`repo.maven.apache.org`, `repo1.maven.org`), the Gradle Plugin Portal
(`plugins.gradle.org`) and Google's Maven (`maven.google.com`, `dl.google.com`)) instead
gets one comment saying it is a known public host that needs no
credential and has nothing to configure.
For cargo and npm the route itself is unchanged. Go has no discovery, so
proxy.golang.org never gets the comment. NuGet never routes its public
feed, so a `nuget.config` naming only nuget.org gets a comment-only entry
with no `[[routes]]` block; when nothing else needs a route, discovery
writes no file, reports the host as public with nothing to configure, and
exits 0. A config whose registries were all skipped as unusable (an
Artifactory v2 NuGet feed beside nuget.org, say) still prints its skipped
section and exits non-zero, even when a public line also prints. To match
the public host's Host profile, discovery sends it an unauthenticated probe
`GET` (for nuget.org, to `api.nuget.org`). It's a setup-time, operator-run
tool, never invoked from inside the Box — a Box-influenced route would let an Agent steer a real
credential at a host of its choosing. Once a route is configured,
how a proxied dispatch actually reaches the Box over it — socket or
every-interface TCP — is a separate, cached decision; see [Registry transport
probe cache](#registry-transport-probe-cache).

For Gradle, discovery reads each `maven { url ... }` block's literal
`http(s)` URL (Groovy `url "..."`, `url = "..."`, `url = uri("...")`;
Kotlin `url = uri("...")`, `setUrl("...")`, and the `maven("...")`,
`maven(url = "...")` and `maven(uri("..."))` shorthands) from every committed
`settings.gradle`, `settings.gradle.kts`, `build.gradle` and
`build.gradle.kts`, at the root and in any subdirectory. A URL it cannot
read literally (a variable, a `gradle.properties` or `providers` property,
string interpolation, concatenation) is never guessed: discovery lists it
under `registry URLs discovery cannot read literally`, and the operator
declares the route's `[routes.ecosystems.gradle] path` by hand. Repositories
inside a `publishing { ... }` block are not read: they are upload targets,
which resolution never fetches and the read-only proxy cannot serve.
`gradle.properties`, version catalogs and init scripts are not read at all.

The routes file it writes is references-only, matching every other
Registry route input (see
[ADR 0045](adr/0045-registry-routes-declared-table-protocol-aware-mirror.md)):
each route's `credential` table names a store path (plus, for
`cargo-credentials`, the registry name, or for `gradle-properties`, the
property key) rather than the credential value itself. A written route
otherwise carries only `match-host` and `auth-scheme`, plus `allow` when a matched Host profile names sibling
paths — the base URLs and cargo registry names discovery scanned out of
the repo's config drive the auth-scheme probe and the credential match,
not the file's contents, so no base URL ever lands in it, and the only
paths are those profile siblings. `upstream-origin` is the other
exception, and only appears when the discovered URL's scheme or port is
something `match-host` alone
can't imply (ADR 0047, issue #3261). A route's per-ecosystem declaration —
a `[routes.ecosystems.<name>]` sub-table carrying gradle's, go's or nuget's
typed `path` key, or cargo's `registries` list (ADR 0048, issue #3405) — is
a surface discovery never writes at all, even where it already scanned the
value: the cargo registry names it read to drive the credential match
above go no further than that match, nuget's feed path and gradle's
repository URL paths reach the path-set straight from the repo's config
instead, and Go names no registry host in-tree for it to scan a path out of
in the first place. An operator declares such a block by hand when a route needs one.
`<repo-dir>` is the Target repo to scan; `<routes-file>` is the path to
write. It refuses to overwrite an existing `<routes-file>`; pass `--force` to
overwrite anyway.

A host discovery can't match to any store still gets a route, pointed at a
placeholder credential named `SPINDRIFT_REGISTRY_CREDENTIAL_<HOST>` (host
uppercased, non-alphanumeric characters replaced with `_`) — the route
does nothing until the operator sets that environment variable or edits
the route by hand; the command's report and the routes file's own header
comment both flag every route left in this state. Two unmatched hosts
that sanitize to the same placeholder name (e.g. `a.b.example.com` and
`a-b.example.com`, both folding their separator to `_`) would otherwise
share one env var — an operator's value for one host silently also
reaching the other — so each round re-buckets the unmatched routes by
their current placeholder name and appends `_<8 hex digits>` of the host's
own hash to every route still contested in that round. A name contested
again in a later round, because its new suffix collided with some other
route's plain or already-suffixed name, picks up a second suffix — three
hosts colliding in a chain can leave one placeholder carrying two. The
check runs against the whole routes table, not just the colliding pair, and
repeats until no two routes share a name; the outcome is a deterministic
function of the discovered host set, stable across repeated discovery
runs and independent of the order the hosts were declared in. The loop is
bounded, and hitting that bound — only reachable if two hosts' hashes
are equal — makes `spindrift registry discover` fail with an error
naming the still-contested placeholder rather than write a routes file
where two hosts share one env var. A repo with no registry declarations
at all — none of the scanned config files, or only config declaring
non-http/unusable registry URLs — writes nothing and exits non-zero,
since that's indistinguishable from a mistyped `<repo-dir>`. A repo
naming only public hosts exits zero, as described above.

A routes file can drift from the repo's own config after either changes —
a new registry the repo starts using, or a route left over from one it
dropped. `spindrift doctor` re-runs the same discovery engine in check
mode and reports any host the repo names that no route covers, as an
advisory `registry-route-drift` row (ADR 0045) — host coverage is the
whole signal: a route covers a host outright, whatever paths the repo
declares under it, so paths are not a drift category at all. The remedy
is adding routes for those hosts by hand, or regenerating the whole file
with `spindrift registry discover --force`, which discards hand edits.

A route can also depart from what spindrift knows about its host's
product. `spindrift doctor`'s advisory `registry-route-profile` row (ADR
0071) matches each route against the Host profile table by host pattern
or declared-URL path, without probing the network, and warns when the
route's `auth-scheme` differs from the profile's or when it doesn't admit
one of the profile's sibling paths (resolved relative to the registry path
the repo declares) for an ecosystem it serves. A profile with no auth
scheme, such as a public registry's, has no scheme to depart from. The
warning never fails doctor: edit the route's `auth-scheme` or `allow` only
if the departure isn't deliberate.

### Routes file `binding`

A routes file may set a top-level `binding` key to choose how the Box's
package managers reach the registry proxy ([ADR
0079](adr/0079-intercept-binding-is-a-second-binding-behind-a-per-box-ca-the-launcher-holds.md)).
`config` (the default when the key is absent) is Config Binding, which
rewrites their config; `intercept` is Intercept Binding, which leaves it
alone and terminates the proxied TLS under a per-Box CA. The key sits
before the first `[[routes]]` entry, since TOML would otherwise scope it
into the last route, which rejects it as an unknown key, and it applies to
every route: there is no per-route form. The launcher carries the choice to
the Box in the registry manifest's `binding` field. An unknown value is
rejected, naming the valid ones.

### Intercept Binding

Under Intercept Binding the toolchain keeps each route host's real name and
config, and the launcher terminates the TLS for the route hosts under a CA the
Box trusts. Select it with [`binding = "intercept"`](#routes-file-binding).

A [Declared-path route](#declared-path-routes-path-set) (`path-set =
"declared"`, for an ecosystem with no Ecosystem Strategy) has a path-set of
exactly its own `allow` prefixes: a request to its host outside them gets the
403 described below unless added to `allow`.

A gradle route needs no `[routes.ecosystems.gradle] path`, `upstream-origin` or
`allow` when the repo's build scripts name its host literally. The Strategy
reads the literal `maven { url ... }` URLs from every committed
`settings.gradle`, `settings.gradle.kts`, `build.gradle` and `build.gradle.kts`
(see [Registry route discovery](#registry-route-discovery) for the spellings),
and each becomes a derived subtree on its host's path-set, tagged `gradle`;
the route's upstream origin comes from it too. A route for
`match-host = "artifactory.example.com"` with a `credential` therefore
enforces `/artifactory/api/gradle/gradle-remote` when `settings.gradle.kts`
declares `maven { url =
uri("https://artifactory.example.com/artifactory/api/gradle/gradle-remote") }`
in its `repositories`. The build fetches exactly the URLs the parser reads. A
declared `[routes.ecosystems.gradle] path` stays as the fallback for a URL the
parser cannot read, and adds its own subtree beside the derived ones.
`spindrift doctor`'s `registry-route-drift` row names a gradle host no route
covers. Config Binding is unchanged: its init script redirects every
repository onto the one declared `path` and, with none declared, renders
inert even when derivation found URLs. Neither binding rewrites the build
scripts in-tree.
Upgrading: an existing Intercept route with `path-set = "declared"` on a host
a committed build script now names keeps its pinned `allow`; its advisory
`registry-route-declared` doctor row now also lists the gradle subtrees the
pin leaves out, so drop `path-set` to let derivation track the build scripts
instead.

Intercept Binding is served over both transports, the unix socket and the
secret-gated TCP fallback. It serves only 443, so the launch and `spindrift
doctor` both name any route whose match-host or upstream is on another port
(a plain `http` upstream counts as port 80). `spindrift doctor` reports
the selected variant on its `registry-proxy-routes` row as `configured,
binding: config` or `configured, binding: intercept`. The port check runs
on each route's upstream derived from the Target-repo checkout's base branch
(under a host-mediated forge, the snapshot the seed pushes), else its declared
`upstream-origin` when derivation fails. A route with neither gets only its
match-host port checked.

Once selected, each Runner renders an Intercept Box the same way. Each route
host resolves to `127.0.0.1` inside the Box (OCI `--add-host`; bwrap a
synthesised `/etc/hosts`); no other name is redirected and no proxy variable
is set. A redirect or an embedded URL (a tarball URL in package metadata, say)
that points at a host that is not a route therefore goes direct and
unauthenticated, as it does under Config Binding: the proxy relays a `3xx`
rather than following it ([redirects](#registry-response-rewrites)). The Box
reads a per-Box trust bundle, the image's public roots followed by the Box CA
certificate, read-only at `/trust-bundle.crt`; OCI
first proves the runtime accepts that mount with a throwaway container, so a
rejected mount fails the launch. The Box's own unprivileged-port floor is
lowered to 443 (`net.ipv4.ip_unprivileged_port_start`: OCI `--sysctl`, bwrap's
pasta wrapper writes it) so its Forwarder can listen there, with no
capability added and the host's floor untouched. bwrap with `networkMode`
`host` or `none` refuses Intercept Binding: only the pasta wrapper of the
isolated modes lowers the floor.

Over the unix socket the launcher creates a Box CA when it starts that Box's
Registry proxy and serves the proxy's TLS entry point on the same socket
instead of the HTTP one, choosing the route by SNI. The CA is valid for 24
hours at most, since no per-Box maximum run time exists yet to bound it. Every
Box gets its own, a fix pass included, and the launcher discards it at Box
exit, when the Box's Registry proxy closes; its private key never leaves
launcher memory. The Box's Forwarder (`socat`) listens on `127.0.0.1:443` and
relays bytes to the proxy socket without reading them. Its readiness is probed
before any toolchain runs, and a Forwarder that never becomes ready fails the
Dispatch with `box: registry-proxy: the Intercept Binding Forwarder is not
ready: <reason>`. Where the runtime cannot carry the unix socket into the Box
(a container desktop's VM on macOS, a remote daemon), the launcher serves the
same TLS entry point on its TCP fallback port instead, and the Forwarder is
`driver-exec forward-registry-tcp -intercept`. Before relaying, it writes the
per-run secret (`REGISTRY_PROXY_TCP_SECRET`, from its environment, never argv)
as a raw preamble of exactly the secret's length. The launcher reads that many
bytes under a short deadline and compares them in constant time. A connection
whose preamble is missing, wrong, short or late is closed before the TLS
handshake, so no certificate is issued for it. As under Config Binding, a TCP
fallback under a `NETWORK_MODE` that denies host loopback (`no-host-loopback`,
`none`) fails the Dispatch. No Config Binding is applied, home-level or
in-tree, and no lockfile filter runs; a tree holding Config Binding left by
an earlier run is reverted first. The inert credential placeholders are still
exported.

Every Intercept Box also exports the runtime trust table's rows whichever
ecosystems the Box serves. The table is keyed by runtime, never by ecosystem,
and each row points its runtime at `/trust-bundle.crt` (or at the path in
`TRUST_BUNDLE_PATH`, which seams use to override it):

- `SSL_CERT_FILE` for OpenSSL-based tools, Go and .NET.
- `GIT_SSL_CAINFO` for git.
- `NODE_EXTRA_CA_CERTS` for Node.
- `CARGO_HTTP_CAINFO` for cargo.
- `JAVA_TOOL_OPTIONS` for the JVM. The JVM reads a truststore, not a PEM
  bundle, so the Box generates a JKS truststore at the Intercept bind
  step, into a per-Box temporary directory, and exports
  `-Djavax.net.ssl.trustStore=<path> -Djavax.net.ssl.trustStoreType=JKS`.
  Naming a truststore replaces the JDK's defaults, so the truststore holds the
  whole per-Box bundle, the public roots and the Box CA root together. The
  export is appended after any `JAVA_TOOL_OPTIONS` already set in the Box env,
  so operator flags survive, and every JVM prints a `Picked up
  JAVA_TOOL_OPTIONS` line on stderr.

Each Ecosystem Strategy names its runtime: npm, yarn and pnpm run on Node,
gradle on the JVM, nuget on .NET, go on Go and cargo on cargo. Launch refuses
Intercept Binding when a route's derived ecosystem names a runtime with no row
in the table:

```
route "<host>": ecosystem <name> runs on runtime "<R>", which has no Runtime trust table row: Intercept Binding cannot make it trust the Box CA
```

A [Declared-path route](#declared-path-routes-path-set) has no Ecosystem Strategy
and so no runtime to check, and is exempt. `doctor` fails its
`registry-proxy-routes` row on the same refusal.

The toolchain uses a route host's real name, so every request from inside the
Box to that host reaches the proxy, not just package fetches. One that falls
outside the route's path-set gets a 403 whose body reads `not in the route's
path-set (...)`. A Consumer that relies on unauthenticated access to other
paths on a route host must add them to the route's `allow`; a request that
matches `allow` forwards with the route's credential.

The [response rewrites](#registry-response-rewrites) run in observe mode under
Intercept Binding: a response a row matches reaches the client byte-for-byte
unchanged, since the real host name already resolves to the proxy. Each
same-host URL the row would have repointed still adds its subtree to the
route's learned set, as under Config Binding, so an Artifactory cargo route
downloads crates from `<repo>/v1/crates` with no `allow` entry. An off-host URL
is never learned, and the set widens only after the response is observed: a
download before `config.json` is still refused. So a row can read the body, a
request shaped like a rewrite row is sent upstream with `Accept-Encoding:
identity`, under Intercept as under Config Binding, so npm packuments and NuGet
documents arrive uncompressed.

### Declared-path routes (`path-set`)

A route may carry an optional `path-set` key: `"derived"` (the default, the
same as leaving it out) or `"declared"`. `path-set = "declared"` marks a
Declared-path route, for an ecosystem that has no Ecosystem Strategy to read
its config ([ADR
0079](adr/0079-intercept-binding-is-a-second-binding-behind-a-per-box-ca-the-launcher-holds.md)).
Its path-set is exactly its own `allow` prefixes; the Target repo's committed
config never widens it. Launch still derives for every route, a Declared-path
one included, so a Declared-path route needs a derivable Target-repo checkout
like any other route. A request inside a prefix forwards with the route's
credential and one outside every prefix gets a 403 whose body reads
`not in the route's path-set (...)`, the same enforcement as any other route.

```toml
binding = "intercept"

[[routes]]
match-host = "pkg.example.com"
allow = ["/simple", "/packages"]
credential = { env = "EXAMPLE_PKG_TOKEN" }
path-set = "declared"
```

A Declared-path route may also pin a host the Target repo's committed config
names a registry on, a host a Strategy would otherwise derive. Its `allow`
prefixes then replace the derived set rather than adding to it: nothing the
repo's config names is added, and nothing learned from upstream responses
widens it (the same-host `dl` learning of [ADR
0047](adr/0047-registry-routes-host-rooted-enforced-by-construction.md)
rewrites only a derived subtree, and a pinned route has none). A derived
path-set widens whenever someone merges a new registry into the repo's config;
a pinned one changes only when the operator edits the routes file. `allow` keeps
one meaning, "these paths", and `path-set` chooses whether they add to the
derived set (the default) or replace it. A request for a path the pinned set
omits fails closed with the 403 above.

```toml
binding = "intercept"

[[routes]]
match-host = "artifactory.example.com"
credential = { env = "ARTIFACTORY_TOKEN" }
path-set = "declared"
allow = [
  "/artifactory/api/cargo/cargo-local/index",
  "/artifactory/api/cargo/cargo-local/v1/crates",
]
```

The route's upstream is its `upstream-origin` when set, else
`https://<match-host>`. The file is rejected at parse time when a declared
route:

- is in a file whose top-level `binding` is not `"intercept"`; a Declared-path
  route needs [Intercept Binding](#intercept-binding);
- has an empty or absent `allow`, since an empty path-set would deny everything;
- carries a `[routes.ecosystems.<name>]` block, which is a Strategy's surface.

Each prefix is validated like any `allow` pattern, so the bare root `/` is
refused.

A hand-declared path-set is likely broader than a derived one, and
[Route discovery](#registry-route-discovery) and `spindrift doctor`'s drift
checks cannot help with an ecosystem they cannot read. Doctor therefore prints
an advisory `registry-route-declared[<match-host>]` row for each Declared-path
route, warning that its prefixes are not checked for drift. For a route
pinning a Strategy-derived host the row also names the Strategies and lists
the derived subtrees the pin leaves out, so an operator can add one to `allow`
or drop `path-set` and let derivation track the repo's config. It is also exempt
from any per-Strategy runtime check at launch: its `allow` replaces the derived
set, so it carries no derived ecosystems and no Strategy's subtrees, hence no
Strategy runtime, are enforced on it.

## Registry placeholders for unset `.npmrc` variables

Yarn classic substitutes `${NAME}` in the top-level string values of the
repo's `.npmrc` (not in `[section]` values, `key[]=` arrays, or text after an
unescaped inline `#` or `;`; it has no `${NAME?}` form) and aborts when
`NAME` is unset, before it contacts the Registry proxy. When the proxy gate is
armed and a git-tracked yarn v1 lockfile exists (a `yarn.lock` headed
`# yarn lockfile v1`, workspace-nested ones included; never berry's), `box`
exports the fixed `ecosystem.InertPlaceholder` value for every name the
tracked root `.npmrc` references that the Box env leaves unset. A name that is
set, even to the empty string, is never overridden. The exports reach every Agent
command, and the bind summary names them:

```
==> exporting inert placeholders for unset .npmrc variables NPM_TOKEN (yarn lockfile yarn.lock); the registry proxy supplies the real credential
```

The value is not a secret: the proxy deletes the client's `Authorization`
header before every upstream request and supplies the route's credential
(ADR 0044, ADR 0048). This only lets yarn classic start; the [lockfile
filter](#registry-lockfile-filter-for-yarn-classic) routes its installs through
the proxy.

cargo gets the same treatment with no lockfile condition. cargo will not fetch
from a sparse registry whose `config.json` sets `auth-required` until it finds
a token, so for every `[registries.<name>]` table in a git-tracked root
`.cargo/config.toml`, `box` exports the inert placeholder as
`CARGO_REGISTRIES_<NAME>_TOKEN` when the Box env leaves it unset. Under
Intercept Binding the repo's registries stay as committed, so these are the
names cargo reads. Under Config Binding they are exported too but go unused,
because cargo reads the token of the proxy source it is re-pointed at.

## Registry lockfile filter for yarn classic

yarn v1 fetches the absolute `resolved` URLs in `yarn.lock` verbatim, so the
proxy's env and `.npmrc` bindings never redirect it. In the bind phase, after
branch recovery and before prefetch, `box` arms a git clean/smudge filter,
`spindrift-lockfile`, on every tracked identity lockfile (a `yarn.lock` headed
`# yarn lockfile v1`, workspace-nested ones included; never berry's), but only
when the proxy gate is armed. The working tree then names the local Forwarder
while git records the real upstream URLs, so a commit or PR never carries
`127.0.0.1` URLs.

The filter lives only in the clone's private git config
(`filter.spindrift-lockfile.*`, `required = true`) and its
`.git/info/attributes`, never in tracked files. Both verbs are
`driver-exec lockfile-filter clean|smudge`, reading
`<git dir>/spindrift-lockfile-filter.json`, which holds one exact pair per
route: `<upstream scheme>://<upstream host>/` and
`http://127.0.0.1:<port>/<prefix>/`. Matching is byte-exact with no case
folding. A host shared by several routes gets no pair, and an unrouted host is
left untouched. Arming rewrites each working-tree lockfile in place and
refreshes the index without a checkout, so `git status` stays clean. The bind
summary names each lockfile:

```
==> yarn lockfile yarn.lock armed with the registry proxy lockfile filter — the working tree names the local Forwarder (http://127.0.0.1:<port>/), git records the real upstream URLs
```

Two cases skip the filter and leave lockfile URLs as committed, each with a
warning. If `driver-exec` is not on `PATH`, the whole filter is skipped:

```
==> WARNING: driver-exec not found — the registry proxy lockfile filter is skipped, lockfile URLs stay as committed
```

A lockfile path that git attributes cannot name safely (whitespace, glob
metacharacters, quotes, a backslash, or a leading `!` or `#`) is skipped alone.

On every exit path `box` reverts: it cleans each armed lockfile in place,
removes the attribute lines, the filter config and the map file, and refreshes
the index. Uncommitted edits survive, with real URLs. The revert runs once
right before the settle lockfile scan (#3199), which reads each lockfile's
working tree and its `HEAD` blob, so a committed stale pin still shows after
the revert. The scan stays the tripwire for anything the filter did not cover.

The `ecosystemtest` corpus replays the filter in its "lockfile filter" stage
against `lockfile-filter.golden.txt`.

## Registry response rewrites

A registry embeds absolute URLs in its own responses: a cargo index's `dl`
template, an npm packument's tarball URLs, a NuGet service index's resource
`@id`s. A client follows them straight to the upstream, bypassing the
credentialed route. The proxy therefore repoints them at itself (ADR 0045)
through the response-rewrite rows each Ecosystem Strategy declares. A URL no
row covers reaches the upstream with no credential and fails visibly, so a
new response shape needs a row of its own. The rows today:

<!-- BEGIN GENERATED REGISTRY RESPONSE REWRITES -- nix run .#regen-goldens -- DO NOT EDIT -->
- `cargo`: `cargo config.json`
- `npm`: `npm packument`
- `nuget`: `nuget service index`, `nuget registration`
<!-- END GENERATED REGISTRY RESPONSE REWRITES -->

NuGet's service index is buffered and its `RepositorySignatures` resources are
dropped, since NuGet refuses them over the Forwarder's http endpoint. Its
registration documents are streamed rather than buffered. The trigger for
widening NuGet's rewrite to another document is recorded beside its rows in
the `nuget` package.

The proxy relays a `3xx` to the client rather than following it, so no
credential crosses a redirect (ADR 0044). A registry that answers tarball
downloads with a `302` to signed storage therefore has the client fetch that
storage URL directly: the storage host must be reachable from the Box. It
needs no route and gets no credential.

## Registry transport probe cache

Deciding how a dispatch reaches a Box's registry proxy or Signal socket —
over a unix socket, or falling back to TCP on every interface — takes a live
probe against
the configured container runtime (ADR 0045, issue #3111): a throwaway container
mounts the socket and reports whether it can see it, and on a
socket-incapable host (the macOS case, where the runtime runs inside a VM)
a second live sub-probe confirms the TCP fallback's own `--add-host`
host-gateway route actually works before it's trusted, at up to **three**
throwaway containers per probing dispatch — **four** when the socket probe
comes back with no verdict and the control probe below runs. The verdict
changes only when the operator's runtime configuration changes, not on
every dispatch, so `RegistryProxyTransport` now measures it once and
remembers it (issue #3113) rather than re-probing on every run.

A socket probe that comes back with no verdict — not a clean capable
(exit 90) or incapable (exit 91) exit, but a runtime exit like 125, a
plain exit 0, a timeout, or the runtime binary never starting — doesn't
fail the dispatch outright. It triggers one further *control* probe: the
identical throwaway container and `probe-registry-socket` verb, run again
with nothing mounted at the socket's container path. With nothing to see,
the verb can only report incapable, so a clean control exit of 91 means
the image and runtime are healthy and it was the socket mount itself the
runtime rejected — read exactly like a direct incapable verdict, falling
through to the same TCP reachability sub-probe and `NETWORK_MODE`
host-loopback deny check any other socket-incapable host takes. If the
control probe also comes back with no verdict, that's a genuine
infrastructure failure — a missing image, a launcher/image version
mismatch, or a runtime daemon that's simply not up — and the dispatch
hard-errors, naming both exit codes. The control probe costs one extra
container, but only on this no-verdict path, and the TCP-vs-socket
decision it lands on is cached like any other verdict — a probe error
itself is still never cached (see below). A socket probe that *times out*
counts as no verdict too, so a wedged daemon pays the probe timeout twice
before the dispatch aborts.

The concrete case this exists for: on macOS, Rancher Desktop shares the
per-user `$TMPDIR` (`/var/folders/...`) into its VM over virtiofs. A
probe socket minted there can't be used as a bind mount source; the
daemon falls back to creating the mount source itself, and that `mkdir`
fails with `operation not supported` — `docker run` exits 125 before
the probe container ever starts (see [ADR 0044's amendment for issue
#3467](adr/0044-private-registry-credentials-live-in-a-launcher-side-proxy.md#amendment-issue-3467-the-socket-measurement-was-taken-on-an-unshared-path)
for what was and wasn't measured). Without the control probe that
reads as an unrecoverable failure and aborts the dispatch; with it,
the dispatch falls through cleanly to the TCP transport instead.

The remembered decision lives in one file,
`<working-dir>/.spindrift/registry-probe-cache.json`, written whenever an
OCI-runtime (docker/podman) dispatch needs the transport probe — registry
proxy routes are configured (`REGISTRY_PROXY_ROUTES_FILE`), or
`--box-signal-carrier socket` (the default). `spindrift doctor`'s
`registry-proxy-transport` and `signal-socket-transport` rows mirror the
same gates; a dispatch with neither leaves no trace. It
remembers the whole transport decision, not just the socket-vs-TCP
verdict: the transport kind, the TCP host, and whether the TCP arm needs
`--add-host` all travel together, since a cache that replayed only the
socket verdict would leave the `--add-host` mode to guess.

A stored verdict is keyed on the container runtime (`RUNTIME` /
`perSystem.spindrift.infra.runtime`), the image reference, and
`NETWORK_MODE`, and a live value that disagrees with any of the three is a
miss, not a stale hit. The image reference is keyed as the conservative
choice: the verdict is measured by the image's own `driver-exec` running as
the image's own user, so a different image is a different measuring
instrument, and re-probing once when the image changes is a one-time cost
per image. (An image too old to carry the verb is the version-mismatch
hard error above, never a cached verdict.) The key covers only the
reference, though, not the image's
actual content: the nix pipeline's `imageName:imageHash` tag changes on
every rebuild and so self-invalidates, but a tag that stays put across
rebuilds does not, so a rebuild under such a tag is a case the `rm
.spindrift/registry-probe-cache.json` escape hatch below covers.
`NETWORK_MODE` is keyed too: the socket-incapable path hard-errors rather
than falling back to TCP under a network mode that denies the host-loopback
route the TCP arm needs, so a verdict cached under one mode must never
replay under another.

That key can't see everything, though. Changing a VM-backed runtime's mount
type — Docker Desktop, Rancher Desktop, or Lima file sharing — changes
whether the socket can cross into the Box without touching the runtime
binary, the image, or `NETWORK_MODE`, so the cache has no way to notice on
its own. For that case, and any other change the key can't see, the
operator's escape hatch is one command: `rm
.spindrift/registry-probe-cache.json`. The next dispatch that needs the
probe finds no file, probes live, and writes a fresh verdict — there is no
flag or env var for this, deleting the file is the whole mechanism.

The cache degrades safely on its own. A missing, truncated, corrupt, or
otherwise unreadable cache file is treated as a miss, not an error — the
dispatch falls back to probing live and, on success, overwrites the file,
the same corruption-tolerant idiom the freshness-guard state file uses. A
`tcp` entry under a `NETWORK_MODE` that denies the host-loopback route
(`no-host-loopback`, `none`) is a miss too, since the live probe hard-errors
on that combination and the cache must not replay a verdict it could never
have written. A probe that itself fails is never cached, either: a
transient infrastructure hiccup is not a verdict, and remembering one would
make it permanent.

## Dispatch exit codes

`spindrift dispatch`'s own exit codes are what both continuous dispatch
(below) and the daemon (see [Daemon](#daemon)) interpret to decide what
happens next (the table lives in `cmd/launcher/internal/exitcode`):

| exit | meaning |
|------|---------|
| 0    | dispatched work |
| 2    | queue empty (no open issues with the dispatch label) |
| 3    | open issues exist but none are dispatchable |
| 4    | `CONTINUOUS_DISPATCH` mode: the freshness probe found the loaded host launcher is stale relative to the flake's launcher-currency attr (or that the loaded image would also be rebuilt against the current base-branch tip: always under the OCI runtime, and under bwrap only when its hot-swap is unconfigured or fails); in-flight Boxes finished, no new ones launched |
| 5    | the loaded image is stale in a way no rebuild converges (host-tainted: a host-system derivation reached the image graph, so the same base tip stays stale after a rebuild against it) |
| 6    | bootstrap rejected the config (`exitcode.ConfigInvalid`) — e.g. a missing required setting, or flags that cannot combine |
| 7    | an operator asked the run to stop — the one-shot dispatch wave, selective dispatch, research, and the `recover` gate all share this same two-stage latch, not just `CONTINUOUS_DISPATCH` mode. On one signal the launcher stopped claiming new issues, let in-flight Boxes finish and settle, ran its normal teardown, and exited; on a second signal it instead reaped every in-flight Box and released their issues back to the dispatchable pool before exiting. Both are the same code deliberately — each means "you asked me to stop" |

Exit 4's own rebuild cost differs by which dimension is stale. When the image
dimension is stale, the launcher has already kicked a background `nix build`
of the stale tip (`freshness.RealizeTip`) during the drain itself, so
whatever builds that tip next — the daemon's following iteration, or an
operator re-running the dispatch — is usually a cache hit off that build. A
launcher-only-stale verdict has no tip to realize, since the launcher cannot
rebuild itself in place, so that build is always cold.

Under the bwrap runtime, a verdict where only the agent-closure image
dimension is stale hot-swaps instead of draining when it can: the
launcher realizes the stale tip, swaps the realized closure in place,
and keeps refilling (ADR 0043, issue #2682). The agent-closure dimension
covers the agent files, the agent env, the in-box nix config, and the
configured `prefetch` snippet, so a merge that changes only `prefetch`
is a real staleness signal under bwrap rather than a no-op, and the
hot-swap hands every Box launched afterward the new snippet instead of
the one baked at launcher startup (issue #2954). When the swap is
unconfigured or fails, an image-only-stale verdict drains to exit 4 just
as on OCI: `FLAKE_LAUNCHER_ATTR` is unset, the realize fails, the
realized tip tag is not a `/nix/store/` path, or a nixInBox Consumer's
nix-var snapshot generation fails. The last three each first print a
`==> store-closure hot-swap: ... draining instead` line to stderr, which marks a
failed swap of a fresh launcher. The unconfigured case prints no such
line, and with `FLAKE_LAUNCHER_ATTR` unset the probe never checks the
launcher dimension at all, so that exit 4 reports only a stale image.
Either way, exit 4 under bwrap does not by itself mean the launcher is
stale. A host-tainted divergence prints no such line either: it halts
with exit 5 instead, as on OCI. A stale launcher dimension (alone, or
alongside the image) always drains to exit 4 — a process cannot swap
itself, so that case drains and exits exactly as before. The OCI
runtime is unaffected: it never swaps, so any stale
dimension there still reaches this exit the way the table above describes.

This exit-4 "stale drain" is a distinct concept from the `MAX_JOBS` refill
drain: the stale drain is `CONTINUOUS_DISPATCH` pausing new dispatch while
the image or launcher is rebuilt, not the wave engine finishing its
`MAX_JOBS`-bounded batch. The headless launcher also appends a summary line
to `.spindrift/logs/stale-drain.log` — drain duration, free-slot-seconds
accumulated while refilling was stopped, and how many otherwise-ready issues
the drain itself held back from launching (not the full unclaimed backlog —
see `heldBack`'s own doc comment in `stale_drain_report.go` for exactly
which categories count) — so a driving loop can total those numbers across
iterations to judge whether the drain is a rounding error or the dominant
stall (#2678). Each line is space-delimited `key=value` pairs prefixed
`STALE_DRAIN `:
`durationSeconds`, `freeSlotSeconds`, and `heldBack` are the three fields
worth grepping and summing. `heldBack` can be the literal string `unknown`
instead of a number — a transient tracker error at the moment the drain
started, not a confirmed zero — so a naive summing script must skip or
special-case that value rather than parse it as an integer.

A signalled stop (exit 7) is a drain too, but not a stale drain — unless a
stale drain was already under way when the signal arrived, in which case it
still finishes and reports its `STALE_DRAIN` line before the run exits 7;
absent that, no `STALE_DRAIN` line is written. This two-stage behavior belongs
to the launcher process, not to `CONTINUOUS_DISPATCH` alone: the one-shot
dispatch wave, selective dispatch, research, and the `recover` gate all share
it. The first signal stops the launcher claiming anything new and waits on the
Boxes already in flight — including each one's settle, the merge gate's CI
watch, which a graceful drain deliberately does not interrupt: interrupting it
would throw away a landing that is one poll from done. So the real bound on
stopping is not the slowest in-flight Box's runtime alone but that runtime
*plus* its whole settle, and a settle is not a single CI wait. Every CI wait
inside a settle takes a *fresh* `MERGE_POLL_TIMEOUT` deadline (default `3600`
seconds — see [Advanced tuning](#advanced-tuning)), and one settle can
enter several: one wait per self-heal attempt, so `MAX_FIX_ATTEMPTS`
(default `3`) red gates cost four waits in all, plus one more after every
force-push, since a rebase resets the PR's required checks and the
launcher re-waits for green on the new head — once per
`MAX_REBASE_ATTEMPTS` (default `3`) conflict pass, and once more when
`PREFLIGHT_STALE_BASE` is on. A re-wait that ends red takes a fix pass from
the same `MAX_FIX_ATTEMPTS` budget, and a head the fix turns green starts a
fresh merge attempt with fresh rebase budgets, so there are at most
`MAX_FIX_ATTEMPTS + 1` merge attempts. The ceiling is therefore
`(MAX_FIX_ATTEMPTS + 1) × (1 + MAX_REBASE_ATTEMPTS)` poll windows: sixteen
at the defaults, about sixteen hours of polling alone, or twenty windows
with the stale-base preflight enabled. Each red gate and each conflict a
rebase cannot resolve also dispatches its own Box — up to three fix Boxes
in all, and up to three conflict-resolve Boxes per merge attempt (twelve at
the defaults), or four per attempt with the stale-base preflight enabled,
which keeps its own retry budget — and those runtimes land on top of the
polling. **Halting** under [Daemon](#daemon) repeats these numbers to size
`TimeoutStopSec`; change the two together. The floor is the other end of
the same range: a settle that confirms green on its first poll and merges
adds only seconds to the Box's runtime. The one-shot wave has no refill
loop to stop — its batch is fixed up front — so there the first signal
simply means launch nothing
further from that batch while whatever is already running finishes and
settles. The launcher prints a line when a drain begins, so an operator can
tell a drain from a hang. Teardown runs on every signalled path, and behavior
is identical under the OCI and bwrap runtimes — nothing in the signal path
branches on runtime.

A **second** signal abandons that wait: the launcher reaps every in-flight Box
and releases each of their issues off the in-progress label back to
dispatchable so they return to the pool without a human re-label, then exits 7
just as the drain does. Research releases its own label family rather than the
work family's — its abort moves an issue off `agent-research-in-progress`
back to `agent-research`, since its `forge.IssueTracker` is built from the
research label family (ADR 0022). The `recover` gate honours both stages too:
a first signal that arrives before it has adopted anything exits 7 without
parking the issue `agent-failed`, and a second signal during its CI watch
reaps and releases exactly as the wave case does. The kind of signal does not
matter — only first versus second. `SIGTERM` and `SIGINT` are both caught
and are interchangeable, so `TERM`+`TERM`, `TERM`+`INT`, `INT`+`INT`, and
`INT`+`TERM` all escalate on the second; a lone `SIGINT` drains exactly as a
lone `SIGTERM` does rather than aborting, which would make Ctrl-C more
destructive than `systemctl stop`. This is the Ctrl-C-once-is-polite,
Ctrl-C-twice-means-it convention `docker` and `kubectl` already follow.
Escalation is edge-triggered and happens exactly once, so the third and later
signals are no-ops and mashing Ctrl-C cannot race the teardown it triggered.
The abort prints its own line naming how many Boxes it is terminating, so an
abort is distinguishable from a drain and from a hang. An aborted issue is
released, never marked complete or failed, so `spindrift reconcile` never
mistakes abandoned work for finished work, and a settle goroutine that
outlives the abort abandons at its next checkpoint rather than driving the
issue to a terminal state behind it. `SIGKILL` remains uncatchable and abrupt
— the last resort no code path can intercept.

## Continuous dispatch

Setting `CONTINUOUS_DISPATCH=1` turns dispatch into a long-lived slot-refill
loop: instead of draining one bounded batch and returning, the launcher
keeps running — as each Box finishes, it re-discovers the queue and refills
the freed slot immediately, re-applying blocker readiness and the Touches
overlap gate — gated by the image-freshness probe before every launch.
Leave `CONTINUOUS_DISPATCH=` (empty, the default) for the older
one-wave-and-exit shape.

The freshness boundary is no longer every iteration: a refill launches
straight onto the already-loaded image so long as it's still fresh, and a
driving loop only needs to pull and rebuild when the launcher reports the
image has actually gone stale (build is a no-op unless the merged diff
changed the image hash) — see exit 4 in [Dispatch exit
codes](#dispatch-exit-codes) above.

**Deprecated.** Continuous dispatch is superseded by the daemon
(`apps.daemon`, `nix run .#daemon` — see [Daemon](#daemon)), which holds the
pool a different way: one single-Box launcher invocation per slot, each
pinned to its own fetched revision, rather than one long-lived launcher
process doing all the pool-holding itself. Freshness therefore stops being
something one process must orchestrate across its whole pool lifetime —
the very job the image-freshness probe, the hot-swap, and the stale-drain
exit documented in [Dispatch exit codes](#dispatch-exit-codes) above exist
to do. It is **not removed**: the knob still works, it stays available for
operators who want no daemon at all. See issue #3547.

See `lib/env-schema.nix`'s `continuousDispatch` entry for the full
behavior. On the command line `--continuous-dispatch` is a boolean
flag: bare `--continuous-dispatch` — or its `--continuous` alias — turns
the loop on, and `--continuous-dispatch=0` turns it off; both `spindrift
dispatch` and `spindrift research` accept either form.

## Podman machine RAM

`spindrift doctor`'s `podman-machine-memory` check (Required tier, reported
for every non-bwrap runner kind) fails when the active podman machine's RAM
is smaller than `MEMORY_LIMIT` × `MAX_PARALLEL` (plus a fixed 512MiB VM
overhead): that mismatch lets the VM's own OOM-killer kill an in-box build
— or, once enough boxes run concurrently, the whole VM — before any single
container's `--memory` cap ever bites. The check reads `podman machine
inspect`, compares its `Resources.Memory` (MiB) against the required total,
and on shortfall prints the machine RAM, the required RAM, and a fix
(`podman machine set --memory <N>`, lower `MAX_PARALLEL`, or lower
`MEMORY_LIMIT`). It's a no-op with adequate machine RAM, and reports `not
applicable` rather than a failure for a non-podman runtime, an empty
`MEMORY_LIMIT` (the schema's deliberate opt-out), or no active podman
machine — native Linux, or bwrap, which is daemonless and has no VM for the
check to inspect. With the defaults (`MEMORY_LIMIT=5g`, `MAX_PARALLEL=3`)
the computed minimum is 15872MiB, and that's the exact `--memory` value the
fix-hint prints — copy it verbatim rather than a rounded 16384 (16GiB): a
custom `MEMORY_LIMIT`/`MAX_PARALLEL` computes a different minimum than the
shipped defaults, so only the fix-hint's own number is guaranteed correct
for your config (issue #3537, issue #3544).

## Dogfood Consumer config

**Subagent roster.** The dogfood Consumer config's subagent models and
efforts, and its orchestrator review effort, are all set via `roster` in
`nix/dogfood-defaults.nix` — see [Subagent roster](#subagent-roster) for the
mechanism and dogfood's specific values.

**pi Driver.** The dogfood config also declares `agents.drivers.pi`, on one
self-hosted Provider (issue #6049): every role runs `wadsworth/glm-5.3-flash`,
a llama.cpp server. The coordinator, worker and reviewer pin effort `high`,
and the scout and filer `low` (GLM reads only those two, see [Server
quirks](#server-quirks)). The scout and filer first ran on a FastFlowLM
server's `qwen3.5:4b`, but its 32k context overflowed on a scout's first call.
No tier is `github-copilot`, so the dispatch needs no `PI_AUTH_CONTENT`. It
does need `PI_MODELS_CONTENT` declaring the `wadsworth` Provider, with an
IP-literal `baseUrl` since a Box cannot resolve LAN hostnames, and should set
`PI_SETTINGS_CONTENT` to
raise pi's idle timeout (see [pi Driver: self-hosted
Providers](#pi-driver-self-hosted-providers)). Without `PI_MODELS_CONTENT`, pi
fails at startup with a model-not-found error. The roster is baked into the
image, so pointing it elsewhere means editing `nix/dogfood-defaults.nix`.
`claude` stays the default Driver and the one CI uses; run pi with
`nix run .#pi-daemon`. The overview is [The pi Driver](#the-pi-driver).

**Bash timeout.** The dogfood config sets both
`agents.drivers.claude.bashTimeoutMs` and
`agents.drivers.opencode.bashTimeoutMs` to `1800000` (30 minutes) from
`nix/dogfood-defaults.nix`'s `driverBashTimeoutMs`, because a cold
`nix run .#gate` outruns Claude Code's stock 10-minute Bash cap (issue
#4409) and opencode's 2-minute default, shorter still (issue #5351). The pi
entry leaves it unset, since pi's row declares no timeout variable. Other
Consumers leave it unset and keep each Driver's own limit — see the
`DRIVER_BASH_TIMEOUT_MS` row in the env-var table.

`nix/dogfood-defaults.nix`'s `maxParallel`, a four-slot Daemon pool. It has
to be baked: the Daemon resolves `MAX_PARALLEL` from the input document
before the environment, so a `MAX_PARALLEL` line in `harness.env` never
reaches the pool (issue #4623) and, since issue #6623, exits the child
launcher 6.

For one-shot bwrap runs, `nix develop .#bwrap` (Linux-only, same guard as
`apps.dogfood-bwrap`) puts the bwrap-baked `spindrift` CLI on PATH together
with the host binaries the launcher execs from ambient PATH — `bwrap` and
`pasta` (issue #2666) — so
`spindrift build && spindrift dispatch <issue> --yes` works directly, with
no `nix run` prefix and no reliance on the default dev shell's toolchain.

**The bwrap twin.** `apps.dogfood-bwrap` is the A/B twin of `apps.default`
(issue #2672): the same tuned dogfood config through the daemonless bwrap
runner, overriding `runtime`, `defaults.daemonApp`, and
`defaults.daemonSelfApp`. It is built from `fixtures.dogfoodBwrapHarness`,
which reuses `nix/fixtures.nix`'s `dogfoodHarnessArgs`. `apps.default` is not:
it comes from `flake.nix`'s `spindrift = { ... }` module config, which
`dogfoodHarnessArgs` mirrors as a direct call (`fixtures.harness`) for
`flakemodule-equivalence` to compare against. A new dogfood knob therefore has
to be wired on both sides — into the module config and into
`dogfoodHarnessArgs`, off their shared leaf values in
`nix/dogfood-defaults.nix`; wiring it only into `dogfoodHarnessArgs` leaves
`apps.default` unchanged, and turns `flakemodule-equivalence` red whenever the
knob reaches the `spindrift` CLI that check compares.
`dogfood-bwrap-app-wiring` in `nix/checks/harness-linux.nix` pins the bwrap
side's flake wiring: `apps.dogfood-bwrap` must exist and be a real app, and
the top-level `packages.agent-closure` must exist (where the freshness Probe
resolves it). No check proves `apps.default` and `apps.dogfood-bwrap`
identical — they deliberately are not.
`apps.dogfood-bwrap` exists only on Linux, where
`fixtures.dogfoodBwrapHarness`'s `packages` has an `agent-closure` to build.
`apps.dogfood-bwrap-pi` and `apps.dogfood-bwrap-pi-daemon` are its pi twin; see
[pi on the bwrap runner](#pi-on-the-bwrap-runner).
`apps.dogfood-bwrap-opencode-local` and `apps.dogfood-bwrap-opencode-local-daemon`
are the opencode twin on the same self-hosted GLM Roster as pi (issue #6050),
supplied through `OPENCODE_PROVIDERS_CONTENT`, so live primary-mode runs need no
Copilot credits. The Copilot opencode runners are unchanged; see [opencode on
the bwrap runner](#opencode-on-the-bwrap-runner).

**Baked skills.** The dogfood Box bakes nine skills — eight pinned upstream,
one authored in this repo — via the Consumer-configured `skills` list (see
the `skills` row and `skillsDirRelative` entry above for the build-time
`/agent/skills` path and the runtime copy into the Driver's actual skills
dir), each as a `<name>/SKILL.md` directory — the only layout Claude Code
discovers, so a flat `<name>.md` file is silently ignored — so the in-box
agent can invoke them as slash commands (except a human-only skill, below):

- [`caveman`](https://github.com/juliusbrussee/caveman) — `/caveman`. The
  rendered issue-pass and fix-pass prompts direct the agent to default to it
  for narration and prose, compressing narration ~65% in output tokens
  without touching code, commands, error messages, commit messages, or the
  machine-parsed marker grammar (the outcome line and its `note=` field, the
  verdict line, and host-relay signal lines).
- [`tdd`](https://github.com/mattpocock/skills) and
  [`to-tickets`](https://github.com/mattpocock/skills) — `/tdd`,
  `/to-tickets` (pinned at tag `v1.1.0`). The IMPLEMENT section and the worker
  persona defer their test-first workflow to `/tdd` when baked. `to-tickets`
  sets `disable-model-invocation: true`, so it is human-only: it is baked, but
  the skill preamble does not list it (rationale below).
- [`commit`](https://github.com/jordansmall/skills) — `/commit`. The COMMIT
  section defers commit-message formatting to `/commit` when baked.
- [`code-review`](https://github.com/mattpocock/skills) — `/code-review`
  (pinned at tag `v1.1.0`, the same upstream as `/tdd`/`/to-tickets`). Reviews
  a diff along Standards and Spec axes in parallel sub-agents.
- [`principle-fix-root-causes`](https://github.com/jordansmall/skills),
  [`principle-laziness-protocol`](https://github.com/jordansmall/skills), and
  [`principle-redesign-from-first-principles`](https://github.com/jordansmall/skills)
  — three engineering principles adapted from the MIT
  [`pstack`](https://github.com/cursor/plugins/tree/main/pstack) plugin. The
  fix pass and the worker path's CHECK section defer to
  `/principle-fix-root-causes` before code changes that make a failing check
  pass; IMPLEMENT and the worker persona defer to the other two.
  `/principle-laziness-protocol` and
  `/principle-redesign-from-first-principles` are deliberately absent from the
  fix pass, which already scopes itself to the smallest change and forbids
  redesign.
- `nix-checks` — `/nix-checks`. Not pinned upstream: authored in this repo at
  `skills/nix-checks/SKILL.md` and read straight from the repo tree, the same
  way the other rows read from a pinned flake input. Carries the Nix check
  discipline (scoped check target, devShell preference, git-add-before-build)
  that used to sit inline in the CHECK section — see
  [MIGRATING](../MIGRATING.md) (issue #3223).

Beyond the generic "skills available, prefer them" preamble, each of these
skills gets a deferral placed at the exact prompt section its inline guidance
would otherwise duplicate, gated on that skill being baked. The eight pinned
skills are non-flake `caveman` / `matt-skills` / `jordan-skills` inputs in
`flake.nix` (`flake.lock` owns the revs); `nix-checks` is a repo path instead
of a flake input. The full baked set — pinned and repo-local alike — lives in
`nix/dogfood-skills.nix`. See [Contributing](../CONTRIBUTING.md) for how it's
wired. To opt out of a skill, drop it from the consumer's `skills` list; each
of the nine Consumer-configured deferrals above is rendered only when that
skill's `SKILL.md` is actually present at the baked skills path, so a
consumer that skips a skill gets prompts with zero residue for it.
A skill whose `SKILL.md` frontmatter sets `disable-model-invocation: true` is
human-only and counts as not baked for these gates and the preamble list: only
a person typing `/name` can invoke it, and a Box has no human, so the
deferral renders its inline fallback instead. Unreadable or malformed
frontmatter leaves the skill counted as baked.
`auto-format`, `auto-lint`, `check-hygiene`, and `code-comments` (see the
`skills` row above) are the harness-owned skills among the mix — they bake
into every image unconditionally. The `auto-format`/`auto-lint` deferrals gate
on the `AUTO_FORMAT`/`AUTO_LINT` knobs instead; `check-hygiene` gates on the
skill's own presence (`CHECK_HYGIENE_BAKED`) exactly like the
Consumer-configured deferrals above — on a stock image that gate is satisfied
as soon as the skill bakes, so it only reads false if an operator's
skills-mount override shadows the skill away. Its inverse,
`CHECK_HYGIENE_UNBAKED`, renders the skill's timing-failure guidance inline
in CHECK (`fragments/check-hygiene-unbaked.md`) when the skill is not baked.
`code-comments` is not a prompt-side deferral at all (issue #3505): its policy
body is inlined verbatim in the four prompts that need it, unconditionally.
`CODE_COMMENTS_BAKED` is still computed
(`cmd/launcher/internal/promptassembly/gates.go`) and handed to prompt
assembly, but it now gates no fragment row — only the skill invocation
itself stays baked and available.

Issue #3223's "no flake/devShell text" rule scopes to one CHECK section:
the absent-pattern Clause contract on `issue-prompt.md` (from `# CHECK` to
`# REVIEW`,
`cmd/launcher/internal/promptassembly/clause_contract_integration_test.go`)
enforces it over that slice of `issue-prompt.md` alone. The rendered fix prompt
inherits that slice byte for byte (`lib/prompt-contract.nix`'s `check` row,
injected by `injectFixSharedBlocks`), so it is covered transitively, and the
research prompts have no CHECK section to cover. What the rule leaves
unchecked is Nix wording anywhere else — the rest of `fix-prompt.md`, and
`templates/default/skills/*`. The harness-owned `auto-format` and `auto-lint`
bodies keep their own Nix mentions on purpose — auto-format's
never-`nix fmt` guardrail, auto-lint's flake/devShell checker row — because
both are ecosystem-agnostic build-tooling advice: any target repo, Nix-primary
or not, may have a `flake.nix`. Both mentions are pinned, by
`auto-format-skill-baked-into-image` (`nix/checks/image.nix`) and
`auto-lint-skill-keeps-nix-wording` (`nix/checks/prompts.nix`)
respectively (issue #3268).

## Daemon

`apps.daemon` is the unattended driving loop (issue #3538): generated per
Consumer beside `apps.default` (`lib/mkHarness.nix`), it's run as `nix run
.#daemon` — or, for spindrift's own bwrap harness,
`nix run .#dogfood-bwrap-daemon`. It takes an optional positional argument
selecting which Dispatch kinds it draws from: `dispatch` restricts it to
work, `research` restricts it to advise-only research, `butler` restricts it
to Chore upkeep (ADR 0056, issue #3878), `recover` restricts it to
re-landing stranded outbox bundles (issue #4656), and omitting the argument
(the default, issue #3541) draws from every kind off the single pool
described under **Pool** below — except the butler, which the bare default
drops when `BUTLER_CHORES` enables no Chore (its own default), so an operator
who has opted into no Chore sees the same daemon as before; naming `butler`
explicitly with an empty `BUTLER_CHORES` fails startup instead of running a
kind that could only ever report no work (`daemon: butler selected but no
chores enabled (BUTLER_CHORES is empty)`). The same holds for `recover`: it
is on only when `CODE_FORGE` is `github`, `forgejo` or a registered
third-party forge (one predicate,
`OutboxRelayCapable`, since only then does a Box leave a pull-request
bundle in the outbox), never on `CODE_FORGE=local` (ADR 0039). The bare default includes
it where enabled and silently drops it elsewhere; naming `recover` where it is
disabled fails startup (`daemon: recover selected but CODE_FORGE=<x>: no
pull-request outbox to recover (recover needs CODE_FORGE forgejo or github)`).
`gateKinds` (`cmd/launcher/daemon/main.go`) decides all of this from each
kind's descriptor `Enablement` row (`EnabledByOutboxRelay` for `recover`),
never from its name. `status` is the other positional, and
it is dispatched ahead of that kind-selector parse rather than sharing its slot —
`nix run .#daemon -- status` prints the checkout's current daemon state and
exits without starting anything, needing no `--input` document (reading
status is not running a daemon; the wrapper's own leading `--input <doc>`
is accepted and ignored). stdout is the machine-readable `StatusReport`
JSON, one object (`lockHeld`, `holder`, `live`, `stale`, `status`, and
`holderPidGone`, which is omitted when false), holding this binary's "stdout is the machine stream only" line
(**Event stream**, below); stderr gets one human sentence. It exits 0
whenever it produced an answer, "no daemon running" included — a scripting
caller reads `.live`, not the exit code, and this binary's own exit-code
table already spends 1 on a genuine failure. See **Status file** below for
what it reads. `dispatch`, `research`, `butler`, and `recover` alone each
still run that one kind only, in turn: `dispatch` is how an
operator who has not created the research labels runs the daemon, work-only,
exactly as before this ticket. The default draws from every configured kind
because an operator no longer has to choose between advancing the queue,
enriching the backlog, keeping up with Chore upkeep, and landing stranded
bundles — a daemon left running just does whichever of those it's configured
for. Unlike a single `spindrift dispatch`/`research`/`butler` invocation, the daemon keeps
working the queue after it drains, so work labelled later is picked up without a
restart. It supersedes continuous dispatch as the way to hold a pool of
Boxes, which is deprecated in its favour but not removed (issue #3547) —
see **Deprecated** under [Continuous dispatch](#continuous-dispatch).

The daemon is a separate binary (`cmd/launcher/daemon`), built from the same
source tree and vendor hash as the launcher, and it's the only component
that invokes `nix` at runtime: it cannot exec the launcher store path it was
built against, since that path is precisely the stale one a rebuild exists
to replace, so each child Dispatch runs through `nix run` instead.

Each slot's own iteration resolves the tip of `BASE_BRANCH`, then pins
its next child Dispatch to that revision via a `git+file://...?rev=...`
flakeref. The resolution itself fetches — never pulls — and never
mutates the operator's working tree, so they can keep editing while the
daemon runs. A caller that arrives while a resolution is already in flight
waits on that one and takes its result, so concurrent resolutions cost one
forge request and, when the self check is on, one evaluation — the single
flight collapses every joiner onto the same leader's fetch and eval, so a
turnover of three concurrently-resolving slots costs one forge fetch and
one evaluation, not three and three. The self-path memo is a separate
saving on top, for calls that don't overlap: a later resolution that lands
on a revision the memo already covers skips the eval half outright rather
than re-evaluating a tip it's already seen. There
is no time-to-live on the sharing either way: a caller arriving after a
resolution has already finished fetches again rather than reusing a stale
one, which is what keeps the pin below exact. The pin also means a checkout
landing mid-evaluation can't produce a build of a tree that never existed
as a commit, and a child started an hour into the night is still pinned to
the tip as it was when that slot came free, not the tip at daemon startup.

**Check only.** `--check-only` is a smoke test: the daemon loads its
`--input` document, resolves and validates the knobs a real start checks
before its preflight, then exits 0 with one stderr line (`daemon:
check-only: input and config are valid`) and nothing on stdout. It stops
before the instance lock, the startup
preflight's doctor run, and any fetch, so it makes no network or tracker
call and a live daemon holding the checkout's lock never blocks it.
Because it skips `doctor`, config only doctor validates (the butler's
remaining config especially) is not checked. A document or knob the real
start would refuse exits 1 with that same `daemon: ...` diagnostic. It
accepts the rest of the daemon's argv unchanged — the kind selector and
`--feature-branch` in any order — so a freshly built successor can be
checked against the very argv it would run with, e.g. `nix run
.#daemon -- --check-only research`. It is also the smoke test the
self-update prebuild runs (**Self-change halt** below).

**Feature branch.** `--feature-branch <branch>` retargets every child
the daemon starts without moving the daemon's own tracking branch:
the daemon still fetches, pins, and self-checks its own `BASE_BRANCH`
exactly as before, but appends `--base-branch <branch>` to every child
Dispatch argv (a launcher flag that beats the child's baked run-input
document, so seed branch, rebase target, PR base, and merge target all
move together) and to the startup preflight's doctor invocation (**Startup
preflight** below), so its branch-protection row checks the branch children
actually merge into. It prints one line to stderr before the preflight
runs, e.g. `daemon: tracking main; children target feature-x`. Usage:
`nix run .#daemon -- --feature-branch feature-x` — the flag sits
beside the kind selector in either order, e.g. `nix run .#daemon --
research --feature-branch feature-x`. Research children get the same
`--base-branch <branch>` as dispatch children, so a feature-branch
campaign's research advises against the branch its work merges into. It
is a CLI flag only, with no env-schema entry, flake option,
or settings key, so it isn't subject to the child-env knob strip or the
ambient-env check, and the override lasts one invocation, so a
temporary branch name never has to be committed to the Consumer's flake
config on the base branch.

The intended use is running the daemon on `main` while pointing children
at a feature branch under active development. Pointing the daemon's own
`BASE_BRANCH` at the feature branch instead works too, but every feature
merge that touches the daemon's own closure (**Self-change halt** below)
then halts it self-changed, so an operator restarts it repeatedly over the
course of the campaign. `--feature-branch` keeps the daemon itself pinned
to `main` so only the children move.

Two limits follow from what actually changes. Children still run the base
branch's code — launcher, Box image, prompts — at the pinned revision;
work merged into the feature branch is visible to agents as source, but
doesn't change runner behavior until it reaches the daemon's own base
branch. And the daemon has one queue, so every issue it picks up targets
the feature branch, unrelated ones included.

The branch name itself is checked, not trusted: every tip fetch —
startup's and each slot's — also asks origin whether the branch still
exists (`git ls-remote --exit-code`, riding the same single flight as the
fetch itself), so a typo or a since-merged-and-deleted branch is caught
rather than silently surfacing later inside a child. A missing branch at
startup refuses the start before doctor even runs (**Startup preflight**
below, outcome `doctor-feature-branch-gone`); one gone mid-run halts the
pool outright, exit 12 in the daemon's own exit-code table below — either
way the fix is an operator restart without `--feature-branch`, or with a
new one, since nothing the daemon does brings a deleted branch back.

**Pool.** `MAX_PARALLEL` is the daemon's own pool size (`Config.Slots`,
`cmd/launcher/internal/daemon/loop.go`): `Loop` runs that many slot
goroutines, each independently resolving and driving its own children
(concurrent resolutions share one fetch, as above), rather than one loop
iterating a single child. When more than one kind is in play, they all draw
from that same single pool rather than one pool apiece (`Config.Kinds`,
issue #3541, #3878):
research runs through the full Box and costs exactly what work costs,
so a second, research-only pool would quietly invalidate the operator's
`MEMORY_LIMIT` × `MAX_PARALLEL` sizing by letting the daemon's real
peak exceed what that sizing accounted for. The
cap still covers everything the daemon runs — one child means one Box
(`ChildCommand` appends `--max-jobs 1 --max-parallel 1` to every
invocation, `cmd/launcher/internal/daemon/command.go`), so a slot can never
itself fan out into a second, uncounted wave, and an operator's
`MEMORY_LIMIT` × `MAX_PARALLEL` sizing (`spindrift doctor`'s
`podman-machine-memory` check, above) still bounds the daemon's real peak
just as it bounds a single `spindrift dispatch` invocation's. Nothing coordinates
which issue each slot picks up, and nothing needs to: the overlap gate
already builds its snapshot from the tracker's in-progress set plus
declared touches and open-PR changed files, and claiming already tolerates
a concurrent claimant by design (`cmd/launcher/internal/daemon/pool.go`).
Independent slots therefore coordinate through the tracker the same way
independent daemon processes or a human's `dispatch` invocation would;
daemon-side bookkeeping of who's working what would only be a second copy
of that state to keep in sync. A non-positive `MAX_PARALLEL` fails daemon
startup rather than being clamped to some default — a pool that runs
nothing while looking healthy is worse than a daemon that refuses to start.

**Late-merge sweep.** The daemon runs the
[late-merge sweep](#reconcile-late-merges-and-closing-a-local-issue) itself
rather than leaving it to its pool children, which skip it
(`SPINDRIFT_DAEMON_POOL_CHILD`, set by `ChildCommand`). A background sweeper
beside the pool (`cmd/launcher/internal/daemon/latemergesweep.go`) runs it as
soon as a slot first resolves a revision, then every 15 minutes, pinned to the
newest revision a slot resolved. The persistent stamp in
`.spindrift/late-merge-sweep.lock`, not the sweeper's timer, keeps sweeps at
least 15 minutes apart, so a daemon restart never sweeps twice; the restart
does reset the timer, so one gap can stretch to nearly 30 minutes. A pool halt
(Ctrl-C included, since the sweep runs in its own process group) starts no new
sweep but lets a running one finish, as it lets a child drain; a hard abort
kills it, and so does an in-place restart, which waits for it to exit before
exec'ing its successor. A sweep killed after claiming the stamp loses that
interval. Children the restart adopts from an older image predate the
pool-child marker, so they may still sweep at the end of their dispatch; the
shared stamp keeps that to at most one sweep per interval. The sweep holds no
slot and does not count against `MAX_PARALLEL`; a failure, rate limit included,
only warns in the daemon's log and never halts the pool or backs off a kind.

**Discovery baton.** The coordination-free design in **Pool** above holds
only once nothing else is discovering: two children that list the queue in
the same window can both claim the same top issue, since the claim protocol
is a blind label swap with no precondition against a concurrent claimant —
and the loser can make the outcome worse than a wasted Box. `runOnce`
(`cmd/launcher/internal/dispatch/box.go`) rotates any stale log aside before
it creates its own, so a loser that slips past the runner's own
`IsRunning` pre-check in the race window rotates the *winner's* still-live
log aside before the container-name collision (issue #3633) tells it to
skip; the winner's own settle then reads an empty log and parks a genuinely
green run as `agent-failed`. The discovery baton (issue #3684) closes the
window that makes that race possible: at most one slot running an
issue-keyed child (a Chore-keyed one skips the baton, below) may be between
"started" and "announced a Box" at any moment, not just on the pool's first
wave but on every refill for the life of the process — the one-shot gate
issue #3634 first shipped only enforced that on the first wave, so two
slots whose Boxes happened to finish close together could still start
discovering at once and race for the same issue. A capacity-1 token
(`p.baton`, `pool.go`) enforces the permanent version: `newPool`
pre-assigns the initial holder to `leadSlot` (slot 0), so a cold start's
first discovering slot is fixed rather than decided by scheduler luck, but
`leadSlot` is no longer a "leader" with any lasting powers — once its first
round ends, the baton is just a token circulating to whichever slot holds
it. Acquisition (`awaitBaton`) sits immediately before the child start —
after the tip resolution and the self-build mismatch check, not before
either — because the baton guards discovery, and resolving the tip or
picking a kind selects no issue; holding the baton across a resolution
would serialize the resolutions the single-flight in `ResolveTip` (above)
exists to let sibling slots share. Apart from the pre-assigned initial
holder's very first round, a slot never holds the baton across a resolve —
every path that loops back to the top of the loop passes it first. A claim
releases the baton live, the instant the holder's child announces a Box
(`OnRecord`), not at child exit, so the hold never spans a whole Box run;
every other way a round can end without a claim passes it too
(`passBaton`) — the child returning having announced nothing (queue empty,
none dispatchable, an unrecognised exit, or a `StartChild`/`Wait` seam
error, one site covering all four), the Awake window shutting between the
fetch and the child start, and the holder returning for any reason at
all, caught by one deferred pass in `runSlot` that needs no guard of its
own since `passBaton` no-ops for a slot that isn't holding. Two more
release reasons exist in code — a pre-child unclassified failure reaching
`backoffOrHalt` (a fetch or self-build evaluation error), and `Decide`
finding no runnable kind before an idle sleep — but since the baton is now
acquired after both of those points, only the pre-assigned initial holder's
very first round can ever reach them still holding it; every later round
for every slot has already passed the baton, or not yet acquired it, by the
time either can fire. Chore-keyed kinds (the butler, keyed `ByChore` on the
dispatch-kind descriptor) skip the baton: `awaitBaton` is not called for
them, because two butler children racing for one Chore are settled by the
Ledger's compare-and-swap (`LostRace`) and a Chore selects no tracker
issue, so a butler start never delays a work or research start. Work and
research keep sharing one baton, since the cross-family exclusion reads the
other family's in-progress labels during discovery (ADR 0059, "Chore-keyed
kinds skip the baton"). A slot not holding the baton never switches from a
Chore-keyed kind to an issue-keyed one at `startChild`, and a holder that
starts a Chore-keyed child passes the baton at once (`batonPassChoreKeyed`)
rather than holding it through a butler run. Because a butler slot does not
wait on the baton, it does not get the holder's halt-ordering guarantee
(issue #4365): a butler child can start just before a work holder's
`HaltPool` halt lands and is then cancelled with the pool, the same window
a non-holder's halt already has. `MAX_PARALLEL=1` builds no baton at all
and emits no baton event — a single slot has no sibling to stagger
against. Serialized discovery is an accepted cost, not a shortfall to work
around: a child's start-to-claim is on the order of fifteen seconds against
Box runs of tens of minutes, and a daemon runs unattended, so fill latency
does not matter, while in exchange the claim protocol stays untouched and
the daemon path needs no host-side race handling of its own — no claim
preconditions, no per-issue locks, no log-rotation guards. The runner's
container-name check remains the backstop only for a manual dispatch run
that happens to land beside a daemon. Cancellation is handled the same
way every other wait in this loop is: `awaitBaton`'s blocking select also
watches `ctx.Done()`, so a pool cancelled while a slot waits on the baton
never deadlocks that slot.

**Instance lock.** Startup also takes a non-blocking exclusive `flock` on
`spindrift-daemon.lock` (`AcquireCheckoutLock`,
`cmd/launcher/internal/daemon/lock.go`) — not under the checkout's working
tree, but inside its git dir (`git rev-parse --absolute-git-dir`,
`cmd/launcher/daemon/main.go`'s `gitDir`), since the daemon's own contract
is that it never mutates the operator's tree, and `--absolute-git-dir` is
itself per-checkout for a linked `git worktree`, exactly the granularity
"one daemon per checkout" means. Two daemons against one checkout would
each hold `MAX_PARALLEL` slots, doubling the real concurrency and making
the `MEMORY_LIMIT` × `MAX_PARALLEL` sizing above a lie; the lock is what
keeps that arithmetic honest. It covers every Dispatch kind and every
Driver — two separate daemons against the same checkout, say one `dispatch`
and one `research`, or `.#daemon` and `.#opencode-daemon`, is exactly the
doubled concurrency the lock refuses. Running multiple kinds against one
checkout is what a single multi-kind daemon drawing from one pool
(**Reservation** below) already does; two daemon processes still mean two
checkouts. Drivers have no such single-process alternative, since each
`.#<driver>-daemon` runs exactly one Driver's Harness and child Dispatch
target.

The lock never blocks: a second instance finds it already held and exits
at once rather than waiting, so an operator sees "already running"
immediately instead of a hang. It does retry for a few milliseconds
first, so that a status reader's momentary lock probe cannot be mistaken
for a second daemon — see **Status file** below. Its diagnostic names the
holder — the identity line the holder stamped into the lock file
(`pid=`, `host=`, `kind=`, `started=`, `exe=`) — with enough to go find
the process. The lock lives on the open file descriptor, so the kernel
drops it the instant the holder's process ends, including an uncatchable
`SIGKILL`: a fresh daemon can always reacquire it with no manual cleanup,
and the lock file itself is deliberately never deleted on release —
deleting it would only reopen a race with a concurrent acquirer. A refused
acquire is recorded in the event stream as well as on stderr: a `halt`
event whose `reason` is prefixed `instance-lock:`, and the daemon exits 1.

**Image realize lock.** `EnsureReady` (`cmd/launcher/internal/runner/oci/oci.go`)
takes its own lock around the realize/load/re-tag it does whenever the
configured image is absent (issue #3632): without it, concurrent Dispatch
children sharing a host — a daemon's own pool very much included — each
independently realize, load and re-tag the same absent image at once,
turning one build into as many concurrent builds as `MAX_PARALLEL`
allows. The lock sits outside any checkout, at
`<os.TempDir()>/spindrift-image-<sha256(image)[:16]>.lock`
(`imageLockPath`, `cmd/launcher/internal/runner/oci/imagelock.go`) — hashed
because an image reference carries `/` and `:`, neither safe in a
filename, and keyed on the image reference itself rather than on the
checkout or the daemon's own instance lock, so two Consumers realizing two
different images never contend, while two checkouts dispatching the same
image tag — two separate daemons, or a daemon's pool alongside a hand-run
`spindrift dispatch` — do. "One host" there is really "one
`os.TempDir()`": `$TMPDIR` is per-user on macOS and `nix develop`
relocates it, so two users on a host, or one user in and out of a dev
shell, land on two different lock files and never contend. Unlike the
daemon's own **Instance lock** above, or the accumulation lock under
[Local code forge](#local-code-forge-code_forgelocal), which both fail
fast rather than wait, this lock blocks with no timeout: a losing child
must wait out however long the winner's build happens to take, because
bailing with an error would only trade a slow success for an avoidable
failure — the losing child needs the exact same image the winner is
already producing.

`EnsureReady` probes for the image outside the lock first, and only once
it's found absent does it acquire the lock and re-probe once more inside
it, in case the winner finished while this child was waiting to acquire.
That means the warm path — every dispatch after the one that first
realized the image — returns before ever calling `acquireImageLock`, so a
lone `MAX_PARALLEL=1` daemon slot or a hand-run `spindrift dispatch` pays
no lock syscall at all there. Its cold path does pay: the re-probe's own
`image inspect`, plus the open and `flock`, on top of the build it was
always going to run. That re-probe cannot be skipped just because this
child never waited — the winner can release between this child's outside
probe and its own uncontended acquire, and a child that skipped the
re-probe would then rebuild an image that is already present. As with the
accumulation lock's own edge case, a `SIGKILL`ed holder strands nobody:
the lock lives on the holder's open file descriptor, and the kernel drops
the underlying `flock` the instant those descriptors close, so the next
child to probe reacquires it immediately with no manual cleanup. A lock
the launcher cannot acquire, or cannot release, warns on stderr and lets
the realize proceed unlocked rather than failing it outright
(`lockImage`) — without the lock a child only duplicates the work every
child duplicated before this issue, which beats refusing to build. The
same lock guards `spindrift build`'s realize too, since `build` calls
this identical `EnsureReady` rather than a separate code path. The bwrap
adapters need no image lock, as there is no image tag for concurrent
children to race over, but the run adapter's `EnsureReady` has the same
probe-then-lock shape over its closure generation (issue #6008, [ADR
0042](adr/0042-the-bwrap-box-gets-in-box-nix-from-an-ephemeral-overlay-store.md)).
It is warm when every realized store path (agent files, agent env, passwd,
group, nix config, syscall filter) exists and, with `nixInBox` on, the
nix-var snapshot for the host DB's current version
(`(max(ValidPaths.id), count(*))`, at `<generation>/db-<V>/nix/db/db.sqlite`)
does too; a host DB that has moved past the newest snapshot is cold. It then
returns without building anything and sends no `image_build` records.
Otherwise it realizes the agent store closures (`nix build <drv>^*
--no-link`, under no spindrift lock) and, with `nixInBox` on, writes
the snapshot only if absent, sending the `image_build` pair around
the work. That is what lets a Daemon child on a fetched tip with a new
agent closure start without a prior `launcher build`. Concurrent cold
starts serialize their snapshot write on a dedicated realize lock,
`.spindrift/nix-var-snapshot.realize.lock`, a sibling of the snapshot
root that is never removed. It is exclusive and held only around that
write: a launcher that finds it held prints a waiting line, re-checks
for the snapshot once it holds the lock, and skips the VACUUM when a
sibling already wrote it. It is deliberately not the per-generation
`<generation>.lock`, which a running Box holds shared for its whole
lifetime, so a running Box never blocks a sibling's readiness. `launcher
build` takes the same realize lock and writes the snapshot only if absent
(issue #6101). With `BWRAP_HOST_PREBUILD` (`infra.nix.hostPrebuild`, off by
default) set and nix in the Box, a cold preparation also builds that flake
attribute on the host, pinned to the rev the launcher was built from (the rev a
Daemon pinned; never HEAD), under the generation lock before writing the
snapshot, so every Box of the generation starts with those outputs valid. It
roots the attribute's derivation and its direct input derivations' outputs
under the generation, and a `prebuild.rev` marker skips a repeat of the same
rev. It skips while any Box on the checkout is live (every nix-in-box `Run`
holds `.spindrift/nix-host-prebuild.lock` shared), so under a busy pool it
mostly does not run, and the lock is per checkout. A `Kill` landing while a Box
still waits on that lock, or just before it starts, cancels the launch;
dispatch treats it as killed and does not retry (issue #8021). A cold start it
does run on pays a host eval of the attribute, about 65 s for `checks-inbox`. A
failure
warns and the Box still dispatches (issue #5851, [ADR
0042](adr/0042-the-bwrap-box-gets-in-box-nix-from-an-ephemeral-overlay-store.md)).

After a cold prepare the run path reclaims stale snapshot generations
exactly as `launcher build` does: a non-blocking exclusive probe on each
generation's lock, so never a generation a Box holds (including a Box whose
launcher survived a Daemon in-place restart), and never on the legacy flat
generation-less path. It also sweeps superseded versions inside every
surviving generation, keeping the host DB's current version and removing the
others only under an exclusive non-blocking probe on their own `db-<V>.lock`.
The warm path does not reclaim generations, but `Run` sweeps superseded
versions of its own generation the same way once it holds its version. This differs from the
OCI runner, which never deletes images, because snapshots are about 100 MB
each, share nothing, and live in spindrift's own state directory where
nothing else removes them. `Run` always resolves the host DB's current version at
Box start and mounts that version's snapshot, writing it first
(write-if-absent) if reclaim or a moved-on host DB left it missing, and
re-registering the GC roots if reclaim dropped them. It holds the generation's
shared lock and the version's shared lock for the Box's life, so reclaim cannot
remove either before the Box exits. If the version probe fails, it reuses the
newest existing `db-<V>` snapshot. A pre-#6072 flat snapshot is never mounted:
the build and `Run` remove it once no Box holds the generation's lock, and
refuse to write a version beside one that is still held, since an older
launcher's Box may mount it. `--no-build` prepares nothing: any existing version
(or a pre-#6072 flat `<generation>/nix/db/db.sqlite`) passes, `Run` refreshes
it, and it fails with `nix store snapshot not found at ...; run "launcher
build" first` when there is none.

**Child environment.** Every child the daemon starts — a dispatch child, a
research child, and the doctor preflight below — execs with the daemon's own
environment minus every key whose `--input` document `settings` value
counts (`withoutKeys`, `cmd/launcher/internal/daemon/command.go`, called from both
`ChildCommand` and `DoctorCommand`; assigned to `cmd.Env` by `StartChild` and
`RunDoctor` in `cmd/launcher/daemon/runner.go`). A value counts when it is
non-empty, or empty for a knob where empty is itself a setting — a bool knob,
whose `false` Nix renders as `""`, or an `emptyDisables` knob
(`inputdoc.Document.Setting`). That strips exactly the
non-secret knobs the document sets — a secret knob never enters the document
at all — so a child's only source for them becomes its own input document
plus the argv the daemon built for it. A key the document carries empty
otherwise, such as the `"REPO_SLUG":""` `mkRun {}` bakes in for a
runtime-supplied slug, is not stripped: the child inherits the ambient value
its own resolution picks anyway, and the daemon's Demand sources read that
same value (issue #4617). Everything else — secrets, `PATH`, `HOME`, `NIX_*`,
`XDG_*`, and any variable the document does not name — passes through
untouched, which is why the `EnvironmentFile` recipe under **Service unit**
below still reaches a child's forge credentials unmolested. The pass-through
has one sharp edge since issue #6623: a non-secret knob the document does not
name reaches the child like any other variable, and the child launcher exits 6
(`config-invalid`) on it, which halts the pool, so a stray knob export on the
daemon surfaces as a config-invalid halt rather than a silent override.
[`BOX_SIGNAL_CARRIER`](#signal-socket-box_signal_carriersocket) is the one
knob the daemon still reads from its own environment: it is deliberately
not a `flakeOption`, so it never enters the input document's `settings` map
(`signalCarrier`, `lib/env-schema.nix`, whose own doc string spells out the
same rationale) and the daemon's environment is its only source. It cannot
ride to a child as env, though, because the child launcher would exit 6 on
it, so the daemon lifts it out of the child's environment and passes it as
`--box-signal-carrier <value>` on the child's argv and on the doctor
preflight's (`liftSignalCarrier`, `cmd/launcher/internal/daemon/command.go`).
`BOX_SIGNAL_CARRIER=log nix run .#daemon` therefore opts every child the
daemon starts back onto the log carrier. Unset or empty, no flag is added
and the child takes the schema default `socket`.
There is no live toggle: a restart is the change. A value outside the schema's
choices refuses the daemon's start — exit 1, with a stderr line naming the
knob (`validateSignalCarrier`, `cmd/launcher/daemon/main.go`) — before any
child is spawned. Earlier still, right after the input document loads and
ahead of that refusal, the daemon checks each stripped key against its own
environment (`strippedKeys` and `warnStrippedChildEnv`,
`cmd/launcher/daemon/main.go`) and, for every one actually set, prints one
stderr line before the startup preflight runs:

```
MODEL=x set in environment — ignored by the daemon and its children; use the --input document's settings.MODEL
```

It never refuses to start over this, unlike the `BOX_SIGNAL_CARRIER` check
that runs after it. The daemon resolves every knob a child also reads
(`BASE_BRANCH`, `MAX_PARALLEL`, `DAEMON_AWAKE_WINDOW`, `BUTLER_*`, ...) the
way the child does, document value first (issue #4623). An exported
`CONTINUOUS_DISPATCH=1`, `ISSUE_NUMBER`, or `MODEL` is ignored by the
daemon, which never reads them, and by a child whenever the document
carries them, since they are stripped. Only the daemon-only knobs — the ones
`lib/env-schema.nix` marks `launcherIgnores`, which no child reads (the daemon
tests them with `inputdoc.IsDaemonOnly`, over the generated flag table's
`LauncherIgnores` rows) — still let an ambient
value win in the daemon, with its own, separate deprecation warning
(`inputdoc.Document.Lookup`, `cmd/launcher/internal/inputdoc/inputdoc.go`);
their line keeps the older wording:

```
DAEMON_IDLE_FLOOR=5s set in environment — not forwarded to children; use the --input document's settings.DAEMON_IDLE_FLOOR
```

Anything a child's own wrapper re-sources from `harness.env` (or, with
several Drivers, `harness.<driver>.env`) in its working directory is outside
the daemon's control and stays so; those files hold secrets only, and a
non-secret knob assigned there exits the child 6 like any other knob env var.

Every child's stdin is `/dev/null`: it runs in its own process group (see
**Halting** below), and a background process group that reads the tty is
stopped with `SIGTTIN` rather than handed a prompt. A `<SECRET>_CMD` secret
command — the preferred secret form, see [Runtime
configuration](#runtime-configuration) — must therefore be non-interactive
under the daemon: unlock the vault before `nix run .#daemon`, because no
mid-loop unlock prompt can reach an operator. `dogfood.sh` used to allow
that prompt; the daemon deliberately does not.

**Startup preflight.** After the instance lock and the signal wiring, before
any slot, claim, or Box, the daemon runs the pinned child's `doctor`
subcommand exactly once (`startupPreflight`, `cmd/launcher/daemon/main.go`)
— never again per iteration. It pins doctor to the same freshly fetched tip
the first child will run at, so the preflight validates the build about to
actually run rather than the operator's possibly-stale working tree. When
`--feature-branch` is set (**Feature branch** above), doctor's own argv
gets the same `--base-branch` flag every child does. When the butler kind
survived `gateKinds` (**Daemon** above) — a bare invocation with a
non-empty `BUTLER_CHORES`, or an explicit `butler` selector — doctor's argv
also gets `--butler`, so the preflight validates the butler's own config
(a Filer, a `CODE_FORGE` with a Ledger,
`BUTLER_CHORE_CLASSES`, the sweep-vs-day cap relationship, `BUTLER_EVERY`)
up front; a butler that cannot run then refuses daemon startup as a
preflight halt instead of halting the pool on its first butler slot (exit
6, config-invalid) after the pool has already started. `--butler` also makes
the butler label tier Required, so a missing `agent-butler-finding` (or
`agent-butler-patch`, while the patch rung is on: `BUTLER_MAX_PATCHES_PER_DAY`
above 0 and a matching `github`/`forgejo` tracker and forge, or
`agent-tuning-finding`, while `tuning` is in `BUTLER_CHORES` on `github` or
`forgejo`) refuses the start. A daemon whose operator explicitly selected
the research kind (`nix run .#daemon -- research`) likewise passes
`--research`, which makes the research label tier Required (issue #4400);
the bare invocation keeps research labels advisory even though it draws
from the research queue. An explicit `dispatch`/`research` selector never
adds `--butler`, so butler-only misconfiguration never refuses a daemon
that was never going to run the butler. The daemon passes no verbosity
flag, so doctor's quiet-by-default behavior
(`--verbose`/`-v` opts back into the full report) governs the preflight: a
healthy start adds no doctor report at all to the daemon's own stderr, and a
refused one adds only two things: the failing `MISSING:` rows (a missing
triage label's row is bare; a failing check's row carries an indented
`remedy:` line) and doctor's own stderr summary — on a connectivity
fail-fast, which writes no row at all, that summary is the whole report,
remedy included when the row has one (`Run`,
`cmd/launcher/internal/doctor/doctor.go`). The daemon's stdout stays reserved for
the event stream. It runs non-interactively, so a missing label is a refusal,
never a prompt. A non-zero doctor exit refuses the start outright,
naming what failed and its remedy both on stderr and in the event stream
(`ClassifyPreflight`, `cmd/launcher/internal/daemon/preflight.go`). The
class this catches that nothing else does is missing triage labels: without
it, a daemon with no `ready-for-agent`/`agent-in-progress`/`agent-failed`/`agent-complete`
labels on the target repo looks perfectly healthy all night while every
claim silently fails; the same pass also catches an undersized podman
machine before the VM dies mid-run rather than after. Runtime readiness is
deliberately not re-checked here — every Dispatch already validates it
before any claim, so the preflight would only be re-asking a question the
child asks itself. A missing *research* label refuses a start only when the
research kind was explicitly selected (`--research`); otherwise it stays
advisory, matching doctor's treatment of that family (ADR 0022). An exit-4
refusal shows doctor's own "required label(s) missing or declined" line as
its detail, so the halt names the labels rather than just pointing at the
four triage ones; the generic "required labels are missing" detail appears
only when no such line was captured. Doctor's
own exit-code table is a separate contract from the child's: the daemon
reads it through `ClassifyPreflight`, not the `Interpret` mapping the
child-dispatch table above uses, which is why every `preflight` event's
`outcome` is `doctor-`-prefixed and can never be confused with a
`child_finish` outcome (below) — including the three labels that come from
the daemon rather than from `ClassifyPreflight`'s table,
`doctor-seam-error` (the tip could not be resolved, or doctor could not be
run at all), `doctor-feature-branch-gone` (`--feature-branch` is set and
origin has no such branch — the same definitive `git ls-remote
--exit-code` answer that halts the pool mid-run, but caught here before
the daemon ever starts, see **Feature branch** above), and
`doctor-cancelled`. A Ctrl-C during the preflight is a
clean stop — exit 0, the same as any other operator-requested stop — not a
refusal: a doctor child killed by the signal has no exit code at all, so the
daemon reads the cancelled context rather than trying to classify the dead
child's status as a verdict.

**Status file.** Beside `spindrift-daemon.lock`, in the same git dir, the
daemon publishes `spindrift-daemon.status` (`statusFileName`,
`cmd/launcher/internal/daemon/status.go`): one JSON object, rewritten on
every state change and never on a timer. The event stream answers what
happened overnight; the status file answers what is happening right now,
without a reader having to replay the stream (issue #3545).

Every publish stamps the same envelope onto the object regardless of what
changed: `pid` and `host` (`os.Hostname`; the literal string `unknown` if
that fails) identify the writing process, `started` and `time` are both
RFC3339 UTC — `started` fixed at process start, `time` moving on every
publish — `kinds` names the configured kind set, and `schema` is the
status-file schema (`statusSchema`, currently 1). `state`, `reason`,
`slots[]` and `checks[]` (below) are what actually varies between
publishes.

`schema` is bumped only on a breaking
change: a rename, a removal, or a changed meaning. Adding a field never
bumps it, so a reader ignores fields it does not know and reads `schema`
only to tell a shape it understands from one it does not. The daemon and
the [Dashboard](#dashboard) restart independently and so can run
different revisions; `schema` makes that skew visible instead of silent
(issue #4713).

The lock is the liveness truth and the status file is advisory data. A
killed daemon cannot clean up its status file — that is exactly the path
with no cleanup — but the kernel does drop its `flock` regardless, so a
reader probes the lock before believing the file (`ReadStatus`), and the
file records the writing daemon's `pid` and `host` so the two can be
correlated against the lock's own identity line — both, because a pid
alone collides across the hosts a shared checkout can be mounted on: a
lock held by a *fresh* daemon that has not published yet, beside a dead
predecessor's leftover file, reads as that predecessor's leftover rather
than live.
The same shape recurs in the window between a starting daemon's `flock`
and its identity rewrite (`writeHolderIdentity` truncates first, which
narrows the window but cannot close it): the lock line still names the
dead predecessor, so every lock-content/status-content comparison agrees.
When the holder's `host` is this host, `ReadStatus` therefore also asks
the kernel whether that pid exists (`kill(pid, 0)`; `ESRCH` is gone,
`EPERM` still counts as alive) and reads the file as the predecessor's
leftover (issue #3597). In the window, `spindrift-daemon status` words the
result as "still starting; its lock line and the published status file are
both a predecessor's leftover" and the report carries `holderPidGone: true`.
"A stale file never reads as a live daemon" holds
for a holder on the reader's host; for a holder on another host (a shared
checkout) the window stays open, since a local pid probe says nothing
about a remote pid, and pid recycling can still in principle make a dead
pid look alive. A generation-scoped liveness file — a fresh per-generation
file the holder flocks and names in every status publish — would close it
across hosts too, but costs a new file and cleanup rule for a window a
few syscalls wide at daemon start only. The lock probe takes a **shared**
`flock`, not an exclusive one — it still conflicts with the holder's
exclusive lock, so success proves nobody holds it, but two concurrent
readers never refuse each other — and it never creates the lock file it
probes (`probeCheckoutLock`). A starting daemon in turn retries its own
exclusive acquire for a few milliseconds before declaring the lock held
(`AcquireCheckoutLock`), so a reader's momentary probe window can never
read as a second daemon and stop the real one from starting.

The pid probe equates "same hostname" with "same pid namespace", so a
reader in a separate pid namespace that shares the host's hostname (for
example `bwrap --unshare-pid` with the host UTS namespace) gets `ESRCH` for
a live daemon and reads it as stale, and the window wording above then
names a predecessor rather than a mismatch.

The file survives a clean stop on purpose: the last thing a stopping
daemon publishes is `halted` with its `reason`, and a reader that finds
the lock unheld already reports the file stale, so its contents are a
last-known record of how the run ended rather than a lie. Deleting it on
exit would destroy exactly that.

Writes are atomic — a temp file in the same dir, then `os.Rename` — so a
reader never sees a half-written object, and a failed write is reported to
stderr and otherwise ignored: advisory data must never fail the daemon.
It is rewritten on every `mutate` — the pool's one path to changing
anything — rather than on a timer. The publish cannot simply be folded
into whatever gets emitted, because not every state change has an event
to ride along with: a phase move, a backoff reset, and an issue append
raise no event of their own. So it is folded into `mutate` instead:
`mutate` allocates a sequence number in the same lock hold it took the
snapshot in, and hands both to `StatusWriter.Publish`, which drops any
snapshot whose sequence is older than the last one it wrote — so two
slots publishing concurrently can never leave the older state on disk,
without the publish calls themselves needing to arrive in order.

Riding the `mutate` rather than the change means a `mutate` that alters
nothing republishes the same state. That covers the pool's opening
snapshot, every slot iteration's top-of-loop `noteAwakeOpen` on an
already-open window, a re-park wake that still finds the window shut, an
`emit` of an event that carries no state of its own (`box`,
`child_finish`, `baton_hold`), and an issue announced by a slot that has
already cleared. So the cadence is "every `mutate`", which is more often
than "on state change" alone would suggest. There is still no periodic
rewrite ticker, though: every rewrite traces back to something the
daemon did, even where what it did was wake from a clock-computed sleep.

The most load-bearing part of the file is `state`, and specifically the
two ways of being idle that look identical from outside and mean
opposites:

| `state` | meaning |
|---------|---------|
| `working` | at least one slot has a child running; `reason` is set too when the Awake window has since shut and `Window.Until`'s zone-period walk exhausts its horizon without finding an opening — the same degraded case as `asleep` below, just observed while a child is still running |
| `waiting` | nothing is running, every configured kind is gated, and none of them by a none-dispatchable result — every queue is empty, ordinary overnight quiet |
| `jammed` | nothing is running, every configured kind is gated, and at least one of them by a none-dispatchable result — open issues exist and nothing can dispatch them |
| `asleep` | nothing is running and the Awake window is shut; `reason` is set too, but only in the degraded case where `Window.Until`'s zone-period walk exhausts its horizon without finding an opening — empty in the ordinary shut-window case |
| `checking` | nothing is running but at least one kind is runnable — a slot is between iterations, about to check the queue |
| `halted` | the pool has halted; `reason` says why — a halt wins the top-level `reason` field too even if `Window.Until`'s walk has also exhausted its horizon, though `nextCheck` still floors at that re-check instant |

`waiting` and `jammed` are indistinguishable to an outside observer — both
mean "nothing running, nothing to do right now" — but the first is
healthy and the second needs an operator (merging a blocker, relabelling
an issue). Only the daemon sees each kind's last check outcome — "queue
empty" versus "open issues, none dispatchable" — and nothing downstream
could recover the distinction if the daemon did not report it (issue
#3545; see also `jam` in **Event stream**, below).

Precedence, most urgent first: `halted` outranks everything, since the
pool is already on its way out regardless of what else is true; `working`
outranks `asleep`, since a child started before the window closed is
still genuinely running even though the window has since shut; `jammed`
vs `waiting` only applies once every kind is gated; `checking` is the
fallback when nothing is gated and nothing is running.

Per-slot, `slots[]` carries `slot`, `phase`, `busy`, and for a busy slot
the `kind`, the `revision` it is pinned to, and the `issues` its child
has announced so far, deduped — a fix pass or conflict-resolve for an
issue already in the list is the same claim continuing, not a second
one, so each issue names once no matter how many boxes it takes —
enough to correlate a running Box with the commit that produced it.
`chore` is present only for a busy butler slot whose child has boxed
a Chore, and names the most recent one — the same key as the `chore`
field on the `box`/`settled`/`child_finish` events below, so status
and the event stream join on it — and is never folded into `issues`.
`pass` can be present only on a `running` slot, and is the `phase` of the
most recent `box` record its child reported (`initial`, `fix-pass-N`,
`conflict-resolve`, `recover`; see `box` in **Event stream**, below). Each
later `box` record replaces it. It is absent before the child's first
`box` record and on any other phase, and never carries to the next
child. It is additive and omitted when empty, so `schema` does not bump.
`model` and `model_role` can be present only on a `running` slot, and are the
exact model id and optional role of the latest `model` record its child
reported (see `model` in **Event stream**, below). Each later `model` record
replaces them, and each new `box` record clears them. They are absent before
the child's first `model` record and on any other phase, and never carry to the
next child. The opencode driver never reports a `model_role`. They are
additive and omitted when empty, so `schema` does not bump.
`ci_wait` and `pr_url` can be present only on a `running` slot while its
child waits on its PR's CI, and are set by the child's latest `ci_wait`
report record (see **Event stream**, below): the initial green wait, the
wait after each fix pass, and a merge-gate re-wait after a force-push. A
merge retry blocked by checks stays inside the wait the green gate already
reported, so it sends no record of its own: the earlier `ci_wait` is never
cleared before that point.
`pr_url` names that PR. `ci_run_url` names the CI run (the GitHub Actions run
of the PR's head commit) and is set from the same record's `run_url`, so it
appears only on a `github` Code Forge and only once the PR's checks register;
each new wait starts without it, and a `forgejo` slot never shows it. The
next `box` record or the `settled` record clears all three, and they never
carry to the next child, though an in-place restart (`--restart-in-place`,
see **Restart in place**) keeps them on an inherited slot. Only a Code Forge
with PRs (`github`, `forgejo`) enters a CI wait, so a `git` or `local` slot
never shows them. They are additive and omitted when empty, so `schema` does
not bump.
`image_build_since` can be present only on a `running` slot while its child
builds or realises its Box image, and is when the child's latest
`image_build` record with `state` `started` arrived (RFC3339 UTC; see
**Event stream**, below). The matching `finished` record, the next `box`
record, the `settled` record, or the child exiting (the slot leaves
`running`) clears it, and it never carries to the next child. It is
additive and omitted when empty, so `schema` does not bump.
`phase` is the slot's own position in its iteration,
one of five values: `idle` (parked, holding nothing), `awaiting_window`
(parked because the Awake window is shut), `resolving` (fetching the
tip, or evaluating the daemon's own self-build), `running` (a child in
flight), or `backing_off` (sleeping out a failure backoff). A slot that
has stopped for good — the pool is halting, and this slot's goroutine has
already returned — reads `idle` as well: it holds nothing, so it must not
read as engaged while a sibling drains its own child. `busy` is
exactly `phase == "running"` and nothing more — a reader that only knows
`busy` sees what it always saw. `since` (RFC3339 UTC, always present) is
when the slot entered its current `phase`: it moves when the phase
changes and is kept across publishes that leave the phase alone, so it
reads as time in phase, not time since the last write. A `running`
slot also carries `child_start`, the exact `time` string of its child's
`child_start` event, and `child_start_n`, how many earlier
`child_start`s on that slot share that string (omitted when 0) —
together the Dashboard's `at`/`n` key for the running Dispatch (see
**Dispatch drill-in** under [Dashboard](#dashboard)). Both are absent
on any other phase, and from a daemon that predates them. The `jam` alarm
(see `jam` in **Event stream**, below) fires only when every *sibling* slot is `idle`,
`awaiting_window`, `resolving` (it holds no claim yet, issue #3735), or
`backing_off` (it holds nothing it could release, issue #4205); only a
sibling that is `running` suppresses it — except one whose child is a
butler Chore, which never does (issue #3922). The issues arrive
live, appended (once per new issue) via `ChildRequest.OnRecord` as each
`box` record is read off
the report pipe (`pool.noteRecord`, see **Event stream** below) — there is
no post-exit carrier at all any more, so what a slot's status shows is
always what it currently has, never a stale replay of what it once had.
Per-kind,
`checks[]` carries each configured kind's `nextCheck` (RFC3339, empty
when the kind is runnable now) and `jammed` (true when this kind's last
check found open issues none of which were dispatchable, and it is still
gated on that result) — this is what makes the pool-level `jammed` state
above recoverable down to the specific kind, rather than only "some kind
is jammed", so "nothing is happening" reads as legible rather than
alarming. A shut Awake window pushes every kind's
`nextCheck` out to the instant the window reopens, whatever that kind's
own backoff says — no slot starts a child until the window is open
again — so an `asleep` daemon says when it will next look rather than
reading as runnable now. In the degraded case where `Window.Until`'s
zone-period walk exhausts its horizon without finding an opening (see the
`state` table's `asleep` and `working` rows above), that instant is only
the walk's 8-day re-check, not a real reopening — `reason` on the
top-level status is how a reader tells the two apart, whether the pool
is otherwise `asleep` or still `working` out a child started before the
window shut.

A probed kind (one with a Demand probe interval, ADR 0059) also carries
`ready` (the last probe's count of labelled candidates — open issues
carrying the kind's dispatchable label, whose blockers may not have
cleared, so advisory rather than a promise of dispatchable work; `0` is
present, not elided), `probed_at` and `next_probe` (RFC3339) once
probed — absent from a child's exit 0 or 4, or a child's claim, until
the re-probe lands, and always absent for an exit-driven kind.
A child-reported kind (the butler) carries `next_due` instead: the
RFC3339 instant its last not-due child said its next Chore is due, or
`on_tip_move` when only a moved branch tip lifts it (then `nextCheck` is
empty, since no instant ends the wait); `next_due_on_tip_move: true` rides
alongside an instant when a moved tip would also lift it early. It is
absent until a child has reported, and again once a later child has run.
`jam_until` (RFC3339) appears only while a jam gate is live, and on a
probed kind `ready_at_jam` is the `ready` count that jam froze (absent
until the first probe after a jam that followed an unconfirmed claim or
empty child). A paused kind's `nextCheck` is the end of its tracker's
rate-limit pause or later. The top-level `trackers` array has one entry
per distinct tracker the probed kinds count against, in configured kind
order: `tracker` (its name) and `rate_limited_until` (RFC3339 UTC),
present only while a rate-limit pause holds. The top-level `repo_url` is the
Target repo's web URL, derived from `ISSUE_TRACKER` (not `CODE_FORGE`)
because it feeds issue links: `https://<GH_HOST>/<REPO_SLUG>` for `github`
(`GH_HOST` defaults to `github.com`),
`<FORGEJO_BASE_URL>/<REPO_SLUG>` (trailing slash trimmed) for `forgejo`. It
is omitted for `local`, `jira`, or an empty `REPO_SLUG`. It is additive, so
`schema` does not bump (issue #4718). The top-level `self_update` object
reports the latest daemon self-update prebuild (**Self-change halt**
below): `phase` is `building` while the background prebuild runs, `built`
once it has passed its smoke test (the pool is halting), or `blocked` after
a failure; `revision` is the tip it was made at, and `reason` is the
failure, present only when `phase` is `blocked`. Under the in-place
restart (ADR 0063), a passed build shows `waiting` instead while the pool
starts no child and waits for a clean moment, then `restarting` once it
has handed its running children off; any halt while `waiting` (an
operator stop, a child's halting exit, ...) cancels the handoff and
returns the phase to `built`, and the pool then drains as for any halt.
`since` is the RFC3339 UTC time the daemon entered the current phase: it
holds across re-publishes within a phase and moves with every phase
change, a halt's return from `waiting` to `built` included; a phase
restored at startup (`blocked` after a handoff rollback or exec failure)
is stamped with the new process's start time. It is
additive, so a status file from an older daemon omits it.
The object is absent until a fetched tip's daemon build first differs
from the running one. A
`blocked` entry clears once a resolved tip's self path matches the running
build again. After a rollback it starts `blocked` at the refused revision
(`rolled-back` is an event phase only, never a status phase). It is
additive too, so `schema` does not bump (issues #5012, #5014).

**Reservation.** `RESEARCH_RESERVATION` (default 1) is the count of
running research children below which a starting slot tries research before
work (`Schedule.Decide`, `cmd/launcher/internal/daemon/schedule.go`). It is
an ordering preference, not a held seat: it never preempts a running child,
and a slot whose research cannot start (nothing queued, rate-limit paused,
jam-gated, or its Start budget spent) is offered to work instead; a stale
research count is re-probed first. Either kind bursts into the whole pool
the instant the other has backed off into an empty result — a slot never
sits idle waiting for work that isn't there. 0 is work-first, with
research only on the leftovers; a value equal to `MAX_PARALLEL` is
research-first. The reservation binds only while both kinds have work; the
moment one runs dry every slot is free to fill itself from the other. The
preference comes from a live count of the research children currently
running, re-evaluated each time a slot starts: while that count is below
the reservation the starting slot prefers research, otherwise work. No slot
is reserved for research, so the running research count recovers on
whichever slot turns over next rather than only when one fixed slot does
(issue #3582) — a long work child on such a slot would otherwise keep
research below the reservation for its whole run. The kind is chosen in the
same lock hold that marks the slot running, so two slots starting at once
can never both read the same count and both pick research for the last
place below the reservation, and nothing is claimed earlier, so a start
abandoned before its child launches leaves nothing to clean up. Only
running children count: research children that exit early (a run of
exit-4 Continues, say) never lift the count, so research can take every
turnover while work still has queued work. The knob is inert when the daemon's positional verb already
restricts it to one kind (there is nothing to reserve research children
*from*); a value above `MAX_PARALLEL` fails
daemon startup the same way a non-positive `MAX_PARALLEL` does. At
`MAX_PARALLEL=1` the default of 1 makes a dual-kind daemon research-first —
its one slot always prefers research when research has work — so an
operator who wants that single slot work-first instead sets
`RESEARCH_RESERVATION=0`. Like the idle-backoff and breaker defaults below,
1 is a defensible first cut, not a tuned final answer — issue #3541 put the
final value out of scope, and it expects a real unattended run to argue
with it.

**First tier.** `recover` sits ahead of the research/work preference above:
a starting slot tries it before every other kind, on every slot
(`slotOrder`, `dispatchkind.PriorityFirst`, issue #4656). Stranded finished
work lands before a new Box starts, so it rebases onto as little new main as
possible. Its Demand comes from the host outbox, not a tracker
(`dispatchkind.DemandHostOutbox`, issue #4657): every 20s
(`DAEMON_PROBE_INTERVAL` overrides it) the daemon counts the outbox bundles
whose give-up has not posted and that are either at `MAX_RECOVER_ATTEMPTS` or
out of their `TRANSIENT_BACKOFF_SECS` backoff, reading only the host
filesystem, so an idle slot no longer starts a `recover` child just to learn
there is nothing to do. A bundle whose issue a daemon child is running right
now (a work run still settling or watching CI, or a `recover` child already
on it) is left out of the count and of the bundle identities below, so a
healthy run never draws a `recover` child, and the bundle counts and is named
again at the next outbox probe after that child
finishes, so a `recover` child starts within one probe interval rather than
waiting out backoff an earlier empty child left (issue #4706). The daemon does
not probe the host claim, so a launcher run by hand from the same directory
is still counted, and its `recover` child skips the claimed issue. The count
is an upper bound: the child still checks
the label, the self-report and any open PR after it takes the host claim,
and may exit 2, which records Ready 0 like any probed kind's empty child. A
counted bundle can still be one the child declines (a green PR waiting on a
`MERGE_MODE=manual` merge, a run still settling, a missing self-report or
one that is not ready, a ready from a review-loop pass other than the land
pass), so an exit 2 against a nonzero count backs `recover` off, doubling from
`DAEMON_IDLE_FLOOR` toward `DAEMON_IDLE_CAP`, and a bundle the
backoff has not seen lifts it at once: a rise in the count, or a new
bundle (named by outbox key and bundle hash) replacing one that left,
even when the count holds (issue #4705). A bundle whose give-up comment
has not posted stays counted, so the comment is retried; one whose issue
lost the failed label, or whose self-report is not success, never posts
it and stays counted, which the `DAEMON_IDLE_CAP` backoff bounds to
about one child per cap.
`recover` counts against `ISSUE_TRACKER`'s rate-limit pause like every probed
kind: its count never calls the tracker, but each child it starts does.

**Idle tier.** The butler sits outside the research/work preference above:
while fewer than `RESEARCH_RESERVATION` research children are running, a
starting slot tries research then work, otherwise work then research, and
the butler last either way (`slotOrder`, `dispatchkind.PriorityIdle`, ADR
0056, issue #3878) — so it fills a slot only once both dispatch and research
have just reported no work. A butler child
already running is never preempted when dispatch or research work shows up:
the Awake window rule only ever gates *starting* a child, never stopping one,
so a Chore in progress runs to completion even if the queue fills mid-run.
The butler waits on its own timer, independent of the other two kinds': a
butler check that finds no Chore due parks the kind until the `next_due` the
child reported (**Child-reported due**, below), or, when it reports none, on
its own growing idle backoff as dispatch and research do (the per-kind idle
backoff described below). Nothing here limits the butler to one slot at a time:
once dispatch and research have both backed off, every free slot may pick
the butler at once, and whichever loses the Chore claim race just reports no
work (exit 2) with no `not_due` record, which steps the butler's fallback idle
backoff.

**Cross-family discovery.** Running both kinds off one pool means the same
issue can legitimately be dispatchable and researchable at once — the two
label families are independent and, per `CLAUDE.md`'s "Research label
lifecycle" section, may both sit on one issue at once. Left alone, that
would let a researcher and a worker land on the
same issue at the same time, the researcher writing enrichment for a
worker that's already running. Each kind's own discovery query
(`queryOpenIssues`, `cmd/launcher/main.go`) skips a discovered issue that
already carries the *other* family's in-progress label, so a slot never
picks up work the other family has already claimed. This is a
discovery-time scheduling preference, not a new claim rule — the
claim-time invariant that the two label families never interact is
unchanged, and an explicitly claimed `ISSUE_NUMBER` still runs regardless
of what the other family's label says, exactly as it did before this
ticket. The filter is tracker-derived: it reads the labels the tracker
already returned with each issue rather than adding a query qualifier, so
in-progress work started by CI or a human is just as
visible to it as work this daemon started itself, and an operator who has
never created the research labels pays nothing for the check — an absent
label is a label no issue carries, so the filter is a silent no-op. A
skipped issue is not silent to the operator, though: every run mode
(one-shot, continuous, and `spindrift preview`) names each one as `==> #N
held by <label> — skipped` (a continuous run once per run, never again on
a refill poll), and a run whose open issues are all held ends with
`no dispatchable '<label>' issues — #N held by <label>.` rather than the
plain empty-queue line, still exit 2.

`DAEMON_APP` (default `.#`) is the flake app attribute the daemon
re-invokes for each child — see the `DAEMON_APP` row in [Advanced
tuning](#advanced-tuning). `DAEMON_SELF_APP` (default `.#daemon`) is its
sibling: the flake app attribute of the daemon itself, evaluated against
each fetched tip to notice its own build changed — see the
`DAEMON_SELF_APP` row in the same table and **Self-change halt** below.

Each child's exit code is interpreted the same way `spindrift`'s own exit
codes are (see the [exit-code table](#dispatch-exit-codes) in Dispatch exit
codes above, which this table's meanings link back to) — but the daemon's
*action* on each code is its own. The wait below is no longer a fixed
interval. Which of three policies applies is per kind: a kind whose tracker
reports **Demand** is scheduled from that count (below); the butler is
scheduled from the `next_due` its own child reports (**Child-reported
due**, below); any other kind — a tracker kind whose knobs the daemon
can't read (below) — is exit-driven, and its wait is an idle backoff, one
per configured Dispatch kind (`kindBackoff`,
`cmd/launcher/internal/daemon/backoff.go`) rather than one pool-wide timer
(issue #3541 split it: an empty work queue must not slow research down,
and vice versa, so each kind's own no-work streak — and the growing wait
it earns — lives and resets independently of the other's). Within a kind
the streak is still pool-wide, not per slot: any slot's no-work result
against a kind counts against that kind's one timer, the same shape as the
breaker below. No-work results from children that all started under the
same gate count once, not once per slot: when several slots drain a
kind's queue together, the first result gates the kind, and the rest,
while that gate is still live, leave its backoff and deadline as they
are (issue #4618). The first no-work check against a kind waits `IdleFloor`
(`DAEMON_IDLE_FLOOR`, default 5 minutes, see
[Advanced tuning](#advanced-tuning)); each further *consecutive* no-work
check against that same kind doubles the wait, capped at `IdleCap`
(`DAEMON_IDLE_CAP`, default 30 minutes) — 5m → 10m → 20m → 30m, which takes
a drought from 12 checks an hour down to 2, at the price of waiting out at
most that half hour before the next check notices work that arrived just
after a capped wait began. The quantity each kind's backoff bounds is that
kind's own rate-limit spend against the forge, since an idle check still
costs a fetch, an evaluation, a bootstrap and a discovery query to learn
"nothing to do" again. A check that answers something else — exit 0 or
exit 4, below — resets that kind's wait back to `IdleFloor`, on the theory
that a check finding real work is evidence that kind's drought is over; the
other kind's own timer, if any, is untouched.

**Demand** (ADR 0059, which supersedes this exit-driven backoff for the
kinds it covers) replaces "start a child to find out the queue is empty"
with a cheap tracker-side count. A probed kind carries a flat probe interval
(`ISSUE_TRACKER=local`: 20s, a scan of the queue directory;
`ISSUE_TRACKER=forgejo`: 3m, one small request; `github`: 60s, one
conditional request; `jira`: 5m, one zero-row search or approximate count;
`DAEMON_PROBE_INTERVAL` overrides it for every tracker when set, blank keeps
the per-tracker defaults, and a bad value fails start-up). The Forgejo probe
asks for a one-item issue page filtered by the dispatch label and reads the
total from the `X-Total-Count` header; Codeberg sends no `ETag` or `Last-Modified`, so
it is not a conditional request. A dispatch label the repo does not define
counts zero, since Forgejo would otherwise drop the unresolved filter and
return every open issue. The daemon reads `FORGEJO_BASE_URL`, `REPO_SLUG`
and `FORGEJO_TOKEN` the way a child does, but a token supplied only through
its `-file` or `-cmd` form is invisible to it, which leaves the kind
exit-driven. A free slot with the Awake window open probes inline,
before it starts anything: the count is how many items of that kind are
startable, a kind is probed once however many slots find it stale at the
same moment (the rest wait for that answer), and a kind with Ready above 0
is started like a kind with an open gate, within its start budget
(below). A kind probed empty is simply re-probed one interval later — a
flat wait, no exponential backoff — and a child's exit 2 on a probed
kind records Ready 0 and re-probes after one interval likewise; exit 0
or 4 makes the count stale, so the next decision re-probes rather than trusting a count the child just consumed from. The
exit-3 jam gate is the one backoff a probed kind keeps: `DAEMON_IDLE_FLOOR`
doubling to `DAEMON_IDLE_CAP`, lifted early when the tip moves, exactly as
for an exit-driven kind. A jammed probed kind also keeps probing on its
interval — one Demand call per interval for the whole jam, each error
counting toward the breaker like any other probe's — and a probe
counting more than `ready_at_jam` lifts the jam early too
(`demand_rose`): someone labelled more work, which may not be blocked
like the work the jam saw. An equal or falling count never lifts it — a
claim elsewhere shrinks the queue without making anything dispatchable —
and neither does a changed candidate set at the same count (except
`recover`, which lifts on a bundle its backoff has not seen), a probe a
claim overtook in flight, the first probe after a jam that followed an
unconfirmed claim or empty child (it sets the baseline instead), or a probe
landing after the jam already ended. A parked slot wakes at the earlier of the
next probe and the jam's end. The count is advisory: children still discover
and claim for themselves, so a stale or wrong count costs an empty child or a
delayed start, never a wrong claim. A probe refused by the tracker's rate limit
(`forge.ErrRateLimit`, a `*forge.RateLimitError`) is not a failure: it pauses
probes and child starts for every kind on that tracker (work and research
share `ISSUE_TRACKER` today) until the reset the tracker reported (GitHub:
`Retry-After`, else `X-RateLimit-Reset` once `X-RateLimit-Remaining` is 0,
capped at one hour (`maxRateLimitWait`)), or
four probe intervals when none was reported or it has already passed. It never
counts toward the breaker and never sleeps `DAEMON_FAILURE_BACKOFF`; the slot
parks until the pause ends (a parked slot's deadline includes the rate-limit
end), then the kinds re-probe. A child started into an empty bucket would only
fail bootstrap and turn a polite wait into a breaker strike, and the daemon
shares its `GH_TOKEN` bucket with its children (ADR 0059). Every other probe
error backs off and counts toward the breaker below (`reason` `demand: ...`),
like a tip-fetch failure.
`demand_appeared` and `demand_drained` (events table below) report a kind's
Ready crossing zero, `demand_rose` a rising count (or a new `recover`
bundle) lifting a jam, and `probe_rate_limited`, `probe_failed` and
`probe_resumed` the probe outcome changing; `ready`, `probed_at`,
`next_probe`, `jam_until` and `ready_at_jam` on each status `checks[]`
entry, and `rate_limited_until` on each `trackers` entry, show the state.

The GitHub probe is usually one conditional request: `gh api` for the first
100 open issues carrying the kind's dispatch label, sorted by last update,
with `If-None-Match` set to the ETag of the previous answer. An unchanged
queue answers 304, which does not count against the primary rate limit, and
the cached count is reused; sorting by last update keeps a relabelled old
issue inside that first page. The endpoint lists labelled PRs too. When they
leave a full first page with fewer than 100 issues, the probe reads up to
four further pages unconditionally and sums the issues, clamped to 100. Page
1's ETag does not cover those pages, so a change there is seen once page 1
changes (issue #4596). Past five pages the probe under-counts: a label
with 500 or more leading PRs can read as 0. The daemon runs `gh` in its own
environment, so it needs `GH_TOKEN` (or a `gh` login) of its own; when
`GH_TOKEN_REFRESH_FILE` is set the github row reads that file at each use, as
a child does, so an expired App token does not fail every probe into the
breaker. A blank `REPO_SLUG` leaves every tracker-probed kind exit-driven,
while a `LABEL`, `ISSUE_TRACKER`, or `LOCAL_ISSUES_DIR` set in neither the
document nor the environment takes its schema default (`ready-for-agent`,
`github`, `.spindrift/issues`), as in a child. Because a 304 can repeat a
count a child has already consumed, a probe that counted work followed by a child
exiting 2 makes the next probe of that kind skip the cache and read fresh.

When `ISSUE_TRACKER` is a Connector-routed backend (github today), the
probe reads through that Connector, so the daemon chooses the row's credential
source at start-up and holds it in the Connector runtime, not in its
environment: `<ENV>_CMD` ahead of the plain variable, and the `SECRET_CMD`
template (read from the daemon's environment) when neither is set, as in the
launcher. For github the credential is `GH_TOKEN` (`GH_TOKEN_CMD`), the one the
`gh` probe above already uses. It does
so only when an enabled kind probes the tracker; a row for another
backend never runs its command. With no source set, or a command
that fails, the daemon refuses to start, naming the variable, its `_CMD` form,
and `SECRET_CMD`. A command-sourced credential is re-run every 30
minutes in place, and a failed re-run keeps the previous value and logs a line
naming the variable. That keeps a GitHub App installation token inside its hour
only if the command mints a fresh token per call: a command that reads a cached
token, such as a file a refresher rewrites every 45 minutes, can hand over one
already 45 minutes old; `GH_TOKEN_REFRESH_FILE` is the better source for
github. Configure one source: a daemon given both `GH_TOKEN_CMD` and
`GH_TOKEN_REFRESH_FILE` uses the command's value only until the file's first
good read, after which the file wins. A plain variable is captured once at
startup and never refreshed, so the operator owns its lifetime; the exception
is the github `GH_TOKEN_REFRESH_FILE`, which when set is read at each use and
wins once readable.

The Jira probe reads a count without fetching any issue, and its mode
follows `JIRA_DEPLOYMENT`. With `cloud` (the default) it is one
`POST /rest/api/3/search/approximate-count`, because Cloud retired
`/rest/api/2/search` (CHANGE-2046). With `server` (Jira
Server/Data Center) it is one JQL search with `maxResults=0`, reading the
response's `total`. The Cloud count is approximate and can lag recent
updates, which is acceptable because a started child lists the issues
itself. The JQL is the one the child's dispatch listing uses — project,
the statuses `JIRA_STATUS_MAPPING` maps to dispatchable or the dispatch
label, and a status category that is not Done — so the count matches what
a child would find. Jira offers no conditional request, hence the longer
5m default. The daemon reads
`JIRA_BASE_URL`, `JIRA_PROJECT_KEY`, `JIRA_TOKEN`, `JIRA_EMAIL` and
`JIRA_STATUS_MAPPING` the way a child does, but a token supplied only
through its `-file` or `-cmd` form is invisible to it, and a missing base
URL, project key or token, or a malformed mapping, leaves the kind
exit-driven. The count itself is the jira Connector's `tracker.count`,
authorized with `JIRA_TOKEN` and `JIRA_EMAIL`.

Whenever a tracker-probed kind is left exit-driven this way — an unknown
`ISSUE_TRACKER`, a missing knob, or a tracker with no Demand adapter — the
daemon says so once at startup: one stderr line naming the kind and the
missing knob (never a token or secret value; a set `FORGEJO_TOKEN_CMD` or
`JIRA_TOKEN_CMD` gets a hint that the daemon reads only the plain token), and
a `demand_source_missing` event (see **Event stream** below).

**Child-reported due.** The butler has no tracker queue to count, so the
daemon asks the butler itself, and never reads the Ledger. It starts one
butler child after start-up. When every Chore is not due, that child exits
2 after writing one `not_due` record per Chore on the report pipe (see
[Butler](#butler)); the daemon parks the kind until the earliest
`next_due` among them, then starts the next child. A record saying
`on_tip_move` parks the kind until the branch tip moves: while waiting on
a tip move the parked slot polls the tip every `DAEMON_IDLE_FLOOR`, as for
a jam, and `tip_moved` can name the butler among its lifted kinds. A child
that sweeps (exit 0) clears what was learned, so the next child
reports afresh. An exit 2 with no `not_due` record falls back to the
exit-driven backoff, `DAEMON_IDLE_FLOOR` doubling to `DAEMON_IDLE_CAP`.
The status `checks[]` entry shows the answer as `next_due`.

**Start budget.** A probed kind is started only while its Ready count
exceeds the slots *starting* it — slots running a child of that
kind that has not yet reported its claim (a `box` record naming a new
key). One queued issue therefore starts one child however many slots are
free, and three queued issues with two free slots start two; dispatch
and research still share the discovery baton, so they start one after
another, each once the previous child claims. A slot out of budget
parks until the kind's next probe, so a starting child that crashes
before it claims leaves its siblings idle for up to one probe interval
while its item is still queued. A child's claim releases its share of
the budget, lowers the kind's count by one and makes it stale, so the
kind's next start re-probes first; a probe already in flight when the
claim lands does not count as fresh. The budget applies across tiers,
and `RESEARCH_RESERVATION`'s running count still includes research
children that are starting. An exit-driven kind (an unprobed tracker) and
the butler have no count and so no budget. See ADR 0059 and the glossary's
**Start budget** (`CONTEXT.md`).

Because the wait is now per kind, a `Wait` outcome (exit 2 or 3) no
longer sleeps the slot in place: the slot records the no-work result
against the kind it just ran and immediately loops back to the top, where
it tries the next kind in its preference order (**Reservation**/**Idle
tier** above) at once if that kind is still runnable — an empty work queue
does not idle a slot that could be running research, and an empty work-and-
research pair does not idle a slot the butler could still fill. Only once
every configured kind is gated does the pool
actually sleep, and then for the shortest of the gated kinds' remaining
waits — a probed kind's next probe, a jam gate's end, the butler's reported `next_due`, or an exit-driven
kind's backoff end. That park is wakeable: when one slot makes a kind
startable that was not before, every parked slot wakes at once and
re-decides, so a fresh backlog fills all free slots instead of being
drained by the one slot that found it. Four things do that: a probe
finds Ready above 0; a probe refreshes (or a failed probe revives) a
stale count above 0 on a kind with no jam gate; an exit-driven kind's
child exits 0 or 4 and lifts that kind's backoff; and a moved tip lifts
a jam on a kind whose count is above 0 and still fresh, or the butler's wait on `on_tip_move`. Only that growth
in the set of startable kinds wakes anyone: a child exiting 2 or 3, a
count dropping to zero, or any other slot changing phase leaves parked
siblings asleep until their own deadline. A daemon restricted to one kind
by its positional verb never sees this switch: with one kind configured,
a `Wait` outcome always finds every configured kind gated, so it
degenerates to the old single-timer in-place wait.

| exit | meaning | daemon action |
|------|---------|----------------|
| 0    | dispatched work | go again at once; resets this kind's idle backoff to `IdleFloor` (every other configured kind's timer is untouched). A probed kind's Demand count becomes stale, so the next decision re-probes it |
| 2    | queue empty | record it against this kind's own backoff (emit `idle`) — for a probed kind, Ready 0 and a re-probe after one probe interval rather than a growing backoff; for the butler, the earliest `next_due` its `not_due` records report (or a wait on a moved tip), falling back to the growing backoff when it reports none — then loop back around: switch to the next configured kind in preference order at once if it is still runnable, or sleep — via the shared `idleSleep` — only if every kind is now gated. A queue-empty gate is never itself polled mid-wait: a merge cannot create work in an empty queue, so polling for one would only spend a query for nothing |
| 3    | none dispatchable | with any sibling slot `running` — something that could still release an issue this read found blocked — routine: record it against this kind's backoff (emit `idle`) the same as exit 2 (for a probed kind this is the jam gate, `IdleFloor` doubling to `IdleCap`, not a flat probe interval; a probe counting above `ready_at_jam` lifts it early, emitting `demand_rose`). Exception: a `running` sibling whose child is a butler Chore doesn't count, since a butler run never releases an issue a dispatch/research read found blocked or overlap-deferred, promoted findings (#3880) included; a `running` research sibling still counts, since its verdict can close a blocker by rejecting the issue. A `resolving` sibling holds no claim yet, so it never counts (issue #3735). A `backing_off` sibling holds nothing it could release either — its child already exited, or it failed before taking a claim — so it never counts (issue #4205). Only once no sibling counts — `idle`, `awaiting_window` and `backing_off` siblings never do — is it recorded as a jam instead (emit `jam`), same routing (a single-slot daemon has no siblings at all and so reports every exit 3 as a jam). Either way the slot switches to the next configured kind in preference order at once if that kind is still runnable; only once every kind is gated, *and* at least one of them is jammed, does the shared `idleSleep` sleep in `IdleFloor`-sized slices, since a merge here *can* unblock the jam — there is no separate poll: the slot sleeps one slice, and the next round's own resolution, made before it picks a kind, is what finds out, so a jammed wait costs one fetch per slice, not one for a poll and another for the round it unblocks. The first no-work wait for a kind is exactly one `IdleFloor` slice and so still resolves nothing extra, with the next round's own resolution asked for only once that kind's backoff has grown past the floor; if that resolution reports the tip moved (`Tip.Moved`), the slot resets *every currently-jammed kind's* backoff to `IdleFloor` (the observed change is evidence for all of them, not just the kind this slot was running), and goes again at once instead of riding out the rest of the wait. That reset is a pool-level effect, recorded by at most one `tip_moved` pool-wide rather than one per slot, so this slot may be released by a sibling's reset without emitting `tip_moved` itself (see `tip_moved`'s row below). A mid-wait resolution that fails is treated as no change observed — it never feeds the breaker, since the iteration's own post-`Decide` resolution is what reports a broken fetch |
| 4    | image stale | go again at once — every child is born from a freshly resolved revision, so the next iteration's pin is the rebuild; resets this kind's idle backoff to `IdleFloor` (every other configured kind's timer is untouched); a probed kind's Demand count becomes stale, as for exit 0 |
| 5    | host-tainted | halt the pool |
| 6    | config-invalid | halt the pool |
| 7    | signalled stop | halt the pool once the operator's Stop latch is already closed; while Stop is still open, an unrecognised operator-external signal instead backs this slot off (see **Failures** below) |
| anything else | unrecognised (an unclassified exit code, a `StartChild`/`Wait` seam error, or a `ResolveTip` error — a fetch failure or a self-build evaluation failure, carrying different reasons — all land here) | back this slot off alone for `FailureBackoff` and refill it — see **Failures** below |

**Failures.** An unclassified failure — an exit code `Interpret`
(`cmd/launcher/internal/daemon/outcome.go`) doesn't recognise, a
`StartChild`/`Wait` seam error, or a `ResolveTip` error (a fetch
failure, or a self-build evaluation failure — see **Self-change halt**
below; the two carry different reasons, and it's the self-build one's halt
class that decides the exit code if the breaker trips on it) — no longer
halts the pool by itself: the failing slot backs off for
`DAEMON_FAILURE_BACKOFF` (default 1 minute, see [Advanced
tuning](#advanced-tuning)) and refills itself, and the sibling slots never
notice. A `StartChild`/`Wait` seam error, an unrecognised exit code, or
exit 7 while Stop was still open — every one of these reaching
`backoffOrHalt` (`cmd/launcher/internal/daemon/pool.go`) — is carved out
first and never counted at all once the operator's Stop latch was already
closed when it landed (issue #3595, now by construction): it is an
ordinary shutdown, not evidence of a systemic fault, so it can no longer
trip the breaker and turn a clean operator stop into a non-zero exit. That
alone would burn every slot on a fault no retry clears, so these
failures are also counted pool-wide by a circuit breaker
(`cmd/launcher/internal/daemon/breaker.go`): `DAEMON_BREAKER_THRESHOLD`
(default 5) of them within a trailing `DAEMON_BREAKER_WINDOW` (default 15
minutes, see [Advanced tuning](#advanced-tuning)) halts the whole daemon and
emits a `breaker_trip` event, on the theory that a systemic fault (an expired
token, a forge outage) fails every slot's child immediately. At the default 3
slots that crosses the threshold within about one backoff; at
`MAX_PARALLEL=1` the count is one slot's own retries, so it crosses after
four backoffs instead — slower, but still well inside the window, because a
lone slot that keeps failing has no sibling doing useful work for a spared
breaker to protect. All three defaults are a defensible first cut, not a
tuned answer — revisiting them is now a settings change, not a code change.
The halt-mapped exits 5 and 6 are untouched by the breaker: a tainted host
and an invalid config still halt the pool at once, since no retry clears
either. Exit 7 only joins them once the operator's Stop latch is already
closed — the operator's own request; while Stop is still open, exit 7 is
the unclassified failure above instead, and backs its own slot off rather
than halting anything.

**Self-change halt.** At each slot's iteration boundary — after that
iteration's own resolution finds the tip, before any child is launched —
the daemon evaluates its own app attribute at that revision and compares the
resulting program store path against its own, a field comparison in `runSlot`
(`cmd/launcher/internal/daemon/loop.go`) against the self-path `ResolveTip`
already returned. This is always the daemon's own `BASE_BRANCH` tip, never a
`--feature-branch` target (**Feature branch** above), so a feature-branch
merge alone never trips the halt. The evaluation is memoised by revision,
so one `nix eval` covers a given tip however many slots ask about it,
and a new tip is what triggers a fresh evaluation. A failed evaluation is
never memoised — the memo is left untouched so it can't serve a later
caller at that same revision a path it never actually got. The attribute is
`DAEMON_SELF_APP` (default `.#daemon`), the daemon's own app, distinct from
`DAEMON_APP`, the child Dispatch app the slot is about to launch — see
the `DAEMON_APP` note above. A Consumer that re-exports the daemon under
a different top-level name must set it to match; spindrift's own bwrap
harness does exactly that (`.#dogfood-bwrap-daemon`, `nix/fixtures.nix`),
and without it the check would evaluate a different harness's daemon
entirely and report a permanent, spurious change on every iteration.

The evaluation is `nix eval --raw
git+file://<checkout>?rev=<tip>&allRefs=1#apps.<system>.<attr>.program`
(`SelfCommand`, `cmd/launcher/internal/daemon/command.go`) — the same
pinned flakeref shape every child gets, with the attribute path spelled out
in full because `nix eval`'s own fragment resolution searches
`packages`/`legacyPackages`, not `apps`. The daemon's own path comes from
`SPINDRIFT_DAEMON_PROGRAM`, an env var the generated wrapper
(`lib/mkHarness.nix`'s `daemonWrapper`) exports from its own `$0` at
runtime — a derivation cannot interpolate its own store path into its own
build text. A daemon started any other way (`go run` during development,
say) cannot know its own build, so rather than guess, the check disables
itself and says so on stderr.

On a mismatch the daemon first prebuilds the new build (issue #5012, [ADR
0063](adr/0063-the-daemon-prebuilds-its-successor-and-can-restart-in-place-keeping-its-children.md));
only a build that passes its smoke test halts the pool. The prebuild runs
in the background, owned by the pool rather than by any slot: the slot that
first sees a revision whose self path differs starts it and carries on, and
every slot, even with `MAX_PARALLEL=1`, keeps starting children on the
running build meanwhile. It is single-flight. A slot that sees a newer tip
while a build is building or built starts no second one and never halts on
the newer, unbuilt path. The prebuild
(`Prebuild`, `cmd/launcher/daemon/runner.go`) is four steps. It runs `nix
eval` of the wrapper's derivation, taken from the context of the program
string. It runs `nix build` of that derivation with a GC root at
`spindrift-daemon.next` in the checkout's git dir, beside the status,
events, and lock files (each prebuild overwrites it; a second root,
`spindrift-daemon.current`, is described under **Restart in place**). It
checks that the built output holds the evaluated self path. Then it runs
the new self path
with the daemon's own arguments minus the wrapper's `--input` pair, plus
`--check-only` (**Check only** above), under the daemon's environment and
working directory, so the new build's own wrapper supplies the input
document it will actually run with. `nix eval` and `nix build` together are
bounded by a 60-minute timeout (`prebuildBuildTimeout`); a timeout there is
a block whose reason is prefixed `build: ` and says it timed out. The smoke
test has its own 2-minute timeout (`prebuildSmokeTimeout`); a timeout there
is a `smoke-test: ` block that says the same. A stop is not a timeout.

On success the daemon emits a `self_update` event with phase `built` and
the pool halts on the revision it built, the two landing together: no
child starts after the `built` event. The halt goes through the same
machinery every other halt uses (below): any child already running is
waited out and still gets its `child_finish`, never killed. The halt, its
`self-changed: ...` reason, and exit 10 are as before. The next start (a
systemd restart, say) finds the build already in the store, so it does not
pay a cold rebuild, as long as `BASE_BRANCH` has not moved since the
fetch that resolved the built tip. A tip that moves during the prebuild
(single-flight, above) or during the drain (a halted pool resolves no
tips) leaves the next start to build the newer tip cold, with no
`--check-only` smoke test, unless its daemon self path is the built one
(a docs-only merge, say). A broken newer build then fails at startup
instead. A newer tip that does not compile makes `nix run` exit non-zero,
and an input or startup error exits 1. The drain unit (**Self-update by
choice** below) restarts on both, five times thirty seconds apart, then
parks in `failed`. A preflight refusal, invalid config included, exits
11, which its `RestartPreventExitStatus` keeps down.

**Restart in place.** Started with `--restart-in-place` (issue #5016, ADR
0063), a passing build does not drain. The pool starts no new child and
waits for a clean moment (status `waiting`, then `restarting`), then the
daemon `exec`s the prebuilt build in the same process: the pid, the slots
and every running child carry over. The target must be a clean
`/nix/store` path equal to the self path evaluated at the latest fetched
`BASE_BRANCH` tip, so `--feature-branch` never picks it. The old image
emits no event itself; it sets SIGTERM, SIGINT and SIGHUP to ignored
(that survives the `exec`), records its own path, the target and the
target's revision in the handoff document, and passes the instance lock,
each child's report pipe and the handoff document on inherited
descriptors (the document on the one `--handoff-fd` names, never in the
environment or a file). The new image's first act, before it reads its
input document, runs the preflight or validates config, is to take over
the lock, which is never released, re-attach the children, and only then
restore SIGHUP's default (unless it was already ignored, say under
`nohup`); it latches SIGTERM and SIGINT from the start of its `main` (a
SIGTERM in the instant of Go's own runtime start-up before that can still
kill it), and its stop and abort then reach inherited children exactly as its own. Once
re-attached, the new image records the restart as a `self_update` event
with phase `handoff` (so a failed `exec` leaves none behind). A stop
latched just before the `exec` cancels it and drains instead. A failed
`exec`, or a refused target, keeps the old image running with its
descriptors and signal dispositions restored: it emits `self_update`
phase `blocked` with an `exec: ` reason and carries on as if the prebuild
had failed. A tip that moves during the prebuild can surface this way: the
target is no longer the latest tip's self path, so the `exec` is refused
and the phase is `blocked` at the built revision. The newer tip is then
prebuilt like any other moved tip (below). A stop signal landing inside
the `exec` is dropped, not
delivered to the new image: Go's runtime unblocks those three signals as
it starts, so a pending one would otherwise kill the new image before its
handler exists. The flag is refused at startup, exiting 1, anywhere but
linux amd64/arm64 (for one, a macOS host), where the exec path is not
built.

*Rollback.* A resumed image that refuses to start, because its config
does not validate (including a handoff it cannot take: a handed-off slot
past `MAX_PARALLEL`, or a handed-off kind it no longer runs) or its
startup preflight (`doctor`) fails, does not drain what it inherited.
Once it has re-attached the children it `exec`s back to the previous
build (the handoff's `from_path`, still rooted, below) with the same
lock, children and handoff document, now marked as a rollback. The
build it lands on emits `self_update` phase `rolled-back` instead of
`handoff`, with the refusal as `reason`, and starts with its self-update
blocked at the refused revision (the status file shows `blocked`), so
that revision is not rebuilt until the tip moves. A rolled-back image
never rolls back again. There is no rollback, and the image drains its
inherited children and exits as before (11 for a preflight refusal, 1 for
a config error), when the image is itself a rollback, a stop is latched,
the predecessor wrote handoff document version 1 or 2 (a build from before
rollback existed or before the CI wait was carried, which cannot read the
version-3 document), the previous path is empty or not a clean `/nix/store`
path, or the `exec` fails. A `--handoff-fd` flag with no value, or a
handoff document that cannot be read (a bad descriptor, a document that
does not decode, or a lock that cannot be taken over), is a startup failure
that exits 1 without rolling back; the image has re-attached no child by
then, so it drains none.

*GC roots.* Two roots sit in the checkout's git dir, one fixed name per
role, so they never accumulate. `spindrift-daemon.current` roots the
running build: once an image's startup succeeds it roots its own store
path there (`nix build --out-link`) and deletes `spindrift-daemon.next`,
which by then is itself, a refused build, or stale. A failed rooting only
warns and keeps `.next`. Between a handoff and the successor's successful
start, `.current` is the predecessor (the rollback target) and `.next` the
successor. A forward `exec` is refused, as a blocked self-update with an
`exec: ` reason, unless `.current` holds the running build's store path.

A failure does not halt. A failed build or smoke test (the `reason` is
prefixed `build: ` or `smoke-test: `, with the stderr tail capped at 2000
bytes) leaves the pool running on the old build, emits a `self_update`
event with phase `blocked`, and records the same in the status file's
`self_update` object (**Status file** above). The same revision is not
rebuilt, so a broken merge cannot loop the build; a moved tip, meaning a
new revision whose self path still differs, retries. A `blocked` entry
stays in the status file until such a tip triggers a rebuild, or until a
resolved tip's self path matches the running build again, which clears it.
A build cancelled by a stop records nothing.

**Without `--restart-in-place` it never re-execs itself**: a freshly merged but broken daemon
must not auto-load with nobody awake. The halt carries its own exit code
(below) precisely so an operator who *does* want self-update can compose it
with an ordinary service restart policy and get that behaviour by choice,
not by default: a restart policy that does not exempt exit 10, plus a step
that advances the checkout before each start (the two drain-mode unit
edits are in **Self-update by choice** below, which also says why the
second half is not optional; **Service unit** below has the
exit-code-to-policy mapping) — with the obvious caveat that under that
policy the daemon started next is whatever just merged, so a broken merge
restarts straight into the broken build, which is exactly why this is
opt-in rather than the default. The documented unit takes the other route,
`--restart-in-place` (above), which needs neither edit.

What moves the daemon's build: any change under `cmd/launcher`'s Go
module (`daemonBin`, `lib/harness-core.nix`). Its source is the whole module
tree minus its prompt-assembly goldens, so a test file or one of the
sibling `driver-exec`, `orchestrator` and `quickstart` packages moves it
just as `cmd/launcher/daemon` and
`cmd/launcher/internal/daemon` do. So does a
change to any setting the wrapper bakes in — the run-input document,
prompts/skills, or the agent image/closure the Consumer's settings
resolve to. So does a release version bump
(`.release-please-manifest.json`, which `daemonBin`'s `version` reads):
the binary bakes no version in, but the version reaches `daemonBin`'s
derivation name, and with it its store path. `daemonWrapper`
interpolates `${daemonBin}/bin/daemon` into its own script, so the
wrapper's path — the `$0` it exports as `SPINDRIFT_DAEMON_PROGRAM` —
moves with it. What does not: a commit touching only `docs/` or only
`cmd/launcher/internal/promptassembly/testdata/prompt-assembly-golden/`
(`launcherModuleSrc` excludes that directory; issue #7803).
`daemonBin` builds from a file-set source (`launcherModuleSrc`,
shared with `launcherBin`) rooted at `../cmd/launcher` itself, so
`docs/` sits outside it and it shares `launcherVendorHash` with
`launcherBin`. So `daemonBin`'s store path, and with it
`SPINDRIFT_DAEMON_PROGRAM`, no longer moves on a documentation-only
merge, which used to halt a daemon running under the restart-on-exit-10
policy above for nothing (issue #3621).

Because a release version bump moves the store path, a release commit
is a self-change even when it changes no code (issue #3702). Under
`--restart-in-place` the daemon prebuilds it and restarts into it without
exiting. Without the flag it halts with exit 10 once fetched, under every
restart policy; that halt is expected, not a fault, and the policy only
decides what follows it. Under the drain-mode unit in **Self-update by
choice** below, systemd restarts the daemon and its `ExecStartPre`
advances the checkout first, so it starts straight into the release. Under
the default policy the daemon stays stopped: advance the checkout to the
fetched tip (`git pull --ff-only origin <BASE_BRANCH>`) before restarting
it, or it halts again (**Self-update by choice** below).

An evaluation that *fails* — a broken flake, a network blip reaching `nix
eval` — is not treated as a change: it is the same class of unclassified
iteration-boundary failure as a fetch error (see **Failures** above), so
the slot backs off for `FailureBackoff` (a `backoff` event whose `reason`
is prefixed `self-build:`) and retries from a fresh fetch, and only a
persistent failure reaches the pool-wide breaker. It isn't simply ignored,
because silently swallowing it would leave this safety property off for as
long as the evaluation stays broken.

The daemon *process*'s own exit code is a separate, smaller taxonomy from
the child's table above — worth keeping apart, since both can appear in
the same log:

| exit | meaning |
|------|---------|
| 0    | a clean stop — an operator signal, or a child that drained and reported a signalled stop |
| 10   | the daemon's own build changed at the fetched tip and it halted at an iteration boundary — drain mode only (`--restart-in-place` execs the new build instead, with no exit) |
| 11   | the startup preflight refused the start — a Required-tier `doctor` failure (missing triage labels, missing research/butler labels for a selected kind, invalid config) or a seam failure resolving the tip/running doctor at all |
| 12   | `--feature-branch` disappeared from origin mid-run — the pool stopped claiming and halted once in-flight children finished (**Feature branch** above); a branch already missing at startup exits 11 instead |
| 1    | anything else: a startup failure (including a refused instance lock), or any other halt — the event stream carries the specific reason |

10, 11, and 12 all sit deliberately outside the 0–7 band the *child*
launcher's exit codes occupy, so neither taxonomy can be confused with the
other when both appear in one log (`ExitSelfChanged`,
`ExitPreflightFailed`, `ExitFeatureBranchGone`,
`cmd/launcher/internal/daemon/halt.go`, where
`Halt.ExitCode` derives every code in the table above from the halting
class alone — nothing re-reads the reason string). The three read very
differently to an operator composing a restart policy, though: 10 is the
one code this daemon deliberately invites a supervisor to compose with
`Restart=on-failure` (**Self-change halt** above) in drain mode, since
restarting clears it by loading whatever just merged — for a unit that also
advances the checkout before each start (**Self-update by choice**
below). 11 and 12 are not retryable that way — nothing a restart does
fixes a missing label, an undersized podman machine, or a deleted feature
branch, so a supervisor must treat either as a standing refusal to fix by
hand, not a transient fault to bounce past; 12's own fix is an operator
restart without `--feature-branch`, or with a new one (**Feature branch**
above).

**Halting.** A `SIGINT` or `SIGTERM` to the daemon is the first of two
signals it consumes, through the same shared relay the launcher itself uses
(`stopsignal.Notify`/`stopsignal.Relay`,
`cmd/launcher/internal/stopsignal/relay.go`): the first of either kind
closes the daemon's own Stop latch, which `announceStop`
(`cmd/launcher/daemon/main.go`) turns into a `shutdown` event before
closing the pool's own `cfg.Stop` channel in turn. The pool's own Stop
watcher (`Loop`, `cmd/launcher/internal/daemon/loop.go`) halts the pool the
moment that channel closes — the same `HaltOperatorStop` class, reason
`context-cancelled: stop requested`, a caller's own hard-cancelled context
already renders as — cancelling a context shared by every slot, so a
sibling asleep in its idle wait or blocked in a fetch stops promptly. Every
running child's own `forwardSignals` goroutine
(`cmd/launcher/daemon/runner.go`), started by `hostChildHandle.Wait` for the
duration of each Wait (a resumed or inherited child's Wait starts it afresh,
and a Wait resumed after an abandon remembers which signals the handle
already sent, so never resends one), sends it a `SIGTERM` at that same close —
the drain request, the same gesture as the launcher's own relay. It never
kills a child that is already running its Boxes: the child chooses to
drain, and a pool halt is the same courtesy at pool scale — any child
already running is always waited out and always gets its `child_finish`
before the process exits, never abandoned mid-run. The daemon implements no
drain or reap of its own: it only forwards signals and waits, since
`daemon.Loop`'s own `wg.Wait()` is what waits every child out, before and
after the escalation below alike — the launcher, not the daemon, is what
holds the in-flight Boxes. The child is started in its own process group
(`cmd/launcher/daemon/runner.go`), so a Ctrl-C aimed at the daemon's own
foreground process group — which would otherwise deliver a group-wide
SIGINT straight to the child — spares it; only a signal the daemon
forwards explicitly reaches it.

A child that starts after Stop has already closed is still signalled,
promptly rather than by any replay: `forwardSignals`'s select on an
already-closed channel fires at once, so a child born mid-shutdown is
signalled as soon as its Wait begins, rather than racing a shared counter the
way the daemon's old children-map replay once did (issue #3626). A
signal a child receives from anywhere other than the daemon — systemd's
own `KillMode=control-group`, an operator signalling the child directly —
is a different story: the daemon never asked for it, so an exit 7 it
produces while the daemon's own Stop latch is still open is not "the
operator stopped this child", and is instead an unclassified failure like
any other (`Interpret`, `cmd/launcher/internal/daemon/outcome.go`) — it
backs that slot off alone and counts toward the breaker rather than halting
the pool with a clean exit 0. Only once the Stop latch has closed does exit
7 mean "the operator stopped this child" and halt the pool at once
(`HaltChildSignalled`) — the breaker's one carve-out (issue #3595, now by
construction; `backoffOrHalt`, `cmd/launcher/internal/daemon/pool.go`) is
exactly that: a failure of any kind that lands once the operator's Stop
latch was already closed is never counted, because it is an ordinary
shutdown rather than evidence of a systemic fault.

A second `SIGINT`/`SIGTERM` to the daemon is the escalation: the relay
closes Abort, and every running child's `forwardSignals` goroutine sends it
a `SIGINT` this time rather than a repeat `SIGTERM` — two identical
signals sent back-to-back can coalesce into a single delivery (the kernel
keeps one pending bit per signal number, not a queue), so escalation
switches kind rather than repeating the first. The child counts deliveries,
not kinds (issue #3521), so whichever kind lands as its second signal is
what makes it abort the drain — reap its in-flight Boxes and release
their issues back to the dispatchable pool — instead of waiting the drain
out to completion. The relay's own signal channel is buffered at 2 so that
an already-delivered second signal is never dropped for want of room while
the relay goroutine is between receives — it cannot buy back a repeat of
the same signal number arriving in the same instant, since that coalescing
happens earlier, in the kernel, before either delivery reaches the channel;
an operator wanting a reliable escalation should send the other kind, or
leave a gap between the two. A third and later signal is a genuine no-op:
the relay returns once it closes Abort on the second, and nothing else ever
reads the channel again — a persistent operator has no further escalation
to give past the second signal, only a `SIGKILL` on the daemon itself,
which orphans the child's isolated process group rather than killing it.

A `systemctl stop` sends the daemon a `SIGTERM`, which the daemon forwards
as that same drain request — but only under a unit that keeps systemd's
own `SIGTERM` away from the child. The default `KillMode=control-group`
signals *every* process in the unit's cgroup, and the process-group
isolation above isolates a process group, not a cgroup, so the child
launcher receives systemd's `SIGTERM` as well as the daemon's own forwarded
one — and the daemon's first forwarded signal is always a `SIGTERM` too,
so these two are the same kind, sent close together — the very coalescing
the escalation above switches kind to avoid. The kernel may fold the two
into a single delivery, in which case the child sees one signal and drains,
or it may keep them distinct, in which case the child counts two and
aborts. Under the default `KillMode` a plain `systemctl stop` is therefore
a race between draining and reaping rather than a reliable path to either
— unpredictable, which is its own reason to avoid it. Worse, systemd's
own `SIGTERM` reaches the child directly, not through the daemon: if the
kernel keeps the two deliveries distinct, the child's own exit 7 lands
while the daemon's Stop latch may still be open, which the daemon now
treats as an unclassified failure — backing that slot off and counting it
toward the breaker — rather than the clean, pool-halting exit 0 a
daemon-requested stop gets. Set `KillMode=mixed`, which sends the stop
signal to the main process alone, leaving the forwarded drain request as
the child's only signal, paired with `TimeoutStopSec=infinity` (see
**Service unit** below for the full unit).

The daemon always waits out a started child before exiting
(`daemon.Loop`), so by the time systemd sees the main process go there is
nothing left in the cgroup for the final `SIGKILL` `KillMode=mixed`
sends.

`TimeoutStopSec` has to cover that whole drain: the in-flight Box's
runtime *and that Box's settle*. Size it against the settle's *ceiling*,
not the Box runtime alone and not the Box runtime plus a single
`MERGE_POLL_TIMEOUT`. That ceiling is
`(MAX_FIX_ATTEMPTS + 1) × (1 + MAX_REBASE_ATTEMPTS)` fresh
`MERGE_POLL_TIMEOUT` windows plus the runtimes of up to three fix Boxes in
all and up to three conflict-resolve Boxes per merge attempt. At the
defaults that is sixteen windows, about sixteen hours of polling, and
twelve conflict-resolve Boxes; the stale-base preflight raises it to twenty
windows and four conflict-resolve Boxes per attempt. The signalled-stop
drain under [Dispatch exit codes](#dispatch-exit-codes) has the breakdown;
these numbers repeat it, so change the two together. systemd's own default
`TimeoutStopSec` is `90` seconds, far below even the floor, so leaving it
at the default means `SIGKILL` lands mid-drain — the exact stranding
(orphaned Boxes, a leaked registry-proxy
socket, an issue stuck on the in-progress label) this whole drain exists
to avoid. `TimeoutStopSec=infinity` is the honest setting for a unit that
must never strand a Box; any finite value is a bet that no drain enters
self-heal or hits a merge conflict.

An operator unwilling to wait out that ceiling now reaches the same
escalation by signalling the daemon's own main process a second time —
it no longer has to reach the *child launcher* directly. `systemctl kill
-s TERM --kill-whom=main <unit>` under systemd, or a second `kill -TERM
<daemon pid>` outside it, is the daemon's second signal; a second
`systemctl stop` is not, since systemd treats a unit already deactivating
as a no-op and never resends the stop signal. `--kill-whom=main` matters
under `KillMode=mixed`: it targets the daemon alone, which then forwards
that second stop request as the child's second signal — a `SIGINT` this
time, since escalation switches kind rather than repeating `SIGTERM` (the
relay closing Abort, `forwardSignals` sending it) — the signal the child
counts as its own abort
escalation. Under the default `KillMode=control-group`, though, there is
nothing reliable left to escalate: the first `systemctl stop` already
delivered systemd's own `SIGTERM` to the child alongside the daemon's own
first forwarded `SIGTERM`, the same coalescing race described above, so
whether that single `systemctl stop` already aborted the drain depends on
whether the kernel folded those two `SIGTERM`s into one delivery or kept
them distinct — the same reason `KillMode=mixed` is the recommended
setting above.

**Service unit.** The pieces above — `--restart-in-place` (**Restart in
place**), the restart-policy composition in **Self-change halt**,
`KillMode=mixed`, and `TimeoutStopSec` in **Halting** — are all one unit in
practice. A complete, copyable shape,
run as the operator's own user against their own checkout (the daemon
fetches into and locks that checkout, so `WorkingDirectory` has to be
it), as a systemd user unit so no `User=` line is needed (and no
`Wants=`/`After=network-online.target` either: that target is a
system-manager concept the user manager ships none of — a *system* unit
would add it, a user unit has nothing to add it to):

```
[Unit]
Description=spindrift daemon
StartLimitIntervalSec=1h
StartLimitBurst=5

[Service]
Type=simple
WorkingDirectory=%h/spindrift-checkout
EnvironmentFile=-/absolute/path/to/spindrift-secrets.env
Environment=PATH=/absolute/path/to/nix-dir:/absolute/path/to/git-dir:/usr/bin:/bin
ExecStart=/absolute/path/to/nix run .#daemon -- --restart-in-place
KillMode=mixed
TimeoutStopSec=infinity
Restart=on-failure
RestartSec=30s
RestartPreventExitStatus=10 11 12

[Install]
WantedBy=default.target
```

Substitute the checkout path, the directories holding the real `nix` and
`git` (`command -v nix`, `command -v git` — the `nix` one feeds both
`Environment=PATH=` and `ExecStart`), and a secrets file for the
placeholders. `ExecStart` is argv, not a shell line, so it takes no shell
quoting and no `&&`; its `--` ends `nix run`'s own options, so
`--restart-in-place` reaches the daemon rather than nix. The unit keeps
`10` in `RestartPreventExitStatus=` although `--restart-in-place` never
exits 10: should the flag be dropped from a copy, the daemon then stops at
a self-change instead of restart-looping without the checkout advance
**Self-update by choice** below describes. `StartLimitIntervalSec`/`StartLimitBurst` are `[Unit]`
directives, not `[Service]` ones, however much they read like part of the
restart policy. The [Dashboard](#dashboard) has its own, smaller unit,
given below as **Dashboard service unit**.

`Environment=PATH=` matters even with an absolute `ExecStart`, and it is
the line most easily dropped from a pasted unit. The daemon execs both
`git` and `nix` by bare name — `git fetch`/`git rev-parse` at every
iteration boundary (`ResolveTip`, `cmd/launcher/daemon/runner.go`), and
`nix run`/`nix eval` for every child it starts and every distinct tip's
self-build evaluation, memoised so a tip several slots ask about is only
evaluated once (`cmd/launcher/internal/daemon/command.go`). `git fetch`/`git
rev-parse` and the self-build `nix eval` set no `cmd.Env` at all; the
child-starting `nix run` sets a knob-stripped copy of the daemon's own
environment (see **Child environment** above) that still carries `PATH`
through unchanged. Either way the unit's own `PATH` is the only place
either binary can be found; the systemd user manager's default `PATH`
carries neither on a NixOS host. Without this line the daemon does not
limp along dispatching nothing — but the two binaries are reached for
at different points in startup, so which one is missing decides both the
exit code and how the unit behaves. A missing `git` fails before the
preflight is ever reached: `repoRoot` shells out to `git rev-parse
--show-toplevel` to find the checkout root, that exec fails, and the
process exits 1 (`repoRoot`, `cmd/launcher/daemon/main.go`) — a code
`Restart=on-failure` does bounce, so the unit restarts five times
thirty seconds apart and then parks in `failed`. A missing `nix` gets
further: resolving the tip is git's work and succeeds, `doctor` then
cannot be run at all, the startup preflight refuses the start
with a `doctor-seam-error` reason, and the process exits 11
(`startupPreflight`, same file) — before any slot, any claim, any
Box. `RestartPreventExitStatus=11` above holds that one down, so it
dies once at startup and stays dead. Either way nothing is ever
dispatched, and neither exit code names the cause on its own: read the
diagnostic off the unit's journal output, which names the seam that
failed.

`EnvironmentFile` is where forge credentials belong — a 0600 file
readable only by the operator. The `-` prefix is deliberate: it makes a
missing file the *daemon's* error rather than the service manager's, so
the startup preflight runs and `doctor` names the missing credential in
the journal, instead of systemd failing the unit before `ExecStart` with
nothing but its own "failed to load environment files". Either way the
unit does not come up; only one of the two says why. That refusal is an
exit 11 too, and staying down is the expected shape of it, not a bug.

stdout is the JSON-lines event stream (**Event stream** below); systemd
captures it into the journal as-is, with no format of its own to
configure.

Run `loginctl enable-linger <user>` before installing this unit over
SSH: without it the user manager — and this unit with it — is torn down
at the last session's logout and never starts at boot, so an unattended
overnight pool installed this way is silently gone by the next morning.

Which exits mean stop and which mean restart, for the unit above — see
the daemon *process*'s own exit-code table above for what each code
means:

| exit | policy |
|------|--------|
| 0    | stop — a clean stop is never worth restarting |
| 10   | stop — drain mode's self-change halt, which the unit's `--restart-in-place` never exits with (**Self-update by choice** below restarts on it instead) |
| 11   | stop — a refusal no restart can clear |
| 12   | stop — the feature branch is gone; no restart clears it either |
| 1    | restart, rate-limited |

`Restart=on-failure` restarts every non-zero exit; the three codes in
`RestartPreventExitStatus=` carve 10, 11, and 12 back out of it, which leaves
exit 1 as the only code the unit actually bounces. Exit 1 covers both the
transient (the pool-wide breaker tripping after an outage failed one
iteration boundary's fetch after another) and the permanently
unrecoverable (a refused checkout lock, an unparseable
`DAEMON_AWAKE_WINDOW`, a `WorkingDirectory` that is not a git checkout, a
`git` the unit's `PATH` does not reach),
and nothing in the exit code tells those apart — which is what
`RestartSec=` and the `StartLimit*` pair are for. Five restarts thirty
seconds apart absorb a transient; a permanent one exhausts the burst and
systemd parks the unit in `failed`, where `systemctl --user status` shows
it, rather than looping unwatched until morning. Under
`--restart-in-place` a self-update is no exit at all, so the policy only
ever meets crashes and refusals.

Size `TimeoutStopSec` against the real drain bound, not the optimistic
one: the in-flight Box's runtime *plus that Box's settle*, never the Box
runtime alone. The sizing paragraph under **Halting** above works that
ceiling out; the short form is that systemd's `TimeoutStopSec=90s`
default sits far below even the floor of it, so a unit left at the
default `SIGKILL`s mid-drain and strands exactly the work this design
exists to protect. `TimeoutStopSec=infinity` above is the honest setting.
An operator unwilling to wait the ceiling out escalates instead of
shortening the timeout, by the `systemctl kill` route **Halting**
describes.

**Self-update by choice.** The unit above updates the daemon in place. Its
`--restart-in-place` prebuilds each new build and smoke-tests it, waits for
a clean moment, and `exec`s it in the same process: running children and
slots carry over, and a build that refuses to start rolls back (**Restart
in place** above). There is no exit, so systemd's restart policy never sees
a self-update, and the checkout's working tree need not move, since the
exec targets the store path prebuilt from the fetched `BASE_BRANCH` tip.
After a crash restart, `nix run .#daemon` starts whatever the working tree
holds; if that differs from the fetched tip's build, the daemon prebuilds
and restarts in place on its own.

Drain mode, the default without the flag, is the alternative: the daemon
prebuilds, halts, drains every running child, and exits 10, so self-update
becomes the restart policy's job. Choose it on a host where the flag is
refused (anywhere but linux amd64/arm64), or to have each new build start as
a fresh process under the supervisor. It takes three edits to the unit
above: drop `--restart-in-place` from `ExecStart`, drop `10` from
`RestartPreventExitStatus=`, and add a line that advances the checkout
before each start.

```
ExecStart=/absolute/path/to/nix run .#daemon
ExecStartPre=/absolute/path/to/git pull --ff-only origin main
RestartPreventExitStatus=11 12
```

`ExecStart=` and `RestartPreventExitStatus=11 12` above must *replace* the
unit's existing lines, not sit alongside them. For the latter that is easy
to miss: systemd merges
repeated assignments of this directive rather than replacing them, so a
pasted second line leaves `10` still exempted and self-update silently
never happens (an empty `RestartPreventExitStatus=` assignment is what
resets the list, for a unit that would rather reset than edit in place).
`origin main` is the remote and the branch `BASE_BRANCH` names, and the
checkout has to have that branch checked out — on any other branch the
fast-forward refuses and the unit never starts.

In drain mode `ExecStartPre` is the half a hand-written unit is likeliest
to be missing, and without it the composition does not self-update at all:
the self-change halt compares the running daemon's own build against an
evaluation at the *fetched* tip, while `ExecStart`'s `.#daemon` builds
whatever the checkout's working tree holds — and the daemon fetches,
never pulls. A restart on its own therefore rebuilds the identical store
path, mismatches the fetched tip again, and exits 10 again having dispatched
nothing: a restart loop, not an update. The `ExecStartPre` is what moves the
tree, so the next start is the build that just merged, already prebuilt in
the store unless the tip moved since the fetch that resolved the built
tip (**Self-change halt** above).

The drain-mode composition stays opt-in for a second reason beyond the one
**Self-change halt** gives: it needs a checkout the unit owns, and the two
ways an operator's own checkout breaks it break it differently. Local
commits make the fast-forward refuse outright, which fails `ExecStartPre`
with git's own exit status — the daemon never starts, and no exit 10 is
involved. A dirty tree the fast-forward does accept never matches an
evaluation at a clean commit anyway, so a daemon started from one does
reach its first iteration boundary and halts at 10 there, however the
restart policy is written. Point the unit at its own checkout if the
operator also wants one to edit in.

**Dashboard service unit.** A systemd user unit shaped like the daemon's, minus what
only the daemon needs:

```
[Unit]
Description=spindrift dashboard

[Service]
Type=simple
WorkingDirectory=%h/spindrift-checkout
Environment=PATH=/absolute/path/to/nix-dir:/absolute/path/to/git-dir:/usr/bin:/bin
ExecStart=/absolute/path/to/nix run .#dashboard
Restart=on-failure

[Install]
WantedBy=default.target
```

`KillMode=mixed` and `TimeoutStopSec` are the daemon's, for draining its
children; the Dashboard has none, so the defaults do. `Environment=PATH=`
is the daemon's line unchanged: the Dashboard's own wrapper brings its
`git`, but `nix run` still evaluates the checkout's flake under this
`PATH`. Do not order the unit after the daemon's
or bind it to it: it is meant to stay up while the daemon is down, which
is when its "no Daemon running" page is most useful.

**Awake window.** `DAEMON_AWAKE_WINDOW` (default empty, `lib/env-schema.nix`)
names a daily local-time span the daemon may start a new Box in, as
`HH:MM-HH:MM IANA-zone` — e.g. `22:00-06:00 Europe/London` starts Boxes
only overnight London time. Empty (the default) means always awake: no
window is configured, so nothing gates a start. An end before the start
wraps past midnight — the window is one continuous span from start,
through midnight, to end, never two separate spans — so "run while I
sleep" is expressible in one clause.

The window gates only *starting* a Box: `runSlot`
(`cmd/launcher/internal/daemon/loop.go`) calls `pool.awaitWindow` once at
the top of each iteration, before it even resolves a revision to run
against, and checks it once more when that revision comes back — a fetch
against a remote can outlast the decision that started it, and a slot
that cleared the gate just before the close must not start a child on
the far side of it. Once a child is running, the window closing never
touches it — the child runs to completion, and so does its settle, so
closing the window never throws away work already paid for in tokens and
wall-clock.

Outside the window, `awaitWindow` parks a slot in one `clk.Sleep` straight
through to the next opening (`Window.Until`) rather than polling through
it, so a shut window costs nothing beyond that single sleep. A
none-dispatchable wait (exit 3) whose child finishes to find the window
already shut skips both its idle-backoff step and the mid-wait resolution
`idleSleep` would otherwise ask for, and parks instead — an operator
reading the stream sees no `idle`/`jam` event for that iteration, only the
`awake_close`/`awake_open` pair (below).

The zone is explicit and never inherited: the literal zone `Local` is
rejected by name, since silently falling back to the host's own zone is
exactly the inheritance this knob exists to prevent.

The window is validated in three places, each worth a different amount of
trust. `lib/awake-window.nix` rejects a malformed value at Nix evaluation
time, where the knob is declared — but an ambient `DAEMON_AWAKE_WINDOW`
env var bypasses that check entirely, so the daemon's own startup
`ParseWindow` (`cmd/launcher/internal/daemon/awake.go`) is the actual
guarantee: it fails with a clear `daemon: DAEMON_AWAKE_WINDOW: ...`
diagnostic rather than falling back to always-awake or any other default.
And Nix cannot load the IANA zone database, so the Nix-level parse only
checks the zone token's shape — only the runtime parse proves the
configured zone actually resolves.

Membership is wall-clock, so a DST transition inside the window changes
its real elapsed length: an overnight `22:00-06:00 America/New_York`
window spans a real 7 hours across the March spring-forward night (the
clock skips an hour) and a real 9 hours across the November fall-back
night (the clock repeats one), never the naive 8 either way.

`spindrift butler` reads `DAEMON_AWAKE_WINDOW` too, for its zone only: the
butler's daily budgets reset at midnight there (UTC when the knob is unset;
see [Butler](#butler)).

**Event stream.** The daemon writes one JSON object per line to stdout — a
JSON-lines stream, which a service manager can capture as it is. stdout is
the machine stream only; stderr carries human-facing output only. Each
child's own stdout/stderr go to its **Child log** (below), falling back to the
daemon's stderr only when that file cannot be created. Event names and fields
(`cmd/launcher/internal/daemon/events.go`, `loop.go`). Every event line
carries a `v` integer (`eventVersion`, currently 1), stamped by the
emitter beside `time` so no event can omit it; the table below leaves it
out of each row's fields for that reason. Like the status file's
`schema`, it is bumped only on a breaking change — a rename, a removal,
or a changed meaning — and never for an added field. The stream is the
history; the **Status file** (above) is the present — a reader wanting
only "what is happening right now" reads that file instead of replaying
the stream from the top:

Every per-slot event — `child_start`, `child_inherited`, `box`, `image_build`, `settled`, `child_finish`, `idle`, `jam`,
`tip_moved`, `backoff`, `breaker_trip` — carries a `slot` (0-based, the pool slot the
event belongs to); `breaker_trip`'s `slot` is whichever slot's failure was
the one that crossed `BreakerThreshold`, since the breaker itself counts
across the whole pool but the crossing is always attributable to one
slot's failure. `awake_close` and `awake_open` are pool-wide transitions,
not per-slot events — however many slots park on one closing, the stream
carries exactly one `awake_close`, and `awake_open` never appears without
a preceding `awake_close` — but each still carries a `slot`: whichever
slot happened to observe the transition. `baton_hold` and `baton_pass` are the
discovery-baton pair (see **Discovery baton** above): both carry a `slot`,
`baton_hold`'s naming the slot that parked waiting for the baton and
`baton_pass`'s naming the slot that just gave it up. Unlike the old gate
pair, `baton_pass` is not a once-per-process event: every discovery round
any slot runs ends in a pass, whether or not another slot was waiting on
it, so the stream carries one `baton_pass` per round, not one per process.
`awaitBaton`'s non-blocking receive still means a slot preempted right at
that instant can log its own `baton_hold` after a `baton_pass` it lost the
race to see first, so the pairing is not a strict ordering. Reading a wait
out of the stream is still mechanical: a slot's `baton_hold`, then a
`baton_pass` naming the slot that handed the baton on and why, then that
waiting slot's own `child_start` once it finally acquires — the pass
always names the slot giving the baton up, never the slot receiving it, so
the receiver is identified by the `child_start` that follows, not by the
pass event itself. `halt`, `shutdown`, and `self_update` carry no `slot`
at all, since none belongs to one slot: `halt` is the pool-wide exit,
`shutdown` is emitted from `announceStop` (`cmd/launcher/daemon/main.go`),
which runs outside every slot's own goroutine, and `self_update` comes from
the pool-owned background prebuild. The startup `demand_source_missing`
warning carries no `slot` either: it precedes every slot.

| event | fields | when |
|-------|--------|------|
| `awake_close` | `time`, `slot`, `wait`, `reason` | the first slot parks on a shut Awake window — not the close instant itself, so a pool still busy at the close reports the transition, and computes `wait` (how long until the next opening), at that later parking. `reason` is ordinarily `"outside the Awake window"`; if `Window.Until`'s zone-period walk exhausts its 8-day horizon without finding an opening (a walk bug no real IANA zone reaches), `reason` instead reads `"no Awake window opening found within the walk horizon: re-checking then"` and `wait` is that 192h re-check, not a real opening — the daemon re-checks rather than halting |
| `awake_open` | `time`, `slot`, `reason` | the Awake window reopens after a prior `awake_close`; never emitted for a daemon that starts inside an already-open window |
| `baton_hold` | `time`, `slot`, `reason` | a slot reaches `awaitBaton` (`pool.go`) and finds another slot still discovering, so it parks — one event per park, since each parking slot logs independently on its own pass through the loop; `reason` is the fixed `batonHoldReason`, `"waiting for the discovery baton: another slot's child is still discovering"`, matching the other wait events in this stream |
| `baton_pass` | `time`, `slot`, `reason` | a slot's discovery round ended and it handed the baton on; `slot` is always the passing slot, never the slot about to receive it (see the events prose above) — a single-slot pool (`MAX_PARALLEL=1`, see **Pool** above) emits neither `baton_hold` nor `baton_pass`, since it has no sibling to stagger against. `reason` names whichever release path fired, one of `pool.go`'s `batonPass*` consts: a live claim while the holder's child is still running (`batonPassClaimed`, `"the holder's child announced a Box: discovery is over, passing the baton to the next waiting slot"`, fired the instant the child's `box` record arrives via `OnRecord`, not at child exit), the holder's child returning having announced nothing — queue empty, none dispatchable, an unrecognised exit, or a `StartChild`/`Wait` seam error, so long as that exit does not halt the pool (`batonPassChildEnded`, `"the holder's child ended without announcing a Box: passing the baton to the next waiting slot"`), an unclassified failure reaching `backoffOrHalt` before the holder ever started a child (`batonPassFailed`, `"the holder's round failed before it could start a child: passing the baton rather than holding the pool through its backoff"`) — reachable only for the pre-assigned initial holder's (`leadSlot`) very first round, since the baton is now acquired after the resolve that can produce this failure — the Awake window shutting between the holder's fetch and starting its child (`batonPassWindowClosed`, `"the Awake window closed before the holder could start a child: passing the baton rather than holding the pool through the shut span"`), `Decide` finding no runnable kind for the holder (`batonPassIdle`, `"no kind is runnable for the holder: passing the baton rather than holding the pool through its idle wait"`) — likewise reachable only for that same initial round, since the baton is acquired after `Decide` runs —, the holder re-deciding at `startChild` and finding a sibling's result (an exit 2 zeroing a probed kind's count) took away the Start it decided on before blocking on the baton (`batonPassOutpaced`, `"a sibling's result left nothing startable for the holder: passing the baton rather than spawning an empty child"`), or the holder starting a Chore-keyed child, which discovers no tracker issue, so the baton passes at the start rather than at a `box` record (`batonPassChoreKeyed`, `"the holder started a Chore-keyed child, which discovers no tracker issue: passing the baton to the next waiting slot"`), or the holder returning for any reason at all before its round otherwise resolved, including a child exit that halts the pool or trips the breaker, whose pass waits until after the `halt` event so no sibling starts a child on a halting pool (`batonPassStopped`, `"the holder stopped before its discovery round resolved: passing the baton so no sibling waits on a slot that has already exited"`, the deferred catch-all in `runSlot`) |
| `preflight` | `time`, `revision`, `exit`, `outcome` (`reason` instead of `exit` on the paths with no doctor exit code to report — a seam failure, a gone feature branch, or an operator's stop) | emitted exactly once, at startup, before the first slot, on every path the preflight can take: a pass, a refusal (doctor's verdict or a gone feature branch), a seam failure, or an operator's Ctrl-C — so "ran and was healthy" and "never ran" cannot look identical the morning after; `outcome` is `ClassifyPreflight`'s own `doctor-`-prefixed label (`doctor-healthy`, `doctor-required-labels-missing`, `doctor-config-invalid`, `doctor-connectivity`, `doctor-unclassified`, `doctor-unknown`) or one of the three the daemon itself adds on the paths that never reached a verdict (`doctor-seam-error` for a failure resolving the tip or running doctor at all, `doctor-feature-branch-gone` for a `--feature-branch` naming a branch origin does not have, `doctor-cancelled` for a stop signal during the preflight), never `Interpret`'s child-outcome vocabulary, so it can never be confused with a `child_finish` outcome |
| `child_start` | `time`, `kind`, `revision`, `slot`, `child_log` | just before a child is launched. `child_log` names the child's **Child log** (below), relative to the checkout; a daemon that predates Child logs omits it. Carries no `issue` or `chore` — the daemon cannot know which issue or chore a freshly started child will work until it reports a `box` record, and waiting on that would either hide the child from the stream for its whole queue scan or, for a child that never claims, emit nothing at all |
| `child_inherited` | `time`, `kind`, `issue` or `chore`, `revision`, `slot`, `child_log` | once per busy Slot that a daemon resumed from an in-place restart's handoff (ADR 0063) inherits, before any new child starts. It stands where `child_start` would for a child the previous daemon image launched, with the `issue` or `chore` the child had already boxed (omitted if it had not boxed yet). The child's later records and its `child_finish` follow as for any child; a child that fails to re-attach shows `child_inherited`, then `child_finish` with outcome `error`, then a `backoff` whose reason starts `inherit-child:` |
| `box` | `time`, `kind`, `issue` or `chore`, `phase`, `pass_log`, `record_id`, `revision`, `slot` | once per Box the child reported over the report pipe (`initial`, `fix-pass-N`, `conflict-resolve`, `recover`) — not once per issue: a fix pass and a conflict-resolve for the same issue each get their own row, distinguished by `phase`, and this is how the revision a given Box ran at is recovered later (`spindrift stats --by revision` reads it for [inferred](#stats) Records). A butler child (ADR 0056, issue #3878) carries no tracker issue at all, so its rows name `chore` instead of `issue` — exactly one of the two is ever set. `pass_log` names the Pass log that phase writes, relative to the checkout (the un-suffixed path, even when a stale log was rotated aside), carried unchanged from the child's record (a later Dispatch of the same issue or Chore reuses the path once the earlier run's copy is moved to `<pass_log>.prior-run.N`, so the path alone does not identify a run); absent for `recover`, which runs no Box. `record_id` is the Dispatch's [Record ID](#stats), the same for every phase of one Dispatch, so unlike `pass_log` it does identify a run; added without a `v` bump, and absent for `recover` |
| `model` | `time`, `kind`, `issue` or `chore`, `model`, `model_role`, `revision`, `slot` | each time the child reported that the Box's active model changed (the exact model id, plus the optional role, such as a reviewer, that is running it); the record is emitted as it arrives, so the Events file keeps the history a slot's status entry drops. `model_role` is absent when the model has no role |
| `image_build` | `time`, `kind`, `state`, `revision`, `slot` | each time the child reported that its Box image build started or finished (`state` `started` or `finished`); a build that never reports `finished` (the child died mid-build) is cleared on the status entry by the next `box`, the `settled` record, or the child exiting, but leaves only its `started` row here |
| `child_finish` | `time`, `kind`, `issue` or `chore`, `revision`, `exit`, `outcome`, `slot` | after the child exits; `issue` (or, for a butler child, `chore`) is whichever the child last claimed (the last `box` record's), or absent if it claimed none. `outcome` is the same stable label `Interpret` maps the exit code to (`dispatched`, `queue-empty`, `none-dispatchable`, `image-stale`, `host-tainted`, `config-invalid`, `signalled-stop`, `error`). `signalled-stop` is exit 7's label whichever way the pool then acts on it — it no longer by itself implies a halt: the pool halts on it only while the operator's Stop latch was already closed, and otherwise backs that slot off like any other unclassified failure (see **Failures** above). `exit` is omitted on the one path with no exit code to report — the seam itself failing (the child could not be started, or its wait failed with no exit status), which always carries `outcome: "error"` |
| `settled` | `time`, `kind`, `issue` or `chore`, `state`, `note`, `pr_url`, `record_id`, `revision`, `slot` | emitted once per issue (or, for a butler run, per Chore), at the end of that issue's settle path — never live at each terminal transition, so `state` carries the issue's last word, never two contradicting rows. Only the dispatch settle path defers through a `flushSettled` latch (issue #3627), since it alone can reach a terminal state twice for the same issue (a green `completeLanding` that `verifyMerged` later demotes to Failed); the research settle path, `recoverFailed`, and the butler settle path each reach exactly one terminal state per issue/Chore and emit inline, already once. `state` is the launcher's own dispatch-state vocabulary (`complete`, `failed`, `recoverable`, `ambiguous`), never `child_finish`'s `outcome` vocabulary above, and the two must not be confused: a `child_finish` reports how the *child process* ended, a `settled` reports what the *issue* ended up at, and the two can disagree (a child can exit `dispatched` for an issue that itself settles `failed`). `note` carries the settling site's own reason wherever one is live — the research path's `"no verdict comment block"` was the original motivating case, and the dispatch settle path now fills it too (the blocked/ambiguous/already-resolved outcome's own note, the unresolved path's classification detail, `verifyMerged`'s demotion reason, the recoverable reason) rather than always passing `""`: with the daemon's terminal gone, that reason previously survived nowhere on disk. The record does not carry the settle's warnings (scan errors, stale-marker and rejected-line warnings): `note` is clipped at `report.MaxLine`, so a settle writes them untruncated, one per line, to the sidecar `.spindrift/logs/issue-<n>.warnings` (a butler run: `issue-butler-<chore>.warnings`) — read it to diagnose a failed settle. `pr_url` is the PR the Dispatch opened or adopted, carried from the child's record: a PR the host opened, adopted, or recovered (named as soon as the host resolves it), the open PR on the agent branch (resolved host-side at settle, never from the Box's `landing=`). It is present even when the landing went red or failed, and absent when there is no PR (push-only forges, research, a butler Chore's own settle, a failure before any PR, no open PR on the agent branch at settle) (issue #4718). `record_id` is the Dispatch's [Record ID](#stats), matching its `box` events and its `dispatch_settled` op; added without a `v` bump, and absent on a Dispatch that failed before minting a Record ID |
| `demand_appeared` | `time`, `kind`, `slot`, `ready` | a Demand probe of a probed kind found startable items (`ready` above 0) where the previous count was 0, or the kind had never been probed; emitted on the zero crossing only, so a count that merely changes between two positive values emits nothing |
| `demand_drained` | `time`, `kind`, `slot`, `ready` | a Demand probe found none (`ready` is 0) where the previous count was above 0 — the opposite zero crossing to `demand_appeared`, and a kind probed empty again emits nothing. Neither event is emitted for an exit-driven kind, which has no probe |
| `demand_rose` | `time`, `kind`, `slot`, `ready` | a Demand probe of a jammed probed kind counted `ready` strictly above the kind's `ready_at_jam` (the count the jam froze), or, for `recover`, named a bundle the backoff's baseline lacks at any count, which lifts the jam — resetting its gate to `IdleFloor`, as a moved tip does — and wakes parked slots if the kind is now startable. The wait policy above lists the probes that lift nothing. Probed kinds only; it can accompany `demand_appeared` on the same probe |
| `probe_rate_limited` | `time`, `kind`, `slot`, `tracker`, `until`, `reason` | a kind's Demand probe was refused by the tracker's rate limit, pausing every kind on `tracker` until `until` (RFC3339 UTC); emitted each time a pause begins, not again by a probe that lands while one holds |
| `demand_source_missing` | `time`, `kind`, `reason` | at startup, once per tracker-probed kind (dispatch, research) the daemon built no Demand source for, so it is scheduled from child exits instead; `reason` names the missing knob, or the unknown or adapterless `ISSUE_TRACKER`, never a token or secret value. A kind with a source, and the butler, never emit it |
| `probe_failed` | `time`, `kind`, `slot`, `reason` | a kind's Demand probe failed for any other reason (`reason` `demand: ...`); transition only, and the usual `backoff` event still follows |
| `probe_resumed` | `time`, `kind`, `slot`, `tracker` | a kind's first successful probe after a `probe_failed` or `probe_rate_limited` |
| `idle` | `time`, `kind`, `wait`, `slot` | recording a no-work result against `kind` after `queue-empty`, or after `none-dispatchable` with a sibling slot `running` (a `running` butler sibling never counts); `wait` carries `kind`'s own idle backoff (for a probed kind, the time to its next probe, flat rather than widening; for the butler, the time to its reported `next_due`), so a widening `wait` across successive `idle` events for the same `kind` is how that kind's growing backoff reaches the stream |
| `jam` | `time`, `kind`, `revision`, `slot`, `wait`, `reason` | recording a no-work result against `kind` after `none-dispatchable` with every sibling slot `idle`, `awaiting_window`, `resolving` or `backing_off` (a sibling `running` a butler child counts as idle here too) — nothing that could unblock it running anywhere else in the pool, and nothing dispatchable, worth reporting loudly since only an operator (merging a blocker, relabelling an issue) clears it; `wait` carries `kind`'s own jam gate for a probed kind and its idle backoff for an exit-driven one, same as `idle` above |
| `tip_moved` | `time`, `revision`, `slot`, `reason`, `kinds` | any resolve that finds `BASE_BRANCH`'s tip differs from the revision the Runner most recently handed out and so resets at least one jammed kind's backoff, or lifts a butler waiting on `on_tip_move` — the baseline is Runner-global, not per-slot, so it tracks whichever slot resolved last, whichever kind it was running. That resolve can be the ordinary one made after `Decide` on any iteration, or the opportunistic one made mid-wait during a jammed idle sleep (there is no separate poll — see exit 3's row above); either way the slot reset every currently-jammed kind's backoff, and, on the mid-wait path, started its next iteration at once instead of sleeping out the rest of the wait. The event is emitted only when that reset actually ended at least one kind's backoff, so `kinds` is never empty, and an ordinary advance of the base branch with nothing jammed emits no `tip_moved` at all — its absence does not mean the tip stood still. One move therefore yields at most one `tip_moved` pool-wide, not one per idling slot: `slot` names whichever slot's resolve observed the move (slots sharing one coalesced fetch all see it, but only the first to report it still finds a jammed kind to reset). `kinds` names that reset set; no singular `kind` is stamped, since several kinds can be jammed at once and a moved tip is evidence for all of them, not whichever kind this slot happened to be running when it went to sleep — `reason` carries the prose explanation. `revision` is the new tip, not the stale one the child ran at. Worth reading as the explanation for a `jam` (or `idle`) with a long `wait` immediately followed by a `child_start` well before that wait could have elapsed |
| `backoff` | `time`, `kind`, `revision`, `slot`, `wait`, `reason` | a slot backing off for `FailureBackoff` after an unclassified failure, before it refills itself; `reason` is prefixed by cause — a failed fetch, a failed child seam, an unrecognised exit code, and now a failed self-build evaluation too (`self-build: …`, see **Self-change halt** above) |
| `breaker_trip` | `time`, `kind`, `slot`, `failures`, `wait` | the pool-wide breaker reached `BreakerThreshold` unclassified failures within `BreakerWindow`; `slot` names whichever slot's failure crossed the threshold, `failures` is the count that tripped it (always exactly `BreakerThreshold` — only one crossing is ever reported), `wait` carries the breaker window, and a `halt` follows unless a sibling slot had already halted the pool for its own reason |
| `self_update` | `time`, `phase`, `revision`, `reason` when blocked or rolled-back, and `from_path`, `to_path`, `slots` when handoff or rolled-back | a daemon self-update prebuild finished (issue #5012, see **Self-change halt** above). `phase` is `built` (the new build passed its smoke test; in drain mode the `halt` event with `self-changed: ...` follows, while under `--restart-in-place` the pool waits for a clean moment instead, status `waiting`, then `handoff` from the new image: **Restart in place** above), `blocked` (the build or smoke test failed; `reason` is prefixed `build: ` or `smoke-test: `, or `exec: ` when the in-place restart could not proceed: the exec syscall failed, the target was refused, or preparing the handoff or ignoring the stop signals failed; the pool keeps running on its current build), or `handoff` (under `--restart-in-place`, ADR 0063: the new image emits it once it has taken over the lock and the Events file, same pid, so a failed exec leaves none; `from_path` is the old program, `to_path` the one exec'd, `revision` its revision, `slots` the inherited slot numbers), or `rolled-back` (issue #5017: a resumed image refused to start and `exec`d back to the previous build, which emits this instead of `handoff`; `revision` is the refused revision, `reason` the refusal, `from_path` the refused build, `to_path` the build now running, `slots` the inherited slot numbers). `revision` is the tip the build was made at. No event marks a prebuild starting, and a build cancelled by a stop emits none; the status file's `self_update` shows `building` meanwhile |
| `shutdown` | `time`, `reason` | the signal handler consumed a stop signal; `reason` is `signalled stop: forwarding a drain request to every running child` for the first signal and `second signal: forwarding the escalation so every child reaps and releases` for the second — a third and later signal is a no-op the handler never sees, so `shutdown` never appears more than twice in one run |
| `halt` | `time`, `kind`, `reason`, and `revision` when a child was involved | the process is about to exit — the loop is returning, or, for `instance-lock:`/`preflight:`/`config-invalid:`, never started; `reason` is prefixed by cause, one of `instance-lock: …` (a second daemon found this checkout's lock already held, see **Instance lock** above), `preflight: …` (the startup doctor preflight refused the start, see **Startup preflight** above — a preflight cancelled by an operator signal carries `context-cancelled: …` instead), `self-changed: …` (the daemon's own build changed at the fetched revision, naming both store paths and the revision, see **Self-change halt** above; drain mode only, since under `--restart-in-place` a self-change records no halt), `feature-branch-gone: …` (`--feature-branch` no longer exists on origin, see **Feature branch** above), `config-invalid: …` (the daemon's own startup config failed validation — a non-positive slot count, an unknown or duplicate kind, and the like — before any pool existed), `context-cancelled: …` (the operator's stop signal, or a caller's own cancelled context, ended the loop — `context-cancelled: stop requested` for the former, see **Halting** above), `breaker: …` (the pool-wide breaker tripped — see the `breaker_trip` row above and **Failures**), and, with no detail after it, a halt-mapped child outcome: `outcome: host-tainted` (a child exited 5), `outcome: config-invalid` (a child exited 6), or `outcome: signalled-stop` (a child exited 7 once the operator's Stop latch was already closed) — see the exit-code table above **Failures** |

**Events file.** Every line the daemon writes to stdout is also appended,
unchanged, to `spindrift-daemon.events` beside the status file in the
checkout's git dir (`cmd/launcher/internal/daemon/events_file.go`), so the
history survives however the daemon is supervised: under systemd, in a
foreground terminal, or anything else. The status file is the present; the
Events file is the history. The file is capped at a fixed 32 MiB, with no
knob: a write that would pass the cap first renames it to
`spindrift-daemon.events.1`, replacing any earlier one, so exactly one
older generation survives and a line never splits across the two. At
about 2 MB a week that holds months. A failed append prints `daemon:
events file write failed: ...` on stderr and costs neither the stdout
copy nor the run. Like the status file, the Events file is written only by
the daemon holding the checkout lock, so a second daemon refused by that
lock still writes its `halt` to stdout, but that line never reaches the
holder's file; a restart appends to it rather than starting over. The
[Dashboard](#dashboard) reads both generations for its history timeline.

**Child log.** Each child's stdout and stderr go, byte for byte, to
its own Child log: the daemon hands the child the open file as both
descriptors, so nothing is echoed to the daemon's stderr and a daemon killed
outright does not take its children down (nor does the report pipe on
descriptor 3: a child's report write ignores the `EPIPE` a dead reader
leaves). It is the only record of a
Dispatch that failed outside its Box: a build failure, a claim race, red
CI, a merge-gate refusal. The file is
`.spindrift/logs/daemon/<start>-slot<N>-<kind>.log` under the checkout,
where `<start>` is the child's start in UTC with milliseconds, `<N>` the
0-based slot, and `<kind>` the Dispatch kind (`dispatch`, `research`,
`butler`, `recover`), for example
`.spindrift/logs/daemon/20261007T120304.123Z-slot0-dispatch.log`. The
milliseconds keep apart two children one slot starts inside the same
second. `child_start`'s `child_log` names the file, relative to the
checkout, so nothing has to derive it. Child logs are never pruned and
grow without bound; prune `.spindrift/logs/daemon/` by hand. A Child log
that cannot be created prints `daemon: child log ...` on stderr and never
fails the Dispatch: the child then writes to the daemon's own stderr
descriptor instead, again with no copy in between. A write failure on the
Child log (for example a full disk) is not swallowed by the daemon: the
child's own write gets the error (`ENOSPC`), as on any file. The child sees
a regular file, not a TTY, so output that checks for a terminal may change.

**Reasons and credentials.** A `reason` that embeds captured git or nix
stderr (a failed `git fetch`, `git ls-remote`, or `nix eval`) has URL userinfo
redacted first — the credentials in `scheme://user:pass@host` — and a `halt`
reason the Status file records is the same string, so it inherits that. This
is the only scrubbing: a `reason` is not otherwise guaranteed secret-free.

**How `box` and `settled` reach the stream.** The child (a Launcher process,
whether dispatch or research) does not write these two events to its own
stdout — stdout already belongs to the Box and its subprocesses, and a
daemon scraping human-facing output for machine facts is exactly the
fragility this event stream replaced. Instead the daemon opens a pipe per
child before it starts one, hands the write end down as the child's first
extra descriptor (`exec.Cmd.ExtraFiles`' first entry, which always lands at
fd 3), and names that same descriptor in the child's environment as
`SPINDRIFT_REPORT_FD` (`cmd/launcher/internal/report`). This is daemon-to-child
plumbing, not a knob: no operator sets it, it appears in no knob table above,
and a launcher run by hand sees it unset and writes
nothing — the reporting package is silent unless a daemon put a pipe there
first. The child checks by `fstat` that the descriptor really does name a
pipe and refuses — one line to stderr, no crash — if it names anything
else; `FromEnv` accepts any `S_IFIFO` descriptor, so this catches a
misconfigured fd pointing at a file or socket, not a fd spoofed as a pipe.
The child never opens the descriptor itself — it inherits it via
`exec.Cmd.ExtraFiles` — but `mainRun` marks it close-on-exec at the top of
the function, before this process spawns its first Box, runtime, or
subprocess, so none of them can inherit or hold the write end open. With
the write end no longer shared with anything the child launches, the
child's own stdout is free to go
straight to its Child log (or the daemon's stderr) byte-for-byte, with no
userspace scan or copy in between — what that log shows is exactly what the
child printed, unmodified by this event stream sitting alongside it on a
different descriptor. On the read side, an unknown record event is ignored
with no error, and a malformed line is reported once to stderr and skipped
rather than aborting the read loop — so a child built from a newer source
tree than its daemon, reporting an event type the daemon doesn't recognise
yet, degrades to silently dropping that one record rather than crashing the
daemon's read loop (in practice the two are built from one source tree and
change atomically, so this is a safety margin, not an expected occurrence).
One record is one line, and a line is bounded: the reader will not buffer
past `report.MaxLine` bytes (newline included) before discarding a line, so
the writer clips the record's only unbounded field, `note`, to fit — a
trailing `…` marks a reason that was cut. That bound is one shared constant
rather than a number each side declares for itself, because a `settled`
record is most valuable exactly when its reason is longest (a Box's
multi-kilobyte `status=blocked note=…`), and a reason too long to carry must
cost the tail of the note, never the whole record.
The doctor preflight (**Startup preflight**, above) gets neither the
variable nor the descriptor — it dispatches nothing and settles no issue,
so it has nothing to report.
A `box` record is
`{"event":"box","issue":"<N>","phase":"<phase>","pass_log":"<path>"}`,
with `chore` in place of `issue` for a butler child. `pass_log` is the
Pass log that Box writes, relative to the checkout: `.spindrift/logs/`
then `issue-<N>.log` for the initial pass, `issue-<N>-fix-<K>.log` for
fix pass `K`, or `issue-<N>-conflict-resolve.log`; a butler child's
initial pass writes `issue-butler-<chore>.log`. It names the file the
Box actually writes, after any stale log there was rotated aside to a
numbered sibling. The name is fixed per issue (or Chore) and phase, so a
later Dispatch of the same issue reuses it once the launcher moves the
earlier run's log to `<pass_log>.prior-run.N`. Per-Dispatch unique names
were rejected: the launcher's log lookups, outcome resolution, recover,
usage accounting and the transcript formatter all find these logs by the
fixed name. A `recover` record runs no Box and carries none. A `box`
record also carries `record_id`, the Dispatch's Record ID (see
[Stats](#stats)), which `recover` omits too. The
daemon copies it onto the `box` event unchanged. A `settled` record likewise
carries `pr_url`, the PR the Dispatch opened or adopted, when there is one;
the daemon copies it onto the `settled` event unchanged (issue #4718). It
also carries `record_id`, which the daemon copies unchanged and which the
research, butler, recover, and failed-Box paths omit.
A `model` record is
`{"event":"model","issue":"<N>","model":"<id>","model_role":"<role>"}`, with
`chore` in place of `issue` for a butler child. `model` is the exact model id
behind the Box's messages and is required: the daemon's reader rejects a
record without one. `model_role` names the role speaking (a worker, a
reviewer) and is omitted when the driver cannot name one. Under the Claude
driver the launcher sends one whenever the Box's active (role, model) pair
changes, never once per message. Under the opencode driver it sends one,
with no `model_role`, whenever a `step_finish` event names a different model
id from the last one sent.
A `ci_wait` record is `{"event":"ci_wait","issue":"<N>","pr_url":"<url>"}`
plus an optional `"run_url":"<url>"`, the CI run once the host has found it.
Settle sends one each time it enters a CI wait, with no `run_url`, and sends
another with the same `pr_url` when the run URL first appears, changes or
disappears, not once per poll. The run is the PR repository's first Actions
run still in progress, else its first finished one. The daemon publishes the latest on the slot's status
entry (`ci_wait`, `pr_url`, `ci_run_url`) and emits no pool event for it.
A butler patch PR's CI wait is reported under the butler child's Chore key,
so its slot shows the pill. The patch PR sends no `settled` record of its own,
since the Chore already sent its one before the patch PRs are adopted, so the
slot keeps the last patch PR's `ci_wait` until the child exits (or a later
`box` or `settled` record on the slot clears it).
An `image_build` record is `{"event":"image_build","state":"started"}` or
the same with `"state":"finished"`, and names no `issue` or `chore`: the
child sends it from bootstrap, before it has claimed anything. The OCI
runner sends `started` just before it runs `nix build` on a cold image, and
`finished` when that build and load end, failure included; an image that is
already loaded, or that a sibling child realised while this one waited on
the image lock, sends neither. The bwrap run adapter sends the pair only
from a cold closure generation, and every launcher that takes the cold path
sends it, including one that finds the snapshot a sibling wrote while it
waited on the realize lock, since it still realised closures; a warm
generation sends neither. `launcher build` always realises, so it always
sends the pair, and a warm one clears almost at once. The daemon rejects
any other `state`, publishes a running build on the slot's status entry
(`image_build_since`), and emits each record as an `image_build` event.

**What this first cut doesn't do.** The instance lock, the queryable status
file (issue #3545, above), the self-change halt (issue #3543, above) and
per-kind backoff are all in now, alongside the
pool concurrency this daemon does own (`MAX_PARALLEL`, above) and does
override the Consumer's own
`dispatch.maxJobs`/`dispatch.maxParallel` for every child it starts — each
child is pinned to exactly one Box (`--max-jobs 1 --max-parallel 1`, see
**Pool** above) regardless of the Consumer's configured wave size, since
the daemon, not any one child, is what now decides how many Boxes run at
once.

Continuous dispatch (`CONTINUOUS_DISPATCH`, above) is deprecated in the
daemon's favour — the daemon is its replacement as the way to hold a pool
of Boxes — but not removed: the knob still works for an operator who wants
no daemon at all. See **Deprecated** under [Continuous
dispatch](#continuous-dispatch).

## Dashboard

The Dashboard is a read-only web view of one [Daemon](#daemon)'s state. It
is its own process and its own Go module (`dashboard/`, stdlib only), not
part of the daemon: it reads only what the daemon publishes, the status
file (`spindrift-daemon.status`) and the Events file
(`spindrift-daemon.events` and its `.1` generation) in the checkout's
git dir, plus the Child and Pass logs those events name, and it never
picks, starts, stops, or settles anything.
Because it never takes the daemon's lock, it stays up while the daemon is
down. See [ADR
0060](adr/0060-the-dashboard-is-a-read-only-process-over-the-daemons-published-files.md).

The Dashboard follows the OS light/dark setting
(`prefers-color-scheme`), with no toggle and dark by default. Every
text and indicator colour it chooses meets WCAG 2.1 AA in both themes
(4.5:1 for text, 3:1 for a control's indicator), held by
`dashboard/jstest/contrast.test.js`. The log panes stay dark in both
themes so agent output renders the same, and their 16-colour ANSI palette
is held to AA too; faint (SGR 2 dim) text, which renders at reduced
opacity, and the 256-colour and truecolor escapes an agent emits are its
own content and carry no contrast guarantee.

> **The Dashboard is unauthenticated.** Anyone who can reach the listen
> address can read the daemon's state and history: issue numbers, Chores,
> revisions, settle notes, host, pid, and every Child log and Pass log
> (a full agent transcript) the Events file still names. The default binds
> loopback only; `--listen 0.0.0.0:8099` serves the whole LAN. There is no
> authentication yet, so do not expose it beyond a network you trust. It
> prints one line on start saying so and naming the bound address. The
> server answers 403 to any request whose `Host` is not `localhost`, an IP
> literal, or an allowed name, which blocks DNS rebinding. That is not
> authentication: anyone who reaches the address directly still reads
> everything.

On every bind, loopback or LAN, a request passes only if its `Host`
hostname (port, IPv6 brackets, and one trailing root dot stripped,
case-insensitive) is `localhost`, an IP literal, the host named in
`--listen`, or a name given to `--allow-host`; anything else, including
an empty `Host`, gets a plain-text 403 before any route runs. IP literals
are safe because rebinding needs a DNS name the attacker controls, and a
request addressed to an IP cannot come from one. A page in the operator's
browser can rebind a name onto a LAN address just as onto loopback, so the
check also holds on a LAN bind: to reach the Dashboard by a LAN hostname
such as `box.lan`, name it in `--listen` or pass `--allow-host box.lan`.
Reaching it by IP needs nothing.

Run it from the daemon's checkout:

```sh
nix run .#dashboard
nix run .#dashboard -- --listen 0.0.0.0:8099
nix run .#dashboard -- --listen 0.0.0.0:8099 --allow-host box.lan
```

| Flag | Default | Meaning |
|---|---|---|
| `--checkout` | git root of the working directory | The daemon's checkout. The status file is read from that checkout's git dir, resolved with `git rev-parse --absolute-git-dir`, the same way the daemon resolves it. Child log paths resolve against the checkout itself, so give its root. |
| `--listen` | `127.0.0.1:8099` | Address to serve on. A host name in it is also allowed as a `Host`. |
| `--allow-host` | none | Repeatable. A host name the Dashboard may be reached by, beyond `localhost`, IP literals, and the `--listen` host. The value is a bare hostname: a port or brackets (`box.lan:8099`, `[box.lan]`), an IP literal (including bare IPv6, which is always allowed), or an empty name exits 2. |

A taken port exits 1 with `dashboard: listen <addr>: bind: address already
in use`.

The page shows a pool header — state and reason, host, pid, uptime,
busy/total slots, each kind's next check, the jam alarm, Demand, next
due, and the tracker's rate limits — then one card per slot, idle ones
included, with its phase, kind, issue(s) or Chore, revision, and time in
phase (from the slot's `since`; see **Status file** under [Daemon](#daemon)).
A busy card also names the Pass its Dispatch is running, as
`pass <phase>` (for example `pass fix-pass-2`), from the slot's `pass` —
the same label a drill-in Pass log tab carries, though a `recover` Pass
has no Pass log and so no tab. A card whose slot carries
no `pass` shows nothing extra.
A card also names the Box's active model, as `role · model` (for example
`worker · claude-sonnet-5-5`), or just the model when no role is known, from
the slot's `model` and `model_role`. It is the exact model id, not the
heartbeat's family label, and follows whichever of the coordinator and its
subagents spoke last. Under opencode the card shows the model alone, with no
role, and only updates when a step finishes, so it can lag the running model
by up to one step. A slot carrying no `model` shows nothing extra.
A slot whose child waits on its PR's CI also shows a `waiting on CI` pill
with its own phase colour, linking in a new tab to the CI run when the slot
carries a `ci_run_url` and to the PR otherwise, from the slot's `ci_wait`,
`pr_url` and `ci_run_url`; a slot carrying no `pr_url` shows no pill. The
live re-render picks it up like any other status field.
A slot whose child is building its Box image shows a `building image` pill
with how long the build has run so far, from the slot's `image_build_since`;
a slot without it shows no pill.

While the Daemon updates itself, the header shows its status file's
`self_update` beside the state pill, with the time in the phase and the
short revision (`rebuilding · 2m 14s`), ticking with the live re-render:
`rebuilding` (phase `building`), `waiting to restart` (`waiting`, which
is why slots sit idle under `--restart-in-place`), or `restarting`
(`restarting`). Only the self-change halt (reason `self-changed: …`)
while the phase is `built`, the default drain, titles the halted banner
as a drain for a self-update instead of `Pool halted`; any other halt
keeps `Pool halted`. Phase `blocked` (the build or its smoke test failed,
so the Daemon deliberately keeps running its previous build) instead shows a
warning banner, distinct from the halted banner since the pool keeps working,
naming the short revision (or `unknown revision`) and the reason (or `no
reason published`). It clears on the live re-render once the phase moves
on, and a Daemon that is no longer running never shows it. A status file with no `self_update`, or in any other
phase, shows nothing extra; one whose `self_update` has no `since` shows
the pill without a timer.

Below them is a history timeline, newest first, of the last 200 child
starts, Box passes, settles (with their outcome and note), backoffs, jams,
breaker trips, halts, self-update steps (including an in-place restart's
handoff), inherited children and Box image builds, read from both
generations of the Events file (see **Events file** under
[Daemon](#daemon)). Other events are left out.
The timeline shows in every case below, so a stopped or restarted daemon
still leaves its history on the page. An absent Events file just means no
history yet; if a generation exists but cannot be read, the page shows
`history unreadable: <error>` above whatever history it could read.

The page updates itself, with no reload. It follows `/events`, a
Server-Sent Events stream, and the Dashboard polls for it every half
second (re-reading the small status file, and following the Events file
by identity and byte offset; no file-watch API). The follower assumes
the Daemon's rename rotation, so truncating the Events file in place
(logrotate `copytruncate`) is unsupported and can lose rows. A
status-file rewrite redraws the header and slot cards, a slot whose phase
changed pulses, and each event appended to the Events file adds a
timeline row, all within about a second. A rotation of the Events file
neither drops nor repeats a row. A daemon that stops, whether its status
file goes away or its pid dies, and one that comes back both show up
live, with no Dashboard restart. While the stream is down the heading
reads "(reconnecting)", and the browser reconnects on its own.

Every time on both pages, the timeline and the Dispatch drill-in's
`started` included, shows in the viewer's own timezone and locale format,
with the zone named; hovering one shows the UTC value the daemon wrote.
Without JavaScript the page shows that UTC value instead. Durations
(uptime, a slot's elapsed time) and times inside a Box log are left as
they are.

**Dispatch drill-in.** Clicking a busy slot card, or a timeline row whose
Dispatch's `child_start` the scan saw, opens that Dispatch's drill-in,
`/dispatch?slot=N&at=T`; a row whose `child_start` lies beyond the two
Events generations gets no link. A slot card pins its own Dispatch from
the slot's `child_start`/`child_start_n` in the status file, so a stale
page or a bookmark still opens the Dispatch the card showed; against a
daemon that predates those fields it links bare `?slot=N`, the slot's
latest. A Dispatch is keyed by its slot plus its `child_start` time:
the drill-in shows the `child_start` on slot `N` at exactly `T` (the
slot's latest when `at` is absent), and a `T` that is not
a `child_start` time on that slot is a 404. Every timeline row links with
the `child_start` time of the Dispatch it belongs to, not its own. Event
times have one-second resolution, so when two `child_start`s on one slot
share a second, `&n=K` picks the one in position `K` (from 0) within that
second; a `K` out of range is a 404. The
drill-in shows the Dispatch's kind, start, revision, issue(s) or Chore, last
phase, outcome and note, and exit, read from the events that followed it
on that slot, and updates them live while the Dispatch runs. Its Child log
tab follows the **Child log** (see under
[Daemon](#daemon)) live: it streams the bytes already written, then
each append, over Server-Sent Events from `/log?path=<child_log>`. It
opens at the end, stops following when you scroll up (a "jump to end"
button resumes), and renders ANSI colour. The Box's stream-JSON lines
(JSON objects with a string `type`) are hidden behind a "show all"
toggle, so the launcher's own lines aren't buried. A named log not yet
created while its child runs reads "waiting for log" and streams once
it appears (one `opened` frame, data the path, clears the note once the
log is created, even before any bytes arrive); once the child has
finished (its slot's `child_finish`, or
a later `child_start`), a missing log reads "log pruned", whether
pruned by hand, never created (say, the Child log could not be
opened), or deleted while being followed. A missing log whose naming
event carries no `slot` (so its finish cannot be tracked) reads "log
pruned" straight away, and so does one whose naming event ages out of
the Events file while the page waits on it. A Pass log path is reused by
later Dispatches of the same issue or Chore, so a Pass log tab also sends its
Dispatch (`slot`, `at` and `n`, as `/dispatch` takes them but with `at`
required) on `/log`. Once
a later Dispatch has named the path, or the file is replaced after this
Dispatch finished, the stream sends what its open file held and then one
`superseded` frame (data: the path) instead of the newer run's bytes; the
tab reads "log reused by a later run, kept as `<path>.prior-run.N`", the
earlier run's copy the launcher moved aside. The later run's `box` event
names only its own phase's log and can reach the Events file after the
launcher has already moved every earlier Pass log of the issue aside, so
for a finished Dispatch the Dashboard also reads the files themselves: a
missing path with a `<path>.prior-run.N` sibling last written at or after this
Dispatch named it, a file modified more than a second after this
Dispatch finished, or a file that grows past the size it had when the
tab opened all answer `superseded` too, never `pruned` and never the
newer bytes. A newer run whose writes all land within that second of
the old finish is not caught by the modified-time check, so its bytes
can reach the old tab until the file grows past the size it opened at.
A `child_start` without
`child_log`, from a daemon that predates Child logs, says it names none.
After it comes one tab per Pass log, labelled with its phase, in the
order the Dispatch's `box` events named them (`pass_log`); a retry that
names the same file again adds no second tab. A Pass log tab follows
its log the same way from `/log?path=<pass_log>`, with the same ANSI
rendering, scroll-back, and notes, but shows every line, since a Pass
log is mostly the Box's stream-JSON. Every log tab, the Child log's
included, streams only while it is shown: hiding it closes the stream
(browsers cap HTTP/1.1 at six connections per host, which a Dispatch
with several fix passes would otherwise exceed), and showing it again
replays the log from the start. Butler Dispatches get the same tabs,
named by their Chore-keyed `box` events. The tab set is live while the
Dispatch runs: the page follows `/dispatch/events` (the Dispatch's own
`slot`, `at` and `n`), so a fix pass or conflict-resolve that starts
after you open the drill-in gets its tab, appended after the others,
without a reload. That stream holds one more connection, and ends once
the Dispatch does (its slot's `child_finish`, or a later
`child_start`); an already finished Dispatch's page opens none. It also
ends if Events rotation drops the Dispatch's `child_start`, and a
`child_start` with no time gets no live tabs.

Slot cards, timeline rows and the drill-in link the issue chip to
`<repo_url>/issues/<n>` (`repo_url` from the status file) and show a `PR`
link from the `settled` event's `pr_url`; both open in a new tab. A Chore
(its Ledger lives in git, with no web URL), a non-numeric tracker key, or a
status file without `repo_url` leaves a plain chip, and a Dispatch with no
PR shows no `PR` link. A busy slot card carries only the issue link, since
the PR is known only at settle (issue #4718).

`/log` serves only a path some `child_start` in either Events generation
names as its `child_log`, or some `box` names as its `pass_log`,
exactly; anything else, a `..` traversal included, is a 404. So a log
becomes unreachable once the event naming it rotates out of the Events
file, and the Dashboard serves nothing else under the checkout.

Four cases are shown rather than hidden. The page reads "no Daemon
running" when the status file is absent or its pid is not live on this
host; liveness is judged by pid, never by taking the lock. A dead pid's
page still shows the last state it published, and any published reason
shows either way, a halt being normally the Daemon's last write before it
exits. A status file that does not parse shows an error banner
with the raw content. A status file at a `schema` this Dashboard does not
understand (see **Status file** under [Daemon](#daemon)) shows a banner
naming both versions — "Daemon schema N, Dashboard understands M: restart
the Dashboard" — and the raw JSON in place of the header and slot views;
a file without `schema` predates the field and reads as schema 1.

**Service unit.** The Dashboard has its own, smaller systemd user unit, given beside the daemon's under [Daemon](#daemon) as **Dashboard service unit**.

## Shell completion

`spindrift` ships bash, fish, and zsh tab-completion, generated from the same
schema as `--help` and the man page: every subcommand in `lib/subcommands.nix`
completes as the first word, every flag (including the `--issue` alias and the
secret `--*-file` and `--*-cmd` flags) completes anywhere after it, a
`--*-file` flag's argument completes as a filesystem path, and the argument of
every non-secret knob declaring `choices` in `lib/env-schema.nix` (such as
`--merge-policy`, `--tracker`, or `--box-access`) completes to its fixed set of
legal values (e.g. `--merge-policy <TAB>` offers `immediate auto manual`).

`dispatch`, `preview`, and `recover` additionally complete their positional
issue-number argument dynamically: `spindrift dispatch <TAB>` queries the
configured issue tracker (honoring the effective `LABEL`, `REPO_SLUG`, and
`ISSUE_TRACKER`) and offers the numbers currently in the dispatchable queue —
zsh and fish annotate each with its title, bash offers the bare numbers.
Every other subcommand completes no issue numbers, `research` included: it
drains a different queue. The query goes through a hidden `spindrift
__complete-issues` sub-verb (not a documented subcommand — it exists solely
for the completion scripts to shell out to) and is bounded by a short timeout:
a slow, offline, or erroring tracker yields no candidates instead of blocking
or erroring your shell mid-`<TAB>`.

**bash.** `nix develop` puts the completion script on
`share/bash-completion/completions` under `spindrift`'s store path; source it
directly to enable it in your shell:

```sh
source "$(dirname "$(command -v spindrift)")/../share/bash-completion/completions/spindrift"
```

**fish.** Same coverage as the bash slice plus a one-line description on every
flag. `nix develop` puts the completion script on
`share/fish/vendor_completions.d` under `spindrift`'s store path; fish's
`vendor_completions.d` convention loads it automatically once that directory is
on `$fish_complete_path`, or copy/symlink it into
`~/.config/fish/completions/spindrift.fish`.

**zsh.** Same coverage (including value completion for enumerable flags), plus a
per-flag description drawn from the same `doc` string, so `spindrift --<TAB>`
shows each flag's one-line purpose alongside its name. `nix develop` puts the
completion function on `share/zsh/site-functions/_spindrift` under `spindrift`'s
store path; add that directory to `fpath` before `compinit` runs:

```sh
fpath=("$(dirname "$(command -v spindrift)")/../share/zsh/site-functions" $fpath)
autoload -Uz compinit && compinit
```

## Unattended runs

For a standing pool that keeps working the queue unattended, the daemon is the
recommended path — see [Daemon](#daemon), and **Service unit** there for the
systemd unit, the restart policy, and how to size the stop timeout. The
scheduled-invocation shapes below suit a bounded, one-shot wave instead.

`spindrift dispatch` is just a command, so wrap it however you schedule things —
`cron`, `launchd`, a systemd timer, or a CI job on a Linux runner (where the
image builds with no Linux-builder dance). In non-interactive contexts invoke the
CLI by its store path or via `nix run .#default -- dispatch` rather than relying
on a dev-shell PATH.
