package settle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/testutil"
)

// boxFailedAdapters runs a case against every real Settler adapter, since
// SettleBoxFailed's behaviour is one shared function both must reach.
func boxFailedAdapters(t *testing.T, fc *forge.Fake, clear func(string) error, run func(t *testing.T, s Settler)) {
	t.Helper()
	c := baseConfig()
	c.ClearReleaseRecord = clear
	for name, s := range map[string]Settler{
		"settle":   newTestSettle(c, fc, fc),
		"research": NewResearchSettle(fc, researchVerdictLabels, testResearchFindingLabel).WithClearReleaseRecord(clear),
	} {
		t.Run(name, func(t *testing.T) { run(t, s) })
	}
}

func inProgressFake(num string) *forge.Fake {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: num, Labels: []string{"agent-in-progress"}})
	return fc
}

func settledOps(t *testing.T, path string) []hostop.DispatchSettled {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var settled []hostop.DispatchSettled
	for _, line := range strings.Split(string(data), "\n") {
		var ev hostop.Event
		if json.Unmarshal([]byte(line), &ev) == nil && ev.SpindriftOp != nil && ev.SpindriftOp.Settled != nil {
			settled = append(settled, *ev.SpindriftOp.Settled)
		}
	}
	return settled
}

func boxFailedDispatcher(t *testing.T) (*dispatch.Fake, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "issue-42.log")
	stampDispatchStart(t, path)
	d := dispatch.NewFake()
	d.LogPathResult = path
	d.RecordIDResult = "work:42@x"
	return d, path
}

// A Failed transition carries the caller's note to the settled record (issue
// #3627), and the same terminal settle appends one dispatch_settled to the
// Dispatch's primary log whose report carries its record_id (issue #4785).
func TestSettleBoxFailed_NoteReportedAndStateMoved(t *testing.T) {
	fc := inProgressFake("42")
	d, path := boxFailedDispatcher(t)

	boxFailedAdapters(t, fc, nil, func(t *testing.T, s Settler) {
		read := testutil.InstallPipeReporter(t)
		fc.SetIssue(forge.Issue{Number: "42", Labels: []string{"agent-in-progress"}})
		stampDispatchStart(t, path)

		st := s.SettleBoxFailed(d, "42", dispatch.Result{Err: errors.New("box never launched: boom")})

		if st.Reason() != dispatchrecord.ReasonBoxFailed || st.State() != forge.Failed || st.Note != "box never launched: boom" {
			t.Errorf("settlement = %+v, want failed/box-failed with the note", st)
		}
		iss, err := fc.Issue("42")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(iss.Labels, "agent-failed") || slices.Contains(iss.Labels, "agent-in-progress") {
			t.Errorf("labels = %v, want agent-failed and not agent-in-progress", iss.Labels)
		}
		recs := read()
		if len(recs) != 1 {
			t.Fatalf("got %d records, want 1: %+v", len(recs), recs)
		}
		rec := recs[0]
		if rec.Event != report.EventSettled || rec.Key != dispatchkey.Issue("42") || rec.State != "failed" || rec.Note != "box never launched: boom" || rec.RecordID != "work:42@x" {
			t.Errorf("unexpected record: %+v", rec)
		}
		ops := settledOps(t, path)
		if len(ops) != 1 || ops[0].RecordID != "work:42@x" || ops[0].State != "failed" || ops[0].Reason != dispatchrecord.ReasonBoxFailed {
			t.Errorf("settled ops = %+v, want one failed/box-failed for work:42@x", ops)
		}
	})
}

// A Box whose final attempt failed after the out-of-memory killer fired
// settles as oom-killed, its note naming the limit (or uncapped) and the kill
// count.
func TestSettleBoxFailed_OOMKilledSettlesAsOOMKilled(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kill     runner.OOMKill
		err      error
		wantNote string
	}{
		{"capped", runner.OOMKill{Kills: 2, MemoryMax: 5 << 30}, nil, "memory limit 5g, 2 processes killed by the out-of-memory killer"},
		{"uncapped", runner.OOMKill{Kills: 1}, nil, "uncapped, 1 process killed by the out-of-memory killer"},
		{"with failure note", runner.OOMKill{Kills: 1}, errors.New("exit status 137"), "uncapped, 1 process killed by the out-of-memory killer; exit status 137"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := inProgressFake("42")
			d, path := boxFailedDispatcher(t)
			boxFailedAdapters(t, fc, nil, func(t *testing.T, s Settler) {
				testutil.InstallPipeReporter(t)
				fc.SetIssue(forge.Issue{Number: "42", Labels: []string{"agent-in-progress"}})
				stampDispatchStart(t, path)

				kill := tc.kill
				st := s.SettleBoxFailed(d, "42", dispatch.Result{Err: tc.err, OOMKill: &kill})

				if st.Reason() != dispatchrecord.ReasonOOMKilled || st.State() != forge.Failed || st.Note != tc.wantNote {
					t.Errorf("settlement = %+v, want failed/oom-killed with note %q", st, tc.wantNote)
				}
				ops := settledOps(t, path)
				if len(ops) != 1 || ops[0].State != "failed" || ops[0].Reason != dispatchrecord.ReasonOOMKilled {
					t.Errorf("settled ops = %+v, want one failed/oom-killed", ops)
				}
			})
		})
	}
}

