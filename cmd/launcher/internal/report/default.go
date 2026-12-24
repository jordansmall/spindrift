package report

import (
	"sync/atomic"
	"time"

	"spindrift.dev/launcher/internal/dispatchkey"
)

// def holds the process-wide default Reporter: there is exactly one report
// descriptor per process, and threading it through every package that
// reports would carry the same value everywhere.
var def atomic.Pointer[Reporter]

// Install sets the process-wide default Reporter and returns a restore
// closure that puts the previous default back, for use with t.Cleanup.
func Install(r *Reporter) (restore func()) {
	prev := def.Swap(r)
	return func() { def.Store(prev) }
}

// Default returns the process-wide default Reporter, or nil if none was
// installed (nil is safe to call methods on).
func Default() *Reporter {
	return def.Load()
}

// Box forwards to Default().Box.
func Box(key dispatchkey.Key, phase, passLog, recordID string) {
	Default().Box(key, phase, passLog, recordID)
}

// Settled forwards to Default().Settled.
func Settled(key dispatchkey.Key, state, reason, note, prURL, recordID string) {
	Default().Settled(key, state, reason, note, prURL, recordID)
}

// NotDue forwards to Default().NotDue.
func NotDue(key dispatchkey.Key, next NextDue) {
	Default().NotDue(key, next)
}

// Model forwards to Default().Model.
func Model(key dispatchkey.Key, model, role string) {
	Default().Model(key, model, role)
}

// CIWait forwards to Default().CIWait.
func CIWait(key dispatchkey.Key, prURL, runURL string) {
	Default().CIWait(key, prURL, runURL)
}

// ImageBuild forwards to Default().ImageBuild.
func ImageBuild(state ImageBuildState) {
	Default().ImageBuild(state)
}

// LimitWait forwards to Default().LimitWait.
func LimitWait(resetAt time.Time) {
	Default().LimitWait(resetAt)
}

// RecoverSettled forwards to Default().RecoverSettled.
func RecoverSettled(key dispatchkey.Key, outcome Outcome, state, reason, note, prURL, recordID string) {
	Default().RecoverSettled(key, outcome, state, reason, note, prURL, recordID)
}
