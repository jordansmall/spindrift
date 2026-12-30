package recovery_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/seambundle"
)

// abortDuringWithoutReclaim fires the abort from the fake's method without
// waiting for the gate's watcher, so the landing may finish before it reclaims.
func (x *takeFixture) abortDuringWithoutReclaim(method string) {
	x.fc.On(method, func(int) {
		select {
		case <-x.abort:
		default:
			close(x.abort)
		}
	})
}

// A drain stop does not abandon the settle, so a landing that then fails must
// still park the issue and count the attempt: otherwise it is stranded on
// agent-in-progress (#4679).
func TestTake_AStopDuringAFailedLandingParksAndCountsTheAttempt(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom
	x.stopDuring("RelayBundle")

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Parked || !out.Signalled {
		t.Fatalf("take = %+v, %v; want Parked and Signalled", out, err)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.InProgress) {
		t.Errorf("labels = %v, want parked on %q and not %q", got, labels.Failed, labels.InProgress)
	}
	if rec, _ := x.attemptOf("42"); rec.Count != 1 {
		t.Errorf("attempt count = %d, want 1", rec.Count)
	}
}

func TestTake_AStopDuringASuccessfulLandingClearsTheAttemptRecord(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", 1, time.Now().Add(-time.Hour), false)
	x.stopDuring("RelayBundle")

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Landed || !out.Signalled {
		t.Fatalf("take = %+v, %v; want Landed and Signalled", out, err)
	}
	if _, err := os.Stat(record.AttemptPath(x.pwd, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("attempt record stat err = %v, want it removed", err)
	}
}

// A landing already settled when the abort arrives is not reclaimed, and its
// attempt record is still cleared (#4694).
func TestTake_AnAbortAfterTheLandingSettledStillClearsTheAttemptRecord(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", 1, time.Now().Add(-time.Hour), false)
	// The usage comment is the landing's last forge call, after agent-complete.
	x.abortDuringWithoutReclaim("Comment")

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Landed || !out.Signalled {
		t.Fatalf("take = %+v, %v; want Landed and Signalled", out, err)
	}
	if _, err := os.Stat(record.AttemptPath(x.pwd, "42")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("attempt record stat err = %v, want it removed", err)
	}
}

// An abort that reclaims nothing is handled like a drain stop: a failed landing
// still parks and counts (#4694). If the watcher wins the race the issue goes
// back to dispatchable instead, with no attempt counted.
func TestTake_AnAbortThatReclaimsNothingStillParksAFailedLanding(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom
	// The failed relay is the last forge call the landing makes, so the abort lands
	// as it returns, before gate.Leave.
	x.abortDuringWithoutReclaim("RelayBundle")

	out, err := x.take("42")

	if err != nil {
		t.Fatal(err)
	}
	got := x.labelsOf("42")
	if slices.Contains(got, labels.InProgress) {
		t.Fatalf("labels = %v, want no %q", got, labels.InProgress)
	}
	rec, _ := x.attemptOf("42")
	switch {
	case out.Result == recovery.Parked && slices.Contains(got, labels.Failed):
		if rec.Count != 1 {
			t.Errorf("attempt count = %d, want 1 for a parked landing", rec.Count)
		}
	case out.Result == recovery.Stopped && slices.Contains(got, labels.Dispatchable):
		if rec.Count != 0 {
			t.Errorf("attempt count = %d, want 0 for a reclaimed landing", rec.Count)
		}
	default:
		t.Errorf("outcome = %+v, labels = %v, want parked on %q or reclaimed to %q", out, got, labels.Failed, labels.Dispatchable)
	}
}

// A stop after the claim whose restore also fails must surface as an error, not
// a stop: the issue is stranded on agent-in-progress, which the queue never
// revisits.
func TestTake_AStopAfterTheClaimWhoseRestoreFailsIsAnErrorNotAStop(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.taker.Tracker = failRestore{x.fc, errBoom}
	x.stopDuring("TransitionState")

	out, err := x.take("42")

	if err == nil || out.Result == recovery.Stopped {
		t.Fatalf("take = %+v, %v; want the restore's error, not a stop", out, err)
	}
	if got := x.labelsOf("42"); !slices.Contains(got, labels.InProgress) || slices.Contains(got, labels.Failed) {
		t.Errorf("labels = %v, want %q and not %q", got, labels.InProgress, labels.Failed)
	}
	if _, has := x.attemptOf("42"); has {
		t.Error("attempt record written for a restore that failed")
	}
}

// failRestore fails the InProgress->Failed transition with err and passes the
// rest.
type failRestore struct {
	forge.IssueTracker
	err error
}

func (w failRestore) TransitionState(num string, from, to forge.DispatchState) error {
	if from == forge.InProgress && to == forge.Failed {
		return w.err
	}
	return w.IssueTracker.TransitionState(num, from, to)
}

// nativeFailed is a tracker whose Failed state is a workflow status (Jira):
// ListIssues lists the issue, but Issue().Labels never carries the label.
type nativeFailed struct{ forge.IssueTracker }

func (n nativeFailed) Issue(num string) (forge.Issue, error) {
	iss, err := n.IssueTracker.Issue(num)
	iss.Labels = slices.DeleteFunc(slices.Clone(iss.Labels), func(l string) bool { return l == labels.Failed })
	return iss, err
}

// The pre-claim re-check asks the tracker for the Failed state rather than
// looking for the label, so a native-status Failed issue is still taken.
func TestTake_AFailedHeldAsANativeStatusIsStillTaken(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.taker.Tracker = nativeFailed{x.fc}

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Landed {
		t.Fatalf("take = %+v, %v; want Landed", out, err)
	}
	if first := x.fc.TransitionStateCalls[0]; first.Num != "42" || first.From != forge.Failed || first.To != forge.InProgress {
		t.Errorf("first transition = %+v, want 42 Failed->InProgress", first)
	}
}

func TestTake_AFailedReListIsAnErrorAndClaimsNothing(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	p := x.planFor("42")
	x.fc.ListIssuesErr = errBoom

	_, err := x.taker.Take(p)

	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the re-list's error", err)
	}
	if len(x.fc.TransitionStateCalls) != 0 || x.fc.Merged != "" {
		t.Errorf("transitions = %v, merged = %q, want nothing claimed or landed", x.fc.TransitionStateCalls, x.fc.Merged)
	}
}

