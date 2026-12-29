package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/waves"
)

// demandRecordVersion is the record's "v"; bump it on any breaking change to
// the record's shape.
const demandRecordVersion = 1

// demandRecord is the one JSON record `spindrift demand` prints. Kinds is nil
// on failure and Error nil on success; Error has no omitempty so a success
// prints "error":null.
type demandRecord struct {
	V     int          `json:"v"`
	Kinds *demandKinds `json:"kinds,omitempty"`
	Error *demandError `json:"error"`
}

type demandKinds struct {
	Work     demandWork      `json:"work"`
	Research demandIssueKind `json:"research"`
	Recover  demandCount     `json:"recover"`
}

// demandIssueKind is an issue-backed kind's entry: what it would take, and
// what it already has in progress.
type demandIssueKind struct {
	Ready      int              `json:"ready"`
	InProgress demandInProgress `json:"in_progress"`
}

// demandInProgress splits the Issue route's in-progress issues by whether this
// working directory holds a claim marker for them and, if so, whether a live
// launcher holds the per-issue lock. Groups are never nil so they encode as [].
type demandInProgress struct {
	Unmarked     []string `json:"unmarked"`
	MarkedLocked []string `json:"marked_locked"`
	MarkedFree   []string `json:"marked_free"`
}

type demandCount struct {
	Ready int `json:"ready"`
}

// demandWork is the work kind's count: Ready plus the candidates blockers hold.
// Held and HeldOnRoute always print, Held as [] when empty, so a reader never
// tells a zero from an absent field.
type demandWork struct {
	Ready       int              `json:"ready"`
	HeldOnRoute int              `json:"held_on_route"`
	Held        []demandHeld     `json:"held"`
	InProgress  demandInProgress `json:"in_progress"`
}

// demandHeld's State wire values.
const (
	heldOpen       = "open"
	heldUnreadable = "unreadable"
)

// demandHeld is one candidate held by a blocker this launcher's runs never
// work. State is "open" or "unreadable"; Error carries the lookup error of an
// unreadable one.
type demandHeld struct {
	Issue   string `json:"issue"`
	Blocker string `json:"blocker"`
	State   string `json:"state"`
	Error   string `json:"error,omitempty"`
}

// demandError is the failure half of the record; Class comes from the
// exitcode.DemandTable row for the exit code.
type demandError struct {
	Class   string `json:"class"`
	Message string `json:"message"`
	Reset   string `json:"reset,omitempty"`
}

// demandConfigError marks a failure to build or validate the read context, so
// classifyDemand can tell it from a tracker or forge read failure.
type demandConfigError struct{ err error }

func (e demandConfigError) Error() string { return e.err.Error() }
func (e demandConfigError) Unwrap() error { return e.err }

// demandInternalError marks a failure of the process itself, neither its input
// nor a read, so classifyDemand reports the internal class.
type demandInternalError struct{ err error }

func (e demandInternalError) Error() string { return e.err.Error() }
func (e demandInternalError) Unwrap() error { return e.err }

// classifyDemand is the one place an error becomes a failure record and exit
// code. Any read failure that is neither an internal failure, a configuration
// problem nor a rate limit, authentication included, is the tracker class.
func classifyDemand(err error) (demandError, exitcode.Demand) {
	code := exitcode.DemandTracker
	var reset string
	var rl *forge.RateLimitError
	switch {
	case errors.As(err, new(demandInternalError)), errors.As(err, new(recovery.LocalError)):
		code = exitcode.DemandInternal
	case errors.As(err, new(demandConfigError)):
		code = exitcode.DemandConfigInvalid
	case errors.Is(err, forge.ErrRateLimit):
		code = exitcode.DemandRateLimited
		if errors.As(err, &rl) && !rl.Reset.IsZero() {
			reset = rl.Reset.UTC().Format(time.RFC3339)
		}
	}
	return demandError{Class: exitcode.DemandTable[code].Class, Message: err.Error(), Reset: reset}, code
}

