// Package gomaxprocs bounds the Box's own long-lived Go programs to a small
// scheduler width: the Box has no CPU quota, and each extra P can spawn OS
// threads that count against its pids.max. The bound is never exported as
// GOMAXPROCS, which the agent and its hooks would inherit.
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