// A lookup outage must surface, not read as nothing to do, and a stale prior
// Complete state must not let the failure path mark the issue complete: the
// claim has not happened yet.
func TestTake_APreClaimReadErrorWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inject func(x *takeFixture)
	}{
		{"issue lookup", func(x *takeFixture) { x.fc.IssueErr = errBoom }},
		{"host claim", func(x *takeFixture) {
			// A directory at the lock path makes ClaimIssue fail with an error other
			// than ErrIssueClaimed.
			lock := filepath.Join(dispatch.HostLogDirFor(x.pwd), "issue-42.lock")
			x.must(os.RemoveAll(lock))
			x.must(os.Mkdir(lock, 0o755))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addFailed("42")
			x.fc.PriorClaimStates = map[string]forge.DispatchState{"42": forge.Complete}
			p := x.planFor("42")
			tc.inject(x)

			if _, err := x.taker.Take(p); err == nil {
				t.Fatal("take = nil error, want the read failure")
			}

			if len(x.fc.TransitionStateCalls) != 0 || len(x.fc.CommentCalls) != 0 || len(x.settled) != 0 {
				t.Errorf("wrote: transitions=%v comments=%v settled=%v", x.fc.TransitionStateCalls, x.fc.CommentCalls, x.settled)
			}
			x.fc.IssueErr = nil
			if got := x.labelsOf("42"); !slices.Contains(got, labels.Failed) || slices.Contains(got, labels.Complete) {
				t.Errorf("labels = %v, want %q and not %q", got, labels.Failed, labels.Complete)
			}
		})
	}
}

