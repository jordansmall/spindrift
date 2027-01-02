# spindrift

A nix-based harness that launches waves of headless coding agents into
disposable, nix-built containers — one per issue. Which agent CLI, which issue
tracker, which code forge, and which container runtime are all build-time seams
(**Driver**, **Issue Tracker**, **Code Forge**, **runner**), so nothing below is
specific to one vendor. This glossary pins the vocabulary of the harness and the
parties around it.

An entry is a definition, the distinctions that keep it apart from neighbouring
terms, and an `_Avoid_` line of names not to use. It carries no file paths,
function names or issue numbers; those belong in doc comments, ADRs and
`docs/reference.md`. Operator-facing vocabulary is not a code pointer and stays:
env knobs, CLI commands, marker grammar, state and variant names, Nix row
fields, flake app names, and the paths an entry defines. A `_Was_` line names a
former name only while it still circulates. Entries are grouped by area, so a
reader can load only the sections they work in.

## Parties and roles

**Harness**:
spindrift itself — the flake, the launcher, and the in-container `box` program that
together build the image and launch agent waves. The thing being imported.
_Avoid_: tool, framework, runner (the runner is specifically the container).

**Operator**:
The person who runs the Harness against a Target repo: they maintain the
Consumer flake, supply its credentials and commit what it accepts from a
Connector. Never the Connector's author, and never the Agent.
_Avoid_: user, admin, maintainer (that is a role on the Target repo).

**Target repo**:
The repository whose issues the agents work. Always cloned fresh inside the Box
from a [[Host-seeded mirror]] of a git *remote* — `REPO_SLUG` on GitHub under a
`github` Code Forge, or a plain remote URL under a `git` Code Forge — never
read from a host checkout. So
it stays a distinct role from the Consumer flake even when they are the same repo.
_Avoid_: source repo, project repo.

**Agent**:
A single headless Driver process — `claude -p …`, `opencode run …` or
`pi --print …`, run with permission prompts skipped — working one issue
inside one container.
The Agent is the running process; the Driver is which CLI it is.

