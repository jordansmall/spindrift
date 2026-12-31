package recovery_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/seambundle"
	"spindrift.dev/launcher/internal/seamtest"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/testutil"
)

const draftPR = "https://example.test/pull/77"

var errBoom = errors.New("boom")

var testDrivers = sync.OnceValue(func() *driver.Set { return seamtest.Drivers(seamtest.Strategy()) })

type settledCall struct {
	num   string
	v     settle.Verdict
	note  string
	prURL string
}

// takeFixture is fixture with a Settler that can land a relayed bundle and a
// Taker over it.
type takeFixture struct {
	*fixture
	taker   recovery.Taker
	stop    chan struct{}
	abort   chan struct{}
	settled []settledCall
	records func() []report.Record
}

func newTakeFixture(t *testing.T) *takeFixture {
	t.Helper()
	x := &takeFixture{fixture: newFixture(t), stop: make(chan struct{}), abort: make(chan struct{})}
	x.records = testutil.InstallPipeReporter(t)
	x.fc.CreateDraftPRURL = draftPR
	x.fc.SetCheckStates(draftPR, []forge.RollupState{forge.StatePending, forge.StateSuccess, forge.StateSuccess})

	cf := x.w.CodeForge
	s := settle.New(settle.Config{
		Capabilities:     x.caps(),
		BranchPrefix:     prefix,
		MergeMode:        "immediate",
		MergePollTimeout: 100,
		CompleteLabel:    labels.Complete,
		OutboxDir:        func(num string) string { return dispatch.OutboxDirFor(x.pwd, num) },
	}, x.fc, cf)
	x.w.Settle = s

	drivers := testDrivers()
	drv, err := drivers.New("claude")
	x.must(err)
	f, err := dispatch.NewFactory(dispatch.Config{Kind: "work", Drivers: drivers}, x.pwd, runner.NewFake(), drv, dispatch.RealClock())
	x.must(err)
	t.Cleanup(f.Cleanup)

	x.taker = recovery.Taker{
		Config: x.cfg, Pwd: x.pwd, Tracker: x.fc, CodeForge: cf, Factory: f, Settle: s,
		Terminated:    s.Registry(),
		SettledLabels: []string{labels.Complete, labels.Failed},
		Unlabeler:     x.fc,
		ClaimStrips:   forge.TransitionRemoveLabels(labels, forge.VerdictLabels{}, forge.Dispatchable, forge.InProgress),
		OnSettled: func(num string, v settle.Verdict, st hostop.DispatchSettled) {
			x.settled = append(x.settled, settledCall{num, v, st.Note, st.PRURL})
			settle.RecoverSettled(dispatchkey.Issue(num), "", v, st, drivers)
		},
		Stop: x.stop, Abort: x.abort,
	}
	return x
}

func (x *takeFixture) caps() forge.Capabilities {
	x.t.Helper()
	return forge.ResolveCapabilities(x.w.CodeForge, x.fc, backendRow(x.t), backendRow(x.t))
}

// take plans num and takes the plan, failing the test if it is not takeable.
func (x *takeFixture) take(num string) (recovery.Outcome, error) {
	x.t.Helper()
	return x.taker.Take(x.planFor(num))
}

func (x *takeFixture) labelsOf(num string) []string {
	x.t.Helper()
	iss, err := x.fc.Issue(num)
	x.must(err)
	return iss.Labels
}

// attemptOf is num's attempt record as stored, and whether a file exists.
func (x *takeFixture) attemptOf(num string) (record.Record, bool) {
	x.t.Helper()
	id, err := record.BundleID(x.pwd, num)
	x.must(err)
	_, statErr := os.Stat(record.AttemptPath(x.pwd, num))
	return record.LoadAttempt(x.pwd, num, id), statErr == nil
}

func (x *takeFixture) transitionsTo(to forge.DispatchState) int {
	n := 0
	for _, c := range x.fc.TransitionStateCalls {
		if c.To == to {
			n++
		}
	}
	return n
}

// age moves num's recorded last attempt back so it is no longer backing off.
func (x *takeFixture) age(num string) {
	x.t.Helper()
	rec, _ := x.attemptOf(num)
	rec.Last = time.Now().Add(-48 * time.Hour)
	x.must(rec.Save())
}

func (x *takeFixture) giveUpComments(num string) int {
	n := 0
	for _, c := range x.fc.CommentCalls {
		if c.Num == num && strings.Contains(c.Body, "Auto-recover gave up") {
			n++
		}
	}
	return n
}

func TestTake_RelayableBundleLandsAndClearsItsRecords(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", 1, time.Now().Add(-time.Hour), false)
	x.must(record.LoadRelease(x.pwd, "42").Save())

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Landed || out.Signalled || len(out.Warnings) != 0 {
		t.Errorf("outcome = %+v, want Landed, not signalled, no warnings", out)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the relayed draft PR %q", x.fc.Merged, draftPR)
	}
	if _, err := os.Stat(record.AttemptPath(x.pwd, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("attempt record stat err = %v, want it removed", err)
	}
	if slices.Contains(x.labelsOf("42"), labels.Failed) {
		t.Errorf("labels = %v, want agent-failed gone", x.labelsOf("42"))
	}
}

func TestTake_ReportsBoxAfterTheClaimAndSettledLast(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.On("TransitionState", func(n int) {
		if n == 1 && len(x.fc.TransitionStateCalls) != 0 {
			t.Errorf("claim write already recorded before it ran: %v", x.fc.TransitionStateCalls)
		}
	})

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Landed {
		t.Fatalf("take = %+v, %v; want Landed", out, err)
	}
	if first := x.fc.TransitionStateCalls[0]; first.From != forge.Failed || first.To != forge.InProgress {
		t.Errorf("first transition = %+v, want the Failed->InProgress claim", first)
	}
	var events []string
	for _, r := range x.records() {
		events = append(events, r.Event+"/"+r.Phase)
	}
	if len(events) < 2 || events[0] != "box/"+report.PhaseRecover || !strings.HasPrefix(events[len(events)-1], "settled/") {
		t.Errorf("report records = %v, want box/recover first and settled last", events)
	}
}

func TestTake_FailedLandingParksWithCauseAndBacksOff(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Parked || !strings.HasPrefix(out.Cause, "queue recover could not land the outbox bundle: ") || !strings.Contains(out.Cause, "boom") {
		t.Errorf("outcome = %+v, want Parked with the relay's cause", out)
	}
	rec, ok := x.attemptOf("42")
	if !ok || rec.Count != 1 || !strings.Contains(rec.LastError, "boom") || rec.GaveUp {
		t.Errorf("attempt record = %+v (file %v), want one attempt naming boom", rec, ok)
	}
	if !slices.Contains(x.labelsOf("42"), labels.Failed) {
		t.Errorf("labels = %v, want parked back on agent-failed", x.labelsOf("42"))
	}
	if got := x.planFor("42").Verdict; got != recovery.BackingOff {
		t.Errorf("next verdict = %v, want %v", got, recovery.BackingOff)
	}
	if n := len(x.settled); n != 1 || x.settled[0].note != out.Cause {
		t.Errorf("settled = %+v, want one report carrying the park note", x.settled)
	}
	if x.settled[0].prURL != "" {
		t.Errorf("settled prURL = %q, want none: the relay failed before any PR resolved", x.settled[0].prURL)
	}
	if x.settled[0].v.Reason() != dispatchrecord.ReasonRelayFailed {
		t.Errorf("settled reason = %q, want %q", x.settled[0].v.Reason(), dispatchrecord.ReasonRelayFailed)
	}
}

// nothingRelayed is a Settler whose landing relays nothing and reports no error.
type nothingRelayed struct{ settle.MergeSettler }

func (nothingRelayed) LandRecover(dispatch.Dispatcher, settle.RecoverDecision) (settle.Settlement, error) {
	return settle.Settlement{}, settle.ErrNothingRelayed
}

func TestTake_NothingRelayedParksWithoutACause(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.taker.Settle = nothingRelayed{x.taker.Settle}

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if want := "queue recover could not land the outbox bundle"; out.Result != recovery.Parked || out.Cause != want {
		t.Errorf("outcome = %+v, want Parked with the bare note %q", out, want)
	}
	if rec, _ := x.attemptOf("42"); rec.Count != 1 || rec.LastError != "" {
		t.Errorf("record = %+v, want one attempt with no cause", rec)
	}
}

// A failed attempt with no error of its own must not erase the cause an earlier
// attempt stored: the give-up it triggers still names it.
func TestTake_NothingRelayedKeepsTheEarlierCauseForTheGiveUp(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.taker.Settle = nothingRelayed{x.taker.Settle}
	x.attempts("42", maxTry-1, time.Now().Add(-48*time.Hour), false)
	rec, _ := x.attemptOf("42")
	rec.LastError = "X"
	x.must(rec.Save())

	if _, err := x.take("42"); err != nil {
		t.Fatal(err)
	}

	if body := fmt.Sprint(x.fc.CommentCalls); !strings.Contains(body, "failed with: X.") {
		t.Errorf("comments %q, want the earlier cause X", body)
	}
}

// A multi-line, over-long cause reaches the public comment, the status note and
// the record as a single capped line.
func TestTake_NormalizesTheCause(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errors.New("line one\n\tline two\n" + strings.Repeat("é", 400))

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out.Cause, "\n\t") || !strings.Contains(out.Cause, "line one line two ") {
		t.Errorf("cause = %q, want one line with whitespace collapsed", out.Cause)
	}
	saved, _ := x.attemptOf("42")
	if len(saved.LastError) > 500+len("…") || !strings.HasSuffix(saved.LastError, "…") || !utf8.ValidString(saved.LastError) || strings.ContainsAny(saved.LastError, "\n\t") {
		t.Errorf("stored cause = %q (%d bytes), want a single capped UTF-8 line", saved.LastError, len(saved.LastError))
	}
}