func TestPlans_APRLookupErrorIsYieldedAndEndsThePlan(t *testing.T) {
	x := newFixture(t)
	x.addFailed("1")
	x.addFailed("2")
	x.fc.OpenPRForBranchErr = errBoom

	var plans, errs int
	for _, err := range recovery.Plans(x.cfg, x.w) {
		if err != nil {
			errs++
			continue
		}
		plans++
	}

	if plans != 0 || errs != 1 {
		t.Errorf("plans = %d, errors = %d, want one error and nothing planned past it", plans, errs)
	}
}

// An unwritable record must not strand the issue on agent-in-progress: it is
// parked first and the save failure is reported after.
func TestTake_AnUnsavableRecordStillParksThenReportsTheSaveError(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom
	x.must(os.Mkdir(record.AttemptPath(x.pwd, "42"), 0o755))

	_, err := x.take("42")

	if err == nil {
		t.Fatal("take = nil error, want the save failure")
	}
	calls := x.fc.TransitionStateCalls
	if last := calls[len(calls)-1]; last.From != forge.InProgress || last.To != forge.Failed {
		t.Errorf("last transition = %+v, want InProgress->Failed", last)
	}
}

// A record at the bound whose give-up cannot be saved is an error after the
// comment posted once.
func TestTake_AGiveUpThatCannotBeSavedIsAnErrorAfterTheComment(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the read-only mode this test relies on")
	}
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", maxTry, time.Now().Add(-time.Hour), false)
	path := record.AttemptPath(x.pwd, "42")
	x.must(os.Chmod(path, 0o444))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	_, err := x.take("42")

	if err == nil {
		t.Fatal("take = nil error, want the save failure")
	}
	if got := x.giveUpComments("42"); got != 1 {
		t.Errorf("give-up comments = %d, want exactly one", got)
	}
}

// A give-up comment that fails at the park is retried by the next pass, once,
// and never again after it lands.
func TestTake_AGiveUpCommentThatFailsAtTheParkIsRetriedOnce(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.attempts("42", maxTry-1, time.Now().Add(-48*time.Hour), false)
	x.fc.RelayBundleErr = errBoom
	x.fc.CommentErr = errBoom

	out, err := x.take("42")
	if err != nil || out.Result != recovery.Parked || len(out.Warnings) != 1 {
		t.Fatalf("take = %+v, %v; want Parked with the failed post as a warning", out, err)
	}
	if got := x.planFor("42").Verdict; got != recovery.GiveUpPending {
		t.Fatalf("next verdict = %v, want %v", got, recovery.GiveUpPending)
	}

	x.fc.CommentErr = nil
	if out, err := x.take("42"); err != nil || out.Reason != recovery.ReasonGiveUpAttempted {
		t.Fatalf("retry = %+v, %v; want GiveUpAttempted", out, err)
	}
	if got := x.giveUpComments("42"); got != 2 {
		t.Errorf("give-up comments = %d, want the failed post and one retry", got)
	}
	if got := x.planFor("42").Verdict; got != recovery.GaveUp {
		t.Errorf("verdict after the retry = %v, want %v", got, recovery.GaveUp)
	}
}

