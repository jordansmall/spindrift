# Backends and Drivers are trust-no-one WASM Connectors

Status: proposed

## Context

spindrift began as one opinionated workflow and is now a platform: five
backends, three Drivers, and contributors about to add support functions of
their own. Every backend and Driver lives in core. ADR 0068 and ADR 0066 made
each one a Strategy literal behind a Bundle, and core's Go tests already run on
the forge fake, so adding one in-tree is a row, a package and a fragment
folder. What remains in-tree is the cost a contributor cannot avoid: editing
core, running core's pipeline, sharing core's release cadence.

ADR 0067 decided the shape of an out-of-tree Driver, a process seam, and
deferred building it until a second party needed it: "a versioned contract with
no second party is a cost with no reader". This ADR builds the seam anyway, for
backends and Drivers together, as a deliberate platform bet. Pipeline speed is
not the reason. The 2026-10-20 profiling put each per-adapter check at 4–8s,
with evaluation and cache staleness as the real cost, so that is a separate
campaign.

A backend adapter runs in the Launcher's trusted half and holds the real forge
token. The github adapter shells out to `gh`, which holds it too. A Connector
from outside core, or a first-party one compromised through a flake update,
would sit next to the most powerful credential in the system. Security is the
constraint this design is ranked by.

The question was grilled on 2026-11-09. Specs #6750–#6759 carry the work.

## Decision

1. **Trust no one.** Every Connector is treated as hostile, first-party
   included. A Connector is a WebAssembly module, run in-process by an embedded
   runtime (wazero: pure Go, no cgo, the same on macOS and Linux). A module has
   no filesystem, environment, sockets, subprocesses or clock except what the
   Connector host grants. Isolation comes from the format, not the operating
   system, which a process seam cannot offer on macOS.
2. **One Host call for network Connectors.** A backend Connector is granted
   `http_request` (and logging). (Amended: there are two Host calls and no
   logging. Issue #6884 added `http_response_header` and issue #7384 dropped
   logging; see the amendments below.)
   The Connector host:
   - checks each request against the row's **Route table** (host, method and
     path pattern, validated like registry routes, ADR 0045/0047);
   - attaches the credential itself;
   - sends the request;
   - records an audit entry;
   - refuses anything else unsent.

   A Driver Connector is granted no Host calls: it only transforms the
   Pass-log lines it is given. A Connector never holds a credential.
3. **The Route table is a permissions manifest.** Doctor lists it, and a
   Connector update that widens it surfaces as a diff. Nix's lockfile already
   pins a Connector's content.
