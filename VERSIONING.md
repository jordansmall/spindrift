# Versioning

spindrift uses [Semantic Versioning 2.0.0](https://semver.org/). Releases are
managed by [release-please](https://github.com/googleapis/release-please) in
manifest mode, driven by the [Conventional Commits](https://www.conventionalcommits.org/)
already in use on this repository. The authoritative version is the root entry in
`.release-please-manifest.json`; Nix reads that value to stamp the
`buildGoModule` derivations in `lib/harness-core.nix` and `lib/mkHarness.nix`.

## Public contract

The following surfaces are part of the versioned contract. Breaking changes here
require a version bump per the policy below.

| Surface | What is versioned |
|---|---|
| **CLI verbs** | `spindrift dispatch`, `spindrift build`, `spindrift preview`, `spindrift doctor`, `spindrift demand`, `spindrift late-merges` — verb names, flag names, exit codes |
| **Report pipe** | The records a `spindrift dispatch` child writes on `SPINDRIFT_REPORT_FD` (ADR 0084), and the hand-down itself (the variable name `SPINDRIFT_REPORT_FD`, and its rule that it names an inherited pipe descriptor): record types `box`, `settled`, `not_due`, `model`, `ci_wait`, `image_build` and `limit_wait` with their fields; the `v` marker on every line (an integer, currently 1, bumped only on a rename, removal, type change or changed meaning, never on an added field or record type); the 4096-byte line limit; and the fixtures `dashboard/testdata/report-pipe/records.jsonl` and `dashboard/testdata/report-pipe/daemon-ignored.jsonl`. Readers ignore fields and record types they do not know. The dispatch exit codes (see **CLI verbs**) are part of this surface |
| **Demand record** | The one JSON object `spindrift demand` prints on stdout (ADR 0074): its field names, types and meaning, marked by the integer `v`, which bumps only on a rename, removal, type change or changed meaning (additions never bump; readers ignore unknown fields). Fixture: `contracts/demand/records.jsonl` |
| **Runtime-only result** | The one JSON document `spindrift doctor --runtime-only` prints on stdout: its field names, types and meaning, the five `outcome` values (`pass`, `fail`, `advisory`, `pending`, `unsupported`), and the integer `v`, which bumps only on a rename, removal, type change or changed meaning (additions never bump; readers ignore unknown fields). Its exit codes, 0 (`exitcode.RuntimeCheckPassed`) and 1 (`exitcode.RuntimeCheckFailed`), are part of this surface. Fixture: `contracts/doctor-runtime-only/records.jsonl` |
| **Flake options** | `perSystem.spindrift.*` and all named parameters of `mkHarness`, including `hostNixpkgs` |
| **Lib exports** | `spindrift.lib.mkHarness` (the function itself, not its `internals`-scoped return-value fields — see the `mkHarness` return-value carve-out below) and `spindrift.lib.rosterLib` (issue #2560), whose `{ normalizeRoster; dropOptedOut; defaultRoster; }` return value carries no `internals` field and is versioned in full; and `spindrift.lib.unhonouredSettings` (issue #8445), per runner family `{ settings; networkModes; }`, where unhonoured means spindrift renders the setting with no effect on that family while mkHarness's argument validation still applies (a raw network knob paired with `network.mode` still throws) — the shape and setting identifiers are versioned (a `defaults.<key>` entry names an env-schema key, a row knob set through mkHarness's `defaults` argument; a bare entry names an mkHarness argument), the list contents are not (an entry added is not breaking, and one removed because spindrift now honours the setting is a fix); and `spindrift.lib.credentialNames` (issue #8443), whose `{ driver = { credentials; envFiles; envMerges; }; backends; }` return value is versioned in full |
| **Harness-arguments output** | `legacyPackages.<system>.spindriftHarnessArguments` of the flake module: the attribute path and its four keys, `spindriftVersion` (the release manifest version), `defaultDriver` (a Driver name, never null), `drivers.<name>` (the `mkHarness` argument set for that Driver) and `injected` (a sorted list of attribute paths spindrift supplied rather than the Consumer) |
| **`env-schema.nix` variable names** | Every `SPINDRIFT_*` environment variable name listed in `lib/env-schema.nix`, and `SPINDRIFT_SKIP_LATE_MERGE_SWEEP` (the plain variable, outside the schema, that skips a dispatch run's end-of-run late-merge sweep): its name and its meaning of the value `1` |
| **Label lifecycle names** | Triage: `ready-for-agent`, `agent-in-progress`, `agent-complete`, `agent-failed`. Research: `agent-research`, `agent-research-in-progress`, `agent-research-recommend`, `agent-research-reject`, `agent-research-unclear`, `agent-research-failed`. Priority: `agent-priority-critical`, `agent-priority-high`, `agent-priority-low`. Ambiguous-spec: `agent-ambiguous-spec`. |

"Flake options" covers `mkHarness`'s named *parameters* only, not the shape of
its return value beyond `{ image, spindrift, boxRecipes, packages, apps }`: the
`internals` attrset (every check-only output) is excluded, mirroring the
`cmd/launcher/internal/*` carve-out below.

"Label lifecycle names" excludes `agent-trigger`: it's an internal
CI-dispatch-workflow label the `agent-dispatch.yml` workflow swaps away the
moment it claims an issue, not a durable state like the four triage names
above.

Everything else is internal and may change without a version bump:
`cmd/launcher/internal/*`, prompt wording (the whole prompt template — see
below), log formatting, image layer layout, and any unexported Nix helpers.

### Prompt templates are internal, but owe a migration note

"Prompt wording" covers the whole prompt template, not just its prose. The
template variable names an override prompt substitutes (`${TDD_BAKED_STEP}`,
`${COMMIT_BAKED_STEP}`, ...) and the `fragments/*.md` paths it copies or
references are internal on the same terms: renaming or removing either breaks
an override prompt directory supplied via `--prompt-dir` /
`SPINDRIFT_PROMPT_DIR` / `perSystem.spindrift.agents.promptDir`, and that is
still not a breaking change under this policy. The versioned surface is the
option that points at a prompt directory, not the template that directory
overrides — overriding the prompt is opting into an internal surface.
Such a commit takes no `!` marker and no `BREAKING CHANGE:` footer.

What it does owe is a migration note: a commit that renames or removes a
template variable or a fragment file adds a "What breaks in an override prompt
directory" entry to MIGRATING.md naming the replacement. Issues #3219 and #3222
set that precedent; this makes it the rule.

A variable may be deprecated before it is removed: it keeps rendering for its
own backend or gate, and prompt assembly warns at build time (`mkHarness`
eval) and at run time, naming the replacement and pointing at MIGRATING.md.
A deprecated variable is removed no earlier than the minor release after the
one that deprecated it, and its MIGRATING.md entry says which releases those
are.

## Pre-1.0 policy

spindrift is pre-1.0. While the major version is `0`:

- A **MINOR** bump (`0.y` → `0.y+1`) **may break** the public contract.
  `feat!:` and `fix!:` commits (breaking-change footer) trigger a minor bump,
  not a major one (`bump-minor-pre-major: true`).
- A **PATCH** bump (`0.y.z` → `0.y.z+1`) is **fixes only** — no contract
  changes. `fix:` commits trigger a patch bump; `feat:` commits also land as
  patch while pre-major (`bump-patch-for-minor-pre-major: true`).

The first `1.0.0` release freezes the contract under full semver guarantees.

## Breaking series and a shared working directory

A **breaking series** is the run of releases that may not break the public
contract against each other: pre-1.0, the releases sharing a minor (`0.39.0`,
`0.39.1`, ...); from 1.0, the releases sharing a major.

Within one breaking series, builds can share a working directory (`.spindrift/`
under one root):

- A launcher can finish a dispatch beside a newer build running in the same
  directory.
- A newer build reads what an older build wrote there: Pass logs, claim
  markers, the outbox, per-issue locks, late-merge state, and bwrap snapshots.

Pass log contents stay internal under [ADR
0074](docs/adr/0074-published-surfaces-carry-a-schema-integer-and-a-producer-written-fixture.md);
the promise is between builds in a series, not to outside readers of those
files. A seam test in `cmd/launcher` that runs two builds in one directory
backs part of it: the claim, lock, demand and late-merge path. It runs under
podman, so bwrap snapshots are not exercised.

The Dispatch Record store is outside the promise. An older build that meets a
newer store schema refuses to open it. For a work dispatch, that refusal only
fails its end-of-run sweep, which is already a warning. Set
[`SPINDRIFT_SKIP_LATE_MERGE_SWEEP=1`](docs/reference.md#reconcile-late-merges-and-closing-a-local-issue)
on the older build to skip the sweep, and sweep from the newer build with
`spindrift late-merges`. A butler Chore that reads Records fails outright, and
the skip does not help it, so run the butler from the newer build.

Across breaking series nothing is promised: run everything on one root from the
same build, unless the release notes say otherwise.

A breaking release's notes (`RELEASE_NOTES.md`) state whether its working
directory can be shared with the previous series.

## Cutting a release

Release-please opens a release PR whenever qualifying commits land on `main`.
That PR updates `CHANGELOG.md` and `.release-please-manifest.json`. Merging it
is the human gate — on merge, release-please tags `vX.Y.Z` and creates the
GitHub Release automatically. No manual tag or `gh release create` is needed.

The Release Please job also rewrites any `<word>` placeholder in the release PR
body to `{word}`, because release-please reads the body as HTML at release time
and drops every section after an unclosed tag. It then checks that the notes
list every component the PR bumps, twice: on the open release PR after each
update, and on the merged release PR before release-please cuts the release.
Merging is still the human gate. If the merged PR's notes fail the check, the
job stops before tagging and comments on the PR; fix the notes and re-run the
Release Please workflow to cut the release. Runs for pushes to `main` are
queued, never overlapped (edit-triggered runs are not), so a merge between one
run's merged-PR check and its release still releases notes an earlier run
already rewrote and checked. A failure in `npm ci` or in a check step leaves or
updates a single comment on the PR that links the run; any other failure (the
merged-PR lookup, either checkout, or the action) shows only as a red run on
`main`. When the notes outgrow the PR body, release-please moves them to
`release-notes.md` on the PR's `--release-notes` branch, and the job rewrites
and checks that file instead.

Some windows remain:

- A human can merge a release PR whose check comment already says it failed.
- A run that fails in the release-please action, or in the checkout after it,
  leaves the action's raw body on the open PR with no comment; a merge landing
  between the next run's merged-PR lookup and its action releases that body.
- A human edit to a merged release PR's body that lands between a push run's
  merged-PR check and its action is released unchecked; the edit's own run
  checks it, but too late.
- Edit-triggered runs are not queued with push runs, so an edit run that reads
  the body just before a push run's action regenerates it can save the older
  rewritten notes over the new ones; the component check still catches a
  changed component set.

Consumers upgrade by moving their flake input to the new tag:

```
github:jordansmall/spindrift/v0.2.0
```

## What lands in the CHANGELOG

`CHANGELOG.md` is generated from the [Conventional Commits](https://www.conventionalcommits.org/)
on `main`. The `changelog-sections` map in `.release-please-config.json` is
explicit rather than relying on release-please's defaults — the defaults hide
`security` and every type below `perf`, which would drop most of spindrift's
history from the notes. Every type spindrift uses gets its own heading:

<!-- BEGIN GENERATED CHANGELOG SECTIONS -- nix run .#regen -- DO NOT EDIT -->
| Commit type | CHANGELOG section |
|---|---|
| `feat` | Features |
| `fix` | Bug Fixes |
| `perf` | Performance Improvements |
| `security` | Security |
| `revert` | Reverts |
| `docs` | Documentation |
| `refactor` | Code Refactoring |
| `test` | Tests |
| `build` | Build System |
| `ci` | Continuous Integration |
| `chore` | Miscellaneous Chores |
| `style` | Styles |
| `deps` | Dependencies |
<!-- END GENERATED CHANGELOG SECTIONS -->

Sections render in this order. Nothing is hidden — the changelog is a full
record, not a curated highlight reel. This is independent of version bumping:
which type triggers a MINOR vs PATCH bump is governed by the [pre-1.0
policy](#pre-10-policy) above, not by where the commit appears here.

Heading levels distinguish releases from sections: `##` always marks a
release (`## [x.y.z](...)`), `###` always marks one of the sections above
(`### Features`, `### Bug Fixes`, ...). A `###` heading is never a release,
even one that happens to read `[Unreleased]`.

The table is rendered by `nix run .#regen` from the `changelog-sections` list in
`lib/release-config.nix`, which also writes `.release-please-config.json`. Edit
the list there and run `nix run .#regen`; the regen drift check fails when
either the config or this table is stale.
