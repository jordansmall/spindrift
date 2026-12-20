# Private-registry credentials live in a launcher-side proxy, never in the Box

> **Extended by [ADR 0052](0052-mid-run-signals-cross-the-seam-over-a-launcher-socket.md).**
> The signal socket is a second Launcher-owned listener on this ADR's
> transport plumbing — probe, socket directory, secret recipe, TCP fallback —
> without sharing the proxy's listener or its GET/HEAD contract. "Opens no
> host TCP port" already ceased to hold with the #3111 fallback below; the
> signal socket accepts the same fallback under the same secret discipline.

> **Superseded by [ADR 0045](0045-registry-routes-declared-table-protocol-aware-mirror.md).**
> The containment model this ADR established — credential in the launcher,
> unauthenticated channel authenticated on the Box's behalf, read-only
> mirror, binding by configuration — is kept whole there. What 0045 replaces
> is everything this document's amendments were straining against: the
> scalar upstream/credential model becomes a declared route table, the five
> env knobs become a routes file written by discovery, the no-body-rewrite
> closure is reversed into a shape-keyed response-rewrite table, and the
> four-scalar Box handoff becomes one manifest. This document remains the
> record of the decisions and evidence that got there.

> **Reopened by [ADR 0079](0079-intercept-binding-is-a-second-binding-behind-a-per-box-ca-the-launcher-holds.md).**
> The TLS interception rejected below for v1 returns as Intercept Binding,
> the additional binding mode the Consequences anticipate. Config Binding
> stays the default.

## Context

A Target repo whose Project toolchain resolves dependencies through a private
registry needs a credential the Agent must never see. The two constraints are
in direct tension: the credential has to reach the thing doing the fetching
(`cargo`, `npm`, ...), and that thing is a subprocess the Agent itself spawns
inside the Box.

The existing credential machinery does not transfer. `agent/env-credential-scrub.sh`
protects `ANTHROPIC_API_KEY` and `CLAUDE_CODE_OAUTH_TOKEN` by rewriting every
Bash call to `unset` them before the Agent's command runs, and by denying every
`/proc/<pid>/environ` read outright. That works precisely because *no subprocess
legitimately needs those variables*. A registry credential inverts the case: the
subprocess is the one party that does need it. The scrub cannot be reused, and
its own header documents two vectors a rewrite could not close even for the
easier problem — a denylist is not a foundation for "no exceptions".

Two hard constraints frame the space:

- **The credential must never be readable by the Agent.** The Instruction
  surface and the comment-injection trust boundary (`CLAUDE.md`) already assume
  a prompt-injected Agent with arbitrary code execution as its own uid. A
  credential inside the Box is a credential that Agent can obtain.
- **The credential must never reach the nix store.** The store is
  world-readable and its paths can be pushed to a cache.

The motivating case makes the problem sharper than "authenticate to one private
registry". Under an Artifactory-style universal proxy, *every* dependency —
public ones included — resolves through the authenticated host. An Agent Box
without the credential resolves nothing at all: not a private crate, but
`serde`. That kills every design in which the credential is absent by default
and acquired on escalation, because escalation stops being rare and becomes
ordinary work.

Three families were considered and rejected:

- **Materialize the secret in the Box, defend with hooks.** Env var or rendered
  `.npmrc`, guarded by PreToolUse denies and log redaction. Cheapest, reuses
  existing machinery, and cannot honor "no exceptions" — it is a denylist whose
  security equals the completeness of its enumeration.
- **Prefetch into a warm cache, with a Driver-free Fetcher Box holding the
  credential.** Structurally sound, and it survives the universal-proxy case
  only by firing on every dependency the Agent adds. It also puts
  attacker-influenceable manifests next to the credential: `cargo fetch` runs
  no build scripts, but `npm install` runs `postinstall` by default and
  `pip download` executes `setup.py` for sdists, so the Agent chooses what code
  executes beside the secret. Rejected as v1; the mechanism remains available if
  a genuinely offline Box is ever wanted.
- **TLS interception with a per-run ephemeral CA.** The only design needing
  *zero* per-toolchain knowledge: `/etc/hosts` or `HTTPS_PROXY` routes the
  client to a proxy that terminates TLS, injects the header, and re-originates
  upstream. It violates neither hard constraint — the CA private key stays
  host-side. Rejected for v1 on reviewability, not correctness: a MITM is a hard
  sell in environments that ban it outright, and the alternative's cost turned
  out to be smaller than feared.

## Decision

**The credential lives in the launcher process. The Box gets an unauthenticated
channel that is authenticated on its behalf.**

- **Ingress carries names, never values.** The Consumer flake declares
  `fromFile` or `fromEnv` — a path or a variable name. Nothing secret is
  evaluable, so nothing secret can reach the store *by construction* rather than
  by discipline. The upstream URL is a runtime input for the same reason: a
  private registry hostname is not a credential, but it is not something to bake
  into a world-readable store path either.

- **The launcher reads the credential at startup and immediately unsets it.**
  At the time this ADR was written, `resolvedRunEnv` (`internal/runner/bwrap.go`)
  forwarded the launcher's entire ambient environment into a bwrap Box minus two
  hardcoded names (issue #2859 later inverted this to a schema-driven
  allowlist). Without this read-and-unset step, a `fromEnv` credential was
  inherited by the Agent Box automatically, and the Agent could read it with
  `echo` while the proxy behaved perfectly. Reading and unsetting at startup
  removes it from ambient under both runtimes and from the launcher's own
  `/proc/self/environ`.

- **The Box reaches the proxy over a per-Box unix socket.** Mounted through the
  existing `Mounts` plumbing, with a small in-Box forwarder presenting it as a
  local TCP endpoint because package managers need a URL, not a socket. This
  opens no host TCP port, behaves identically under bwrap and every OCI runtime,
  and composes with `networkMode=no-host-loopback` rather than contradicting it.

- **The client is pointed at the proxy by configuration, not interception.** Env
  overrides where they suffice; for in-tree config that would otherwise take
  precedence, a textual substitution of the upstream host followed by
  `git update-index --skip-worktree`, so the change is invisible to `git status`
  and can never be staged. The Agent sees ordinary config that happens to name a
  local endpoint, and needs no credential because the proxy supplies it upstream.

- **The proxy is a read-only mirror.** `GET`/`HEAD` only; the credential is
  attached only for the configured upstream host; and it is **never forwarded
  across a redirect** — registries routinely answer downloads with a `302` to a
  CDN, and a proxy that follows one with the header attached hands the token to
  whatever host the redirect names. The `302` is returned to the client, which
  fetches the target directly and unauthenticated. A path allowlist is derived
  from configuration and *logged* rather than enforced in v1: derivation is
  automatic and self-maintaining, but not provably complete, and a false denial
  presents as a registry outage.

**v1 ships `cargo`, `go`, and `npm` in the path-allowlist table**
(`cmd/launcher/internal/registryproxy/allowlist.go`). Other ecosystems are
additive table entries, filed as their own tickets, added when something
needs one — `gradle`'s own Binding (below) needs no table entry at all, for
the same reason cargo's own download endpoint is excluded from its patterns:
the artifact base path is registry-specific, not a fixed shape.