func TestTake_GivesUpOnTheLastAttemptExactlyOnce(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom

	for i := 1; i <= maxTry; i++ {
		out, err := x.take("42")
		if err != nil || out.Result != recovery.Parked {
			t.Fatalf("attempt %d = %+v, %v; want Parked", i, out, err)
		}
		if want := 0; i < maxTry && x.giveUpComments("42") != want {
			t.Errorf("attempt %d posted a give-up comment, want none before the bound", i)
		}
		x.age("42")
	}

	if got := x.giveUpComments("42"); got != 1 {
		t.Errorf("give-up comments = %d, want 1 once the bound is reached", got)
	}
	body := x.fc.CommentCalls[len(x.fc.CommentCalls)-1].Body
	for _, sub := range []string{fmt.Sprintf("%d attempts", maxTry), "spindrift recover 42", "boom"} {
		if !strings.Contains(body, sub) {
			t.Errorf("give-up comment %q missing %q", body, sub)
		}
	}
	if rec, _ := x.attemptOf("42"); !rec.GaveUp || rec.Count != maxTry {
		t.Errorf("attempt record = %+v, want gave up at %d", rec, maxTry)
	}
	if got := x.planFor("42").Verdict; got != recovery.GaveUp {
		t.Errorf("next verdict = %v, want %v", got, recovery.GaveUp)
	}
}

func TestTake_GiveUpPendingPostsTheCommentAndClaimsNothing(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", maxTry, time.Now(), false)

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.NotTaken || out.Reason != recovery.ReasonGiveUpAttempted {
		t.Errorf("outcome = %+v, want NotTaken/GiveUpAttempted", out)
	}
	if got := x.giveUpComments("42"); got != 1 {
		t.Errorf("give-up comments = %d, want 1", got)
	}
	if rec, _ := x.attemptOf("42"); !rec.GaveUp {
		t.Errorf("record = %+v, want GaveUp saved", rec)
	}
	if len(x.fc.TransitionStateCalls) != 0 {
		t.Errorf("transitions = %v, want the issue left on agent-failed", x.fc.TransitionStateCalls)
	}
}

func TestTake_FailedGiveUpPostIsAWarningAndRetriedNextPass(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", maxTry, time.Now(), false)
	x.fc.CommentErr = errBoom

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Reason != recovery.ReasonGiveUpAttempted || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "boom") {
		t.Errorf("outcome = %+v, want GiveUpAttempted with the failed post as a warning", out)
	}
	if rec, _ := x.attemptOf("42"); rec.GaveUp {
		t.Error("record marked GaveUp though the comment failed")
	}
	if got := x.planFor("42").Verdict; got != recovery.GiveUpPending {
		t.Errorf("next verdict = %v, want %v", got, recovery.GiveUpPending)
	}
}

func TestTake_WorkflowPermissionRefusalGivesUpAtOnce(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = forge.ErrWorkflowPermissionDenied

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Parked {
		t.Fatalf("take = %+v, %v; want Parked", out, err)
	}
	if got := x.giveUpComments("42"); got != 1 {
		t.Errorf("give-up comments = %d, want 1 on the first refusal", got)
	}
	if rec, _ := x.attemptOf("42"); !rec.GaveUp || !rec.WorkflowPermissionDenied || rec.Count != 1 {
		t.Errorf("record = %+v, want one attempt that gave up on a workflow permission refusal", rec)
	}
	body := x.fc.CommentCalls[len(x.fc.CommentCalls)-1].Body
	for _, sub := range []string{"Workflows permission", "by hand", "spindrift recover 42"} {
		if !strings.Contains(body, sub) {
			t.Errorf("give-up comment %q missing %q", body, sub)
		}
	}
	if strings.Contains(body, "attempts") {
		t.Errorf("give-up comment %q should not claim exhausted attempts", body)
	}
}

func TestTake_FailedClaimWriteLeavesTheAttemptRecordAsItWas(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", 1, time.Now().Add(-48*time.Hour), false)
	before, _ := x.attemptOf("42")
	x.fc.TransitionStateErrByNum = map[string]error{"42": errBoom}

	_, err := x.take("42")

	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the claim's error", err)
	}
	if after, _ := x.attemptOf("42"); !reflect.DeepEqual(after, before) {
		t.Errorf("attempt record = %+v, want unchanged %+v", after, before)
	}
	if len(x.settled) != 0 || len(x.records()) != 0 {
		t.Errorf("settled %v: nothing was claimed, so nothing is reported", x.settled)
	}
}

func TestTake_FailedParkRestoresThePriorAttemptRecord(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
	}{{"first failure leaves no record", 0}, {"a later failure keeps its count", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addFailed("42")
			if tc.count > 0 {
				x.attempts("42", tc.count, time.Now().Add(-48*time.Hour), false)
			}
			before, hadFile := x.attemptOf("42")
			x.fc.RelayBundleErr = errBoom
			x.fc.On("TransitionState", func(n int) {
				if n == 2 {
					x.fc.TransitionStateErr = errBoom
				}
			})

			out, err := x.take("42")

			if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "park #42") {
				t.Fatalf("err = %v, want the park's error", err)
			}
			if !strings.HasPrefix(out.Cause, "queue recover could not land the outbox bundle: ") || out.Result != recovery.Parked {
				t.Errorf("outcome = %+v, want Parked carrying the status note of the failed park", out)
			}
			after, hasFile := x.attemptOf("42")
			if hasFile != hadFile || !reflect.DeepEqual(after, before) {
				t.Errorf("attempt record = %+v (file %v), want prior %+v (file %v)", after, hasFile, before, hadFile)
			}
			if x.giveUpComments("42") != 0 {
				t.Error("a give-up comment was posted for a park that failed")
			}
		})
	}
}

