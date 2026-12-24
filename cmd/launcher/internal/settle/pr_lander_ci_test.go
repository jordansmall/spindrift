package settle

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
	"spindrift.dev/launcher/internal/runner"
)

// ciStateCases are the rows where the CI rollup sequence the gate polls is the
// subject: which states it confirms green, which draw a fix pass, and which
// end the landing without one (issue #757: the gate swaps no label itself, so
// every row also pins the labels the settled landing leaves).
func ciStateCases() []prCase {
	failed := []string{"agent-failed"}
	flipThenMerge := []string{"MarkReady:" + testPR, "Merge:" + testPR}
	pending := forge.StatePending
	timedOut := "landing failed: ci-timeout: CI-watch deadline reached after 0s"
	errForbidden := errors.New("gh api graphql: 403 Forbidden")
	pollTimesOut := func(_ *testing.T, _ *forge.Fake, c *Config) { c.MergePollTimeout = 0 }
	withTimeout := func(n int) func(*testing.T, *forge.Fake, *Config) {
		return func(_ *testing.T, _ *forge.Fake, c *Config) { c.MergePollTimeout = n }
	}
	checkErrs := func(errs ...error) func(*testing.T, *forge.Fake, *Config) {
		return func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetCheckStateErrors(testPR, errs) }
	}
	errTransient := fmt.Errorf("gh api graphql: status 502: %w", forge.ErrCheckStateTransient)
	// retries sets the transient-retry budget the CI watch rides a flaky read out with.
	retries := func(max int, errs ...error) func(*testing.T, *forge.Fake, *Config) {
		return func(t *testing.T, fc *forge.Fake, c *Config) {
			c.Policy = retry.Policy{Max: max, Unit: time.Second}
			checkErrs(errs...)(t, fc, c)
		}
	}
	// An API error must not be silently dropped as StateNone.
	checkErrored := func(c prCase) prCase {
		c.want = settledAs(dispatchrecord.ReasonGateTerminal, "ci-check-error: "+errForbidden.Error())
		c.wantPRClosed, c.wantLabels, c.wantNoLabels = true, failed, complete
		c.wantComments = []string{"landing failed: ci-check-error: " + errForbidden.Error()}
		c.wantSteps = []Step{
			stepAt(testPR, StatusCheckStateError, "!! "+errForbidden.Error()),
			stepAt(testPR, StatusGateTerminal, "!! ci-check-error: "+errForbidden.Error()),
		}
		return c
	}
	// adoptedMerges is an adopted PR the registration guard lets through.
	adoptedMerges := func(c prCase) prCase {
		c.entry = entryAdopted
		c.want, c.wantLabels, c.wantNoLabels, c.wantMerged, c.wantCalls = merged, complete, failed, testPR, flipThenMerge
		return c
	}

	return []prCase{
		{
			name: "a rollup that never reports a check times out like a pending one", checks: []forge.RollupState{forge.StateNone},
			wantStatuses: []Status{detailOnly, StatusGateTerminal, StatusFailed},
			setup:        pollTimesOut, wantPRClosed: true, want: settledAs(dispatchrecord.ReasonGateTerminal, "ci-timeout: CI-watch deadline reached after 0s"),
			wantSteps:  []Step{stepAt(testPR, StatusGateTerminal, "!! ci-timeout: CI-watch deadline reached after 0s")},
			wantLabels: failed, wantNoLabels: complete, wantComments: []string{timedOut},
		},
		{
			// A partial check snapshot can briefly show SUCCESS before every job
			// registers, so the gate confirms with a second poll.
			name: "a success that turns failure in the confirmation poll draws a fix pass", maxFix: 1, checks: []forge.RollupState{green, red, green, green},
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
			wantSteps: []Step{fixPassStep(1, 1)}, wantFixes: 1,
		},
		{
			// A pending confirmation means another check registered but has not
			// settled, so the gate keeps waiting instead of calling it green.
			name: "a success that turns pending in the confirmation poll keeps waiting", checks: []forge.RollupState{green, pending, green, green},
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
		},
		checkErrored(prCase{
			name: "a check-state error on the first poll ends the landing", setup: checkErrs(errForbidden),
			wantStatuses: []Status{detailOnly, StatusCheckStateError, StatusGateTerminal, StatusFailed},
		}),
		checkErrored(prCase{
			name: "a non-transient check-state error ends the landing despite a retry budget", setup: retries(3, errForbidden),
			wantStatuses: []Status{detailOnly, StatusCheckStateError, StatusGateTerminal, StatusFailed},
		}),
		{
			name: "a transient check-state error is retried and the landing merges", checks: []forge.RollupState{green, green},
			setup:        retries(3, errTransient),
			wantStatuses: []Status{detailOnly, StatusCheckStateTransientRetry, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: flipThenMerge,
			wantSteps: []Step{stepAt(testPR, StatusCheckStateTransientRetry, "attempt=1/3  !! "+errTransient.Error())},
		},
		{
			name:         "a check-state error that stays transient ends the landing once the retries are spent",
			setup:        retries(2, errTransient, errTransient, errTransient),
			wantStatuses: []Status{detailOnly, StatusCheckStateTransientRetry, StatusCheckStateTransientRetry, StatusCheckStateError, StatusGateTerminal, StatusFailed},
			want:         settledAs(dispatchrecord.ReasonGateTerminal, "ci-check-error: "+errTransient.Error()),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete,
			wantComments: []string{"landing failed: ci-check-error: " + errTransient.Error()},
			wantSteps: []Step{
				stepAt(testPR, StatusCheckStateTransientRetry, "attempt=1/2  !! "+errTransient.Error()),
				stepAt(testPR, StatusCheckStateTransientRetry, "attempt=2/2  !! "+errTransient.Error()),
			},
		},
		{
			// The first backoff (Unit 2s) already passes the 1s deadline, so the
			// remaining retries never run and the watch times out, not errors.
			name: "a transient retry backoff that runs past the poll timeout ends as a timeout",
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				retries(3, errTransient, errTransient, errTransient)(t, fc, c)
				c.Policy.Unit = 2 * time.Second
				c.MergePollTimeout = 1
			},
			wantStatuses: []Status{detailOnly, StatusCheckStateTransientRetry, StatusGateTerminal, StatusFailed},
			want:         settledAs(dispatchrecord.ReasonGateTerminal, "ci-timeout: CI-watch deadline reached after 1s"),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete,
			wantComments: []string{"landing failed: ci-timeout: CI-watch deadline reached after 1s"},
			wantSteps: []Step{
				stepAt(testPR, StatusCheckStateTransientRetry, "attempt=1/3  !! "+errTransient.Error()),
				stepAt(testPR, StatusGateTerminal, "!! ci-timeout: CI-watch deadline reached after 1s"),
			},
		},
		checkErrored(prCase{
			name: "a check-state error on the confirmation poll ends the landing", setup: checkErrs(nil, errForbidden),
			wantStatuses: []Status{detailOnly, StatusCheckStateError, StatusGateTerminal, StatusFailed},
		}),

		// issue #1652: an unchanged head SHA can carry a terminal SUCCESS
		// inherited from an earlier run, so an adopted PR is not trusted until a
		// non-terminal state proves this run's checks are alive.
		adoptedMerges(prCase{
			name:         "adopted: a stale success is waited out until a fresh registration appears",
			wantStatuses: []Status{StatusAdopted, StatusVerifiedMerged},
			checks:       []forge.RollupState{green, green, pending, green, green},
		}),
		// issue #2475: the window is a bounded poll count (3 intervals), not a
		// side effect of a tight deadline, and is clamped to a smaller one.
		adoptedMerges(prCase{
			name:         "adopted: a settled success is taken when the deadline equals the registration window",
			wantStatuses: []Status{StatusAdopted, StatusVerifiedMerged},
			checks:       []forge.RollupState{green, green, green, green, green}, setup: withTimeout(3),
		}),
		adoptedMerges(prCase{
			name:         "adopted: a settled success is taken when the deadline is shorter than the registration window",
			wantStatuses: []Status{StatusAdopted, StatusVerifiedMerged},
			checks:       []forge.RollupState{green, green, green, green, green}, setup: withTimeout(2),
		}),
		// issue #2476: the generic reason when a real poll, not the window,
		// cleared the guard.
		{
			name: "adopted: a timeout after a genuine pending poll carries the generic reason", entry: entryAdopted,
			wantStatuses: []Status{StatusAdopted, StatusGateTerminal, StatusFailed},
			checks:       []forge.RollupState{pending}, setup: pollTimesOut,
			wantPRClosed: true, want: settledAs(dispatchrecord.ReasonGateTerminal, "ci-timeout: CI-watch deadline reached after 0s"),
			wantLabels: failed, wantNoLabels: complete, wantComments: []string{timedOut},
		},
	}
}

