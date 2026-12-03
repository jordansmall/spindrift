// Package gomaxprocs bounds the Box's own long-lived Go programs to a small
// scheduler width. The Box has no CPU quota, so Go sizes to every host core,
// and each extra P can spawn OS threads that count against the Box's pids.max.
// These programs are mostly-idle I/O supervisors, so two is plenty.
//
// The bound is set in-process and never exported: a GOMAXPROCS environment
// variable would be inherited by the agent, hooks and go commands, which must
// size themselves from their own environment.
package gomaxprocs

import (
	"os"
	"runtime"
	"strconv"
)

const width = 2

// Bound sets GOMAXPROCS to two unless the user set a positive GOMAXPROCS,
// which the runtime already honoured at startup.
func Bound() { bound(os.Getenv, runtime.GOMAXPROCS) }

func bound(getenv func(string) string, set func(int) int) {
	// The locked Go runtime's acceptance rule: a positive 32-bit decimal.
	if n, err := strconv.ParseInt(getenv("GOMAXPROCS"), 10, 32); err == nil && n > 0 {
		return
	}
	set(width)
}
