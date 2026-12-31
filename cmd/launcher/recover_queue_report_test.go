package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/testutil"
)

func TestRecoverQueueScan_ReportsBoxCIWaitThenSettledComplete(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	read := testutil.InstallPipeReporter(t)

	if code := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	got := read()
	key := dispatchkey.Issue("42")
	if len(got) != 3 {
		t.Fatalf("records = %+v, want box, ci_wait, then settled", got)
	}
	if got[0].Event != report.EventBox || got[0].Key != key || got[0].Phase != report.PhaseRecover {
		t.Errorf("first record = %+v, want box for #42 at phase %q", got[0], report.PhaseRecover)
	}
	if got[1].Event != report.EventCIWait || got[1].Key != key || got[1].PRURL == "" || got[1].PRURL != got[2].PRURL {
		t.Errorf("second record = %+v, want ci_wait for #42 naming the settled PR %q", got[1], got[2].PRURL)
	}
	if got[2].Event != report.EventSettled || got[2].Key != key || got[2].State != forge.Complete.String() || got[2].Outcome != report.OutcomeLanded {
		t.Errorf("third record = %+v, want settled(%s) for #42", got[2], forge.Complete)
	}
}

func TestRecoverQueueScan_ReportsBoxThenSettledFailedOnRelayFailure(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	read := testutil.InstallPipeReporter(t)

	if code := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	got := read()
	key := dispatchkey.Issue("42")
	if len(got) != 2 {
		t.Fatalf("records = %+v, want exactly box then one settled", got)
	}
	if got[0].Event != report.EventBox || got[0].Key != key {
		t.Errorf("first record = %+v, want box for #42", got[0])
	}
	if got[1].Event != report.EventSettled || got[1].Key != key || got[1].State != forge.Failed.String() || got[1].Note == "" || got[1].PRURL != "" {
		t.Errorf("second record = %+v, want settled(%s) with a note and no pr_url for #42", got[1], forge.Failed)
	}
}

func TestRecoverQueueScan_IneligibleScanReportsNothing(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "blocked")
	read := testutil.InstallPipeReporter(t)

	if code := x.run(t); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if got := read(); len(got) != 0 {
		t.Errorf("records = %+v, want none", got)
	}
}

// The daemon spawns `recover --max-jobs 1 --max-parallel 1
// --continuous-dispatch=0`, verb first and flags after; the flags must be
// consumed before the handler picks queue mode, not read as an issue number.
func TestMainRun_Recover_DaemonChildArgvReachesQueueMode(t *testing.T) {
	cmd, err := daemon.ChildCommand(daemon.ChildSpec{
		RepoPath: "/repo", AppAttr: ".#", Revision: strings.Repeat("a", 40), Kind: daemon.KindOf(dispatchkind.Recover),
	})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(cmd.Argv, "--")
	if i < 0 {
		t.Fatalf("argv %v has no -- separator", cmd.Argv)
	}

	var stdout, stderr bytes.Buffer
	code := mainRunT(t, cmd.Argv[i+1:], &stdout, &stderr)

	if code != int(exitcode.ConfigInvalid) {
		t.Errorf("mainRun(%v) code = %d, want %d (queue mode reached bootstrap)", cmd.Argv[i+1:], code, int(exitcode.ConfigInvalid))
	}
	if !strings.Contains(stderr.String(), "--repo-slug") {
		t.Errorf("stderr = %q, want a --repo-slug validation error", stderr.String())
	}
}

func TestRecoverQueueScan_ReportsSettledFailedWhenStoppedAfterClaim(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	read := testutil.InstallPipeReporter(t)

	x.stopOnClaim()
	code := x.scan(t, x.fc)

	if code != int(exitcode.SignalledStop) {
		t.Fatalf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}
	got := read()
	key := dispatchkey.Issue("42")
	if len(got) != 2 {
		t.Fatalf("records = %+v, want box then one settled", got)
	}
	if got[0].Event != report.EventBox || got[0].Key != key {
		t.Errorf("first record = %+v, want box for #42", got[0])
	}
	if got[1].Event != report.EventSettled || got[1].Key != key || got[1].State != forge.Failed.String() {
		t.Errorf("second record = %+v, want settled(%s) for #42", got[1], forge.Failed)
	}
}

// The daemon must see a settled record for every box record even when the
// restore write fails (#3627): the host decided Failed regardless.
func TestRecoverQueueScan_ReportsSettledFailedWhenRestoreAfterStopFails(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	read := testutil.InstallPipeReporter(t)

	x.stopOnClaim()
	it := failRestore{IssueTracker: x.fc}
	if code := x.scan(t, it); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}

	got := read()
	key := dispatchkey.Issue("42")
	if len(got) != 2 {
		t.Fatalf("records = %+v, want box then exactly one settled", got)
	}
	if got[0].Event != report.EventBox || got[0].Key != key {
		t.Errorf("first record = %+v, want box for #42", got[0])
	}
	if got[1].Event != report.EventSettled || got[1].Key != key || got[1].State != forge.Failed.String() {
		t.Errorf("second record = %+v, want settled(%s) for #42", got[1], forge.Failed)
	}
}

