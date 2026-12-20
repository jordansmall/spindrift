package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/localloop"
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

// classifyDemand is the one place an error becomes a failure record and exit
// code. Any read failure that is neither a configuration problem nor a rate
// limit, authentication included, is the tracker class.
func classifyDemand(err error) (demandError, exitcode.Demand) {
	code := exitcode.DemandTracker
	var reset string
	var rl *forge.RateLimitError
	switch {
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
// internal class, which has no record to carry it.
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
	cfg.SeedScopeOf = localloop.SeedScopeResolver(rc.issueTracker, rc.capabilities)
	return waves.CountReady(cfg, rc.issueTracker, rc.codeForge, batch, nil)
}

// recoverReady is how many agent-failed issues `recover` would take now. It
// is a stub until the recover count is built.
func recoverReady(work readContext) (int, error) {
	return 0, nil
}

// demandReport answers from the already-built per-kind contexts, prints the
// record, and returns the exit code. The first failing read fails the record.
func demandReport(work, research readContext, stdout, stderr io.Writer) int {
	var kinds demandKinds
	var err error
	if kinds.Work.Ready, err = readyCount(work); err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	if kinds.Research.Ready, err = readyCount(research); err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	if kinds.Recover.Ready, err = recoverReady(work); err != nil {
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
// each kind would take now, with no lock, Record store, runner, or claim. The
// research family's labels are fixed names, not operator knobs, so an
// unconfigured research kind is simply a count of zero, never an error.
func cmdDemand(connectors *connectorruntime.Runtime, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		return writeDemandFailure(demandConfigError{fmt.Errorf("demand takes no arguments, got %q", args)}, stdout, stderr)
	}
	work, err := newDemandContext(connectors, dispatchkind.Work)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	research, err := newDemandContext(connectors, dispatchkind.Research)
	if err != nil {
		return writeDemandFailure(err, stdout, stderr)
	}
	return demandReport(work, research, stdout, stderr)
}