4. **Outputs are untrusted.** Every result is schema-checked and size-capped,
   and text is handled like issue comments. A Connector that traps, exhausts its
   budget (its own work; see the #7097 amendment) or exceeds its memory fails
   closed with a named error.
5. **The contract is translation primitives; core owns policy.** A method
   enters the Connector protocol only if answering it needs the backend's API.
   Moving into core:
   - branch naming (`AgentBranch`; done, #6859);
   - dependency and touched-file parsing (`DepsOf`, `TouchesOf`; done, #6802);
   - record and verdict rendering;
   - the github-tracker marker (done, #6880);
   - transient-versus-permanent classification.

   Local-only interfaces never enter the protocol. Optional interfaces become
   handshake capabilities. The tracker axis is designed from jira and the forge
   axis from forgejo, beneath the Settle Lander (#6568).
6. **Git stays in core.** Clone, push, rebase and bundle relay run in core's
   trusted git plumbing, which attaches its own credentials. A Connector
   computes URLs and refs, never with a token embedded.
7. **Built-in backends.** `local` and `git` stay native. The line is principled:
   built-ins are exactly the backends needing capabilities Connectors are
   denied (filesystem, git). Core's shared test Fake and test fake Driver are
   Connectors, so every core test crosses the real seam (ADR 0067's all or
   none). Native network adapters and native Driver Strategies may coexist with
   Connectors only during a migration window, which closes when github's merge
   crosses (amended by issue #6888: the window is closed; see its amendment).
8. **Drivers cross in the same campaign. Runners never do**, because they are
   the sandbox.
9. **The Box ends with no forge credential.**
   - The `BOX_FORGE_AND_ISSUE_ACCESS` default flips to `read-only` after a
     deprecation window.
   - Every in-box forge read an agent needs becomes a Signal-socket verb,
     answered by core through the backend.
   - The code plane becomes host-seeded on every forge, generalising ADR 0033:
     the Launcher fetches host-side with its own credentials and gives the Box
     a read-only mirror to clone from, and the Box hands back a bundle. Each
     fix pass gets a fresh seed. Today the Box clones github and forgejo
     directly with the Box token, so this has to land before the token goes.
   - The Box token, in-box CLIs, in-box CLI setup and the credential helper are
     then removed, but only after the github read path has crossed.

   A Connector's in-box half is prompt fragments only; today's in-box path is
   core-owned legacy.
10. **Connector protocol versioning.** Semver `0.y.z`, independent of
    spindrift's release version. A `0.y` bump is breaking and `0.y.z` is
    additive. Core supports the current and previous `0.y`. The handshake
    returns `{protocolVersion, capabilities}` and refuses an out-of-range
    Connector with an error naming both versions. A Go SDK hides the encoding;
    the protocol, not the SDK, is the contract.
11. **One repository, three flake roles.**
    - The root flake is the batteries flake and keeps the `spindrift` name and
      URL, with github still the default.
    - Core is a subflake, imported alone as
      `github:jordansmall/spindrift?dir=core`, as a thin wrapper reading the
      source tree in place.
    - Each Connector is a subflake under the Connector directory.

    The root plain-imports core and the Connectors, with no flake inputs
    between in-repo pieces. A Connector exports `lib.connector { core }`, and
    the batteries flake always passes its own core. The registry is the module
    system: each Connector ships a flake-parts module contributing to
    `spindrift.connectors.<name>`, so duplicate names and duplicate knobs fail
    at evaluation (withdrawn in favour of registration as data; see the
    "Registration is data" amendment, decision 11). Each Connector carries its
    own release-please package and CODEOWNERS entry.

    A guard forbids Connector Nix from reaching outside its own directory. A CI
    tripwire evaluates the layout under Lix and CppNix. A physical split later
    is a mechanical history filter, and never needed.
12. **CI gating.** A PR touching the contract (SDK, canonical types, Host calls,
    protocol schema) requires every first-party Connector's conformance suite.
    Other PRs run none.
13. **Proof order.**
    1. `claude` in shadow mode: the plumbing proof.
    2. github reads in sampled shadow mode: the TNO proof.
    3. jira, full cut-over: the first writes.
    4. forgejo: the forge axis.
    5. `opencode` and `pi`.
    6. github writes, merge last, which closes the window.

    In shadow mode the native path stays authoritative and divergences are
    recorded. Each shadow cuts over after 20 consecutive clean dogfood runs.
14. **Two layers before anyone else's code runs.** The Launcher runs on the
    host, not in a container: as the operator's user locally, and on the CI
    runner VM in CI. A wazero escape inside it would be arbitrary code with:
    - the operator's home directory, including SSH keys and the vault or
      password-manager CLIs the `_CMD` knobs call;
    - the container runtime's control socket;
    - every Launcher credential.

    WebAssembly isolation is the only layer while every Connector is
    first-party and reviewed, hardened from the first Connector:
    - pin wazero and track its security releases;
    - fuzz the Host-call boundary;
    - prefer wazero's interpreter to its compiler, unless the per-line cost
      measured in the claude proof rules it out.

    Before any third-party Connector can run, the Connector host moves into a
    **Connector sandbox**: an empty container started by the same runner that
    starts Boxes, with no mounts but the host binary, no network and no
    credentials. On macOS that means a container in the runner's VM, not a weaker
    process sandbox. `http_request` crosses back to the Launcher over the
    sandbox's attached stdio (see the #7013 amendment), and the Launcher still
    checks routes, attaches credentials and audits. The protocol does not
    change, so Connectors do not notice.

### Layout evidence

A spike on 2026-11-09 tested each layout in a throwaway repository under Lix
2.95.4 and CppNix 2.35.3:

| layout | Lix | CppNix |
|---|---|---|
| `path:` inputs between in-repo subflakes | fails: copies only the subdir, so `../` escapes to `/nix/store` | works |
| relative `git+file:.?dir=…` inputs | stale: the lock pins a past commit of the same repo | stale |
| plain imports at the root, thin subflake wrappers | works, edits seen immediately | works |
| `?dir=core` standalone, reading `../` | works | works |
| Connector subflake with core overridden to the local tree, no lock write | works | works |

## Considered Options

- **A process seam (ADR 0067), with JSON-RPC over stdio and credential
  brokering.** Keeps the token out of the process, but a process keeps every
  ambient power the operating system grants it, and macOS has no bwrap to take
  them away. Rejected: TNO holds on both platforms only with WASM.
- **Go composition per Consumer** (the xcaddy model). Rejected:
  - every composition is a distinct binary, so no Consumer gets cached
    binaries;
  - Go's vendor hash is fixed per composition;
  - core's internal interfaces would become public API;
  - Connectors would be Go-only.
- **First-party Connectors compiled in, third-party ones over the seam.**
  Rejected: an in-tree path would be a privileged second contract that never
  tests the real one.
- **Strict all-or-none, with `local` and `git` as Connectors.** Rejected: it
  would grant filesystem and git Host calls for two backends, against TNO.
- **Mirroring today's 57 seam methods, or mirroring now and redesigning
  later.** Rejected: it freezes accidents into a versioned API, and it leaves
  policy inside untrusted code.
- **Separate repositories immediately.** Rejected while the protocol churns at
  `0.y`: every contract change would become a multi-repository update. The
  subflake layout delivers the ownership, versioning and CI separation now.
- **A root core flake with batteries in a subdirectory.** Rejected: it breaks
  every Consumer URL.
- **Lockstep or per-capability versioning.** Rejected: lockstep breaks every
  Connector on every core major, and per-capability negotiation solves a
  problem there is not yet.
- **Keeping a Box-side forge path.** Rejected: it doubles every Connector's
  surface and leaves a credential beside the agent.
- **WebAssembly isolation as the only layer, permanently.** Rejected: a
  runtime escape would land with the operator's full user privileges. It is
  accepted only while every Connector is first-party.
- **A bwrap helper process for the Connector host.** Rejected: there is no
  bwrap on macOS, and `sandbox-exec` is deprecated. The runner already
  isolates on both platforms.
- **The Connector sandbox from the first proof.** Close. It was deferred
  because a runtime escape during the proofs would need both a malicious
  first-party Connector and a wazero bug, and the sandbox adds a container
  start per run.

## Consequences

- ADR 0067 is superseded on the seam's shape and its triggers. ADR 0009's
  closed registry opens through the module system (since replaced by
  registration as data, decision 11). ADR 0068's network Backend
  Strategies move into Connectors, and the built-ins keep theirs. ADR 0013's
  contract becomes primitives with handshake capabilities. ADR 0034 gains the
  credential-free Box as its end state.
- The github Connector runs on REST, so the host no longer needs `gh`.
- A Connector can still misreport what its backend said, and can still do
  anything its Route table allows. TNO bounds that and makes it visible; it
  does not prevent it. Core, the batteries flake and the Consumer's selection
  of Connectors remain the root of trust.
- `?dir=core` fetches the whole repository, so separation holds at evaluation,
  not download.
- Reading above the subflake's own directory depends on how both evaluators
  handle sources today. The tripwire turns an evaluator change into a CI
  failure. Moving core sources under the core directory is the fallback.
- Flipping the Box default, removing `read-write` and removing the Box-token
  knobs are versioned breaks with migration notes.
- GitHub App token refresh is honoured by the Connector host. Dogfood does not
  use the App yet; its setup is separate work.
- The Connector sandbox is a hard gate on the protocol's first outside
  release (spec #6763). Once it lands, each run pays a container
  start and each Host call pays a local socket hop.
- With the code plane host-seeded, the Box's mounts include a read-only mirror
  on every forge, not only `local`. That widens ADR 0033's documented
  exception to sharing no host filesystem from one forge to all of them.

## Amendment (issue #6798): the launcher keeps the interpreter

The per-line cost measured in the claude proof does not rule the interpreter
out, so the launcher's `connectorhost.Load` stays on wazero's interpreter and
decision 14's interpreter rule stands as written. Test binaries keep
`LoadCompiled`.

Measured with `BenchmarkConnectorDecode`, `BenchmarkConnectorHeartbeat` and
`BenchmarkConnectorLoad` (medians of 5; Linux amd64, Ryzen 9 5950X, go1.26.8,
wazero v1.11.0; the 4.38 MB claude Connector, stock Go `GOOS=wasip1`; a
corpus of 769 lines, 560,290 bytes, from 11 `pass.jsonl`):

| bench | native | interpreter | compiler |
|---|---|---|---|
| Decode, per line | 24.2 µs | 15.3 ms | 2.0 ms |
| Heartbeat (97-byte chunks through `NewHeartbeatWriter`), per line | 27.7 µs | 16.1 ms | 2.2 ms |
| Load (wasm bytes to ready Strategy) | n/a | 175 ms | 1.14 s |

The interpreter is about 630x native per line and the compiler about 83x, so
the compiler is about 7.6x faster per line but costs about 6.5x more to Load
without a cache. Heartbeat framing adds 5 to 15 percent over bare decode,
about 5 percent under the interpreter. The numbers are host-relative; the ratios are what matter.

What the live heartbeat needs is far below the interpreter's rate. The
densest real pass in the corpus emits about 2.8 lines/s (61 lines in 21.9 s,
`real-conflict-resolve-error`); the interpreter sustains about 62 lines/s
through the heartbeat, roughly 20x headroom, and about 5 percent of one core
at the real rate. (Not on dogfood-sized lines; see the #6849 re-measure
below.)

The compiler would add surface for a gain the heartbeat does not need. It
generates native code in the launcher's process from an untrusted module, so
a compiler bug becomes a host memory-safety escape, beyond the interpreter's
"wazero escape" surface. Its 1.1 s cold Load is worth paying only with an
on-disk compilation cache, and that cache holds native code, so it must be
per-user (`seamtest/strategy.go`) or another user could plant code in it.

Where the interpreter is weaker: re-decoding a whole log, such as reading
back a 332-line pass, takes seconds, not milliseconds. Revisit if a Connector
decodes at a much higher line rate, for example partial-message streaming, or
a whole-log path becomes interactive. The #6849 re-measure below puts numbers
on this: about 50 s a read. One path is already interactive: the console's
`RenderTranscript` read (`internal/console/transcript.go`) would take about
50 s on the largest Pass after a cut-over to the interpreter.

The benchmark (`connector_bench_test.go`) was deleted with the native Strategy
in #6799 and no longer exists in-tree; git history keeps it for a re-run.

### Re-measured on dogfood-sized Pass logs (issue #6849)

The 769-line corpus above averages 0.7 KB a line. Dogfood Pass logs average
about 5 KB a line, with tool results up to 850 KB. The new corpus,
`connectors/claude/testdata/dogfood/` (`NOTES.md`), is two
synthetic Passes: 636 lines, 2.96 MB; the largest (`large-pass`) is 511 lines,
2.57 MB. Medians of 3, same machine and toolchain, run inside a dogfood Box on
a shared host, so the old corpus re-measured at 19.0 ms/line on the
interpreter against 15.3 ms above. Compare ratios within one run, not across
runs. The benchmark is gone (see above); history keeps it.

| bench, per line | native | interpreter | compiler |
|---|---|---|---|
| Decode, dogfood corpus | 140 µs | 80.3 ms | 11.1 ms |
| Heartbeat (97-byte chunks), dogfood corpus | 258 µs | 87.5 ms | 13.4 ms |
| Decode, 769-line corpus (same run) | 29.1 µs | 19.0 ms | 2.59 ms |

The cost is per byte, not per call. `BenchmarkConnectorDecodeSize` decodes one
`tool_result` line per Call:

| line | native | interpreter | compiler |
|---|---|---|---|
| 245 B | 14.9 µs | 10.8 ms | 1.35 ms |
| 8,153 B | 390 µs | 189 ms | 28.9 ms |
| 261,040 B | 13.4 ms | 6.42 s | 930 ms |
| 866,965 B | 47.2 ms | 19.9 s | 2.50 s |

A linear fit over six sizes gives the interpreter about 4.9 ms per Call plus
23.3 µs per byte (every point within 5 percent), the compiler about 0.58 ms
plus 3.3 µs per byte, native about 2.4 µs plus 49 ns per byte. Above about 200
bytes a line, cost is per byte; the interpreter's is about 475x native's. The
fit is of `sizedLine`, which carries each result once; the corpus repeats it in
`content` and `tool_use_result`, so on the corpus itself the interpreter costs
about 17-18 µs per byte (80.3 ms a line at a 4.65 KB mean; `ResultText` 47 s
over 2.57 MB) and the fit over-predicts it by about 30 percent. On that
synthetic shape, #6849's two-point estimate from shadow summaries (19 ms fixed,
about 11 µs per byte) is off: the fixed part is about a quarter of that, the
per-byte part about twice. Size-free Calls cost: `newDecoder` 0.79 ms
interpreter, 0.23 ms compiler; on the interpreter `sessionFlags` 2.25 ms and
`resultEvent` 1.53 ms. Load is 205 ms interpreter, 1.58 s compiler.

After a Pass, core makes whole-log reads, each opening its own decoder and
decoding the log (`BenchmarkConnectorWholeLog`, on `large-pass`):

| read | native | interpreter | compiler |
|---|---|---|---|
| `ResultText` | 103 ms | 47.0 s | 6.94 s |
| `RenderTranscript` | 96.6 ms | 48.6 s | 6.60 s |
| `ExtractUsageAfter` | 323 ms | 184 s | 25.6 s |
| `ClassifyTransient` | 82.7 ms | 54.0 s | 7.03 s |
| `ReadPasses` | 87.7 ms | 49.1 s | 8.20 s |
| `SessionBaselinesAfter` | 104 ms | 55.2 s | 6.43 s |

`ResolveExit` makes no Connector call for claude. `ExtractUsageAfter` scans
four times, so it costs about 3.5x a single-scan read on every engine. The
first five rows sum to about 0.69 s native, 383 s (6.4 minutes) on the
interpreter, 54 s on the compiler, for one Pass, before
`SessionBaselinesAfter` on prior logs.

Shadow replay (`BenchmarkConnectorShadowReplay`, `shadow.Run` on `large-pass`,
interpreter) took 53.2 s with no divergences: 0.44 of the 2-minute
`shadowBudget`. It decodes the log once, at about 20.7 µs per byte, so a Pass
log above roughly 5 MB would exhaust the budget and record a summary error.

Do the #6798 conclusions still hold?

- **Heartbeat headroom: no, not as stated.** The interpreter sustains about
  11 lines/s through the heartbeat on the dogfood corpus (87.5 ms/line)
  against the densest real pass's 2.8 lines/s: about 4x headroom, not 20x, and
  about a quarter of one core at that rate. Worse, the cost is per byte, and
  the heartbeat writer decodes inside `Write`, so one 850 KB tool result takes
  about 20 s and stalls the stream behind it. The heartbeat keeps up on
  average, not per line.
- **Interpreter choice: holds for shadow mode, not for cut-over.** The
  largest Pass fits the shadow budget at 0.44 and the live heartbeat keeps up
  on average. For cut-over (#6799), each whole-log read becomes about 50 s and
  the after-Pass set about 6.4 minutes. The compiler alone does not fix that:
  about 7x faster is still about 54 s for the set, plus a 1.6 s Load and the
  surface rejected above. The engine stays the interpreter, and #6799 should
  not cut over until the whole-log path is resolved.

Open for #6799, not decided: decode a Pass log once and share its canonical
events across the readers (about nine full scans after a Pass today); cut the
Connector's per-byte cost (the bulk is large `tool_result` strings the readers
mostly do not need); or the compiler with a per-user cache.

### pi's stream filter on the live stdout path (issue #6875)

Unlike a decoder, which shadow mode replays after the Pass, pi's stream filter
sits on the live stdout path: `driver-exec` writes each read of the CLI's
stdout through it before the log tee. `BenchmarkConnectorStreamFilter`
(`cmd/launcher/internal/driver/pi/connector_bench_test.go`; medians of 5; Linux
amd64, Ryzen 9 5950X, go1.26.8, wazero v1.11.0; the 3.96 MB pi Connector,
stock Go `GOOS=wasip1`) feeds a fresh filter per stream, then flushes, over two
corpora: the 13 pass logs (318 lines, 177,765 bytes) and the 10 raw stdout
fixtures, which carry the deltas the filter drops (50 lines, 19,545 bytes).
The chunking is how `driver-exec` reads: `os/exec` copies the Driver's private
stdout pipe with `io.Copy`'s 32 KiB buffer, and a read returns what the pipe
holds, so a live pi, which flushes one event per write, hands the filter about
a line a read; a backed-up pipe hands it a full buffer. Both are run. A call is
one `Write` of one chunk; construction and `Flush` are in the time, not the
count. Each Connector row's output is asserted equal to native's before
timing. Run in a dogfood Box on a shared host: compare ratios, not absolutes.

| bench, per call | native | interpreter | compiler |
|---|---|---|---|
| pass logs, one line a read (318 calls) | 4.87 µs | 5.99 ms | 814 µs |
| pass logs, 32 KiB reads (14 calls) | 125 µs | 118 ms | 15.1 ms |
| raw stdout, one line a read (50 calls) | 5.53 µs | 5.78 ms | 592 µs |
| raw stdout, 32 KiB reads (10 calls) | 37.9 µs | 23.2 ms | 3.03 ms |

The interpreter costs about 600x to 1,200x native per call and the compiler
about 80x to 170x, so the compiler is about 7x to 10x faster, against about
7.6x for decode.
The cost is per byte again, about 11 µs a byte on the interpreter for the
559-byte pass-log line, so a full 32 KiB read of such lines would take about
a third of a second.

At one line a read the interpreter sustains about 165 calls/s (6 ms a call),
against about 2.8 lines/s for the densest real claude pass above: about 60x
headroom at claude's densest measured rate, under 2 percent of one core. That
is a claude-rate proxy, not a pi claim: no pi corpus case carries real
timestamps, so pi's own rate is unmeasured; a streaming pi emits a
`message_update` per delta, which the filter drops, and those lines are short
(183 bytes on average in the fixtures, so cheaper per call than the table's
line rows). Unlike the heartbeat's one slow line, a slow call here
backpressures the Driver's stdout pipe, so a large tool result is the case to
watch: pi events of a few hundred KB would stall the CLI for seconds.

Shadow mode does not put the Connector on that path (issue #6876). pi's filter
is shadowed after the Pass, from a raw stdout copy `driver-exec` keeps for the
Pass, so the live stream never waits on the Connector; the Reference's Driver
replay section has the check and its summary fields.

## Amendment (issue #6851): the post-Pass reads share one decode

`driverkit.Driver.Decode` decodes a Pass log once into a `PassLog`, and its
readers (`ResultText`, `ExtractUsageAfter`, `RenderTranscript`, `ReadPasses`,
`SessionBaselinesAfter`, `ClassifyTransient`) answer from that decode. The
orchestrator decodes each Pass log once and runs its post-Pass reads on it. The
path-based `Driver` methods are unchanged in signature, and each now decodes
once; `ExtractUsageAfter` used to scan four times. This is the "decode once and
share" option the #6849 paragraph left open.

`BenchmarkConnectorPostPass` measures it on `large-pass`: `Decode` alone, then
`DecodeAndReads`, one decode followed by every reader above. Before the clock
starts, each reader's output is checked against the native path-based reader's.
Single runs (`-benchtime=1x`) for the Connector, a 3 s run for native, whose
1x figure swung between 60 and 110 ms:

| | native | interpreter | compiler |
|---|---|---|---|
| `Decode` alone | 87.9 ms | 43.4 s | 6.39 s |
| `DecodeAndReads` | 79.5 ms | 43.7 s | 6.12 s |
| the same six reads, each decoding its own copy | 650 ms | 299 s | 42.9 s |

The readers add nothing measurable to the decode: they walk events already in
memory and make no Connector call. The last row sums the path-based rows of
`BenchmarkConnectorWholeLog` from this run, so it is the cost of the same set
before this change, about 7x the shared decode on both the interpreter and
the compiler. Those rows, with `ExtractUsageAfter` now one decode:

| read | native | interpreter | compiler |
|---|---|---|---|
| `ResultText` | 109 ms | 44.5 s | 6.21 s |
| `RenderTranscript` | 118 ms | 48.0 s | 7.46 s |
| `ExtractUsageAfter` | 102 ms | 52.5 s | 7.60 s |
| `ClassifyTransient` | 109 ms | 50.4 s | 7.44 s |
| `ReadPasses` | 112 ms | 46.1 s | 6.79 s |
| `SessionBaselinesAfter` | 102 ms | 57.1 s | 7.39 s |

`ExtractUsageAfter` fell from 184 s to 52.5 s on the interpreter and from
25.6 s to 7.60 s on the compiler, from about 3.5x a single-scan read to about
1.1x. Runs differ by a few seconds on the same engine (`ResultText` was 47.0 s
under #6849 and 44.5 s here), so read the rows as one-decode cost, not as a
ranking.

The post-Pass reads run in three processes, and each shares its decode:

- The in-Box orchestrator decodes each Pass log once for its verdict, outcome
  and usage reads. It writes the final Pass's result text to
  `<stream-log>.result` (a path convention, since the Box-to-orchestrator argv
  is pinned by the driver-invocation goldens), so the Box reads that instead
  of decoding the log again. The file is removed before each Pass truncates
  the log, and after a delta-review BLOCK appends to it, so a Box that finds
  no file decodes the log itself.
- The host Dispatch memoizes its decode of each attempt log, so classify and
  every later usage read over the attempt logs share it. The memo keys on file
  identity rather than path, because a retry rotates log X to X.1 and writes a
  new X.
- driver-exec's `ResolveExit` makes no Connector call for claude.

The host's attempt log and the Box's stream log are different files on
different machines, so each is decoded once. The post-Pass cost through the
interpreter is therefore about 44 s per log on the largest Pass, not 44 s per
reader. One whole-log read stays outside this: `dispatchrecord.ParseLog`
decodes the primary log when a fix or conflict-resolve Dispatch starts, to
continue its Record ID. The per-byte cost of a decode is unchanged, so #6799
still has the other two options above open: cut that per-byte cost, or the
compiler with a per-user cache.

## Amendment (issue #6850): Pass-log lines decode in batches

The Driver gains `driver.decodeBatch`, taking `{decoder, lines}` and returning
one event array per line, decoded in order on one stateful decoder. It is
additive within 0.3 and gated by a capability of the same name: a Connector
without it is decoded one line per call, as before, and `driverkit`'s
`Strategy.BatchDecoder()` hides the difference. A `spindrift_op` line in a batch
decodes as core's host op, as in a single call. A request packs lines under the
`maxRequest` cap; a request that fails, or whose answer is not one element per
line, makes each of its lines one `unparsed` event, as a failed per-line call
does, and a rejected element makes only its own line one. The request limits
(time, memory, output) scale with request bytes, so a batch gets one fixed base
rather than one per line, and never more than its bytes allow any request.
Batch and per-line decoding agree for a well-behaved guest: a guest JSON-RPC
error fails only that line on `driver.decode` but every line of the request on
`driver.decodeBatch`. SDK guests error only on an unknown handle, which fails
every line in both modes.

The shadow replay decodes its Connector side in batches of about 1 MiB of
lines and still compares line by line, so a divergence reports the same line
number. The conformance kit checks that a Connector's batch answers equal its
per-line answers.

`BenchmarkConnectorDecodeBatch` runs the corpora of `BenchmarkConnectorDecode`
through a batch decoder in 1 MiB batches, the shadow's bound. Medians of 3,
`-benchtime=1x`, one run on a shared host that was slower than #6849's (the
per-call dogfood interpreter row is 104 ms there against 80.3 ms above), so
compare the rows within this table, not with the ones above. Native has no
batch decoder, so its batched row is the per-line fallback and shows run noise:

| per line | native | interpreter | compiler |
|---|---|---|---|
| Decode, dogfood corpus, per call | 170 µs | 104 ms | 14.5 ms |
| Decode, dogfood corpus, batched | 183 µs | 96.6 ms | 13.7 ms |
| Decode, 769-line corpus, per call | 32.5 µs | 19.4 ms | 2.65 ms |
| Decode, 769-line corpus, batched | 41.2 µs | 20.9 ms | 2.62 ms |

On the dogfood corpus batching saves about 7 percent on the interpreter and 5
percent on the compiler, which is the per-Call base the #6849 fit puts at about
5 ms of 80. The cost is per byte, and batching leaves the bytes alone. On the
small-line corpus there is no measurable saving. Batching therefore removes the
per-line base but does not change the whole-log picture above.

`BenchmarkConnectorShadowReplay` now batches through `shadow.Run`. Three runs
on `large-pass` took 55.4 s, 49.2 s and 43.6 s, with no divergences: median
0.41 of the 2-minute `shadowBudget`, against 53.2 s and 0.44 under #6849. The
spread is wider than the difference, so the headroom for the largest Pass is
unchanged in practice, and a log above roughly 5 MB still exhausts the budget.

## Amendment (issue #6796): a Connector's Driver row reaches the binaries

`spindrift.connectors.<name>.driver` carries a Driver row, and the flake module
passes it to `mkHarness` as `driverRows`. A row outside the core registry also
carries the Driver Connector's wasm `module`; its Descriptor facts and module
path travel in the launcher input document's `drivers` section and in a rows
file the Box hands to the orchestrator and driver-exec. A native Strategy
still wins over a row of the same name, and with no outside rows the binaries
use the generated Driver Descriptor. `mkHarness` refuses a row without a
module, a core-named row whose facts differ from core's, and a credential env
outside the set generated from the core rows. The hooks column stays core-only,
so an outside Driver has no per-Driver guard hook rows yet.

## Amendment (issue #6797): shadow mode for the claude Connector

The shadow switch is the row option `spindrift.connectors.<name>.shadow`, not an
env knob, since a Connector row's knobs reach no flake option or Box env yet.
The comparator runs after each Pass in `driver-exec`, against the native
Strategy that stays authoritative, and its records are `shadow_divergence` and
`shadow_summary` host ops in the Pass log, which CI already uploads. The
cut-over count and its recipe are in the reference's Shadow mode section.
(Amended by issue #6879: the shadow comparator, its records and the Shadow mode
section are removed.)

## Amendment (issue #6805): a Connector's backend row reaches the launcher

`spindrift.connectors.<name>.backend` carries `{ module; routes; credential; }`,
and the flake module passes the rows to `mkHarness` as `backendRows`, with
`credential` resolved to its env var; it must name a secret, host-only
(`boxEnv = false`) knob the Connector itself owns, so a Connector never gets a
core credential such as the forge token. Evaluation checks the Route table with
the registry-route rules the Connector host applies at load, naming the
Connector and the route, and refuses a row that would replace the built-in `git`
or `local` backend. The rows travel in the launcher input
document's `backends` section; the launcher and daemon validate and store the
rows. Binding a module to its Route table and attaching the credential
host-side happen once a Connector backend is selected as the tracker or forge,
which is later work (issues #6807 and #6810). A backend without a row is still
built from the generated registry.

## Amendment (issue #6857): a Connector's fragment folder reaches the Box

`spindrift.connectors.<name>.fragments` carries `{ name; dir; shipped; }`: a
prompt-fragment folder the Connector contributes, with `shipped` listing its
files. Evaluation validates the declaration against the fragment registry,
naming the Connector and path on a file for a folder not of its row's axis or
on a missing, stray or duplicate file, and `mkHarness` overlays `dir` onto the
Box's `prompts/fragments`. The jira Connector ships jira's tracker-axis folder
this way, now that jira has its own tracker read signal instead of riding
github's.

## Amendment (issue #6806): the diff is against a baseline in the Consumer flake

Decision 3's diff is taken against `spindrift-connector-routes.json` at the
Consumer flake's root, a Connector-name-keyed list of accepted routes. The file
is read from the flake's own source, not an option, so a Connector's module
cannot accept its own routes. A missing file or key accepts nothing, so a
Connector arriving through a flake-lock bump shows every route as added. A live
route is covered when an accepted route has the same method and host and its
path equals the accepted path or lies beneath it; a narrowing is not flagged.
`spindrift doctor` prints the table and the added routes as Advisory rows, a
report that never fails configuration validation; accepting a widening is a
reviewed commit to the file. The reference's Reviewing a widened Route table
has the procedure.

## Amendment (issue #6810): github reads in sampled shadow mode

Proof-order step 2 is in place on dogfood: the launcher wraps the native github
tracker and forge, and the Connector answers a sample of the same reads beside
them. Native stays authoritative (amended by issue #6811: not on github, whose
native reads are gone; a github shadow row fails every read, and shadow serves
forgejo only) and every write stays native. Sampling is per
operation at a row-owned rate (`spindrift.connectors.<name>.shadowEvery`,
default 10, first call always sampled), so a rare read such as `FailureDetail`
is still compared. A rate limit is classified host-side, in the Connector
host's audit entry, because the guest sees only status and body; the shadow
then suspends itself for the rest of the run so it adds no load once GitHub
pushes back, and the summary says so, which makes the run not clean. The
credential is a static token, `SPINDRIFT_GITHUB_CONNECTOR_TOKEN`, for now: the
backend row's `Authorize` reads the environment at each request, and nothing
yet wires a `GH_TOKEN_REFRESH_FILE` follower into `backendrows.Load` (the
network host can follow one, and `network_rotate_test.go` covers it).
(Amended by issue #7499, see the amendment below: github reads `GH_TOKEN`,
which the refresh file reaches.) The cut-over bar is the same 20 consecutive
clean runs, counted over the `shadow-github-*.log` records; the reference's
Shadow mode section has the recipe and what counts as clean. (Amended by issue
#6879: the shadow comparator, its records and the Shadow mode section are
removed.)

## Amendment (issue #6893): a Route may follow one redirect

The host never follows a redirect, and the guest's Response carries only a
status and a body, so a Connector cannot read an answer that lives behind a 302.
GitHub answers a job-log read with a 302 to a pre-signed blob URL on a host that
varies. A Route may therefore set `followRedirect`: on a GET route only, the
host follows exactly one hop, to an `https` URL without userinfo, sending it
afresh with neither the credential nor the guest's headers (the pre-signed URL
is its own authority), under the same body cap, except that a body over the cap
keeps its tail rather than failing the call (an oversized body is fatal to the
Connector, and the tail of a log is the useful part). The audit line records the
target as `redirect_host`. The hop asks for the tail with a `Range` suffix and is
bounded to half of what remains of the request's network timeout, failing
non-fatally (not killing the Connector) past it. `Route.String` shows the
opt-in, so the Route-table diff `spindrift doctor` prints, and a baseline that
lacks it, count it as a widening. (Amended by issue #7567: the hop's target must resolve
to a public address, so a signed URL cannot aim the host at loopback, a private
network or the metadata endpoint; see the finished Host call policy below.)

## Amendment (issue #6863): a composed PR forge lets the Connector write PRs

`connectorforge.New`'s read-only wrap still keeps every write native. A
composed PR forge (`connectorforge.Compose` over a Connector declaring
`forge.prs`) instead has the Connector perform the PR writes: open, merge, draft
flips, comments and auto-merge. Git push and rebase stay in core with core's
credential, and every landing and merge-gate decision stays in core too: merge
failure classification, PR URL pinning and the cap on failure detail.

## Amendment (issue #6864): the forge axis is final; draft PRs are optional

The #6863 amendment put PR open in the always-on PR surface. It is instead the
optional `forge.draftPRs` capability (`forge.openPR`): core opens a PR only to
host-mediate, and a forge without it still lands and merges a PR the Box opened
itself. Without it the forge lacks draft creation exactly as a native forge
without the API does.

The protocol stays 0.3.0, with no bump. Moving `forge.openPR` behind
`forge.draftPRs` breaks a Connector that relied on the #6863 surface, but
protocol 0.3 (commit 28493d2ed) has not shipped in any spindrift release, so no
released Connector declares the old shape.

The forge axis is now final: `forge` (reads), `forge.branches` (`remote`,
`branchExists`, `deleteBranch`), `forge.pushOnly` or `forge.prs` (`behind`,
`prFiles`, `setDraft`, `comment`, `merge`), and the optional `forge.autoMerge`,
`forge.ciRun`, `forge.branchProtection`, `forge.probe` and `forge.draftPRs`. A
later forge surface is a new optional capability, an additive protocol bump,
not a change to these. (Amended by issue #6730: an additive optional capability
takes no version bump; `forge.ciRerun` joined within 0.4.0.)

A read-only Box is host-mediated on a Connector forge declaring
`forge.draftPRs`, and only there. Core's git pushes a branch it built,
relays the Box's bundle and reads its commit subjects, in its own clone of the
validated `forge.remote` URL with its own credential, so the Connector never
sees the bundle, git or the credential (decision 6 holds). Only the draft-PR
create crosses the Connector. The Connector has no duplicate class, so a failed
create adopts the branch's open PR as not created, which is what a retried
hand-off needs. Without the capability, Settle blocks a read-only hand-off as it
does for a native PR forge without bundle relay.

Error classes stay those of the Connector protocol (the five here; Amended by
issue #6960: six, adding `not-mergeable`) and core decides on each:
`transient` retries, except for the non-idempotent `forge.merge`, `forge.openPR`
and `forge.comment`, which run once (a merge's `transient` becomes
`ErrMergeTransient`), `rate-limited` feeds core's rate-limit hold, `auth` is an auth failure,
`not-found` on a retried delete is success, `not-mergeable` on `forge.merge`
re-reads the PR to tell a conflict from a check block, and `permanent` returns
as it came.

Interfaces that exist only for the local forge, the integration tip
(`LandingRef`), landing containment (`LandingContainmentQuery`), `LandingRepair`
and branch protection on the Accumulation repo, never enter the protocol: they
need the Accumulation repo, which only a Built-in backend owns, so the `local`
forge stays native (decisions 5 and 7).

## Amendment (issue #6897): the read-only mirror is on github and forgejo

The consequence that the Box's mounts gain a read-only mirror on every forge
has happened for `github` and `forgejo` under
`BOX_FORGE_AND_ISSUE_ACCESS=read-only`. The Launcher fetches the Target repo
host-side before each Pass, mounts it at `/repo`, and forwards
`BOX_HOST_SEEDED_MIRROR=1`; the Box clones it without a forge credential,
keeping a credential-free `forge` remote; it is also the push default. ADR
0033's amendment for this issue records the widened exception. Two parts of
the code plane are still to come: `read-write` keeps its direct in-box clone until
it is removed, and the read-only Box still holds `GH_TOKEN` for its in-box
reads, so removing the Box token is separate work (spec #6757). (Amended by
issue #6901: `read-write` and its direct clone are gone, so the mirror is the
only clone path and the Launcher no longer forwards `BOX_HOST_SEEDED_MIRROR`;
issue #6900 removed the Box token. Amended by issue #6902: the Box has no
`gh` or `fj`, so the `forge` remote serves no CLI. It stays as the push
default, the read-only guard points its pushurl at the decoy, and the forge's
web URL rides on it.)

## Amendment (issue #6854): the tracker Connector performs lifecycle writes

A Connector declaring the tracker write primitives (`tracker.transition`,
`tracker.editLabels`, and `tracker.labels` for the label list and create)
performs claims, transitions and verdict label edits through `http_request`.
Jira's Route table widens by PUT and POST `/rest/api/2/issue` and GET
`/rest/api/2/label` (`connectors/jira/routes.nix`). Every lifecycle decision
stays in core, in `connectortracker`'s transition layer: the hybrid fallback to
a label swap, the status-only refusal, the settled-label strip before a native
claim, the already-claimed check, verdict completion, and research staying
label-only. The Connector answers only whether a move happened, was unavailable
or was unmapped. The production wiring waits for the #6753 cut-over: the native
adapter stays authoritative until then (amended by issue #7127: a jira row with
`primary` builds its tracker from the Connector, status lifecycle included),
and `readshadow.go` still builds the
Connector tracker with dispatch labels alone, no status lifecycle.

## Amendment (issue #6855): host-posted comments and findings go through the Connector

A tracker Connector may also declare `tracker.comment` and `tracker.fileIssue`,
and core then resolves its host-posted commenter and issue filer from the
handshake, so host mediation (ADR 0072) keeps its shape. Core sends each in
canonical form: the first research marker line in a comment's body becomes a
`research` flag, and a finding's dedup marker is split off the body and sent
beside it, with the issue type core files as. The jira Connector converts the
Markdown to wiki markup with a copy of the native converter, stores the
research flag as the `spindrift-research` comment property and the dedup
marker as the `spindrift.dedup` issue property, and returns the filed issue's
browse URL. Both writes go through POST `/rest/api/2/issue`, already in its
Route table.

*Amended by issue #8001:* the two stay optional in the Connector protocol, but
a third-party tracker row's tracker axis requires them beside
`tracker.transition` and `tracker.editLabels`, so a Connector missing any is
refused at load.

## Amendment (issue #6884): a response-header read beside `http_request`

A network Connector may also import `spindrift.http_response_header`, which
returns one named header of the last `http_request`'s response. A guest sees
only status and body otherwise, so it cannot read a header such as
`X-OAuth-Scopes`. The call is additive: a Connector that never imports it, and
protocol 0.3, are unchanged. It exposes only response headers (`Set-Cookie`
excluded), nothing of the request or the credential. (Amended by issue #7565:
a guest reads only a fixed set of response headers plus those the matched Route
declares in `responseHeaders`; any other name reads as absent.) The reference's
Network Connectors entry has the ABI.

## Amendment (issue #7019): first-party marks gate only the Box

A Driver Connector the batteries flake builds carries a first-party mark on its
wire row. `mkHarness` derives the mark and no row can set it: it renders the
mark only when the row's `module` evaluates to the same wasm store path the
batteries flake itself builds for a Connector of that name, and a row that sets
`firstParty` at all fails evaluation. Overriding `module` on the public `claude`
row, or renaming it, therefore yields no mark. The residual is that trust rests
on the store path, so on the Nix store and its substituters.

The mark has a single purpose, the Box-side gate. A Driver Connector decodes
in-process inside the Box, and the Box is not an empty room: it holds the
agent's model credential and the repo, plus a forge token until #6757. The gate
sits in `driverrows.UseFile`, the entry driver-exec, the orchestrator and the
box share. An unmarked module row still registers; loading that Driver fails
with a named error (`driverrows.ErrNotFirstParty`) and no in-process fallback,
while the Box's other Drivers run, and an unmarked shadow row is skipped with
that reason. Third-party Driver Connectors wait for a later design that decodes
somewhere empty.

On the Launcher there is no first-party exception, and host-side `Use` is
ungated. The mandatory Connector sandbox (decision 14, spec #6763) has not
landed; once it does, every Launcher-hosted Connector moves into it. Only
Driver Connectors carry the mark: Backend Connectors such as `github` and
`jira` load in the Launcher and need none. This is the most-secure reading of
#6763's "in-process only for first-party" (decided 2026-11-13).

Decision 1 stands: trust no one, first-party included. The mark is a placement
rule, not trust.

## Amendment (issue #7013): the sandbox transport is stdio, and modules arrive over the pipe

Decision 14 named the Launcher socket (ADR 0052) as the way `http_request`
crosses back out of the Connector sandbox. That is replaced by the sandbox's
attached stdio. A socket needs a bind mount, and its TCP fallback (macOS
Docker) needs a container network, so either would break the sandbox's "no
mounts, no network" promise. Stdio rides the container runtime's own client
connection, so it works unchanged on podman, docker, nerdctl, bwrap and inside
a macOS runner VM. Checked on podman and bwrap: 5 MB round-tripped
byte-identical with `--network=none` and `--unshare-all`.

The host is the `connector-host` binary, a static cgo-off build. The Launcher
starts it and speaks length-prefixed frames on its stdin and stdout; stderr
carries logs only. The Launcher sends the module bytes over that pipe, and the
host never reads a module path, so the sandbox holds only the read-only host
binary and needs no module mounts. Every `http_request` goes back over the same
pipe to the Launcher's Host-call handler, so Routes, credentials, audit and
output validation stay in the Launcher and the host never sees a credential.
Named errors survive the wire. The host exits on stdin EOF. The container
itself comes in a later ticket of spec #6763; until then the host runs as a
plain child process of the Launcher.

## Amendment (issue #7018): what the Connector sandbox costs

Measured with `BenchmarkConnectorSandboxDecode`, `BenchmarkConnectorSandboxLoad`,
`BenchmarkConnectorSandboxStart` and `BenchmarkConnectorSandboxHostCall` in
`cmd/launcher/internal/seamtest` (build tag `integration`; medians of 5; Linux
6.18 amd64, Ryzen 9 5950X, 32 threads, go1.26.8, wazero v1.11.0; rootless
podman 5.8.9 on crun and cgroup v2; bubblewrap 0.12.0 with the
`lib/seccomp.nix` filter; the claude Connector over the 769-line corpus; for
the Host call, the `network.wasm` fixture against a local TLS backend, because
the claude Connector makes no `http_request` Host call and that row needs a
Connector that does). They sit with the seam tests rather than beside
`BenchmarkConnectorDecode` because only the runner families and seam tests may
import a family (ADR 0069). All four columns come from one run on a
workstation, not a Box, so compare ratios within this table, not across runs.
The connector host runs its guests on wazero's interpreter, so the in-process
column is the interpreter and the columns compare like with like.

| bench | in-process (interpreter) | process sandbox | podman | bwrap |
|---|---|---|---|---|
| Decode, per line | 16.62 ms | 16.03 ms | 20.39 ms | 19.67 ms |
| Load (wasm bytes to ready Strategy) | 187.6 ms | 192.7 ms | 190.6 ms | 181.5 ms |
| Sandbox start (runner start to the host's hello) | n/a | 2.37 ms | 206.4 ms | 20.73 ms |
| One call making one `http_request` | 1.82 ms | 1.96 ms | 2.34 ms | 2.22 ms |

The process row is the pipe hop with no isolation, and it sits within noise of
in-process: its Decode line is faster than in-process, inside the in-process
row's own spread (15.2 to 17.9 ms across the five runs), and it adds 0.15 ms
(8%) to the call that makes one Host call. Load does not differ across the
columns beyond its run-to-run spread (151 to 204 ms).

The isolating runtimes cost more than the pipe. Against the process row, podman
adds 4.35 ms (27%) to a Decode line and 0.38 ms (19%) to the Host-call call;
bwrap adds 3.64 ms (23%) and 0.26 ms (13%). The Host-call call makes two round
trips over the same stdio yet gains well under half a millisecond, so most of a
Decode line's added time is the guest running slower inside the sandbox, not
the transport. That holds for bwrap too, whose stdio passes straight through
like the process row's. The cause is not established here; the host's
speculative-store-bypass mitigation is prctl-only, so seccomp does not switch
it on. The sandbox's own clock around each exchange (`hop-ns/call`: 15.95,
20.26 and 19.56 ms for a Decode line in the process, podman and bwrap rows;
1.83, 2.18 and 2.07 ms for the Host-call call) includes the guest's run, so it
is not the pipe's cost alone; the difference between the columns is.

Start is paid once per run. The process host says hello in 2.37 ms, bwrap
(namespaces and the seccomp filter) in 20.73 ms, and podman in 206.4 ms; a full
podman start-and-stop cycle, the benchmark's ns/op, takes 584 ms. bwrap could
not write its cgroup `pids.max` and `memory.max` on this host (the user's
systemd scope does not delegate them), so its row ran with cgroup tracking but
without those two limits.

The macOS remote-attach hop (podman machine or Docker Desktop, where stdio
crosses into the runner VM) comes from the human macOS check (#7021): one
research run each on an Apple-silicon host (16 GiB), github primary, images
already loaded, read from the run's totals line. These are run totals, not
the bench above: an exchange there mixes the Driver's Decode lines with
`http_request` calls, so compare the two runtimes, not a column of the table.

| runtime | start | exchanges (Host calls) | hop per exchange |
|---|---|---|---|
| podman machine 5.8.9 (applehv) | 171.4 ms | 233 (15) | 8.85 ms |
| Docker Desktop 29.9.3 | 143.5 ms | 204 (15) | 9.81 ms |

Start is in the range of the Linux bench's podman row (206.4 ms, on another
host), so the VM crossing adds no start cost a run notices. Per exchange the two runtimes sit within about a
millisecond of each other. A cold start, where the run first builds and loads
the sandbox image, is far longer (22.8 s on podman machine) and is a
first-run cost, not a hop cost.

A real dogfood run reports the same costs (`sandbox_start_ns`,
`sandbox_calls`, `sandbox_host_calls`, `sandbox_hop_ns`, and
`in_process_loads`) in the totals line that ends its primary record's audit
file (#7116). (Superseded by the issue #7022 amendment below: `in_process_loads`
is removed.) Since #6998 made github primary, dogfood writes no read shadow
`shadow_summary`, which carries the same keys for a shadow row. See [the
reference](../reference.md#backend-connectors).

## Amendment (issue #7074): the sandboxes do not slow Decode

The #7018 amendment's Decode gap (podman +27%, bwrap +23% over the process
row) does not reproduce. It came from the run, not the sandbox. `go test
-count=5` times each row as one block, in the fixed order in-process, process,
podman, bwrap, so a load change on the shared workstation lands on the later
rows. Re-measured on the same host with one row per `go test` invocation,
rows shuffled within each round, every row moves with the round: in one
pinned run (`taskset -c 10-13`), rounds 1–3 read 15.9 to 18.4 ms per line and
rounds 4–5 read 19.0 to 20.9 ms per line on every row, the process row
included. That 20% swing is the size of the gap #7018 reported.

Read against the process row from the same round, nothing in the sandbox
costs Decode anything outside that noise:

| row (pinned, 6 rounds) | Decode, median per line | vs process, median of per-round ratios |
|---|---|---|
| process sandbox | 17.58 ms | — |
| bwrap | 17.86 ms | −0.7% |
| bwrap without the seccomp filter | 16.23 ms | −1.3% |
| bwrap without namespaces (no `--unshare-*`) | 17.20 ms | +1.2% |
| podman | 17.33 ms | +5.5% |

The per-round ratios spread about ±10%. Podman's one positive median came from
a run pinned with `taskset`, which crun may not carry into the container, so
podman was re-run unpinned against the process row alone over 8 rounds:
16.66 ms against 16.39 ms per line (process spread 16.15 to 17.61 ms), a
per-round median of +1.3% (−4.6% to +7.2%). Both medians sit inside the process
row's spread, so neither the seccomp filter, the namespaces, the mount and
`/proc` view, nor the bwrap row's own cgroup costs Decode anything measurable.
Nothing is removed and nothing is kept for a cost. This supersedes the #7018
amendment's Decode row and its claim that the guest runs slower inside the
sandbox. Its Load, Start and Host-call rows were timed in the same blocks and
are not re-checked here. The benchmark header now gives the interleaved
recipe.

## Amendment (issue #6998): primary mode sits between shadow and cut-over

Decision 13's "each shadow cuts over after 20 consecutive clean dogfood runs"
becomes shadow, then primary, then cut-over. A shadow compares a sample and
leaves the native result authoritative, so it never shows what the Connector
does once the host depends on it: the reads a shadow skipped, the call volume of
a daemon that relies on the answers, a load failure that the native path
absorbs. Deleting the native path on shadow evidence alone would be the first
time anything depended on the Connector.

Primary mode is the row option `spindrift.connectors.<name>.primary`, off by
default and exclusive with `shadow`. The Connector answers every read the
native backend would, so cut-over (#6811) can delete the native read path;
writes stay native (amended by issue #7127: only on github, see the amendment
below). There is no fallback to the native read. A failure that fell back
would be invisible, so a Connector that fails to load, or a request its
Route table refuses, fails the read with its own error and is recorded:
a per-process `primary-<backend>-<stamp>-<pid>.audit.jsonl` of Connector
audit lines (plus a sandbox totals line with no decision, #7116) and a `.log`
of failed reads (amended by issue #7127: jira's `.log` records every failed
operation; amended by issue #7128: a primary forgejo row builds its whole
Code Forge, writes included, from the Connector and appends refusals to one
`connector-forgejo.audit.jsonl`, with no failed-call log; its tracker stays
native; amended by issue #7461: forgejo writes the shared per-process pair,
failed calls included, see the amendment below). The stage is reversible by
dropping `primary` from the row, with no code revert (amended by issue #7139:
not on github, whose row routes through the Connector with or without `primary`,
see the amendment below), and dogfood runs github there first.

The bars become: a shadow moves to primary after 20 consecutive clean shadow
runs, and primary cuts over (#6811, which deletes the native github read path)
after 20 consecutive dogfood runs with zero Connector read errors and zero audit
refusals. The reference's Backend primary mode section has the recipe. A `driver`
row gets the same stage with #6999; until then eval refuses `primary` on one
(amended by issue #6999: it is accepted, see the amendment below).

## Amendment (issue #7097): a backend call's budget covers its own work, not GitHub's latency

The #7091 Filer dedup scan reads 500 closed issues with their bodies, about
3 MB over 5 pages. Decoding that alone needs more than the 5 s call budget
under the interpreter (4 to 11 s per MiB), so a correct Connector failed
closed on a correctly answered read. The budget had been charging the guest
for time it spent waiting on GitHub and had no allowance for the bytes the
host handed back.

The bases are unchanged (30 s `_initialize`, 5 s handshake, 5 s plus 60 s per
MiB of request for a method call), but the clock now measures guest work:

- It stops while the guest is blocked in a host `http_request`, in-process and
  under the Connector sandbox alike (the Launcher and the sandbox's own engine
  each pause their budget, so the two paths agree).
- Each `http_request`'s response bytes credit the budget at the same 60 s per
  MiB, up to 32 MiB of responses per call (`maxResponseCredit`, at most 32
  minutes).
- Each `http_request` has a 60 s network timeout (`httpRequestTimeout`)
  covering the send, a followed redirect hop and the body read. A timeout is a
  plain send failure: the guest gets the status-0 send-failure reply, the
  Connector stays usable, and the audit entry's reason names the timeout. A
  redirect hop gets half of what remains of that timeout, or of the caller's
  deadline if sooner.
- One call may make at most 128 `http_request`s (`maxHTTPRequests`); the 129th
  is refused and fails the call closed with `ErrHTTPRequestLimit`.

Each bound exists because of another. wazero has no instruction budget, so
wall-clock on guest time stays the only CPU bound, which is why the clock is
paused for the wait rather than the budget being raised. A paused clock alone
would let a guest buy unbounded wall-clock by issuing requests, hence the
request cap; the credit cap keeps the guest-time bound finite however much the
host delivers. A looping guest is still bounded: CPU time by the base, the
request allowance and at most 32 minutes of response credit, network wait by
128 times 60 s. The worst-case wall clock of one call is therefore 5 s plus 32
minutes of credit plus 128 minutes of network wait, about 2 h 40 min (8 minutes
more for a request at the 8 MiB cap). With this, the dedup scan completes in
about 7 s under the interpreter
(`TestConnector_DedupScanOf500IssuesFitsUnderTheInterpreter`).

## Amendment (issue #7108): Pass-log lines reach a Driver Connector as raw bytes

A native profile of the claude Connector (1 MB of real lines from issue-6998's
Pass log) put about 30% of Decode in the JSON envelope: `driver.decodeBatch`
carried each line as a JSON-escaped string, so the host escaped and the guest
unescaped every byte of the log before the decoder saw it. The decoder itself
is the other ~65%.

A Driver gains the optional capability `driver.decodeRaw`. Its request is not
JSON but the bytes `"driver.decodeRaw\n<decoder>\n"` followed by each line and
a terminating `\n`; the lines are never escaped. The answer is
`driver.decodeBatch`'s, one event list per line. The host prefers it for both
batch and per-line decoding when the Connector advertises it and falls back to
`driver.decodeBatch` / `driver.decode` otherwise, so an older Connector still
loads. A line that itself contains a newline is refused, since the framing could
not carry it. Every SDK Driver advertises it, and the conformance suite checks
each raw answer against the JSON fallback's.

Measured under the interpreter, one session on one host (AMD Ryzen 9 5950X, 32
threads, Go 1.26.8, linux/amd64), base f21d42bcb against this change, claude
wasm built from each tree. The two sides ran alternately, four rounds each, one
iteration per round (an interpreter iteration is 9 to 50 s); medians:

```sh
SPINDRIFT_DRIVER_CONNECTOR_WASM=/tmp/claude-<before|after>.wasm \
  go test -run '^$' -bench 'Connector(DecodeBatch|PostPass)/.*/interpreter' \
  -benchmem -benchtime 1x ./internal/driver/claude/  # deleted in #6799; recover from git history
```

| benchmark | time before | time after | B/op before → after | allocs/op before → after |
|---|---|---|---|---|
| DecodeBatch, corpus 6798 | 12.01 s (15.6 ms/line) | 9.26 s (12.0 ms/line), −22.9% | 281 MB → 225 MB, −19.9% | 9.60 M → 7.25 M, −24.5% |
| DecodeBatch, corpus dogfood | 48.7 s (76.5 ms/line) | 39.2 s (61.6 ms/line), −19.5% | 1045 MB → 830 MB, −20.5% | 39.9 M → 31.4 M, −21.2% |
| PostPass, Decode | 46.3 s | 32.7 s, −29.4% | 960 MB → 695 MB, −27.6% | 36.6 M → 25.8 M, −29.4% |
| PostPass, DecodeAndReads | 43.6 s | 33.0 s, −24.4% | 934 MB → 681 MB, −27.1% | 36.7 M → 26.5 M, −27.9% |

The PostPass rows measure one raw request per line, not batches:
`driverkit.DecodeLog`, which the post-Pass readers use, decodes through the
Strategy's per-line decoder, so each line is its own `driver.decodeRaw` call.
They still gain what the DecodeBatch rows do, because the saving is the
escaping, not the batching.

The envelope's share is gone from the allocations (−21% to −29%, stable to
under 0.01% across rounds) and from the wall clock (−20% to −29%), close to the
~30% the profile attributed to it. The wall clock is noisy on this
host (rounds spread about ±10%, and the 6798 corpus's before and after
ranges touch: 11.3 to 12.4 s against 9.1 to 11.6 s), so the allocation counts
carry the claim and the timing agrees with them. What remains is the decoder,
which the single-pass scanner work targets. MB/s is not tabulated: the
benchmark prints it to two places, which reads 0.05 to 0.08 on every row.

## Amendment (issue #7107): Driver Connectors decode each line in one pass

The claude Connector's decoder ran `encoding/json` over each line about eight
to ten times (the top-level probe, the host-line check, turn classification,
the result totals, the content envelope and array, each block), and every
`Unmarshal` ran its own validation scan first. `sdk/driver`'s `Scan` now walks
a line once, validating as it goes, into a flat tape of values. It unescapes
only the strings a caller reads, and its `Decode*` helpers and `KeyMatches`
keep `encoding/json`'s store and field-matching rules, so every probe still
fails or succeeds exactly as its own `Unmarshal` did. Fuzz tests pin the
scanner against `encoding/json` and the Connector against the native Strategy
(`FuzzConnectorDecodeMatchesNative`). The interpreter stays (decision 14): this
cuts the work, not the engine's safety.

Before and after, both on one host in one session, one `go test -bench
'ConnectorDecodeSize|ConnectorPostPass'` run each against a Connector built
from `main` and from this change:

| line | interpreter before | interpreter after | compiler before | compiler after |
|---|---|---|---|---|
| 245 B | 7.94 ms | 4.29 ms | 1.15 ms | 0.59 ms |
| 1,005 B | 27.0 ms | 8.22 ms | 3.78 ms | 1.50 ms |
| 8,153 B | 146 ms | 67.1 ms | 22.4 ms | 9.50 ms |
| 65,297 B | 1.05 s | 475 ms | 179 ms | 79.6 ms |
| 261,040 B | 5.34 s | 1.83 s | 791 ms | 283 ms |
| 866,965 B | 16.8 s | 6.85 s | 2.51 s | 908 ms |

A linear fit over the six sizes puts the interpreter at 19.4 µs per byte
before and 7.9 µs after, and the compiler at 2.9 µs before and 1.0 µs after.
The baseline reads below the #6849 fit's 23.3 µs because the host differs; the
ratio within this run is what counts. `BenchmarkConnectorPostPass`'s `Decode`
row, the whole dogfood corpus through one decoder, goes from 43.2 s to 19.4 s
on the interpreter and from 5.85 s to 2.79 s on the compiler (native 81.5 ms
and 67.0 ms, unchanged code, so that spread is the run's noise).

The remaining per-byte cost in these runs was mostly outside the decoder: the
guest still decoded `driver.decode`'s params, the line as one JSON string, with
`encoding/json`, and encoded the events back. `driver.decodeRaw` (issue #7108,
above) has since removed the line's escaping; the events are still encoded.

A decoder panic no longer traps the guest. The SDK recovers it into a rejected
`driver.decode`, which the host already turns into the line's one unparsed
event; in `driver.decodeBatch` and `driver.decodeRaw` only that line's element
is rejected.

A line the scanner rejects is not a panic: it becomes a `KindError` event, as
the native Strategy and the goldens require. Only a decoder panic becomes the
line's one unparsed event (a rejected element in the batch answer).

## Amendment (issue #6999): the claude Driver Connector is primary on dogfood

A `driver` row with `primary` registers its Connector as the Driver ahead of
the native Strategy of the same name. The row reaches both sides: the launcher
input document's `drivers` (`driverrows.Use`) and the Box's rows file
(`driverrows.UseFile`), whichever Driver the Harness selects. It needs a
`module` and a core Driver of its name, and excludes `shadow`. The native
Strategy stays linked in and is still the default for every Consumer that sets
no `primary`. The Box still refuses a Connector that is not first-party.

As for backends, there is no fallback: a Connector that fails to load fails the
run with an error naming the Driver (`DRIVER "claude": ...`). The stage is
reversible by dropping `claude` from `nix/dogfood-primary.nix`, with no code
revert. A primary Driver emits no `shadow_summary`, so the shadow streak recipe
applies only while a Driver is shadowed.

Evidence for the cut-over (2026-11-16): 101 consecutive clean dogfood shadow
runs against a bar of 20, 211 Passes with a `shadow_summary`, every one loaded
with no error, 39,411 lines compared, 0 divergences. Those runs predate the
decode-cost fixes of #7107 and #7108; the Connector then cost about 48 ms per
line against about 0.09 ms for the native Strategy, so primary on dogfood is
also where the post-fix cost is first measured in production.

## Amendment (issue #7127): jira's whole tracker goes through its Connector under primary

What `primary` routes is per backend. A github row answers reads only, with
writes native until its write switch (#6756). A jira row builds its whole
tracker from the Connector in every launcher process that builds one (Pass,
recover, doctor, reconcile, the daemon's demand counting, quickstart): reads,
the claim, transitions under both lifecycles, labels, comments, host-posted
comments, filed findings and the labeled dedup scan. Lifecycle decisions stay in
core (`connectortracker`), as #6854 decided.

There is no fallback, as for github: a Connector that fails to load, lacks a
required capability, or has a route refused fails the operation with that
error. A dead Connector is reloaded by the next call, with github's backoff. The
records of #6998 hold for jira, in the shared `primaryrecord` package, except
that the `.log` also records failed writes, names each `op` by the guest RPC
method rather than the read's verb, and has no `reload the Connector` line (a
failed reload is recorded under the method that needed it); the sandbox totals
line stays github's. The native jira adapter is kept and still built and validated, so
dropping `primary` reverts with no code change; its deletion is #6858.

## Amendment (issue #6883): primary github carries the first write switch

The #6998 and #7127 amendments' "writes stay native" no longer holds for every
github write.
Under `primary`, github's claim, un-claim and reclaim, settle transitions,
research verdicts, butler label adds, label creation and host-posted issue
comments go through the Connector, still with no fallback: a load failure,
missing capability or refused route fails the write with its named error and is
recorded in the primary log, so the clean-run recipe covers writes too. A lost
claim race is an expected outcome and is not recorded. Issue filing, PRs, merges
and `CloseMergedIssue` stay native until their switches (#6885, #6886, #6887).

## Amendment (issue #6885): primary github files host-posted issues through the Connector

Switch 2 of #6756 extends the #6883 amendment. Under `primary`, every
host-posted github issue (the filer's, research's, the butler's and relayed
review findings) is filed through the Connector's `tracker.fileIssue`, still
with no fallback. PRs, merges and `CloseMergedIssue` stay native until their
switches (#6886, #6887).

## Amendment (issue #6886): primary github lands PRs through the Connector and core's git

Switch 3 of #6756 extends the #6885 amendment. Under `primary`, github's PR
writes (ready and draft flips, comments, host-side draft-PR creation) and
branch delete go through the Connector, and push, the read-only bundle relay,
`Rebase`, the read-only Box's mirror seed and the butler Ledger push run in
core's git against the Connector's clone URL, authenticated by the row's
credential rather than `gh auth git-credential`: the Connector never sees a git
credential, and core never sends a PR write over git. Still no fallback. A
primary rebase syncs onto `BASE_BRANCH`, since the Connector's PR read carries
no base. Merges, auto-merge and `CloseMergedIssue` stay native until switch 4
(#6887).

## Amendment (issue #6887): primary github merges through the Connector

Switch 4 of #6756 extends the #6886 amendment and completes the github write
switches. Under `primary`, github's merge, auto-merge enqueue and close of a
merged issue go through the Connector, still with no fallback, under every
`MERGE_MODE`. The merge deletes its head branch through the Connector after it
lands, as `gh pr merge --delete-branch` did; that delete is best effort,
because the PR has landed by then. The write half shipped no issue close, so the
tracker protocol gains an optional `tracker.closeIssue`, which the github
Connector serves with a GraphQL mutation over the `POST /graphql` route it
already declares. The Connector merges by rebase only, so a primary row refuses
any other `MERGE_METHOD`, as the forgejo row does. The native paths stay until
#6888 (amended by issue #6888: they are deleted).

## Amendment (issue #7209): a primary github Connector holds a push-capable credential

Under `primary`, the github row's credential has to write Contents as well as
Issues and Pull requests: GitHub refuses a fine-grained token the ready and
draft flips (`markPullRequestReadyForReview`, `convertPullRequestToDraft`)
without Contents write, and core's git already presents the same credential for
push. The Route table admits `POST /graphql` with an unrestricted body, so the
untrusted Connector can exercise a credential that can push to the repository,
not just write issues and PRs. This widens what the trust-no-one boundary has to
rely on. The Connector still never holds the credential (the host attaches it
per request and it never reaches the Box), but the credential's scope is what a
hostile Connector can exercise through the host.

What bounds it is the token's scope (a fine-grained token on the one
repository, with Metadata read, Issues, Pull requests and Contents read and
write, and Checks and Commit statuses read), the Route table's host and path
allowlist and its diff on update, and the launch gate, which states the
requirement and refuses a classic token without `repo` or `public_repo` before
a claim. The gate only warns for the recommended fine-grained token and for an
installation token, whose permissions it cannot read, so for those the token's
scope and the Route table are the whole bound. Having
the host restrict which GraphQL operations a Connector may send would let
primary mode keep a narrower token; that is possible future work, out of scope
here. (Amended by issue #7566: the `POST /graphql` Route now declares the
documents the github Connector sends, and the host refuses any other query
text. GraphQL variables stay free, so a declared mutation, `closeIssue` for
one, can still target anything the token reaches, and the token's scope still
bounds that.)

## Amendment (issue #6960): a merge refusal has its own error class

The Connector protocol gains a sixth error class, `not-mergeable`: the forge
refused a merge because the PR is not mergeable as it stands (a conflict, a
missing required check or review, a draft, closed or merged PR). Core's
`forge.merge` re-read used to run for every class but `transient`, so a
`permanent` failure that had nothing to do with mergeability (a disallowed
merge method, say) polled the PR for checks that would never change it. Now
only `not-mergeable` re-reads the PR, pausing for a second read when the first
reads conflicting; `transient` still becomes `ErrMergeTransient`, and every
other class, or a host-side failure with no class, returns as it came after one
call. The forgejo Connector reports a 405 or 409 refusal as `not-mergeable`;
the github Connector does so for a 405 only when its message says "not
mergeable", names a status check, or says a review is required, so a 405 such
as "Rebase merges are not allowed on this repository." stays `permanent`, and
a github 409, which used to reach the re-read, now returns `permanent` too.

The change is additive within the unshipped protocol 0.3 and takes no bump; an
unknown class still reads as `permanent` on the host. An older Connector that
reports a real not-mergeable refusal as `permanent` now fails the merge at
once instead of polling for checks. That fails fast and loses no data, and
the cost is accepted.

## Amendment (2026-11-19, issue #6858): jira's native adapter is deleted

The #7127 amendment kept the native jira adapter so `primary` could revert. It
is deleted: the jira Connector is jira's only tracker, with or without
`primary`, and a jira row that sets `primary` fails evaluation because there is
no native backend of the same name to replace. A Connector that omits a
required tracker capability fails the run instead of degrading.

## Amendment (issue #6799): claude cuts over

The native claude Strategy is deleted, and the claude Connector is the claude
Driver for every Consumer. `mkHarness` always renders its row, the Consumer's
own `driverRows.claude` if set and otherwise the batteries flake's, into the
launcher input document's `drivers` and the Box rows file, whichever Driver the
Harness selects, so a Consumer that imports only core still gets the
first-party wasm. A host that cannot evaluate the module fails evaluation
naming the row. A claude Connector that fails to load fails the run with
`DRIVER "claude": ...`, with no fallback, and a binary given no row for it
fails with `DRIVER "claude": no Driver row supplies its Connector module`.
Quickstart has no input document and validates `DRIVER` against the generated
Descriptors alone.

With no native Strategy there is nothing to shadow or lead, so `mkHarness`
refuses `claude` in `shadowDrivers` and `primaryDrivers`, and
`spindrift.connectors.claude.shadow` and `.primary` fail evaluation. Dogfood's
claude row sets neither, and `nix/dogfood-primary.nix` now lists only github
(amended by issue #6888: the list is empty).
The shadow plumbing (the switch, the comparator, divergence records and the
per-Pass summary) stays for opencode and pi (#6874, #6876) and is deleted by
#6879 once the last Driver has cut over. The claude corpus and goldens moved
byte-identical to `connectors/claude/testdata`, and
`connector-claude-conformance` runs them through the wasm.

One consequence is visible. The claude Connector's `SessionFlags` renders no
`--resume`, since a guest cannot see the transcript under `HOME` to check that
it exists. A "resume" session mode therefore falls back to the cold-context
flow. That was already true on dogfood under primary mode and now holds for
every Consumer; restoring resume is tracked in #6824.

Evidence (issue #6999, 2026-11-17): 41 consecutive dogfood runs in claude
primary mode, 16 work Boxes and 25 research dispatches, with no launcher-side
`DRIVER "claude": ...` line in any. #6825, the resets-time clock, was a blocker
and is closed.

## Amendment (issue #6878): pi cuts over

The native pi Strategy and its stream filter are deleted, and the pi Connector
is the pi Driver for every Consumer, as claude's is (#6799). `mkHarness` always
renders its row, and `shadowDrivers` and `primaryDrivers` refuse `pi`.
`nix/dogfood-primary.nix` lists only opencode. pi's stream filter now exists
only in the Connector (the #6875 benchmark's native package path is gone with
it), and pi's corpus and stream-filter goldens moved byte-identical to
`connectors/pi/testdata`. The shadow plumbing stays for opencode alone and is
deleted by #6879 once opencode cuts over (#6877).

## Amendment (issue #6877): opencode cuts over

The native opencode Strategy is deleted, and the opencode Connector is the
opencode Driver for every Consumer, as claude's and pi's are. `mkHarness`
always renders its row, and `shadowDrivers` and `primaryDrivers` refuse
`opencode`. `nix/dogfood-primary.nix` is now empty, and no native Driver
Strategy is linked into the bundle. opencode's corpus and goldens moved
byte-identical to `connectors/opencode/testdata`, and the frozen copy of the
native decoder that compared the two halves went with the Strategy. The
session-schema fixture and its regen app are gone too, since only the native
resume lookup read them.

One consequence is visible, and matches claude's: a resumed opencode Pass no
longer looks up its earlier session in `OPENCODE_DB`, because a guest cannot
read that SQLite store, so it falls back to the cold-context flow. That was
already true on dogfood under primary mode and now holds for every Consumer.

Evidence (issue #7000, 2026-12-03): 5 of 5 live primary-mode runs (#7908 to
#7912) with zero Connector load or decode errors. The shadow plumbing has no
Driver left to serve and is deleted by #6879.

## Amendment (issue #7139): github runs through its Connector for every Consumer

The github Connector becomes the default backend for every Consumer, ahead of
the cut-over (#6811, #6888). It is gated on the #6998 amendment's bar applied to
the last write switch: 20 consecutive dogfood runs exercising the #6887 writes
with zero Connector write errors and zero audit refusals, recorded on #6887. A
non-shadow github row now routes every covered read and write through the
Connector whether or not `primary` is set, so `primary` on a github row is a
no-op kept so existing configs still evaluate. The root `flakeModules.default`
carries the row for every Consumer. There is still no automatic native
fallback: a load failure or a refused route fails with its named error.

The native adapter stays in the build, so reverting the change restores native
routing (amended by issue #6811: not for reads, which are deleted), until #6811
and #6888 delete it. Three cases keep native `gh` (amended by issue #6811: for
reads none do, each fails with `ErrNoReadRoute`; only writes stay native;
amended by issue #6888: writes fail too, with `ErrNoRoute`). A
shadow row stays native-authoritative and sampled, as before. A Consumer that
imports `core.flakeModules.default` directly carries no github row. And under
a `GH_HOST` other than `github.com` the row is dropped, because the
Connector's Routes pin `api.github.com`; quickstart applies the same rule.

Every run whose `CODE_FORGE` or `ISSUE_TRACKER` is github now needs
`SPINDRIFT_GITHUB_CONNECTOR_TOKEN` (amended by issue #7499, see the amendment
below: `GH_TOKEN`), write-capable under the #7209 amendment, and a non-shadow
github row refuses `MERGE_METHOD=merge` and `squash` at launch, since the
Connector merges by rebase only.

## Amendment (issue #6811): the native github read path is deleted

The cut-over lands for reads. Every github read, tracker and forge, token
introspection included, goes through the Connector alone, and the native
adapter's read methods are gone. The three cases the #7139 amendment left on
native `gh` (a shadow row, a Consumer importing `core.flakeModules.default`
directly, and a `GH_HOST` other than `github.com`) no longer fall back: each
fails every read with `ErrNoReadRoute`, naming which of the three applied.
GitHub Enterprise is therefore not served until the Connector's Routes cover
it. A shadow github row has no native read path left to compare against, so it
fails rather than samples.

Native writes are unchanged and still use `gh` where the row is not routed,
until #6888 deletes the rest of the adapter. The generic backend read shadow
stays for backends that keep a native adapter, forgejo today; only its github
use is gone. Dogfood keeps `primary` on its github row until #6888, a no-op
since #7139 (amended by issue #6888: the entry is gone, and `primary` on a
github row fails evaluation).

## Amendment (issue #6888): the native github adapter is deleted and the migration window is closed

The rest of the native github adapter is deleted, so the github Connector is
github's only implementation. The #6811 amendment left writes on `gh` for the
three cases it named; they now fail like reads. A shadow github row, a Consumer
importing `core.flakeModules.default` directly (no github row), and a
`GH_HOST` other than `github.com` each fail every read and every write with
`ErrNoRoute`, naming which of the three applied. `ErrNoReadRoute` is renamed
`ErrNoRoute` because it now covers both. The tracker and Code Forge still build
with no row and fail per call, so a misconfigured Consumer sees the error where
the call is made.

A github row that sets `primary` fails evaluation, the same way a jira row
does: the row is Connector-only, and there is no native backend of the same name
to replace. Dogfood's `nix/dogfood-primary.nix` now holds no backend. A github
Consumer config that never set `primary` evaluates unchanged.

`gh` leaves the launcher's host closure. The Box keeps its own `gh` for the
open-PR query that still runs in the Box (#6757), which is the one `gh` exec
core retains.

Rule 7's migration window is closed and the all-or-none rule is in force: the
Bundle registers no native network backend. A Go test over the Bundle fails if
one is registered that is neither a Connector-only row nor a Built-in backend
(`local`, `git`). forgejo's native forge and tracker are the one pinned
exception, deleted by #6868 (the forge half) and #7122 (the tracker), after
which the pin is emptied.

## Amendment (issue #7022): the Connector sandbox is always on

Decision 14's Connector sandbox is mandatory. Every Launcher-hosted Connector,
first-party included, loads into it on every runner family (podman, docker,
rancher and bwrap), and the `CONNECTOR_SANDBOX` knob and its flake option
`infra.connector.sandbox` are gone: a leftover setting fails through the
removed-knobs registry. The sandbox still starts lazily on the first Connector
load, so a command that loads none starts none. (Amended by issue #7551: a
sandbox whose host died, or whose start failed, is started again by the next
load; a closed one never is.) This supersedes the earlier
sentence that the mandatory sandbox "has not landed", and the opt-in rollout it
ran under (the knob, and the dogfood check that held it on).

Failure is closed at both ends. A run whose sandbox cannot start fails with
`ErrConnectorSandboxStart`, naming the runner. A process with no sandbox
installed refuses every Connector load with `ErrNoConnectorSandbox`, never
falling back to its own address space. No production binary loads a
Launcher-hosted Connector in-process any more. The in-process engine remains
only in test binaries, through `connectorsandboxtest`, and in the Box, which
loads first-party Driver Connectors directly under the unchanged
`driverrows.ErrNotFirstParty` rule.

The Launcher installs the sandbox on every path that can load a Connector
(`run`, `recover`, `research`, `butler`, `doctor`, reconcile, `preview` and
shell completion) (Amended by issue #7554: each program installs it once, in
`connectorsetup.New`). The daemon installs a lazy sandbox for its own demand
counting, through the same runner and artifacts as its Launcher children.
Quickstart has no runner, artifacts or input document, so it cannot start one
and loads no Connector: its token scope audit and finish-line doctor are
deferred to `spindrift doctor`.

The `in_process_loads` counter is removed from the read shadow's
`shadow_summary` and the github primary totals line, since the count it kept at
zero can no longer be anything else; the #7018 and #7020 mentions of it no
longer hold. The remaining sandbox cost keys are unchanged.

## Amendment (issue #6868): the native forgejo forge is deleted

forgejo's Code Forge is built only from a non-shadow forgejo backend row's
Connector, with or without `primary`. The native REST adapter, PR forge and
bundle relay are deleted, and a missing or shadow row fails the build with
`ErrNoConnectorRow` rather than falling back. `primary` on the forgejo row now
moves only the issue tracker, which stays native until #7122. The root
`flakeModules.default` carries the forgejo Connector module, so every Consumer
has the forgejo row, as it has github's, and an existing forgejo Consumer
config evaluates unchanged, `primary` included. A `CODE_FORGE=forgejo` run needs
`SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` (`FORGEJO_TOKEN` stays git's credential;
see the #7500 amendment) and `MERGE_METHOD` `rebase` or unset. The in-box half (the Box token, the
in-box forge CLI and forgejo-cli) stays until #6757. The pinned exception in
rule 7 shrinks to the native forgejo tracker.

## Amendment (issue #7122): the native forgejo tracker is deleted

forgejo's issue tracker is built only from a non-shadow forgejo backend row's
Connector, as its Code Forge already was, so no native network backend is left.
The row is Connector-only like github's and jira's: `primary` on it fails
evaluation with the same no-native-backend refusal, and a missing or shadow row
fails the tracker build with `ErrNoConnectorRow`. An existing forgejo Consumer
config that never set `primary` evaluates unchanged. The pinned exception in
rule 7 is emptied, so the Bundle test admits only Connector-only rows and the
Built-in `local` and `git` backends. The generic backend read shadow has no
native adapter left to serve. The in-box half (the Box token, the in-box forge
CLI and forgejo-cli) stays until #6757; an `ISSUE_TRACKER=forgejo` run now
needs `SPINDRIFT_FORGEJO_CONNECTOR_TOKEN`.

## Amendment (issue #7461): an unopenable audit file fails the load

Opening a backend row's `primary-<backend>-<stamp>-<pid>.audit.jsonl` is part
of loading its Connector, so a file that cannot be opened fails the load with
its path, before the Connector sends any request. Until now github and jira
dropped the open error and forgejo printed one stderr line, and each ran
unrecorded on a discarding writer. No path substitutes one now, and the loader
takes no writer to be handed one. forgejo's fixed
`connector-forgejo.audit.jsonl` is gone: it writes the same per-process pair as
github and jira, and its `.log` records a failed tracker or Code Forge call by
guest RPC method, a failed load as `load the Connector`, and a failed Code
Forge compose. Like github, it records no lost claim race, so an empty `.log`
marks a clean run.

## Amendment (2026-11-23): the review's decisions

The Connector platform was reviewed on 2026-11-23 and the outcome grilled the
same day. This amendment records what was decided. Some of it has landed
since: core's git credential answers only for the exact repository URL
(#7466), tracker and forge calls share one retry path (#7457), an unopenable
audit file fails the load (#7461, above), the Route baseline and the
first-party Connectors' declarations are merge-guarded (#7465), the backend
row's shadow and primary switches and the read shadow are deleted (#7456),
each credential-holding Connector has its own sandbox (#7550, below), and a
Connector registers only as data (decision 11, #7562). Until the rest lands,
the decisions and amendments above describe the code.

**Git's remote is core's, declared and disclosed (decision 6).** Core's git
used the clone URL a forge Connector returned from `forge.remote`, checked for
host only, so a hostile Connector could point core's push, bundle relay, Ledger
push and mirror seed at another repository. Core now builds
`<web base>/<owner>/<name>.git` itself. The web base is a Git remote
declaration on the Connector's row, in one of two forms: a literal https origin
or the name of an operator-set knob. `forge.remote` leaves the protocol. Core's
git credential helper answers only for that exact repository URL, so a redirect
or a Target repo's own content cannot spend the credential elsewhere. A
renamed or transferred repository therefore fails until the operator updates
the Target repo. Path scoping was chosen over host scoping because one token
across several repositories is the direction (ADR 0075) and the token's own
scope is then no bound.

**Protocol 0.4.0 (decision 10).** Removing `forge.remote` is breaking. The same
bump carries a structured `driver.sessionFlags` result: a flag name and a
value, where the name must be one the Driver's row declares and the value is
passed as one argument. Core no longer splits a Connector's string into agent
arguments.

**One description of the protocol (decisions 10 and 12).** The methods, their
parameters and results, capabilities, error classes and event vocabulary are
described once, as data, and rendered into the SDK, core and a JSON schema, as
the dispatch kinds already are. The description carries, per method, the
required capability, whether a retry is safe and the result check, so decision
4's schema check is a table with a guard, not a habit. Core importing the SDK's
type packages was rejected: it gives no schema and no method table. The rule
that admits a request stays in core; the SDK's fake host is pinned to it by a
generated table of shared cases.

**Core treats both axes alike (decision 5).** Tracker and forge calls share one
path for retry and error-class mapping. The tracker axis had neither.

**One credential per backend.** `SPINDRIFT_GITHUB_CONNECTOR_TOKEN`,
`SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` and the two `SPINDRIFT_JIRA_CONNECTOR_*`
knobs were migration names, kept apart from core's own tokens while a native
path still held those. No native path is left, the Connector never holds the
credential, and core's git already presents the same one. Each backend takes
one credential named after the backend (`GH_TOKEN`, `FORGEJO_TOKEN`, and plain
jira names), read at the moment of use so a refreshed token is never captured
stale. The old names are removed knobs (github's landed under #7499, below).
This supersedes the #6868 and #7122 amendments' two-token wording and makes
"App refresh is honoured" true.

**The backend name is the Connector.** When a Consumer can select a third-party
Connector (#7424), `ISSUE_TRACKER=<name>` names that Connector; a first-party
name always means the first-party Connector. Core derives a third-party
Connector's credential variable from its row name, so it can never name a
first-party Connector's or any other host variable. A swappable provider under
a shared name was rejected: it hands an existing credential to new code
without a visible change.

**Registration is data (decision 11).** "The registry is the module system" is
withdrawn. A flake module is arbitrary Nix in the Consumer's configuration: it
can replace another row past the duplicate check and set any option. A
Connector now exports plain data (module, Route table, credential, Git remote
declaration, knobs, fragments) and core alone builds the options. First-party
Connectors use the same path. The three flake roles are unchanged.

As built (#7557, #7558, #7561, #7562): `lib/connector-data.nix` validates a
Connector's data, naming an unknown key or a wrongly typed field. The fixture
Connector, github, forgejo and jira registered as data (#7558), and the
Connector templates and scaffold produce data registrations (#7561). The
flake-module path is then withdrawn (#7562). The expand step,
`core.lib.connectorModule`, is deleted, so a `lib.connector` entry returns its
`data` (with `package`, `routes` and the like) and no `flakeModule`, and a
Connector's flake exports a top-level `connectorData` output where it exported
`flakeModules.default`. A Consumer registers a Connector by listing that data
in the flake-level option `spindrift.connectorData`, and core builds every
`spindrift.connectors.<name>` row from that list alone. The root
`flakeModules.default` carries github and forgejo through the same list, and
the launcher input for dogfood and the fixtures is byte-identical.

A name has one definer, however it is expressed:

- Two entries of one name fail evaluation naming both definers' files.
  Importing a Connector twice used to dedup through its module key; that is
  withdrawn on purpose, since a second registration may carry different data.
- An override of the list (`lib.mkForce`, `lib.mkOverride`) is refused, because
  it would discard other definers' registrations before the duplicate check
  ran. A weaker-priority definition is dropped instead; see the issue #7623
  amendment.
- A module may set only the switches `shadow`, `shadowEvery` and `primary` on
  `spindrift.connectors.<name>`. Any other key, a whole-row or field-level
  `lib.mkForce` included, fails naming the Connector, the file and the rule, so
  no Consumer module can adjust or replace a Connector's row. A module that
  reused the Connector's module key has no Connector module left to replace.
- A data key core does not know, such as one setting the Box image, hooks or
  prompts, fails with the unknown-key message.
- A module that redeclares `spindrift.connectors` or `spindrift.connectorData`
  fails evaluation, whatever its type and whichever module comes first: core's
  `apply` on each option counts the declarations, and a second `apply` is
  refused by nixpkgs rather than dropped.

`nix/checks/connector-registration.nix` pins each refusal. The row-override and
key-reuse holes were reproduced against the full flake module before the fix.
`docs/reference.md` records the rest. This closes #7293.

**The baseline covers the whole grant and can refuse (decision 3, #6806).** The
Route baseline records, per Connector, the Routes, the credential variable, the
authorization scheme, the base, the Git remote declaration, any declared
request headers and any declared GraphQL documents. For a third-party Connector
a declaration beyond the baseline, or a missing entry, fails evaluation. For a
first-party Connector it stays a report: the Consumer already trusts that code
by pinning the harness, and a refusal would add an upgrade chore without adding
protection. A command writes the current declarations to the file, so accepting
is a reviewed commit. The baseline file is on the default merge guard paths,
and this repository also guards each first-party Connector's declarations, so
an agent cannot land either.

**The Host call's policy is finished (decision 2).**

- A request may carry a small fixed set of headers, plus those its row
  declares. Some can never be declared: `Host`, `Cookie`, `Authorization` and
  the proxy and forwarding family. The audit line names every header sent.
- A host named by an operator-set knob may resolve to any address. A host a
  Connector declared as a literal, and every redirect hop, must resolve to a
  public address, checked on the address dialled. Behind an environment proxy
  the Launcher never sees that address and the check cannot apply; the audit
  line says so.
- A Route may require the request body to be one of the row's declared
  documents, matched as text, with variables free. The github row declares its
  GraphQL documents. This bounds the #7209 residual: a hostile github Connector
  can run only the declared operations, with arguments of its choosing. Parsing
  bodies to allow operation names was rejected, to keep a GraphQL parser off
  the trusted path.

**No audit, no Connector.** A Connector whose audit file cannot be opened does
not load, first-party or not. It used to run with its audit discarded
(built by #7461).

**A sandbox per credential (decision 14).** One sandbox hosted every Connector
in a run and stamped each frame's session itself, so an escaped module could
speak as a sibling and spend its credential. "Nothing to steal" was true of the
host only. Each credential-holding Connector now has its own sandbox, Driver
Connectors share one, and the pipe a frame arrives on identifies the speaker
(built by #7550, below). One gap stays: the Drivers share a pipe, so there the
frame's session id still picks among the Driver sessions, and an escaped Driver
could feed a sibling Driver's session forged results, though it holds no
credential and gets no Host call.

**Smaller decisions.** The backend row's shadow and primary switches and the
read shadow are deleted (#7456); the Driver shadow goes with #6879. One module
owns each row's load, reload, cooldown and audit, inside one Connector runtime
that also owns the rows, sandboxes and credentials and replaces the
process-wide registries in stages. The SDK gains small helpers and a fake host
that applies the admit rule; a general-purpose client was rejected as a
published surface too large to keep stable.

## Amendment (issue #7499): github's credential is core's `GH_TOKEN`

The github row names core's `GH_TOKEN` knob (`ghToken`) as its credential, and
the github Connector module declares no knob of its own. A backend row may name
only its own backend's core token this way (`lib/connector-names.nix`); any
other core knob is still refused. The host reads `GH_TOKEN` at each Connector
request and core at each git op, so a token refreshed through
`GH_TOKEN_REFRESH_FILE` reaches both. `SPINDRIFT_GITHUB_CONNECTOR_TOKEN` is
removed: setting it fails evaluation and launch. This supersedes the github
parts of the earlier wording above that names that variable and calls the
credential static. See [the
reference](../reference.md#the-github-connector).

## Amendment (issue #7500): forgejo's credential is core's `FORGEJO_TOKEN`

The forgejo Connector and core's git share one credential, `FORGEJO_TOKEN`, as
github's do `GH_TOKEN`. The host reads it from the process environment at each
Connector request and each git op, so a token rotated there reaches the next
request and push; `FORGEJO_TOKEN_CMD` and `SECRET_CMD` run once at launch.
`SPINDRIFT_FORGEJO_CONNECTOR_TOKEN` and its `_CMD` are removed: setting either
fails evaluation and launch. This supersedes the earlier wording that has
`FORGEJO_TOKEN` stay git's credential beside a separate Connector token. See
[MIGRATING.md](../../MIGRATING.md).

## Amendment (issue #7550): a sandbox per credential, as built

Decision 14 is built. The Launcher and the daemon install a sandbox pool: its
own sandbox is the one every Driver Connector shares, and it starts a sandbox
of its own for each credential-holding Connector. The Connector runtime asks
it for one per backend row, on that row's first load, and reuses it across the
row's Targets and reloads; closing the runtime stops every sandbox it started,
including one whose row failed to load. Token introspection loads its row under
the token it inspects in a short-lived runtime, so that load has its own
sandbox as well. A network Connector never loads into the shared sandbox: the
pool refuses it.

The session id in a frame now only picks among the sessions of the pipe it
arrives on. A frame for a session the Launcher never opened on that pipe fails
the pipe as malformed output; one for a session that already ended is still
dropped, since a Connector may abort. The escape battery forges an
`http_request` frame under the id a sibling would hold on a shared pipe, on
podman and bwrap, and asserts the Launcher refuses it with neither credential
attached. Each extra sandbox costs one runner start, which the #7018 amendment
measured at about 20 ms under bwrap and 200 ms under podman. See [the
reference](../reference.md#connector-sandbox).

## Amendment (issue #7554): one install per program, in `connectorsetup.New`

The Launcher no longer installs the sandbox on each path that can load a
Connector. Since #7554 the Launcher and the Daemon each install it once, in
`connectorsetup.New`, when the program builds its Connector runtime.
Sandboxes still start lazily, on a Connector's first load.

## Amendment (issue #7556): the Driver registry and the sandbox install are folded into the runtime

The Connector runtime now holds the Drivers as well as the backend rows. The
process-wide Driver registry is deleted, with its registered Drivers, lazy
Connector Drivers, primary rows, shadows and Descriptor overlay, and so is the
process-wide sandbox install. Each program builds a `driver.Set` from its
parsed Driver rows (`driverrows.Parse`), and every Driver load goes through its
runtime. Two Sets load nothing and so sit outside it: the Launcher's
package-level `launcherDriverRows`, parsed before the runtime exists so
`activeCredentialRules` can read the row Descriptor overlay through
`Hosted(nil)`, and `assemble-prompt`'s `driver.NewSet(bundle.Drivers()...)`,
which needs only the natives. The Launcher and the Daemon turn the rows into a Set with `Hosted`,
which loads each Driver Connector into the runtime's shared sandbox. The Box,
`driver-exec` and the orchestrator read their row file into a runtime built by
`connectorruntime.InProcess`, which has no sandbox and no backend rows and
loads only first-party Driver Connectors, in process; any other fails with
`driverrows.ErrNotFirstParty`, as before.

Whether a load has a sandbox is now a property of how its runtime was built. A
runtime built with none fails every backend and Driver load with
`ErrNoConnectorSandbox`, and one whose sandbox cannot start fails with
`ErrConnectorSandboxStart` and never falls back to loading in process, so the
Launcher still fails closed. This supersedes the #7554 amendment where it says
`connectorsetup.New` installs the sandbox: it now hands the runtime a sandbox
it owns, and `connectorsandbox.Use`, `Current` and `Installed` no longer
exist. The test helpers built on the process registry went with it
(`drivertest.Isolate`, `seamtest.RegisterDriver` and the `seamtest/bundled`
fixture); a test builds its own runtime or Set.

The backend row registry is the one piece still process-wide:
`backendrows.Use` and `Lookup` apply and read the rows of the program, and
`connectorruntime.FromRegistries` builds a runtime over them. Folding that in
is left for later.

## Amendment (issue #7553): what two and three sandboxes cost a dispatch


A dispatch now holds the Drivers' shared sandbox and one sandbox per
credential-holding Connector, so it starts two or three where it started one.
Measured with the `-x2` and `-x3` rows this issue added to the #7018 benches,
which start that many sandboxes from one runner, one after another, and hold
them all live (`BenchmarkConnectorSandboxStart`, whose `start-ns` sums their
starts) or rotate one Connector's calls across them
(`BenchmarkConnectorSandboxHostCall`, the `network.wasm` fixture against a
local TLS backend). Medians of 5 rounds, one row per invocation, the 18
sandbox rows shuffled within each round (#7074), with the in-process row's 5
runs after them; Linux 6.18.58 amd64, Ryzen 9 5950X, 32 threads, go1.26.8,
wazero v1.11.0, connector-host 0.35.0; rootless podman 5.8.9 on crun 1.30.1
and cgroup v2; bubblewrap 0.13.1 with the `lib/seccomp.nix` filter. All
columns come from one run on a workstation, not a Box, so compare ratios
within this table, not with #7018's. The ratio beside each multi-sandbox
figure is the median of its per-round ratios against the one-sandbox row of
the same column and round.

| bench | in-process (interpreter) | process sandbox | podman | bwrap |
|---|---|---|---|---|
| Start, one sandbox | n/a | 2.51 ms | 193.5 ms | 21.57 ms |
| Start, two sandboxes | n/a | 4.86 ms (1.99×) | 384.6 ms (1.97×) | 44.93 ms (2.00×) |
| Start, three sandboxes | n/a | 7.11 ms (2.86×) | 593.0 ms (3.02×) | 66.48 ms (3.11×) |
| One call making one `http_request`, one sandbox | 1.76 ms | 1.91 ms | 1.98 ms | 1.93 ms |
| The same call, rotated over two sandboxes | n/a | 1.99 ms (+6.4%) | 2.08 ms (+3.8%) | 1.97 ms (−0.6%) |
| The same call, rotated over three sandboxes | n/a | 2.07 ms (+10.4%) | 2.25 ms (+13.5%) | 2.05 ms (+4.8%) |

Start scales linearly under every runtime: each extra sandbox is one more
runner start to the host's hello. The per-round ratios for two sandboxes fall
inside 1.68 to 2.10 (process), 1.89 to 2.23 (podman) and 1.85 to 2.22
(bwrap), and for three inside 2.68 to 3.03, 2.96 to 3.18 and 2.70 to 3.28. The
whole Start cycle, which adds the claude Connector's first load and the
teardown, is 235, 456 and 645 ms under the process runner, 554, 1131 and
1722 ms under podman, and 240, 485 and 730 ms under bwrap; the load is paid
per Connector whether or not it has a sandbox of its own, so it is not a cost
of the extra sandboxes, while podman's longer teardown is. A Host call rotated
over two or three live sandboxes costs between 0.6% less and 13.5% more, with
per-round ratios from −10% to +43%; the cause is not established, and a real
dispatch does not rotate one Connector across sandboxes, so this bounds rather
than measures what a backend row's calls pay.

Two extra sandboxes cost a dispatch 4.6 ms under the process runner and
44.9 ms under bwrap, well under a second, and 399.5 ms under podman, under a
second but not well under it. That confirms the estimate the first draft of
this amendment scaled from the #7018 single starts (41 and 413 ms). Podman's
two fifths of a second is paid once per dispatch, at startup.

bwrap could not write its cgroup `pids.max` and `memory.max` on this host, as
in the #7018 run, so its rows ran with cgroup tracking but without those two
limits. None of these rows runs in a Box: a Box's own sandbox refuses the
mount namespace bwrap needs (`bwrap: Failed to make / slave: Operation not
permitted`), and a podman row inside a Box would not be representative. To
rerun them on a Linux workstation with podman and bwrap, from the repo root:

```sh
export SPINDRIFT_DRIVER_CONNECTOR_WASM=$(nix build --no-link --print-out-paths .#claude-connector)/claude.wasm
export SPINDRIFT_CONNECTOR_FIXTURES_DIR=$(nix build --no-link --print-out-paths .#connector-wasm-fixtures)
export SPINDRIFT_CONNECTOR_HOST=$(nix build --no-link --print-out-paths .#connector-host)/bin/connector-host
export SPINDRIFT_BENCH_SECCOMP_FILTER=$(nix build --no-link --print-out-paths --impure --expr 'let f = builtins.getFlake (toString ./.); in import ./lib/seccomp.nix { pkgs = f.inputs.nixpkgs.legacyPackages.${builtins.currentSystem}; }')
podman load -i "$(nix build --no-link --print-out-paths .#connector-sandbox-image)"
export SPINDRIFT_BENCH_SANDBOX_IMAGE=spindrift-connector-sandbox:latest
(cd cmd/launcher && go test -tags integration -c -o seam.test ./internal/seamtest/)
cd cmd/launcher/internal/seamtest
for round in 1 2 3 4 5; do
  for rt in process bwrap podman; do
    for x in '' -x2 -x3; do
      echo "Start/sandbox-$rt$x 10x"
      echo "HostCall/sandbox-$rt$x 2s"
    done
  done | shuf | while read -r row bt; do
    ../../seam.test -test.run '^$' -test.bench "ConnectorSandbox$row\$" -test.benchtime "$bt"
  done
done
for round in 1 2 3 4 5; do
  ../../seam.test -test.run '^$' -test.bench 'ConnectorSandboxHostCall/in-process$' -test.benchtime 2s
done
```

Take each row's median `start-ns` (Start) and `ns/op` (HostCall), and its
ratios against the one-sandbox row of its own runtime and round.

## Amendment (issue #7555): the backend row registry is folded into the runtime

The backend row registry went the way of the Driver registry (#7556).
`backendrows.Decode` returns an immutable `Set` and stores nothing; the
Launcher and the Daemon hand it to `connectorsetup.New` as `Input.Rows`, and
quickstart builds its runtime over it with `connectorruntime.New`. Doctor's
Route-table checks, the Connector write gate and the backend factories read
rows from the runtime they are handed. The package-level `backendrows.Use`,
`Lookup`, `All`, `BaseError`, `Snapshot` and `RegisterGate`, and
`connectorruntime.FromRegistries`, no longer exist; `Set.Lookup`, `Set.All`,
`Set.BaseError` and `Runtime.BaseError` answer the same questions. A backend's
row gate is the `RowGate` of its `backendkit.Strategy`, and callers pass
`backendkit.RowGates()` to `Decode`, or just that `RowGate` when decoding one
backend's row.

## Amendment (issue #7623): a weaker-priority registration is dropped, not refused

The "Registration is data" amendment, decision 11, refuses an override of
`spindrift.connectorData`. That covers a definition stronger than the default
(`lib.mkForce`, `lib.mkOverride` below 100). It does not cover a weaker one
(`lib.mkDefault`, `lib.mkOverride 1500`, any priority above 100): the module
system's `filterOverrides` keeps only the highest-priority definitions before
`type.merge` runs, and `definitions`, `definitionsWithLocations` and
`highestPrio` all derive from the filtered list. Whenever any default-priority
definition exists, a weaker one is gone before core sees it, and nothing the
option exposes can detect it. The root `flakeModules.default` registers github
and forgejo with a plain definition, so a batteries Consumer writing
`spindrift.connectorData = lib.mkDefault [ inputs.jira.connectorData ];` loses
jira with no error, and a plain `spindrift.connectorData = [ ];` discards every
weak registration the same way.

Core documents the limit rather than refusing. A refusal keyed on
`highestPrio` would catch only the case where every definition is weak, and
its existence would imply a guarantee core cannot give. Comparing
`definitionsWithLocations` fails the same way, as it is filtered too. Keying
the option by name through `attrsOf` still loses a whole `mkDefault`
definition, since the priority filter acts on the definition, not its
entries. The advice is to always write a plain list. The exposure is limited to
a Consumer's own modules: a Connector's export is pure data since #7562, so no
Connector can write a weak definition on a Consumer's behalf. The check
`connector-registration-drops-weak-data-beside-default` pins the behaviour.

## Amendment (issue #7647): a third-party row's descriptor is core-derived and fixed

A third-party backend row's data declares two facts about itself, `axes` (a
non-empty subset of `tracker` and `forge`) and `displayName`, and no more.
Core gives every third-party row one fixed, host-mediated descriptor, the same
for all of them. Its signal derives from the row name, as the credential
variable does (#7560), and the capability facts are core's to set, so none is
data. A Connector that could declare them would be choosing which host paths
core trusts it on, which is the choice the data form takes away. A first-party
row keeps its facts in core's backend rows and may set neither field, and a
third-party row may not take a first-party name, so the name rule above holds
at evaluation. The descriptor itself is wired in later tickets; this one
records the rule and the data it leaves.

The declared `axes` are part of the accepted baseline. `spindrift connectors
accept` records them, and an axis the baseline lacks is refused at evaluation
and reported by doctor, like an added Route. Declaring an axis also commits the
Connector to its prompts: its own fragment folder is accepted on each declared
axis and on no other, and it must ship every fragment of that axis that has no
shared root fallback, even when it registers no fragments. `mkHarness` fails
evaluation naming the Connector and the fragment.

## Amendment (issue #8180): a Route may match its path exactly

A Route path is a subtree root, so a write Route admits every path beneath it.
The forgejo Connector needs `POST /pulls` to open a PR, and that root also
admits approving a review, resolving a review thread and other writes the
Connector does not send ([ADR
0081](0081-forgejo-reads-review-threads-with-outdated-unknown-and-replies-from-v15.md)).
A Connector Route may therefore set `exact`: it then admits its path and nothing
beneath it. The single-segment `*` still works inside an exact path, so
`/pulls/*/merge` admits one PR's merge. The flag is Connector-only: the registry
`PathSet` and its Box manifest keep their subtree form. The Nix route rules and
`connectorhost` validation accept the same shapes. `Route.String` shows the
flag, so the Route-table diff `spindrift doctor` prints and a baseline both
count dropping it as a widening. Forgejo's write Routes adopt it first (#8180),
then github's (#8181). Jira's are #6977, whose remaining questions (field-level
`PUT` edits and per-project keys) no path form answers.

## Amendment (issue #7384): a network Connector has no logging call

Decision 2 promised logging beside `http_request`, and core never built it. A
network Connector is granted `spindrift.http_request` and
`spindrift.http_response_header` and no other Host call. The host module exports
exactly those two, and the module config sets no stdout or stderr writer, so
anything a guest writes there is discarded.

A free-text log call is deliberately absent. It would put untrusted guest bytes
on the operator's terminal against decision 4 ("Outputs are untrusted"), and it
would need a new remote-engine frame, sanitising and a byte budget. A Connector
that has something to report returns it as typed fields in its call results,
which the host will render as warnings (issue #7280 carries that work).