// writeDemand prints rec as the one line of stdout; a failure to encode is the
// internal class, and the only failure with no record to carry it.
func writeDemand(rec demandRecord, code exitcode.Demand, stdout, stderr io.Writer) int {
	line, err := json.Marshal(rec)
	if err != nil {
		fmt.Fprintf(stderr, "demand: %s\n", err)
		return int(exitcode.DemandInternal)
	}
	fmt.Fprintf(stdout, "%s\n", line)
	return int(code)
}

// writeDemandFailure prints the failure record for err and returns its exit
// code, also naming the error on stderr.
func writeDemandFailure(err error, stdout, stderr io.Writer) int {
	fmt.Fprintf(stderr, "%s\n", err)
	de, code := classifyDemand(err)
	return writeDemand(demandRecord{V: demandRecordVersion, Error: &de}, code, stdout, stderr)
}

// readDemand is how many issues rc's kind would take now, with the work kind's
// held classification: continuous dispatch's own pending query, so demand and
// dispatch cannot disagree on what is ready. It prints nothing. Research
// ignores blockers (IgnoreBlockers), so it holds nothing and pays no route read.
func readDemand(rc readContext) (waves.DemandCount, error) {
	issues, _, err := queryOpenIssues(rc.config, rc.issueTracker)
	if err != nil {
		return waves.DemandCount{}, err
	}
	batch, err := readinessFor(rc.issueTracker, issues)
	if err != nil {
		return waves.DemandCount{}, err
	}
	cfg := wavesConfig(rc.config)
	// The quiet resolver: SeedScopeResolver prints a failed parent read to
	// stdout, ahead of the record.
	var parentRateLimit func() error
	cfg.SeedScopeOf, parentRateLimit = localloop.QuietSeedScopeResolver(rc.issueTracker, rc.capabilities)
	d, err := waves.CountDemand(cfg, rc.issueTracker, rc.codeForge, batch, nil)
	if err == nil {
		err = parentRateLimit()
	}
	return d, err
}

// workDemand is the work kind's record: readDemand's answer, the held list
// empty rather than nil. A rate limit anywhere in it is the error, never a
// shorter Held.
func workDemand(rc readContext) (demandWork, error) {
	d, err := readDemand(rc)
	if err != nil {
		return demandWork{}, err
	}
	w := demandWork{Ready: d.Ready, HeldOnRoute: d.HeldOnRoute, Held: make([]demandHeld, 0, len(d.Held))}
	for _, h := range d.Held {
		e := demandHeld{Issue: h.Issue, Blocker: h.Blocker}
		switch h.State {
		case waves.BlockerOffRoute:
			e.State = heldOpen
		case waves.BlockerUnreadable:
			e.State = heldUnreadable
			if h.Err != nil {
				e.Error = h.Err.Error()
			}
		default:
			return demandWork{}, fmt.Errorf("demand: #%s held by %s in unexpected blocker state %d", h.Issue, h.Blocker, h.State)
		}
		w.Held = append(w.Held, e)
	}
	return w, nil
}

// recoverReady is how many issues queue-mode recover would take now, read-only:
// the Take plans of the recovery module, with the stranded in-progress issues
// planned only under includeStranded. A forge without PRs is 0: queue-mode
// recover refuses it outright.
func recoverReady(work readContext, pwd string, includeStranded bool) (int, error) {
	c, caps := work.config, work.capabilities
	if caps.PRForge == nil {
		return 0, nil
	}
	// Settle's own config, as recover builds it, so the eligibility check is
	// the one recover applies; the outbox is read from pwd, not the cwd.
	sc := settleConfig(c, localloop.Wire(localloopConfig(c), work.issueTracker), work.codeForge, caps)
	sc.OutboxDir = func(num string) string { return dispatch.OutboxDirFor(pwd, num) }
	s := settle.New(sc, work.issueTracker, work.codeForge)
	n := 0
	// One PR lookup, no retry: demand is a read-only count and does not wait
	// out transient errors.
	for p, err := range recoverPlans(c, work.issueTracker, work.codeForge, caps, pwd, s, includeStranded, 1) {
		if err != nil {
			return 0, err
		}
		if p.Verdict == recovery.Take {
			n++
		}
	}
	return n, nil
}

