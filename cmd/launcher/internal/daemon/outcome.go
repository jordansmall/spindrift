package daemon

import "spindrift.dev/launcher/internal/exitcode"

// Action is the daemon loop's next move after interpreting a child's exit
// code; see exitcode.Action.
type Action = exitcode.Action

const (
	Continue = exitcode.Continue
	Wait     = exitcode.Wait
	HaltPool = exitcode.HaltPool
	Backoff  = exitcode.Backoff
)

// outcomeNoneDispatchable is the outcome label of exitcode.NoneDispatchable;
// loop.go compares on it to tell a pool-wide jam from a routine idle Wait.
var outcomeNoneDispatchable = exitcode.DispatchTable[exitcode.NoneDispatchable].Outcome

// haltClassFor maps each exitcode.Halt a DispatchTable row can carry to the
// HaltClass it renders as.
var haltClassFor = map[exitcode.Halt]HaltClass{
	exitcode.NoHalt:            HaltNone,
	exitcode.HaltHostTainted:   HaltChildHostTainted,
	exitcode.HaltConfigInvalid: HaltChildConfigInvalid,
	exitcode.HaltSignalled:     HaltChildSignalled,
}

// Interpret maps a child's exit code to its outcome label, the loop's next
// action, and the HaltClass of a pool-halting exit, all read from
// exitcode.DispatchTable. stopClosed is whether cfg.Stop was closed when the
// child exited; it matters only for stop-gated rows.
func Interpret(exit int, stopClosed bool) (outcome string, action Action, halt HaltClass) {
	row := exitcode.LookupDispatch(exit)
	action, h := row.Verdict(stopClosed)
	return row.Outcome, action, haltClassFor[h]
}
