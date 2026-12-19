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
- Open every `reject` rationale with exactly one reason from this closed
  set: `already-fixed`, `duplicate #N`, `no-consequence`, `thin-refactor`,
  `wrong-fix`. The reason is prose for a human skimming the verdict; nothing
  parses it.