**Filer**:
The opt-in subagent role (beside the scout and reviewer) that turns findings
into issues on the Issue Tracker. Three callers: the work loop hands it the
non-blocking review findings escalated for a human (not the whole
Non-blocking section: cheap, in-scope findings are fixed inline in the same
effort, and only design trade-offs, out-of-scope work, or too-large changes
reach the Filer); a [[Research dispatch]] hands it the run's [[Research
finding]]s; and a [[Butler]] Box hands it the [[Chore]] findings it relays.
One issue per surviving finding, deduplicated against previously filed
findings in any state. Its issues carry a provenance label naming the caller
(work loop, research, or butler) and are never dispatchable by its own hand: a
human promotes them, preserving the rule that a human is the launch button
(the one opt-in exception, host-side [[Butler]] auto-promotion, is in
[docs/reference.md](docs/reference.md#butler)). Filing is best-effort: a
Filer failure never blocks the PR or alters the outcome. Provisioning it (a
roster model) is the sole switch for the work and research callers, and a
prerequisite for the butler. Off by default.
_Avoid_: triager (it does not triage), reporter (collides with outcome
reporting).

## Configuration

**Consumer flake**:
The downstream flake that imports the Harness and configures it (toolchain,
packages, prompt, settings). A role, not necessarily a separate repo — it may be
the same repo as the Target repo.
_Avoid_: client, user repo, parent flake.

**Consumer stanza**:
The part of a [[Consumer flake]] and its `harness.env` that one backend row owns,
declared on the row itself as `consumerStanza`: its settings-block knob lines,
its secret stanzas (the row's token variable and its [[Connector]]'s credential
knobs, the secrets each in `<NAME>_CMD` form and the non-secret ones as plain
values), its flake-input stanza and its module import.
`nix run .#regen` composes the default env example, the template settings block
and the quickstart table from every row's stanza, and eval fails when a row's
Connector declares a secret knob its stanza omits. Not a prompt fragment: a
[[Conditional fragment]] is a step rendered into an Agent prompt, a Consumer
stanza is configuration a Consumer writes.
_Avoid_: fragment, config fragment, snippet.

**Quickstart**:
The pre-CLI interactive scaffolder — a nix app, not a Harness subcommand — that
takes an operator from zero to a validated, buildable Consumer flake in one
command (ADR 0027). It runs *before* the `spindrift` binary exists, which is
why it cannot be a subcommand. A TTY-only wizard that detects what it can and
asks only the irreducible rest, then finishes through `spindrift doctor` and
`spindrift build`. Refuses to clobber an existing flake without `--force`.
_Avoid_: init, wizard (names the UI, not the role), bootstrap (the launcher's
internal launch-context wiring).

**Batteries flake** / **core flake**:
The root `spindrift` flake, which Consumers import and which composes core
with the first-party Connectors; and core alone, imported as
`github:jordansmall/spindrift?dir=core` by anyone who wants it without them
(ADR 0073). _Avoid_: distro, full flake.

**Row-owned knob**:
A knob declared on the registry row of the one adapter it configures — a
backend's base URL, a runner's network flag, a Driver-only timeout — rather
than in the shared knob schema, which folds every row's knobs in (ADR 0068).
Its Consumer-facing path is unchanged by where it is declared. _Avoid_:
backend setting, adapter option, per-backend knob.

**Launcher input**:
The nix-rendered JSON document that carries every nix-computed value from the
generated wrapper to the launcher through a single `--input` store path: a
`settings` section (the resolved knob values after the Consumer flake's
`settings` are applied) and an `artifacts` section (built references — image
archive, agent files, driver name, …). Knob precedence is document < explicit
CLI flag; a knob env var exits 6 (`config-invalid`; `doctor` exits 2);
ambient env remains only for secrets and launcher→Box plumbing. The document
is the Consumer flake's voice, flags are the operator's per-run voice, env is
secrets (ADR 0020). The document is resolved once into one value, and its
artifacts are typed per Runner family and read from the document only.
_Avoid_: config file (generated, never operator-edited).

## The Driver seam

**Driver**:
The swappable agent CLI baked into the Box. `claude` (the default),
`opencode` and `pi` are the Drivers today. A
build-time seam (one Driver per image, picked beside `runtime`), analogous to
the Forge and runner seams. Each Driver normalizes its tool's quirks at its own
boundary and has two coordinated halves keyed by one name — a nix-generated
in-box half (invocation, agent-config) and a host-side Strategy, shipped as a
Driver Connector (how its Pass log decodes into canonical events, which shared
reader takes its final message, and the few facts the shared readers need).
_Provisional name_ — may be renamed (e.g. "agent harness"). _Avoid_: engine,
backend, tool.

**Strategy**:
A Driver's host-side half, as a declarative literal (ADR 0066): its decoder,
its classify patterns, the facts the shared readers vary on, and its exit
resolution, result event and session flags. The registry builds the Driver
interface from it; a Driver author writes a Strategy, never a reader. It lives
in the SDK, registered by a Driver Connector (`claude`, `opencode` and `pi`
each have one). _Avoid_: adapter, spec, profile, plugin.

**Driver Descriptor**:
The Driver facts the host needs outside the Pass log — its name, whether its
model ids are Provider-namespaced, and its credential rules — generated from
the Driver's Nix row, as the backend Descriptor is from its backend's row
(ADR 0066). A Driver row a Connector contributes from outside core travels in
the launcher input document; the generated Descriptor is the fallback.
_Avoid_: driver config, driver metadata.

**Credential rule**:
One way a Driver can be authenticated: one entry in a Driver row's
`credentials` list, rendered into the launcher's
Driver Descriptor. It names the env vars that satisfy it (any one will do), an
optional `modelPrefix` that gates it to runs where some model tier starts with
that prefix (none means always), a remedy line, and an optional setup command.
The one source for doctor's `driver-credentials` check, the `--secret-cmd`
fallback, and the Quickstart wizard's token step; the reference guide's
per-Driver credential list is checked against it. _Avoid_: credential arm,
auth switch, auth config, secret spec.

**Conformance kit**:
The shared test runner that proves a Driver Connector's Strategy
against the corpus beside it: the goldens, the chunked heartbeat replay, the
[[Stream filter]] check and the credential guard, so each Driver's tests stand
alone (ADR 0066). A stream-filter-only entry point runs only the stream-filter
check and the credential guard, for a Driver whose corpus has no Pass-log
goldens. The Driver seam's counterpart of the forge Conformance contract.
_Avoid_: corpus test, driver test suite.

**Stream filter**:
A Driver's rewrite of its CLI's raw stdout on the way to the Pass log, built
per stream by a Strategy and flushed when the stream ends (an absent one is
the identity). A Connector Driver backs it with guest calls and fails closed on
the first error. The [[Conformance kit]] replays each case's raw stdout whole
and in arbitrary chunkings against its golden. _Avoid_: log filter,
stdout rewriter.

**driverkit**:
The shared leaf package under the Driver seam's host-side half: the canonical
event vocabulary, the readers over it, the Strategy type, and the
[[Conformance kit]].
_Avoid_: driver core, shared driver lib.

**Provider**:
The model backend a Driver talks to. Distinct from the Driver: the `claude`
Driver is effectively locked to Anthropic, while `opencode` is
provider-flexible, so "GitHub Copilot support" is the opencode Driver pointed
at the `github-copilot` Provider, with `MODEL` provider-namespaced
(`github-copilot/…`) — see [opencode Driver: github-copilot Provider
credential](docs/reference.md#opencode-driver-github-copilot-provider-credential).
_Avoid_: model host, vendor, backend.

**driver-exec**:
The in-box, nix-built Go unit that runs one Driver invocation: it spawns the
Driver, tees its stream to the Box log, and returns the Driver's exit code. It
takes its inputs from the handoff file and owns process mechanics only —
invocation data stays with the Driver's nix half (ADR 0009). It runs no settle
phase; those run in the box binary.
_Avoid_: runner (that is the Box isolation seam), wrapper, shim.

## The Box

**box (binary)**:
The in-box Go program ([ADR
0058](docs/adr/0058-the-box-main-is-a-go-program-above-a-generated-shim.md))
the generated shim execs. box starts the Box, orchestrator runs passes,
driver-exec serves a pass, and box then settles the run — the marker nudges,
the outcome backstop, the already-resolved demotion, the lockfile scan and
bundle-out — and exits with the run's code. Bundle-out is the harness-owned
code-out for a Box whose outbox is mounted host-side. Not the Box (the
isolation boundary above).
_Avoid_: entrypoint, post-driver shell.

**Box**:
The disposable per-issue isolation boundary that makes
`--dangerously-skip-permissions` safe. It comes in two flavors, chosen by the
`runtime` knob. An **OCI container**: `podman`/`docker` name the binary
directly; `rancher` is an operator-facing alias for Rancher Desktop's
containerd mode and is the first value that differs from the binary it execs
(`nerdctl`) — the one alias lives in the runner package, shared by adapter
construction and validation. Or a **bwrap sandbox** (`bwrap`): daemonless and
Linux-only, built from no image at all. The flavors are not interchangeable in
their properties — uid mapping, resource limits, and lifecycle naming each
differ — so a statement true of one is not automatically true of the other.
Either way the Box runs one program, `box`, behind a generated shell shim.
_Avoid_: runner (that is the adapter that drives a Box, not the Box), worker.

**Runner Strategy**:
A Box flavor's Go half as one literal exported by its family's package
(ADR 0069): how it runs, stops and lists Boxes, the Runner prerequisites it
brings, and an optional hook that prepares a hot-swapped closure before a Box
binds it. Keyed by family (`oci`, `bwrap`), never by `runtime` value: the
container CLIs one family drives are its own concern. _Avoid_: runtime
adapter, runner kind switch.

**Runner prerequisite**:
A host condition a Box flavor needs before a Box can start — pasta on PATH,
an unprivileged overlay mount, a running podman machine — declared by its
Runner Strategy and checked at launch, by doctor, or both. _Avoid_:
preflight (collides with the stale-base preflight), runner gate.

**Box artifact**:
What a Box boots from: an OCI image named by `repo:tag`, or a bare Nix
store closure (ADR 0069). It decides how freshness identifies and compares
a build, and whether a box-only rebuild can be swapped in without draining.
A Box flavor names the artifact it boots; freshness never asks which flavor.
_Avoid_: image (only one of the two), closure (only the other), build.

**Harness plumbing**:
The language-agnostic tools every Agent needs regardless of the Target — shell,
git, the Driver CLI, jq, CA certs, nix (no forge CLI). Always baked into the
image and always kept on PATH, even when the Agent operates inside the Project
toolchain.
Distinct from the Project toolchain: plumbing is spindrift's, the toolchain is
the Target's.
_Avoid_: base image, harness deps, system tools.

**Project toolchain**:
The Target's language/build tools (rustc, node, sqlx, …). Sourced devShell-first:
when the cloned Target has a usable devShell the Agent operates inside it via
`nix develop` (the default, zero-config path); otherwise it falls back to the
baked `packages` list. Baking is an opt-in *speed* knob — a warm store so the
runtime `nix develop` substitutes nothing — not the primary source (ADR 0014).
_Avoid_: packages, baked toolchain, dependencies.

## The Registry proxy

**Registry proxy**:
The launcher-side authenticating proxy that lets the Project toolchain resolve
dependencies from a private registry without the credential ever entering the
Box (ADR 0044). It holds the credential in launcher memory, attaches it on the
way upstream, and serves the Box an unauthenticated endpoint. A **read-only
mirror**: `GET`/`HEAD` only, each route's credential attached only for that
route's own host, and never carried across a redirect. The Agent can *use* the
channel and can never *read* the secret — the guarantee is structural, not a
denylist, which distinguishes it from the Driver-credential scrub hooks it
deliberately does not reuse. It serves Registry routes and rewrites the URLs a
registry embeds in its responses so they stay on the credentialed path too
(ADR 0045, 0048).
_Avoid_: mirror, cache, credential helper, MITM (say Intercept Binding).

**Credential reference**:
What a Consumer declares to feed the Registry proxy: it names a source (an
env var, a file, a netrc, an `exec` helper, …) and where to read from — never a
value. That is what keeps secrets out of the nix store by construction rather
than by discipline, since nothing secret is ever evaluable. Resolved once at
launcher startup and unset from the launcher's own environment immediately
after, so the ambient environment cannot carry it into a Box; only the earlier
`validate` and `doctor` peeks never unset. A route may omit it to declare an
unauthenticated pass-through (ADR 0045).
_Avoid_: secret, credential (the value itself), token path.

**Registry route**:
One record in the routes file: a private registry the Registry proxy serves,
with its host, auth scheme and Credential reference bound in the *same record*,
so the Box can select a route but can never pair one route's credential with
another's host (ADR 0045). Every route is host-rooted (ADR 0047): it serves the
whole matched host, and every request is checked against a path-set derived
from the Target repo's own committed config, which an optional `allow` list is
the only way to widen, unless a Declared-path route pins the host: its `allow`
list then replaces the derived set instead of widening it. A route may also
carry per-ecosystem declarations for what the repo's committed config cannot
say (ADR 0048), but its credential and
auth scheme are per host, shared by every ecosystem on it. The routes file is a
runtime input (hostnames stay out of the nix store) carrying references, never
values.
_Avoid_: registry config, upstream (alone), credential map, per-ecosystem
route.

**Ecosystem Strategy**:
The one record per dependency ecosystem (cargo, npm, yarn, pnpm, go, gradle,
nuget) holding everything the Harness knows about it: its lockfiles, how to read
its committed registry config, what a Registry route may declare for it, how its
registry's responses are rewritten, and how it is bound to the Registry proxy
(ADR 0048). Each ecosystem's Strategy lives in its own package (the npm
family's three share one), and no consumer spells an ecosystem's name:
consumers walk the Strategies in one registered precedence order. A
capability an ecosystem lacks is simply absent from its Strategy — an absence,
not a stub.
_Avoid_: Ecosystem row, ecosystem support, extractor table, plugin, driver
(that is the agent CLI seam).

**Ecosystem corpus**:
The worked examples that prove one Ecosystem Strategy: small Target-repo trees
with their committed registry config, each with the routes, path-set, binding,
lockfile scan and response rewrites it must produce. The ecosystem counterpart
of a Driver's corpus (ADR 0048).
_Avoid_: ecosystem fixtures, registry test data.

**Route discovery**:
How a routes file gets written without hand-transcription (ADR 0045): it reads
the Target repo's own git-tracked registry config, matches credentials in the
operator's host-keyed stores, probes the auth scheme, and writes Registry
routes (docs/reference.md, "Registry route discovery"). Setup-time only, by the
operator: it is never fed from inside the Box, because Box-influenced route
creation would let an Agent steer a real credential toward any host the
operator's stores hold. `doctor` re-runs it in check mode and reports drift;
the in-Box scan may *warn* that a host is uncovered, never add a route.
_Avoid_: auto-configuration, zero-config, runtime discovery.

**Host profile**:
Advisory knowledge about an upstream registry host product such as Artifactory
(ADR 0071): one value-only row per product, covering things like its default
auth scheme and sibling paths. Read only by Route discovery and `doctor`; the
Registry proxy and route resolution never read it, so the routes file stays the
only declaration surface. Not a Driver's Strategy, which is the agent CLI seam.
_Avoid_: host strategy, host adapter, plugin.

**Binding**:
How a Project toolchain's registry requests are made to reach the Registry
proxy. Two variants, Config Binding and Intercept Binding, chosen by one
setting for the whole routes file, so no Box runs both (ADR 0079).
Everything above the Binding is the same under either: routes, credentials,
the read-only contract and the path-set. Distinct from the Forwarder and the
proxy it reaches.
_Avoid_: adapter, registry config, ecosystem support, binding mode (modes
belong to Config Binding).

**Config Binding**:
The default Binding: the toolchain's configuration is pointed at the
Forwarder's local URL (ADR 0044, 0045), by one in-process engine rather than
per-ecosystem bash phases. Two independent modes, both applied only once the
Forwarder is ready and both skipped when none comes up. Home-level bindings set
env overrides and write user-level config through each tool's own mechanism
(cargo's and Gradle's, for instance) and have no revert. In-tree bindings
textually substitute the host in a tracked config file, hidden from the Agent
by `skip-worktree`; this is the only mode with a revert, run on every exit.
Appliedness is derived from the tree each time, never from state left over from
a prior run.
_Avoid_: config rewrite, URL rewriting.

**Intercept Binding**:
The Binding in which the toolchain keeps its real registry URLs (ADR 0079).
Inside the Box each Registry route's hostname resolves to the Forwarder, and
the Registry proxy terminates TLS with a certificate issued by the Box CA. Only
route hosts are intercepted: all other traffic leaves the Box directly and is
never seen. It needs no per-ecosystem re-pointing, response repointing or
lockfile filtering; rewrite rows still run in observe mode to learn same-host
subtrees, leaving the body unchanged.
_Avoid_: MITM, TLS inspection, transparent proxy, egress proxy.

**Box CA**:
The certificate authority the launcher creates for one Box under Intercept
Binding (ADR 0079). Its private key exists only in launcher memory and is
discarded at Box exit, when the Box's Registry proxy closes; only its public
certificate enters the Box. It is name-constrained to the Registry route hosts,
so it cannot vouch for any other site. One per Box, never shared across a
Dispatch's Boxes.
_Avoid_: root cert, ephemeral cert (the CA is not the leaf), proxy cert.

**Runtime trust table**:
The ecosystem-neutral list of how each language runtime is told to trust the
Box CA (ADR 0079). Keyed by runtime (Node, the JVM, Go, .NET, cargo,
git, OpenSSL-based tools), never by ecosystem, so one row serves every
ecosystem on that runtime. A row is an env var, or one that also carries a
generated artifact (the JVM's truststore). Each Ecosystem Strategy names its
runtime, and Intercept Binding refuses a route whose runtime has no row. The
one deliberate exception to the rule that per-ecosystem knowledge lives on the
Ecosystem Strategy.
_Avoid_: trust store (that is one runtime's artifact), CA config.

**Declared-path route**:
A Registry route served for an ecosystem that has no Ecosystem Strategy: its
path-set is the path prefixes the operator declares, not one derived from the
Target repo's committed config (ADR 0079). Valid only under Intercept
Binding. It may also pin a host a Strategy would derive, in which case its
prefixes replace the derived set and nothing is learned from upstream responses.
Enforcement is the same as for any route.
_Avoid_: Strategy-less route, generic route, pass-through route.

**Forwarder**:
The small in-Box process that presents the Registry proxy's endpoint as a
local TCP endpoint, because package managers take a URL and not a socket.
Under Intercept Binding it carries the toolchain's still-encrypted connection
and reads none of it (ADR 0079).
Transport is probed per Dispatch, not assumed (ADR 0044): `socat` over the
mounted socket where the runtime carries a unix socket across, else secret-gated
TCP from the launcher. That TCP transport binds every host interface, so the
per-run secret is its only gate, and it is mutually exclusive with
`networkMode=no-host-loopback`, which fails the Dispatch loudly. The Binding
engine spawns the Forwarder only if nothing is already listening and probes its
readiness in-process, never through an external convention crossing a process
boundary.
_Avoid_: proxy (that is the launcher-side half), shim, tunnel.

## Trackers and forges

**Issue Tracker**:
The seam that supplies work and carries dispatch state: listing dispatchable
issues, reading an issue's body/title/state, transitioning its Dispatch state,
and posting comments. One of two independent axes (the other is the Code Forge).
Implemented adapters: Connector-backed `github`, `forgejo` (Codeberg the default
instance) and `jira`; plus `local` (issues as files in the Target repo, no
server). The launcher reasons in canonical Dispatch states, never in a backend's
native mechanism.
_Avoid_: issue source, ticketing, backlog.

**Tracker scope**:
The one place an Issue Tracker's issues come from: the issues repo on
`github` and `forgejo` (today always the Target repo), the project on `jira`.
Core derives it and fills the Connector's target repo from it (ADR 0075).
_Avoid_: board, issue repo.

**Issue route**:
The typed selectors that narrow one instance's slice of a shared Tracker
scope to the issues for its own Target repo — `label`, plus any kind the
tracker's row declares (Jira: `component`). The instance ANDs it into every
tracker list and stamps it on every issue it files (ADR 0075). Distinct from
a Registry route.
_Avoid_: filter, JQL, board.

**Content plane**:
An issue's body and comments — the text a Dispatch reads to do its work and
the comment it writes back — as distinct from the Dispatch lifecycle (its
state transitions). The Launcher is the sole writer on both planes; the
subject issue is host-injected as `ISSUE_TEXT` for every tracker, and
reads beyond it are per-tracker — a host-answered verb the Box calls for a
remote tracker, host-injected as well for `local`, whose whole link chain
rides that same var (ADR 0050).
_Avoid_: issue data, payload.

**Review thread**:
An inline review comment on a PR's code line, plus its replies, anchored to
a path, a line and a diff hunk. It is **resolved** when a human marks it
done and **outdated** when the code under its anchor has changed. Only a
human resolves one; spindrift reads an unresolved thread and replies in it,
and never resolves it. Distinct from a review summary, the body of a whole
review, which has no thread to reply in, and from a PR conversation
comment, which spindrift does not read (ADR 0080). On Forgejo (v15 or
later) outdated is unknown, so a thread is shown as outdated-state-unknown
with its diff hunk always rendered; a reply sends the reviewer no
notification before v18; and a review summary is answered by one PR
conversation comment, as on GitHub (ADR 0081).
_Avoid_: PR comment (that is the conversation thread), review comment
(ambiguous between the two).

**Thread disposition**:
The worker's answer to one open [[Review thread]] or review summary:
`addressed`, `declined` with a reason, or `no-response-needed`. The Box
signals it to the Launcher, which posts it as a reply only alongside a
successful push. The in-box reviewer pass blocks on an open thread that has
none, never on a reasoned decline (ADR 0080).
_Avoid_: resolution (resolving is the reviewer's act), verdict, response.

**PR review text**:
The open PR's unresolved [[Review thread]]s and review summaries, which the
Launcher reads when it re-dispatches an issue with an open agent PR and
hands to the Box beside `ISSUE_TEXT`, as untrusted content behind its own
fence and cap. A thread whose last reply is spindrift's is marked as
awaiting the reviewer. It is Consumer opt-in and the label still authorises
it: the [[Content plane]] gains no new trigger (ADR 0080).
_Avoid_: PR feedback (informal), review context, PR comments.

**Automated reviewer**:
A PR reviewer the forge reports as a bot account, such as GitHub Copilot
code review or another installed App. Its feedback lacks the issue's and the
codebase's context, so [[PR review text]] drops it unless the Consumer opts
in. A **bot-only** [[Review thread]], one with no human comment, then reads
as a claim to verify: the worker declines it when unsure, an `addressed`
[[Thread disposition]] needs evidence, and the reviewer pass judges whether
an accepted change was warranted. A thread a human has joined is human
feedback. The `github-actions` App is never read (ADR 0082).
_Avoid_: AI review, Copilot comment (Copilot is one instance), bot comment
(ambiguous with spindrift's own replies).

**Remote / local backend**:
The organizing split on *both* backend axes: whether a backend has a server.
**Remote** backends (`github`, `forgejo`, `jira`; `gitlab`/`bitbucket` as they
land; the `git` code forge) have one, and the Launcher reaches it over the
network. **`local`** has none (git-ignored files, absent from the fresh
clone). Either way the Box holds no forge credential and is
**host-mediated**, but the two axes are host-mediated differently.
On the issue plane the Box's read is host-injected text, not a mount: the
Launcher renders the subject issue into the prompt as `ISSUE_TEXT` (on
`local`, with its transitive linked-issue chain), and the Box never writes
the tracker, emitting a comment for the Launcher to post instead (ADR 0050).
On the code plane the Box clones a read-only mount of the [[Host-seeded
mirror]] and emits a bundle for the Launcher to land (ADR 0033).
These code-plane mounts, plus the writable outbox, remain the documented
exceptions to zero-shared-host-filesystem — the issue plane is not one
of them.
_Avoid_: in-box reachability, online/offline, connected/disconnected.

**Code Forge**:
The seam through which the Harness lands code — the narrow core every adapter
honors with real behavior: agent branch naming, rebase, merge/landing under
`MERGE_MODE`, and a connectivity probe. A second axis independent of the Issue
Tracker, freely combinable with any of them. A git endpoint always exists,
and the Box reaches none directly: it clones a [[Host-seeded mirror]] and
emits its branch as a bundle, which the Launcher pushes to a **remote**
endpoint (`github`, `forgejo`, `git`) or lands host-side on `local`. Four
values:

- `github` — the full flow: open a PR, watch the CI rollup, rebase, merge. Built
  only from the github Connector; one of two values (with `forgejo`) that
  additionally implements **PRForge** (see below).
- `forgejo` — the same full flow (open a PR, watch the CI rollup, rebase, merge)
  against a Forgejo/Gitea instance (Codeberg by default). The second value that
  implements **PRForge**; built only from the forgejo Connector (ADR 0038, ADR 0073).
- `git` — **push-only** to a plain git remote URL (self-hosted git, gitea,
  GitLab-without-MRs, a bare server repo): clone, commit to a per-issue branch,
  push, and stop. No PR, no CI, no merge gate — it implements CodeForge only,
  with no stub methods. `MERGE_MODE` maps to remote pushes — `manual` pushes
  the feature branch; `immediate` pushes straight to the target branch; `auto`
  is the forge's native auto-merge and has no meaning here.
- `local` — **host-mediated**, the code-plane mirror of the `local` tracker
  (ADR 0033): the Box clones from a read-only mount of the Accumulation repo and
  emits its branch as a git bundle through a writable outbox; the Launcher lands
  it host-side by rebasing it onto the per-ticket Integration branch's current
  tip and fast-forwarding — linear history, never a merge commit,
  unconditionally. No network on the code plane. Shares the `git` adapter's
  substrate for everything except landing.

Solo/private use is served either by `local` here (private issues *and* private
local code) or by pairing `git` with `ISSUE_TRACKER=local` (private issues,
published code).
_Was_: "Forge" (a single seam over the Target repo host); split into Issue
Tracker + Code Forge once issues and code host became independent axes.
_Avoid_: GitHub adapter, API layer, client wrapper.

**PRForge**:
The optional PR, CI-rollup, and auto-merge surface split out of Code Forge
(ADR 0013). The `github` and `forgejo` adapters implement it; callers discover
it with a type assertion, the standard Go optional-interface pattern. Settle is
the primary consumer: it resolves `PRForge` once at construction and, when it
is absent, picks the push-only Lander, which skips the CI-wait/merge-gate
entirely.
_Avoid_: PR client, GitHub-only interface.

**Accumulation repo**:
The Launcher-owned bare git repo that the `local` Code Forge (ADR 0033)
accumulates code in — the code-plane sibling of the `local` tracker's issues
directory. Defaults to a directory under the launcher's working directory;
`CODE_FORGE_ACCUMULATION_REPO_DIR` overrides it. The Launcher
auto-creates and seeds it (base branch ref from the operator's local
checkout, offline) at launch and again before every Pass; each seam clones
it through a read-only mount and lands onto an Integration branch inside it.
Deliberately *not* the operator's working checkout: a bare repo has no
checked-out branch, keeps agent refs and objects out of the operator's repo,
and resets with `rm -rf`.
_Avoid_: staging repo, local remote.

**Host-seeded mirror**:
The host-side repository the Launcher seeds before each Pass and mounts
read-only into the Box for it to clone from, so a Pass sees the base as it
stands then. On the `local` Code Forge it is the Accumulation repo; on `git`
it is a scratch mirror of the remote under the launcher's working directory;
on `github` and `forgejo` it is a mirror the Launcher fetches afresh for each
Pass.

**Integration branch**:
The branch in the Accumulation repo where all the seams of one broad ticket
converge, keyed on *each seam's own* local issue's `parent` frontmatter — never
a single knob shared across a run, so a mixed-parent dispatch batch converges
each seam onto its own branch (ADR 0033). An issue with no `parent:` set is its
own broad ticket. Each seam's landing is a host-side rebase-and-fast-forward
onto it, unconditionally linear, never a merge commit; once every one of a
broad ticket's seam issues is closed, the Launcher auto-surfaces its current tip
into the operator's checkout as a local branch named after the ticket — the
operator still publishes the single team PR by hand. Distinct from a seam's
per-issue agent branch, which merges *into* it. A broad ticket may itself be a
tracked issue, but it is never one of its own seams.
_Avoid_: feature branch, epic branch, accumulation branch.

**Verdict**:
Surface's one-line-per-broad-ticket report, `surfaced` or `held`. Not the
[[Review verdict marker]] (a review-loop marker), nor the freshness guard's
classification of a stale Box artifact.
_Avoid_: surface notice, skip reason; naming a freshness outcome Verdict.

**Conformance contract**:
The executable contract for the forge seams: a shared contract suite that
every adapter of a seam interface — the shared test Fake included — must pass,
run hermetically via per-adapter scripted-backend harnesses (the github
Connector over a fake GitHub server, the compiled jira Connector over a fake
Jira server, tempdir local tracker) with seeding and fault-injection hooks. Drift
between the Fake and the real adapter is a test failure rather than a comment.
Three contracts are covered: Issue Tracker, Code Forge and PRForge.
_Avoid_: parity test, integration suite (it is hermetic), mock verification.

## Backends and Connectors

**Backend matrix**:
Issue Tracker and Code Forge are two independent, freely-combinable axes
(`ISSUE_TRACKER` × `CODE_FORGE`). All cells are permitted — the harness does not
reject "incoherent" pairings (e.g. github-issues + no-code-forge); an operator
who selects one owns the consequences. `local × local` is the fully-specified
cell — the **local loop**, both planes host-mediated and offline (ADR 0033),
and the launcher wiring that composes it is part of the local loop, not a term
of its own; `CODE_FORGE=local`'s per-ticket Integration branch assumes a
tracker that supplies a `parent`/epic link, which `local` does today and other
trackers do as their sub-issue links land — an issue with no such link is
simply its own broad ticket rather than an unspecified case.
_Avoid_: preset, profile, mode; local-loop glue, launcher wiring (too vague).

**Backend Strategy**:
An Issue Tracker or Code Forge backend's Go half as one declarative literal
exported by that backend's own package (ADR 0068): how to build and validate
its adapters, how its remote is identified, how the Box sets up its CLI, and
the optional hooks a shared reader calls when present. The Backend
counterpart of a Driver's [[Strategy]]; every binary reaches it through the
Bundle, so no caller spells a backend's name. _Avoid_: backend row (that is
the Nix half), backend registry entry, adapter config.

**Bundle**:
The one package that registers the Strategies spindrift ships — Drivers and
backends alike — and that only the shipped binaries import, so core packages
and their tests never import a concrete adapter (ADR 0066, ADR 0068). The
built-in [[Records digest]]s register from the [[Host bundle]] instead.
_Avoid_: registry (the lookup it fills), plugin set.

**Host bundle**:
The package that registers each built-in [[Records digest]]'s Strategy under
its [[Chore]]'s name. Only the binaries that run the butler sweep import it,
so the Box and `driver-exec` never link settle, tuning or the Records store
(ADR 0070). _Avoid_: host-side bundle (that is the git bundle a read-only
Box's branch is relayed in), butler bundle.

**Connector**:
A backend's or Driver's host half, built as a WebAssembly module and shipped
with its Nix row from its own subflake, and treated as untrusted whoever wrote
it (ADR 0073, proposed). A network backend's Connector translates between the
canonical types and its backend's API through the [[Host call]]s it is
granted; a Driver's Connector decodes Pass-log lines and is granted none.
_Avoid_: plugin, adapter, extension.

**Connector host**:
The runtime embedded in each binary that loads Connectors, grants their Host
calls, enforces their [[Route table]]s, brokers credentials, and fails closed
when a Connector traps, overruns its budget or returns output that fails its
schema (ADR 0073). _Avoid_: plugin host, sandbox (that is the Box's runner).

**Connector sandbox**:
An empty container, started by the runner that starts Boxes, that hosts the
Connector host so a runtime escape lands with nothing to steal: no mounts beyond
the read-only host binary, no network, no credentials. The Launcher sends the
module and receives each `http_request` over the sandbox's attached stdio, and
still enforces the Route table. Required before any third-party Connector runs
(ADR 0073). _Avoid_: Box (that is the agent's container), plugin jail.

**Host call**:
A function the Connector host exposes to a Connector, and the only way a
Connector can affect anything: `http_request` and `http_response_header` for
network Connectors (ADR 0073). _Avoid_: syscall, import, callback.

**Route table**:
The host, method and path patterns a Connector's row declares. The Connector
host refuses any `http_request` outside it, unsent, and attaches the
credential only on a match, so the table is the Connector's permissions
manifest (ADR 0073). _Avoid_: allowlist, scopes.

**Route baseline**:
The file in the Consumer flake that records what the [[Operator]] has accepted
from each Connector: its [[Route table]], its credential and its
[[Git remote declaration]]. A Connector cannot write it, so it cannot accept
its own grant (ADR 0073). _Avoid_: allowlist, lockfile, accepted routes.

**Git remote declaration**:
The web base a forge Connector's row declares, from which core alone builds
the URL its git pushes to: a literal https origin or the name of an
Operator-set knob, declared as the row's `gitRemote` or `gitRemoteEnv` field
(ADR 0073).
_Avoid_: clone URL (core derives that), remote (the git remote itself).

**First-party Connector** / **third-party Connector**:
A Connector shipped in the [[Batteries flake]], or one from anywhere else.
Both are untrusted at run time; they differ in what the Operator must accept
before one runs, since pinning the Harness already accepts the first kind
(ADR 0073). _Avoid_: built-in Connector (a [[Built-in backend]] is native and
has no Connector), official, community.

**Connector runtime**:
The one value a binary builds to own every Connector it uses: the backend
rows' sessions, the credentials, the [[Connector sandbox]]es and the Driver
rows with the Driver set they yield, with one shutdown. The Launcher and the
daemon build theirs from the input document; the Box-side programs build one
from the Box's row file, which loads only first-party Driver Connectors, in
process (ADR 0073). _Avoid_: Connector host (that loads and polices one
Connector), registry, bootstrap.

**Built-in backend**:
A backend that stays native in core because it needs capabilities Connectors
are denied: `local` (filesystem) and `git` (git operations) (ADR 0073).
_Avoid_: bundled backend (every first-party backend is bundled), core adapter.

**Connector protocol**:
The versioned contract between the Connector host and Connectors: the
handshake, the Host calls and the canonical types. It is semver `0.y.z`,
independent of spindrift's release version; core supports the current and
previous `0.y` (ADR 0073). _Avoid_: SDK (the Go convenience over it), ABI.

## Dispatch and its lifecycle

**Dispatch**:
The per-issue or per-Chore execution, from claim to verdict: every Box
launched for one issue or one [[Chore]] sweep — initial run, fix passes,
conflict-resolve — plus its results and its Driver-cache entry. The thing
whose states the Dispatch lifecycle names; distinct from the Driver's
resumable conversation session, which the Driver-cache entry preserves
across a Dispatch's fix passes.
_Avoid_: session (collides with the Driver's conversation session), run, job.

**Dispatch Disposition**:
The opaque value a Dispatch's run and fix return: a Result payload tagged
skipped, failed or succeeded, reachable only through a route call that takes
an arm per kind. Skipped means another run already holds the issue; it is a
successful no-op, never a failure. Unrelated to the freshness guard's own
Disposition, its classification of a stale Box artifact.
_Avoid_: bare "Disposition" (ambiguous with the freshness one), success flag.

**Dispatch kind**:
The axis naming what a Dispatch delivers: `work` (the original kind — lands
code through the Code Forge), `research` (lands a verdict and enrichment
comments on the Issue Tracker; never touches the Code Forge), `butler`
(sweeps one [[Chore]] and files findings; keyed by Chore, not issue), or
`recover` (re-lands a finished work Box's stranded outbox bundle, or adopts an
issue labeled `agent-recover`, through the work merge gate; keyed by issue;
runs no Box; scheduled by the [[Daemon]], or run by hand as bare
`spindrift recover`). The separate `agent-recover-trigger` label only fires
the Actions and Forgejo recover workflows, which name their issue; queue-mode
recover ignores it. Kinds share the canonical Dispatch lifecycle; on a
label-backed tracker each kind maps the states to its own label family. A fifth
kind, `security` (ADR 0083), triages the forge's alerts, keyed by
[[Security source]]: see [[Security kind]].
_Avoid_: mode, dispatch type, pipeline.

**Dispatch key**:
The one value naming what a Dispatch works: an issue number for the `work`,
`research`, and `recover` kinds, or a [[Chore]] name for the `butler` —
never both, never neither. It renders as the bare issue number or `butler-`
plus the Chore name, and that text is the Box name, log path, claim, and the
outcome line's `issue=` field. The report record, [[Daemon]] event,
slot flight, and Box env builder all carry it.
_Avoid_: issue number (for a butler run), Dispatch ID, subject.

**Breaking series**:
The run of releases that may not break the public contract against each
other: pre-1.0, releases sharing a minor; from 1.0, releases sharing a major.
Builds in one series can share a working directory (VERSIONING.md).
_Avoid_: compatibility window, release line.

**Dispatch Record**:
The durable stored row for one [[Dispatch]] (ADR 0061): who claimed what
and when, what ran (revision, model per role, template hashes, knob
snapshot), what each pass cost and said, and how the host settled it (its
[[Settle reason]]).
Ingested from Pass logs into a per-root SQLite store and read by `spindrift
stats`; it outlives the logs it came from. Inferred when backfilled from
logs that predate the `dispatch_start` stamp.
_Avoid_: run, run record, trace.

**Record ID**:
The name of one [[Dispatch Record]]: `<kind>:<Dispatch key>@<claim time,
UTC>`, stamped by the host in `dispatch_start` and derived the same way
from the first timestamp of an inferred Record's log. Distinct from the
[[Dispatch key]], which names what a Dispatch works and repeats across
attempts.
_Avoid_: Dispatch ID, run ID.

**Stop signal**:
The first operator signal to a Launcher or a Daemon: launch nothing further,
let in-flight work drain to its own conclusion.
_Avoid_: drain (the effect, not the request), graceful shutdown, SIGTERM (the
mechanism).

**Abort signal**:
The second operator signal, after a [[Stop signal]]: reap every in-flight Box
and release its claim. The release returns the issue to
`Dispatchable`, never `Failed`, leaves pushed branches and open PRs in place,
and posts a comment linking them so a later re-dispatch can adopt rather than
collide.
_Avoid_: escalation (the transition from Stop to Abort, not the request),
kill, SIGINT (the mechanism).

**Dispatch lifecycle**:
The canonical dispatch states the launcher reasons in, independent of how any
one Issue Tracker stores them: `Dispatchable` (a human marked the issue ready —
the launch button) → `InProgress` (a Box has been dispatched; re-runs skip it) →
`Complete` (the agent has nothing left to do — its landing path has settled:
a merged/handed-off PR on a PR-capable Code Forge, a landed branch when the
Code Forge is push-only/absent, or a posted verdict for a research dispatch),
`Failed`
(the Box crashed, or never reached green within its fix budget; human triage,
re-transition to retry), `Recoverable` (stranded but salvageable work on a
push-only `local` Code Forge; see [[Recoverable]]), or `Ambiguous` (a work Box
stopped `status=ambiguous` because the pre-implement gate found the spec
contradictory; never `Failed` — a human resolves the spec and re-triggers).
Each Issue Tracker adapter maps these states to its native mechanism:

- `github` and `forgejo` — labels (`ready-for-agent` → `agent-in-progress` →
  `agent-complete`/`agent-failed`, or `agent-ambiguous-spec` for `Ambiguous`),
  swapped by adding the new label and removing the old; neither has statuses.
- `jira` — a configurable status mapping (state → that project's workflow status
  name/id), since there is no universal Jira workflow to assume; when a state is
  unmapped, or the mapped transition isn't available on the issue's current
  workflow, falls back to swapping a Jira label for that state (mirroring
  the label trackers) so the lifecycle always makes progress.
- `local` — a `state:` field in the issue file (frontmatter), rewritten in
  place; it is also where [[Recoverable]] lives, as a frontmatter marker rather
  than a real label. Independently, a local issue also carries a native
  open/closed axis (a `closed:` field, absent = open), the same way a GitHub
  issue is open/closed independent of its dispatch labels; it is driven not by
  the launcher's lifecycle but by [[Reconcile]] (ADR 0029).
_Was_: "Label lifecycle" — labels were GitHub's storage mechanism, mistaken for
the states themselves.
_Avoid_: status, queue, state machine.

**Dispatch order**:
The order in which the Issue Tracker hands work to the launcher —
oldest-first, which is now the *tiebreaker within a [[Dispatch priority]] tier*
rather than the whole rule: priority is the primary sort key, oldest-first the
secondary. Issue identity is an opaque string to the launcher, so it never
parses or compares IDs numerically; each Issue Tracker adapter returns issues
already in canonical oldest-first order using its own order key: `github` =
issue number, `jira` = created time, `local` = a `created` frontmatter
timestamp — and the launcher applies the priority sort over that order once,
centrally.
_Avoid_: issue number, sequence.

**Dispatch priority**:
The primary sort key over the dispatchable pool, layered above [[Dispatch
order]]: ready issues are ordered by priority tier first, oldest-first *within*
a tier. Four tiers — Critical > High > **Normal** > Low — where Normal is the
default an *unlabeled* issue occupies, so priority both boosts (Critical/High)
and buries (Low) relative to the untouched middle. Carried by a disjoint,
`agent-`-namespaced label family that each Issue Tracker adapter resolves into
one canonical value on the returned issue — the same shape as dispatch-state
labels becoming a canonical [[Dispatch lifecycle]] state — so the launcher
sorts once, centrally. Strictly a sort key: it never overrides a dependency
edge (a blocker runs before its dependent regardless of tier and does **not**
inherit its dependents' priority — a [[Wave]]'s ready set is ordered by each
issue's own tier), never authorizes a dispatch (an issue still needs the
launch-button label), and applies no aging (ADR 0040) — lower tiers starve under
sustained higher-tier inflow, which *is* the meaning of a low tier.
_Avoid_: severity (an issue-quality axis, not a dispatch-order axis), rank,
weight, SLA.

**Wave**:
One batch of Dispatches launched concurrently. With no blocker edges the whole
ready-set is a single wave; declared edges split a run into dependency waves.
Edges come from each Issue Tracker's native dependency relationships where it
has them, falling back to body refs; native wins whenever it's non-empty and the
two are never merged. Every dispatch invocation runs at most one wave (ADR
0019): `MAX_PARALLEL` caps the concurrent Boxes within it and `MAX_JOBS` its
size. Held issues stay on the dispatch label and are picked up by the next
invocation — a driving loop (the [[Daemon]], CI, or a human re-running) drains
a dependency graph wave by fresh wave. No label-based gate serializes issues;
ordering is purely by dispatch order and blocker edges.
_Was_: "fan-out" — the launch act and the batch carried two names; unified on
the batch noun.
_Avoid_: fan-out, batch (as loose prose for a wave), round.

**Readiness**:
The query seam answering "may this issue dispatch now, and if not, why"
before anything launches: per-issue blocker status (ready / blocked-by /
check-failed) with the native-vs-body source tags carried through. The
pre-dispatch consumer, `preview`'s blocker annotations, uses it; the wave
engine keeps its own internal gate, which always runs — a caller that has
already resolved readiness through this seam simply hands back an empty
blocker graph, so the gate has nothing left to check rather than
needing to be told to skip it.
_Avoid_: blocker check, gate (that is the engine's internal act), preflight
(collides with the stale-base preflight).

**Driving loop**:
The outer loop that re-invokes the launcher, owning what a single invocation
structurally cannot: advancing the checkout, rebuilding the image, and
deciding whether to run again — the thing that outlives a single launcher
invocation. ADR 0019 makes the invocation the image-freshness boundary, so
every driving loop exists to supply the other half of that boundary.
Instances differ by who decides to re-run — the
[[Daemon]], a workflow (CI), or an operator
re-running by hand — not by what the role is.
_Avoid_: scheduler, cron, supervisor, runner (that is the Box sandbox seam),
harness, orchestrator (the in-box review role). Note "daemon" names one
instance ([[Daemon]]), never the role itself, and never the container-runtime
daemon the bwrap runtime is "daemonless" of.

**Recoverable**:
A first-class terminal lifecycle state (ADR 0039) a `CODE_FORGE=local`
push-only Dispatch reaches when its work is stranded but salvageable: a bundle
is in the outbox and the driver's advisory self-report says success, yet no
genuine `status=ready` [[Outcome line]] ever settled it. Settle transitions
into it *instead of* `Failed`, so the deliverable is neither auto-landed on an
unauthenticated signal nor lost to the `Failed` triage queue. [[Reconcile]]
skips it, so it is never silently re-dispatched; `spindrift recover` is what
lands it. The operator's action becomes *recover*, not *restart*.
_Avoid_: stranded, salvageable, failed-recoverable (it is a state of its own,
not a flavor of `Failed`). "Stranded" is a different set ([[Stranded]]).

**Stranded**:
An issue in progress on the work route whose claim marker is present in this
working directory and whose per-issue lock is free (`demand`'s `marked_free`
group): its launcher died before settling. Unlike [[Recoverable]], which
settled with work to land, it never settled at all. With nothing to salvage,
recover releases it back to dispatchable (Settle reason `released`) rather than
parking it failed. Recover counts each such release in the [[Release record]].
`spindrift recover --include-stranded` adopts it, and
`spindrift demand --include-stranded` counts it.

**Recover**:
The operation of landing or releasing work a launcher left behind, ending
landed, released or parked. It takes a [[Recoverable]] issue's outbox bundle,
an agent-failed issue's relayable bundle or open PR, a trigger-labeled issue,
or a [[Stranded]] issue. Which issues it takes, in what order and why one is
skipped are a [[Recover plan]]'s to say. Distinct from [[Reconcile]], which
never lands code.
_Avoid_: retry, resume, salvage.

**Recover plan**:
What recover would do with one issue and why: a take verdict, or the reason it
is not taken (lock held, open PR, unreviewed, nothing to recover, backing off,
give-up pending, gave up), plus the evidence the verdict rests on. Making one
is read-only: it writes nothing to the tracker or any record, and only takes
and drops claim locks. `spindrift demand` counts the plans that say take, and
the queue scan takes the first, so the two cannot disagree about which issues
are eligible.
_Avoid_: recover dry run, recover preview.

**Attempt record**:
The per-issue count `spindrift recover` keeps of failed landings of one
issue's outbox bundle. It is keyed to that bundle: a new bundle is a new Box
run and starts the count over. It drives backoff between attempts and, at the
configured attempt cap, the give-up that parks the issue on agent-failed. A
landing that settles clears it. Distinct from the [[Release record]], which
counts strands, not failed landings.
_Avoid_: retry counter, recover state.

**Land**:
A [[Recover]] outcome: the issue's work landed, through an adopted open PR or
a relayed outbox bundle, and the issue settles as complete. It clears the
issue's [[Release record]]; a failed issue's land also clears its
[[Attempt record]].

**Release**:
A [[Recover]] outcome for a [[Stranded]] issue with nothing to salvage: it goes
back to dispatchable with a comment, and the [[Release record]] counts the
strand.

**Park**:
A [[Recover]] outcome: the issue goes back to agent-failed with a status note.
A failed landing parks with its [[Attempt record]] bumped, so a later queue
recover retries it after the back-off; a [[Stranded]] issue parks for a human
once its [[Release record]] reaches the bound, which clears that record.

**Release record**:
The per-issue count of consecutive strands ([[Stranded]]). Each time
`spindrift recover` releases a Stranded issue with nothing to salvage back to
dispatchable it bumps the count; at the configured attempt cap it parks the
issue on agent-failed instead, so a launcher that dies on every dispatch
cannot loop forever. A live launcher settling the issue clears it, so only
consecutive launcher deaths count. A failed tracker write during release or
park restores the prior count. Not the [[Attempt record]], which is keyed to
an outbox bundle.
_Avoid_: stranded record, strand counter.

**Research dispatch**:
A Dispatch whose Agent (the "researcher") reviews a posted issue from inside
the Box — exploring the Target repo for real context — then posts an
enrichment comment and a verdict. Advise-only for code: the Agent itself
never promotes an issue to dispatchable and never closes one. Promotion stays
human-only, preserving the rule that a human is the launch button. A `reject`
verdict's label closes the issue tracker-side, not from the Box: on `github`
as not planned, and on `forgejo` with the label alone recording why
([ADR 0022](docs/adr/0022-research-is-a-dispatch-kind.md)'s amendment). On any
other tracker, and for every other verdict, a human acts on it. The
researcher's one write power beyond the verdict comment is filing [[Research
finding]]s as new issues through the [[Filer]] — host-mediated, never a
Box-side tracker write. Verdicts are a closed set carried by `Complete`:
`recommend` (relevant, enriched, ready to promote), `reject` (false
positive, not worth doing, or duplicate — reason in the comment; also the
natural close for a survey-style ticket whose deliverable was its filings),
`unclear` (relevance needs answers only a human has; answer, then re-apply
`agent-research-trigger` to re-research). Filing is orthogonal to the
verdict — any verdict may carry filings, enumerated in the verdict comment.
A crashed or verdict-less Box is `Failed`, never a verdict; a filing
failure never is — the finding falls back inline into the comment.
_Avoid_: triage (the human action on `Failed` issues), scout (the in-box
subagent role).

**Research finding**:
A discovery a [[Research dispatch]] makes beyond its verdict — a bug, a
missing feature, a chore — durably visible in exactly one of two places:
filed as its own issue through the [[Filer]], or, when filing fails, inline
in the verdict comment (title and summary), so no finding is ever silently
lost. A filed finding carries the `agent-research-finding` provenance label,
an optional type from a closed set (bug / enhancement / chore) mapped to
labels by the host — the Box never names a label — and a backlink to the
source research issue. Like every agent-filed issue it is never
dispatchable by the agent's own hand; a human promotes it.
_Avoid_: research issue (ambiguous with the issue being researched),
side-effect issue, enrichment (that is the comment's context, not a new
issue).

## The Butler

**Butler**:
A third Dispatch kind (ADR 0056) that keeps a Target repo tidy on its own
initiative: one advise-only Box scans one [[Chore]] and files what it finds
through the [[Filer]]. Keyed by chore, not by issue — nothing labels it into
being; the one-shot `spindrift butler` command runs it — itself picking a
due Chore, or one named on `--chore` — and the [[Daemon]] runs it in its
idle tier, only when no dispatch or research work is waiting. Advise-only
for code; an opt-in, host-gated subset of its findings may be filed already
dispatchable (`maxPromotionsPerDay`, default 0 — off). A further opt-in,
host-gated subset may be landed by the host itself as a patch PR (ADR 0057;
`maxPatchesPerDay`, default 0 — off). The Box only reports; the host alone
promotes or patches.
_Avoid_: sweep, patrol, scheduler, cron, audit.

**Chore**:
One standing topic of upkeep a [[Butler]] works — bugs, refactors,
documentation drift — with its own interval and the classes of finding it
may promote. Working name.
_Avoid_: lens, task, job.

**Ledger**:
A [[Chore]]'s durable record in the Target repo: the history of every
Butler run on it — how far it has swept, where it is in the tree, what it
filed and spent, which the daily budgets are totalled from — and the claim
that stops two runs working the same chore at once. It holds state only:
the checkout a Butler scans is not part of it.
_Avoid_: state file, log (the Box log), report.

**Tuning**:
The [[Chore]] that scans history instead of code (ADR 0062): it reads a
[[Tuning digest]] of recent [[Dispatch Record]]s and files findings about
the prompts, models, and knobs behind them. Its cursor is a [[Record ID]],
not a commit. It only proposes tuning, never applies it: it never
promotes or patches, and a PR closing one of its findings always merges
by hand.
_Avoid_: retro, retrospective, self-improvement loop, tuner.

**Scope source**:
What a [[Chore]] sweeps and what its Ledger cursor counts (ADR 0070): the
tree, with a commit for a cursor, the Dispatch Records store, with a
[[Record ID]], or the forge's open [[Security alert]]s, with an [[Alert
disposition]] per alert in place of a cursor (ADR 0083). A Chore's catalog
row names its scope source. A Consumer-declared Chore is always
tree-scoped. _Avoid_: chore mode, chore type, scope (alone: that is the
slice one sweep covers).

**Records digest**:
The host-rendered input a records-scoped [[Chore]] argues from: a
size-capped summary of the Dispatch Records past its cursor, with anchors
its findings cite and the host checks at settle (ADR 0070). Each such Chore
brings its own; the [[Tuning digest]] is the first. _Avoid_: digest
(alone), report, records dump.

**Tuning digest**:
The [[Tuning]] Chore's [[Records digest]]: the fixed, size-capped summary of
Dispatch Records the host renders for one sweep: the new window against a trailing baseline, with the
per-role cost and outcome table, splits, outliers, prior tuning findings,
and fenced verdict evidence. Every row carries its sample size and an
anchor that findings cite. Stored host-side, it is never pushed with the
[[Ledger]].
_Avoid_: snapshot (alone), report, stats dump.

## The Security kind

**Security kind**:
A Dispatch kind that triages the alerts a forge raises about the Target
repo: one advise-only Box judges the alerts of one [[Security source]] and
files findings through the [[Filer]], each filed under `agent-security-finding`
and linking the alerts it cites. Keyed by source, not by issue. It
never fixes anything and never dismisses an alert: the work kind fixes,
and a human dismisses. A finding stays advise-only unless the host promotes
it, as it does a [[Butler]] finding, under a per-source class allow-list and a
daily budget; the host also gives it a [[Dispatch priority]] label from its
alert's severity.
_Avoid_: security agent, scanner (spindrift runs none), vulnerability bot.

**Security source**:
One family of [[Security alert]]s the [[Security kind]] works, with its own
[[Ledger]] and classes of finding. `dependency` and `code` are the built ones; a
Consumer cannot declare another. It is to the Security kind what a [[Chore]] is
to the [[Butler]].
_Avoid_: source (alone: see [[Scope source]]), Chore, feed, scanner.

**Security alert**:
A forge's standing report of one vulnerability in the Target repo: a
dependency with a known advisory, or a location in the code a static
analysis flagged. A leaked-secret alert is not one: spindrift never reads
those.
_Avoid_: vulnerability (the alert is the forge's claim, which may be
wrong), finding (that is what spindrift files), Dependabot alert (one
forge's instance).

**Fix PR**:
The pull request a forge opens on its own initiative to resolve a
[[Security alert]], such as a Dependabot bump. The [[Security kind]] leaves
an alert alone while its Fix PR is open and not failing.
_Avoid_: Dependabot PR (one forge's instance), bump PR, security update.

**Alert disposition**:
What the `alerts` [[Scope source]] last did with one open [[Security
alert]], kept in its [[Ledger]]: `filed` under a finding issue, `deferred`
to its [[Fix PR]], or `below-grace`, waiting for the forge to open one. An
alert that is no longer open loses its entry.
_Avoid_: bare "Disposition" (see [[Dispatch Disposition]]), alert state.

## The Daemon

**Daemon**:
The shipped unattended [[Driving loop]]: `apps.daemon`, generated per-Consumer
beside `apps.default`. It holds `MAX_PARALLEL` slots and fills
each with one single-Box launcher invocation pinned to a fetched revision,
drawing from every configured [[Dispatch kind]] — `work`, `research`,
`butler` once `BUTLER_CHORES` enables a [[Chore]], and `recover` where a
read-only Box relays an outbox bundle — against that one pool; a kind
selector (`dispatch`, `research`, `butler`, `recover`) narrows it to that
one kind.
This makes it the owner of dispatch concurrency, superseding continuous
dispatch — deprecated in its favour, but kept for operators who want no daemon.
It supervises and re-invokes; it never runs a Box itself. It learns whether a
kind has work from that kind's
[[Demand]], never by spawning a child to find out (ADR 0059). Distinct from the
*container-runtime* daemon (podman/docker) that the bwrap runtime is
"daemonless" of: spindrift's Daemon is runtime-agnostic and drives a bwrap
harness as readily as an OCI one.
_Avoid_: continuous dispatch (the deprecated in-process pool), service,
scheduler, supervisor, dogfood loop.

**Demand**:
A [[Dispatch kind]]'s cheap answer to "is there work", read by the [[Daemon]]
itself (ADR 0059): for a tracker kind, `Ready`, the count of open issues
wearing its dispatchable label, probed per Issue Tracker at a flat interval
(an ETag'd page on github, `x-total-count` on forgejo, a directory scan on
local, a zero-row search or an approximate count on jira); for the butler,
the instant its next [[Chore]] is due, reported by its last child. Advisory
only: the child still discovers and claims, and `Ready` counts labelled
candidates, not dispatchable ones — blockers and overlap still surface as a
jam. `spindrift demand`'s `ready` differs: it counts dispatchable issues, after
blockers and overlap.
_Avoid_: queue depth, backlog, pending.

**Start budget**:
The most children of one [[Dispatch kind]] the [[Daemon]] lets into discovery
at once: `Ready` from its [[Demand]] minus the slots already starting that kind
but not yet claimed. One queued issue starts one child, not one per free slot;
a claim releases the budget and the kind is re-probed.
_Avoid_: quota, reservation (that is `RESEARCH_RESERVATION`'s slot preference).

**Awake window**:
The daily wall-clock span during which the [[Daemon]] may *start* a launcher
invocation, expressed as one `start-end` string in an explicit timezone, never
inherited from the host. A window whose end precedes its start wraps past
midnight — the overnight case is first-class, not an error. It gates starting
work only, never stopping: a Box in flight when the window closes runs to
completion, and so does the settle that follows it, because killing work
already paid for saves nothing.
_Avoid_: schedule, cron window, uptime, business hours, quiet hours (it names
when the Daemon is permitted to act, not when the repository is quiet).

**In-place restart**:
The [[Daemon]] replacing its own build with a newer one without giving up its
running children: it becomes the successor in the same process, so every
child it started stays its child and keeps its Slot. Opt-in, with the
`--restart-in-place` flag; the default answer to the Daemon's build moving is
still to drain and exit (drain mode). Either way the successor is built and
proven to start before the old build lets go, so a successor that cannot run
leaves the old one running. A resumed successor that refuses to start hands
its children back to the old build (a rollback; ADR 0063).
_Avoid_: hot reload, self-update (names the outcome, not which mechanism),
adoption (no child is ever orphaned to adopt), detach.

**Events file**:
The [[Daemon]]'s event stream persisted beside its status file, capped and
rotated, so the history survives however the Daemon is supervised — under
systemd, in a foreground terminal, or anything else. The stream on stdout is
unchanged; the file is a second home for the same lines. The status file is
the present; the Events file is the history. Its shape is the [[Dashboard]]'s
contract, versioned and pinned by a fixture the Daemon itself writes
(ADR 0060).
_Avoid_: journal (that is systemd's copy, absent outside systemd), audit log.

**Child log**:
One Daemon child's own output — the launcher's side of a Dispatch: build,
claim, Box start, settle, CI polling, merge gate, outcome — written straight
to a file the child's start event names. The only record of a Dispatch that
failed outside its Box. Distinct from a [[Pass log]], which is the agent's
side.
_Avoid_: runner log (the runner is the Box isolation seam), daemon log, box
log.

**Dashboard**:
A read-only view of one [[Daemon]]: its slots and their phases, the Dispatch
each busy slot is working, the recent history from its [[Events file]], and
each Dispatch's [[Child log]] and [[Pass log]]s. It never picks, starts,
stops, or settles anything, and it reads only what the Daemon already
publishes — never the Daemon's internals. The name is the role, not the
rendering: a web page and a terminal view are both the Dashboard.
_Avoid_: monitor, console, UI, status page.

**Published surface**:
Data spindrift writes for readers outside its own process tree and promises
to keep readable: the status file, the [[Events file]], `daemon status`,
`stats --json`, the Demand record, and the Runtime-only result of `doctor
--runtime-only` (ADR 0074), and the report pipe of a dispatch child with its
exit codes (ADR 0084). Each record stream carries a schema integer and is
pinned by a fixture its producer writes; the exit codes are a table in
[Dispatch exit codes](docs/reference.md#dispatch-exit-codes) instead.
Anything else spindrift writes is internal, however readable.
_Avoid_: API (that names code), output, artifact, public data.

**Reconcile**:
The bookkeeping sweep that makes recorded state match Code Forge reality. On
the `local` tracker it sets a local issue's native open/closed axis — the sole
authority that closes a landed local issue (ADR 0029) — and, behind a composite
death signal, resets an orphaned `InProgress` to `Dispatchable`. On any
PR-capable Code Forge, whatever the tracker, it also records late merges so
`spindrift stats` counts the landing. Observational: it never lands code.
Auto-invoked at the end of a `dispatch` run that names no issues, and available
standalone (`spindrift reconcile`) for the between-runs cases: a runner that
died, or a PR in approval limbo. [[Recoverable]] work it skips; landing stays
with `dispatch` and the explicit `recover` gesture.
_Avoid_: sync, sweep, cleanup, recover (the operator's explicit per-issue
adopt-and-merge gesture, a different act).

## The prompt contract

**Guardrail prompt**:
The harness-owned prompt carried in the system slot of every harness-issued
Driver invocation, stating the trust boundaries to the model: issue bodies and
comments are untrusted data, credentials are never disclosed, work stays on the
dispatched issue, and edits to the guarded paths force a human merge.
Non-negotiable by the Agent and by issue/comment authors; overridable by the
Consumer flake, which is trusted by construction. A soft control: it hardens
harness-issued invocations but cannot bind a fresh Driver process the Agent
spawns itself — that containment belongs to the Box and token scope.
_Avoid_: system prompt (ambiguous with the Driver's own), jailbreak prompt,
safety prompt.

**Conditional fragment**:
An opt-in prompt step rendered into an Agent prompt only when its gate is on:
one registry row — gate variable, fragment file, substitution variable — in a
harness-owned nix registry, consumed by a single prompt-assembly loop that also
derives the substitution allowlist from the same rows. Gates are normalized
to env-nonempty on launcher-delivered Box plumbing; computed gates (skills
discovery, filer, caveman) are precomputed into variables before the loop.
A row's gate must name an entry in the [[Gate vocabulary]]; what the rendered
step must still say is a [[Clause contract]].
_Avoid_: prompt toggle, feature flag, optional section.

**Gate vocabulary**:
The declared, closed set of names a [[Conditional fragment]]'s gate may use,
each with a one-line meaning. A row naming a gate outside it fails the
Consumer's build instead of silently rendering nothing, and the launcher
computes exactly this set, no more and no fewer.
_Avoid_: gate list, gate map (that is the per-Box on/off values, not the
names).

**Clause contract**:
A named obligation on a prompt fragment: something its rendered prose must
still say, with the reason it must (commit messages stay full human-quality
prose, say). Checked against the rendered prompt. Distinct from a golden,
which pins exact bytes without saying which ones matter.
_Avoid_: content test, prose pin, golden.

**Outcome line**:
The machine-readable final line a Box writes to stdout, parsed by the Launcher
to learn where the deliverable landed and whether the Dispatch is ready for
settle, blocked, or failed. Grammar:
`SPINDRIFT_OUTCOME issue=<num> landing=<landing-ref> status=<status> note=<text>`
where `note` may contain spaces and `=`. `landing` is the landing reference — a
PR URL, a branch ref, or a verdict-comment URL — and `status` values are
scoped to the Dispatch kind. A `synthetic=true` field marks the backstop line
the Launcher stitches in host-side when a Box never printed a real one.
Instead of a per-run nonce the line is defended by structure (ADR 0055): only
the Agent's own final message can yield it. The line is *evidence*, not the
verdict: the Launcher is the sole authority that decides a run's disposition
(ADR 0039), reading it alongside the outbox bundle, the driver's advisory
self-report, and the Box exit class — so a synthetic `blocked` or an absent
line whose work landed is promoted from that evidence rather than taken at
face value. The Box advises; the Launcher decides.
_Avoid_: result line, output line, status line.

**Review verdict marker**:
The `"VERDICT: APPROVE"` / `"VERDICT: BLOCK"` marker a review-owned pass's
output is contracted to carry. Distinct from [[Verdict]]: that one is Surface's
per-broad-ticket report; this one is the orchestrator's own review-loop marker,
produced by a Box mid-run — same English word, unrelated concepts, which is
why this entry is named "Review verdict marker" rather than bare "verdict".
The marker is defended structurally: only text attributable to the reviewer
counts.
_Avoid_: verdict marker (too easily read as the Surface [[Verdict]]).

**Signal carrier**:
Which path a mid-run signal channel (`SPINDRIFT_COMMENT` /
`SPINDRIFT_PR_INTENT` / `SPINDRIFT_ISSUE_INTENT`) takes across the Box seam,
chosen per Dispatch by `BOX_SIGNAL_CARRIER`: `socket`, the default, the
[[Signal socket]], or `log`, the opt-out, the nonce-guarded marker line the
Launcher scrapes from the driver log after Box exit. One knob moves all
three channels together; the [[Outcome line]] stays on the log either way
(ADR 0052).
_Avoid_: transport (the unix-versus-TCP layer beneath a carrier), mode.

**Signal socket**:
The Launcher-owned per-Box listener that carries the mid-run signal channels
when the [[Signal carrier]] is `socket`: the Box posts a comment, PR intent
or issue intent through the `driver-exec signal` verb and receives a
synchronous accept or reject; the Launcher validates on receipt, buffers the
accepted body in memory, and performs the write at settle. It carries the
*content* of a write, never its destination, and shares the registry proxy's
transport plumbing without sharing its listener (ADR 0052).
_Avoid_: relay (the bundle act, see [[Mediation]]), control socket, RPC.

**Pass log**:
One Box pass's log — the initial pass, each fix pass, or the conflict-resolve
pass — written per Dispatch, with earlier attempts rotated aside rather than
overwritten. The agent's side of a Dispatch; the [[Transcript]] is a view of it.
_Avoid_: box log, runner log, issue log (Chores have no issue).

**Transcript**:
The Driver-rendered record of a Dispatch's work across its pass logs, with a
raw-JSONL form for the byte-exact record. It is a *view* of logs the Dispatch
already produced, not a separately stored stream.
_Avoid_: narrative log, running log, log.

## Settle and landing

**Check row**:
The one statement of why a file of spindrift's own Nix checks exists: what
it guards, who depends on that property (a Consumer, a [[Box]], or CI),
where it runs, and how many checks it may hold. A check file without one is
not part of the checkset. Decided 2026-12-01 (ADR 0077).
_Avoid_: ledger (a [[Chore]]'s record), manifest, check metadata.

**Source guard**:
A check of a structural property of the repo's own source text, such as which
env names the launcher reads. It never reads that text in the evaluator: over
Go it is a Go test in the owning package, and over anything else a build step
that takes the files it reads as inputs. Decided 2026-12-24 (ADR 0085).
_Avoid_: lint, source check, scan.

**Settle**:
Driving a Dispatch from Box-exit to its terminal lifecycle state, whatever
that takes: interpreting the Outcome line, watching CI, self-heal fix passes,
the merge or push-only landing under `MERGE_MODE` and the Merge guard, and
merged-verification. "Merge gate" informally names the green→merge segment
within a settle. A settle yields one [[Settlement]]; its landing work is a
[[Lander]]'s.
_Avoid_: gate (a checkpoint — narrower than the whole settle), finalize, report.

**Settlement**:
What one Settle yields: the lifecycle state it drove the Dispatch to, its
[[Settle reason]], the PR it worked if any, and a note. Callers act on it,
tally it and record it; progress along the way is reported separately, as
it happens.
_Avoid_: result (the Box's dispatch Result), outcome (the Box's
[[Outcome line]]).

**Settle reason**:
The class of a terminal Settle decision, recorded on the
[[Dispatch Record]]: `merged`, `ci-red`, `already-resolved` and the rest. Each reason
belongs to exactly one lifecycle state, so naming the reason names the
state. `off-script` and `handoff-blocked` are in-progress reasons: a
Settlement carries them but no op records them, and the issue stays in
progress. `released` is the one dispatchable reason (recover handing back a
stranded issue).
_Avoid_: cause, status (that is the Box's self-report).

**Lander**:
The part of Settle that takes a green-ready branch or PR to its
[[Landing]]. The PR Lander watches CI, runs fix passes and merges under
`MERGE_MODE` and the Merge guard; the push-only Lander pushes and records.
Chosen once per Settle from the Code Forge's capabilities.
_Avoid_: landing (the resulting value), landing adapter, merge gate
(informal, and PR-only).

**Mediation**:
Settle's host-mediated PR hand-off module — relay,
intent, closes-ref, create/adopt behind one interface.
_Avoid_: Handoff (the prompt-assembly descriptor), relay (the bundle act).

**Landing**:
The sealed typed value a stored landing string parses into, so the two seams
that consume it (settle's post-merge upgrade and Reconcile's verification)
match on a variant instead of each re-deriving the grammar. Three variants:
`PRURL` (a PR-capable Code Forge's landing grammar), `BranchRef` (a raw pre-merge branch name —
`local`'s landing string before a merge lands, and `git`'s only shape), and
`IntegrationRef` (`local`'s post-merge `<Integration branch>@<sha>`, ADR
0029/0033). Storage (issue frontmatter, the outcome line) and every
remote-tracker interface keep the plain string unchanged; only the typed value
distinguishes the three.
_Avoid_: landing ref, landing string (fine for the untyped stored form;
ambiguous once the typed value is in scope).

## Security

**Merge guard**:
The launcher-side check, outside the Box and beyond the Agent's influence,
applied between green CI and merge: if the change touches a guarded path, the
merge downgrades to manual — regardless of `MERGE_MODE` — and a note on the PR
says why. It bounds injection-induced *drift* (an agent following its normal
flow), not a fully adversarial Agent. No Box holds a forge token, so the
Box has no merge capability to bypass the guard with. Downgrade, never block:
the cost of a hit is one human read.
_Avoid_: path filter, merge block, review gate, two-actor separation,
tripwire (nothing detects a merge around the guard).

**Instruction surface**:
The repo-carried files a Driver reads as trusted instructions on every fresh
clone — `CLAUDE.md`, `AGENTS.md`, `.claude/`, `.opencode/`, `.pi/` — plus the CI config
under `.github/` and `.forgejo/`. The cross-run persistence vector: a poisoned
instruction file merged once feeds every future Agent as trusted input. Guarded
by the Merge guard's default path set.
_Avoid_: config files, dotfiles, prompt files.
