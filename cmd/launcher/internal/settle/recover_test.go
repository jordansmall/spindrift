package settle

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/passmanifest"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/testutil"
)

const (
	recoverNum = "2225"
	recoverPR  = "https://github.com/owner/repo/pull/2225"
)

// recoverEnv is a PR-forge Settle whose issue has a stamped Pass log, so a
// landing's settled record is observable.
type recoverEnv struct {
	fc      *forge.Fake
	s       *Settle
	c       Config
	outbox  string
	logPath string
	steps   *ProgressRecorder
}

func newRecoverEnv(t *testing.T, bundle bool) *recoverEnv {
	t.Helper()
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: recoverNum, Labels: []string{"agent-in-progress"}})
	fc.CreateDraftPRURL = recoverPR
	fc.SetCheckStates(recoverPR, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	outbox := t.TempDir()
	if bundle {
		writeBundle(t, outbox)
	}
	logPath := rootLogPath(t, "issue-"+recoverNum+".log")
	if err := os.WriteFile(logPath, []byte(startLine("work:"+recoverNum+"@x", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	c := baseConfig()
	c.OutboxDir = func(string) string { return outbox }
	c.LogPath = func(string) string { return logPath }
	c.BaseBranch = "main"
	steps := &ProgressRecorder{}
	c.Progress = steps
	return &recoverEnv{fc: fc, c: c, outbox: outbox, logPath: logPath, steps: steps, s: newTestSettle(c, fc.AsNoLandingRecorder(), fc.AsGithub())}
}

func (e *recoverEnv) in(openPR string, resolved outcome.Resolved, passes []passmanifest.Entry, strict bool) RecoverInput {
	return RecoverInput{Num: recoverNum, OpenPR: openPR, Resolved: resolved, Passes: passes, Strict: strict}
}

// land is the caller's side of a landable decision: LandRecover on a started Dispatcher.
func (e *recoverEnv) land(dec RecoverDecision) (Settlement, error) {
	return e.s.LandRecover(&dispatch.Fake{RecordIDResult: "work:" + recoverNum + "@x", DriversResult: testDrivers}, dec)
}

func readyReport() outcome.Resolved {
	return outcome.Resolved{SelfReportFound: true, SelfReport: outcome.SelfReport{Status: outcome.StatusReady}}
}

func (e *recoverEnv) assertSettledNothing(t *testing.T) {
	t.Helper()
	assertNoTransitionOrComment(t, e.fc)
	if len(e.fc.RelayBundleCalls) != 0 || len(e.fc.CreateDraftPRCalls) != 0 || e.fc.Merged != "" {
		t.Errorf("nothing may land; relay=%+v draft=%+v merged=%q", e.fc.RelayBundleCalls, e.fc.CreateDraftPRCalls, e.fc.Merged)
	}
}

func (e *recoverEnv) logText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(e.logPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An open PR does not vouch for a run whose success self-report is stale
// (issue #5973), so DecideRecover declines it before the caller claims.
func TestDecideRecover_UnreviewedOpenPRWithSuccessReportDeclines(t *testing.T) {
	e := newRecoverEnv(t, true)
	dec := e.s.DecideRecover(e.in(recoverPR, readyReport(), implementReadyPasses(), false))
	if dec.Action != RecoverUnreviewed {
		t.Fatalf("Action = %d, want RecoverUnreviewed", dec.Action)
	}
	e.assertSettledNothing(t)
}

// Without a success self-report the loop stopped in implement or fix (issue
// #5984): an open PR is left to the adopt arm's merge gate.
func TestRecover_UnreviewedOpenPRWithoutSuccessReportAdopts(t *testing.T) {
	e := newRecoverEnv(t, false)
	// The adopt arm does not trust an immediate SUCCESS (issue #1652): a leading
	// PENDING proves the run's own checks registered.
	e.fc.SetCheckStates(recoverPR, []forge.RollupState{forge.StatePending, forge.StateSuccess, forge.StateSuccess})
	dec := e.s.DecideRecover(e.in(recoverPR, outcome.Resolved{}, fixLastPasses(), false))
	if dec.Action != RecoverAdopt {
		t.Fatalf("Action = %d, want RecoverAdopt", dec.Action)
	}
	st, err := e.land(dec)
	if err != nil {
		t.Fatalf("LandRecover err = %v, want nil", err)
	}
	if st.State() != forge.Complete || st.PRURL != recoverPR || e.fc.Merged != recoverPR {
		t.Errorf("Settlement = %+v, merged %q; want the open PR adopted and merged", st, e.fc.Merged)
	}
	if len(e.fc.CreateDraftPRCalls) != 0 {
		t.Errorf("an open PR must not get a second draft: %+v", e.fc.CreateDraftPRCalls)
	}
}

// With no PR to adopt, an unreviewed run is declined whether or not the
// self-report is a success: push-only treats a bundle alone as evidence, which
// an unreviewed run must not be (issues #5973, #5984). Strict does not turn the
// decline into a silent skip: the caller decides that, since a stranded issue
// must be parked for triage rather than released (issue #8462).
func TestDecideRecover_UnreviewedWithoutPRDeclines(t *testing.T) {
	cases := []struct {
		name     string
		resolved outcome.Resolved
		passes   []passmanifest.Entry
	}{
		{"ready-from-implement", readyReport(), implementReadyPasses()},
		{"no-report-fix-last", outcome.Resolved{}, fixLastPasses()},
	}
	for _, tc := range cases {
		for _, strict := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/strict=%t", tc.name, strict), func(t *testing.T) {
				e := newRecoverEnv(t, true)
				dec := e.s.DecideRecover(e.in("", tc.resolved, tc.passes, strict))
				if dec.Action != RecoverUnreviewed {
					t.Fatalf("Action = %d, want RecoverUnreviewed", dec.Action)
				}
				e.assertSettledNothing(t)
			})
		}
	}
}

// Queue mode (Strict) only takes a branch with a bundle in the outbox and a
// success self-report.
func TestDecideRecover_StrictDeclinesIneligible(t *testing.T) {
	cases := []struct {
		name     string
		bundle   bool
		resolved outcome.Resolved
		passes   []passmanifest.Entry
	}{
		{"no-bundle", false, readyReport(), nil},
		{"no-success-report", true, outcome.Resolved{}, nil},
		// Issue #2981: only status=ready is a success; the bare word never was.
		{"bare-success-word", true, outcome.Resolved{SelfReportFound: true, SelfReport: outcome.SelfReport{Status: "success"}}, nil},
		{"blocked-report", true, outcome.Resolved{SelfReportFound: true, SelfReport: outcome.SelfReport{Status: outcome.StatusBlocked}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newRecoverEnv(t, tc.bundle)
			dec := e.s.DecideRecover(e.in("", tc.resolved, tc.passes, true))
			if dec.Action != RecoverNothing {
				t.Fatalf("Action = %d, want RecoverNothing", dec.Action)
			}
			e.assertSettledNothing(t)
		})
	}
}

func TestRecover_StrictWithBundleAndSuccessReportRelays(t *testing.T) {
	e := newRecoverEnv(t, true)
	dec := e.s.DecideRecover(e.in("", readyReport(), nil, true))
	if dec.Action != RecoverRelay {
		t.Fatalf("Action = %d, want RecoverRelay", dec.Action)
	}
	st, err := e.land(dec)
	if err != nil || st.State() != forge.Complete || st.PRURL != recoverPR {
		t.Fatalf("LandRecover = %+v, %v; want complete naming %s", st, err, recoverPR)
	}
	if e.fc.Merged != recoverPR {
		t.Errorf("merged = %q, want %s", e.fc.Merged, recoverPR)
	}
}

// The relay lands at generation 0 and returns the landing's Settlement.
func TestRecover_PRForgeRelayReturnsLandingSettlement(t *testing.T) {
	e := newRecoverEnv(t, false)
	st, err := e.land(e.s.DecideRecover(e.in("", readyReport(), nil, false)))
	if err != nil {
		t.Fatalf("LandRecover err = %v, want nil", err)
	}
	if st.State() != forge.Complete || st.PRURL != recoverPR {
		t.Errorf("Settlement = %+v, want complete naming %s", st, recoverPR)
	}
	if len(e.fc.CreateDraftPRCalls) != 1 || e.fc.Merged != recoverPR {
		t.Errorf("draft PRs = %+v, merged = %q; want one draft merged", e.fc.CreateDraftPRCalls, e.fc.Merged)
	}
	var got []Status
	for _, st := range e.steps.Steps() {
		got = append(got, st.Status)
	}
	if want := []Status{StatusAdopted, StatusVerifiedMerged}; !slices.Equal(got, want) {
		t.Errorf("recorded steps = %v, want %v", got, want)
	}
	iss, _ := e.fc.Issue(recoverNum)
	if !containsLabel(iss.Labels, "agent-complete") || containsLabel(iss.Labels, "agent-in-progress") {
		t.Errorf("labels = %v, want agent-complete without agent-in-progress", iss.Labels)
	}
}

// A lenient run with no bundle and no success self-report decides Relay, and
// the landing has nothing to relay: the caller's claim is already taken.
func TestRecover_LenientNothingRelayedIsErrNothingRelayed(t *testing.T) {
	e := newRecoverEnv(t, false)
	dec := e.s.DecideRecover(e.in("", outcome.Resolved{}, nil, false))
	if dec.Action != RecoverRelay {
		t.Fatalf("Action = %d, want RecoverRelay", dec.Action)
	}
	st, err := e.land(dec)
	if !errors.Is(err, ErrNothingRelayed) || st != (Settlement{}) {
		t.Fatalf("LandRecover = %+v, %v; want zero, ErrNothingRelayed", st, err)
	}
	e.assertSettledNothing(t)
}

// Both relay stages' errors survive for the verb's workflow-permission note
// and recover's decline to read, with the issue's labels left alone.
func TestRecover_RelayFailureErrorsSurvive(t *testing.T) {
	t.Run("relay", func(t *testing.T) {
		e := newRecoverEnv(t, false)
		e.fc.RelayBundleErr = errors.New("bundle missing")
		_, err := e.land(e.s.DecideRecover(e.in("", readyReport(), nil, false)))
		if !errors.Is(err, errRelayBundle) || !errors.Is(err, e.fc.RelayBundleErr) {
			t.Fatalf("LandRecover err = %v, want errRelayBundle wrapping %v", err, e.fc.RelayBundleErr)
		}
		assertRecoverFailureLeftIssueAlone(t, e)
	})
	t.Run("draft PR", func(t *testing.T) {
		e := newRecoverEnv(t, false)
		e.fc.CreateDraftPRErr = errors.New("create draft PR: 500")
		_, err := e.land(e.s.DecideRecover(e.in("", readyReport(), nil, false)))
		if !errors.Is(err, errCreateDraftPR) || !errors.Is(err, e.fc.CreateDraftPRErr) {
			t.Fatalf("LandRecover err = %v, want errCreateDraftPR wrapping %v", err, e.fc.CreateDraftPRErr)
		}
		if errors.Is(err, errRelayBundle) {
			t.Errorf("err = %v must not name the relay stage", err)
		}
		assertRecoverFailureLeftIssueAlone(t, e)
	})
}

// DecideRecover is read-only for every Action: no label move, comment, forge
// write, report or Pass-log record, so a caller may decide, then release the
// issue untouched (issue #8462).
func TestDecideRecover_IsReadOnly(t *testing.T) {
	cases := []struct {
		name string
		e    func(*testing.T) (*recoverEnv, RecoverInput)
		want RecoverAction
	}{
		{"unreviewed", func(t *testing.T) (*recoverEnv, RecoverInput) {
			e := newRecoverEnv(t, true)
			return e, e.in("", readyReport(), implementReadyPasses(), false)
		}, RecoverUnreviewed},
		{"nothing", func(t *testing.T) (*recoverEnv, RecoverInput) {
			e := newRecoverEnv(t, false)
			return e, e.in("", readyReport(), nil, true)
		}, RecoverNothing},
		{"adopt", func(t *testing.T) (*recoverEnv, RecoverInput) {
			e := newRecoverEnv(t, false)
			return e, e.in(recoverPR, readyReport(), nil, false)
		}, RecoverAdopt},
		{"relay", func(t *testing.T) (*recoverEnv, RecoverInput) {
			e := newRecoverEnv(t, true)
			return e, e.in("", readyReport(), nil, false)
		}, RecoverRelay},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readRecords := testutil.InstallPipeReporter(t)
			e, in := tc.e(t)
			before := e.logText(t)
			if dec := e.s.DecideRecover(in); dec.Action != tc.want {
				t.Fatalf("Action = %d, want %d", dec.Action, tc.want)
			}
			e.assertSettledNothing(t)
			if got := e.logText(t); got != before {
				t.Errorf("Pass log changed:\n%s", got)
			}
			if reports := readRecords(); len(reports) != 0 {
				t.Errorf("reports = %+v, want none", reports)
			}
			if len(e.s.recovering) != 0 {
				t.Errorf("recovering latch = %v, want none", e.s.recovering)
			}
		})
	}
}