// inProgressGroups classifies rc's in-progress issues, in tracker order. A claim
// that holds a lock but has written no marker lands in Unmarked.
func inProgressGroups(rc readContext, pwd string) (demandInProgress, error) {
	issues, err := rc.issueTracker.ListIssues(forge.InProgress)
	if err != nil {
		return demandInProgress{Unmarked: []string{}, MarkedLocked: []string{}, MarkedFree: []string{}},
			fmt.Errorf("list %s issues: %w", rc.config.InProgressLabel, err)
	}
	g, err := recovery.ClassifyInProgress(pwd, issues)
	return demandInProgress(g), err
}

// strandedIssues is rc's MarkedFree in-progress group, oldest claim first with
// tracker order breaking ties: issues whose launcher died before settling. One
// still backing off after a release is left out, so a launcher that keeps dying
// on an issue does not loop it through release.
func strandedIssues(rc readContext, pwd string) ([]string, error) {
	g, err := inProgressGroups(rc, pwd)
	if err != nil {
		return nil, err
	}
	type entry struct {
		num     string
		claimed time.Time
	}
	entries := make([]entry, 0, len(g.MarkedFree))
	unit := time.Duration(rc.config.TransientBackoffSecs) * time.Second
	now := time.Now()
	for _, num := range g.MarkedFree {
		if record.LoadRelease(pwd, num).BackingOff(now, unit) {
			continue
		}
		t, err := dispatch.ClaimMarkerTime(pwd, num)
		if errors.Is(err, fs.ErrNotExist) {
			continue // settled between the classification and this read
		}
		if err != nil {
			return nil, demandInternalError{fmt.Errorf("#%s: %w", num, err)}
		}
		entries = append(entries, entry{num, t})
	}
	// A marker without a claim time reads as the zero time and so sorts first.
	slices.SortStableFunc(entries, func(a, b entry) int { return a.claimed.Compare(b.claimed) })
	nums := make([]string, len(entries))
	for i, e := range entries {
		nums[i] = e.num
	}
	return nums, nil
}

// withRunMemo returns rc with its tracker and code forge reading through m. The
// capabilities are resolved a second time, from the memoized pair, so a read
// through one (the PR forge) shares the memo. That is sound because the
// original descriptors are carried over: it rebinds the same capabilities
// rather than re-deriving them from a new handshake.
func (rc readContext) withRunMemo(m *forge.RunMemo) readContext {
	rc.issueTracker, rc.codeForge, rc.capabilities = memoView(m, rc.config, rc.issueTracker, rc.codeForge, rc.capabilities)
	return rc
}

// memoView returns the tracker, code forge and capabilities reading through m.
func memoView(m *forge.RunMemo, c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities) (forge.IssueTracker, forge.CodeForge, forge.Capabilities) {
	it = m.Tracker(it, dispatchLabels(c))
	cf = m.CodeForge(cf)
	return it, cf, forge.ResolveCapabilities(cf, it, caps.ForgeDescriptor, caps.TrackerDescriptor)
}

// selectionView is memoView over a fresh memo: one dispatch selection pass
// reads each distinct object once. It is never kept across passes or handed to
// a claim, a settle, or any read that follows a write, which must see the change.
func selectionView(c config, it forge.IssueTracker, cf forge.CodeForge, caps forge.Capabilities) (forge.IssueTracker, forge.CodeForge, forge.Capabilities) {
	return memoView(forge.NewRunMemo(), c, it, cf, caps)
}