// ciConflictCases are the rows where a PR that conflicts with its base before
// CI ever ran leaves the rollup at NONE (GitHub builds no merge ref): the CI
// wait reads mergeability and answers a confirmed conflict instead of timing
// out.
func ciConflictCases() []prCase {
	none, green := forge.StateNone, forge.StateSuccess
	conflicting, mergeable := forge.MergeableConflicting, forge.MergeableMergeable
	failed := []string{"agent-failed"}
	respond := []string{"MarkDraft:" + testPR, "MarkReady:" + testPR, "MarkReady:" + testPR, "Merge:" + testPR}
	timeout := func(n int) func(*testing.T, *forge.Fake, *Config) {
		return func(_ *testing.T, _ *forge.Fake, c *Config) { c.MergePollTimeout = n }
	}
	// reads scripts the mergeability reads that precede the steady state, and
	// sets the poll timeout to n and the PR a draft, as it is until green.
	reads := func(n int, states ...forge.MergeableState) func(*testing.T, *forge.Fake, *Config) {
		return func(_ *testing.T, fc *forge.Fake, c *Config) {
			c.MergePollTimeout = n
			fc.SetMergeableStates(testPR, states)
			fc.SetDraft(testPR, true)
		}
	}
	timesOut := func(c prCase) prCase {
		c.wantStatuses = []Status{detailOnly, StatusGateTerminal, StatusFailed}
		c.want = settledAs(dispatchrecord.ReasonGateTerminal, "ci-timeout: CI-watch deadline reached after 5s")
		c.wantPRClosed, c.wantLabels, c.wantNoLabels = true, failed, complete
		c.wantComments = []string{"landing failed: ci-timeout: CI-watch deadline reached after 5s"}
		return c
	}
	var cases []prCase
	for _, tc := range []struct {
		name      string
		rebaseErr error
		resolves  int
		statuses  []Status
	}{
		{"host rebase", nil, 0, []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusPostForcePushWait, StatusVerifiedMerged}},
		{"conflict-resolve Box", errConflict, 1, []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusConflictResolve, StatusPostForcePushWait, StatusVerifiedMerged}},
	} {
		cases = append(cases, prCase{
			name:      "a conflicting PR whose rollup stays NONE is answered by the " + tc.name + " and lands",
			maxRebase: 3, rebaseErr: tc.rebaseErr, mergeable: mergeable,
			checks: []forge.RollupState{none, none, green, green, green, green},
			setup:  reads(100, conflicting, conflicting),
			want:   merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: respond,
			wantStatuses: tc.statuses, wantResolves: tc.resolves, wantRebases: 1,
		})
	}
	cases = append(cases, prCase{
		name:      "a conflict-resolve Box that fails fails the landing, not as a timeout",
		maxRebase: 3, rebaseErr: errConflict, resolveErr: errors.New("box exited 1"), mergeable: mergeable,
		checks:       []forge.RollupState{none, none},
		setup:        reads(100, conflicting, conflicting),
		want:         settledAs(dispatchrecord.ReasonLandingFailed, neverGreen+"conflict-resolve dispatch failed: box exited 1"),
		wantPRClosed: true, wantLabels: failed, wantNoLabels: complete,
		wantCalls:    []string{"MarkDraft:" + testPR},
		wantComments: []string{"box exited 1 — no green PR exists at the current head"},
		wantStatuses: []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusConflictResolve, StatusConflictResolveFailed, StatusLandingFailed, StatusFailed},
		wantResolves: 1, wantRebases: 1,
	})
	// No rebase budget runs no resolve: the draft that never went green is not
	// restored to ready and the landing fails, rather than handing off as
	// merge-blocked.
	cases = append(cases, prCase{
		name:      "a pre-CI conflict that no rebase answers fails the landing and leaves the PR a draft",
		maxRebase: 0, mergeable: mergeable,
		checks:       []forge.RollupState{none, none},
		setup:        reads(100, conflicting, conflicting),
		want:         settledAs(dispatchrecord.ReasonLandingFailed, "settle: conflict before CI left unresolved: merge conflict: PR conflicts with its base before CI ran"),
		wantPRClosed: true, wantLabels: failed, wantNoLabels: complete,
		wantCalls:    []string{"MarkDraft:" + testPR},
		wantComments: []string{"no green PR exists at the current head"},
		wantStatuses: []Status{detailOnly, StatusConflictBeforeCI, StatusLandingFailed, StatusFailed},
		check: func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
			t.Helper()
			if !fc.IsDraft(testPR) {
				t.Error("PR was flipped to ready, want it left a draft")
			}
		},
	})
	// The rebased head went green, so a failed restore to ready is a
	// mark-ready failure, not a head that never went green.
	errReadyDenied := errors.New("HTTP 403: Resource not accessible by integration")
	errRestoreDenied := fmt.Errorf("%w: %w", errRestoreReadyFailed, errReadyDenied)
	cases = append(cases, prCase{
		name:      "a pre-CI rebase whose green head cannot be restored to ready fails as mark-ready",
		maxRebase: 3, mergeable: mergeable,
		checks: []forge.RollupState{none, none, green, green},
		setup: func(t *testing.T, fc *forge.Fake, c *Config) {
			reads(100, conflicting, conflicting)(t, fc, c)
			fc.MarkReadyErr = errReadyDenied
		},
		want:         settledAs(dispatchrecord.ReasonMarkReadyFailed, errRestoreDenied.Error()),
		wantPRClosed: true, wantLabels: failed, wantNoLabels: complete,
		wantCalls:    []string{"MarkDraft:" + testPR, "MarkReady:" + testPR},
		wantComments: []string{markReadyFailedComment(errRestoreDenied)},
		wantStatuses: []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusPostForcePushWait, StatusMarkReadyFailed, StatusFailed},
		wantRebases:  1,
	})
	// A resolve that widens the diff into a guarded path holds the green head
	// for a human instead of merging it.
	cases = append(cases, prCase{
		name:      "a pre-CI conflict whose resolved head hits the merge guard is handed off, not merged",
		maxRebase: 3, rebaseErr: errConflict, mergeable: mergeable,
		guard:  ".github/**",
		checks: []forge.RollupState{none, none, green, green, green, green},
		setup:  reads(100, conflicting, conflicting),
		scriptDispatcher: func(d *dispatch.Fake, fc *forge.Fake) {
			d.On("ResolveConflict", func(int) { fc.SetPRFiles(testPR, []string{"src/main.go", ".github/workflows/ci.yml"}) })
		},
		want: prSettlement(dispatchrecord.ReasonMergeGuardHit), wantLabels: complete, wantNoLabels: failed,
		wantCalls:    []string{"MarkDraft:" + testPR, "MarkReady:" + testPR, "MarkReady:" + testPR},
		wantPRExact:  guardWording(".github/workflows/ci.yml"),
		wantStatuses: []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusConflictResolve, StatusPostForcePushWait, StatusMergeGuardHit},
		wantResolves: 1, wantRebases: 1,
	})
	// The pre-CI rebase's force-push resets the checks, and they come back red:
	// the fix pass runs and the gate loop carries on to the landing.
	cases = append(cases, prCase{
		name:      "a pre-CI rebase whose re-wait goes red draws a fix pass and the fixed head lands",
		maxRebase: 3, maxFix: 2, mergeable: mergeable,
		checks: []forge.RollupState{none, none, red, green, green, green, green},
		setup:  reads(100, conflicting, conflicting),
		want:   merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: []string{"MarkDraft:" + testPR, "MarkReady:" + testPR, "Merge:" + testPR},
		wantStatuses: []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusPostForcePushWait, StatusPostForcePushRed, detailOnly, StatusVerifiedMerged},
		wantSteps:    []Step{stepAt(testPR, StatusPostForcePushRed, ""), fixPassStep(1, 2)},
		wantFixes:    1, wantRebases: 1,
	})
	// A Reclaim mark landing in the read that confirms the conflict is caught
	// before the response demotes, rebases or dispatches anything.
	cases = append(cases, prCase{
		name:      "a stop landing as the pre-CI conflict is confirmed abandons before any response",
		maxRebase: 3, mergeable: mergeable,
		checks: []forge.RollupState{none, none},
		setup:  reads(100, conflicting, conflicting),
		midCall: func(fc *forge.Fake, _ *dispatch.Fake, mark func()) {
			fc.On("CheckState", func(n int) {
				if n == 2 {
					mark()
				}
			})
		},
		wantStatuses:  []Status{detailOnly},
		wantAbandoned: true,
	})
	cases = append(cases, prCase{
		name:      "a pre-CI conflict-resolve skipped for a live run abandons",
		maxRebase: 3, rebaseErr: errConflict, mergeable: mergeable,
		resolveErr:    fmt.Errorf("resolve conflict: %w", runner.ErrAlreadyRunning),
		checks:        []forge.RollupState{none, none},
		setup:         reads(100, conflicting, conflicting),
		wantStatuses:  []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusConflictResolve, StatusAlreadyInFlight},
		wantSteps:     []Step{stepAt(testPR, StatusAlreadyInFlight, "~~ conflict-resolve skipped; live run continues")},
		wantAbandoned: true, wantCalls: []string{"MarkDraft:" + testPR}, wantResolves: 1, wantRebases: 1,
	})
	for _, tc := range []struct {
		name  string
		state forge.MergeableState
	}{{"mergeable", mergeable}, {"unknown", forge.MergeableUnknown}} {
		cases = append(cases, timesOut(prCase{
			name: "a rollup that stays NONE on a " + tc.name + " PR still times out", maxRebase: 3, mergeable: tc.state,
			checks: []forge.RollupState{none}, setup: timeout(5),
		}))
	}
	readFails := timesOut(prCase{
		name: "a failed mergeability read amid NONE polls keeps waiting", maxRebase: 3, mergeable: conflicting,
		checks: []forge.RollupState{none}, setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
			c.MergePollTimeout = 5
			fc.MergeableErr = errors.New("gh api pulls: 502")
		},
		wantStepsLike: []Step{stepAt(testPR, StatusMergeableCheckError, "!! gh api pulls: 502")},
	})
	// Each of the NONE polls logs its failed read: a 5s timeout at a 1s interval
	// polls at t=0..5, six times.
	readFails.wantStatuses = append([]Status{detailOnly}, append(slices.Repeat([]Status{StatusMergeableCheckError}, 6), StatusGateTerminal, StatusFailed)...)
	// The full slice expression caps flipOnly so no row's append can
	// overwrite respond[3].
	flipOnly := respond[:3:3]
	for _, tc := range []struct {
		mode   string
		want   string
		extra  []string
		status Status
	}{
		{"manual", dispatchrecord.ReasonManual, nil, StatusAgentComplete},
		{"auto", dispatchrecord.ReasonAutoMergeEnqueued, []string{"EnqueueAutoMerge:" + testPR}, StatusAutoMergeEnqueued},
	} {
		cases = append(cases, prCase{
			name:      "a rollup that stays NONE is probed and the conflict rebased under " + tc.mode + " mode",
			maxRebase: 3, mergeable: mergeable, mergeMode: tc.mode,
			checks: []forge.RollupState{none, none, green, green, green, green},
			setup:  reads(100, conflicting, conflicting),
			want:   prSettlement(tc.want), wantLabels: complete, wantNoLabels: failed,
			wantCalls:    append(flipOnly, tc.extra...),
			wantStatuses: []Status{detailOnly, StatusConflictBeforeCI, StatusRebaseRetry, StatusPostForcePushWait, tc.status},
			wantRebases:  1,
		})
	}
	cases = append(cases,
		readFails,
		timesOut(prCase{
			name: "a single conflicting reading amid NONE polls does not act", maxRebase: 3, mergeable: mergeable,
			checks: []forge.RollupState{none}, setup: reads(5, conflicting),
		}),
		timesOut(prCase{
			name: "a conflicting reading separated by a non-NONE rollup does not act", maxRebase: 3, mergeable: mergeable,
			checks: []forge.RollupState{none, forge.StatePending, none}, setup: reads(5, conflicting, conflicting),
		}),
		timesOut(prCase{
			name: "a rollup that stays NONE on a draft is not probed where the forge reports drafts unmergeable", maxRebase: 3,
			mergeable: mergeable, forgeRow: backend.Forgejo,
			checks: []forge.RollupState{none}, setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
				c.MergePollTimeout = 5
				fc.DraftUnmergeable = true
				fc.SetDraft(testPR, true)
			},
			check: mergeableReads(0),
		}),
	)
	return cases
}
