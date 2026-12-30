package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/recovery"
	"spindrift.dev/launcher/internal/recovery/record"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/waves"
)

// The verb seam: what the recover verbs print and return around the recovery
// module. The module's own lifecycle is pinned in
// internal/recovery; these tests are the only ones that match status text.

func TestRenderOutcome(t *testing.T) {
	c := reconcileConfig()
	for _, tc := range []struct {
		name    string
		out     recovery.Outcome
		wantOut string
		wantErr string
	}{
		{"unreviewed miss", recovery.Outcome{Miss: recovery.MissUnreviewed},
			"    #42  status=skipped  note=" + dispatchrecord.UnreviewedNote + "; needs human triage\n", ""},
		{"relay-failed miss", recovery.Outcome{Miss: recovery.MissRelayFailed, MissErr: errors.New("relay: boom")},
			"    #42  status=failed  note=relay: boom\n", ""},
		{"relay-failed miss on a workflow permission refusal",
			recovery.Outcome{Miss: recovery.MissRelayFailed, MissErr: fmt.Errorf("relay: %w", forge.ErrWorkflowPermissionDenied)},
			"    #42  status=failed  note=relay: " + forge.ErrWorkflowPermissionDenied.Error() + "; " + forge.WorkflowPermissionRemedy("42") + "\n", ""},
		{"no-PR miss", recovery.Outcome{Miss: recovery.MissNoPR},
			"    #42  status=skipped  note=no open PR on " + forge.AgentBranchName(c.BranchPrefix, "42") + "\n", ""},
		{"declined", recovery.Outcome{Result: recovery.Declined, Cause: "issue 42: no open PR"},
			"    #42  status=recover-declined  note=issue 42: no open PR\n", ""},
		{"parked", recovery.Outcome{Result: recovery.Parked, Cause: "could not land"},
			"    #42  status=failed  note=could not land\n", ""},
		{"stopped with a cause", recovery.Outcome{Result: recovery.Stopped, Cause: "stopped before recover finished"},
			"    #42  status=failed  note=stopped before recover finished\n", ""},
		{"stopped without a cause", recovery.Outcome{Result: recovery.Stopped}, "", ""},
		{"released", recovery.Outcome{Result: recovery.Released, Cause: "no longer needed"},
			"    #42  status=released  note=no longer needed\n", ""},
		{"warnings go to stderr", recovery.Outcome{Warnings: []string{"comment failed"}},
			"", "    ?? comment failed\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			renderOutcome(c, "42", tc.out, &stdout, &stderr)
			if stdout.String() != tc.wantOut || stderr.String() != tc.wantErr {
				t.Errorf("stdout = %q, stderr = %q; want %q, %q", stdout.String(), stderr.String(), tc.wantOut, tc.wantErr)
			}
		})
	}
}

// firstPlan is the scan's first plan for the fixture, made before a test turns
// it stale.
func (x *queueRecoverFixture) firstPlan(t *testing.T) recovery.Plan {
	t.Helper()
	s := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	for p, err := range recoverPlans(x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, s, false, 1) {
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Fatal("no plan")
	return recovery.Plan{}
}

// A plan gone stale between planning and the take is skipped with a line of
// its own, and the scan moves on.
func TestRecoverTake_StalePlanRendersSkipLine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stale func(t *testing.T, x *queueRecoverFixture)
		want  string
	}{
		{"lock held", func(t *testing.T, x *queueRecoverFixture) {
			release, err := dispatch.ClaimIssue(x.dir, "42")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "    #42  status=skipped  note=another launcher process still owns this issue (Box live or run settling)\n"},
		{"backing off", func(t *testing.T, x *queueRecoverFixture) {
			x.seedRecord(t, "42", record.Record{Count: 2, Last: time.Now()})
		}, "    #42  status=skipped  note=backing off after 2 failed attempts\n"},
		{"no longer failed", func(_ *testing.T, x *queueRecoverFixture) {
			x.fc.SetIssue(forge.Issue{Number: "42", Labels: []string{x.c.Label}})
		}, "    #42  status=skipped  note=no longer wears " + reconcileConfig().FailedLabel + "\n"},
		{"already claimed", func(_ *testing.T, x *queueRecoverFixture) {
			x.fc.TransitionStateErr = forge.ErrAlreadyClaimed
		}, "    #42  status=skipped  note=another actor already moved this issue off " + reconcileConfig().FailedLabel + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			x.c.TransientBackoffSecs = 3600
			x.addFailed(t, "42", "ready")
			p := x.firstPlan(t)
			tc.stale(t, x)
			s := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
			taker := newRecoveryTaker(x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, runner.NewFake()), s, s.Registry(), nil, nil)

			var stdout strings.Builder
			err := recoverTake(x.c, taker, p, &stdout, io.Discard)

			if !errors.Is(err, errRecoverIneligible) {
				t.Errorf("err = %v, want errRecoverIneligible so the scan moves on", err)
			}
			if stdout.String() != tc.want {
				t.Errorf("stdout = %q, want %q", stdout.String(), tc.want)
			}
		})
	}
}

func TestRecoverQueueScan_EmptyQueuePrintsItsLine(t *testing.T) {
	x := newQueueRecoverFixture(t)
	s := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)

	var stdout strings.Builder
	err := recoverQueueScan(nil, nil, x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, nil), s, s.Registry(), false, &stdout, io.Discard)

	want := "recover: no " + x.c.FailedLabel + " issue has a landable bundle and a genuine ready self-report\n"
	if !errors.Is(err, errQueueEmpty) || stdout.String() != want {
		t.Errorf("err = %v, stdout = %q; want errQueueEmpty and %q", err, stdout.String(), want)
	}
}