// Landing a decision flushes the settled record at its return, as a recover
// run's (issue #8463): the log gains its dispatch_settled op and one report
// carries the landed outcome.
func TestLandRecover_EmitsSettledRecordAtReturn(t *testing.T) {
	cases := []struct {
		name   string
		openPR string
		bundle bool
	}{
		{"adopt", recoverPR, false},
		{"relay", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readRecords := testutil.InstallPipeReporter(t)
			e := newRecoverEnv(t, tc.bundle)
			// An adopt does not trust an immediate SUCCESS (issue #1652).
			e.fc.SetCheckStates(recoverPR, []forge.RollupState{forge.StatePending, forge.StateSuccess, forge.StateSuccess})
			dec := e.s.DecideRecover(e.in(tc.openPR, readyReport(), nil, false))
			if strings.Contains(e.logText(t), hostop.OpDispatchSettled) {
				t.Fatal("settled record present before landing")
			}
			if _, err := e.land(dec); err != nil {
				t.Fatalf("LandRecover err = %v", err)
			}
			if !strings.Contains(e.logText(t), hostop.OpDispatchSettled) {
				t.Errorf("Pass log lacks %s after landing", hostop.OpDispatchSettled)
			}
			if reports := settledReports(readRecords()); len(reports) != 1 || reports[0].Outcome != report.OutcomeLanded {
				t.Errorf("reports = %+v, want one landed outcome", reports)
			}
			if len(e.s.recovering) != 0 {
				t.Errorf("recovering latch = %v, want it cleared by the flush", e.s.recovering)
			}
		})
	}
}

