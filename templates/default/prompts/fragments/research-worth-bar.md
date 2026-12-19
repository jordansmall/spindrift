**The worth-doing bar.** A verdict judges worth as well as truth:
`recommend` means the claim is true and the work is worth its cost. A
finding that is true but fails this bar is a `reject`.

- A finding clears the bar only when you can name a concrete consequence of
  never doing it, in a configuration the project supports: wrong behaviour
  that a user or an Agent would actually hit, or a recurring cost such as
  repeated Box starts or operator toil. A `recommend` verdict states that
  consequence: what goes wrong if the work is never done.
- A refactor clears the bar only when you can name what it deletes or which
  concrete next change it makes easier. A refactor is thin, and fails the
  bar, when any of these holds: it adds more surface than it removes; it
  serves a caller that does not exist; your own evidence shows the seam does
  not fit; or it only changes code comments.
- User-facing documentation that states something false clears the bar. It
  is filed as its own ticket, never folded into another ticket's scope.
- When the problem the finding names is already fixed, the verdict is a
  `reject` with the reason `already-fixed`, even when related work is left
  over. Never rebuild the ticket from what is left to keep it alive.
- When the change the title asks for is the wrong fix, the verdict is a
  `reject` with the reason `wrong-fix`, even when the problem beneath it is
  real. Never recommend a change you concluded is wrong.
- A leftover is work beyond the issue's own verdict, such as what remains
  once its original problem is fixed. It never keeps the issue alive and
  never joins its scope. A leftover that does not clear the bar by itself is
  dropped.
- An oversized fix to a real problem is not a wrong fix. When the problem is
  real but its proposed fix is oversized, the verdict is a `recommend`. Its
  Context for a worker states the smallest fix that
  solves the problem as the scope, and says that this scope replaces the
  issue's acceptance criteria.
- Sharpened acceptance criteria only ever shrink the work. They never add
  tests, docs or call sites the issue did not ask for.
- Open every `reject` rationale with exactly one reason from this closed
  set: `already-fixed`, `duplicate #N`, `no-consequence`, `thin-refactor`,
  `wrong-fix`. The reason is prose for a human skimming the verdict; nothing
  parses it.
