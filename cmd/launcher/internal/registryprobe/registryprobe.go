// Package registryprobe defines the exit codes driver-exec's probe-registry-socket
// and probe-registry-tcp verbs report their capability verdict with. They are
// codes a driver-exec too old to know those verbs cannot produce, so any other
// exit code means the verb never ran.
package registryprobe

const (
	// ExitCapable reports that the capability under test is present.
	ExitCapable = 90

	// ExitIncapable reports that the capability was tested and found absent.
	ExitIncapable = 91
)