// A decision that is not landable (the caller must not claim for it) errors
// and touches nothing.
func TestLandRecover_NonLandableDecisionErrorsAndTouchesNothing(t *testing.T) {
	readRecords := testutil.InstallPipeReporter(t)
	for _, act := range []RecoverAction{RecoverUnreviewed, RecoverNothing, 0} {
		e := newRecoverEnv(t, true)
		before := e.logText(t)
		dec := e.s.DecideRecover(e.in("", readyReport(), nil, false))
		dec.Action = act
		st, err := e.land(dec)
		if err == nil || st != (Settlement{}) {
			t.Errorf("action %v: LandRecover = %+v, %v; want zero and an error", act, st, err)
		}
		e.assertSettledNothing(t)
		if e.logText(t) != before || len(e.s.recovering) != 0 {
			t.Errorf("action %v: log or latch touched", act)
		}
	}
	if reports := readRecords(); len(reports) != 0 {
		t.Errorf("reports = %+v, want none", reports)
	}
}

func assertRecoverFailureLeftIssueAlone(t *testing.T, e *recoverEnv) {
	t.Helper()
	assertNoTransitionOrComment(t, e.fc)
	if e.fc.Merged != "" {
		t.Errorf("nothing may merge; fc.Merged=%q", e.fc.Merged)
	}
	iss, _ := e.fc.Issue(recoverNum)
	if !containsLabel(iss.Labels, "agent-in-progress") || containsLabel(iss.Labels, "agent-failed") || containsLabel(iss.Labels, "agent-complete") {
		t.Errorf("issue labels must stay untouched; labels=%v", iss.Labels)
	}
}

// settledReports drops the landing's progress reports (ci_wait).
func settledReports(rs []report.Record) []report.Record {
	return slices.DeleteFunc(rs, func(r report.Record) bool { return r.Event != "settled" })
}
