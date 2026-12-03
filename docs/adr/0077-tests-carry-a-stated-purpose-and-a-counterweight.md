# Tests carry a stated purpose and a counterweight

Status: accepted (specs #7738–#7742 implement it; not yet landed)

## Context

spindrift's tests only grow. On 2026-12-01 Go tests stood at about 2.5 lines
per line of code and the Nix checkset at about 1.7 lines per line of `lib/`.
84% of feature, fix and refactor commits added test lines, and 8% of
test-touching commits net-removed any. Every large deletion was a feature
removal (the Console, the native adapters, parallel slice dispatch).

Nothing pushed back. The review prompt blocks on untested new logic, and no
prompt, check or document said when a test should not be written or should be
deleted. Issue #7721 cut the checkset's evaluation cost, but without a
counterweight whatever it removed would regrow.

## Decision

1. **A Check row per file of Nix checks.** It states what the file guards and
   who depends on that, says where it runs, and carries a budget of checks.
   The checkset's imports and lane sets derive from the rows.
2. **A ratchet on two counts only:** checks per file, and total testdata
   bytes. Exceeding one fails the build until the committed number is raised.
   Both are deterministic. Evaluation statistics stay reviewed and never gated
   (issue #5863); that rule was about measurements that vary by evaluator and
   machine, not about budgets in general.
3. **Prune rules in CONTRIBUTING.md**, enforced by the review's Standards axis
   for a Box working spindrift. The default review prompt is unchanged, so a
   Consumer's reviews are unaffected. Untested new logic still blocks.
4. **One list of generated artifacts** read by both `nix run .#regen` and a
   single drift check. A fact needed twice is rendered, not copied by hand and
   guarded by a parity check.
5. **The Clause contract table is the only place a prompt phrase is pinned.**
   Goldens prove selection for every cell and rendering for a chosen few.
6. **A removed-surface row expires** six minor releases after the removal.
   Expired rows are reported in CI's summary, not failed, because the version
   changes only in the release PR.
7. **Existing redundancy is removed as one campaign**, not by a standing Butler
   Chore.

## Considered Options

- **A gate on the Go test-to-code ratio.** Rejected: the ratio is noisy and
  would punish the packages where behaviour is densest. It is printed per
  package in CI's summary instead.
- **Prune rules in the default review prompt.** Deferred: it changes every
  Consumer's reviews and the prompt the tuning measurements are calibrated
  against. The two generic rules move there only if dogfood runs show the
  CONTRIBUTING.md route works.
- **A `tests` Butler Chore.** Rejected: a finding that proposes deleting a test
  is the kind that most needs a human to re-verify, and the ratchet already
  makes regrowth in the checkset a visible diff line.
- **Restructuring the guard hook tests.** Rejected: the hook list is already
  one table and every Driver bridge runs the same baked scripts, so the logic
  is tested once. The few repeated cases are not worth an agent trimming a
  security suite by judgment.
- **One rules table, or an external lint tool, for the structural source
  rules.** Rejected for now: each rule guards a seam an ADR decided, the files
  change rarely, and rules that scan Nix or doc text would not fit. Only the
  kind-axis guard, which pinned exact source lines and counts, is rewritten.
  Revisit if structural rules start arriving faster.
- **Rewriting Settle's in-package tests against its interface.** Rejected: a
  sample found most assert real behaviour, so a rewrite removes nothing. They
  are rewritten only alongside a future reshaping of Settle. The runners' twin
  tests stay under ADR 0069's amendment.
- **A shared helper for inline shell fakes.** Rejected: wide churn across
  stable files for no change in what is guarded.
- **A name filter on CI's runner integration step.** Rejected: it re-runs unit
  tests harmlessly, and a filter is a new way to skip a test by accident.

## Consequences

Adding checks to a file, or testdata to the tree, sometimes needs a one-line
budget change that a reviewer will ask about. A removed setting stops failing
with a named replacement six minor releases on; MIGRATING.md remains the
written path for a Consumer upgrading across more than that.

## Amendment (issue #7895): a fake's knobs and plumbing keep their own tests

The prune rule against a test of a fake (Decision 3's CONTRIBUTING.md rules)
has an exception. A fake's own scripting knobs and plumbing, the parts with no
real counterpart a contract could state, may keep their own tests. The Daemon
test double (`cmd/launcher/internal/daemon/double_test.go`: a scripted runner
plus a test clock) is the motivating case. Its 24 tests pin knobs the real host
runner lacks, the pool and loop tests rely on those knobs, and no Runner
contract exists that could hold them.

The forge fake's kept groups are further examples: the interface-view
implements and hides checks, the Connector-crossing plumbing, scripted-error
identity, and landing-containment scripting.

The exception covers knobs and plumbing only. Anything the real adapter also
does is the fake's behaviour, and it belongs in the contract suite, never in a
test of the fake.
