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