func TestTake_StalePlanIsNotTaken(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stale  func(x *takeFixture)
		reason recovery.Reason
		count  int
	}{
		{"a live Dispatch took the lock", func(x *takeFixture) {
			release, err := dispatch.ClaimIssue(x.pwd, "42")
			x.must(err)
			t.Cleanup(release)
		}, recovery.ReasonLockHeld, 0},
		{"the label moved", func(x *takeFixture) {
			x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{labels.Dispatchable}})
		}, recovery.ReasonNotFailed, 0},
		{"another recover spent an attempt", func(x *takeFixture) {
			x.attempts("42", 1, time.Now(), false)
		}, recovery.ReasonBackingOff, 1},
		{"another recover gave up", func(x *takeFixture) {
			x.attempts("42", maxTry, time.Now(), true)
		}, recovery.ReasonGaveUp, 0},
		{"another actor claimed it", func(x *takeFixture) {
			x.fc.TransitionStateErr = forge.ErrAlreadyClaimed
		}, recovery.ReasonAlreadyClaimed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addFailed("42")
			p := x.planFor("42")
			tc.stale(x)
			before, hadFile := x.attemptOf("42")

			out, err := x.taker.Take(p)

			if err != nil {
				t.Fatal(err)
			}
			if out.Result != recovery.NotTaken || out.Reason != tc.reason || out.Count != tc.count {
				t.Errorf("outcome = %+v, want NotTaken/%v count %d", out, tc.reason, tc.count)
			}
			if after, hasFile := x.attemptOf("42"); hasFile != hadFile || !reflect.DeepEqual(after, before) {
				t.Errorf("attempt record = %+v, want unchanged %+v", after, before)
			}
			if x.transitionsTo(forge.Failed) != 0 || len(x.settled) != 0 || x.giveUpComments("42") != 0 {
				t.Errorf("stale plan wrote: transitions=%v settled=%v", x.fc.TransitionStateCalls, x.settled)
			}
		})
	}
}

func TestTake_StopBeforeTheClaimTouchesNothing(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	p := x.planFor("42")
	close(x.stop)

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped", out, err)
	}
	if len(x.fc.TransitionStateCalls) != 0 || len(x.fc.CommentCalls) != 0 || len(x.records()) != 0 {
		t.Errorf("a stop before the claim wrote: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
	}
	if _, ok := x.attemptOf("42"); ok {
		t.Error("attempt record written by a stopped take")
	}
}

func TestTake_AbortReclaimingTheLandingParksNothing(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom
	x.abortDuring("RelayBundle", "42")
	p := x.planFor("42")

	out, err := x.taker.Take(p)

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Stopped {
		t.Fatalf("outcome = %+v, want Stopped: the abort reclaimed the issue, which wins over the failed landing", out)
	}
	if !x.taker.Terminated.Marked("42", settle.RecoverGen) {
		t.Error("registry does not mark #42, so the abort did not reclaim it")
	}
	if x.transitionsTo(forge.Failed) != 0 || len(x.settled) != 0 {
		t.Errorf("a reclaimed landing was parked: transitions=%v settled=%v", x.fc.TransitionStateCalls, x.settled)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Dispatchable) || slices.Contains(got, labels.Failed) || slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want reclaimed to dispatchable alone", got)
	}
	if _, ok := x.attemptOf("42"); ok {
		t.Error("attempt record written for a reclaimed landing")
	}
}

func TestTake_RefusesAPlanThatIsNotAFailedTake(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeled("7")
	x.addFailed("8")
	x.attempts("8", 1, time.Now(), false)
	// A Labeled plan is takeable now, so #7's is made one nobody takes.
	plan7 := x.planFor("7")
	plan7.Verdict = recovery.LockHeld

	for _, num := range []string{"7", "8"} {
		p := x.planFor(num)
		if num == "7" {
			p = plan7
		}
		if _, err := x.taker.Take(p); err == nil {
			t.Errorf("#%s: Take accepted a plan that is not takeable", num)
		}
	}
	if len(x.fc.TransitionStateCalls) != 0 {
		t.Errorf("transitions = %v, want none", x.fc.TransitionStateCalls)
	}
}

func backendRow(t *testing.T) backend.Descriptor {
	t.Helper()
	row, ok := backend.ByName("github")
	if !ok {
		t.Fatal("backend row github not found")
	}
	return row
}

func TestTake_CarriesEvidenceReadErrorsFromPlanningAsWarnings(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", 1, time.Now().Add(-time.Hour), false)
	manifest := filepath.Join(dispatch.OutboxDirFor(x.pwd, "42"), passmanifest.FileName)
	x.must(os.MkdirAll(dispatch.OutboxDirFor(x.pwd, "42"), 0o755))
	x.must(os.WriteFile(manifest, []byte("{not json"), 0o644))

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if len(out.Warnings) == 0 || !strings.HasPrefix(out.Warnings[0], "#42: pass-manifest scan: ") {
		t.Errorf("warnings = %q, want the pass-manifest scan error first", out.Warnings)
	}
}

func TestTake_HoldsBackPlanningWarningsUntilTheClaimIsHeld(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", 1, time.Now().Add(-time.Hour), false)
	x.must(os.MkdirAll(dispatch.OutboxDirFor(x.pwd, "42"), 0o755))
	x.must(os.WriteFile(filepath.Join(dispatch.OutboxDirFor(x.pwd, "42"), passmanifest.FileName), []byte("{not json"), 0o644))
	p := x.planFor("42")
	release, err := dispatch.ClaimIssue(x.pwd, "42")
	x.must(err)
	t.Cleanup(release)

	out, err := x.taker.Take(p)

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.NotTaken || out.Reason != recovery.ReasonLockHeld || len(out.Warnings) != 0 {
		t.Errorf("outcome = %+v, want NotTaken/LockHeld with no warnings", out)
	}
}

// addStrandedBundle seeds a stranded issue (marker, no claim time) whose Box
// left a bundle; ready adds the success self-report the strict gate needs.
func (x *takeFixture) addStrandedBundle(num string, ready bool) {
	x.addStranded(num, time.Now().Add(-time.Hour))
	x.seedBundle(num, ready)
}

// seedBundle leaves num's Box bundle in the outbox, with a success self-report
// when ready.
func (x *takeFixture) seedBundle(num string, ready bool) {
	outbox := dispatch.OutboxDirFor(x.pwd, num)
	x.must(os.MkdirAll(outbox, 0o755))
	x.must(os.WriteFile(filepath.Join(outbox, seambundle.FileName), []byte("bundle"), 0o644))
	if !ready {
		return
	}
	logs := dispatch.HostLogDirFor(x.pwd)
	x.must(os.WriteFile(filepath.Join(logs, "issue-"+num+".run-lineage"), nil, 0o644))
	report := "SPINDRIFT_OUTCOME: issue=" + num + " landing=" + prefix + num + " status=ready\n"
	x.must(os.WriteFile(filepath.Join(logs, "issue-"+num+".log"), []byte(report), 0o644))
}

// releaseOf is num's release record as stored, and whether a file exists.
func (x *takeFixture) releaseOf(num string) (record.Record, bool) {
	x.t.Helper()
	_, err := os.Stat(record.ReleasePath(x.pwd, num))
	return record.LoadRelease(x.pwd, num), err == nil
}

func (x *takeFixture) seedRelease(num string, count int) {
	x.t.Helper()
	rec := record.LoadRelease(x.pwd, num)
	rec.Count, rec.Last = count, time.Now().Add(-48*time.Hour)
	x.must(rec.Save())
}

func (x *takeFixture) commentsOn(num, substr string) int {
	n := 0
	for _, c := range x.fc.CommentCalls {
		if c.Num == num && strings.Contains(c.Body, substr) {
			n++
		}
	}
	return n
}

