package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/testutil"
)

const recoverRecordID = "work:42@x"

// stampPrimaryLog makes num's primary log in dir open with a dispatch_start
// stamp, keeping any content already there: recover settles the prior work
// Dispatch's Record, whose ID only the stamp carries.
func stampPrimaryLog(t *testing.T, dir, num string) string {
	t.Helper()
	path := dispatch.LogPathFor(dir, num)
	prior, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	stamp := hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpDispatchStart, Start: &hostop.DispatchStart{RecordID: recoverRecordID}})
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte(stamp), prior...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func settledLogOps(t *testing.T, path string) []hostop.DispatchSettled {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ops []hostop.DispatchSettled
	for _, line := range strings.Split(string(data), "\n") {
		var ev hostop.Event
		if json.Unmarshal([]byte(line), &ev) == nil && ev.SpindriftOp != nil && ev.SpindriftOp.Settled != nil {
			ops = append(ops, *ev.SpindriftOp.Settled)
		}
	}
	return ops
}

// requireRecoverSettled asserts the log gained exactly one dispatch_settled
// and the last settled report carries the stamp's record_id and outcome.
func requireRecoverSettled(t *testing.T, path, state, reason string, outcome report.Outcome, recs []report.Record) {
	t.Helper()
	ops := settledLogOps(t, path)
	if len(ops) != 1 || ops[0].RecordID != recoverRecordID || ops[0].State != state || ops[0].Reason != reason {
		t.Fatalf("settled ops = %+v, want one %s/%s for %s", ops, state, reason, recoverRecordID)
	}
	var settled []report.Record
	for _, r := range recs {
		if r.Event == report.EventSettled {
			settled = append(settled, r)
		}
	}
	if len(settled) != 1 || settled[0].RecordID != recoverRecordID || settled[0].State != state || settled[0].Outcome != outcome {
		t.Fatalf("settled reports = %+v, want one carrying record_id %s and outcome %q", settled, recoverRecordID, outcome)
	}
}

func TestRecoverQueueScan_ParkAppendsSettled(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	path := stampPrimaryLog(t, x.dir, "42")
	read := testutil.InstallPipeReporter(t)

	if code := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	requireRecoverSettled(t, path, "failed", "relay-failed", report.OutcomeParked, read())
}

func TestRecoverQueueScan_StoppedAfterClaimAppendsSettled(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	path := stampPrimaryLog(t, x.dir, "42")
	read := testutil.InstallPipeReporter(t)

	x.stopOnClaim()
	if code := x.scan(t, x.fc); code != int(exitcode.SignalledStop) {
		t.Fatalf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}

	requireRecoverSettled(t, path, "failed", "stopped", report.OutcomeParked, read())
}

// A recover that lands the prior Dispatch's work settles through the work
// settler's flushSettled with a never-Run Dispatch, so the stamp supplies the
// Record ID.
func TestRecoverQueueScan_LandedAppendsSettledFromStamp(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	path := stampPrimaryLog(t, x.dir, "42")
	read := testutil.InstallPipeReporter(t)

	if code := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	ops := settledLogOps(t, path)
	if len(ops) != 1 || ops[0].RecordID != recoverRecordID || ops[0].State != "complete" {
		t.Fatalf("settled ops = %+v, want one complete for %s", ops, recoverRecordID)
	}
	var settled []report.Record
	for _, r := range read() {
		if r.Event == report.EventSettled {
			settled = append(settled, r)
		}
	}
	if len(settled) != 1 || settled[0].RecordID != recoverRecordID || settled[0].Outcome != report.OutcomeLanded {
		t.Fatalf("settled reports = %+v, want one carrying record_id %s and outcome %q", settled, recoverRecordID, report.OutcomeLanded)
	}
}

// recoverMissFixture is a hand-run recover on issue 42 that misses (no open PR,
// nothing relayed), on an issue that was agent-complete before the workflow's
// claim.
func recoverMissFixture(t *testing.T) (config, *forge.Fake, string) {
	t.Helper()
	c := reconcileConfig()
	c.connectors = driverRuntime(t)
	fc := forge.NewFake(dispatchLabels(c))
	fc.SetIssue(forge.Issue{Number: "42", Labels: []string{c.InProgressLabel}})
	fc.PriorClaimStates = map[string]forge.DispatchState{"42": forge.Complete}
	dir := tempLogDir(t)
	t.Chdir(dir)
	return c, fc, dir
}

func TestRecoverIssue_DeclinedAppendsSettled(t *testing.T) {
	c, fc, dir := recoverMissFixture(t)
	path := stampPrimaryLog(t, dir, "42")
	// The prior Run left its lineage marker, so adopt does not quarantine the
	// stamped log whose record the decline settles.
	if err := os.WriteFile(filepath.Join(dispatch.HostLogDirFor(dir), "issue-42.run-lineage"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	read := testutil.InstallPipeReporter(t)
	ws := testNewSettle(c, fc, testWired(fc), fc)

	if err := recoverIssue(nil, nil, c, fc, fc, capsFor(fc, fc), dir, testFactory(t, dir, nil), ws, ws.Registry(), "42", io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}

	requireRecoverSettled(t, path, "complete", "recover-declined", report.OutcomeLanded, read())
}

// JIRA_LIFECYCLE=status (issue #6353): a refused park settles the log and the
// report transition-refused rather than relay-failed; the comment is pinned in
// the recovery module.
func TestRecoverQueueScan_RefusedParkSettlesDistinctReason(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	path := stampPrimaryLog(t, x.dir, "42")
	read := testutil.InstallPipeReporter(t)
	// The hook runs ahead of each call: the claim is the first, the park the second.
	x.fc.On("TransitionState", func(n int) {
		if n == 2 {
			x.fc.TransitionStateErr = &forge.TransitionRefusedError{Issue: "42", From: "In Progress", To: "Blocked"}
		}
	})

	testutil.CaptureStderr(t, func() { x.run(t) })

	requireRecoverSettled(t, path, "failed", "transition-refused", report.OutcomeParked, read())
}
