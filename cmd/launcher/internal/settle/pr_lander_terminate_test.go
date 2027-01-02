package settle

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/retry"
)

// terminateCases are the rows where a Reclaim lands while Settle stands in the
// PR landing: one row per stop point, each of which must abandon without
// committing tracker state or posting a comment, since the stop already
// released the issue (ADR 0024, issue #3523).
func terminateCases() []prCase {
	flip := []string{"MarkReady:" + testPR}
	reds := []forge.RollupState{red, red, red, red}
	pending := []forge.RollupState{forge.StatePending}
	reaped := errors.New("exit status 137") // what Reclaim's SIGKILL leaves a Box with

	// stopOn marks the issue terminated as the named forge method is entered.
	stopOn := func(method string) func(*forge.Fake, *dispatch.Fake, func()) {
		return func(fc *forge.Fake, _ *dispatch.Fake, mark func()) { fc.On(method, func(int) { mark() }) }
	}
	// stopInBox marks the issue terminated as the named Box dispatch starts.
	stopInBox := func(method string) func(*forge.Fake, *dispatch.Fake, func()) {
		return func(_ *forge.Fake, d *dispatch.Fake, mark func()) { d.On(method, func(int) { mark() }) }
	}
	// stopOnSleep marks the issue terminated in the first pause through the
	// injected clock; the mark itself arrives once Settle exists.
	var stopNow func()
	stopOnSleep := func(c *Config) {
		c.Clock = dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) { stopNow() }}
	}
	armSleep := func(_ *forge.Fake, _ *dispatch.Fake, mark func()) { stopNow = mark }
	stale := func(_ *testing.T, fc *forge.Fake, c *Config) {
		c.PreflightStaleBase = true
		fc.SetNeedsUpdate(testPR, true)
	}

	errReadyDenied := errors.New("HTTP 403: Resource not accessible by integration")
	transientReady := fmt.Errorf("gh pr ready: 502: %w", forge.ErrMarkReadyTransient)
	// stopInReadyBackoff lands the stop in the backoff that follows the nth
	// MarkReady call, past the gate's own confirm sleeps.
	stopInReadyBackoff := func(nth int) (func(*testing.T, *forge.Fake, *Config), func(*forge.Fake, *dispatch.Fake, func())) {
		armed := false
		return func(_ *testing.T, _ *forge.Fake, c *Config) {
				c.Policy = retry.Policy{Max: 3, Unit: 5 * time.Second}
				c.Clock = dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) {
					if armed {
						stopNow()
					}
				}}
			}, func(fc *forge.Fake, _ *dispatch.Fake, mark func()) {
				stopNow = mark
				fc.On("MarkReady", func(n int) { armed = n == nth })
			}
	}
	gateBackoffSetup, gateBackoffMid := stopInReadyBackoff(1)
	rewaitBackoffSetup, rewaitBackoffMid := stopInReadyBackoff(2)

	// verifyReadStop fails a read once the ready arm's merge lands and stops in
	// the first backoff after it, past the gate's own pauses.
	verifyReadStop := func(failRead func(*forge.Fake)) func(*testing.T, *forge.Fake, *Config) {
		return func(_ *testing.T, fc *forge.Fake, c *Config) {
			armed := false
			c.Policy = retry.Policy{Max: 3, Unit: 5 * time.Second}
			c.Clock = dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) {
				if armed {
					stopNow()
				}
			}}
			fc.On("Merge", func(int) { failRead(fc); armed = true })
		}
	}

	var polls int

	return []prCase{
		{
			name: "a stop before the first poll abandons", checks: pending,
			wantStatuses:  []Status{detailOnly},
			midCall:       func(_ *forge.Fake, _ *dispatch.Fake, mark func()) { mark() },
			wantAbandoned: true,
		},
		{
			// The deadline is far past the fifth poll, so a missed mark would run on.
			name: "a stop mid-poll abandons at the next checkpoint", checks: pending,
			wantStatuses: []Status{detailOnly},
			midCall: func(fc *forge.Fake, _ *dispatch.Fake, mark func()) {
				fc.On("CheckState", func(n int) {
					polls = n
					if n >= 5 {
						mark()
					}
				})
			},
			wantAbandoned: true,
			check: func(t *testing.T, _ *forge.Fake, _ *dispatch.Fake) {
				if polls != 5 {
					t.Errorf("CheckState polled %d times, want 5: a mid-poll stop must not run toward the deadline", polls)
				}
			},
		},
		{
			// A drain that never escalates to a stop must not shorten a settle (issue #3523).
			name: "a poll nobody stops runs the full deadline", checks: pending,
			wantStatuses: []Status{detailOnly, StatusGateTerminal, StatusFailed},
			wantPRClosed: true, want: settledAs(dispatchrecord.ReasonGateTerminal, "ci-timeout: CI-watch deadline reached after 100s"),
			wantSteps:  []Step{stepAt(testPR, StatusGateTerminal, "!! ci-timeout: CI-watch deadline reached after 100s")},
			wantLabels: []string{"agent-failed"}, wantNoLabels: []string{"agent-complete"},
			wantComments: []string{"landing failed: ci-timeout: CI-watch deadline reached after 100s"},
		},
		{
			name: "a stop on the poll that hits the deadline abandons instead of failing", checks: pending,
			wantStatuses:  []Status{detailOnly},
			setup:         func(_ *testing.T, _ *forge.Fake, c *Config) { c.MergePollTimeout = 0 },
			midCall:       stopOn("CheckState"),
			wantAbandoned: true,
		},
		{
			name: "a stop on the red poll with no fix budget abandons instead of failing", checks: []forge.RollupState{red},
			wantStatuses:  []Status{detailOnly},
			midCall:       stopOn("CheckState"),
			wantAbandoned: true,
		},
		{
			name: "a stop during the success-confirm pause abandons before the ready flip", mergeMode: "manual",
			wantStatuses:  []Status{detailOnly},
			setup:         func(_ *testing.T, _ *forge.Fake, c *Config) { stopOnSleep(c) },
			midCall:       armSleep,
			wantAbandoned: true,
		},
		{
			// The first pause is the gate's success-confirm; the second is the
			// merge-transient backoff, which must not sleep out its wait and merge again.
			name: "a stop during a merge-transient backoff abandons instead of merging again", mergeErrs: []error{forge.ErrMergeTransient, nil},
			wantStatuses: []Status{detailOnly, StatusMergeTransientRetry},
			setup: func(_ *testing.T, _ *forge.Fake, c *Config) {
				c.Policy = retry.Policy{Max: 3, Unit: 5 * time.Second}
				sleeps := 0
				c.Clock = dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) {
					if sleeps++; sleeps == 2 {
						stopNow()
					}
				}}
			},
			midCall: armSleep, wantAbandoned: true, wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR},
		},
		{
			name: "a stop during the ready flip abandons before the manual hand-off", mergeMode: "manual",
			wantStatuses: []Status{detailOnly, StatusAgentComplete},
			midCall:      stopOn("MarkReady"), wantAbandoned: true, wantCalls: flip,
		},
		{
			// A non-transient failure returns from the retry loop with no stop
			// check, so failMarkReady must re-check the mark itself.
			name:         "a stop during a failing ready flip abandons instead of failing the landing",
			wantStatuses: []Status{detailOnly},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.MarkReadyErr = errReadyDenied },
			midCall:      stopOn("MarkReady"), wantAbandoned: true, wantCalls: flip,
		},
		{
			name:         "a stop during the last transient ready flip abandons instead of failing the landing",
			wantStatuses: []Status{detailOnly},
			setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
				c.Policy = retry.Policy{Max: 0, Unit: time.Second}
				fc.MarkReadyErr = transientReady
			},
			midCall: stopOn("MarkReady"), wantAbandoned: true, wantCalls: flip,
		},
		{
			name:         "a stop during a check-state transient backoff abandons instead of failing the run",
			wantStatuses: []Status{detailOnly, StatusCheckStateTransientRetry},
			setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
				c.Policy = retry.Policy{Max: 3, Unit: 5 * time.Second}
				c.Clock = dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) { stopNow() }}
				fc.SetCheckStateErrors(testPR, []error{fmt.Errorf("gh api graphql: 502: %w", forge.ErrCheckStateTransient)})
			},
			midCall: armSleep, wantAbandoned: true,
		},
		{
			name:         "a stop during a ready-flip transient backoff abandons instead of flipping again",
			wantStatuses: []Status{detailOnly, StatusMarkReadyTransientRetry},
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				gateBackoffSetup(t, fc, c)
				fc.MarkReadyErrs = []error{transientReady}
			},
			midCall: gateBackoffMid, wantAbandoned: true, wantCalls: flip,
		},
		{
			name:         "a stop during the post-force-push ready-flip backoff abandons instead of failing",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusMarkReadyTransientRetry},
			checks:       []forge.RollupState{green, green, green, green},
			maxRebase:    5, mergeErrs: []error{errConflict},
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				rewaitBackoffSetup(t, fc, c)
				fc.MarkReadyErrs = []error{nil, transientReady}
			},
			midCall: rewaitBackoffMid, wantAbandoned: true, wantRebases: 1,
			wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR, "MarkDraft:" + testPR, "MarkReady:" + testPR},
		},
		{
			// The mark lands ahead of the hold's own PR comment, which still fires.
			name: "a stop while the merge guard reads the PR's files abandons", mergeMode: "manual",
			wantStatuses: []Status{detailOnly, StatusMergeGuardHit},
			guard:        ".github/**", files: []string{".github/workflows/ci.yml"},
			midCall: stopOn("ListPRFiles"), wantAbandoned: true, wantCalls: flip,
			wantPRExact: guardWording(".github/workflows/ci.yml"),
		},
		{
			name:         "a stop during the ready flip keeps an immediate merge from retrying a conflict",
			wantStatuses: []Status{detailOnly},
			maxRebase:    5, mergeErrs: []error{errConflict},
			midCall: stopOn("MarkReady"), wantAbandoned: true, wantCalls: flip,
		},
		{
			// preflightStaleBase force-pushes, so it must not run for a stopped issue (issue #943).
			name: "a stop before the stale-base preflight skips its rebase", maxRebase: 3, setup: stale,
			wantStatuses: []Status{detailOnly},
			midCall:      stopOn("MarkReady"), wantAbandoned: true, wantCalls: flip,
		},
		{
			name: "a stop during the stale-base rebase abandons before the re-wait", maxRebase: 3, setup: stale,
			wantStatuses: []Status{detailOnly, StatusStaleBaseRebase, StatusPostForcePushWait},
			midCall:      stopOn("Rebase"), wantAbandoned: true, wantCalls: flip, wantRebases: 1,
		},
		{
			name: "a stop during the stale-base push-retry backoff abandons before the re-wait", maxRebase: 3,
			wantStatuses: []Status{detailOnly, StatusStaleBaseRebase, StatusRebasePushRetry},
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				stale(t, fc, c)
				fc.RebaseErrs = []error{forge.ErrTransientPushFailure, nil}
			},
			midCall: stopOn("Rebase"), wantAbandoned: true, wantCalls: flip, wantRebases: 1,
		},
		{
			name:         "a stop during a plain rebase abandons the re-wait, not never-green",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait},
			maxRebase:    5, mergeErrs: []error{errConflict},
			midCall: stopOn("Rebase"), wantAbandoned: true, wantRebases: 1,
			wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR, "MarkDraft:" + testPR},
		},
		{
			name:         "a stop during the rebase push-retry backoff abandons the re-wait, not never-green",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusRebasePushRetry},
			maxRebase:    5, mergeErrs: []error{errConflict},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.RebaseErrs = []error{forge.ErrTransientPushFailure, nil}
			},
			midCall: stopOn("Rebase"), wantAbandoned: true, wantRebases: 1,
			wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR, "MarkDraft:" + testPR},
		},
		{
			name:         "a stop during the conflict-resolve Box abandons the re-wait, not never-green",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusConflictResolve},
			maxRebase:    5, mergeErrs: []error{errConflict}, rebaseErr: errConflict,
			midCall: stopInBox("ResolveConflict"), wantAbandoned: true,
			wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR, "MarkDraft:" + testPR}, wantResolves: 1, wantRebases: 1,
		},
		{
			name:         "a conflict-resolve Box reaped by the stop abandons, not never-green",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusConflictResolve},
			maxRebase:    5, mergeErrs: []error{errConflict}, rebaseErr: errConflict, resolveErr: reaped,
			midCall: stopInBox("ResolveConflict"), wantAbandoned: true,
			wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR, "MarkDraft:" + testPR}, wantResolves: 1, wantRebases: 1,
		},
		{
			name: "a stale-base conflict-resolve Box reaped by the stop abandons", maxRebase: 3, setup: stale,
			wantStatuses: []Status{detailOnly, StatusStaleBaseRebase, StatusConflictResolve},
			rebaseErr:    errConflict, resolveErr: reaped,
			midCall: stopInBox("ResolveConflict"), wantAbandoned: true,
			wantCalls: []string{"MarkReady:" + testPR, "MarkDraft:" + testPR}, wantResolves: 1, wantRebases: 1,
		},
		{
			// The off-script status=merged arm commits nothing before its reads, so
			// a stop landing in a read's backoff must not sleep out the wait, read
			// again, or close and demote the issue the stop already released.
			name: "a stop during a merged self-report's verify-read backoff abandons the read", shape: shapeGithub,
			labels: []string{"agent-in-progress", "agent-complete"},
			result: &dispatch.Result{Resolved: outcome.Resolved{
				Found:   true,
				Outcome: outcome.Outcome{Issue: "1", Landing: "ignored", Status: "merged", Note: "ok"},
			}},
			wantStatuses: []Status{detailOnly, StatusMergeUnverifiedReadRetry},
			setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
				c.Policy = retry.Policy{Max: 3, Unit: 5 * time.Second}
				fc.PRForBranchErr = errors.New("api down")
				c.Clock = dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) { stopNow() }}
			},
			midCall: armSleep, wantAbandoned: true, wantPRClosed: true, wantCalls: []string{},
		},
		{
			// The ready arm's merge commits before verifyMerged runs, so the settle
			// keeps its merged verdict; a stop in a verify read must still surface
			// errAbandoned, leaving the issue open and unannotated instead of
			// closing it, demoting it, or posting a usage comment.
			name:         "a stop during a ready landing's PR-state verify-read backoff abandons the read",
			wantStatuses: []Status{detailOnly, StatusMergeUnverifiedReadRetry},
			setup:        verifyReadStop(func(fc *forge.Fake) { fc.PRStateErr = errors.New("api down") }),
			midCall:      armSleep, want: merged, wantLabels: []string{"agent-complete"}, wantMerged: testPR, wantClosed: []string{},
			wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR}, check: assertVerifyReadAbandoned,
		},
		{
			name:         "a stop during a ready landing's issue verify-read backoff abandons the read",
			wantStatuses: []Status{detailOnly, StatusMergeUnverifiedReadRetry},
			setup:        verifyReadStop(func(fc *forge.Fake) { fc.IssueErr = errors.New("api down") }),
			midCall:      armSleep, want: merged, wantLabels: []string{"agent-complete"}, wantMerged: testPR, wantClosed: []string{},
			wantCalls: []string{"MarkReady:" + testPR, "Merge:" + testPR}, check: assertVerifyReadAbandoned,
		},
		{
			name: "a stop during a fix pass ends the retry loop", maxFix: 3, checks: reds,
			wantStatuses: []Status{detailOnly, detailOnly},
			midCall:      stopInBox("Fix"), wantAbandoned: true, wantFixes: 1,
		},
		{
			name: "a fix pass reaped by the stop abandons instead of failing", maxFix: 3, checks: []forge.RollupState{red},
			wantStatuses:     []Status{detailOnly, detailOnly},
			scriptDispatcher: func(d *dispatch.Fake, _ *forge.Fake) { d.FixResult = dispatch.Failed(dispatch.Result{}) },
			midCall:          stopInBox("Fix"), wantAbandoned: true, wantFixes: 1,
		},
		{
			name: "a stop during the fix-no-op confirm pause abandons instead of failing", maxFix: 3, checks: []forge.RollupState{red},
			wantStatuses: []Status{detailOnly, detailOnly},
			setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
				fc.SetHeadCommitSHAs(testPR, []string{"sha-unchanged", "sha-unchanged", "sha-unchanged"})
				stopOnSleep(c)
			},
			midCall: armSleep, wantAbandoned: true, wantFixes: 1,
		},
		{
			name: "a fix pass that succeeds under a stop relays no bundle beyond the draft-PR hand-off", shape: shapeGithub,
			wantStatuses: []Status{detailOnly, detailOnly},
			maxFix:       3, checks: []forge.RollupState{red},
			setup: func(_ *testing.T, _ *forge.Fake, c *Config) {
				c.OutboxDir = func(num string) string { return "/outbox/" + num }
			},
			midCall: stopInBox("Fix"), wantAbandoned: true, wantFixes: 1,
			check: func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
				if len(fc.RelayBundleCalls) != 1 {
					t.Errorf("RelayBundle calls = %+v, want only the hand-off relay for a released issue", fc.RelayBundleCalls)
				}
			},
		},
	}
}

// assertVerifyReadAbandoned checks a stop in verifyMerged's read left only the
// merge's own complete transition and no comment, usage report included.
func assertVerifyReadAbandoned(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
	t.Helper()
	if len(fc.TransitionStateCalls) != 1 || fc.TransitionStateCalls[0].To != forge.Complete {
		t.Errorf("TransitionState calls = %+v, want only the merge's in-progress to complete", fc.TransitionStateCalls)
	}
	if len(fc.CommentCalls) != 0 {
		t.Errorf("Comment calls = %+v, want none after the stop", fc.CommentCalls)
	}
}