func TestTakeStranded_LandsAnOpenPRAndClearsTheReleaseRecord(t *testing.T) {
	x := newTakeFixture(t)
	x.addStranded("42", time.Now().Add(-time.Hour))
	x.fc.SetPR(prefix+"42", forge.PR{URL: draftPR})
	x.fc.SetDraft(draftPR, false)
	x.seedRelease("42", 1)

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Landed || out.Signalled || len(out.Warnings) != 0 {
		t.Errorf("outcome = %+v, want Landed, not signalled, no warnings", out)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the open PR %q", x.fc.Merged, draftPR)
	}
	if _, has := x.releaseOf("42"); has {
		t.Error("release record kept after a landing")
	}
}

func TestTakeStranded_ARedOpenPRIsLeftUnmerged(t *testing.T) {
	x := newTakeFixture(t)
	x.addStranded("42", time.Now().Add(-time.Hour))
	x.fc.SetPR(prefix+"42", forge.PR{URL: draftPR})
	x.fc.SetDraft(draftPR, false)
	x.fc.SetCheckStates(draftPR, []forge.RollupState{forge.StateFailure})

	out, err := x.take("42")

	if err != nil {
		t.Fatalf("take = %+v, %v; want a nil error: the gate's result is expressed through labels", out, err)
	}
	if x.fc.Merged != "" {
		t.Errorf("merged = %q, want no merge of a red PR", x.fc.Merged)
	}
}

func TestTakeStranded_RelaysABundleWithASuccessReport(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.seedRelease("42", 1)

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Landed {
		t.Fatalf("take = %+v, %v; want Landed", out, err)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the relayed draft PR %q", x.fc.Merged, draftPR)
	}
	if _, has := x.releaseOf("42"); has {
		t.Error("release record kept after a landing")
	}
}

func TestTakeStranded_NothingToSalvageIsReleasedAndBackedOff(t *testing.T) {
	x := newTakeFixture(t)
	x.addStranded("42", time.Now().Add(-time.Hour))

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	wantCause := "no open PR on " + prefix + "42 and no bundle with a success self-report to relay"
	if out.Result != recovery.Released || out.Cause != wantCause {
		t.Errorf("outcome = %+v, want Released with cause %q", out, wantCause)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Dispatchable) || slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want released to %q", got, labels.Dispatchable)
	}
	if rec, has := x.releaseOf("42"); !has || rec.Count != 1 || rec.Last.IsZero() {
		t.Errorf("release record = %+v (file %v), want Count 1 and a stamped Last", rec, has)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonReleased || x.settled[0].note != wantCause {
		t.Errorf("settled = %+v, want one released report with the cause", x.settled)
	}
	if x.commentsOn("42", "released this issue") != 1 || len(x.fc.CommentCalls) != 1 {
		t.Errorf("comments = %+v, want exactly the release comment", x.fc.CommentCalls)
	}
}

func TestTakeStranded_AStrandThatReachesTheBoundParksAndClearsTheRecord(t *testing.T) {
	x := newTakeFixture(t)
	x.addStranded("42", time.Now().Add(-time.Hour))
	x.seedRelease("42", maxTry-1)

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Parked || !strings.HasPrefix(out.Cause, "no open PR on "+prefix+"42") {
		t.Errorf("outcome = %+v, want Parked with the no-open-PR cause", out)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.Dispatchable) {
		t.Errorf("labels = %v, want parked on %q", got, labels.Failed)
	}
	if x.commentsOn("42", "stopped before settling on 3 consecutive runs") != 1 {
		t.Errorf("comments = %+v, want the strand-count park comment", x.fc.CommentCalls)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonRelayFailed || !strings.Contains(x.settled[0].note, out.Cause) {
		t.Errorf("settled = %+v, want one relay-failed report carrying the cause", x.settled)
	}
	if _, has := x.releaseOf("42"); has {
		t.Error("release record kept after a park")
	}
}

func TestTakeStranded_AFailedTrackerWriteRestoresTheReleaseRecord(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int // the record before the take
		want  string
	}{
		{"release, first strand leaves no record", 0, "release #42"},
		{"release, a later strand keeps its count", 1, "release #42"},
		{"park at the bound keeps the prior count", maxTry - 1, "park #42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addStranded("42", time.Now().Add(-time.Hour))
			if tc.count > 0 {
				x.seedRelease("42", tc.count)
			}
			before, hadFile := x.releaseOf("42")
			x.fc.TransitionStateErr = errBoom

			out, err := x.take("42")

			if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want the %s write's error", err, tc.want)
			}
			if out.Result == recovery.Released || out.Result == recovery.Parked {
				t.Errorf("outcome = %+v, want no verdict for a failed write", out)
			}
			after, hasFile := x.releaseOf("42")
			if hasFile != hadFile || !reflect.DeepEqual(after, before) {
				t.Errorf("release record = %+v (file %v), want prior %+v (file %v)", after, hasFile, before, hadFile)
			}
			if len(x.fc.CommentCalls) != 0 {
				t.Errorf("comments = %+v, want none for a failed write", x.fc.CommentCalls)
			}
		})
	}
}

func TestTakeStranded_StopBeforeTheClaimLeavesTheIssueStranded(t *testing.T) {
	for _, sig := range []string{"stop", "abort"} {
		t.Run(sig, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addStranded("42", time.Now().Add(-time.Hour))
			p := x.planFor("42")
			marker := filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-42.claim")
			before, err := os.ReadFile(marker)
			x.must(err)
			if sig == "stop" {
				close(x.stop)
			} else {
				close(x.abort)
			}

			out, err := x.taker.Take(p)

			if err != nil || out.Result != recovery.Stopped || out.Cause != "" {
				t.Fatalf("take = %+v, %v; want Stopped with no cause", out, err)
			}
			if got := x.labelsOf("42"); !slices.Equal(got, []string{labels.InProgress}) {
				t.Errorf("labels = %v, want untouched", got)
			}
			if after, err := os.ReadFile(marker); err != nil || string(after) != string(before) {
				t.Errorf("marker = %q (err %v), want the original %q: the issue must stay stranded", after, err, before)
			}
			if _, has := x.releaseOf("42"); has || len(x.fc.TransitionStateCalls) != 0 || len(x.fc.CommentCalls) != 0 || len(x.records()) != 0 {
				t.Errorf("a stop before the claim wrote: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
			}
		})
	}
}

func TestTakeStranded_StopAfterTheFirstCheckpointParksAsStoppedNotReleased(t *testing.T) {
	x := newTakeFixture(t)
	x.addStranded("42", time.Now().Add(-time.Hour))
	x.seedRelease("42", 1)
	before, _ := x.releaseOf("42")
	p := x.planFor("42")
	x.stopDuring("OpenPRForBranch")

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Stopped || out.Cause != "stopped before recover finished" {
		t.Fatalf("take = %+v, %v; want Stopped carrying the stopped cause", out, err)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.Dispatchable) {
		t.Errorf("labels = %v, want parked on %q and not released", got, labels.Failed)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonStopped {
		t.Errorf("settled = %+v, want one stopped report", x.settled)
	}
	if after, _ := x.releaseOf("42"); !reflect.DeepEqual(after, before) {
		t.Errorf("release record = %+v, want untouched %+v", after, before)
	}
}

func TestTakeStranded_AStalePlanIsNotTaken(t *testing.T) {
	for _, tc := range []struct {
		name       string
		stale      func(x *takeFixture)
		reason     recovery.Reason
		liveHolder bool // the lock's holder owns the marker, so a skip leaves it
	}{
		{"a live Dispatch took the lock", func(x *takeFixture) {
			release, err := dispatch.ClaimIssue(x.pwd, "42")
			x.must(err)
			t.Cleanup(release)
		}, recovery.ReasonLockHeld, true},
		{"the issue left in-progress", func(x *takeFixture) {
			x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{labels.Dispatchable}})
		}, recovery.ReasonNotInProgress, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addStranded("42", time.Now().Add(-time.Hour))
			p := x.planFor("42")
			tc.stale(x)

			out, err := x.taker.Take(p)

			if err != nil || out.Result != recovery.NotTaken || out.Reason != tc.reason {
				t.Fatalf("take = %+v, %v; want NotTaken/%v", out, err, tc.reason)
			}
			if len(x.fc.TransitionStateCalls) != 0 || len(x.fc.CommentCalls) != 0 || len(x.settled) != 0 {
				t.Errorf("stale plan wrote: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
			}
			if n := len(x.records()); n != 0 {
				t.Errorf("stale plan reported %d records, want no recover record", n)
			}
			_, markerErr := os.Stat(filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-42.claim"))
			if present := markerErr == nil; present != tc.liveHolder {
				t.Errorf("marker present = %v, want %v", present, tc.liveHolder)
			}
			if !tc.liveHolder {
				release, err := dispatch.ClaimIssue(x.pwd, "42")
				if err != nil {
					t.Fatalf("lock still held after the skip: %v", err)
				}
				release()
			}
		})
	}
}

