# Intercept Binding is a second Binding, behind a per-Box CA the launcher holds

Status: accepted

## Context

[ADR 0044](0044-private-registry-credentials-live-in-a-launcher-side-proxy.md)
rejected "TLS interception with a per-run ephemeral CA" for v1. It called
interception "the only design needing *zero* per-toolchain knowledge" and
rejected it "on reviewability, not correctness", because "the alternative's
cost turned out to be smaller than feared". It also wrote down how to reopen
the question: the binding mechanism is "a swappable last mile", and
interception "can be added later as an additional binding mode, on evidence".

The evidence has arrived. The alternative, pointing each toolchain's config at
the Forwarder's local URL, breaks wherever a real registry URL is written
somewhere the toolchain reads verbatim:

- Yarn classic fetches the absolute `resolved` URLs in `yarn.lock`. Serving it
  took a git clean/smudge filter over the lockfile and inert placeholders for
  unset `.npmrc` variables (issues #7961, #7963 to #7965).
- npm's `package-lock.json` has the same problem and is a named follow-on.
- cargo, npm and NuGet each need the proxy to rewrite URLs inside response
  bodies so that embedded links stay on the credentialed path (ADR 0045).
- Every new ecosystem needs a Strategy with Binding code before it works at
  all. pip, Maven and others have none.

All of that work exists because the toolchain must be told a URL other than
the real one. Under interception it keeps the real one.

## Decision

1. **Intercept Binding is a second variant of Binding. Config Binding stays
   the default.** Everything above the Binding is shared: Registry routes,
   Credential references resolved on the host, the read-only `GET`/`HEAD`
   contract, and the enforced path-set of
   [ADR 0047](0047-registry-routes-host-rooted-enforced-by-construction.md).
   Deleting Config Binding is a separate, later decision, made on evidence
   from real runs.

2. **Only Registry route hosts are intercepted.** Inside the Box each route's
   hostname resolves to the Forwarder. No other traffic is steered: it leaves
   the Box as it does today, and the interceptor never sees it. This is not an
   egress proxy and carries no allowlist.

3. **TLS terminates in the launcher.** Under Intercept Binding the Forwarder
   carries the still-encrypted connection to the Registry proxy and reads none
   of it. The proxy terminates TLS, selects the route by server name, applies
   the path-set and the credential, and re-originates upstream over verified
   TLS.

4. **Each Box gets its own Box CA, and its private key never leaves launcher
   memory.**
   - The launcher generates it when it starts that Box's Registry proxy and
     drops it when the Box exits. Each fix pass gets a fresh one.
   - It is name-constrained to the route hosts and, as X.509 name
     constraints always allow, their subdomains, so it cannot vouch for any
     other site, even inside its own Box.
   - It is two certificates, a root and one intermediate. The root signs the
     intermediate and its key is discarded at once. The intermediate carries
     the name constraints and issues the leaves. The Box trusts the root, and
     the proxy serves a leaf with the intermediate.
   - The constraint sits on the intermediate because the spike (issue #8037)
     found the JVM ignores a name constraint on a trusted root and enforces
     one on an intermediate. Every other runtime tested enforces both.
   - Its expiry is the Box's maximum run time plus a small margin. Expiry is
     the backstop. Dropping the key is the control, so nothing is revoked or
     rotated. (Amended by issue #8042: the expiry is a fixed 24 hours, since no
     per-Box maximum run time exists yet to derive it from.)
   - Leaf certificates are minted per route host on demand and held in
     memory.
   - Only the root's public certificate enters the Box.

5. **The choice is one setting for the whole routes file.** A Dispatch runs
   every route under Intercept Binding or every route under Config Binding. No
   Box runs both.

6. **CA trust is one Runtime trust table, keyed by runtime and not by
   ecosystem.** It is applied to every intercepted Box, whichever Strategies
   are in play. A runtime that needs a generated artifact, such as a JVM
   truststore, is one row with a generator. Launch refuses Intercept Binding
   when a route's ecosystem has no known way to trust the Box CA, instead of
   failing mid-run on certificate errors.

   This is a deliberate exception to
   [ADR 0048](0048-ecosystem-knowledge-is-one-row-and-a-route-credential-is-per-host.md),
   which puts every per-ecosystem fact on the Strategy. Trust belongs to the
   TLS stack: one Node row serves npm, yarn and pnpm, and a new ecosystem on a
   known runtime costs nothing.

7. **A Declared-path route needs no Strategy.** Under Intercept Binding a
   route may be served for an ecosystem with no Strategy, provided the
   operator declares the path prefixes its credential may reach, using the
   existing `allow` list. Where a Strategy exists the path-set is derived as
   today. Enforcement is unchanged, and only the source of the set differs.

   A Declared-path route may also pin a Strategy-derived host; see the
   [issue #8126 amendment](#amendment-issue-8126-a-declared-path-route-may-pin-a-derived-host).

8. **Sequence: spike, then the lockfile cases, with new Config Binding glue
   paused.**
   - The first ticket was the spike, reported under "Spike findings".
   - The first real target is the npm family with lockfiles holding absolute
     URLs, yarn classic and npm `package-lock.json`, served with no lockfile
     filter and no response repointing.
   - The npm `package-lock.json` lockfile filter is not built. Config Binding
     gets bug fixes only.

## Considered options

- **A general egress interceptor.** All Box HTTPS would pass through one
  host-side proxy that intercepts route hosts and splices the rest through
  untouched. It gives a single place to add an allowlist or other credentials
  later. Not chosen: the goal is less per-ecosystem glue, not egress control,
  and it would make every Box connection depend on the interceptor. Item 2 can
  grow into it without redoing the certificate work.
- **Replace Config Binding outright.** The largest reduction in glue. Not
  chosen: it leaves no path for sites that ban TLS interception, which was ADR
  0044's reason for rejecting it.
- **Terminate TLS in the Box.** The Forwarder would hold the CA key and send
  plaintext to an almost unchanged proxy. The key would be worth little: it is
  trusted only inside that Box, constrained to route hosts and short-lived.
  Not chosen: reviewability was the original objection, and "the signing key
  never enters the Box" is the simpler claim to defend.
- **Per-route choice of Binding.** Would let one registry move alone. Not
  chosen: a Box running both variants needs every Strategy to skip its Config
  Binding for intercepted hosts only, which is new per-ecosystem branching. It
  can be added if a Consumer needs it.
- **Trust as a field on each Strategy.** Keeps ADR 0048's rule whole. Not
  chosen: it repeats the Node fact three times and gives every new ecosystem a
  trust step again.
- **A single name-constrained root.** One certificate fewer, and the first
  shape proposed. Not chosen: a JVM trusting that root accepted a certificate
  for a name outside the constraint, so Gradle would have had no protection.
- **One CA per Dispatch, or a CA rotated on a timer.** A per-Dispatch CA helps
  only if something persisting between Boxes embeds the trust, and nothing
  does. Rotation breaks long-lived processes that read trust once at startup,
  such as a Gradle daemon.
- **Host-wide access under Intercept Binding.** No path-set, so no ecosystem
  knowledge at all. Not chosen: it reverses ADR 0047 and would let a
  prompt-injected Agent read every repository the credential can see.

## Consequences

- **What Intercept Binding removes, per ecosystem:** config rewrites and env
  overrides that re-point URLs, response-body repointing, and the lockfile
  filter.
- **What stays:**
  - Path-set derivation and Route discovery still read each ecosystem's
    committed config. They are policy, not Binding.
  - Same-host learned subtrees still apply. The response rewrites run in
    observe mode, so a matched response is relayed unchanged while each
    same-host URL it would have repointed adds its subtree to the route's
    learned set, as under ADR 0047. An off-host URL is never learned.
  - Inert placeholders stay for toolchains that refuse to start without a
    credential, such as yarn classic on an unset `.npmrc` variable.
  - The upstream auth scheme is still one per host.
- **A request to a route host outside the path-set is refused.** Under Config
  Binding such a request left the Box directly, without a credential. Under
  Intercept Binding the whole host resolves to the Forwarder, so it gets a
  403.
- **Hosts that are not routes are untouched.** A redirect or embedded URL
  pointing at one, such as a storage CDN, goes direct and unauthenticated, as
  it does today.
- **A hand-declared path-set is likely broader than a derived one**, and
  Route discovery and `doctor` drift checks cannot help with an ecosystem
  they cannot read.
- **A Consumer who cannot use interception stays unserved for npm lockfiles**
  until the pause in item 8 is revisited.
- **Both variants are maintained and tested** until Config Binding's future
  is decided.

## Spike findings

The spike (issue #8037, reported on #8033) ran on one Linux host with bwrap
behind pasta, rootless podman and rootless Docker Engine, using a real Box
image. It answered the open questions this ADR was proposed with.

- **Port 443 inside the Box.** The Box cannot bind 443 as first rendered: it
  runs as an unprivileged user with every capability dropped, and the port
  floor in its network namespace is 1024. Lowering the floor to 443 in the
  Box's own namespace fixes it with no capability added back and no host
  privilege. Rootless Docker already sets the floor to 0 there, so it binds
  without the flag. Built: every Runner renders the same floor of 443. OCI
  passes `--sysctl`, and bwrap's pasta wrapper writes it before the exec.
  bwrap with `networkMode` `host` or `none` has no wrapper to lower it in,
  so launch refuses Intercept Binding there.
- **Steering.** OCI `--add-host <route-host>:127.0.0.1` and a synthesised
  bwrap `/etc/hosts` both resolve a route host to loopback. Built as
  observed.
- **Runtime trust.** Every runtime tested honours a trust variable and
  enforces a name constraint on an intermediate. All but the JVM enforce one
  on a trusted root too. The JVM ignores it there, which is why item 4 puts
  the constraint on an intermediate. The JVM also reads no PEM bundle: it
  needs a generated truststore holding the public roots as well as the Box CA
  root, named through `JAVA_TOOL_OPTIONS`. Built as the Runtime trust table:
  `SSL_CERT_FILE`, `GIT_SSL_CAINFO`, `NODE_EXTRA_CA_CERTS`,
  `CARGO_HTTP_CAINFO` and the JVM row. `PIP_CERT` was not needed, since
  `SSL_CERT_FILE` sufficed for pip.
- **TCP-fallback secret.** Settled by reasoning, then built: with encrypted
  bytes there is no HTTP header to carry it. The Forwarder writes it as a raw
  preamble of exactly its length. The launcher reads that many bytes under a
  short deadline, compares in constant time, and closes the connection before
  the handshake on any mismatch, so no certificate is minted for an
  unauthenticated peer.
- **Registries on ports other than 443.** Out of scope. Intercept Binding
  serves only 443, and launch and `doctor` name any route on another port.
  Config Binding serves those registries.
- **HTTP/2.** Out of scope. The interceptor offers HTTP/1.1 only.

The spike did not observe rootful Docker Engine, nerdctl, yarn berry, Gradle
itself (only a plain JVM HTTP client), `dotnet restore` (only an HTTP client
on the same runtime) or macOS container desktops. Claims about them are
expectations, not evidence.

## Amendment (issue #8126): a Declared-path route may pin a derived host

A Declared-path route may also pin a host the Target repo's committed config
names a registry on, which a Strategy would otherwise derive. Launch used to
refuse that. Its `allow` prefixes now replace the derived set: nothing the
repo's config names is added, and nothing is learned from upstream responses,
because a pinned route carries no derived subtrees for [ADR
0047](0047-registry-routes-host-rooted-enforced-by-construction.md)'s same-host
learning to rewrite.

A derived path-set widens whenever someone merges a new registry into the
repo's config, and an operator who wants it to change only when they edit the
routes file had no way to say so. `allow` keeps one meaning everywhere, "these
paths", and `path-set` chooses whether they add to the derived set (the
default) or replace it, so ADR 0047's "`allow` is additive only" still holds
for a derived route. `spindrift doctor`'s `registry-route-declared` row lists
the derived subtrees a pin leaves out. Config Binding still refuses a
Declared-path route.