// The give-up body follows what the record stores, because a give-up posted on a
// later pass has no settle error to name.
func TestTake_GiveUpPendingBodyFollowsTheStoredRecord(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(*record.Record)
		want    []string
		notWant []string
	}{
		{"no stored cause", func(*record.Record) {}, []string{"kept failing"}, []string{"failed with"}},
		{"a stored cause", func(r *record.Record) { r.LastError = "relay bundle failed: relay: boom" },
			[]string{"failed with: relay bundle failed: relay: boom"}, nil},
		{"a workflow permission refusal", func(r *record.Record) { r.WorkflowPermissionDenied = true },
			[]string{"Workflows permission"}, []string{"attempts"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTakeFixture(t)
			x.addFailed("42")
			x.attempts("42", maxTry+2, time.Now().Add(-time.Hour), false)
			rec, _ := x.attemptOf("42")
			tc.mutate(&rec)
			x.must(rec.Save())

			if _, err := x.take("42"); err != nil {
				t.Fatal(err)
			}

			if len(x.fc.CommentCalls) != 1 || len(x.fc.TransitionStateCalls) != 0 {
				t.Fatalf("comments = %v, transitions = %v, want one comment and no claim", x.fc.CommentCalls, x.fc.TransitionStateCalls)
			}
			body := x.fc.CommentCalls[0].Body
			for _, sub := range tc.want {
				if !strings.Contains(body, sub) {
					t.Errorf("comment %q missing %q", body, sub)
				}
			}
			for _, sub := range tc.notWant {
				if strings.Contains(body, sub) {
					t.Errorf("comment %q should not contain %q", body, sub)
				}
			}
		})
	}
}

// The give-up comment names the draft PR failure, not just the relay stage.
func TestTake_GiveUpCommentNamesTheDraftPRFailure(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.CreateDraftPRErr = errors.New("pr: boom")

	for i := 1; i <= maxTry; i++ {
		if _, err := x.take("42"); err != nil {
			t.Fatal(err)
		}
		x.age("42")
	}

	if len(x.fc.CommentCalls) != 1 {
		t.Fatalf("comments = %v, want exactly one", x.fc.CommentCalls)
	}
	for _, sub := range []string{"draft PR create failed", "pr: boom"} {
		if body := x.fc.CommentCalls[0].Body; !strings.Contains(body, sub) {
			t.Errorf("comment %q missing %q", body, sub)
		}
	}
}

// A gave-up record is final for its bundle: raising the bound above its count
// does not make it eligible again.
func TestAttemptVerdict_AGaveUpRecordStaysGaveUpAfterTheBoundIsRaised(t *testing.T) {
	now := time.Now()
	rec := record.Record{Count: maxTry, Last: now.Add(-time.Hour), GaveUp: true}

	if got := recovery.AttemptVerdict(rec, now, maxTry+1, unit); got != recovery.GaveUp {
		t.Errorf("verdict = %v, want %v", got, recovery.GaveUp)
	}
}

// sharedFailedStatus is a Jira site mapping failed and ambiguous to one status:
// ListIssues(Failed) also returns the ambiguous cards, ahead of the failed ones.
type sharedFailedStatus struct {
	forge.IssueTracker
	ambiguous []string
}

func (s sharedFailedStatus) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	failed, err := s.IssueTracker.ListIssues(state)
	if err != nil || state != forge.Failed {
		return failed, err
	}
	var out []forge.Issue
	for _, n := range s.ambiguous {
		iss, err := s.IssueTracker.Issue(n)
		if err != nil {
			return nil, err
		}
		out = append(out, iss)
	}
	return append(out, failed...), nil
}