// The record is what the host decided, not whether the tracker write landed
// (issue #3627); the warning names the tracker's error (issue #6067).
func TestSettleBoxFailed_RecordsAndWarnsOnFailedWrite(t *testing.T) {
	fc := inProgressFake("42")
	fc.TransitionStateErr = fmt.Errorf("boom")
	d, path := boxFailedDispatcher(t)

	boxFailedAdapters(t, fc, nil, func(t *testing.T, s Settler) {
		read := testutil.InstallPipeReporter(t)
		stampDispatchStart(t, path)

		var st Settlement
		got := testutil.CaptureStderr(t, func() { st = s.SettleBoxFailed(d, "42", dispatch.Result{Err: errors.New("box crashed")}) })

		if want := "    ?? #42: could not transition to state failed: boom\n"; !strings.Contains(got, want) {
			t.Errorf("stderr = %q, want it to contain %q", got, want)
		}
		if st.Reason() != dispatchrecord.ReasonBoxFailed || st.State() != forge.Failed {
			t.Errorf("settlement = %+v, want failed/box-failed", st)
		}
		if recs := read(); len(recs) != 1 || recs[0].Event != report.EventSettled {
			t.Errorf("records = %+v, want one settled", recs)
		}
		if ops := settledOps(t, path); len(ops) != 1 || ops[0].Reason != dispatchrecord.ReasonBoxFailed {
			t.Errorf("settled ops = %+v, want one box-failed", ops)
		}
	})
}

// JIRA_LIFECYCLE=status (issue #6353): a crashed Box whose Failed transition
// is refused leaves the card a comment and settles transition-refused.
func TestSettleBoxFailed_RefusedCommentsAndSettlesDistinctReason(t *testing.T) {
	testutil.InstallPipeReporter(t)
	fc := inProgressFake("42")
	fc.TransitionStateErr = fmt.Errorf("wrapped: %w", &forge.TransitionRefusedError{Issue: "42", From: "In Progress", To: "Blocked"})
	d, path := boxFailedDispatcher(t)

	boxFailedAdapters(t, fc, nil, func(t *testing.T, s Settler) {
		fc.CommentCalls = nil
		stampDispatchStart(t, path)

		var st Settlement
		testutil.CaptureStderr(t, func() { st = s.SettleBoxFailed(d, "42", dispatch.Result{Err: errors.New("box crashed")}) })

		if len(fc.CommentCalls) != 1 || fc.CommentCalls[0].Num != "42" || !strings.Contains(fc.CommentCalls[0].Body, `"Blocked"`) {
			t.Fatalf("comments = %+v, want one naming the target status on issue 42", fc.CommentCalls)
		}
		if st.Reason() != dispatchrecord.ReasonTransitionRefused || st.State() != forge.Failed {
			t.Errorf("settlement = %+v, want failed/transition-refused", st)
		}
		ops := settledOps(t, path)
		if len(ops) != 1 || ops[0].Reason != dispatchrecord.ReasonTransitionRefused {
			t.Fatalf("settled ops = %+v, want one failed/transition-refused", ops)
		}
		if n := ops[0].Note; !strings.Contains(n, "box crashed") || !strings.Contains(n, dispatchrecord.ReasonBoxFailed) {
			t.Errorf("note = %q, want the displaced reason and note kept", n)
		}
	})
}

// A Box failure is a live launcher settling the issue, so it drops the release
// record; a tracker write that fails leaves the issue in progress, so the count
// survives.
func TestSettleBoxFailed_ClearsReleaseRecordAfterLandedWrite(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantClears []string
	}{
		{"transitioned", nil, []string{"42"}},
		{"tracker write failed", fmt.Errorf("boom"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testutil.InstallPipeReporter(t)
			fc := inProgressFake("42")
			fc.TransitionStateErr = tc.err
			var cleared []string
			clearFn := func(num string) error { cleared = append(cleared, num); return nil }

			boxFailedAdapters(t, fc, clearFn, func(t *testing.T, s Settler) {
				cleared = nil
				fc.SetIssue(forge.Issue{Number: "42", Labels: []string{"agent-in-progress"}})
				testutil.CaptureStderr(t, func() { s.SettleBoxFailed(dispatch.NewFake(), "42", dispatch.Result{}) })
				if !slices.Equal(cleared, tc.wantClears) {
					t.Errorf("ClearReleaseRecord calls = %v, want %v", cleared, tc.wantClears)
				}
			})
		})
	}
}

// The Unclaimed skip of Settle.transitionState does not apply: a Box failure
// always moves the issue.
func TestSettleBoxFailed_IgnoresUnclaimed(t *testing.T) {
	testutil.InstallPipeReporter(t)
	fc := inProgressFake("42")
	c := baseConfig()
	c.Unclaimed = true
	s := newTestSettle(c, fc, fc)

	testutil.CaptureStderr(t, func() { s.SettleBoxFailed(dispatch.NewFake(), "42", dispatch.Result{Err: errors.New("x")}) })

	if len(fc.TransitionStateCalls) != 1 {
		t.Errorf("TransitionState calls = %v, want 1", fc.TransitionStateCalls)
	}
}

func stampDispatchStart(t *testing.T, path string) {
	t.Helper()
	stamp := hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpDispatchStart, Start: &hostop.DispatchStart{RecordID: "work:42@x"}})
	if err := os.WriteFile(path, []byte(stamp), 0o644); err != nil {
		t.Fatal(err)
	}
}