// launchContext is the verb's world over the fixture; cleaned reports whether
// the verb ran lc.cleanup.
func (x *queueRecoverFixture) launchContext(t *testing.T, cleaned *bool) *launchContext {
	t.Helper()
	s := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
	return &launchContext{
		config: x.c, pwd: x.dir, issueTracker: x.tracker, codeForge: x.cf, capabilities: capsFor(x.tracker, x.cf),
		factory: testFactory(t, x.dir, runner.NewFake()), merge: s, terminated: s.Registry(),
		cleanup: func() { *cleaned = true },
	}
}

// A held lock is skipped and the scan moves on to the next issue, which it
// takes alone: the third is never attempted.
func TestCmdRecoverQueueScan_SkipsAHeldIssueAndAttemptsOneMore(t *testing.T) {
	x := newQueueRecoverFixture(t)
	for _, num := range []string{"41", "42", "43"} {
		x.addFailed(t, num, "ready")
	}
	release, err := dispatch.ClaimIssue(x.dir, "41")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	var cleaned bool

	code := cmdRecoverQueueScan(x.launchContext(t, &cleaned), false, io.Discard, io.Discard)

	if code != int(exitcode.Dispatched) {
		t.Errorf("exit = %d, want %d", code, int(exitcode.Dispatched))
	}
	if got := x.claimed(); !slices.Equal(got, []string{"42"}) {
		t.Errorf("claimed = %v, want only #42, the first behind the held #41", got)
	}
	if !cleaned {
		t.Error("cmdRecoverQueueScan did not run lc.cleanup()")
	}
}

func TestRecoverQueueScan_ExitCodes(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, x *queueRecoverFixture) int
		want exitcode.Dispatch
	}{
		{"nothing eligible", func(t *testing.T, x *queueRecoverFixture) int {
			return x.run(t)
		}, exitcode.QueueEmpty},
		{"a forge with no PRs", func(t *testing.T, x *queueRecoverFixture) int {
			x.addFailed(t, "42", "ready")
			caps := capsFor(x.tracker, x.cf)
			caps.PRForge = nil
			return x.scanWith(t, x.tracker, caps)
		}, exitcode.Failed},
		{"an operator stop before the scan", func(t *testing.T, x *queueRecoverFixture) int {
			x.addFailed(t, "42", "ready")
			x.stop()
			return x.run(t)
		}, exitcode.SignalledStop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			if got := tc.run(t, x); got != int(tc.want) {
				t.Errorf("exit = %d, want %d", got, int(tc.want))
			}
			if tc.want != exitcode.QueueEmpty {
				x.assertUntouched(t)
			}
		})
	}
}

// A stopped hand-run exits as a signalled stop rather than a success, and an
// issue another launcher owns is skipped with a line rather than taken. The
// line's text is pinned in TestRecoverTake_StalePlanRendersSkipLine.
func TestRecoverIssue(t *testing.T) {
	closed := func() chan struct{} {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	for _, tc := range []struct {
		name       string
		stop       <-chan struct{}
		abort      <-chan struct{}
		hold       bool
		wantStop   bool
		wantOutput bool
	}{
		{name: "operator stop", stop: closed(), wantStop: true},
		{name: "operator abort", abort: closed(), wantStop: true},
		{name: "lock held", hold: true, wantOutput: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newQueueRecoverFixture(t)
			x.addFailed(t, "42", "ready")
			if tc.hold {
				release, err := dispatch.ClaimIssue(x.dir, "42")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
			}
			s := testNewSettle(x.c, x.tracker, testWired(x.tracker), x.cf)
			var stdout strings.Builder

			err := recoverIssue(tc.stop, tc.abort, x.c, x.tracker, x.cf, capsFor(x.tracker, x.cf), x.dir, testFactory(t, x.dir, runner.NewFake()), s, s.Registry(), "42", &stdout, io.Discard)

			if tc.wantStop && !errors.Is(err, waves.ErrSignalledStop) {
				t.Errorf("err = %v, want waves.ErrSignalledStop", err)
			}
			if !tc.wantStop && err != nil {
				t.Errorf("err = %v, want nil", err)
			}
			if (stdout.Len() > 0) != tc.wantOutput {
				t.Errorf("stdout = %q, want a skip line only when the lock is held", stdout.String())
			}
		})
	}
}

func TestRecoverExit(t *testing.T) {
	miss := errors.New("issue 42: no open PR")
	for _, tc := range []struct {
		name       string
		err        error
		want       exitcode.Dispatch
		wantReason string
	}{
		{"landed", nil, exitcode.Dispatched, ""},
		{"operator stop", waves.ErrSignalledStop, exitcode.SignalledStop, ""},
		{"miss", miss, exitcode.Failed, "recover-reason=" + miss.Error() + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "output")
			t.Setenv("GITHUB_OUTPUT", output)
			var stderr strings.Builder

			got := recoverExit(tc.err, &stderr)

			if got != int(tc.want) {
				t.Errorf("exit = %d, want %d", got, int(tc.want))
			}
			written, err := os.ReadFile(output)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if string(written) != tc.wantReason {
				t.Errorf("GITHUB_OUTPUT = %q, want %q", written, tc.wantReason)
			}
			if (stderr.Len() > 0) != (tc.want == exitcode.Failed) {
				t.Errorf("stderr = %q, want a line only for a failure", stderr.String())
			}
		})
	}
}

// Planning and taking read one PR-lookup bound, so a transient forge error is
// retried the same number of times in both.
func TestRecoveryConfig_PRAttemptsIsTheTransientRetryBoundPlusOne(t *testing.T) {
	c := reconcileConfig()
	c.TransientRetryMax = 4
	if got := recoveryConfig(c).PRAttempts; got != 5 {
		t.Errorf("PRAttempts = %d, want 5", got)
	}
}
