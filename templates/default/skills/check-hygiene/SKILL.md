---
name: check-hygiene
description: Run check and build gates so their result actually reaches the run — bounded log reads, foreground waits, killed-build handling, and diagnosing a check that fails intermittently or on time.
---
Every Bash command's output is already teed to a file and returned to you as a
bounded tail, so no manual redirect is needed — but never `cat` a whole
build/test log into context; grep or tail the log file on disk for anything the
bounded tail didn't cover.

Run every check or build gate in the foreground and block on it yourself —
never background it (`&`, detached job, background task) and end your turn
while it is still pending. Backgrounding a gate means your turn ends before the
gate finishes, no `SPINDRIFT_OUTCOME` line is ever printed, and the run is lost
even when the underlying work was green. Wait for the gate to finish before
moving on. Do not stop a pass that reaches OUTCOME, IF BLOCKED, or an earlier
gate's terminal stop until its `SPINDRIFT_OUTCOME` line has been printed; a
pass told to stop right after COMMIT prints none unless it hit IF BLOCKED.

If you ever fall back to a background-and-poll pattern for a gate anyway, treat
a vanished process as a failure, not as still-pending: a build that is killed
outright (OOM, SIGKILL) never writes the exit marker you are polling for, so an
unbounded wait for it hangs forever. Bound the wait, and the moment the marker
fails to show up, emit a `status=blocked` `SPINDRIFT_OUTCOME` instead of
looping.

## A check that fails intermittently or on time

When a check fails intermittently or on time, diagnose it before you edit
anything.

Reproduce it safely: run a single copy of the failing test pinned to one core,
next to two busy loops on that same core, and repeat it to get a failure rate.
Never run parallel copies of the test — they can exhaust the Box's pids or
memory limits and kill the pass. One copy plus two busy loops adds only three
processes and one test's memory, inside both limits. The recipe is one
foreground command: the busy loops start inside the heredoc's own shell, and
its trap kills them when that shell exits, even on a failure, so nothing
outlives the call — which is why this `&` is fine while backgrounding a gate is
not. It pins to the first CPU the shell may use rather than CPU 0, which a
cpuset can exclude, and a missing `taskset` stops it rather than counting every
run as a failure. `taskset` comes from util-linux; where it is not on PATH,
open the heredoc with `nix shell nixpkgs#util-linux -c sh <<'REPRO'` instead of
`sh <<'REPRO'`, and where neither works, say so in your outcome note rather than
falling back to parallel copies.

```sh
sh <<'REPRO'
command -v taskset >/dev/null || { echo "taskset not on PATH" >&2; exit 1; }
n=20
log=${TMPDIR:-/tmp}/flake.log
: >"$log"
b1='' b2=''
trap 'kill $b1 $b2 2>/dev/null' EXIT
trap 'exit 1' INT TERM HUP
cpu=$(taskset -pc $$ | sed 's/.*: //; s/[,-].*//')
taskset -c "$cpu" sh -c 'while :; do :; done' & b1=$!
taskset -c "$cpu" sh -c 'while :; do :; done' & b2=$!
fails=0
for _ in $(seq "$n"); do
  taskset -c "$cpu" <one test command> >>"$log" 2>&1 || fails=$((fails + 1))
done
echo "failed $fails/$n"
REPRO
```

Before you edit anything, answer three questions:

1. What work runs under the bound that fired?
2. Which layer enforces that bound? A timeout or budget the test sets may
   never reach the child process or layer that actually fires.
3. Is the test's claim about time at all? Most tests assert an outcome, and
   their bound is only a hang guard.

Fix it in this order:

1. Remove the work that runs under the bound, or cut it.
2. Make the test wait on the actual event — a channel, a file, a log line, a
   process exit — rather than on a sleep or a polling deadline.
3. Move the bound to the layer that fires.

Widen a bound only when it is a pure hang guard for what the test proves, and
only when the wider bound reaches the layer that fires. Never add retries to a
test, and never weaken a production limit, such as a call budget or a memory
cap, so a test passes.

Look for twins: grep for the same pattern and fix every instance in the same
change.

Prove it: the contended reproduction failing is the red, and the same recipe
passing is the green.
