# A Source guard never runs in the evaluator

Status: proposed

Builds on [ADR 0077](0077-tests-carry-a-stated-purpose-and-a-counterweight.md)

## Context

An assertion made while Nix evaluates is never cached. Every gate pass
re-proves it, whether or not anything it reads changed. A build step is cached
on its inputs, and a Go test re-runs only with the Go it tests.

On 2026-12-24 a full evaluation of the 859 inbox checks took 86 s of CPU. One
check, `launcher-env-coverage`, took 24.6 s of that: it read every non-test Go
file under `cmd/launcher` (683 files, 5 MB) into one string and ran three
regular expressions over it. Four more checks that scan Go, workflow, Nix or
Markdown text took about 10 s between them. Removing the one check cut the
gate with nothing to rebuild from 56 s to 44 s.

The regular expressions were also an approximation of Go. The check's own
comment listed what it could not resolve, and an env read whose name was not a
literal or a simple binding was never seen at all.

CI's eval profiler was already in place and did not stop this. ADR 0077 keeps
evaluation statistics reviewed and never gated, and this decision leaves that
alone.

## Decision

1. **A Source guard never reads repo source text in the evaluator.** A guard
   over Go source is a Go test in the package that owns the source, reading it
   through the Go toolchain's own parser. A guard over anything else (YAML,
   shell, Nix, Markdown) is a build step that takes the files it reads as
   inputs, with any names it needs passed in from Nix.
2. **A guard over non-Go text stays out of the launcher's Go test run.** Its
   inputs would otherwise re-run the whole Go suite on every Nix or workflow
   edit.
3. **The rule binds new checks and the five that prompted it.** A check that
   reads one or two small files to compare them is left where it is; ADR
   0077's decision 4 removes those by rendering the second copy.
4. **CI's summary names the five checks that cost the most to evaluate**, on
   every pull request. It is reported and never fails the run.

## Considered Options

- **Port the regular expressions to a build step unchanged.** Rejected for Go
  source: it keeps the eval saving but carries the approximation with it. It
  is the right shape for text no toolchain parses.
- **A structural guard that fails when a check file both lists a directory
  tree and reads files.** Rejected: it guards a proxy for the property, and it
  is itself a scan of check source.
- **A budget on evaluation time or function calls per check.** Rejected: ADR
  0077's decision 2 gates deterministic counts only, and these vary by
  evaluator and machine.

## Consequences

A guard over Go source can only fail where the Go tests run, so it no longer
fails a gate pass that touched no Go. The allow-list a guard carries moves
with it, out of Nix and into the test's package.