func TestTakeStranded_AFailedRelayParksWithTheMissAndTheRetryHint(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.fc.RelayBundleErr = errBoom

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Parked || out.Miss != recovery.MissRelayFailed || !errors.Is(out.MissErr, errBoom) {
		t.Errorf("outcome = %+v, want Parked after a relay miss carrying its error", out)
	}
	if !strings.HasPrefix(out.Cause, "issue 42: ") || !strings.Contains(out.Cause, "boom") {
		t.Errorf("cause = %q, want the normalized relay error", out.Cause)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want parked on %q", got, labels.Failed)
	}
	if x.commentsOn("42", "run `spindrift recover 42` to try recover again, or `ready-for-agent`") != 1 {
		t.Errorf("comments = %+v, want one park comment naming the hand-run and the dispatch label", x.fc.CommentCalls)
	}
}

func TestTakeStranded_AMissOnAnIssueNoLongerInProgressIsSettled(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.fc.RelayBundleErr = errBoom
	x.fc.On("RelayBundle", func(int) {
		x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{labels.Complete}})
	})

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Settled || out.Miss != recovery.MissRelayFailed {
		t.Errorf("outcome = %+v, want Settled after a relay miss", out)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Complete) || slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want left on %q and not parked", got, labels.Complete)
	}
	if len(x.settled) != 0 || len(x.fc.CommentCalls) != 0 {
		t.Errorf("settled = %+v, comments = %+v, want nothing written for a settled issue", x.settled, x.fc.CommentCalls)
	}
}

func TestTakeStranded_AnUnreviewedRunParksWithMissUnreviewed(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	manifest := `[{"pass":1,"kind":"implement","outcome_found":true}]`
	x.must(os.WriteFile(filepath.Join(dispatch.OutboxDirFor(x.pwd, "42"), passmanifest.FileName), []byte(manifest), 0o644))

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Parked || out.Miss != recovery.MissUnreviewed {
		t.Errorf("outcome = %+v, want Parked with MissUnreviewed", out)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want parked on %q", got, labels.Failed)
	}
	if len(x.fc.RelayBundleCalls) != 0 {
		t.Errorf("relay calls = %+v, want an unreviewed run never relayed", x.fc.RelayBundleCalls)
	}
	if _, has := x.releaseOf("42"); has {
		t.Error("release record written for a parked unreviewed run, want none")
	}
}

func TestTakeStranded_ABundleWithoutASuccessReportIsReleasedNotRelayed(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", false)

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Released || strings.Contains(out.Cause, "no relayed bundle") {
		t.Errorf("outcome = %+v, want Released with a cause that does not claim there was no bundle", out)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Dispatchable) || slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want released to %q", got, labels.Dispatchable)
	}
	if len(x.fc.RelayBundleCalls) != 0 {
		t.Errorf("relay calls = %+v, want none: the strict gate needs a success report", x.fc.RelayBundleCalls)
	}
	if len(x.fc.CommentCalls) != 1 || strings.Contains(x.fc.CommentCalls[0].Body, "no relayed bundle") {
		t.Errorf("comments = %+v, want one that does not claim there was no bundle", x.fc.CommentCalls)
	}
	if rec, _ := x.releaseOf("42"); rec.Count != 1 {
		t.Errorf("release record = %+v, want Count 1", rec)
	}
}

// A relay that opens nothing without error is a failed relay, not nothing to
// salvage: the bundle carried a success report, so releasing the issue would
// redispatch it over its work (issue #8462).
func TestTakeStranded_ARelayThatOpensNothingParksNotReleases(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.taker.Settle = nothingRelayed{x.taker.Settle}

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Parked || out.Miss != recovery.MissNoPR {
		t.Errorf("outcome = %+v, want Parked after a MissNoPR", out)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.Dispatchable) || slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want parked on %q and not released", got, labels.Failed)
	}
	if x.commentsOn("42", "run `spindrift recover 42` to try recover again") != 1 || len(x.fc.CommentCalls) != 1 {
		t.Errorf("comments = %+v, want one park comment naming the hand-run", x.fc.CommentCalls)
	}
	if _, has := x.releaseOf("42"); has {
		t.Error("release record written for a parked relay, want none")
	}
}

func TestTakeStranded_NothingToSalvageOnAnIssueThatWasCompleteRestoresComplete(t *testing.T) {
	x := newTakeFixture(t)
	x.addStranded("42", time.Now().Add(-time.Hour))
	x.taker.PriorClaim = priorComplete{}

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Declined {
		t.Errorf("outcome = %+v, want Declined", out)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Complete) || slices.Contains(got, labels.Dispatchable) {
		t.Errorf("labels = %v, want %q restored and %q not set", got, labels.Complete, labels.Dispatchable)
	}
	if _, has := x.releaseOf("42"); has {
		t.Error("release record written for a restored complete issue, want none")
	}
}

// The recover record is the host's signal that a launcher owns the issue, so
// the lock and a freshly stamped marker must already be in place when it is
// written, and both must be gone once the take returns.
func TestTakeStranded_ReportsBoxUnderTheLockAndAFreshMarker(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedNoClaimTime("42")
	x.openPR("42")
	p := x.planFor("42")
	if before, err := dispatch.ClaimMarkerTime(x.pwd, "42"); err != nil || !before.IsZero() {
		t.Fatalf("seeded marker claim time = %v (err %v), want the zero time", before, err)
	}

	r, w, err := os.Pipe()
	x.must(err)
	t.Cleanup(func() { r.Close() })
	t.Cleanup(func() { w.Close() })
	t.Cleanup(report.Install(report.FromEnv(func(string) string { return fmt.Sprint(int(w.Fd())) }, os.Stderr)))

	type seen struct {
		locked, marker bool
		claimed        time.Time
		err            error
	}
	got := make(chan seen, 1)
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			var rec report.Record
			if err := json.Unmarshal(sc.Bytes(), &rec); err != nil || rec.Event != report.EventBox || rec.Phase != report.PhaseRecover {
				continue
			}
			var s seen
			release, claimErr := dispatch.ClaimIssue(x.pwd, "42")
			if claimErr == nil {
				release()
			}
			s.locked = errors.Is(claimErr, dispatch.ErrIssueClaimed)
			s.marker, s.err = dispatch.ClaimMarkerPresent(x.pwd, "42")
			if s.err == nil {
				s.claimed, s.err = dispatch.ClaimMarkerTime(x.pwd, "42")
			}
			got <- s
			return
		}
	}()
	// The take is parked on its first PR lookup, after the record, until the
	// reader has looked.
	var res seen
	x.fc.On("OpenPRForBranch", func(int) {
		select {
		case res = <-got:
		case <-time.After(10 * time.Second):
			t.Error("no recover record reached the report pipe")
		}
	})

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Landed {
		t.Fatalf("take = %+v, %v; want Landed", out, err)
	}
	if res.err != nil || !res.locked || !res.marker || res.claimed.IsZero() {
		t.Errorf("at the recover record: lock held = %v, marker present = %v, claim time = %v (err %v), want a lock and a freshly stamped marker", res.locked, res.marker, res.claimed, res.err)
	}
	if present, _ := dispatch.ClaimMarkerPresent(x.pwd, "42"); present {
		t.Error("claim marker left behind after the adopt settled")
	}
	release, err := dispatch.ClaimIssue(x.pwd, "42")
	if err != nil {
		t.Fatalf("lock still held after the take: %v", err)
	}
	release()
}

