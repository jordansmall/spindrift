package connectorforge

import "time"

// SetCloneTimeout shrinks the clone deadline for the external test
// package and returns the restore.
func SetCloneTimeout(d time.Duration) (restore func()) {
	old := cloneTimeout
	cloneTimeout = d
	return func() { cloneTimeout = old }
}
