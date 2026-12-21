# The one-issue run is a Published surface

Status: proposed

Amends [ADR 0053](0053-child-run-records-cross-the-seam-over-a-private-report-pipe.md)
(its premise that the Daemon and the child share a source tree) and
[ADR 0074](0074-published-surfaces-carry-a-schema-integer-and-a-producer-written-fixture.md)
(§1's table and §7's list of internal surfaces). While ADR 0074 is still
proposed, accepting this ADR carries the part of it that moves the report
pipe with it.

## Context

The Daemon runs `spindrift dispatch` for one issue as a child and reads
what the child writes on the report pipe (`SPINDRIFT_REPORT_FD`): `box`,
`settled`, `not_due`, `model`, `ci_wait` and `image_build` records, one
JSON line each. ADR 0053 made that pipe the only path from child to Daemon
and kept it internal, on the reasoning that the two sides are built from
one source tree, so the contract between them changes atomically and a
child is never newer than the Daemon that started it. ADR 0063 already
weakened that for an in-place restart, where an inherited child can be
older than the Daemon reading it. ADR 0074 then listed the pipe among the
internal surfaces, free to change without notice.

Parent issue #8403 puts a second reader on the pipe: an outside program,
Katabatic, builds a Consumer's Harness and drives its launcher, running
`spindrift dispatch` for one issue as a child and reading the report pipe
and the exit code. That caller is built, versioned and released separately
from the child it starts. Its child can be newer or older than its reader,
and nothing in the pipe says which. "Same source tree" no longer holds, so
neither does the freedom to reshape a record.

The pipe is also the right thing to publish. It already carries the facts
an outside driver needs: the claim, the Pass log of each Box, the model, the
CI wait and the outcome. It is line-oriented, bounded, and tolerant of
unknown records on the Daemon's side.

## Decision

1. **The one-issue run is a Published surface.** For an outside caller, a
   dispatch child's report pipe and its exit code are data spindrift writes
   for a reader outside its process tree, under ADR 0074's rules. The
   dispatch exit-code table is part of the surface; the CLI-verbs row of
   VERSIONING.md already versions it, and this adds the pipe beside it.

2. **A `v` on every record.** Each line carries `"v":1`, first. The marker
   is a plain integer, independent of every other surface's, and bumps only
   under ADR 0074 §3: a rename, a removal, a type change or a changed
   meaning of an existing field or record type. Adding a field or a record
   type never bumps it. The Daemon's reader ignores `v` today, as it
   ignores any field it does not know; the writer stamps the current version
   only.

3. **The record types stand as they are.** `box` (with its phases
   `initial`, `fix-pass-N`, `conflict-resolve` and `recover`), `settled`,
   `not_due`, `model`, `ci_wait` and `image_build` become the contract
   unchanged, including their field names. Their meaning is part of it:
   the first `box` record is the claim, and for a recover run the `box`
   record with phase `recover` is the claim, since a recover run starts no
   Box; `box` repeats on a retry (the same record, re-sent unchanged), a fix
   pass and a conflict-resolve (each with its own `phase` and `pass_log`),
   always with the same `record_id`, and a repeat is a later Box of the same
   Dispatch, never a second claim; `settled` is the outcome.

4. **Readers tolerate additions.** A reader ignores fields and record types
   it does not know, and a reader meeting a `v` newer than any it was built
   for must not interpret the record (ADR 0074 §4). The Daemon is exempt
   because its children run its own build, so their `v` is never newer than
   it.

5. **The hand-down is published.** An outside caller opens a pipe, passes
   its write end to the child as an inherited descriptor, and names that
   descriptor's number in `SPINDRIFT_REPORT_FD`. The child accepts only a
   pipe (`fstat`) and otherwise writes one line to stderr and reports
   nothing, as it does with the variable unset. The variable's name and
   these rules are versioned; close-on-exec and the Daemon's fd 3 wiring are
   not.

6. **One line is at most 4096 bytes, newline included.** That is
   `report.MaxLine`. The writer clips `note`, the only unbounded field, to
   fit, ending a cut reason with `…`; a reader never has to buffer more.

7. **A producer-written fixture.**
   `dashboard/testdata/report-pipe/records.jsonl` is written by the report
   package's own writer, one line of every shape it can produce, and a test
   fails if a record type is missing from it. The Daemon's tests read it
   back through the real parser. (Amended by issue #8459: a record the
   Daemon's parser drops, `limit_wait`, lives instead in
   `daemon-ignored.jsonl` beside it, and the missing-type test reads both
   files.) It moves to the top-level `contracts/` directory with the other
   fixtures when ADR 0074 §5 lands.

8. **A bump is a breaking change**, with ADR 0074 §6's cost: the `!` marker,
   a minor release while pre-1.0, and a MIGRATING.md entry.

## Considered Options

- **Keep the pipe internal and let Katabatic parse it unversioned.**
  Rejected: it would turn every internal edit of a record into a silent
  break for a reader released on its own schedule, and the reader could
  not tell a changed shape from a corrupt line.
- **A handshake or header line carrying the version.** Rejected: the Daemon
  and any outside reader are already line-oriented and stateless per line,
  a header would need ordering and state across lines, and the Events file
  already carries `v` on each one. A per-line marker also survives a
  reader attaching late or a restart inheriting the pipe mid-run.
- **A new, stats-like surface** (a `spindrift dispatch --json` summary at
  exit) in place of the pipe. Rejected: it reports only after the run, so
  the caller would lose the claim and the Pass log while the child runs, and
  it would be a second description of facts the pipe already carries.
- **Redesign the record shapes first.** Rejected for now: the existing
  types carry what the caller needs, and publishing them as they stand costs
  one additive field. A later change that wants a different shape takes a
  bump.

## Consequences

- Every report-pipe record gains `"v":1`; the Daemon's reader is unchanged,
  so a child and a Daemon on either side of this change still read each
  other.
- ADR 0053's atomic-change assumption is replaced for the record shape by
  the version rule. The hand-down (`SPINDRIFT_REPORT_FD` naming an
  inherited pipe descriptor, the pipe-only `fstat` check) is part of the
  published contract, since an outside caller can reach the pipe no other
  way; only the child's close-on-exec handling and the Daemon's own wiring
  stay internal.
- `docs/reference.md` states the contract under the Daemon's Event stream,
  and VERSIONING.md lists the report pipe in its Public contract table.
- The pipe stops being among the surfaces ADR 0074 leaves free to change
  without notice. Its remaining internal neighbours do not move: the
  Outcome line, the Pass log and Child log, the Launcher input document.
