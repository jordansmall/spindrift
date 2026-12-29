# Contributing to spindrift

Thanks for your interest. spindrift is a nix-based harness that fans out headless
coding agents into disposable, nix-built containers — one per issue.
Before any non-trivial change, read the sections of [`CONTEXT.md`](CONTEXT.md)
for the area you touch, not the whole file, and
[`docs/reference.md`](docs/reference.md) for how a run actually works. The
words matter here: most review friction comes from mixing up the seams.

## Workflow

`nix flake check` is the canonical task runner — there is no Makefile. It drives
every gate CI enforces: `shellcheck`, the `bats` suite (the bash layers under
fakes — no real container, network, or LLM), the Go launcher's
`fmt`/`vet`/`test`/cross-build, and the nix-level fixture checks that assert the
declarative surface and the built image.

```sh
nix flake check                 # everything CI runs, in one shot
nix flake check -L              # same, streaming build logs (aka --print-build-logs)
nix build .#checks.$(nix eval --raw --impure --expr builtins.currentSystem).launcher-go-test -L
                                # core launcher Go tests: no Driver, bundle or main in its source, and no fixture Connectors
nix build .#checks.$(nix eval --raw --impure --expr builtins.currentSystem).launcher-go-test-fixtures -L
                                # the core packages that read the fixture Connectors (connectorFixtureReaders in nix/checks/go.nix)
nix build .#checks.$(nix eval --raw --impure --expr builtins.currentSystem).launcher-binaries-go-test -L
                                # the tests of the mains, which link the bundle
nix build .#checks.$(nix eval --raw --impure --expr builtins.currentSystem).backends-github-go-test -L
                                # one backend's own tests (backends-<name>-go-test); skips its Connector conformance
nix run .#connector-dev -- claude flake check -L
                                # one Connector's fmt, vet, tests and conformance, from its subflake
nix build .#packages.x86_64-linux.agent-image -L
                                # realise the Linux OCI image (the one thing checks assert only at eval time)
nix develop                     # host-side dev shell: git, gh, jq, and the spindrift CLI on PATH
```

