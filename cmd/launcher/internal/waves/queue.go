package waves

import (
	"fmt"
	"os"
	"path/filepath"

	"spindrift.dev/launcher/internal/dispatch"
)

// staleDrainMarker is the stale-drain report file under .spindrift/logs/.
const staleDrainMarker = "stale-drain.log"

// Claimer is the one-method claim seam Queue embeds, for a one-shot dispatch
// entry point that needs nothing else from Queue.
type Claimer interface {
	// Claim marks num claimed immediately before dispatch, e.g. the
	// Dispatchable-to-InProgress transition. A failed claim (a stale listing
	// racing a concurrent claimant) means skip, never an error to propagate.
	Claim(num string) error
}

// Queue is the wave engine's work-supply seam: where dispatchable work comes
// from, how it is claimed, how many candidates remain queued, and where a
// finished stale-drain report goes.
type Queue interface {
	Claimer

	// Discover returns the current dispatchable Batch. It is never called just
	// to report heldBack; Pending covers that.
	Discover() (Batch, error)

	// Pending reports how many candidates remain queued, without claiming or
	// discovery side effects. Do not retain claimed past the call. err is
	// never returned with a partial value.
	Pending(claimed map[string]bool) (int, error)

	// ReportStaleDrain delivers a finished stale-drain report to the Queue's
	// own destination.
	ReportStaleDrain(report StaleDrainReport)

	// EnsureLogDirExists idempotently makes the Queue's on-disk log directory,
	// so RunContinuous need not derive it from a threaded pwd.
	// An implementation with no log directory makes this a no-op.
	EnsureLogDirExists() error
}

// NewHeadlessQueue adapts discover, claimer, and pending into a Queue for
// headless RunContinuous callers. pending must be a quiet listing that takes
// Pending's claimed set, so a stale listing cannot inflate it.
func NewHeadlessQueue(discover func() (Batch, error), claimer Claimer, pending func(map[string]bool) (int, error), pwd string) Queue {
	return headlessQueue{discover: discover, claimer: claimer, pending: pending, pwd: pwd}
}

type headlessQueue struct {
	discover func() (Batch, error)
	claimer  Claimer
	pending  func(map[string]bool) (int, error)
	pwd      string
}

func (q headlessQueue) Discover() (Batch, error) { return q.discover() }

func (q headlessQueue) Claim(num string) error { return q.claimer.Claim(num) }

func (q headlessQueue) Pending(claimed map[string]bool) (int, error) { return q.pending(claimed) }

// ReportStaleDrain prints report to stdout and appends its HostLog line to
// q.pwd's stale-drain.log, reporting a file error to stderr rather than
// failing.
func (q headlessQueue) ReportStaleDrain(report StaleDrainReport) {
	fmt.Print(report.Stdout())
	logPath := filepath.Join(dispatch.HostLogDirFor(q.pwd), staleDrainMarker)
	logFile, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "continuous: open %s: %v\n", logPath, err)
		return
	}
	defer logFile.Close()
	if _, err := logFile.WriteString(report.HostLog()); err != nil {
		fmt.Fprintf(os.Stderr, "continuous: write %s: %v\n", logPath, err)
	}
}

// EnsureLogDirExists creates q.pwd's .spindrift/logs directory, the same path
// ReportStaleDrain's stale-drain.log lives under, idempotently.
func (q headlessQueue) EnsureLogDirExists() error {
	return os.MkdirAll(dispatch.HostLogDirFor(q.pwd), 0o755)
}