// stopDuring closes the Stop signal the first time the fake's method runs.
func (x *takeFixture) stopDuring(method string) {
	x.fc.On(method, func(int) {
		select {
		case <-x.stop:
		default:
			close(x.stop)
		}
	})
}

// abortDuring fires the abort from the fake's method and waits for the gate to
// reclaim the issue. The abort must land while the landing is still in flight,
// or the gate sees nothing to reclaim.
func (x *takeFixture) abortDuring(method, num string) {
	x.fc.On(method, x.abortAndAwaitReclaim(num))
}

// abortAndAwaitReclaim is abortDuring's hook, also usable on a settle.Fake.
func (x *takeFixture) abortAndAwaitReclaim(num string) func(int) {
	return func(int) {
		close(x.abort)
		for deadline := time.Now().Add(5 * time.Second); !x.taker.Terminated.Marked(num, settle.RecoverGen) && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
	}
}

func TestTakeStranded_AnAbortReclaimingASuccessfulLandingWinsOverItsVerdict(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.seedRelease("42", 1)
	before, _ := x.releaseOf("42")
	x.abortDuring("RelayBundle", "42")
	p := x.planFor("42")

	out, err := x.taker.Take(p)

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Stopped {
		t.Fatalf("outcome = %+v, want Stopped: the abort reclaimed the issue, which wins over the successful landing", out)
	}
	if !x.taker.Terminated.Marked("42", settle.RecoverGen) {
		t.Error("registry does not mark #42, so the abort did not reclaim it")
	}
	if x.transitionsTo(forge.Failed) != 0 || len(x.settled) != 0 {
		t.Errorf("a reclaimed landing was parked: transitions=%v settled=%v", x.fc.TransitionStateCalls, x.settled)
	}
	if after, _ := x.releaseOf("42"); !reflect.DeepEqual(after, before) {
		t.Errorf("release record = %+v, want untouched %+v", after, before)
	}
}

func TestTakeStranded_AStopDuringAFailedLandingParksAsStopped(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.seedRelease("42", 1)
	before, _ := x.releaseOf("42")
	x.fc.RelayBundleErr = errBoom
	x.stopDuring("RelayBundle")
	p := x.planFor("42")

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Stopped || out.Cause != "stopped before recover finished" {
		t.Fatalf("take = %+v, %v; want Stopped carrying the stopped cause", out, err)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.Dispatchable) {
		t.Errorf("labels = %v, want parked on %q and not released", got, labels.Failed)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonStopped {
		t.Errorf("settled = %+v, want one stopped report", x.settled)
	}
	if after, _ := x.releaseOf("42"); !reflect.DeepEqual(after, before) {
		t.Errorf("release record = %+v, want untouched %+v", after, before)
	}
}

func TestTakeStranded_AStopDuringASuccessfulLandingLandsAndSignals(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.seedRelease("42", 1)
	x.stopDuring("RelayBundle")
	p := x.planFor("42")

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Landed || !out.Signalled {
		t.Fatalf("take = %+v, %v; want Landed and Signalled", out, err)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the relayed draft PR %q", x.fc.Merged, draftPR)
	}
	if _, has := x.releaseOf("42"); has {
		t.Error("release record kept after a landing")
	}
}

type priorComplete struct{}

func (priorComplete) PriorClaimState(string) (forge.DispatchState, bool, error) {
	return forge.Complete, true, nil
}

func TestTakeStranded_AMissOnAnIssueThatWasCompleteRestoresComplete(t *testing.T) {
	x := newTakeFixture(t)
	x.addStrandedBundle("42", true)
	x.fc.RelayBundleErr = errBoom
	x.taker.PriorClaim = priorComplete{}

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Declined || out.Miss != recovery.MissRelayFailed || !strings.HasPrefix(out.Cause, "issue 42: ") {
		t.Errorf("outcome = %+v, want Declined after a relay miss, carrying the original error", out)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Complete) || slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want %q restored and not parked", got, labels.Complete)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonRecoverDeclined {
		t.Errorf("settled = %+v, want one recover-declined report", x.settled)
	}
}

// addLabeledWith seeds a Labeled issue wearing the trigger plus extra labels.
func (x *takeFixture) addLabeledWith(num string, extra ...string) {
	x.fc.SetIssue(forge.Issue{Number: num, Labels: append([]string{trigger}, extra...)})
}

func (x *takeFixture) openPR(num string) {
	x.fc.SetPR(prefix+num, forge.PR{URL: draftPR})
	x.fc.SetDraft(draftPR, false)
}

func TestTakeLabeled_AStopDuringASuccessfulLandingLandsAndSignals(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42")
	x.openPR("42")
	p := x.planFor("42")
	// adopt resolves the open PR before landing, so a stop on OpenPRForBranch
	// would park the take before it lands; wait for the landing's poll of the checks.
	x.stopDuring("CheckState")

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Landed || !out.Signalled {
		t.Fatalf("take = %+v, %v; want Landed and Signalled", out, err)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the open PR %q", x.fc.Merged, draftPR)
	}
	if got := x.labelsOf("42"); slices.Contains(got, trigger) {
		t.Errorf("labels = %v, want %q stripped", got, trigger)
	}
}

func TestTakeLabeled_LandsAnOpenPRAndClearsTheTriggerAndStaleLabels(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42", labels.Failed, labels.Dispatchable)
	x.openPR("42")

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Landed || out.Signalled {
		t.Errorf("outcome = %+v, want Landed, not signalled", out)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the open PR %q", x.fc.Merged, draftPR)
	}
	got := x.labelsOf("42")
	for _, gone := range []string{trigger, labels.Failed, labels.Dispatchable} {
		if slices.Contains(got, gone) {
			t.Errorf("labels = %v, want %q stripped", got, gone)
		}
	}
}

func TestTakeLabeled_AnIssueAlreadyInProgressIsStillAdoptedWithItsStaleLabelsStripped(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42", labels.InProgress, labels.Complete, labels.Failed)

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Parked {
		t.Errorf("outcome = %+v, want Parked: nothing to land", out)
	}
	got := x.labelsOf("42")
	if slices.Contains(got, labels.Complete) || slices.Contains(got, trigger) {
		t.Errorf("labels = %v, want %q and the trigger stripped", got, labels.Complete)
	}
	if !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want parked on %q only", got, labels.Failed)
	}
}

func TestTakeLabeled_AFailedSettledLabelStripKeepsTheIssueInProgress(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42", labels.InProgress, labels.Complete)
	x.openPR("42")
	// The trigger removal precedes the claim; fail every later RemoveLabels.
	x.fc.On("TransitionState", func(int) { x.fc.RemoveLabelsErr = errors.New("tracker: 502") })

	_, err := x.take("42")

	if err == nil || !strings.Contains(err.Error(), "clear settled labels") {
		t.Fatalf("err = %v, want one wrapping \"clear settled labels\"", err)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want %q kept", got, labels.InProgress)
	}
	if x.fc.Merged != "" {
		t.Errorf("merged = %q, want nothing landed", x.fc.Merged)
	}
}

func TestTakeLabeled_AFailedClaimKeepsTheSettledLabel(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42", labels.Failed)
	x.fc.TransitionStateErr = errors.New("tracker: 502")

	_, err := x.take("42")

	if err == nil || !strings.Contains(err.Error(), "claim #42") {
		t.Fatalf("err = %v, want a claim error", err)
	}
	if got := x.labelsOf("42"); slices.Contains(got, trigger) || !slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want the trigger gone and %q kept", got, labels.Failed)
	}
}

