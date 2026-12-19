REVIEW's triage has four outcomes, and three of them are already settled
by the time the filer runs: what was cheap and in scope was fixed inline,
what was out of scope and failed the worth-doing bar was dropped without
filing, and what an open sibling's body already covers was held back for
the PR body and outcome note, never handed here. Escalation is the last, and it is this step.
Delegate to the filer subagent only the findings that survived that triage — the
ones that genuinely need a human (a design trade-off, out-of-scope work,
or a change too large to fold in), plus, from the second review round
on and only when fixing it would widen the diff, an ambiguous finding
REVIEW's own round-aware tiebreak deferred rather than fixed — one
whose fix is small and stays inside what the branch already touches is
still fixed inline, at every round. An uncertain finding on a surface
the branch never touched arrives here at every round instead: fixing it
inline was never an available outcome. If none survived, skip this step;
do not re-file what you just fixed, dropped, or held back for a sibling.
