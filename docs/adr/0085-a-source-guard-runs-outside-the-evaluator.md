# A Source guard runs outside the evaluator

Status: proposed

Builds on [ADR 0077](0077-tests-carry-a-stated-purpose-and-a-counterweight.md)
(its Prune rules, and decision 2's refusal to gate evaluation cost).

## Context

An assertion made while Nix evaluates is never cached. The gate re-proves
every one of its checks on each run, even when nothing a check read has
changed, so a pass with nothing to rebuild still costs about 47 s. A full
single-threaded evaluation spends 86 s of CPU, and one check,
`launcher-env-coverage`, takes 24.6 s of it: it reads every non-test Go file
under the launcher (683 files, 5 MB) into one string and runs three regular
expressions over it. Removing it alone cut the gate by 12 s. Four more checks
that scan Go, workflow, Nix or Markdown text cost about 10 s between them.

The largest scan also proves less than it claims. Regular expressions
approximate Go, and an env read whose name is neither a literal nor a simple
binding (about 25 calls in about 15 functions) has never been seen by it.

These checks share a shape: each asserts a structural property of the repo's
own source text. The same assertion run as a Go test, or as a build step over
the files it reads, is cached and is not re-run until an input changes.

## Decision

1. **A Source guard never reads repo source text in the evaluator.** A Source
   guard is a check of a structural property of the repo's own source text.
   Over Go source it is a Go test in the owning package, reading through the
   Go toolchain's parser. Over anything else it is a build step that takes the
   files it reads as inputs, with any names it needs passed in from Nix.

2. **A guard over non-Go text stays out of the launcher's Go test run.** That
   run's inputs would otherwise grow to include Nix and workflow files, and
   every edit to one would re-run the launcher's tests.

3. **The rule binds new checks and five named ones.** The launcher env guard
   becomes a Go test, under a total rule: every env read names a compile-time
   constant checked against the known names, or sits in a function listed as a
   dynamic read site with a reason. Passing the env reader as a function value
   counts as a dynamic read site. An env read here means a call to os.Getenv,
   os.LookupEnv or a getenv reader; an os.Environ snapshot, which mostly hands
   the whole environment to a child, is outside the rule. The workflow knob-env
   guard becomes a build step over workflow and action files. The event stream
   guard becomes a Go guard for the struct and its emit sites. The backend name
   guard over Nix and script source becomes a build step, and its Go twin is
   unchanged. The dispatch label guard becomes a build step; workflow files
   are not generated, because an agent's push touching them is refused without
   the Workflows permission, and CONTRIBUTING.md already reserves parity checks
   for copies regen must not write. A check that reads one or two small files
   stays where it is.

4. **Tests.** A Source guard over Go is tested at `go test` in the owning
   package, with one table of rejected inputs proving it can fail. A guard
   over other text is tested by building its own derivation, with one such
   table. Each migrated guard is shown to fail on the violations its
   predecessor caught before the predecessor is deleted, in the same pull
   request.

5. **Holding the rule.** It is a prune rule in CONTRIBUTING.md, enforced by
   the review's Standards axis like the others. CI's eval summary lists the
   five costliest checks on every pull request. That list is reported and
   never gates.

## Considered Options

- **A budget on evaluation time or function calls.** Rejected: ADR 0077
  decision 2 keeps evaluation statistics reviewed, since they vary by
  evaluator and machine. The summary names the costliest checks instead.
- **A structural guard that fails a check reading source in the evaluator.**
  Rejected: it would itself scan source text in the evaluator, and the prune
  rule and the review already carry the others.
- **Generate the workflow files so the label guard is not needed.**
  Rejected: an agent's push touching a workflow file is refused without the
  Workflows permission.

## Consequences

- The gate's fixed cost falls by the five checks' evaluation time, and each
  guard re-runs only when a file it reads changes.
- The launcher env guard reads Go through Go's own parser, so it sees the
  env reads the regular expressions missed, and the dynamic read sites are
  now listed with reasons.
- A new Source guard costs a Go test or a derivation with its inputs listed,
  instead of one expression in a checkset file.
- A check that reads one or two small files stays an evaluation-time check,
  so the rule does not start a rewrite of files that would save nothing.