func TestTakeLabeled_AHeldLockIsNotTakenAndKeepsTheTrigger(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42", labels.InProgress)
	x.openPR("42")
	p := x.planFor("42")
	release, err := dispatch.ClaimIssue(x.pwd, "42")
	x.must(err)
	defer release()

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.NotTaken || out.Reason != recovery.ReasonLockHeld {
		t.Fatalf("take = %+v, %v; want NotTaken on a held lock", out, err)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, trigger) || len(x.fc.TransitionStateCalls) != 0 {
		t.Errorf("labels = %v, transitions = %v, want the trigger left for the next scan", got, x.fc.TransitionStateCalls)
	}
}

func TestTakeLabeled_NothingToLandParksWithTheTriggerAsRetryHint(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42", labels.InProgress)

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	if out.Result != recovery.Parked || out.Miss != recovery.MissNoPR {
		t.Errorf("outcome = %+v, want Parked after a no-PR miss", out)
	}
	got := x.labelsOf("42")
	if !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.InProgress) || slices.Contains(got, trigger) {
		t.Errorf("labels = %v, want parked on %q with in-progress and trigger gone", got, labels.Failed)
	}
	bodies := x.fc.CommentBodies("42")
	if len(bodies) != 1 {
		t.Fatalf("comments = %v, want exactly one", bodies)
	}
	for _, want := range []string{"did not land", "no open PR", "re-apply `" + trigger + "` to try recover again, or `" + labels.Dispatchable + "`"} {
		if !strings.Contains(bodies[0], want) {
			t.Errorf("comment = %q, want it to mention %q", bodies[0], want)
		}
	}
	if _, err := os.Stat(record.AttemptPath(x.pwd, "42")); err == nil {
		t.Error("a Labeled park wrote an attempt record")
	}
}

func TestTakeLabeled_StopBeforeTheTakeTouchesNothing(t *testing.T) {
	for _, sig := range []string{"stop", "abort"} {
		t.Run(sig, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addLabeledWith("42", labels.InProgress)
			p := x.planFor("42")
			if sig == "stop" {
				close(x.stop)
			} else {
				close(x.abort)
			}

			out, err := x.taker.Take(p)

			if err != nil || out.Result != recovery.Stopped || out.Cause != "" {
				t.Fatalf("take = %+v, %v; want Stopped with no cause", out, err)
			}
			if got := x.labelsOf("42"); !slices.Contains(got, trigger) || !slices.Contains(got, labels.InProgress) || len(got) != 2 {
				t.Errorf("labels = %v, want untouched", got)
			}
			if len(x.fc.TransitionStateCalls) != 0 || len(x.fc.CommentCalls) != 0 {
				t.Errorf("a stop before the take wrote: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
			}
		})
	}
}

func TestTakeLabeled_StopOnTheClaimParksAsStoppedWithAComment(t *testing.T) {
	x := newTakeFixture(t)
	x.addLabeledWith("42")
	p := x.planFor("42")
	x.fc.On("TransitionState", func(n int) {
		if n == 1 {
			close(x.stop)
		}
	})

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Stopped || out.Cause != "stopped before recover finished" {
		t.Fatalf("take = %+v, %v; want Stopped carrying the stopped cause", out, err)
	}
	got := x.labelsOf("42")
	if !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want parked on %q", got, labels.Failed)
	}
	bodies := x.fc.CommentBodies("42")
	if len(bodies) != 1 || !strings.Contains(bodies[0], "stopped before recover finished") || !strings.Contains(bodies[0], "`"+trigger+"`") {
		t.Errorf("comments = %v, want one naming the stop and the trigger", bodies)
	}
}

func TestTakeLabeled_RefusesWithoutAnUnlabelerOrATriggerLabel(t *testing.T) {
	for name, mutate := range map[string]func(*recovery.Taker){
		"no unlabeler":     func(tk *recovery.Taker) { tk.Unlabeler = nil },
		"no trigger label": func(tk *recovery.Taker) { tk.Config.TriggerLabel = "" },
	} {
		t.Run(name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addLabeledWith("42", labels.InProgress)
			p := x.planFor("42")
			mutate(&x.taker)

			if _, err := x.taker.Take(p); err == nil {
				t.Fatal("Take accepted a Labeled plan it cannot claim")
			}
			if got := x.labelsOf("42"); !slices.Contains(got, trigger) || len(x.fc.TransitionStateCalls) != 0 {
				t.Errorf("labels = %v, transitions = %v, want nothing touched", got, x.fc.TransitionStateCalls)
			}
		})
	}
}

// addNamed seeds an issue the agent-recover workflow already claimed: on
// agent-in-progress, with no claim marker and no trigger label.
func (x *takeFixture) addNamed(num string) {
	x.fc.SetIssue(forge.Issue{Number: num, Labels: []string{labels.InProgress}})
}

func (x *takeFixture) takeNamed(num string) (recovery.Outcome, error) {
	x.t.Helper()
	return x.taker.Take(recovery.PlanNamed(num))
}

func (x *takeFixture) wroteNothing() bool {
	return len(x.fc.TransitionStateCalls) == 0 && len(x.fc.CommentCalls) == 0 && len(x.settled) == 0
}

func TestTakeNamed_LandsAnOpenPRWithoutMovingLabels(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Landed || out.Signalled {
		t.Fatalf("take = %+v, %v; want Landed, not signalled", out, err)
	}
	if x.fc.Merged != draftPR {
		t.Errorf("merged = %q, want the open PR %q", x.fc.Merged, draftPR)
	}
	if len(x.fc.TransitionStateCalls) != 1 || x.transitionsTo(forge.Complete) != 1 {
		t.Errorf("transitions = %v, want only the settle's: the workflow already claimed", x.fc.TransitionStateCalls)
	}
}

func TestTakeNamed_NoSelfReportIsAMissNotARelease(t *testing.T) {
	x := newTakeFixture(t)
	x.seedBundle("42", false)
	x.addNamed("42")

	out, err := x.takeNamed("42")

	if err == nil || out.Miss != recovery.MissNoPR || out.Result == recovery.Released {
		t.Fatalf("take = %+v, %v; want a no-PR miss: a hand-run is lenient, so strict's release never applies", out, err)
	}
	if got := x.labelsOf("42"); !slices.Equal(got, []string{labels.InProgress}) || !x.wroteNothing() {
		t.Errorf("labels = %v, transitions=%v, want nothing moved", got, x.fc.TransitionStateCalls)
	}
}

