// Package registryprobe defines the exit codes driver-exec's
// probe-registry-socket and probe-registry-tcp verbs report their verdict with.
// An older driver-exec cannot produce them, so any other exit code means the
// verb never ran.
package registryprobe

const (
	// ExitCapable reports that the capability under test is present.
	ExitCapable = 90

	// ExitIncapable reports that the capability was tested and found absent.
	ExitIncapable = 91
)
