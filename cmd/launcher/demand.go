package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/recoverrecord"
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
	Work     demandCount `json:"work"`
	Research demandCount `json:"research"`
	Recover  demandCount `json:"recover"`
}

type demandCount struct {
	Ready int `json:"ready"`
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
	case errors.As(err, new(demandInternalError)):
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

// readyCount is how many issues rc's kind would take now: continuous
// dispatch's own pending query, so demand and dispatch cannot disagree on what
// is ready. It prints nothing.
func readyCount(rc readContext) (int, error) {
	issues, _, err := queryOpenIssues(rc.config, rc.issueTracker)
	if err != nil {
		return 0, err
	}
	batch, err := readinessFor(rc.issueTracker, issues)
	if err != nil {
		return 0, err
	}
	cfg := wavesConfig(rc.config)
	// The quiet resolver: SeedScopeResolver prints a failed parent read to
	// stdout, ahead of the record.
	var parentRateLimit func() error
	cfg.SeedScopeOf, parentRateLimit = localloop.QuietSeedScopeResolver(rc.issueTracker, rc.capabilities)
	n, err := waves.CountReady(cfg, rc.issueTracker, rc.codeForge, batch, nil)
	if err == nil {
		err = parentRateLimit()
	}
	return n, err
}

// errRecoverEligible is the no-op Begin's return: settle.Recover hands Begin's
// error back unchanged, so reaching it proves the strict eligibility check
// passed without claiming anything.
var errRecoverEligible = errors.New("recover eligible")

// recoverReady is how many issues queue-mode recover would take now, read-only:
// issues wearing the recover trigger label whose lock is free, plus agent-failed
// issues that pass recover's strict eligibility check, have no open PR, and
// whose attempt backoff is due. An issue is counted once. A forge without PRs
// is 0: queue-mode recover refuses it outright.
func recoverReady(work readContext, pwd string) (int, error) {
	c, caps := work.config, work.capabilities
	if caps.PRForge == nil {
		return 0, nil
	}
	counted := map[string]bool{}
	if label := recoverTriggerLabel(); label != "" && caps.LabeledBacklogLister != nil && caps.IssueUnlabeler != nil {
		labeled, err := caps.LabeledBacklogLister.ListIssuesWithLabels(forge.IssueOpen, []string{label})
		if err != nil {
			return 0, fmt.Errorf("recover: list %s issues: %w", label, err)
		}
		for _, li := range labeled {
			free, err := lockFree(pwd, li.Number)
			if err != nil {
				return 0, err
			}
			counted[li.Number] = free
		}
	}
	failed, err := work.issueTracker.ListIssues(forge.Failed)
	if err != nil {
		return 0, fmt.Errorf("recover: list %s issues: %w", c.FailedLabel, err)
	}
	// Settle's own config, as recover builds it, so the eligibility check is
	// the one recover applies; the outbox is read from pwd, not the cwd.
	sc := settleConfig(c, localloop.Wire(localloopConfig(c), work.issueTracker), work.codeForge, caps)
	sc.OutboxDir = func(num string) string { return dispatch.OutboxDirFor(pwd, num) }
	s := settle.New(sc, work.issueTracker, work.codeForge)
	for _, fi := range failed {
		if _, seen := counted[fi.Number]; seen {
			continue
		}
		ok, err := failedRecoverable(c, work.codeForge, s, pwd, fi.Number)
		if err != nil {
			return 0, err
		}
		counted[fi.Number] = ok
	}
	n := 0
	for _, ok := range counted {
		if ok {
			n++
		}
	}
	return n, nil
}

// lockFree reports whether no live Dispatch holds num's claim, releasing it at
// once when it is free.
func lockFree(pwd, num string) (bool, error) {
	release, err := dispatch.ClaimIssue(pwd, num)
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		return false, nil
	}
	if err != nil {
		return false, demandInternalError{fmt.Errorf("recover: #%s: claim: %w", num, err)}
	}
	release()
	return true, nil
}

// failedRecoverable mirrors recoverIssue's queue-mode eligibility for num, in
// its order, without claiming or writing: a free lock, no open PR, a due
// attempt record, then settle's strict check with a Begin that only reports
// reaching it.
func failedRecoverable(c config, cf forge.CodeForge, s *settle.Settle, pwd, num string) (bool, error) {
	if free, err := lockFree(pwd, num); err != nil || !free {
		return false, err
	}
	res, err := forge.ResolveOpenPR(cf, forge.AgentBranchName(c.BranchPrefix, num))
	if err != nil {
		return false, fmt.Errorf("recover: #%s: resolve PR: %w", num, err)
	}
	if res.Found {
		return false, nil
	}
	bundleID, err := recoverrecord.BundleID(pwd, num)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // no bundle: the strict check would decline it too
	}
	if err != nil {
		return false, demandInternalError{fmt.Errorf("recover: #%s: identify bundle: %w", num, err)}
	}
	rec := recoverrecord.Load(pwd, num, bundleID)
	if !rec.Due(time.Now(), c.MaxRecoverAttempts, time.Duration(c.TransientBackoffSecs)*time.Second) || rec.Exhausted(c.MaxRecoverAttempts) {
		return false, nil
	}
	// Errors are ignored as recoverIssue logs and continues: an unparseable
	// report must stay adoptable.
	resolved, _ := dispatch.ResolveFromLogs(pwd, num, "")
	passes, _ := dispatch.ReadPasses(pwd, num)
	_, err = s.Recover(settle.RecoverInput{Num: num, Resolved: resolved, Passes: passes, Strict: true,
		Begin: func() (dispatch.Dispatcher, error) { return nil, errRecoverEligible }})
	return errors.Is(err, errRecoverEligible), nil
}

// demandReport answers from the already-built per-kind contexts (pwd holds the
// recover count's locks, bundles and logs), prints the
// record, and returns the exit code. The first failing read fails the record.
// A load site may swallow a Connector sandbox start failure and answer from
// its fallback, so sandboxFailure is consulted after the reads and, when set,
// fails the record as internal rather than letting a success record stand.
func demandReport(work, research readContext, pwd string, sandboxFailure func() error, stdout, stderr io.Writer) int {
	var kinds demandKinds
	err := func() (err error) {
		if kinds.Work.Ready, err = readyCount(work); err != nil {
			return err
		}
		if kinds.Research.Ready, err = readyCount(research); err != nil {
			return err
		}
		kinds.Recover.Ready, err = recoverReady(work, pwd)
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
	if len(args) > 0 {
		return writeDemandFailure(demandConfigError{fmt.Errorf("demand takes no arguments, got %q", args)}, stdout, stderr)
	}
	work, err := newDemandContext(connectors, workKind)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	research, err := newDemandContext(connectors, researchKind)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	pwd, err := os.Getwd()
	if err != nil {
		return writeDemandFailure(demandInternalError{fmt.Errorf("working directory: %w", err)}, stdout, stderr)
	}
	return demandReport(work, research, pwd, connectors.SandboxFailure, stdout, stderr)
}
