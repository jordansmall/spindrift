package connectorforge

import "time"

// SetRelayCloneTimeout shrinks the relay clone deadline for the external test
// package and returns the restore.
func SetRelayCloneTimeout(d time.Duration) (restore func()) {
	old := relayCloneTimeout
	relayCloneTimeout = d
	return func() { relayCloneTimeout = old }
}