CI (`.github/workflows/ci.yml`) builds every check `nix flake check` would and
realises the Linux image. Each Linux system splits that across two parallel
jobs: `check` runs `nix flake check --no-build` and builds the main set
(`.github/scripts/ci-partition-checks.sh` draws the line), `image` builds
the named image group (`.github/scripts/ci-image-set.sh`, from
`imageSetCheckNames` in `nix/checks/default.nix`) and the image itself;
`check` fails if that group drifts from the partitioner's image set. That
holds on every push and every pull request, except a pull request touching only
`docs/`, root `*.md`, or the release-please manifest, or editing only comments
in `.go`/`.nix` files: that builds just `.#checks-docs`, the checks that read
docs files (and gofmt, nixfmt and the Go tests). A comment edit still runs the
full matrix when it touches a directive (`//go:build`, `//nolint`, a
shellcheck or `GENERATED` marker) or a file listed in
`.github/scripts/ci-comment-readers`, whose text a check outside that set
reads. The matrix, and so `nix flake check`, runs no Connector check: those
live in each Connector's subflake and run only in CI's `connector` lane. A PR
whose non-docs paths all sit under `connectors/<name>/` skips the matrix and
runs the docs checks plus, per touched Connector,
`nix run .#connector-dev -- <name> flake check` against the PR's own core with
no lock write; a PR touching core and a Connector runs the matrix and that
Connector's check. A PR touching the Connector contract (the paths in
`.github/scripts/ci-connector-contract`, read from the PR base) runs the check
of every first-party Connector. A change to a Connector's core package,
`cmd/launcher/internal/{forge,driver}/<name>/`, runs that Connector's check
too; any other core-only PR runs no Connector leg. Core's CI proves only
first-party Connectors: a third-party Connector is protected by the Connector
protocol's `0.y` overlap window
([Versioning](docs/reference.md#connector-protocol)), not by CI.
Every run of the matrix also runs the evaluator tripwire:
it evaluates the core subflake via `?dir=core` and the root flake under both
Lix and CppNix (pinned through `flake.lock`'s nixpkgs), because core reads
sources above `core/` (ADR 0073). The `ci-ok` job is the one required status
check either way. The x86_64-linux leg also posts an eval-cost table (function
calls, CPU time, heap, marginal instance cost) to its job summary, compared
against the latest green `main` run, and names the five checks that cost the
most to evaluate (wall-clock time between the results of a one-worker
evaluation, so it includes any build an evaluation triggers, and the first
check evaluated is not timed); it is for review and never fails the run.
For a self-time breakdown, label the PR `eval-profile` or dispatch
`.github/workflows/eval-profile.yml`. **Before opening a PR,
`nix flake check` must be green**, and new behavior needs a test — a bats case
for bash changes, a Go test for launcher and `box` changes, or a nix fixture
check for the declarative surface.

A test earns its place by guarding a property a Consumer, a Box or CI depends
on. Test new behavior once, at the highest seam that shows it. These shapes
are not wanted, in a new test or an old one (ADR 0077):

- **A test that restates its subject.** It compares a value with the
  expression that produced it, or pins the literal text of its own source.
- **A tombstone with no expiry.** A test that something removed stays removed
  names the release it expires at, six minor releases after the removal. A
  removal no Consumer can observe gets no test at all. A removed-surface row
  (`lib/removed-knobs.nix`, `lib/removed-fragment-vars.nix`, an env-schema
  `removedChoices` entry) carries `removedIn`, the release the removal first
  ships in, and its expiry is derived from it (`lib/removed-surfaces.nix`),
  never stored. Each row is its own case in
  `nix/checks/removed-surfaces.nix`, so adding or deleting a row needs no
  check edit. A deprecated row (severity `"deprecated"`) carries
  `deprecatedIn` instead, and becomes removable one minor release later. A row
  written before its release ships records the minor after
  `.release-please-manifest.json`'s version. CI's Eval stats summary lists the
  rows whose expiry is reached.
- **A test of a fake.** A fake is proven by the contract suite that also runs
  against the real adapter; a case the contract lacks is added there. A fake's
  own scripting knobs and plumbing, which have no real counterpart a contract
  could state, may keep their own tests, as the Daemon double's scripted runner
  and test clock do; anything the real adapter also does stays in the contract
  suite.
- **A second copy guarded by a parity check.** A fact needed in two places is
  rendered by `nix run .#regen`. A parity check is for a copy regen must not
  write, such as text in a workflow file. A parser kept in both Nix and Go
  shares one file of cases instead of being compared with its twin.
- **A prompt phrase pinned outside the Clause contract table.** A phrase a
  prompt must (or must not) say is one Clause contract, with its reason.
- **A Source guard that reads source in the evaluator.** A check of a
  structural property of the repo's own source text is cached only outside
  Nix evaluation. Over Go it is a Go test in the owning package, reading
  through Go's parser; over other text it is a build step that takes the files
  as inputs. A check that reads one or two small files may stay
  ([ADR 0085](docs/adr/0085-a-source-guard-runs-outside-the-evaluator.md)).

A check helper is proven able to fail once, by one table of rejected inputs;
a new call site of the helper adds no self-test.

spindrift's own dogfood Consumer config opts into `nixStoreWritable` and bakes
the check/dev closure via `extraClosures` (ADR 0018, issue #470), so a Box
working a spindrift issue has a writable `/nix/store` and can run real checks
in-box. The primary in-box gate is the scoped gate, `nix run .#gate`, not the
full flake check (issue #581):

```sh
nix run .#gate   # source-level checks only: go, shellcheck,
                 # nil-clean, marker/parity, the checkset's
                 # own guards — no bats shards
                 # (CI runs them), no image build,
                 # no docs-edit-isolation (CI: main pushes only)
```

The gate evaluates the `checks-inbox` set in parallel `nix-eval-jobs` workers
and builds each check as it evaluates; `nix build .#checks-inbox -L` builds
the same set as one aggregate, for CI and humans.

That set excludes the checks that build/inspect the OCI image
(`dockerTools.buildLayeredImage`, `lib/image.nix`) or assert facts about
the box's own baked toolchain — the box working the issue is already built
from that image, so re-baking it in-box is redundant and the nested build is
heavy/unreliable in a Box (issue #565 saw one killed with `EXIT:137`). Those
checks still run in CI's full `nix flake check` below, so coverage isn't
lost — just moved out of the box. It likewise skips
`docs-edit-isolation`, too costly to evaluate in a Box; CLAUDE.md's "Nix
edits" section says why (issue #5849). CI runs it on pushes to main only, not
in the full `nix flake check` (issue #7726).

For faster, store-free per-file iteration (or as a fallback on a Box built
without the self-test knobs), use `nil diagnostics path/to/file.nix` for
changed `*.nix` files and `shellcheck path/to/file.sh` for changed shell
files. Both tools are baked into the Box and complement, but do not replace,
a gate run (or full `nix flake check`) before opening a PR.

To iterate on a Connector, run `nix run .#connector-dev -- <connector>
<nix-args...>`. It builds or checks the Connector against your local core tree
instead of the published core it pins, and never writes its `flake.lock`. See
[Connector subflake shape](docs/reference.md#connector-subflake-shape).

### Seam tests

Seam tests are Go tests behind the `integration` build tag that read the
artifacts Nix renders (the launcher input documents, the contracts, the
preambles) instead of hand-written copies. They find those artifacts in the
directory named by `SPINDRIFT_SEAM_FIXTURES_DIR`. Run them locally from the
dev shell:

```sh
cd cmd/launcher
go test -tags integration ./...   # builds .#seam-fixtures itself via nix

SPINDRIFT_SEAM_FIXTURES_DIR=$(nix build --no-link --print-out-paths ../..#seam-fixtures) \
  go test -tags integration ./... # reuse one build across runs
```

With the variable unset, the `seamtest` package falls back to `nix build
.#seam-fixtures`, and skips where `nix` is absent. In the check gate, both
`checks-inbox` and `nix flake check` run them as `launcher-go-seam-test`, with
the variable set to the built store path. The bats checks export the same
variable, and `tests/helper.bash` reads the contracts and preambles from that
directory, so bats and Go test one set of bytes. See [Seam
tests](docs/reference.md#seam-tests) for the fixture list and its drift guard.

Separately, core tests run against a compiled fake Driver Connector
(`seamtest.Strategy()`, ADR 0067), so a plain `go test` with no integration tag
in any package that uses `seamtest`, or a `forge.NewFake` (its reads and
writes cross a fixture network Connector, ADR 0073, RelayBundle excepted),
also needs its `.wasm` files. They resolve from the directory named by
`SPINDRIFT_CONNECTOR_FIXTURES_DIR`, falling back to
`nix build .#connector-wasm-fixtures`. Unlike the seam-fixtures tests, the
`seamtest` and `forge.NewFake` paths do not skip when neither works: they fail
(`forge.NewFake` panics), since no core test may skip the seam (a few direct
readers of the variable still skip when it is unset). In Nix only
`launcher-go-test-fixtures` gets the directory; `launcher-go-test` points it at
a missing path, so a reader that errors on it fails there. A core package whose
tests start reading it must join `connectorFixtureReaders` in
`nix/checks/go.nix`.

```sh
SPINDRIFT_CONNECTOR_FIXTURES_DIR=$(nix build --no-link --print-out-paths ../..#connector-wasm-fixtures) \
  go test ./...
```

The tests that run a Connector in a child `connector-host` take its binary from
`SPINDRIFT_CONNECTOR_HOST`, falling back to `nix build .#connector-host`; they
fail, not skip, when neither works.

The Connector sandbox escape tests (issue #7017) take the escape-probe
connector-host from `SPINDRIFT_CONNECTOR_HOST_ESCAPEPROBE`, falling back to
`nix build` of its flake attr. Unlike the tests above they skip when nix is
absent, except on bwrap under `SPINDRIFT_REQUIRE_BWRAP`, where they fail.

The Intercept Box seam cells (issue #8042) skip when the kernel refuses a user
and network namespace clone, unless `SPINDRIFT_REQUIRE_NETNS` is set, which
`launcher-go-seam-test` does.

The `piseam` package (issue #5478) runs the locked `pi` binary against a stub
OpenAI-compatible Provider. It takes `pi` from `SPINDRIFT_PI_BIN`, else builds
`nixpkgs#pi-coding-agent` from the flake's locked inputs, and skips when
neither is available. `launcher-go-seam-test` sets the variable in the check
gate. To capture raw pi Pass logs from the locked version, point
`SPINDRIFT_PI_CAPTURE_DIR` at a directory; each pi run then writes its JSON
event stream there, named as [Seam tests](docs/reference.md#seam-tests)
describes:

```sh
SPINDRIFT_PI_CAPTURE_DIR=$(mktemp -d) go test -tags integration ./internal/piseam/
```

The hook-bridge tests (issue #5482) run `agent/pi-hook-bridge.js` against the
repo's own `agent/` hooks by default; `SPINDRIFT_PI_BRIDGE` and
`SPINDRIFT_PI_HOOKS_DIR` point them at another bridge file or hooks directory,
which `launcher-go-seam-test` sets to the store-pinned copies. The hooks parse
their input with `jq`, so a local `go test -tags integration` run needs `jq` on
`PATH`.

The dogfood Box also bakes the upstream [`caveman`
skill](https://github.com/juliusbrussee/caveman) (issue #486), advertised
in-box as `/caveman`. It compresses agent narration ~65% in output tokens
while leaving code, commands, and error messages untouched — worth having
given how much of an agent's output in this Box is narration. The pin lives
in `flake.nix`'s `caveman` input (`flake = false`; the rev is owned by
`flake.lock`, never a floating fetch); `nix/dogfood-skills.nix` declares
upstream's `skills/caveman/SKILL.md` unchanged, and `lib/image.nix` bakes
it under its own `caveman/SKILL.md` directory — the layout the
`agents.skills` row in [flake options](docs/flake-options.md) says the
Drivers discover. This is dogfood-only — the generic harness keeps its
empty `skills` default.

After editing `lib/env-schema.nix` (or a registry row's `knobs`), regenerate
the artifacts it drives — `templates/default/harness.env.example`,
`templates/core-connector/harness.env.example`,
`cmd/launcher/internal/inputdoc/flagtable_gen.go`,
`cmd/launcher/internal/inputdoc/knobs_gen.go`,
`cmd/launcher/internal/inputdoc/loadknobs_gen.go`, `docs/flake-options.md`,
`cmd/launcher/internal/doctor/labelmeta_gen.go`,
`cmd/launcher/daemon/knobenvnames_gen_test.go`,
`cmd/launcher/quickstart/core_knobs_gen.go`,
each knob-declaring row's `knobs_gen.go` reader
(`lib/row-knob-readers.nix`), and the generated section of
`templates/default/flake.nix`'s commented-out `settings` example — instead of
hand-editing them until the `regen-clean` check (`nix/checks/regen-clean.nix`) goes quiet:

```sh
nix run .#regen
```

The `regen-clean` check renders every row of `nix/regen-artifacts.nix` the way
`nix run .#regen` does and fails naming each stale path, so a new generated
artifact is one row in that table.

`nix run .#regen` likewise renders `lib/cli-flags.nix` into
`cmd/launcher/cliflags_gen.go` and `lib/subcommands.nix` into
`cmd/launcher/subcommands_gen.go`. A flag's short form (`-h`, `-v`) is a
`short` field on its long flag's row in `lib/cli-flags.nix`, never its own row
and never only doc text; the completions and man page render it from there. An
`intercepted = true` row marks a flag `mainRun` acts on before `parseFlags`
runs, so the row feeds only completions, the man page, and
`spindrift --help --all`.

The regenerator and the `regen-clean` check share one renderer per artifact
(`lib/renderers.nix`, or `lib/connector-protocol/render.nix` for the Connector
protocol, kept out of `lib/renderers.nix` so only the protocol renderer is a
Connector contract path), so they can't drift from each other. It's
repo-internal dev tooling, not part of the flake-option/env-schema consumer
surface. The man page rebuilds fresh from the schema on every `nix flake check`
(nothing to regenerate).
`lib/env-schema.nix` is the only hand-edit a new knob requires, unless a
registry row owns it (today the `knobs` of `lib/backends/<name>.nix`,
`lib/chores/<name>.nix`, or `lib/runners/<name>.nix`, folded in by
`lib/row-knobs.nix`, ADR 0068 decision 2), in which case edit it on its row;
the launcher's Go wiring (when the binary reads the knob directly) is the only
other hand-edit. A structural knob's doc/type/default metadata lives instead
in `lib/structural-options-doc.nix`, paired with its `mkOption` declaration in
`lib/flakeModule.nix`'s `structuralOptions`. A generated span embedded
between BEGIN/END markers — in a committed doc (like `docs/reference.md`'s
Default models table), a template (`templates/default/flake.nix`'s settings
example), or a baked-in Go source file (the skill-baked probes/flags/Env-assignment/
struct-field/gate spans in `cmd/launcher/...`) — is a documented-fact row; add
one to `lib/documented-facts.nix` rather than hand-writing a new
check/guard/regen call (issues #2948, #2949). A row whose span lives inside Go
source that `gofmt -w` reformats beyond just the spliced span (column-aligning
a struct, say) sets `postSplice = "gofmt";` so the checker `gofmt -w`s a
reconstruction of the whole host file before diffing it, and the regenerator
`gofmt -w`s the real host file after writing the spliced content.
MIGRATING.md's legacy
settings mapping block predates the registry and is a deliberate exception,
out of this migration's scope (see `lib/documented-facts.nix`). The other is
`docs/reference.md`'s LOCKFILE CLASSIFICATION, REGISTRY DISCOVERY SOURCES, and
REGISTRY RESPONSE REWRITES spans: their rows live only in Go, so
`TestReferenceDocs_GeneratedSpans` in `cmd/launcher/internal/driver/bundle`
renders them instead.

To exercise the whole loop end to end against a live repo, run the daemon
(`nix run .#daemon`, or `nix run .#dogfood-bwrap-daemon` for spindrift's own
bwrap harness) rather than hand-running `spindrift dispatch` — see
[`docs/reference.md`](docs/reference.md).

## Where code goes

The engine is nix; the runtime logic is a nix-built Go binary, in the launcher
and in the in-box `box` program; the only bash left is the generated shim that
`exec`s `box`. Respect that split — it is the point of the project.

- **`lib/`** — the nix engine. `mkHarness.nix` (the function Consumers import),
  `flakeModule.nix` (the flake-parts option surface), `env-schema.nix` (the
  **source of truth** for every operator-facing `SPINDRIFT_*` knob, folding in
  those a registry row owns via `row-knobs.nix`; the launcher's env-read
  Source guard, `cmd/launcher/env_read_guard_test.go`, fails if the launcher
  reads an env name that is no schema knob or Box env name, and internal
  non-knob env names sit on that guard's own allow-list),
  `dispatch-kinds/default.nix` (the Dispatch kind descriptor rows — one row
  per kind, each in its own `dispatch-kinds/<name>.nix` file, rendered into
  `cmd/launcher/internal/dispatchkind/kinds_gen.go` by `renderers.nix`'s
  `renderDispatchKindsGo`, guarded by `regen-clean`;
  `mkHarness` and `image.nix` bake each row's `prompts` files),
  `connector-protocol/default.nix` (the Connector protocol described once as
  data — methods, capabilities, limits, result checks and JSON types — rendered
  by its own `render.nix` into `cmd/launcher/internal/connectorprotocol/`'s
  `protocol_gen.go` and `protocol.schema.json`;
  `sdk.nix` binds the SDK's Go spelling, and `render.nix`'s `renderSDK` also
  renders each `sdk/*/protocol_gen.go`; `renderAdmitCases` renders the two
  `admitcases_gen_test.go` files, and `renderAdmitCasesDoc` the
  admit-rule table in `docs/reference.md`),
  `backends/default.nix` (the backend descriptor registry — one row per
  ISSUE_TRACKER/CODE_FORGE backend, each in its own `backends/<name>.nix`
  file; `env-schema.nix`'s tracker/forge choices derive from it),
  `baked-skills.nix` (the registry of skills `box` probes at
  `DRIVER_SKILLS_DIR/<name>/SKILL.md`, skipping human-only skills — one row
  per skill drives every hand-mirrored consumer copy), `labels.nix` (the label registry — one row
  per label family/role, rendered into
  `cmd/launcher/internal/doctor/labelmeta_gen.go` by `renderers.nix`'s
  `renderLabelRegistryGo`), `daemon-events.nix` (the daemon event stream rows,
  rendered by `renderers.nix` into `docs/reference.md`'s event table and
  `cmd/launcher/internal/daemon/eventrows_gen_test.go`, guarded by
  `regen-clean`), `cli-flags.nix` (the non-schema CLI flag table
  the parser, completions and man page all consume), `renderers.nix` (the schema → artifact
  render functions shared by the `regen-clean` check and
  `nix run .#regen`), `release-config.nix` (the release-please settings and
  owner handle that regen renders, with `connectors/`, into
  `.release-please-config.json` and `.github/CODEOWNERS`), and
  `agent-hooks.nix` (the baked claude/opencode/pi Bash
  hook scripts, shebangs pinned to the store bash; shared by the image and the
  opencode-guards fixture). No language-specific tooling belongs here — the core
  is language-agnostic ([ADR 0003](docs/adr/0003-language-agnostic-core.md)).
- **`cmd/launcher/`** — the Go host-side launcher (its own module). Public
  behavior lives at the top level; `internal/` holds the seams — `forge`,
  `outcome`, `runner` (the Runner interface and the runner family Strategy
  registry; each family's constructors live in a sibling subpackage, e.g.
  `runner/oci`, registered by the Bundle, `driver/bundle`),
  `driver` (the Driver interface and registry; shared Driver helpers live in
  sibling subpackages, e.g. `driver/driverkit`; each Driver's own behavior is
  its Connector under `connectors/`),
  `dispatchkind` (the Dispatch kind descriptors; `kinds_gen.go` is generated
  from `lib/dispatch-kinds/default.nix`),
  `connectorprotocol` (the Connector protocol description; `protocol_gen.go`
  and `protocol.schema.json` are generated from `lib/connector-protocol/`, and
  its `schematest` subpackage validates exchanges against the schema and its
  `wiretest` subpackage holds a core struct to the description's wire shape),
  `backend` (the Descriptor registry; `registry_gen.go` is generated from
  `lib/backends/default.nix`), `backendkit` (the Backend Strategy type and
  registry every binary builds and validates adapters through),
  `recordsdigest` (the Records digest Strategy type and registry records-scoped
  Chores render through, [ADR 0070](docs/adr/0070-a-chores-scope-source-is-a-seam-and-records-chores-plug-in-a-digest.md)),
  `hostbundle` (the host-side bundle registering built-in Digests; only the
  butler-sweep binaries import it), `usage`. The
  flag table (`internal/inputdoc/flagtable_gen.go`),
  which also carries each knob's baked-in default (`inputdoc.SchemaFlags[].Dflt`), is
  generated and pinned by a check; don't hand-edit it — neither are
  `registry_gen.go`, `kinds_gen.go`, nor `cliflags_gen.go` (generated from
  `lib/cli-flags.nix` by `renderers.nix`'s `renderCliFlagsGo`).
  Network git commands (clone, fetch, push, `ls-remote`) are built only in
  `internal/gitexec`, by its `Remote` type, which alone bounds the operation
  and kills its process group; `TestNoNetworkGitOutsideGitexec` rejects one
  built anywhere else in the module, and a local-only site sits on that
  guard's `networkAllow` table with its reason.
  Go tests use standard `_test` files alongside the code.
- **`dashboard/`** — the read-only Dashboard web view of the Daemon's status
  file and Events file ([ADR 0060](docs/adr/0060-the-dashboard-is-a-read-only-process-over-the-daemons-published-files.md)).
  Its own Go module (own `go.mod`, stdlib only), kept outside the
  Daemon/launcher filesets so a Dashboard commit never moves the Daemon's
  store path; `nix/dashboard.nix` builds it.
- **`sdk/`** — the Connector Go SDK
  ([ADR 0073](docs/adr/0073-backends-and-drivers-are-trust-no-one-wasm-connectors.md)).
  Its own Go module (`spindrift.dev/sdk`), so Connector authors do not depend
  on core internals. Its protocol constants, wire structs and event vocabulary
  are rendered from `lib/connector-protocol` into each package's
  `protocol_gen.go` (`nix run .#regen`), and core's agreement tests hold
  core's own copies to the same description. Core code the SDK must also carry
  (the driverkit helpers a Connector needs, the forge error-line pattern, the
  fake host's GraphQL query check) is copied by regen from the original: a
  `goCopy` row in `nix/regen-artifacts.nix` writes it as a `*_gen.go` file
  whose header names the original. Never edit a copy by hand; change the
  original, then run `nix run .#regen`. Fixture Connectors live under
  `nix/fixtures/connector-wasm`, except the fixture Driver Connector, which is
  `nix/fixtures/connector` itself.
- **`connectors/`** — shipped Connector subflakes, each its own Go module built
  to a wasip1 reactor by its own `package.nix`. `connectors/claude` is the
  claude Driver's host half (`spindrift.dev/connector/claude`);
  `connectors/opencode` is the opencode Driver's host half, the only opencode
  implementation since its native Strategy was deleted (issue #6877);
  `connectors/github` is the github backend's tracker and forge read paths;
  `connectors/jira` is the jira backend's tracker read and write paths
  (transitions, label edits, label list and create); `connectors/forgejo` is
  the forgejo backend's forge path (branch and PR primitives);
  `connectors/pi` is the pi Driver's host half, the only pi implementation
  since its native Strategy was deleted (issue #6878).
  Each subflake gets `connector-<name>-go-{fmt,vet,test}` and
  `connector-<name>-conformance` from `core.lib.connectorChecks`; core's root
  `checks` carry none of them. A backend Connector named after no core backend
  row gets the same set; its conformance runs the tracker and forge contracts
  for the capabilities it registers, against a scripted backend
  (`connector-checks-generic` pins this over `nix/fixtures`).
- **`agent/`** — `entrypoint.sh`, the generated shim, and the Driver's hook
  scripts. The shim has no logic: `lib/image.nix` renders the preambles ahead
  of one `exec box` line, and `box` (`cmd/launcher/box`) does the rest
  ([ADR 0058](docs/adr/0058-the-box-main-is-a-go-program-above-a-generated-shim.md),
  building on [ADR 0005](docs/adr/0005-nix-computes-generated-bash-executes.md)).
  Keep it that way — reach for nix-generated config or Go over more shell.
- **`nix/`** — `checks/` (the flake-check suite; `checks/default.nix`
  defines `checks`, `checks-inbox`, and `checks-docs`). Adding a check file
  means writing its Check row in `checks/helpers/check-rows.nix`: a
  one-sentence `guards`, a `dependsOn`, and an `attrs` budget, plus the
  file's lane with a reason when it has one (`imageOnly`, `linuxOnly`,
  `docsLane`), so no list in `default.nix` needs editing. The row is all
  it takes to import the file, unless the module takes more than `common`: then
  the row also lists `extraArgs`, and `checks/default.nix` must provide each in
  `extraArgPool`. A Driver author puts
  their Driver's checks in `checks/drivers/<name>.nix`, named after its row
  in `lib/drivers/default.nix`, with a `drivers/<name>` Check row, and
  `checks/drivers.nix` unions it in and
  runs the parity checks over every row — a row with no file fails
  evaluation (issue #5502). A Driver's Go tests live in its Connector and run
  in the Connector's subflake (`connector-<name>-go-test`); each bundled
  (non-core)
  backend row in `lib/backends/default.nix` yields
  `backends-<name>-go-test` over its `internal/forge/<name>` package, while
  the core rows' packages run in the core `launcher-go-test` (or
  `launcher-go-test-fixtures`, if they read the fixture Connectors). Those root
  checks skip the Connector conformance tests: the Connector's subflake
  (`connector-<name>-conformance`) exports
  `SPINDRIFT_BACKEND_CONNECTOR_WASM` and
  `SPINDRIFT_BACKEND_CONNECTOR_ROUTES`, so the backend's tests run the tracker
  and PR forge read contracts against the Connector (jira also runs the
  tracker write contract and the native transition cases). Also here:
  `fixtures.nix` (the
  harness variants the checks build), `regen.nix` (`nix run .#regen`, the
  schema-artifact regenerator), and `regen-goldens.nix` (`nix run
  .#regen-goldens`, which reruns the Go golden test
  `cmd/launcher/internal/promptassembly/golden_integration_test.go` with
  `UPDATE_GOLDENS=1` to overwrite
  `cmd/launcher/internal/promptassembly/testdata/prompt-assembly-golden/`,
  and also reruns the golden tests in `cmd/launcher/stats_test.go`,
  `cmd/launcher/stats_by_test.go`, `cmd/launcher/stats_reverts_test.go`, and
  `cmd/launcher/stats_churn_test.go`
  to overwrite
  `cmd/launcher/testdata/golden/stats*.{txt,jsonl}`, the ecosystem doc test
  `TestReferenceDocs_GeneratedSpans` (in
  `cmd/launcher/internal/driver/bundle`) to rewrite its two spans in
  `docs/reference.md`, and the Driver
  Pass-log corpus test (each Driver's `TestCorpus`) to overwrite the goldens
  under `cmd/launcher/internal/driver/<driver>/testdata/corpus/`, and the
  Digest corpus tests (each records Chore's `TestDigestCorpus` and the
  digestkit's `TestRunReplaysCorpusIntoGoldens`) to overwrite the goldens under
  `cmd/launcher/internal/*/testdata/digest/` and
  `cmd/launcher/internal/digestkit/testdata/corpus/`, and the Ecosystem corpus
  tests (`TestCorpus` in each ecosystem package and
  `cmd/launcher/internal/ecosystemtest`) to overwrite the goldens
  under `cmd/launcher/internal/ecosystem/<ecosystem>/testdata/corpus/` and
  `cmd/launcher/internal/ecosystemtest/testdata/corpus/`, and the Jira
  wiki-markup golden test (`TestToWikiMarkup_Goldens` in
  `connectors/jira`) to overwrite the `.wiki` goldens under
  `connectors/jira/testdata/wikimarkup/` —
  the update-mode counterpart to the `launcher-go-seam-test` check). Add a
  check when you add a guarantee, and write its row.
  Growing the tracked `testdata/` past its budget fails `testdata-budget` until
  the number in `nix/checks/testdata-budget.nix` is raised.
- **`templates/default/`** — the consumer starter (`nix flake init -t`).
  spindrift dogfoods this very template, so changes here are load-bearing.
- **`templates/core-connector/`** — the core-only starter
  (`nix flake init -t github:jordansmall/spindrift#core-connector`): core
  plus the github Connector, with its own regen-generated
  `harness.env.example`.

A few invariants worth calling out:

- **The outcome line is a contract.** A Box's final `SPINDRIFT_OUTCOME issue=…`
  line on stdout is parsed by the launcher (`cmd/launcher/internal/outcome`).
  Keep it well-formed; that package is the authoritative grammar. The
  contract is harness-owned: `lib/mkHarness.nix` appends it to any baked
  `prompt` that omits it, and `box` appends the same
  canonical contract at run time to a rendered issue prompt that omits it —
  covering a runtime `--prompt-dir` override too — so a Consumer
  can't accidentally ship an agent that never emits the line (see
  `docs/reference.md`).
- **Do task work in a dedicated git worktree**, one per task/branch — don't edit
  files on whatever branch happens to be checked out (see [`CLAUDE.md`](CLAUDE.md)).

  ```sh
  git worktree add ../spindrift-<task> -b <branch> origin/main
  ```

- **A baked fragment's anchor line is pinned verbatim across languages.**
  [`templates/default/prompts/fragments/tdd-baked.md`](templates/default/prompts/fragments/tdd-baked.md)
  — currently ``Work test-first: run `/tdd` for each slice.`` — is the source
  of truth; the same bytes recur as the
  `tdd-baked.md` clause entry and the `absent: true` `tdd-unbaked.md` entry in
  `cmd/launcher/internal/promptassembly/clause_contract_integration_test.go` (a
  half-done reword leaves the `absent` entry passing), in the goldens under
  `cmd/launcher/internal/promptassembly/testdata/prompt-assembly-golden/`, and
  in this bullet's own quote.
  The pair's other arm, `tdd-unbaked.md`, pins its own opening line,
  ``Work test-first, one slice at a time. Hard rule:``, separately: the
  clause contract's `Hard rule` entry (a partial pin, reading only those two
  trailing words), `TestTDDUnbakedVocabularyStaysOutOfBakedCells` and its
  `tddUnbakedOnlyMarkers` regex in the same file (some unbaked cell must
  render a case-folded `hard rule`), goldens,
  `nix/checks/tdd-fragment-parity.nix`'s `test-first` and
  `one slice at a time` clauses, and this bullet's own quote. That opening
  is the fragment's only occurrence of each anchor phrase those pins read
  from it.
  `commit-baked.md` and `code-review-baked.md` follow the same idiom with
  their own copies, and a pin may cover only a leading clause — the Go pins
  on that sentence, the `code-review-baked.md` entry and the `absent: true`
  `code-review-unbaked.md` entry, stop before the `${REVIEW_FANOUT_AGENT}`
  interpolation (bar the clause contract's raw-source pin on
  `` agent type `${REVIEW_FANOUT_AGENT}` ``, which
  `nix/checks/code-review-fragment-parity.nix` also reads), while its
  goldens hold the rendered sentence whole. So grep both the whole sentence and its first few
  words before rewording any anchor: it is a coordinated edit, not a one-line
  change.
  `lib/fragments.nix` and [`MIGRATING.md`](MIGRATING.md) are near-misses —
  they name the gate and the fragment **file**, never the phrase.

  The Go literals fail loudly on a reword of the text they hold; the goldens
  do not — the Linux-only `nix run .#regen-goldens` rewrites them (never
  hand-edit), so they catch an unregenerated edit rather than a deliberate
  one. The parity checks under `nix/checks/` mostly constrain an anchor's
  shape, but each also requires it to still name its own skill, and
  `nix/checks/code-review-fragment-parity.nix` pins the
  `spawning ... as agent type` clause and the exact placeholder spelling
  (issue #3447). The Clause contract table's `commit-unbaked.md` entries
  (`clauseContracts` in
  `cmd/launcher/internal/promptassembly/clause_contract_integration_test.go`,
  issue #3478) are the
  model if that gap, or the prose copies no test reads at all, ever needs
  closing.

## Decisions & the public contract

Architectural decisions that would otherwise live only in a PR description get an
ADR under [`docs/adr/`](docs/adr/), numbered `NNNN-slug.md`, one above the highest
number already there. A change to a seam — a new Issue Tracker or Code Forge
adapter, a new Driver, a new runner — should reference or add an ADR.

An ADR is a decided record, so how you amend one depends on what changed:

- **Prose that only catches up to shipped detail** — a path, a name, a
  mechanism that landed as decided — is edited in place with no marker. It
  does not change the decision, so it does not rewrite the record.
- **Shipped behaviour that diverges from the decision** gets an inline marker
  at the point of divergence: an italic *Amended by issue #NNNN:* lead-in
  paragraph, a parenthetical (Amended by issue #NNNN: …), or a mid-sentence
  "amended by issue #NNNN". Any of these spellings is fine; naming the
  landing PR (`, landed in PR #NNNN`) is optional.
- **A substantive new decision layered on top** gets an appended
  `## Amendment (issue #NNNN): <title>` section.
- **A later ADR that changes one aspect** — a default, say — while the
  earlier ADR's mechanism stands gets a `> **Amended by [ADR NNNN](…):** …`
  header note on the earlier ADR.
- **A reversal** gets a new superseding ADR, never an in-place rewrite (ADR
  0007), and the old ADR gains a `> **Superseded by [ADR NNNN](…).**` header
  note — `Superseded in part by` when the new ADR replaces the mechanism of
  only part of the old one. Older notes (ADRs 0005, 0018) vary in spelling.
  A single superseded consequence can instead be marked inline, as a
  parenthetical (Superseded by ADR NNNN: …).

Some surfaces are a **versioned contract**: CLI verbs and flags, the flake option
surface, `SPINDRIFT_*` variable names, and the label lifecycle names. Breaking
any of them needs a `feat!:`/`fix!:` commit and a note in
[`MIGRATING.md`](MIGRATING.md). See [`VERSIONING.md`](VERSIONING.md) for the full
contract and the pre-1.0 policy. Everything under `internal/`, prompt wording,
and log formatting is free to change.

## Commits & releases

Commits follow [Conventional Commits v1.0.0](https://www.conventionalcommits.org/)
with hard-wrapped bodies — the type prefix isn't cosmetic: `CHANGELOG.md` and the
version bump are generated from it by
[release-please](https://github.com/googleapis/release-please), and the
type→section map lives in `lib/release-config.nix`'s `changelog-sections` list;
`nix run .#regen` renders it into the release-please config and VERSIONING.md's
table. Use `security` for fixes with a security dimension so they surface in
the notes. Cutting a release is a single human gate: merge the release PR
release-please opens; it tags and publishes once the merged PR's notes pass
the check below. Don't hand-tag or `gh release create`.

On every push to main a workflow escapes tag-like text in the release notes and
checks that they name every component the manifest bumps; on a mismatch it
keeps one comment on the release PR, edited in place and marked resolved once
the notes match. Don't merge while it reports a mismatch. Without a commit
override, the next push to main overwrites a hand edit, so edit after the last
change meant for the release. A human edit to the PR body re-runs the check,
but an edit to an overflow `release-notes.md` does not, so re-read that file by
hand. The merged release PR is checked again before release-please tags it; on
a mismatch or a failed run nothing is released until the notes are fixed and
the Release Please workflow is re-run.
[VERSIONING.md](VERSIONING.md#cutting-a-release) lists the windows that remain.

For a fix that survives regeneration, put a `BEGIN_COMMIT_OVERRIDE` ...
`END_COMMIT_OVERRIDE` block holding the corrected conventional commit in the
description of the merged PR whose commit produced the bad text, not the
release PR. Editing that description re-runs neither Release Please nor the
check, so still hand-edit the notes to clear the mismatch. With the block in
place that edit can be made now: from the next push to main on, regeneration
produces the corrected text from the block. The block replaces the whole commit
message, type and footers included, so it can change the version bump, but not
which component the commit counts toward. Use it only on a squash-merged PR:
every commit of a rebase or merge-commit merge takes the PR's description, so
each would repeat the block.

## Adding a Connector

A Connector is a subflake under `connectors/<name>/` that adds backend or
Driver rows from outside core; its shape is in
[Connector subflake shape](docs/reference.md#connector-subflake-shape). To
start a tracker, forge or Driver Connector from a generated, already-green
scaffold, follow
[Authoring a Connector](docs/reference.md#authoring-a-connector). It
releases and is owned separately from core, so wire these besides the code:

1. A release-please package and an owner: run `nix run .#regen`. It writes
   `"connectors/<name>": { "component": "<name>" }` into
   `.release-please-config.json` (the `component` gives the Connector its own
   `<name>-v…` tag series, not the root's bare `v…`) and a
   `/connectors/<name>/` line into `.github/CODEOWNERS`. Never hand-edit either
   file.
2. A starting version: add `"connectors/<name>": "0.1.0"` to
   `.release-please-manifest.json`. release-please owns that file, so regen
   does not write it.
3. A flake entry: add the directory to the list in `nix/connector-dirs.nix` so
   the root plain-imports its entry point. `nix/connector-fragments.nix` finds
   a Connector's prompt fragment folder through the same list.
4. A conformance suite: set the subflake's `checks` to a
   `core.lib.connectorChecks` call, which returns the per-system output, so
   CI's `connector` lane runs it. The `connector-checks-parity` check names any
   Connector without one.

The root package's `exclude-paths` keeps a commit that touches only
`connectors/` out of a core release. The `regen-clean` check fails when the
generated config or CODEOWNERS is stale; the `connector-ownership` check names a
Connector missing its manifest version, or a `connectors/<name>/` directory
that `nix/connector-dirs.nix` does not list.

## Reporting security issues

See [SECURITY.md](SECURITY.md) — please report privately, not in a public issue.