// demandReport answers from the already-built per-kind contexts (pwd holds the
// recover count's locks, bundles and logs), prints the
// record, and returns the exit code. The first failing read fails the record.
// A load site may swallow a Connector sandbox start failure and answer from
// its fallback, so sandboxFailure is consulted after the reads and, when set,
// fails the record as internal rather than letting a success record stand.
func demandReport(work, research readContext, pwd string, includeStranded bool, sandboxFailure func() error, stdout, stderr io.Writer) int {
	// One memo per run: every step shares the in-progress lists and the object
	// reads (issues, routes, blockers, PRs) the others already made.
	memo := forge.NewRunMemo()
	work, research = work.withRunMemo(memo), research.withRunMemo(memo)
	var kinds demandKinds
	err := func() (err error) {
		if kinds.Work, err = workDemand(work); err != nil {
			return err
		}
		if kinds.Work.InProgress, err = inProgressGroups(work, pwd); err != nil {
			return err
		}
		var rd waves.DemandCount
		if rd, err = readDemand(research); err != nil {
			return err
		}
		kinds.Research.Ready = rd.Ready
		if kinds.Research.InProgress, err = inProgressGroups(research, pwd); err != nil {
			return err
		}
		kinds.Recover.Ready, err = recoverReady(work, pwd, includeStranded)
		return err
	}()
	if sf := sandboxFailure(); sf != nil {
		err = demandInternalError{sf}
	}
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	return writeDemand(demandRecord{V: demandRecordVersion, Kinds: &kinds}, exitcode.DemandAnswered, stdout, stderr)
}

// newDemandContext builds one kind's read-only context. Unlike preview's
// newGatedContext it walks no runner-prerequisite gate: demand launches
// nothing, so a missing container runtime is not its business.
func newDemandContext(connectors *connectorruntime.Runtime, kind *dispatchkind.Descriptor) (readContext, error) {
	rc, err := newReadContext(connectors, kind, false)
	if err == nil {
		err = validate(rc.config)
	}
	if err != nil {
		return readContext{}, demandConfigError{err}
	}
	return rc, nil
}

// cmdDemand is the `demand` verb: one JSON record on stdout of how many issues
// each kind would take now, with no Record store, runner, or claim held past
// the recover count's lock probes. The research family's labels are fixed
// names, not operator knobs, so an unconfigured research kind is simply a count
// of zero, never an error.
func cmdDemand(connectors *connectorruntime.Runtime, workKind, researchKind *dispatchkind.Descriptor, args []string, stdout, stderr io.Writer) int {
	rest, includeStranded, err := extractBareFlag(args, "include-stranded")
	var answerCache bool
	if err == nil {
		rest, answerCache, err = extractBareFlag(rest, "answer-cache")
	}
	if err == nil && len(rest) > 0 {
		err = fmt.Errorf("demand takes only --include-stranded and --answer-cache, got %q", rest)
	}
	if err != nil {
		return writeDemandFailure(demandConfigError{err}, stdout, stderr)
	}
	pwd, err := os.Getwd()
	if err != nil {
		return writeDemandFailure(demandInternalError{fmt.Errorf("working directory: %w", err)}, stdout, stderr)
	}
	// The cache is loaded before the first read, so every Connector session the
	// runtime opens for the sweep sends its validators.
	var cache *connectorhost.AnswerCache
	if answerCache {
		cache = connectorhost.ReadAnswerCache(pwd)
		connectors.UseAnswerCache(cache)
	}
	work, err := newDemandContext(connectors, workKind)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	research, err := newDemandContext(connectors, researchKind)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	code := demandReport(work, research, pwd, includeStranded, connectors.SandboxFailure, stdout, stderr)
	// A failed probe saw only part of the queue, and a save keeps only what the
	// run used, so saving would evict the rest. A failed save costs only the
	// next run's replays, never this answer.
	if cache != nil && code == int(exitcode.DemandAnswered) {
		if err := cache.Save(); err != nil {
			fmt.Fprintf(stderr, "demand: answer cache not saved: %v\n", err)
		}
	}
	return code
}