func TestTakeNamed_AMissIsReturnedAndParksNothing(t *testing.T) {
	unreviewed := `[{"pass":1,"kind":"implement","outcome_found":true}]`
	tests := []struct {
		name     string
		setup    func(x *takeFixture)
		wantMiss recovery.Miss
		wantErr  string
	}{
		{"nothing to land", func(*takeFixture) {}, recovery.MissNoPR, "issue 42: no open PR"},
		{"unreviewed", func(x *takeFixture) {
			x.seedBundle("42", true)
			x.must(os.WriteFile(filepath.Join(dispatch.OutboxDirFor(x.pwd, "42"), passmanifest.FileName), []byte(unreviewed), 0o644))
		}, recovery.MissUnreviewed, "issue 42: " + dispatchrecord.UnreviewedNote + "; needs human triage"},
		{"unreviewed with an open PR", func(x *takeFixture) {
			x.seedBundle("42", true)
			x.must(os.WriteFile(filepath.Join(dispatch.OutboxDirFor(x.pwd, "42"), passmanifest.FileName), []byte(unreviewed), 0o644))
			x.openPR("42")
		}, recovery.MissUnreviewed, "issue 42: " + dispatchrecord.UnreviewedNote + "; needs human triage"},
		{"stopped before the land pass", func(x *takeFixture) {
			x.seedManifest("42", passmanifest.Entry{Pass: 1, Kind: "implement"})
		}, recovery.MissUnreviewed, "issue 42: " + dispatchrecord.UnreviewedNote + "; needs human triage"},
		{"stopped in a fix pass", func(x *takeFixture) {
			x.seedManifest("42",
				passmanifest.Entry{Pass: 1, Kind: "implement", OutcomeFound: true},
				passmanifest.Entry{Pass: 2, Kind: "review", Verdict: "REQUEST_CHANGES"},
				passmanifest.Entry{Pass: 3, Kind: "fix"})
		}, recovery.MissUnreviewed, "issue 42: " + dispatchrecord.UnreviewedNote + "; needs human triage"},
		{"relay failure", func(x *takeFixture) {
			x.seedBundle("42", true)
			x.fc.RelayBundleErr = errBoom
		}, recovery.MissRelayFailed, "issue 42: relay bundle failed: " + errBoom.Error()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addNamed("42")
			tc.setup(x)

			out, err := x.takeNamed("42")

			if err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want one starting %q", err, tc.wantErr)
			}
			if out.Miss != tc.wantMiss || out.Result != recovery.NotTaken {
				t.Errorf("outcome = %+v, want Miss %v and no Result", out, tc.wantMiss)
			}
			if got := x.labelsOf("42"); !slices.Equal(got, []string{labels.InProgress}) {
				t.Errorf("labels = %v, want untouched", got)
			}
			if !x.wroteNothing() {
				t.Errorf("a hand-run miss wrote: transitions=%v comments=%v settled=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls, x.settled)
			}
			if x.fc.Merged != "" {
				t.Errorf("merged = %q, want nothing landed", x.fc.Merged)
			}
			if _, err := os.Stat(record.AttemptPath(x.pwd, "42")); err == nil {
				t.Error("a hand-run miss wrote an attempt record")
			}
		})
	}
}

func TestTakeNamed_AMissOnAnIssueThatWasCompleteRestoresComplete(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.taker.PriorClaim = priorComplete{}

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Declined || out.Miss != recovery.MissNoPR {
		t.Fatalf("take = %+v, %v; want Declined after a no-PR miss", out, err)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Complete) || slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want %q restored and not parked", got, labels.Complete)
	}
	if x.commentsOn("42", "declined") != 1 {
		t.Errorf("comments = %+v, want the recover-declined comment", x.fc.CommentCalls)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonRecoverDeclined {
		t.Errorf("settled = %+v, want one recover-declined report", x.settled)
	}
}

func TestTakeNamed_AHeldLockIsNotTaken(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	release, err := dispatch.ClaimIssue(x.pwd, "42")
	x.must(err)
	defer release()

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.NotTaken || out.Reason != recovery.ReasonLockHeld {
		t.Fatalf("take = %+v, %v; want NotTaken on a held lock", out, err)
	}
	if !x.wroteNothing() || x.fc.Merged != "" {
		t.Errorf("a held lock still moved: transitions=%v comments=%v merged=%q", x.fc.TransitionStateCalls, x.fc.CommentCalls, x.fc.Merged)
	}
}

func TestTakeNamed_StopBeforeTheTakeTouchesNothing(t *testing.T) {
	for _, sig := range []string{"stop", "abort"} {
		t.Run(sig, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addNamed("42")
			x.openPR("42")
			if sig == "stop" {
				close(x.stop)
			} else {
				close(x.abort)
			}

			out, err := x.takeNamed("42")

			if err != nil || out.Result != recovery.Stopped || out.Cause != "" {
				t.Fatalf("take = %+v, %v; want Stopped with no cause", out, err)
			}
			if got := x.labelsOf("42"); !slices.Equal(got, []string{labels.InProgress}) || !x.wroteNothing() {
				t.Errorf("labels = %v, transitions=%v comments=%v, want nothing moved", got, x.fc.TransitionStateCalls, x.fc.CommentCalls)
			}
		})
	}
}

func TestTakeNamed_AStopDuringAFailedLandingIsStoppedNotParked(t *testing.T) {
	x := newTakeFixture(t)
	x.seedBundle("42", true)
	x.addNamed("42")
	x.fc.RelayBundleErr = errBoom
	x.stopDuring("RelayBundle")

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Stopped || out.Cause != "" {
		t.Fatalf("take = %+v, %v; want Stopped with no cause", out, err)
	}
	if !x.wroteNothing() {
		t.Errorf("a stopped hand-run wrote: transitions=%v comments=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls)
	}
}

func TestTakeNamed_AStopDuringASuccessfulLandingLandsAndSignals(t *testing.T) {
	x := newTakeFixture(t)
	x.addNamed("42")
	x.openPR("42")
	x.stopDuring("CheckState")

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Landed || !out.Signalled {
		t.Fatalf("take = %+v, %v; want Landed and Signalled", out, err)
	}
}

func TestTakeNamed_AnAbortReclaimingTheLandingIsStopped(t *testing.T) {
	x := newTakeFixture(t)
	x.seedBundle("42", true)
	x.addNamed("42")
	x.abortDuring("RelayBundle", "42")

	out, err := x.takeNamed("42")

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped: the abort reclaimed the issue", out, err)
	}
}

// issueReadCounter counts tracker Issue reads. The gate's abort pass reads the
// issue to see whether its settle already wrote a terminal label, so a new read
// is the proof the watcher examined it.
type issueReadCounter struct {
	forge.IssueTracker
	reads atomic.Int64
}

func (r *issueReadCounter) Issue(num string) (forge.Issue, error) {
	r.reads.Add(1)
	return r.IssueTracker.Issue(num)
}

// The claim strips agent-failed, so an agent-failed the issue wears at abort is
// this run's own settle and must be spared, not reclaimed beside it (#4888).
func TestTake_AnAbortAfterItsOwnFailedSettleSparesTheLabel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		seed  func(x *takeFixture)
		taken func(x *takeFixture) (recovery.Outcome, error)
	}{
		{"take", func(x *takeFixture) { x.addFailed("42") }, func(x *takeFixture) (recovery.Outcome, error) { return x.take("42") }},
		{"takeNamed", func(x *takeFixture) { x.addNamed("42"); x.openPR("42") }, func(x *takeFixture) (recovery.Outcome, error) { return x.takeNamed("42") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			tc.seed(x)
			it := &issueReadCounter{IssueTracker: x.fc}
			x.taker.Tracker = it
			s := x.fakeSettle()
			s.On("LandRecover", func(int) {
				before := it.reads.Load()
				x.must(it.TransitionState("42", forge.InProgress, forge.Failed))
				close(x.abort)
				for deadline := time.Now().Add(5 * time.Second); it.reads.Load() == before; time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						panic("timed out waiting for the watcher to examine #42")
					}
				}
			})

			out, err := tc.taken(x)

			if err != nil || !out.Signalled {
				t.Fatalf("take = %+v, %v; want a signalled stop", out, err)
			}
			got := x.labelsOf("42")
			if !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.Dispatchable) {
				t.Errorf("labels = %v, want %q kept and no %q", got, labels.Failed, labels.Dispatchable)
			}
			if x.commentsOn("42", terminate.CommentSuffix) != 0 {
				t.Errorf("comments = %+v, want no reclaim of a settled issue", x.fc.CommentCalls)
			}
		})
	}
}

func TestTakeStranded_AStopAfterTheOpenPRResolvedNamesItOnTheStoppedRecord(t *testing.T) {
	x := newTakeFixture(t)
	x.addStranded("42", time.Now().Add(-time.Hour))
	x.openPR("42")
	p := x.planFor("42")
	x.stopDuring("OpenPRForBranch")

	out, err := x.taker.Take(p)

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped", out, err)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonStopped || x.settled[0].prURL != draftPR {
		t.Errorf("settled = %+v, want one stopped report naming %q", x.settled, draftPR)
	}
}
