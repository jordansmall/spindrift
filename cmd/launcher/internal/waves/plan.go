// Package waves owns the launcher's dependency-wave engine: the blocker
// graph, the drain dispatch engine, and the declared-Touches overlap gate.
// Plan is pure; Dispatch runs a validated Plan as one
// selection-pass-then-exit wave (ADR 0019). staleDrain*/StaleDrain* names an
// unrelated second drain (#2678), the CONTINUOUS_DISPATCH stale-image pause.
package waves

import (
	"errors"
	"fmt"
	"time"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
)

// ErrOpenNoneDispatchable reports that ModeDrain selected zero issues, so the
// caller stops instead of hot-looping. main.go maps it to exit code 3.
var ErrOpenNoneDispatchable = errors.New("open issues exist but none are dispatchable")

// ErrAllLockHeld reports that every listed issue is held by a live run in this
// checkout, so a discovered or selective drain dispatched nothing (an
// OriginClaimed drain returns nil, as its claimed-origin path always does).
// main.go maps it to exit code 2, the same "nothing to do" an empty listing
// gets.
var ErrAllLockHeld = errors.New("every listed issue is held by a live run in this checkout")

// Origin records how a Plan's issue batch was resolved.
type Origin int

const (
	// OriginDiscovered is a batch resolved by a Dispatchable-label query.
	OriginDiscovered Origin = iota
	// OriginClaimed is a single issue the caller already claimed: the workflow
	// swapped its label to in-progress, and ISSUE_NUMBER names it directly.
	OriginClaimed
	// OriginSelective is an operator-supplied issue list (`dispatch <nums>`)
	// that bypasses the label/barrier gates.
	OriginSelective
)

// Mode is the dispatch strategy a Plan selects. ModeDrain is the only value,
// since every Origin selects it (ADR 0019 / #524); it stays a named type so
// regression tests can pin that decision down.
type Mode int

const (
	// ModeDrain selects up to Config.MaxJobs currently-unblocked issues and
	// dispatches exactly that set once.
	ModeDrain Mode = iota
)

// Issue is the minimal issue identity the wave engine dispatches.
type Issue struct {
	Number string
	Title  string

	// Generation is the terminate.Registry generation this claim was launched
	// under (#743). Headless paths leave it zero, matching any Reclaim's Mark
	// on a never-Begun issue; a caller that Begins the issue sets it so Settle
	// checks this incarnation only.
	Generation uint64

	// Priority is the issue's agent-priority-{critical,high,low} tier (ADR
	// 0040). Only forge.SortByPriority reads it.
	Priority forge.Priority

	// Body is the body the issue listing returned; NewReadiness hands it to
	// forge.DepsOfListed so it skips an issue read. Empty when unknown.
	Body string
}

// Batch is discovery's sealed result: the candidate issues plus the blocker
// graph resolved for them, kept together so the fields do not drift apart. It
// is discovery-time data (what to dispatch and why it is ready) plus the read
// view discovery used, embedded in Input and Plan; a Wave is launch-time
// scheduling (what launches together).
type Batch struct {
	Issues  []Issue
	Edges   map[string][]string
	Sources Sources

	// Failed names issues whose own DepsOf call errored (#752, #1103). In
	// Edges alone they look like confirmed zero-blocker issues, so the
	// engine holds them for retry.
	Failed map[string]bool

	// RateLimit is Readiness.RateLimit: the first forge.ErrRateLimit the
	// batch's DepsOf fan-out met. The engine ignores it; CountReady reports it.
	RateLimit error

	// Lazy marks a MAX_JOBS-capped drain's batch (#8012): Edges, Sources and
	// Failed start empty and drainMaxJobs fills them per candidate as it
	// reaches it, so a drain that selects early never reads the rest. NewPlan
	// cannot cycle-check a Lazy batch, so drainMaxJobs does once its walk ends.
	// Every other batch is eager: resolved up front by NewReadiness and
	// cycle-checked by NewPlan.
	Lazy bool

	// Tracker and CodeForge are the pair this batch was resolved through, so
	// selection after discovery reads through them and one pass reads each
	// object once. Nil means the engine's own (live) pair. Never used for a
	// write or for a read that follows one.
	Tracker   forge.IssueTracker
	CodeForge forge.CodeForge
}

// selectionReaders returns the pair a selection pass should read through: the
// batch's own view, or the live it and cf where the batch carries none.
func (b Batch) selectionReaders(it forge.IssueTracker, cf forge.CodeForge) (forge.IssueTracker, forge.CodeForge) {
	if b.Tracker == nil || b.CodeForge == nil {
		return it, cf
	}
	return b.Tracker, b.CodeForge
}

// Input is what a caller supplies to NewPlan: an Origin plus an
// already-resolved Batch. Plan itself makes no Forge calls.
type Input struct {
	Origin Origin
	Batch
}