// An ambiguous-halted card listed with the failed ones plans as nothing to
// recover, whether or not it left a bundle, and a ready issue behind it is still
// planned.
func TestPlans_AnAmbiguousCardOnASharedFailedStatusIsNothingToRecover(t *testing.T) {
	for _, tc := range []struct {
		name           string
		leftoverBundle bool
	}{{"no bundle", false}, {"leftover bundle", true}} {
		t.Run(tc.name, func(t *testing.T) {
			x := newFixture(t)
			x.fc.SetIssue(forge.Issue{Number: "41", Labels: []string{"agent-ambiguous"}})
			x.must(os.MkdirAll(dispatch.OutboxDirFor(x.pwd, "41"), 0o755))
			logs := dispatch.HostLogDirFor(x.pwd)
			x.must(os.WriteFile(filepath.Join(logs, "issue-41.run-lineage"), nil, 0o644))
			x.must(os.WriteFile(filepath.Join(logs, "issue-41.log"), []byte("SPINDRIFT_OUTCOME: issue=41 landing=none status=ambiguous\n"), 0o644))
			if tc.leftoverBundle {
				x.must(os.WriteFile(filepath.Join(dispatch.OutboxDirFor(x.pwd, "41"), seambundle.FileName), []byte("bundle"), 0o644))
			}
			x.addFailed("42")
			x.w.Tracker = sharedFailedStatus{IssueTracker: x.fc, ambiguous: []string{"41"}}

			got := x.plans()

			if len(got) != 2 || got[0].Num != "41" || got[0].Verdict != recovery.NothingToRecover || got[1].Num != "42" || got[1].Verdict != recovery.Take {
				t.Fatalf("plans = %+v, want #41 NothingToRecover then #42 Take", got)
			}
			if _, err := os.Stat(record.AttemptPath(x.pwd, "41")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("attempt record for 41: stat err = %v, want not-exist", err)
			}
		})
	}
}

// A Failed take that a stop reaches right after its claim puts the issue back
// on agent-failed and reports it stopped.
func TestTake_AStopAfterTheClaimRestoresAgentFailedAndReportsStopped(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.stopDuring("TransitionState")

	out, err := x.take("42")

	if err != nil || out.Result != recovery.Stopped {
		t.Fatalf("take = %+v, %v; want Stopped", out, err)
	}
	if !slices.Contains(x.labelsOf("42"), labels.Failed) {
		t.Errorf("labels = %v, want restored to %q", x.labelsOf("42"), labels.Failed)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonStopped {
		t.Errorf("settled = %+v, want one stopped report", x.settled)
	}
}

// A status-lifecycle tracker that refuses the restore move gets a comment and a
// transition-refused report instead of the stopped one.
func TestTake_ARefusedRestoreAfterAStopCommentsAndSettlesTransitionRefused(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.taker.Tracker = failRestore{x.fc, &forge.TransitionRefusedError{Issue: "42", From: "In Progress", To: "Blocked"}}
	x.stopDuring("TransitionState")

	out, err := x.take("42")

	if err == nil || !errors.As(err, new(*forge.TransitionRefusedError)) {
		t.Fatalf("take = %+v, %v; want the restore's refusal as the error", out, err)
	}
	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonTransitionRefused {
		t.Errorf("settled = %+v, want one transition-refused report", x.settled)
	}
	if x.commentsOn("42", "could not move") != 1 {
		t.Errorf("comments = %+v, want one naming the refusal", x.fc.CommentCalls)
	}
}

// A refused park comments on the card and settles transition-refused rather
// than relay-failed.
func TestTake_ARefusedParkCommentsAndSettlesTransitionRefused(t *testing.T) {
	x := newTakeFixture(t)
	x.addFailed("42")
	x.fc.RelayBundleErr = errBoom
	// The hook runs ahead of each call: the claim is the first, the park the second.
	x.fc.On("TransitionState", func(n int) {
		if n == 2 {
			x.fc.TransitionStateErr = &forge.TransitionRefusedError{Issue: "42", From: "In Progress", To: "Blocked"}
		}
	})

	if _, err := x.take("42"); !errors.As(err, new(*forge.TransitionRefusedError)) {
		t.Fatalf("take error = %v, want the park's refusal", err)
	}

	if len(x.settled) != 1 || x.settled[0].v.Reason() != dispatchrecord.ReasonTransitionRefused {
		t.Errorf("settled = %+v, want one transition-refused report", x.settled)
	}
	if x.commentsOn("42", "could not move") != 1 {
		t.Errorf("comments = %+v, want one naming the refusal", x.fc.CommentCalls)
	}
}