> **Update.** `npm` landed as a third v1 table entry (issue #2854), with
> zero changes to ingress, containment, or proxy policy — confirming the
> "additive table entry" claim above unmodified. An earlier draft of this
> Binding gave the proxy a `ModifyResponse` hook that rewrote npm's
> `dist.tarball` URL in a packument response, specifically to route the
> follow-up tarball fetch back through the proxy; that hook was reverted
> after review found it was itself the proxy-policy change this ticket's
> own acceptance criteria forbade, on top of several correctness bugs of
> its own (wrong media-type match against npm's actual `Accept`, a
> path-prefixed-upstream double-join, and a `HEAD`-request crash). npm's
> client (`pacote`) still fetches that tarball URL verbatim rather than
> deriving it from the configured registry host, so the request leaves the
> proxy and reaches upstream directly, unauthenticated — the same class of
> gap this ADR already accepts for cargo's own download endpoint, above
> ("registries routinely answer downloads with a `302` to a CDN... The
> `302` is returned to the client, which fetches the target directly and
> unauthenticated"). Reported, not worked around, per the ticket's own
> instruction.

> **Update.** The gap the Update above records is now closed (issue
> #3401). ADR 0045's response-rewrite table plus ADR 0048's
> ecosystem-declared rows landed the npm packument row as a row on the
> npm Ecosystem row (now the npm Strategy, per [ADR
> 0048](0048-ecosystem-knowledge-is-one-row-and-a-route-credential-is-per-host.md)'s
> 2026-10-22 amendment), rather than as the ad-hoc `ModifyResponse` hook
> this ADR reverted above. Each of that hook's three defects is excluded
> by construction this time: an exact path-shape match against the
> route's own npm-tagged bases, not content sniffing, stands in for the
> wrong media-type match; the row is declared `GET` only, so a `HEAD`
> response's empty body is never handed to a rewriter; and the rewrite
> works on the route-relative path, with the route prefix re-inserted
> once, so there is no double-join. npm's tarball downloads now stay on
> the credentialed path. A tarball naming a different host is still
> left alone, by design — there is no credential for that host.

> **Update.** `yarn` needed no table changes at all (issue #2856) — a
> stronger version of npm's own "additive table entry" claim above, since
> yarn adds nothing to the table rather than one more entry to it. Yarn
> classic rode npm's existing table entry and Binding
> (`npm_config_registry`, the in-tree `.npmrc` rewrite) completely verbatim:
> neither mechanism checks anything npm-specific, so the only change landed
> was a characterization test proving it. Yarn berry needed its own Binding
> — `YARN_NPM_REGISTRY_SERVER` (yarn berry's own env-var override,
> mirroring npm's env half) for its single default `npmRegistryServer` key,
> plus a textual `.yarnrc.yml` rewrite (mirroring npm's in-tree half) for
> the per-scope `npmScopes` entries no env var reaches — but explicitly no
> new table entry, since both yarn lineages resolve packages through the
> identical npm-compatible registry protocol paths (packument, tarball,
> scoped `@scope/name`) the existing `npm` entry
> (`allowlist.go:98-112`/`allowlist.go:129-132`) already allows: the table
> matches on URL path shape, not on which client sent the request. The more
> significant finding is that the textual-substitution mechanism itself
> turned out to be format-agnostic in practice, not just in the "textual,
> not a parser" framing above: `.yarnrc.yml` is YAML, not npm's INI-like
> `.npmrc`, and the same plain two-pass https/http substitution npm's
> Binding already uses — no YAML parsing involved — left the file valid
> YAML that yarn berry parsed correctly, resolving both the rewritten
> default registry and the rewritten per-scope registry hosts (verified
> against real yarn-berry 4.14.1).

> *Amended by issue #7963:* The classic half of that Update did not hold.
> yarn v1 fetches a lockfile's `resolved` URLs verbatim and aborts on any
> unset `${VAR}` in `.npmrc`, so `npm_config_registry` and the in-tree
> `.npmrc` rewrite alone leave `yarn install` hitting the real registry, or
> failing outright. Yarn classic needs the lockfile filter and the `.npmrc`
> placeholders of the [#7963
> amendment](#amendment-issue-7963-npm-family-lockfile-identity-rides-a-git-cleansmudge-filter).
> The table-entry claim stands: yarn still needs no allowlist entry of its
> own.

> **Update.** Yarn berry refuses any `http:` request whose host is not in
> `unsafeHttpWhitelist`, which defaults to empty with no loopback exemption,
> so both Bindings above failed `yarn install` with `YN0081` (issue #6408).
> The yarn Strategy now also exports `YARN_UNSAFE_HTTP_WHITELIST` with
> `127.0.0.1`, appended to any value already set, whenever a yarn-tagged
> route binds, scoped-only included. `launcher-go-seam-test` runs a real
> yarn berry install through both shapes to keep it that way. The bind
> summary deliberately does not name the whitelist: it lists Bindings, and
> the whitelist is a supporting setting, not a Binding.

> **Update.** Yarn classic substitutes `${VAR}` in `.npmrc` itself and aborts on
> an unset one before it contacts the proxy (issue #7964). Where a git-tracked
> yarn v1 lockfile exists, the in-tree bind step now exports the inert
> `ecosystem.InertPlaceholder` for every name the tracked root `.npmrc`
> references in a credential key (`_authToken`, `_auth`, `_password`,
> `username`) that the Box env leaves unset, behind the
> same armed-proxy gate as the other Bindings. The value is never a
> credential, and the proxy deletes the client's `Authorization` header before
> every upstream request. This unblocks yarn classic's startup only; its
> `yarn.lock` absolute URLs bypassed the proxy until the lockfile filter
> landed (#7965).

> **Update.** `pnpm` (issue #2855) needed no new path-allowlist table entry —
> `allowlist.go`'s existing `npm` entry already matches pnpm's requests,
> since pnpm's client fetches from the same registry protocol with the same
> URL shapes as npm's client. The per-scope in-tree `.npmrc` rewrite
> (`phase_npm_intree_binding_apply`) needed no changes either: it is a
> content-driven textual rewrite, not npm-specific parsing, so a pnpm
> project's `.npmrc` (default or per-scope `@scope:registry=`) is covered
> identically — proven by `tests/entrypoint-pnpm-intree-binding.bats` with
> zero production diff. Two genuine divergences did surface. First: pnpm
> dropped support for generic `npm_config_*` environment variables and reads
> only `pnpm_config_*` (e.g. `pnpm_config_registry`) for this purpose now
> (per pnpm's own docs, pnpm.io/configuring), so
> `phase_registry_proxy_bindings`'s existing `npm_config_registry` export
> gained a same-shape additive `pnpm_config_registry` export line next to it
> — not a new table entry or a new Binding phase. Second: pnpm 11.23.0+ can
> also pin a scope to a private registry via a `registries:` block in
> `pnpm-workspace.yaml` (pnpm.io/registries), a file `.npmrc`'s rewrite never
> touches — a project using only that mechanism would have resolved straight
> to the real upstream host, uncredentialed. Unlike the env-var divergence,
> this one is a distinct committed file with its own git-tracked/skip-
> worktree/revert-around-rebase lifecycle, so it got its own phase pair,
> `phase_pnpm_workspace_intree_binding_apply` /
> `pnpm_workspace_intree_binding_revert`, mirroring
> `phase_npm_intree_binding_apply` exactly (same plain-sed textual rewrite,
> not YAML-aware parsing) rather than folding into the `.npmrc` phase.
> Confirms the additive per-ecosystem table design holds for the
> path-allowlist half, and that a second package-manager client can still
> need its own in-tree rewrite phase when it introduces a new config file,
> not just a new env var.

> **Update.** Issue #2930 gave `gradle`, `yarn`, and `pnpm` each an explicit
> row in the shared `bindings` table
> (`cmd/launcher/internal/registryproxy/allowlist.go`) after all, softening
> the "no table entry at all" / "no new table entry" claims made above — but
> not the path-allowlist policy those claims were really about. Each new row
> carries `lockfileGlobs` for a second table consumer,
> `cmd/launcher/internal/bindregistry`, a toolchain-nudge classifier that
> reads the table's ecosystem/lockfile shape through a new `Ecosystems()`
> accessor, entirely independent of the `patterns` field the path allowlist
> itself matches on. The allowlist-derivation claims stand exactly as
> written: gradle's row still carries a nil `patterns` (no allowlist
> derivable, same reasoning as cargo's excluded download endpoint above),
> and yarn's and pnpm's rows still share npm's exact `patterns` value
> verbatim (no new allowlist pattern, same npm-compatible-protocol reasoning
> above) — only the table itself gained rows, to serve a second consumer the
> table's shape happened to already fit.

> **Update.** Issue #2933 deleted the last of the per-ecosystem bash in-tree
> phases (`phase_npm_intree_binding_apply`,
> `phase_yarn_berry_intree_binding_apply`,
> `phase_pnpm_workspace_intree_binding_apply` /
> `pnpm_workspace_intree_binding_revert`, and their bats suites
> `tests/entrypoint-npm-intree-binding.bats`,
> `tests/entrypoint-yarn-berry-intree-binding.bats`,
> `tests/entrypoint-pnpm-intree-binding.bats`) and replaced them with three
> more rows in the same `InTreeBindings()` table issue #2932 already built
> for cargo (`cmd/launcher/internal/bindregistry/intreebinding.go`): npm's
> `.npmrc`, yarn berry's `.yarnrc.yml`, and pnpm's `pnpm-workspace.yaml`, all
> driven by the one `ApplyInTreeBinding`/`RevertInTreeBinding` engine and the
> `driver-exec bind-registry --intree-action` verb. No per-ecosystem Go code
> was needed — the engine already did plain host-substring substitution, not
> npm-specific parsing — so this closes the "still bash-only" gap the
> updates above left open for npm/yarn/pnpm's in-tree rewrites specifically
> (their path-allowlist/bindings-table entries had already moved, per the
> updates above; only the in-tree config rewrite itself remained bash).

> **Update.** Issue #3179 moved the path-allowlist patterns themselves onto
> the shared table, as a `Patterns` field on each `ecosystem.Row`
> (`cmd/launcher/internal/ecosystem/ecosystem.go`; the row has since become
> `ecosystem.Strategy`, one package per ecosystem, per ADR 0048's
> 2026-10-22 amendment), and deleted
> `registryproxy`'s own `bindings` table. Every reference above to
> `allowlist.go` as the home of the patterns — and every line number cited
> against that file — is historical as of this amendment. #3179's move
> changed no pattern's value, so none of the allowlist-policy claims above
> were affected by it. A later change (commit 33c42206c, which retired
> `upstream-base-url` and `enforce-allowlist`) deleted `allowlist.go`, the
> advisory allowlist arm, and the per-row `Patterns` outright; per
> [ADR 0047](0047-registry-routes-host-rooted-enforced-by-construction.md)
> ("Enforcement is unconditional, not advisory or scoped-credential"), the
> enforced derived path-set is now the only policy.

## Consequences

- **The binding mechanism is a swappable last mile, not an architecture.**
  Ingress, unset-at-startup, socket, forwarder, and proxy policy are identical
  whether the client is bound by config or by TLS interception. If the
  per-ecosystem table becomes painful — the JVM is the likeliest trigger, since
  Gradle and Maven ignore `HTTPS_PROXY` and want `-Dhttps.proxyHost` — MITM can
  be added later as an additional binding mode, on evidence, without disturbing
  anything above.

- **Gradle turned out not to need the JVM MITM the Consequences above
  speculated about (issue #2858).** A home-level Gradle init script
  (`$GRADLE_USER_HOME/init.d/*.gradle`) can point all dependency and plugin
  resolution at the Forwarder with no in-tree rewrite at all. This was
  verified by interactively running a real Gradle 8.14.4 against a local
  stand-in HTTP server outside this repo's own toolchain — no JDK/gradle
  dependency is added here, so a Go golden test
  (`cmd/launcher/internal/ecosystem/gradle/gradle_test.go`,
  `TestInitScript_ExactContent`) covers the generated init script's
  shape, and box's tests cover its control flow:
  `TestRegistry_ExportsReachTheEnvironmentBindingsFirst` and
  `TestRegistry_RevertsAfterTheDriverOnEveryExit`
  (`cmd/launcher/box/registry_test.go`) pin export ordering and the revert
  on every exit, and `TestBoxSeamDriverInvocationGolden/work-registry`
  (`cmd/launcher/box/box_seam_test.go`) pins the binding end-to-end for
  the cargo row. The call site is box's `bindRegistry` step over the
  ecosystem-agnostic `bindregistry` package, covering every table row, so
  that cargo case (the binding really rewrites config and reaches the
  Driver's child) proves the same seam gradle's row goes through, not an
  actual Gradle invocation; that the init script itself gets written to
  `$GRADLE_USER_HOME/init.d/` is covered separately, at the Go level, in
  two halves: `TestCorpus` (`cmd/launcher/internal/ecosystem/gradle/corpus_test.go`)
  checks the gradle corpus cases' `binding.golden.json` files (e.g.
  `cmd/launcher/internal/ecosystem/gradle/testdata/corpus/lockfile-settings-gradle-kts/binding.golden.json`),
  which pin its `init.d/spindrift-registry-proxy.init.gradle` path under
  `GRADLE_USER_HOME` without writing a file, and
  `cmd/launcher/driver-exec/bindregistry_cmd_test.go`'s
  `TestBindRegistry_HomeConfigsComeFromRowsWalk` asserts, on a stub row,
  that a row's home config reaches the file on disk; no single test writes
  gradle's own file — `TestInitScript_ExactContent` only compares
  `initScript`'s returned string to a literal and never touches a
  filesystem.
  `-Dhttps.proxyHost`/`JAVA_TOOL_OPTIONS` were
  confirmed the wrong mechanism, since a forward proxy cannot inject a header
  into an HTTPS CONNECT tunnel and the Forwarder is a reverse proxy standing
  in as the origin, not a forward proxy. The init script uses two redirect
  forms. A one-shot clear-then-add is correct only where the override
  installs *after* the thing it competes with has already finished declaring
  repositories — Gradle 7+'s centralized `dependencyResolutionManagement`
  and plain per-project repositories both qualify, since both are overridden
  from a lifecycle callback (`gradle.settingsEvaluated`/
  `gradle.projectsEvaluated`) that fires only once the competing declaration
  is done. Everywhere else, a one-shot clear-then-add was found (by the same
  interactive testing, issue #2858 review findings 1/1b) to have an
  append-after-clear escape: a project's own
  `buildscript { repositories { mavenCentral() } }` block, or a
  `buildscript { }` block written directly in `settings.gradle`, runs
  *after* the override and silently appends the real upstream back in, so
  resolution falls through to it on any Forwarder 404 — the same is true of
  an *explicit* `pluginManagement { repositories { } }` block in the
  settings script itself, previously documented here as an unclosable gap.
  The fix is a persistent form: install the Forwarder repository once, then
  register a `repos.all { }` listener that removes any other repository the
  container gains afterward, forever — `RepositoryHandler.all(Action)`
  fires its action immediately for every repository already present AND
  again for every repository added later, so the listener keeps winning
  instead of losing to whatever declaration runs last, closing the
  previously-documented gap along with it. Buildscript classpath resolution
  completes *before* `gradle.projectsEvaluated` ever fires, so only a plain
  top-level `allprojects { buildscript { ... } }` (run immediately, not
  deferred to a lifecycle callback, installing the listener before that
  project's own build script body runs) catches it; a settings-level
  `plugins { }` block (which ships by default in `gradle init`-generated
  `settings.gradle.kts`) and any `buildscript { }` block written directly in
  `settings.gradle` both resolve *during* settings-script evaluation, before
  `gradle.settingsEvaluated` ever fires, so both need the persistent form
  installed from `gradle.beforeSettings` — the one hook early enough to win
  before the settings script body itself runs. `gradle.settingsEvaluated`
  still re-applies a one-shot `pluginManagement.repositories` override
  afterwards, but it is guarded on a `spindriftPluginManagementManaged` flag
  set only once `gradle.beforeSettings`' persistent redirects have installed,
  and runs *only* when that flag is false — i.e. only as the Gradle <6.0
  fallback, where `gradle.beforeSettings` itself requires 6.0+ and is
  wrapped in a `try`/`catch` (issue #2858 review finding 3) rather than
  thrown unguarded. An earlier revision ran this one-shot override
  unconditionally, on the theory that it was merely redundant once the
  persistent listener had installed; in fact, on Gradle 6.0+ it was
  destructive — clear-then-add re-adds an unnamed repository the listener,
  already attached to that same container, immediately strips (its name
  never became `'spindrift'`), leaving `pluginManagement.repositories` empty
  and every `plugins { }` block unresolvable on every Gradle 6.0+ build
  (issue #2858 review round 4). The guard above is the fix. The same
  `try`/`catch` guard wraps `allowInsecureProtocol`, also
  6.0+, everywhere the init script sets it. Plain project repositories need
  `gradle.projectsEvaluated`, not `allprojects { repositories.clear();
  ... }`, which runs *before* the project's own build script and so is
  silently undone once that script re-declares the real repository; Gradle
  7+'s centralized `dependencyResolutionManagement` needs its own
  `gradle.settingsEvaluated` override, applied *instead of* (not alongside)
  the plain per-project override once `RepositoriesMode` is anything but
  `PREFER_PROJECT` — a project enforcing `FAIL_ON_PROJECT_REPOS` rejects the
  per-project override itself as a forbidden project-level repository; and
  `dependencyResolutionManagement`/`repositoriesMode` themselves require
  Gradle 6.8+, so that one override is wrapped in its own `try`/`catch`,
  falling back to the per-project override on older Gradle instead of
  throwing and killing every build in the Box. This is evidence against
  reopening MITM here, and it narrows the case for MITM to ecosystems that
  actually resist config-layer binding, not merely ones that ignore
  `HTTPS_PROXY`.

- **A per-toolchain table is accepted, deliberately.** Roughly five fields per
  ecosystem: home-config path, render template, env override, and in-tree
  filenames. This is the cost of not intercepting. Registry-config spellings are
  close to frozen in practice, so this accretes rather than churns.

- **`skip-worktree` collides with harness-driven git.** `Rebase` is part of the
  Code Forge contract, and rebase and checkout error on `skip-worktree` paths.
  The rewrite must be reverted around harness-driven git operations.

- **The Agent retains use of the channel it cannot read.** It can reach the
  upstream through the proxy. `GET`/`HEAD` plus the host restriction bound this
  to reading dependencies it was going to build anyway, but the residual is real
  and is the same residual every design in this space has.

- **`resolvedRunEnv`'s denylist was a latent leak beyond this feature.** Removing
  two names from an inherited environment protected exactly two secrets. Read-and-
  unset fixes this credential; inverting the denylist to a schema-driven
  allowlist was the structural fix, tracked separately (issue #2859).

## Amendment (issue #3053): the Box holds no credential, but its toolchain still expects one

The Decision above says the Agent "needs no credential because the proxy
supplies it upstream." That is true of the *transport* and false of the
*client's own credential machinery*, and the gap is not hypothetical: a Target
repo whose committed `.cargo/config.toml` declares

```toml
[registries.example-remote]
index = "sparse+https://registry.example.com/artifactory/api/cargo/crates/index/"
credential-provider = "cargo:token"
```

makes cargo perform a credential lookup **before it opens a socket**. Finding
nothing, it aborts client-side with `no token found for 'example-remote'`. The
proxy is never contacted, so the launcher-side credential is never consulted,
and the run fails with an empty log because nothing ever reached the network.
The same abort occurs with no `credential-provider` line at all whenever the
registry's sparse index answers with `"auth-required": true`, since the proxy
relays that response body verbatim.

The in-tree substitution (`intreebinding.go`) rewrites the *host* and leaves
`credential-provider` untouched — correctly, on its own terms: it is a
find-and-replace over one upstream host string, not a config transformer. The
omission is that nothing else picks the obligation up.

**The client-side check is satisfied with a placeholder, never with a
credential.** The Box's channel to the Forwarder is unauthenticated by design;
a client demanding a credential for that hop is asserting a false requirement
inherited from a config file written for developer laptops. The fix is to
answer it with a value that is worthless by construction:

- The binding step emits `CARGO_REGISTRIES_<NAME>_TOKEN` for every registry
  whose config it rewrote, through the `EnvExport` channel bindings mode
  already renders and `entrypoint.sh` already sources. No new seam, and
  specifically not `BOX_ENV_VARS`, which is generated from the schema
  (`renderBoxEnvVarsList`) and is not an operator-facing passthrough.
- The value is a fixed, self-documenting non-secret, so a leaked log line is
  visibly harmless and an Agent that exfiltrates it has exfiltrated nothing.
- `cargo:token` reads exactly that variable, so the committed
  `credential-provider` line needs no edit — the Target repo stays valid for
  developers.
- The placeholder rides only the Box→Forwarder hop. The proxy's Rewrite hook
  does `Header.Set("Authorization", …)`, which *replaces* rather than appends,
  so the real credential is what reaches upstream. Cargo permits tokens over
  plain HTTP to a loopback address, so the transport needs no change.

**This stays a Binding change, not a proxy-policy change.** Stripping
`"auth-required"` from a relayed sparse index — or rewriting its `dl` field to
point back at the Forwarder — would close more of the gap, and is deliberately
not done here. The npm Binding (issue #2854) already tried a `ModifyResponse`
body rewrite for the structurally identical `dist.tarball` case and reverted
it: review found the hook was itself the proxy-policy change the work forbade,
carrying a wrong media-type match, a `HEAD`-request crash, and a
path-prefixed-upstream double-join. Reopening body rewriting is an ADR-level
decision with its own evidence, not a follow-on ticket.

Consequently, where a registry's index names an absolute `dl` host, cargo's
crate downloads leave the Forwarder and reach upstream directly and
unauthenticated. That is the same accepted gap this ADR already records for
cargo's own download endpoint — narrowed by this amendment, not closed. (npm's
`dist.tarball` is no longer part of that gap; see the Update above.)

**A distinction this ADR has been eliding.** "The credential never reaches the
Box" reads stronger than what is guaranteed. What holds is that the Box never
*holds* the credential. What does not hold is that the Box lacks *access*: any
process in the Box — including the Agent — can address the Forwarder and have
real credentials attached on its behalf. The Box is a confused deputy by
construction, and that is the feature, not a defect in it. The bound on what it
can reach is the path allowlist, which this ADR ships **logged rather than
enforced** on the reasoning that derivation is not provably complete and a
false denial presents as a registry outage. Both halves should be stated
together: containment of the *credential* is structural; containment of the
*access* is currently advisory. An operator whose registry host also fronts
non-registry paths should read the second half as the live one.

## Amendment (issue #3089): one credential becomes a credential route table

Bringing up a real Artifactory Consumer surfaced three questions this ADR had
left scalar, and they resolve into one shape rather than three: where the
credential is *sourced* from, what happens when there is more than one of
them, and whether the read-only claim is an invariant or a convention.

**The credential file is read host-side, never mounted.** Ingress today is
`fromEnv` or `fromFile`, and `fromFile` expects the file's entire contents to
*be* the credential — a single line. An operator who already holds the token in
`~/.cargo/credentials.toml` or `~/.netrc` has no way to point at it. The
obvious move, mounting that file into the Box read-only, is rejected for
exactly the reason the "materialize the secret in the Box" family was rejected
in the Context above: read access is the entire risk, and a read-only mount
grants read access. It would also solve one ecosystem while leaving the rest on
the proxy path, producing two credential mechanisms where the point was to have
one.

Sources instead gain a *selector*, and the launcher does the extraction
host-side. Two extractors cover the field: netrc, and a TOML path
(`registries.<name>.token`). netrc is the preferred primary — it is keyed by
host, which is the same key the routing model below needs, and it already holds
N hosts in one file, so it answers the multiplicity question without a second
mechanism. The Box learns nothing new from any of this: the placeholder
(issue #3053, above) already answers whatever local check a client makes, and
the real credential never leaves the launcher.

**Credential and upstream become one record, not two knobs.** The model is
scalar in three places at once — one `REGISTRY_PROXY_UPSTREAM_URL`, one
`RegistryProxyCredential`, and a hardcoded `Bearer` in `New`'s Rewrite hook. An
operator with two registry hosts and two tokens has no way to express it.

The generalization is a route table — `{matchHost, upstreamBaseURL,
credentialSource, authScheme}` — with the launcher assigning each route a path
prefix on the Forwarder (`http://127.0.0.1:<port>/<route>/`). One socket, one
port, one Forwarder, N upstreams, disambiguated by prefix.

The load-bearing property is that credential and upstream are bound in the
*same record*. The Box selects a route by naming its prefix, but selecting
route A sends credential A to upstream A; there is no Box-reachable way to pair
credential A with host B. The rejected alternative — a credential map consulted
at request time, after the Box has named a target — would hand the Box exactly
that pairing. This keeps the concession the Decision already makes ("the Box is
a confused deputy by construction") bounded where it is: the Box may *use* the
channel, but it may not *redirect* a credential.

`authScheme` is a per-route enum (`bearer`, `basic`, `header:<Name>`) rather
than the hardcoded `Bearer`, because reads against a private registry
authenticate too, and `Bearer` is not universal — Maven and Gradle repositories
commonly want Basic, and JFrog deployments commonly want their own header.

**Deferred, with triggers.** The table is not built yet. The motivating
deployment is one host serving two registry *names* (`artifactory` and
`artifactory-remote` under one Artifactory), which the scalar model already
serves: the multiplicity lives in cargo's config, not in the upstreams.
Building the table for it now would be speculative.

Deferring is safe because the migration is additive rather than a rename.
Today's Forwarder URL carries no prefix, and that becomes the default route.
`ApplyInTreeBinding` already takes `(upstreamHost, localURL)` per call, so N
routes is a loop over the existing signature. `ParseCargoRegistryNames` keys off
`localURL` and works per route unmodified. Build the table when a second
upstream *host* appears, or when one host needs two distinct credentials.

**A constraint of the scalar model, previously implicit.** Because the in-tree
substitution replaces only `https://<host>`, the rewritten request keeps the
registry's full upstream path. `REGISTRY_PROXY_UPSTREAM_URL` must therefore name
a bare origin: if it carries a path, `SetURL`'s join prepends that path to a
request that already contains it, and every proxied request reaches upstream
with the path doubled. The launch gate now rejects a pathful upstream before
any Box starts (issue #3084, `validateRegistryProxyUpstreamURL`), so the
failure surfaces as a configuration error rather than as registry 404s. The
route model still makes the constraint structural instead of enforced —
`upstreamBaseURL` and the substitution key become separate fields required to
agree, rather than one field required to be pathless and checked for it.

**The path allowlist is inert for path-prefixed registries.** This sharpens the
"logged rather than enforced" caveat above into something stronger than it
reads. The patterns anchor at the registry root — `^/config\.json$`,
`^/3/[A-Za-z0-9_-]/[A-Za-z0-9_-]{3}$` (then `allowlist.go:29-33`, since
deleted per the #3179 update above) — which is correct for a registry
served at an origin root, and never matches one served under a path. Under
Artifactory, cargo's index request arrives as
`/artifactory/api/cargo/cargo-crates-remote/index/config.json` and matches
nothing at all, so every request logs `path outside derived allowlist`
(`registryproxy.go:95-96`).

Today the consequence is log noise rather than denial, because the allowlist is
advisory. But for an entire class of deployment it is not merely unenforced —
it is non-matching, so the log carries no signal either, and the "bound on what
the Box can reach" the Decision describes is absent rather than soft. A route
that knows its own base path is what restores it: the allowlist can then match
the path *relative to* the registry root, which is the shape those patterns
were written for. That is a second, independent reason to build the route
table, and it is why the trigger above should not be read as purely a
convenience threshold.

> **Update.** Issue #3087 changed the log-noise consequence described above:
> `registryproxy.go`'s handler now logs the first out-of-allowlist miss in
> full and suppresses the count of any further misses until (or unless) some
> request finally matches the allowlist -- proving the deployment is
> root-served after all -- at which point the suppressed count flushes as a
> single summary line and per-request logging resumes for every miss after
> that. `Proxy.Close` flushes the same summary line at proxy teardown for the
> case where the allowlist never matches at all during the run. So for the
> path-prefixed shape described here, one run now produces one detailed line
> plus at most one summary line, not one line per request. The claim above --
> "every request logs `path outside derived allowlist`" (`registryproxy.go:95-96`)
> -- no longer holds; it described the log-noise symptom this issue fixed, not
> current behavior. The GET/HEAD-only gate the invariant below cites has also
> moved, to `registryproxy.go:100-103` (previously `:80-83`).
>
> **Update.** Issue #3176 keyed the above per route, named by prefix in every
> line: a proxy configured with several routes (ADR 0045) now tracks each
> route's "has anything matched the allowlist yet" and suppressed-miss state
> independently, so one route's upstream turning out to be root-served no
> longer flushes or silences another route's still-suppressing misses.
> `Proxy.Close` walks the route table and flushes every route that
> accumulated any state, in that table's order, so a multi-route teardown's
> summaries come out stably rather than in Go's randomized map order. The
> same issue also changed what a summary line counts: distinct out-of-pattern
> paths rather than requests, and excludes the path already named in that
> first full line -- so a build hammering the same unmatched path repeatedly
> produces only that one detailed line and no summary at all; the summary
> covers just the *further* distinct paths beyond it.

**Read-only is an invariant, not a knob.** Publishing to a registry is out of
scope for the Agent, and the gate enforcing it is already structural rather
than conventional: `GET`/`HEAD` only, checked at `registryproxy.go:80-83`
*before* `rp.ServeHTTP`. A write is therefore refused and never reaches the
`Rewrite` hook that attaches the credential, so a `cargo publish` from the Box
cannot leak the token upstream even in a rejected request. A publish that
bypasses the Forwarder entirely cannot authenticate either, since the only
token the Box holds is the non-secret placeholder.

No knob is added to relax this. Read-only is currently a property of the
design; a switch would demote it to a configuration mistake available to be
made.

What this process cannot enforce is the credential's own capability. The 405
governs what the proxy will forward, never what the token could do if it
escaped the launcher by some other route. Operators should issue a read-only
registry token: with publishing out of scope for the Agent it costs nothing,
and it is the only half of the guarantee that holds outside this process. The
405 itself now names the policy in its body, rather than reading as a bare
transport fault.

## Amendment (issue #3110): the socket transport is unavailable on macOS

Bringing up the same Artifactory Consumer on macOS found the proxy completely
inert: no rewrite, no placeholder, and cargo failing with `no token found`. The
cause is not configuration, and no operator setting fixes it. The unix socket
this ADR chose as its transport does not cross the boundary between a macOS
host and a Linux VM.

**The socket never reaches the Box.** Every VM-backed runtime on macOS shares
host files through a filesystem-sharing layer, and none of the available layers
represent an `AF_UNIX` inode. Measured directly, with a real socket bound on the
host:

| Mount | Host | Container |
| --- | --- | --- |
| `-v /tmp/p.sock:/p.sock` | socket | empty **directory** |
| `-v /tmp/dir:/dir` | socket | **absent entirely** |

> **Update.** Issue #3467 found that the table above, and the sentence
> introducing it, misattribute their own result. Both rows point at
> `/tmp`, a host path Rancher Desktop never shares into its VM, so
> neither row reached a sharing layer at all: "none of the available layers
> represent an `AF_UNIX` inode" is not what "measured directly" measured.
> The amendment below (issue #3467) re-attributes the two rows, and records
> a separate field observation of a socket on a path the VM does share.
>
> Three claims below rest on that misattribution, and are inferences rather
> than measurements until someone measures them: that Apple's virtiofs
> device carries directories but not special files (restated below in the
> "**Rejected: require the QEMU backend with the reference `virtiofsd`.**"
> paragraph too); that Docker Desktop and `podman machine` under `applehv`
> inherit the same limitation; and that both shapes failing means no choice
> of mount path helps — the directory-mount row was never tried on a
> shared path. The in-Box directory `isMountedSocket` finds, further below,
> is a real observation, but of the Consumer dispatch this amendment opens
> with rather than of the table's experiment; that dispatch's own socket
> path was never recorded, so which host path it used — and therefore what
> the sharing layer did or did not present to it — is unestablished. The
> #3467 amendment's "**Which shape #3110 met, and why.**" paragraph gives
> the route the code makes available to it, not a fact about it. The
> amendment below (issue #3467) rests on none of these.
>
> Untouched: the conclusion these claims were offered in support of — that a
> unix socket does not cross the macOS host→VM boundary — holds without
> them, and so does "**Every layer that could have caught this passes**"
> below. That paragraph is an observation about host-side code (`runOnce`,
> `candidateSocketMount`, `spindrift doctor`), which an unshared run
> confirms as readily as a shared one, and the "projection" it names — the
> guest-side fact no host-side check observes — is the same one
> `probeRegistrySocketVisible` tests today. The "most capable sharing
> configuration ... no better setting to move to" clause below is
> untouched too: the field observation recorded further down failed under
> that same Rancher Desktop / Virtualization.framework / virtiofs
> configuration.

Both shapes fail, so no choice of mount path helps. The measurement above was
taken under Rancher Desktop on Apple's Virtualization.framework with virtiofs —
the most capable sharing configuration macOS offers — which means there is no
better setting to move to. That virtiofs device is Apple's, not the reference
`virtiofsd`: it shares *directories*, and special files are not part of what it
carries. Docker Desktop and `podman machine` under `applehv` drive the same
device and inherit the same limitation (inferred, not measured — see the
#3467 amendment below), so switching runtimes is not a remedy. Linux hosts
and the bwrap runner are unaffected, having no sharing layer at all.

**Every layer that could have caught this passes.** The host half is genuinely
correct, which is precisely why nothing complained. `runOnce` aborts the whole
dispatch if the proxy cannot bind (`dispatch/box.go`), so a Box that starts at all
proves a real socket exists. `candidateSocketMount` stats that source and
requires `os.ModeSocket` before emitting a mount spec (`runner/mount.go`), so the
mount is issued against a verified socket. `spindrift doctor` resolves the
credential and validates the upstream URL, but inspects only host-side state.
The projection is the one fact none of them observe, and it is the one that is
wrong.

In the Box, `isMountedSocket` stats the target and finds a directory, so the
in-tree verb returns zero immediately (`bindregistry_cmd.go:349-351`). The
config keeps its real upstream, the `ApplyApplied` branch never runs, no
`CARGO_REGISTRIES_<NAME>_TOKEN` placeholder is exported, and the first evidence
that reaches an operator is cargo's client-side `no token found`, six steps
downstream and pointing at a credential problem that does not exist.

**One silence was correct; the other is a defect.** The verb must stay quiet
when no proxy is configured, because the entrypoint passes the socket flag on
every dispatch — issue #3082 settled that distinction as *feature off* (say
nothing) versus *feature on but not working* (say why), and applied it to the
per-row apply reasons. The socket gate above it was left silent in both cases.
With `REGISTRY_PROXY_UPSTREAM_URL` set, an unusable socket is a configured
feature that is not working, and it must say so.

**Detection is separable from transport, and worth more.** The check is exactly
the experiment that diagnosed this: bind a socket, mount it into a throwaway
container, and confirm the guest sees a socket *and* can connect to it. That
belongs in `spindrift doctor`, and it is correct regardless of which transport
ships, because the answer depends on the operator's VM configuration rather than
on anything spindrift can infer from the platform. A macOS check alone would be
both too broad and too narrow — it would condemn a working Linux VM
configuration and miss a Linux host with an exotic runtime.

The probe must test connectability, not merely projection. The two fail
independently: a faithful passthrough layer could present the inode while the
guest kernel has no endpoint behind it, and that outcome is worse than the one
measured here. `isMountedSocket` would pass, the Forwarder would start, the
rewrite would apply, and requests would fail at connect time — a confusing
failure in place of a clean skip.

> **Update.** The amendment below (issue #3111) shipped this check, and placed
> it differently than this paragraph proposed: it runs in the launcher as a
> live per-Dispatch probe (`Runner.RegistryProxyTransport`), not in `spindrift
> doctor`, so the verdict is a fact about the run actually starting rather than
> about the operator's machine at setup time. The two-part shape argued for
> here survived intact — `probeRegistrySocketVisible` for projection and
> `probeRegistrySocketConnect` for connectability — and so did the reasoning
> against a platform constant, which that amendment restates as its own
> rejection of `GOOS == "darwin"`. A `doctor` check remains worth having for
> the setup-time diagnosis this paragraph wanted; it is no longer the only
> thing standing between an operator and a silent skip.

**A TCP fallback is not a like-for-like substitute.** The Decision above chose a
unix socket partly because its access control is free: filesystem permissions
mean only something able to open that path can reach a proxy that attaches a
real credential. A loopback port has no equivalent. Any local process on the
operator's machine could reach it, and the proxy would authenticate that
request upstream exactly as it authenticates the Box's. A macOS transport must
therefore carry its own per-run authentication — a secret the launcher mints,
passes to the Box, and requires on every forwarded request. That is an
expansion of this ADR's threat model rather than a transport detail, which is
why it is recorded here and not left to an implementation ticket.

> **Update.** The amendment below (issue #3111) found this paragraph sized the
> exposure too small. The TCP fallback binds every interface, not loopback
> (`dispatch/box.go`), because on a plain Linux docker bridge the Box dials the
> host at the bridge IP. So the gate has to cover anything that can route to
> the host, not only a local process on the operator's machine. The per-run
> secret argued for here is that gate (`registrymanifest.TCPSecretHeader`),
> and it is the sole one: the bind stays every-interface by decision, for the
> reasons in the #3772 amendment at the end of this ADR.

The read-only invariant is unaffected: the `GET`/`HEAD` gate runs before the
`Rewrite` hook regardless of how a request arrived, so a write is still refused
without ever reaching the credential.

**Rejected: declare macOS unsupported and document it.** This is coherent, and
strictly cheaper. It is rejected because it converts a platform spindrift
already runs on into one where a documented feature silently does nothing, and
because the detection work above is required either way — an operator told
"macOS is unsupported" still deserves to be told so by `doctor` at setup rather
than by cargo mid-run. Documenting the limitation is a step on the way to the
transport, not an alternative to it.

**Rejected: require the QEMU backend with the reference `virtiofsd`.** A genuine
passthrough daemon might carry the inode where Apple's device does not, and this
was not measured. It is rejected regardless: it trades native virtualization for
emulation on every dispatch, and it would stake the feature on a configuration
chosen for no other reason, still without resolving whether connect succeeds.

## Amendment (issue #3111): a TCP fallback when the socket cannot cross

The Decision above treats "reach the proxy over a per-Box unix socket" as a
constant. It is not: the socket is a host path bind-mounted into the guest,
and not every configured runtime honors that mount as a live connectable
endpoint. A remote-context docker/podman talks to a daemon on a different
host entirely, so there is no local path to bind-mount from. Some VM-backed
runtimes share files into the guest through a passthrough layer that can
project a socket's *inode* — `stat` sees a socket-mode file — without wiring
a kernel endpoint behind it, so a client that connects gets ECONNREFUSED (or
hangs) even though the mount looks fine. `GOOS == "darwin"` was considered
and rejected as the test for this: the real answer turns on the operator's
own choice of runtime and VM/mount backend, which a compile-time constant
cannot see.

So capability is decided by a live probe, run once per Dispatch against the
actually-configured runtime, rather than assumed from the platform. The
launcher binds a throwaway unix socket on the host, launches a disposable
container under the configured `docker`/`podman` binary with that socket
bind-mounted in, and runs `driver-exec probe-registry-socket` inside it. The
guest-side check is deliberately two-part: `probeRegistrySocketVisible`
confirms the path exists and is socket-mode, and `probeRegistrySocketConnect`
confirms a connection actually completes — a stat-only check would call the
passthrough-inode case above "capable" when it is exactly the broken case
this probe exists to catch. `RegistryProxyTransport`
(`cmd/launcher/internal/runner/oci/oci.go`) reads the probe container's exit
code as the verdict — but the verdict is not the plain 0/1 the verbs
themselves would produce on their own terms. An old `driver-exec` — built
before these verbs existed — has no notion of `probe-registry-socket` at
all, falls through to its default flag-parsing path, and exits 1, which
would be indistinguishable from a genuine "incapable" answer if 1 were the
contract. So the verbs instead report through a pair of reserved exit codes
(`cmd/launcher/internal/registryprobe`, `ExitCapable`/`ExitIncapable`, 90/91)
that an old binary cannot structurally produce, and `RegistryProxyTransport`
treats every other outcome — a wedged daemon, a probe container that fails
to start, or a launcher new enough to send the verb talking to an image old
enough not to understand it — as an infrastructure error naming the exit
code and the possible version drift, rather than a silent downgrade to TCP
(issue #3120). The bwrap adapter carries none of this
machinery: it runs the sandbox directly on the host, with no VM or remote
daemon between the launcher and the guest for the socket to fail to cross, so
its own `RegistryProxyTransport` is a trivial stub that always reports
socket-capable.

> **Update.** Issue #3466 narrowed the rule stated above — that every
> non-verdict outcome is an infrastructure error rather than a downgrade to
> TCP. A no-verdict socket probe now triggers one control probe: a second
> throwaway container running the same verb, given an empty host socket
> path (`controlProbeNoSocket`) so that nothing is mounted at the socket's
> container path. A clean `ExitIncapable` from it reads as an ordinary
> socket-incapable verdict, falling through to the TCP path described
> below, so the version-drift hint above no longer rides a lone no-verdict
> socket probe that the control probe resolves. It still rides the
> both-probes-no-verdict path — a control probe that produces no verdict
> either is the same hard error described here, naming both exit codes and
> the possible drift — and it is unchanged on the tcp-reachability
> sub-probe's own no-verdict paths. A control probe reporting
> `ExitCapable` is an error too, but a distinct one carrying no
> version-drift hint: nothing mounted should be able to produce that
> answer, so version drift is not the explanation.
>
> The fallback this unlocks is not unconditional: `DeniesHostLoopback`
> still rejects it outright under a network mode that denies the
> host-loopback route, and `probeRegistryTCPReachable` must still confirm
> the `--add-host host-gateway` route live before the dispatch falls
> through. The #3467 amendment below records the runtime behavior — a
> socket mount the runtime rejects before the container starts — that
> motivated the change.

When the probe finds the socket incapable, the Box instead gets a TCP
endpoint: the launcher binds `registryproxy.Proxy.ListenAndServeTCP` on
`0.0.0.0:0` and the Box dials it by whichever hostname the configured
runtime uses for its own host-loopback gateway (`host.containers.internal`
for podman, `host.docker.internal` for docker and nerdctl), resolved either
by the runtime itself or by `--add-host <host>:host-gateway`. An earlier version of this
amendment bound `127.0.0.1:0` and simply trusted that route — review caught
that a plain Linux docker bridge resolves `host-gateway` to the bridge IP
(e.g. `172.17.0.1`), not loopback, so nothing was listening on the address
the guest actually dialled, and a remote-context daemon (a different
physical machine) has no route back to the launcher host at all regardless
of bind address. `RegistryProxyTransport` now runs a second, independent
live sub-probe (`probeRegistryTCPReachable`) whenever the first probe finds
the socket incapable and `networkMode` doesn't already deny host-loopback: a
second disposable container, wired with the same `--add-host` the real Box
would get, runs `driver-exec probe-registry-tcp` against a throwaway
listener on the launcher's own `0.0.0.0:0` bind. This sub-probe reads the
same reserved codes as the first: `ExitCapable` confirms the route is live
and `RegistryProxyTransport` reports the TCP transport as usable;
`ExitIncapable` is a hard error, the same tone as the existing
`networkMode`-denies-host-loopback branch, rather than a silent downgrade to
a Box that can never reach its registry proxy. Any other outcome — timeout,
exec failure, an old `driver-exec`'s fall-through exit 1 among them — wraps
a package-level sentinel (`errProbeNoVerdict`) instead of being folded into
that same "not reachable" error: `probeRegistryTCPReachable` short-circuits
on the sentinel and returns it straight out, rather than trying the other
`--add-host` mode and summarising both as "unreachable both with and
without a host-gateway mapping", because that summary would claim something
about a route the sub-probe never actually tested (issue #3120). This is
what makes AC 1 ("a Box on a runtime that cannot carry a unix socket reaches
the Registry proxy successfully") an assertion the probe actually proves,
including for the remote-context case: there the sub-probe's own container
fails to dial back, so the Dispatch errors loudly before any Box starts,
rather than silently falling through to the public registry.

**An every-interface port needs its own gate, because a socket's came for
free.** A unix socket's access control is filesystem permissions on its path
— nothing else on the host can open it without also being able to read that
path. The TCP fallback has no equivalent, and it binds every interface rather
than loopback (`dispatch/box.go`): the Box dials the host by name, resolved
either by the runtime itself or by `--add-host <host>:host-gateway` —
`probeRegistryTCPReachable` decides which (`runner/oci/oci.go`) — and on a plain
Linux docker bridge that name resolves to the bridge IP (e.g. `172.17.0.1`),
so a loopback-only bind would leave nothing on the address the Box dials.
That widens what the gate has to cover, from any local process on the host to
anything that can route to it — the same vector this ADR already treats as
adversarial (`agent/env-credential-scrub.sh`'s framing, "an Agent Box with
arbitrary code execution as its own uid"), reached from further away.
The bind is deliberately not narrowed to a gateway address; the #3772
amendment at the end of this ADR records why and what bounds the exposure. So
the TCP transport carries a per-run secret, minted fresh by
`newRegistryProxyTCPSecret` (`dispatch/box.go`, 16 `crypto/rand` bytes,
hex-encoded) and required on every request via the
`registrymanifest.TCPSecretHeader` header. `ListenAndServeTCP` checks it with
`crypto/subtle.ConstantTimeCompare`, not `!=` — a short-circuiting equality
check leaks the secret to the same local adversary a byte at a time, through
response-time variance, which is precisely the class of attack the socket's
filesystem permissions made moot. The check runs in front of both the
GET/HEAD gate and the credential-attaching `Rewrite` hook, so a request that
fails it never causes upstream to be dialled and never puts the real
registry credential at risk. `ListenAndServeTCP` also refuses to start at all
on an empty secret, rather than silently gating on an always-matching empty
string — fail closed, not fall open.

**The secret reaches the Box the same way the launcher's other bearer tokens
do.** `REGISTRY_PROXY_TCP_SECRET` is a bearer-token-shaped credential, so it
joins `GH_TOKEN`/`CLAUDE_CODE_OAUTH_TOKEN`/`ANTHROPIC_API_KEY` in
`offArgvKeys` (`cmd/launcher/internal/runner/offargv.go`), the set of
`box.Env` keys kept off a container CLI's argv — `docker`/`podman run`'s
argv, unlike an unshared socket, is visible via `ps`/`/proc` to any local
user for the container's entire lifetime. The OCI adapter's `ociRunEnv`
carries the actual value in the `docker`/`podman` subprocess's own
environment, and the render loop that builds `run` passes a bare `-e KEY`
(name only, no `=value`) for any key in `offArgvKeys`, which tells
docker/podman to forward the value from its own process environment rather
than from a literal argv assignment.

### The three original claims, corrected

- **"Opens no host TCP port."** No longer unconditionally true. The launcher
  opens a TCP port bound on every interface (`0.0.0.0:0`), gated by the
  per-run secret above, but only when the live probe finds the configured
  runtime cannot carry the socket across, and only for that one Dispatch. A
  runtime the probe finds capable — which includes every bwrap run, and every
  OCI run against a local daemon with a working bind mount — still gets the
  unix socket exactly as originally decided, and no port is opened at all.

- **"Behaves identically under bwrap and every OCI runtime."** No longer
  true, and no longer the goal. Transport selection is now a per-run,
  per-runtime decision made by `Runner.RegistryProxyTransport()`: bwrap's
  implementation is a constant, since it has no VM/remote-daemon boundary to
  fail across, while the OCI adapter's implementation genuinely probes. An
  OCI Box's registry traffic can now cross a real TCP hop that a bwrap Box's
  traffic never does — the two runtimes were never going to be able to
  behave identically once one of them could be pointed at a remote daemon at
  all, and pretending otherwise would have meant a silent failure instead of
  a fallback.

- **"Composes with `networkMode=no-host-loopback` rather than
  contradicting it."** This is the claim review found actually false in the
  naive implementation, not merely dated: a Box running under
  `NETWORK_MODE=no-host-loopback` has asked, by policy, for the host-loopback
  route the TCP fallback needs — under podman's pasta the route is genuinely
  blocked, so the Box would silently lose all registry access with no
  diagnostic; under docker, where `no-host-loopback` renders as plain
  `bridge` (which `docs/reference.md` documents as an inert-but-correct
  render, not yet a functional guarantee), the fallback would instead wire a working
  host-loopback route the operator's own network mode explicitly asked to
  deny. Composing the two knobs silently was wrong in both directions. The
  fix makes them mutually exclusive by construction instead:
  `RegistryProxyTransport` checks `networkMode.DeniesHostLoopback()` — true
  for `no-host-loopback` and for `none`, which denies the route by having no
  network at all — and when the probe has also found the socket incapable,
  returns an error rather than a usable TCP host. A Dispatch configured with
  a registry proxy in that specific combination now fails loudly, before any
  Box starts, instead of degrading into one of the two silent failures above.
  The Dispatch re-checks the same rule on the verdict it consumes (issue
  #3781), as the Signal socket already did, so a TCP verdict that reaches it
  under a denying mode anyway — a replayed cached one, say (#3775) — still
  fails closed rather than resting on the probe alone.

**What is unchanged.** The real registry credential still never reaches the
Box on either transport — the same `Rewrite`-hook `Header.Set` mechanism
attaches it only on the launcher-to-upstream hop, regardless of which
transport the Box-to-launcher hop uses. `GET`/`HEAD`-only is enforced
identically on both: on TCP the secret check runs in front of it, never
behind, but the method gate itself is the same `Handler` code path either
way, so a write is refused on either transport before it can reach the
`Rewrite` hook at all. And the
capability probe keeps this ADR's existing engineering discipline around
untested infrastructure paths: `RegistryProxyTransport` is exercised through
injectable seams (`probeSocketDir`, the `exec.CommandContext` call, the
timeout var), and no test in this repo starts a real container to exercise
it — the same posture the netrc/TOML extractor discussion elsewhere in this
file takes toward host-side parsing it would rather not fake with a live
service.

## Amendment (issue #3201): the cargo placeholder moves from the rewritten config to a replacement source

The #3053 amendment above got the shape of the problem right and half of the
mechanism wrong. Right: the Box holds no credential, yet cargo performs a
client-side credential lookup before it ever opens a socket, so something
has to answer that lookup with a value that is worthless by construction.
Wrong, in hindsight: it derived `CARGO_REGISTRIES_<NAME>_TOKEN` from the
*rewritten* `.cargo/config.toml` — the same in-tree host substitution
`intreebinding.go` performs for npm, yarn, and pnpm — because at the time
that rewrite was the only place cargo's binding lived at all.

That in-tree rewrite is retired for cargo. The repo's tracked
`.cargo/config.toml` is no longer touched — not rewritten, not tagged
`skip-worktree` — and cargo instead binds to the Forwarder through **source
replacement**, a stanza rendered into the Box's own `$CARGO_HOME/config.toml`
after the Target repo is cloned:

```toml
[registry]
global-credential-providers = ["cargo:token"]

[source.spindrift-upstream-<name>]
registry = "sparse+https://real-registry.example.com/index/"   # the repo's own, real URL
replace-with = "spindrift-registry-proxy"

[source.spindrift-registry-proxy]
registry = "sparse+http://127.0.0.1:<port>/<prefix>/"

[registries.spindrift-registry-proxy]
index = "sparse+http://127.0.0.1:<port>/<prefix>/"
```

The motive is lockfile identity, not the credential lookup this amendment
otherwise leaves alone: an in-tree rewrite of the index host poisons
`Cargo.lock` with the Forwarder's own per-run loopback address, so a
lockfile resolved inside the Box could never be committed back byte-identical
to one a developer resolves outside it. Source replacement leaves the real
URL in the repo's own config untouched, so cargo continues to record that
real URL in the lockfile regardless of which side of the Box boundary
resolved it. This is why the two mechanisms cannot compose for one row: once
an in-tree rewrite has already swapped the host, the real URL is gone from
the config and replacement has nothing left to key off of.

**What moves.** Under replacement, cargo binds a credential lookup to the
*replacement source's own name*, not the registry name the repo declared —
`CARGO_REGISTRIES_<original-name>_TOKEN` is inert once a source is replaced.
The placeholder this amendment renders is therefore keyed to the proxy
source name (`spindrift-registry-proxy`, reused when a route's local index
URL already matches the crates-io replacement's, else
`spindrift-registry-proxy-<prefix>`), and that name must also appear as a
`[registries.<proxy-source-name>]` table or `cargo:token` never looks the
placeholder up. Separately, and load-bearing on its own — verified against
real cargo 1.97.0 during the #3200 spike — an `auth-required: true` sparse
index (this ADR's own `credential-provider`-absent case from #3053) fails
client-side unless `[registry] global-credential-providers = ["cargo:token"]`
is present; that line was never needed for the in-tree rewrite, since a
rewritten config already carried whatever `credential-provider` line the
repo had written, but a synthesized replacement stanza carries none, so this
amendment's renderer always emits it once a replacement stanza exists.
`global-credential-providers` and the authenticated source-replacement path
both need cargo ≥ 1.74 — the #3200 spike verified end-to-end against 1.97.0,
not the floor itself, so a Box image pinned below 1.74 is untested territory
for a Target repo that declares named registries at all.
Cargo's source table also maps URL → source name 1:1, which is why one
route's proxy source is reused rather than reissued: two `[source.…]`
stanzas naming the same URL is a collision, not a redundancy. None of this
touches crate downloads — `config.json` is still fetched through the
replacement source, so the shape-keyed `dl` rewrite #3175 added still fires
exactly as before.

**What stays exactly as #3053 decided.** The placeholder is still a fixed,
self-documenting non-secret value, not a credential; it still rides only the
Box→Forwarder hop, with the real credential attached by the proxy's
`Rewrite` hook on the launcher→upstream hop; and this is still a Binding
change, not a proxy-policy change — the mechanism cargo binds through
changed, but what crosses the Box boundary did not.

## Amendment (issue #3248): reuse the repo's own claiming source name, don't always mint one

The #3201 amendment above got the mechanism right and missed one shape of
collision it creates. It scanned only the repo's `[registries.*]` tables and
always minted `[source.spindrift-upstream-<name>]` to carry the real index
URL. A Target repo that already runs the common pattern of replacing
crates-io with a corporate remote declares its own `[source.<name>]` for
that same URL — and the render's minted stanza then collides with it, verbatim:

```
error: source `spindrift-upstream-artifactory-remote` defines source registry `artifactory-remote`, but that source is already defined by `artifactory-remote`
note: Sources are not allowed to be defined multiple times.
```

This is the same URL → source-name 1:1 rule the #3201 amendment already
names above — "Cargo's source table also maps URL → source name 1:1, which
is why one route's proxy source is reused rather than reissued." That
paragraph reasoned about the collision *within* the rendered home config; it
did not anticipate the same rule biting *across* the merge with the repo's
own config, which is exactly what a minted name does whenever the repo has
already claimed the URL under a name of its own.

**The fix.** The scan also reads the repo's `[source.*]` tables, keyed on
their `registry = "…"` assignment. When a declared registry's index URL is
already claimed by a repo-defined source, the render reuses that source's
name instead of minting `spindrift-upstream-<name>`. Same-name stanzas merge
across cargo's config files, so the home config's `replace-with` lands on
the repo's own stanza rather than a second, colliding one. Given this repo
`.cargo/config.toml`:

```toml
[registries.artifactory-remote]
index = "sparse+https://artifactory.example.test/artifactory/api/cargo/remote/index/"

[source.crates-io]
replace-with = "artifactory-remote"

[source.artifactory-remote]
registry = "sparse+https://artifactory.example.test/artifactory/api/cargo/remote/index/"
```

the rendered `$CARGO_HOME/config.toml` now carries:

```toml
[source.artifactory-remote]
registry = "sparse+https://artifactory.example.test/artifactory/api/cargo/remote/index/"
replace-with = "spindrift-registry-proxy-<prefix>"
```

— naming the repo's own `artifactory-remote` rather than minting
`spindrift-upstream-artifactory-remote`, so the two stanzas merge instead of
colliding.

Two limits landed deliberately narrow rather than clever. First, the URL
match was byte-for-byte string equality on the index, not a canonicalizing
comparison — a differently-spelled but equivalent URL fell back to minting
rather than the render guessing at equivalence. The issue #3251 amendment
below narrows that first limit to the two axes cargo's own source matching
already collapses, and keeps it for everything past them. Second, a claiming
name that collides with a name the home render already owns (`crates-io`,
`spindrift-registry-proxy`, a route's own
`spindrift-registry-proxy-<prefix>`, or any `spindrift-upstream-<name>` the
render itself might mint for a declared registry) is never reused; that
fallback also mints, because a duplicate `[source.…]` table *within one
file* is a TOML error the merge behavior above cannot rescue.

**The chain, as a decision rather than an accident.** The repro repo above
does something else worth naming explicitly: its own `[source.crates-io]
replace-with = "artifactory-remote"` overrides the home render's
`[source.crates-io] replace-with = "spindrift-registry-proxy"`, because the
in-tree config wins cargo's merge. Once `artifactory-remote` is itself bound
to that route's Forwarder prefix by the fix above, cargo chains through it:
a plain crates-io dependency resolves crates-io → artifactory-remote →
that route's Forwarder, never touching the crates-io route at all. This
matches repo intent — the repo declared crates-io served from the corporate
remote — so it is accepted as the contract, not patched around: on such a
repo, the crates-io route's own prefix may see no traffic, and the named
registry route's credential and allowlist policy is what actually governs
crates-io fetches. `TestCargoRepoAwareConfig_RepoCratesIOReplaceWithChainsToTheNamedRegistryRoute`
in `cmd/launcher/internal/ecosystem/cargo/cargo_test.go` pins this as a
contract.

**What is unchanged.** A repo with no `[source.*]` claim on a declared
registry's URL still renders the pre-#3248 minted
`spindrift-upstream-<name>` output byte-for-byte. The warning contract —
undeclared-but-host-matching, declared-but-unbound — is untouched. Nothing
about what crosses the Box boundary changes; this amendment, like #3201
before it, is still a Binding change, not a proxy-policy change.

## Amendment (issue #3251): match the two URL axes cargo itself matches on

The #3248 amendment above declined to canonicalize, and the reason was a good
one: a render that guesses which two URLs "mean the same registry" eventually
guesses wrong, and minting a fresh source name is the safe way to be wrong.
That reasoning holds for URLs cargo treats as genuinely different. It does not
hold for URLs cargo's *own* matching already collapses onto one source. There,
minting a second name is not the safe fallback — it *is* the collision the
amendment exists to prevent. A repo that writes

```toml
[registries.artifactory-remote]
index = "sparse+https://artifactory.example.test/artifactory/api/cargo/remote/index"

[source.artifactory-remote]
registry = "sparse+https://artifactory.example.test/artifactory/api/cargo/remote/index/"
```

— the same index, spelled with and without its trailing slash — missed the
byte-for-byte match, got `[source.spindrift-upstream-artifactory-remote]`
minted for it, and hit the identical "already defined" error quoted in the
#3248 amendment above, gated on a spelling difference rather than on an absent
claim.

**The rule.** Cargo compares two source URLs through `SourceId`, which
compares `CanonicalUrl`s rather than strings, and two of that type's
normalizations are what this render now mirrors:

- **One trailing slash on the path.** `CanonicalUrl` pops a trailing empty
  path segment, so `…/index` and `…/index/` are one source. Exactly one
  slash — not a greedy trim.
- **Host case.** A URL's host is lowercased when it is parsed (WHATWG host
  normalization, nothing cargo-specific), so `Example.test` and `example.test`
  are one host and one source *to this key*. Go's `net/url` does not lowercase
  it for us, so `cargoCanonicalSourceURLKey` does it explicitly.

That function is where both live, and it is applied on both sides of the
match: to each repo `[source.NAME].registry` value when the claiming map is
built, and to each `[registries.NAME].index` value when it is looked up. It
canonicalizes the map *key* only — the `registry = "…"` value the render
emits is still the `[registries.NAME].index` spelling verbatim — not the
`[source.NAME].registry` spelling the key matched it against. The two are one
`SourceId` to cargo by construction, and the repo's own config outranks the
rendered home config on a key both set, so the reused name merges onto the
repo's stanza and the repo's spelling is the one that fixes the source's
*identity*. Which URL cargo actually fetches is a separate question the
stanza's `replace-with` answers: a replaced source is fetched from the local
proxy source, never from either spelling of the upstream index. Parsing the
URL at all folds the scheme's case as well (`HTTPS://` and `https://` key
alike) — the same WHATWG-level normalization the host axis rides on, and one
Go's `net/url` performs whether or not this key asks for it.

Keeping the trailing-slash trim off the *escaped* path is what holds the
percent-encoding promise below: trimming the decoded `Path` alone leaves
`RawPath` stale, and `URL.String()` then re-escapes from the decoded path,
decoding `%2F` into a structural `/` — two genuinely different `SourceId`s
folded onto one key — and dropping the trim entirely for any index whose path
carries percent-encoding.

**What stays un-canonicalized, deliberately.** `sparse+` is significant rather
than a spelling variant: `sparse+https://host/index` is a sparse-HTTP registry
and `https://host/index` is a git registry index — two source kinds, two
`SourceId`s. The prefix is therefore preserved in the key, and a pair
differing only there still mints. Route binding is no longer on this list
(issue #3665): the `[registries.NAME].index` host (`cargoIndexHost`) is
matched against the route's `UpstreamHost` case-insensitively
(`cargoRouteHostMatches`), at both the minted-name reservation and the
binding loop, so an uppercase-host index binds a lowercase `match-host` and
the reverse — the same case folding `registryvocab.HostKey` and the proxy's
own rewrite already apply, though not their port handling. The in-tree
config rewrite folds host case too, ASCII only (the issue #3706 amendment
below). The key above then folds that index's host, so the host-case axis
holds on a `[registries.NAME].index` spelling variant as well as a
`[source.NAME].registry` one. Past case the compare stays verbatim on
`host:port`, so a `cargo.example.test:443` index against a bare
`cargo.example.test` route host still binds nothing. Default ports
(`:443`), percent-encoding, `.git` suffixes, and github.com's own path
lowercasing are left alone too: cargo canonicalizes some of them, but the
surface this render reads is a Target repo's `.cargo/config.toml` registry
indexes, not git sources, and nothing observed there evidences a need — so
the #3248 caution against guessing still governs everything past the two
axes above. "Percent-encoding left alone" means no existing escape is
decoded or re-cased; the `url.Parse`/`String()` round-trip does still
escape a character the original spelling left bare, so
`sparse+https://h/a b/` keys as
`sparse+https://h/a%20b`. A value that does not parse as an http(s) URL with a
host keys on itself verbatim, which leaves the old byte-for-byte behavior in
place wherever canonicalization has nothing to say.

**The dedupe moves with the key.** The per-route "one replacement per distinct
upstream index URL" dedupe (issue #3256) canonicalizes on the same key, and has
to: two `[registries.*]` decls spelling one index two ways now resolve to the
same claiming source name, and emitting a `[source.<name>]` stanza for each
would put a duplicate table in one file — a hard TOML error, strictly worse
than the collision canonicalization removes. Collapsing them leaves one
stanza, carrying the first decl's own spelling. A name collapsed that way
still counts as bound, so the warning contract is unchanged — which also means
the collapse leans entirely on the fold being right: if cargo did not in fact
treat the pair as one source, the second registry would get no stanza, no
`replace-with`, and no warning, and a network-less Box would see it attempt
the upstream directly. That is the price of the two axes being read off
cargo's own `CanonicalUrl`, narrow and cheap to re-verify, rather than guessed
at. The collapse
applies the same way when no `[source.*]` claims the URL at all: cargo maps
one URL to one source name whether or not a repo stanza claims it, so two
minted stanzas for one index would still be two names for one source.

**Read off cargo's source, not a cargo binary.** No `cargo` is installed in
the environments this change was written and checked in, so the two axes are
taken from cargo's own `SourceId`/`CanonicalUrl` implementation rather than
from a fresh repro against a real `cargo build`. They are narrow and cheap to
re-verify if a Target repo ever contradicts them.

**What is unchanged.** A repo whose two spellings already agree renders
byte-for-byte as it did before. The second #3248 limit — a claiming name
colliding with one the home render already owns is never reused — is
untouched, and so is the warning contract for undeclared-but-host-matching
and declared-but-unbound registries. Nothing about what crosses the Box
boundary changes; like #3201 and #3248 before it, this is a Binding change,
not a proxy-policy change. `TestCargoCanonicalSourceURLKey` pins the two axes
and the `sparse+` exception directly;
`TestCargoSourceReplacements_ReusesClaimingSourceName_AcrossSpellingVariants`,
`TestCargoRepoAwareConfig_DedupeSameIndexURL_CanonicalizedRendersOneSourceTable`,
and `TestCargoRepoAwareConfig_ReusesClaimingSourceName_TrailingSlashDiffers`
in `cmd/launcher/internal/ecosystem/cargo/cargo_test.go` pin the rendered outcome.

## Amendment (issue #3467): the socket measurement was taken on an unshared path

The measurement in the #3110 amendment above was real, but it was not a
measurement of virtiofs. `/tmp` is not one of the paths Rancher Desktop
shares into its VM, so both rows in that table are an artifact of the docker
daemon creating the missing mount source on the VM's own filesystem, not of
virtiofs rejecting or mangling a socket inode.

**Re-attribution.** `-v /tmp/p.sock:/p.sock` produced an empty **directory**
in the container because there was no `/tmp/p.sock` for the daemon to mount
in the first place — the daemon, running inside the VM, found nothing at
that path on its own filesystem and created a directory there, the
`mkdir`-on-miss behavior docker applies to any bind mount whose source does
not exist. `-v /tmp/dir:/dir` came back **absent entirely** for the same
reason, one level up: the daemon created `/dir` as an empty directory in the
VM, and the socket the host held inside its own `/tmp/dir` was never part of
what got created. Neither row reached the sharing layer this ADR is about,
so neither says anything about what virtiofs does with a socket.

**The shared-path outcome.** Measured in the field (reported in issue #3466)
under the macOS per-user `$TMPDIR` — a `/var/folders/...` path, one on
Rancher Desktop's default share list — the daemon refuses the mount and
`docker run` exits 125 before the probe's throwaway container starts:

```
docker: Error response from daemon: error while creating mount source path '/var/folders/tn/.../T/spindrift-registry-probe-3723343767/probe.sock': mkdir /var/folders/tn/.../T/spindrift-registry-probe-3723343767/probe.sock: operation not supported
```

The path above is elided as `/var/folders/tn/.../T/` for width; the elision
removes only the random `$TMPDIR` component, leaving intact the un-nested
shape the "**Which shape #3110 met, and why.**" paragraph below reasons
from. The message comes from the same create-missing-mount-source path that
produced the empty directory on `/tmp`; the difference is that here the
create fails with `operation not supported` instead of succeeding. Whether
the guest is shown the socket inode at all, and what refuses the `mkdir`,
was not measured. What was measured is the outcome: on a shared path the
mount is rejected and the container never starts.

**Confirmed directly.** The operator ran the same dispatch twice. Under the
default `$TMPDIR` it hit the exit-125 failure above. Run again with
`TMPDIR=/tmp`, forcing the socket onto an unshared path, it came back clean:
socket-incapable verdict, TCP fallback, no error. The split tracks the temp
directory, not the transport.

**Two shapes, one conclusion.** "A unix socket cannot cross the macOS
host→VM boundary" was always true, but it shows up two different ways,
depending on whether the host directory holding the socket is shared into the
VM. Unshared, the daemon never sees the socket and fills the mount source
with an empty directory. Shared, the daemon rejects the mount and the
container never starts. Which shape an operator meets is a fact about the
directory the socket lands in, not about the transport. The #3110 conclusion
stands, and so does the TCP fallback the #3111 amendment built on it — only
the evidence for the socket's failure, and the shape that failure was
described as taking, were wrong.

**Which shape #3110 met, and why.** That directory is not simply `$TMPDIR`.
Both socket paths spindrift mints prefer `os.TempDir()` and fall back to the
short, unshared `/tmp` when the resulting path would overflow `sun_path` —
`registryProxySocketDir` for the proxy socket (`dispatch/box.go`) and
`probeSocketDir` for the probe's own (`runner/oci/oci.go`), both added for
issue #3077, whose triggering case is exactly macOS's per-user `$TMPDIR`
nested under `nix develop`'s own `nix-shell.XXXXXX/` prefix. That fallback
predates the #3110 amendment, and it is how a real dispatch reaches the
unshared path and meets the empty-directory shape #3110 recorded, while
#3466's field run — whose error names an un-nested
`/var/folders/.../T/spindrift-registry-probe-*` path — kept `$TMPDIR` and met
the rejected mount. The #3110 run's own socket path was not recorded, so that
is the route the code makes available to it, not an established fact about
it.

**Still one device, still one runtime.** The field observation above, like
the measurement it corrects, was taken only under Rancher Desktop on Apple's
Virtualization.framework with virtiofs. Nothing here measures Docker Desktop
or `podman machine` under `applehv`.

**Companion fix.** Issue #3466 landed the transport-probe change that reads
this rejected mount as a socket-incapable verdict. When the socket probe
returns no verdict, the prober runs one control probe — the same throwaway
container and verb with nothing mounted at the socket's container path — and
a clean incapable answer from it means the image and runtime are healthy
and the mount itself was rejected. That verdict is not itself the final
answer, though: unless the network mode already rules out the host-loopback
route, a second live sub-probe confirms the TCP fallback's own
`--add-host host-gateway` route actually works (`probeRegistryTCPReachable`)
before the dispatch ever falls through to the TCP transport. Before that
change, the rule that every non-verdict exit is an infrastructure failure
(issue #3120) governed the exit-125 shape above, and a dispatch that met
it aborted rather than falling back to TCP.

## Amendment (issue #3706): the in-tree config rewrite folds host case

The in-tree config rewrite (npm, yarn, pnpm; `InTreeBindings()` excludes
cargo) matches the upstream host case-insensitively, as the cargo route
binding above has since issue #3665 — though it folds ASCII only, where
`cargoRouteHostMatches` uses `strings.EqualFold`'s Unicode folding; the two
agree on every ASCII or punycode hostname. A tracked config spelling the host
in another case than the route's `UpstreamHost` otherwise kept the real
upstream URL, or, when another line spelled it the route's way, was
half-rewritten with the skip-worktree bit hiding the stale line from
`git status`.

`ApplyInTreeBinding` folds ASCII case over the whole `https://HOST` /
`http://HOST` needle, so the scheme folds along with the host (`HTTP://` is
the same URL). It matches on a folded copy of the config and splices the
local URL into the original by index, so only the matched span changes and a
path or token keeps its spelling; folding ASCII only is what keeps the byte
offsets aligned. A port stays part of the host: `host` and `host:8443` remain
distinct rewrites. The duplicate-host guard and the verb layer's same-host
collision drop key on the same fold, so two routes differing only in host
case collide rather than both running a rewrite pass. That drop also guards
the cargo home-render path, so two cargo routes differing only in host case
are dropped as collided too, matching #3665's case-insensitive binding.

## Amendment (issue #3772): the TCP binds stay every-interface, gated by the secret alone

The #3111 amendment's TCP fallback binds `0.0.0.0:0`, and so do the two
listeners that share its route: the signal socket's TCP arm
(`dispatch/signal_socket.go`) and the throwaway listener
`probeRegistryTCPReachable` dials back into (`listenTCPProbe`,
`runner/oci/oci.go`). On a host with a routable NIC that publishes each port to
the LAN for the life of the Dispatch. Narrowing the bind to the address the
Box dials was considered and rejected; the exposure is accepted instead.

No one host address is what the Box dials across runtimes: the docker
bridge's gateway, a VM-backed runtime's forwarder (Docker Desktop, Lima),
rootless podman, and a user network named by `PODMAN_NETWORK` each differ, and
the VM-backed ones have no host-visible gateway address to bind at all. A
wrong guess fails the Dispatch. TCP is already the last transport, so a
narrowed probe listener that misses hard-errors with nothing to fall back to,
and a narrowed proxy behind an every-interface probe passes the probe and
fails later, inside the Box.

The per-run secret is therefore the sole access control —
`registrymanifest.TCPSecretHeader` for the proxy, `signalwire.SecretHeader`
for the signal socket, each compared in constant time. What bounds the
exposure around it: each port is ephemeral and lives for one Dispatch; each
listener times out header and request reads and caps concurrent connections,
so an unauthenticated peer cannot hold the pre-auth surface open; and both
refuse to bind at all under a `NETWORK_MODE` that denies host loopback. The
probe listener needs no secret, because it accepts one connection and closes
it, carrying no credential and no payload. It stays every-interface so it
tests the same route the real listeners serve.

Binding only the address the probe's dial-back arrived on (its accepted
connection's local address, carried out through the transport verdict) is
possible future hardening, not an open item.

## Amendment (issue #7963): npm-family lockfile identity rides a git clean/smudge filter

The #2856 update above assumed yarn classic rides npm's Binding verbatim.
For `yarn install` it does not: yarn v1 fetches the absolute `resolved` URLs
in `yarn.lock` exactly as written, so a registry bound through env vars or
config (`npm_config_registry`, the in-tree `.npmrc` rewrite) never redirects
it, and the fetch goes straight to the real registry with no credential.
Rewriting the tracked lockfile in tree cannot work either: the Agent commits
the lockfile mid-run, so a rewritten one ships Forwarder URLs in the PR, and
`skip-worktree` cannot hide a file that is meant to change (it also collides
with harness-driven `Rebase`, as the consequences above record).
Cargo solved the same lockfile-identity problem with source replacement (the
[#3201 amendment](#amendment-issue-3201-the-cargo-placeholder-moves-from-the-rewritten-config-to-a-replacement-source));
yarn v1 has no such feature, so the npm-family counterpart is a git filter
(issue #7961).

**The filter.** Smudge maps upstream to Forwarder on the way into the working
tree; clean maps Forwarder to upstream on the way into the index, so git only
ever records real URLs. It is armed through the clone's private git config
and its `info/attributes`, neither tracked nor bundled, and marked `required`
so a filter failure fails the git command rather than committing unfiltered
bytes. The driver is a verb of the in-Box binary that already runs
`bind-registry`: no new executable is baked into the image. It reads only a
mapping file under the clone's git directory, written at bind time from the
Registry proxy manifest, so it behaves the same for the Agent's shell,
subagents, and the Box's own git, whatever their environment.

**The mapping.** One exact pair per Registry route: the upstream base URL and
`http://127.0.0.1:<port>/<route prefix>/`, which is
`ecosystem.RouteLocalURL`'s output plus a trailing `/`. Routes are
host-rooted with per-host prefixes
([ADR 0047](0047-registry-routes-host-rooted-enforced-by-construction.md)),
so the pairs are already one-to-one; a host shared by several routes gets no
pair (amended by issue #7965). The manifest route carries `upstreamScheme` so the upstream base URL
can be rebuilt. Matching is on exact bytes, not
case-folded, so `clean(smudge(x)) == x` for any lockfile that names no
Forwarder URL. Unlike the in-tree `.npmrc` rewrite, which folds host case
(the issue #3706 amendment), the filter does not, so a lockfile spelling a
routed host in another case is left untouched like an unrouted one. A host
with no route (say `registry.yarnpkg.com` when only the private registry is
routed) is left untouched and fetched as before.

**Arm and revert.** Both transform the lockfile in place and refresh the
index; neither does a checkout, which would discard working-tree content on a
resumed or recovered branch. Arm runs in the bind phase after branch recovery
and before prefetch, so a Consumer's prefetch install already goes through
the proxy. Revert runs on every exit path: it applies the clean mapping to
each armed lockfile, removes the filter config and the attributes entry, and
refreshes the index. Uncommitted edits survive, now with real URLs. New
entries need no extra binding: the npm packument rewrite (#3401) already
points `dist.tarball` at the Forwarder, and the clean filter restores the
real URL on `git add`.

**Placeholders.** yarn v1 aborts on any unset `${VAR}` in `.npmrc`. While at
least one tracked yarn v1 lockfile is armed, every `${NAME}` the tracked
`.npmrc` references in a credential key (`_authToken`, `_auth`, `_password`,
`username`) that is unset in the Box gets a fixed, recognizable, inert
value exported to every Agent command; a name already set is never overridden.
The condition is #7961's own: the placeholders are an export of the yarn
Strategy, and an armed v1 lockfile is the only content signal that tells a
yarn v1 repo from a berry or npm one without a declared yarn version, so the
Box still never names an ecosystem. A repo with a tracked `.npmrc` but no
tracked v1 `yarn.lock` (a fresh project, or one that ignores its lockfile)
therefore gets no placeholder, and `yarn install` there still aborts on the
unset name until the Consumer sets it in the Box environment; widening the
trigger is a follow-on, not part of this amendment. The placeholder is safe
because the proxy always deletes the client's own `Authorization` header
before going upstream (`pr.Out.Header.Del("Authorization")` in
`registryproxy.go`), so it never reaches a routed upstream, and an unrouted
host gets a worthless token rather than a real one.

**Redirects are unchanged.** `httputil.ReverseProxy` is single-hop, so a
tarball `302` is relayed to the client and not followed: no credential
crosses a redirect. yarn v1 follows it to the signed storage URL itself, so
any such storage host must be reachable from the Box.

**Scope.** The yarn classic `yarn.lock` goes first. Which lockfiles qualify
is declared as a setting on the Ecosystem Strategy
([ADR 0048](0048-ecosystem-knowledge-is-one-row-and-a-route-credential-is-per-host.md)):
lockfile basenames plus a content predicate, here the `# yarn lockfile v1`
header, so berry lockfiles never match and the Box never names an ecosystem.
npm's `package-lock.json` is a named follow-on under the same rule. The
settle lockfile scan (#3199) stays as the tripwire for anything the filter
did not cover.