// NewInput builds a dispatch Input's discovery fields, so a new one reaches
// every call site instead of drifting across literals. The caller that chose
// Lazy or a read view (Tracker, CodeForge) sets them after.
func NewInput(origin Origin, readiness Readiness, issues []Issue) Input {
	return Input{
		Origin: origin,
		Batch: Batch{
			Issues:  issues,
			Edges:   readiness.Edges,
			Sources: readiness.Sources,
			Failed:  readiness.Failed,
		},
	}
}

// NewDrainInput resolves a drain's Input, the only place that chooses the lazy
// path (see Batch.Lazy): a capped, non-selective drain makes no DepsOf call
// here. Selective lists need the whole graph up front to evict externally
// blocked issues.
func NewDrainInput(cfg Config, it forge.IssueTracker, origin Origin, issues []Issue) (Input, error) {
	if cfg.MaxJobs == 0 || origin == OriginSelective {
		readiness, err := NewReadiness(it, issues)
		if err != nil {
			return Input{}, err
		}
		return NewInput(origin, readiness, issues), nil
	}
	in := NewInput(origin, newEmptyReadiness(), issues)
	in.Lazy = true
	return in, nil
}

// checkCycle reports a dependency cycle among issues in edges, shared by
// NewPlan and the lazy drain.
func checkCycle(edges map[string][]string, issues []Issue) error {
	if len(edges) == 0 {
		return nil
	}
	if node, cycle := detectCycle(edges, forge.Numbers(issues, func(i Issue) string { return i.Number })); cycle {
		return fmt.Errorf("ERROR: dependency cycle detected (issue #%s is in the cycle)", node)
	}
	return nil
}

// Plan is the pure result of validating a batch of issues for dispatch: the
// Mode (always ModeDrain), the order, the Origin, and the Batch it applies to.
type Plan struct {
	Mode   Mode
	Origin Origin
	Batch
}

// Config carries the subset of launcher config the wave engine needs.
type Config struct {
	MaxParallel int
	MaxJobs     int
	OverlapGate string
	// SettledLabels are the labels a settle writes on reaching a terminal
	// state; the abort spares an issue wearing one.
	SettledLabels []string
	FailedLabel   string
	// BranchPrefix is BRANCH_PREFIX, naming the agent branch that blocker
	// readiness, overlap touches, and an abort's reclaim resolve.
	BranchPrefix string

	// IgnoreBlockers skips blocker-edge gating for the advise-only dispatch
	// kinds (research, ADR 0022; butler): they land no code, so no dependency
	// holds them, no Failed label cascades, no touch overlap defers them, and
	// OriginClaimed never writes blocked.txt. Caps still apply.
	IgnoreBlockers bool

	// Verb is the CLI subcommand a selective wave's rerun hint names. Empty
	// means dispatch.
	Verb string

	// SeedScopeOf resolves a dependent issue to the seed branch a blocker's
	// landed work must reach before the dependent is ready. Set only under
	// CODE_FORGE=local; nil elsewhere, where PR/issue state alone decides.
	SeedScopeOf func(num string) forge.SeedScope

	// pollInterval overrides RunContinuous's refill-poll defaultPollInterval
	// when nonzero (#1637); tests only.
	pollInterval time.Duration

	// now overrides time.Now for the stale-drain report's free-slot-seconds
	// (#2678); tests only.
	now func() time.Time

	// Policy tunes the re-discover retry (#2928). Only Max and Unit are read:
	// that retry never holds, so Jitter is unused here.
	Policy retry.Policy

	// Clock is the rate-limited re-discover retry's sleep seam; unset means
	// retry.RealClock().
	Clock retry.Clock

	// Stop closes on the first SIGTERM/SIGINT (#3520): RunContinuous drains
	// and Dispatch's wave stops launching while in-flight Boxes finish. Nil
	// only in tests.
	Stop <-chan struct{}

	// Abort closes on a second SIGTERM/SIGINT (#3521): launches stop as for
	// Stop, and every in-flight issue is terminate.Reclaimed rather than
	// awaited. Nil only in tests.
	Abort <-chan struct{}
}

// NewPlan decides how in.Issues should be dispatched. Every Origin selects
// ModeDrain (ADR 0019 / #524): one selection pass gates each issue, the
// selected set dispatches as a single wave, and the invocation exits.
// MAX_JOBS=0 means an uncapped drain batch. A dependency cycle in in.Edges is
// reported as an error. drainMaxJobs checks a Lazy batch instead, and
// RunContinuous checks each refill batch itself and skips it rather than
// erroring.
func NewPlan(cfg Config, in Input) (Plan, error) {
	if err := checkCycle(in.Edges, in.Issues); err != nil {
		return Plan{}, err
	}
	if in.Origin != OriginSelective {
		forge.SortByPriority(in.Issues, func(i Issue) forge.Priority { return i.Priority })
	}
	return Plan{Mode: ModeDrain, Origin: in.Origin, Batch: in.Batch}, nil
}