func TestRecoverQueueScan_DrainStopDuringFailedSettleReportsOneSettled(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	x.fc.RelayBundleErr = errors.New("relay: boom")
	x.fc.On("RelayBundle", func(int) { x.stop() })
	read := testutil.InstallPipeReporter(t)

	if code := x.scan(t, x.fc); code != int(exitcode.SignalledStop) {
		t.Fatalf("exit = %d, want %d", code, int(exitcode.SignalledStop))
	}

	got := read()
	key := dispatchkey.Issue("42")
	if len(got) != 2 {
		t.Fatalf("records = %+v, want box then exactly one settled", got)
	}
	if got[0].Event != report.EventBox || got[0].Key != key {
		t.Errorf("first record = %+v, want box for #42", got[0])
	}
	if got[1].Event != report.EventSettled || got[1].Key != key || got[1].State != forge.Failed.String() {
		t.Errorf("second record = %+v, want settled(%s) for #42", got[1], forge.Failed)
	}
}

// lockAtBox installs a report pipe whose reader probes the per-issue lock as
// each box record arrives, so the answer is the lock state at record time, not
// after the run. The returned func waits for the first probe and reports
// whether the lock was held.
func lockAtBox(t *testing.T, dir, num string) (heldAtBox func() bool) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	t.Cleanup(func() { w.Close() })
	rep := report.FromEnv(func(k string) string {
		if k == "SPINDRIFT_REPORT_FD" {
			return strconv.Itoa(int(w.Fd()))
		}
		return ""
	}, os.Stderr)
	if rep == nil {
		t.Fatal("report.FromEnv returned nil")
	}
	t.Cleanup(report.Install(rep))

	held := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			var rec report.Record
			if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Event != report.EventBox {
				continue
			}
			release, err := dispatch.ClaimIssue(dir, num)
			if err == nil {
				release()
			}
			select {
			case held <- errors.Is(err, dispatch.ErrIssueClaimed):
			default:
			}
		}
	}()
	return func() bool {
		t.Helper()
		select {
		case h := <-held:
			return h
		case <-time.After(10 * time.Second):
			t.Fatal("no box record arrived")
			return false
		}
	}
}

// awaitOnIssue runs await before every it.Issue call: on the trigger-label
// path the first is adopt's, after the record is sent and before it
// could take the lock itself, so the probe's answer lands there.
type awaitOnIssue struct {
	forge.IssueTracker
	await func()
}

func (a awaitOnIssue) Issue(num string) (forge.Issue, error) {
	a.await()
	return a.IssueTracker.Issue(num)
}

func TestRecoverQueueScan_TriggerLabelRecordIsSentUnderThePerIssueLock(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addLabeled("42")
	x.openPR("42", false)
	heldAtBox := lockAtBox(t, x.dir, "42")
	var held, probed bool
	it := awaitOnIssue{IssueTracker: x.tracker, await: func() {
		if !probed {
			probed, held = true, heldAtBox()
		}
	}}

	if code := x.scan(t, it); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	if !held {
		t.Error("per-issue lock was free when the recover record arrived, want it held")
	}
}

func TestRecoverQueueScan_FailedIssueRecordIsSentUnderThePerIssueLock(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.addFailed(t, "42", "ready")
	heldAtBox := lockAtBox(t, x.dir, "42")
	// RelayBundle is the first fake call after the record, so blocking on the
	// probe there pins the lock to before the record, not just before the settle.
	var held, probed bool
	x.fc.On("RelayBundle", func(int) {
		if !probed {
			probed, held = true, heldAtBox()
		}
	})

	if code := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	if !probed {
		t.Fatal("no relay ran after the record")
	}
	if !held {
		t.Error("per-issue lock was free when the recover record arrived, want it held")
	}
}

// unreviewedWithOpenPR seeds a trigger-labelled issue whose open PR and
// success self-report cannot be vouched for: its manifest stops before the
// land pass, so recover refuses to land it.
func (x *queueRecoverFixture) unreviewedWithOpenPR(t *testing.T) {
	t.Helper()
	x.addLabeled("42")
	x.openPR("42", false)
	x.seedReport(t, "42", forge.AgentBranchName(x.c.BranchPrefix, "42"), "ready")
	manifest := `[{"pass":1,"kind":"implement","outcome_found":true}]`
	if err := os.WriteFile(filepath.Join(x.seedOutbox(t, "42"), passmanifest.FileName), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

// settledRecord is the one settled record in recs, failing the test otherwise.
func settledRecord(t *testing.T, recs []report.Record) report.Record {
	t.Helper()
	var settled []report.Record
	for _, r := range recs {
		if r.Event == report.EventSettled {
			settled = append(settled, r)
		}
	}
	if len(settled) != 1 {
		t.Fatalf("records = %+v, want exactly one settled", recs)
	}
	return settled[0]
}

func TestRecoverQueueScan_ParkedSettledNamesTheOpenPR(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.unreviewedWithOpenPR(t)
	read := testutil.InstallPipeReporter(t)

	if code := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	got := settledRecord(t, read())
	if got.Outcome != report.OutcomeParked || got.PRURL != testReconcilePR {
		t.Errorf("settled = %+v, want parked naming %s", got, testReconcilePR)
	}
}

func TestRecoverQueueScan_DeclinedSettledNamesTheOpenPR(t *testing.T) {
	x := newQueueRecoverFixture(t)
	x.unreviewedWithOpenPR(t)
	x.fc.PriorClaimStates = map[string]forge.DispatchState{"42": forge.Complete}
	read := testutil.InstallPipeReporter(t)

	if code := x.run(t); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	got := settledRecord(t, read())
	if got.State != forge.Complete.String() || got.PRURL != testReconcilePR {
		t.Errorf("settled = %+v, want complete naming %s", got, testReconcilePR)
	}
}
