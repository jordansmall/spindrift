package settle

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/retry"
	"spindrift.dev/launcher/internal/usage"
)

// fixPassStep is the progress step announcing fix pass n of of.
func fixPassStep(n, of int) Step {
	return stepAt(testPR, "", fmt.Sprintf("fix-pass=%d/%d", n, of))
}

// settledAs is the Settlement of a PR landing that failed for reason with note.
func settledAs(reason, note string) Settlement {
	s := prSettlement(reason)
	s.Note = note
	return s
}

// fixSummaries checks the CI failure summaries the fix passes were handed.
func fixSummaries(want ...string) checkFn {
	return func(t *testing.T, _ *forge.Fake, d *dispatch.Fake) {
		t.Helper()
		var got []string
		for _, call := range d.FixCalls {
			got = append(got, call.CIFailureSummary)
		}
		if !slices.Equal(got, want) {
			t.Errorf("fix passes' CI_FAILURE_SUMMARY = %q, want %q", got, want)
		}
	}
}

// fixWarnings is what the fix passes recorded to the sidecar: the initial
// settle's own record comes first and is not a fix pass's.
func fixWarnings(d *dispatch.Fake) [][]string {
	if len(d.RecordedWarnings) == 0 {
		return nil
	}
	return d.RecordedWarnings[1:]
}

// fixCases are the rows where a red CI draws fix passes: the passes a Box is
// dispatched for, what each one's outcome settles, and the bundle a read-only
// fix Box hands back through the outbox.
func fixCases() []prCase {
	failed := []string{"agent-failed"}
	flipThenMerge := []string{"MarkReady:" + testPR, "Merge:" + testPR}
	redGreen := []forge.RollupState{red, green, green}
	reds := []forge.RollupState{red, red, red, red}
	// The first relay is the host hand-off's own; a fix pass's is the second.
	outbox := func(_ *testing.T, fc *forge.Fake, _ *Config) {
		fc.RelayBundleErrs = []error{nil}
	}
	unmoved := []string{"sha-1", "sha-1", "sha-1", "sha-1"}
	conflicted := []string{"MarkReady:" + testPR, "Merge:" + testPR, "MarkDraft:" + testPR}
	afterForcePush := slices.Concat(conflicted, []string{"MarkReady:" + testPR, "Merge:" + testPR})
	fixFailed := settledAs(dispatchrecord.ReasonFixFailed, "fix-failed: fix pass 1 exited non-zero")
	failedComment := []string{"fix pass 1 exited non-zero — aborting self-heal"}
	noOpComment := []string{"fix pass 1 produced no new commit — aborting self-heal"}
	fixNoOp := settledAs(dispatchrecord.ReasonFixNoOp, "fix-no-op: fix pass 1 produced no new commit")
	relayFailed := settledAs(dispatchrecord.ReasonRelayFailed, "relay-failed: fix pass 1's bundle relay failed; its commits never reached the PR")
	relays := func(want ...forge.RelayBundleCall) checkFn {
		return func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
			t.Helper()
			if !slices.Equal(fc.RelayBundleCalls, want) {
				t.Errorf("RelayBundle calls = %+v, want %+v", fc.RelayBundleCalls, want)
			}
		}
	}
	oneRelay := forge.RelayBundleCall{OutboxDir: "/outbox/1", Ref: handoffBranch}

	// The clock the fix-no-op confirm pause must sleep through (issue #2502).
	var reruns int // CI re-runs the onRerun hook has seen; each row resets it
	var sleeps *[]time.Duration
	var pollInterval time.Duration

	// budgeted caps the run's tokens and USD and scripts the cumulative usage
	// the fix-pass gate reads (issue #2001): a zero cap leaves that dimension off.
	budgeted := func(c prCase, maxTokens int, maxUSD float64, used usage.Usage) prCase {
		c.setup = func(_ *testing.T, _ *forge.Fake, cfg *Config) {
			cfg.MaxBudgetTokens, cfg.MaxBudgetUSD = maxTokens, maxUSD
		}
		c.scriptDispatcher = func(d *dispatch.Fake, _ *forge.Fake) { d.CumulativeUsageResult = used }
		return c
	}
	// overBudget is a red run whose usage met a cap: no fix pass is dispatched
	// although MAX_FIX_ATTEMPTS would still allow one.
	overBudget := func(c prCase, reason string) prCase {
		c.maxFix, c.checks = 3, []forge.RollupState{red}
		c.wantPRClosed, c.wantLabels, c.wantNoLabels = true, failed, complete
		c.want = settledAs(dispatchrecord.ReasonBudgetExhausted, "budget-exhausted: "+reason)
		c.wantStatuses = []Status{detailOnly, StatusBudgetExhausted, StatusFailed}
		c.wantStepsLike = []Step{stepAt(testPR, StatusBudgetExhausted, "!! "+reason)}
		c.wantComments = []string{"budget exhausted (" + reason + ") — stopping self-heal before another fix pass"}
		return c
	}

	return []prCase{
		{
			name: "a green first poll draws no fix pass", maxFix: 3,
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: flipThenMerge,
		},
		{
			name: "a red poll hands the fix pass the forge's failure detail", maxFix: 3, checks: redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetFailureDetail(testPR, "lint: FAILURE\n2 errors") },
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
			wantSteps: []Step{fixPassStep(1, 3)}, wantFixes: 1, check: fixSummaries("lint: FAILURE\n2 errors"),
		},
		{
			name: "a failure detail that errors still dispatches the fix pass with no summary", maxFix: 3, checks: redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFailureDetailUnavailable, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.FailureDetailErr = errors.New("gh api graphql: 403 Forbidden")
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
			wantSteps: []Step{stepAt(testPR, StatusFailureDetailUnavailable, "!! gh api graphql: 403 Forbidden"), fixPassStep(1, 3)},
			wantFixes: 1, check: fixSummaries(""),
		},
		{
			name: "a head SHA that errors still dispatches the fix pass with its no-op check suppressed", maxFix: 3, checks: redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusHeadShaUnavailable, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.HeadCommitSHAErr = errors.New("gh api: 502 Bad Gateway")
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
			wantSteps: []Step{stepAt(testPR, StatusHeadShaUnavailable, "!! gh api: 502 Bad Gateway"), fixPassStep(1, 3)},
			wantFixes: 1,
		},
		{
			name: "an error rollup draws a fix pass like a failure", maxFix: 1, checks: []forge.RollupState{forge.StateError, green, green},
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
			wantSteps: []Step{fixPassStep(1, 1)}, wantFixes: 1,
		},
		{
			name: "a red poll with no fix budget ends ci-red", maxFix: 0, checks: []forge.RollupState{red},
			wantStatuses: []Status{detailOnly, StatusFailed},
			wantPRClosed: true, want: settledAs(dispatchrecord.ReasonCIRed, "ci-red: still red after exhausting 0 fix pass(es)"),
			wantSteps:  []Step{stepAt(testPR, StatusFailed, "!! ci-red: still red after exhausting 0 fix pass(es)")},
			wantLabels: failed, wantNoLabels: complete,
		},
		{
			name: "a red poll that outlasts the fix budget ends fix-exhausted", maxFix: 2, checks: []forge.RollupState{red, red, red},
			wantStatuses: []Status{detailOnly, detailOnly, detailOnly, StatusFixExhausted, StatusFailed},
			wantPRClosed: true, want: settledAs(dispatchrecord.ReasonFixExhausted, "ci-red: still red after exhausting 2 fix pass(es)"),
			wantSteps: []Step{
				fixPassStep(1, 2), fixPassStep(2, 2),
				stepAt(testPR, StatusFixExhausted, "!! exhausted 2 fix pass(es)"),
				stepAt(testPR, StatusFailed, "!! ci-red: still red after exhausting 2 fix pass(es)"),
			},
			wantLabels: failed, wantNoLabels: complete, wantFixes: 2,
		},
		{
			name: "a pending rollup that times out draws no fix pass", maxFix: 3, checks: []forge.RollupState{forge.StatePending},
			wantStatuses: []Status{detailOnly, StatusGateTerminal, StatusFailed},
			setup:        func(_ *testing.T, _ *forge.Fake, c *Config) { c.MergePollTimeout = 0 },
			wantPRClosed: true, want: settledAs(dispatchrecord.ReasonGateTerminal, "ci-timeout: CI-watch deadline reached after 0s"),
			wantSteps:  []Step{stepAt(testPR, StatusGateTerminal, "!! ci-timeout: CI-watch deadline reached after 0s")},
			wantLabels: failed, wantNoLabels: complete,
			wantComments: []string{"landing failed: ci-timeout: CI-watch deadline reached after 0s"},
		},
		overBudget(budgeted(prCase{name: "exhausted tokens stop before a fix pass"}, 100, 0, usage.Usage{InputTokens: 150}),
			"150 tokens >= cap 100"),
		overBudget(budgeted(prCase{name: "exhausted USD stops before a fix pass with tokens uncapped"}, 0, 1.00, usage.Usage{TotalCostUSD: 4.44}),
			"$4.4400 >= cap $1.0000"),
		budgeted(prCase{
			name: "a run under both caps dispatches its fix pass", maxFix: 3, checks: redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
		}, 1000, 10.00, usage.Usage{InputTokens: 100, TotalCostUSD: 0.50}),
		budgeted(prCase{
			name: "unset caps never stop a fix pass whatever the usage", maxFix: 2, checks: redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
		}, 0, 0, usage.Usage{InputTokens: 999999999, TotalCostUSD: 999999.0}),
		{
			name: "a failed fix pass stops without re-polling the unchanged head", maxFix: 3, checks: reds,
			wantStatuses:     []Status{detailOnly, detailOnly, StatusFixFailed, StatusFailed},
			scriptDispatcher: func(d *dispatch.Fake, _ *forge.Fake) { d.FixResult = dispatch.Failed(dispatch.Result{}) },
			want:             fixFailed, wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantFixes: 1, wantComments: failedComment,
			wantSteps:  []Step{stepAt(testPR, StatusFixFailed, "!! fix pass 1 exited non-zero — aborting self-heal")},
			wantStderr: []string{},
		},
		{
			name: "a failed fix pass surfaces why its Box never launched", maxFix: 3, checks: reds,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFixFailed, StatusFailed},
			scriptDispatcher: func(d *dispatch.Fake, _ *forge.Fake) {
				d.FixResult = dispatch.Failed(dispatch.Result{Err: errors.New("box never launched: registry proxy dial failed")})
			},
			want: fixFailed, wantPRClosed: true, wantLabels: failed, wantFixes: 1, wantComments: failedComment,
			wantStderr: []string{"    ?? #1: box never launched: registry proxy dial failed\n"},
		},
		{
			name: "a fix pass that gave up on a model-account limit keeps fix-failed but notes limit-exhausted", maxFix: 3, checks: reds,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFixFailed, StatusFailed},
			scriptDispatcher: func(d *dispatch.Fake, _ *forge.Fake) {
				d.FixResult = dispatch.Failed(dispatch.Result{Err: fmt.Errorf("%w: test detail", dispatch.ErrLimitExhausted)})
			},
			want:         settledAs(dispatchrecord.ReasonFixFailed, "limit-exhausted: test detail"),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantFixes: 1,
			wantComments: []string{"fix pass 1 gave up: limit-exhausted: test detail — aborting self-heal"},
		},
		{
			name: "a fix pass skipped for a live run abandons", maxFix: 3, checks: reds,
			wantStatuses:     []Status{detailOnly, detailOnly, StatusAlreadyInFlight},
			scriptDispatcher: func(d *dispatch.Fake, _ *forge.Fake) { d.FixResult = dispatch.Skipped() },
			wantAbandoned:    true, wantFixes: 1,
			wantSteps: []Step{stepAt(testPR, StatusAlreadyInFlight, "~~ fix pass 1 skipped; live run continues")},
		},
		{
			name: "a fix pass that pushes nothing ends fix-no-op through the injected clock", maxFix: 3, checks: reds,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFixNoOp, StatusFailed},
			setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
				fc.SetHeadCommitSHAs(testPR, []string{"sha-unchanged", "sha-unchanged", "sha-unchanged"})
				sleeps, c.Clock = recordingClock()
				pollInterval = time.Duration(c.MergePollInterval) * time.Second
			},
			want: fixNoOp, wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantFixes: 1, wantComments: noOpComment,
			wantSteps: []Step{stepAt(testPR, StatusFixNoOp, "!! fix pass 1 produced no new commit — aborting self-heal")},
			check: func(t *testing.T, _ *forge.Fake, _ *dispatch.Fake) {
				if want := []time.Duration{pollInterval}; !slices.Equal(*sleeps, want) {
					t.Errorf("clock sleeps = %v, want %v (no-op-confirm pause must sleep through the clock)", *sleeps, want)
				}
			},
		},
		// The cases below run on a forge that can re-run failed CI jobs; the
		// plain-Fake no-op case above is the forge without that capability.
		{
			name: "a no-op fix pass re-runs failed CI once and merges when the re-run goes green", maxFix: 3, rerun: true,
			// The second red is the pre-re-run rollup, which the post-re-run gate must not trust.
			checks:       []forge.RollupState{red, red, forge.StatePending, green, green},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, StatusVerifiedMerged},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetHeadCommitSHAs(testPR, unmoved[:3]) },
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 1,
			wantSteps:    []Step{stepAt(testPR, StatusCIRerun, "~~ fix pass 1 produced no new commit; re-running failed CI jobs once")},
			wantComments: []string{"fix pass 1 produced no new commit; re-running failed CI jobs once"},
		},
		{
			name: "a re-run does not draw on the fix budget", maxFix: 1, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, green, green},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, StatusVerifiedMerged},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetHeadCommitSHAs(testPR, unmoved[:3]) },
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 1,
			wantComments: []string{"re-running failed CI jobs once"},
		},
		{
			// Pass 1 (no-op) plus its re-run cost one slot, leaving pass 2 the last.
			name: "a re-run costs no fix slot beyond its own no-op pass", maxFix: 2, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, red, green, green},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, detailOnly, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetHeadCommitSHAs(testPR, []string{"sha-1", "sha-1", "sha-1", "sha-1", "sha-2"})
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 2, wantReruns: 1,
			wantComments: []string{"re-running failed CI jobs once"},
		},
		{
			name: "a red after the re-run draws a real fix pass", maxFix: 3, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, red, green, green},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, detailOnly, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetHeadCommitSHAs(testPR, []string{"sha-1", "sha-1", "sha-1", "sha-1", "sha-2"})
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 2, wantReruns: 1,
			wantComments: []string{"re-running failed CI jobs once"},
		},
		{
			name: "a second no-op at the re-run head ends fix-no-op without another re-run", maxFix: 3, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, red, red},
			wantStatuses: []Status{detailOnly, detailOnly, StatusCIRerun, detailOnly, StatusFixNoOp, StatusFailed},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetHeadCommitSHAs(testPR, slices.Repeat([]string{"sha-1"}, 6))
			},
			want:         settledAs(dispatchrecord.ReasonFixNoOp, "fix-no-op: fix pass 2 produced no new commit"),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantFixes: 2, wantReruns: 1,
			wantComments: []string{
				"re-running failed CI jobs once",
				"fix pass 2 produced no new commit after CI was already re-run once at this head — aborting self-heal",
			},
		},
		{
			name: "a re-run the forge refuses ends fix-no-op naming the error", maxFix: 3, rerun: true, rerunErr: errors.New("HTTP 403"),
			checks:       reds,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFixNoOp, StatusFailed},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetHeadCommitSHAs(testPR, unmoved[:3]) },
			want:         fixNoOp, wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantFixes: 1, wantReruns: 1,
			wantSteps:    []Step{stepAt(testPR, StatusFixNoOp, "!! fix pass 1 produced no new commit and re-running failed CI jobs failed: HTTP 403 — aborting self-heal")},
			wantComments: []string{"fix pass 1 produced no new commit and re-running failed CI jobs failed: HTTP 403 — aborting self-heal"},
		},
		{
			// The force-pushed head's first fix pass pushes nothing: the re-run's
			// gate must not take the stale red that read first as a verdict.
			name:         "a no-op fix pass on a red force-pushed head re-runs CI and merges when it goes green",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusPostForcePushRed, detailOnly, StatusCIRerun, StatusVerifiedMerged},
			maxRebase:    3, maxFix: 2, rerun: true, mergeErrs: []error{forge.ErrMergeConflict},
			checks: []forge.RollupState{green, green, red, red, forge.StatePending, green, green},
			setup:  func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetHeadCommitSHAs(testPR, unmoved[:3]) },
			want:   merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: afterForcePush,
			wantComments: []string{"fix pass 1 produced no new commit; re-running failed CI jobs once"},
			wantFixes:    1, wantRebases: 1, wantReruns: 1,
		},
		{
			name:         "a second no-op on the re-run force-pushed head ends fix-no-op without another re-run",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusPostForcePushRed, detailOnly, StatusCIRerun, detailOnly, StatusFixNoOp, StatusFailed},
			maxRebase:    3, maxFix: 3, rerun: true, mergeErrs: []error{forge.ErrMergeConflict},
			checks: []forge.RollupState{green, green, red, red, forge.StatePending, red},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetHeadCommitSHAs(testPR, slices.Repeat([]string{"sha-1"}, 6))
			},
			want:         settledAs(dispatchrecord.ReasonFixNoOp, "fix-no-op: fix pass 2 produced no new commit"),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantCalls: conflicted,
			wantComments: []string{
				"re-running failed CI jobs once",
				"fix pass 2 produced no new commit after CI was already re-run once at this head — aborting self-heal",
			},
			wantFixes: 2, wantRebases: 1, wantReruns: 1,
		},
		{
			name:         "a force-pushed head still red after its re-run reports the fix budget spent",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusPostForcePushRed, detailOnly, StatusCIRerun, StatusLandingFailed, StatusFailed},
			maxRebase:    3, maxFix: 1, rerun: true, mergeErrs: []error{forge.ErrMergeConflict},
			checks:       []forge.RollupState{green, green, red, red, forge.StatePending, red},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetHeadCommitSHAs(testPR, unmoved[:3]) },
			want:         settledAs(dispatchrecord.ReasonLandingFailed, "settle: force-pushed head never went green: CI went red after force-push on "+testPR),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantCalls: conflicted,
			wantComments: []string{"re-running failed CI jobs once", "fix budget exhausted (1 of 1 fix pass(es) used, 1 on the force-pushed head) — no green PR"},
			wantFixes:    1, wantRebases: 1, wantReruns: 1,
		},
		// A failing check that never got a runner is capacity, not code: the
		// re-run draws no fix pass and no fix budget.
		{
			name: "a never-started red re-runs CI with no fix pass even with no fix budget", maxFix: 0, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, green, green},
			wantStatuses: []Status{detailOnly, StatusCIRerun, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetNeverStarted(testPR, "lint (x86_64-linux)", "build")
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantReruns: 1,
			wantSteps:    []Step{stepAt(testPR, StatusCIRerun, "~~ check(s) lint (x86_64-linux), build never started; re-running failed CI jobs (re-run 1 of 3)")},
			wantComments: []string{"check(s) lint (x86_64-linux), build never started; re-running failed CI jobs (re-run 1 of 3)"},
		},
		{
			// The re-run clears the never-started check; what stays red is a
			// genuine failure, which still gets its one fix pass.
			name: "a never-started red alongside a genuine failure spends one CI cycle before its fix pass", maxFix: 1, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, red, green, green},
			wantStatuses: []Status{detailOnly, StatusCIRerun, detailOnly, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetNeverStarted(testPR, "build")
				fc.SetHeadCommitSHAs(testPR, []string{"sha-1", "sha-1", "sha-2"})
			},
			onRerun: func(fc *forge.Fake) { fc.SetNeverStarted(testPR) },
			want:    merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 1,
			wantComments: []string{"check(s) build never started; re-running failed CI jobs (re-run 1 of 3)"},
		},
		{
			name: "a head still red with a never-started check after three re-runs fails the landing without a fix pass", maxFix: 3, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, red, forge.StatePending, red, forge.StatePending, red},
			wantStatuses: []Status{detailOnly, StatusCIRerun, StatusCIRerun, StatusCIRerun, StatusLandingFailed, StatusFailed},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetNeverStarted(testPR, "build")
				fc.SetHeadCommitSHAs(testPR, slices.Repeat([]string{"sha-1"}, 8))
			},
			want:         settledAs(dispatchrecord.ReasonLandingFailed, "check(s) build never got a runner after 3 CI re-runs at this head"),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantReruns: 3,
			wantSteps: []Step{stepAt(testPR, StatusCIRerun, "~~ check(s) build never started; re-running failed CI jobs (re-run 3 of 3)")},
			wantComments: []string{
				"re-run 1 of 3", "re-run 2 of 3", "re-run 3 of 3",
				"landing failed: check(s) build never got a runner after 3 CI re-runs at this head",
			},
		},
		{
			// Fresh re-runs per head: two spent at sha-1, then a fix pass pushes
			// sha-2, whose own never-started red draws three more.
			name: "a new head after a fix pass gets its own never-started re-runs", maxFix: 1, rerun: true,
			checks:       []forge.RollupState{red, forge.StatePending, red, forge.StatePending, red, red, forge.StatePending, red, forge.StatePending, red, forge.StatePending, green, green},
			wantStatuses: []Status{detailOnly, StatusCIRerun, StatusCIRerun, detailOnly, StatusCIRerun, StatusCIRerun, StatusCIRerun, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				reruns = 0
				fc.SetNeverStarted(testPR, "build")
				fc.SetHeadCommitSHAs(testPR, []string{"sha-1", "sha-1", "sha-1", "sha-2", "sha-2", "sha-2", "sha-2"})
			},
			onRerun: func(fc *forge.Fake) {
				if reruns++; reruns == 2 {
					fc.SetNeverStarted(testPR)
				}
			},
			midCall: func(fc *forge.Fake, d *dispatch.Fake, _ func()) {
				d.On("Fix", func(int) { fc.SetNeverStarted(testPR, "build") })
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 5,
			wantComments: []string{"re-run 1 of 3", "re-run 2 of 3", "re-run 1 of 3", "re-run 2 of 3", "re-run 3 of 3"},
		},
		{
			name: "a re-run the forge refuses falls through to a fix pass for a never-started red", maxFix: 1, rerun: true, rerunErr: errors.New("HTTP 403"),
			checks:       redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 1,
			wantStderr:   []string{"    ?? #1: check(s) build never started and re-running failed CI jobs failed: HTTP 403\n"},
			wantComments: []string{"check(s) build never started and re-running failed CI jobs failed: HTTP 403"},
		},
		{
			// The refusal is remembered per head: a later red at the same head skips
			// the re-run, so the issue gets one refusal comment, not one per red. The
			// head reads run never-started, fix-before, fix-after per red; the fix
			// passes push, but the head the next red reads is the refused one again.
			name: "a refused re-run is not retried or re-announced at the same head", maxFix: 2, rerun: true, rerunErr: errors.New("HTTP 403"),
			checks:       []forge.RollupState{red, red, red},
			wantStatuses: []Status{detailOnly, detailOnly, detailOnly, StatusFixExhausted, StatusFailed},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetNeverStarted(testPR, "build")
				fc.SetHeadCommitSHAs(testPR, []string{"sha-1", "fix-a", "fix-b", "sha-1", "fix-c", "fix-d", "sha-1"})
			},
			wantPRClosed: true, want: settledAs(dispatchrecord.ReasonFixExhausted, "ci-red: still red after exhausting 2 fix pass(es)"),
			wantLabels: failed, wantNoLabels: complete, wantFixes: 2, wantReruns: 1,
			wantComments: []string{"re-running failed CI jobs failed: HTTP 403"},
		},
		{
			// A Connector that does not declare forge.ciRerun is no fault to log on
			// every red.
			name: "an unsupported never-started read falls through to a fix pass silently", maxFix: 1, rerun: true,
			neverStartedErr: fmt.Errorf("the github connector cannot read: %w", backendkit.ErrUnsupported),
			checks:          redGreen,
			wantStatuses:    []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			setup:           func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			want:            merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
			wantNoStderr: []string{"never-started"},
		},
		{
			name: "an unreadable never-started set falls through to a fix pass", maxFix: 1, rerun: true, neverStartedErr: errors.New("HTTP 502"),
			checks:       redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
			wantStderr: []string{"    ?? #1: read never-started checks: HTTP 502\n"},
		},
		{
			name: "an unreadable head falls through to a fix pass for a never-started red", maxFix: 1, rerun: true,
			checks:       redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusHeadShaUnavailable, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetNeverStarted(testPR, "build")
				fc.HeadCommitSHAErr = errors.New("HTTP 500")
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
			wantStderr: []string{"    ?? #1: read head for never-started re-run: HTTP 500\n"},
		},
		{
			// The flag is what routes a red to a re-run: on a forge that could
			// re-run, a red that never raised it still draws its fix pass.
			name: "a red without the never-started flag on a re-run forge still gets a fix pass", maxFix: 1, rerun: true,
			checks:       redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1, wantReruns: 0,
		},
		// A force-push that comes back red with a never-started check is the
		// same capacity miss: it re-runs CI instead of drawing a fix pass.
		{
			name:         "a force-pushed head red with a never-started check re-runs CI with no fix pass",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusCIRerun, StatusVerifiedMerged},
			maxRebase:    3, maxFix: 2, rerun: true, mergeErrs: []error{forge.ErrMergeConflict},
			checks: []forge.RollupState{green, green, red, forge.StatePending, green, green},
			setup:  func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			want:   merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: afterForcePush,
			wantComments: []string{"check(s) build never started; re-running failed CI jobs (re-run 1 of 3)"},
			wantRebases:  1, wantReruns: 1,
		},
		{
			name:         "a force-pushed head red with a never-started check re-runs CI with no fix budget",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusCIRerun, StatusVerifiedMerged},
			maxRebase:    3, maxFix: 0, rerun: true, mergeErrs: []error{forge.ErrMergeConflict},
			checks: []forge.RollupState{green, green, red, forge.StatePending, green, green},
			setup:  func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			want:   merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: afterForcePush,
			wantComments: []string{"re-run 1 of 3"}, wantRebases: 1, wantReruns: 1,
		},
		{
			// No fix pass ran, yet the head was force-pushed red: a genuine red
			// after the re-run is still a landing failure, not fix-exhausted.
			name:         "a force-pushed head left genuinely red after a never-started re-run is a landing failure",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusCIRerun, StatusLandingFailed, StatusFailed},
			maxRebase:    3, maxFix: 0, rerun: true, mergeErrs: []error{forge.ErrMergeConflict},
			checks:       []forge.RollupState{green, green, red, forge.StatePending, red},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			onRerun:      func(fc *forge.Fake) { fc.SetNeverStarted(testPR) },
			want:         settledAs(dispatchrecord.ReasonLandingFailed, "settle: force-pushed head never went green: CI went red after force-push on "+testPR),
			wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantCalls: conflicted,
			wantComments: []string{"re-run 1 of 3", "no fix passes allowed (MAX_FIX_ATTEMPTS=0)"},
			wantRebases:  1, wantReruns: 1,
		},
		{
			// The mark lands in the force-pushed head's red poll; the re-run would
			// otherwise comment on an issue a Reclaim already released.
			name:         "a stop landing in a force-pushed red poll abandons before a never-started re-run",
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait},
			maxRebase:    3, maxFix: 2, rerun: true, mergeErrs: []error{forge.ErrMergeConflict},
			checks: []forge.RollupState{green, green, red},
			setup:  func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			midCall: func(fc *forge.Fake, _ *dispatch.Fake, mark func()) {
				fc.On("CheckState", func(n int) {
					if n == 3 {
						mark()
					}
				})
			},
			wantAbandoned: true, wantCalls: conflicted, wantRebases: 1,
		},
		{
			// An adopted PR's first red already proved its checks registered, so the
			// re-run's gate trusts a SUCCESS with no fresh registration evidence; the
			// one-second deadline leaves no registration window for it to wait out.
			name: "an adopted PR re-run after a never-started red settles green without fresh registration evidence", entry: entryAdopted,
			maxFix: 1, rerun: true,
			checks:       []forge.RollupState{red, green, green},
			wantStatuses: []Status{StatusAdopted, StatusCIRerun, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, c *Config) {
				c.MergePollTimeout = 1
				fc.SetNeverStarted(testPR, "build")
			},
			want: merged, wantLabels: complete, wantNoLabels: failed, wantMerged: testPR, wantCalls: flipThenMerge, wantReruns: 1,
			wantComments: []string{"re-run 1 of 3"},
		},
		{
			name: "a plain forge without the CI re-run capability falls through to a fix pass", maxFix: 1,
			checks:       redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			setup:        func(_ *testing.T, fc *forge.Fake, _ *Config) { fc.SetNeverStarted(testPR, "build") },
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
		},
		{
			name: "a stale head read right after the fix is confirmed against a re-read", maxFix: 3, checks: redGreen,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			setup: func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.SetHeadCommitSHAs(testPR, []string{"sha-a", "sha-a", "sha-b"})
			},
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge, wantFixes: 1,
		},
		{
			name: "a fix pass's warnings and rejections are recorded tagged with the pass", maxFix: 3, checks: reds,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFixFailed, StatusFailed},
			scriptDispatcher: func(d *dispatch.Fake, _ *forge.Fake) {
				d.FixResult = dispatch.Failed(dispatch.Result{
					Warnings:             []string{"pass-manifest scan: boom"},
					IssueIntentsRejected: outcome.Rejections{Malformed: 2},
				})
			},
			want: fixFailed, wantPRClosed: true, wantLabels: failed, wantFixes: 1, wantComments: failedComment,
			wantStderr: []string{"    ?? #1: fix pass 1: 2 malformed issue-intent line(s) rejected\n"},
			check: func(t *testing.T, _ *forge.Fake, d *dispatch.Fake) {
				want := [][]string{{"fix pass 1: pass-manifest scan: boom", "fix pass 1: 2 malformed issue-intent line(s) rejected"}}
				if got := fixWarnings(d); !reflect.DeepEqual(got, want) {
					t.Errorf("fix passes' recorded warnings = %q, want %q", got, want)
				}
			},
		},
		{
			// An empty batch would still delete an earlier run's sidecar when this
			// Dispatch recorded none before it (an adopted settle).
			name: "a clean fix pass records nothing", maxFix: 3, checks: reds,
			wantStatuses:     []Status{detailOnly, detailOnly, StatusFixFailed, StatusFailed},
			scriptDispatcher: func(d *dispatch.Fake, _ *forge.Fake) { d.FixResult = dispatch.Failed(dispatch.Result{}) },
			want:             fixFailed, wantPRClosed: true, wantLabels: failed, wantFixes: 1, wantComments: failedComment,
			check: func(t *testing.T, _ *forge.Fake, d *dispatch.Fake) {
				if got := fixWarnings(d); len(got) != 0 {
					t.Errorf("fix passes' recorded warnings = %q, want none", got)
				}
			},
		},

		// A read-only fix Box holds no push-capable token and bundles its work
		// instead (issue #1979): the relay must land it before CI is re-polled.
		{
			name: "a read-only fix pass relays its bundle before CI is re-polled", shape: shapeGithub,
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			maxFix:       3, checks: redGreen, setup: outbox,
			want: merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
			wantSteps: []Step{fixPassStep(1, 3)}, wantFixes: 1, check: relays(oneRelay, oneRelay),
		},
		{
			// A read-only Box's direct-push visibility never moves, so the relay
			// must run ahead of the no-op check or every pass reads as a no-op.
			name: "a read-only fix pass relays before the no-op check reads the head", shape: shapeGithub,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFixNoOp, StatusFailed},
			maxFix:       3, checks: redGreen,
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				outbox(t, fc, c)
				fc.SetHeadCommitSHAs(testPR, unmoved)
			},
			want: fixNoOp, wantPRClosed: true, wantLabels: failed, wantFixes: 1, check: relays(oneRelay, oneRelay), wantComments: noOpComment,
		},
		{
			// Nothing to recover, so it is logged and must never park the issue.
			name: "a read-only fix pass whose bundle is missing falls through to fix-no-op", shape: shapeGithub,
			wantStatuses: []Status{detailOnly, detailOnly, StatusFixRelayFailed, StatusFixNoOp, StatusFailed},
			maxFix:       1, checks: []forge.RollupState{red, red},
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				outbox(t, fc, c)
				fc.SetHeadCommitSHAs(testPR, unmoved)
				fc.RelayBundleErr = forge.ErrBundleNotFound
			},
			want: fixNoOp, wantPRClosed: true, wantLabels: failed, wantFixes: 1, check: relays(oneRelay, oneRelay), wantComments: noOpComment,
			wantSteps: []Step{stepAt(testPR, StatusFixRelayFailed, "!! relay bundle failed: "+forge.ErrBundleNotFound.Error())},
		},
		{
			// The bundle is intact in the outbox but unrelayed, so the head never
			// moved: parked for recover, not misread as a fix-no-op (issue #6074).
			name: "a read-only fix pass whose relay fails parkably parks for recover", shape: shapeGithub,
			wantStatuses: []Status{detailOnly, detailOnly, StatusRelayFailed, StatusFailed},
			maxFix:       3, checks: []forge.RollupState{red, red},
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				outbox(t, fc, c)
				fc.SetHeadCommitSHAs(testPR, unmoved)
				fc.RelayBundleErr = errors.New("ssh auth blip")
			},
			want: relayFailed, wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantFixes: 1,
			wantSteps:    []Step{stepAt(testPR, StatusRelayFailed, "!! fix pass 1: relay bundle failed: ssh auth blip")},
			wantComments: []string{"`spindrift recover 1`"},
			check: func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
				// recover re-gates the open PR and never relays this bundle.
				for _, cc := range fc.CommentCalls {
					if strings.Contains(cc.Body, "retry relaying and landing") {
						t.Errorf("comment %q promises a relay retry recover never makes", cc.Body)
					}
				}
				relays(oneRelay, oneRelay)(t, fc, nil)
			},
		},
		{
			// The one parkable failure whose recover hint would hit the same wall.
			name: "a read-only fix pass refused for workflow scope parks with the scope remedy", shape: shapeGithub,
			wantStatuses: []Status{detailOnly, detailOnly, StatusRelayFailed, StatusFailed},
			maxFix:       3, checks: []forge.RollupState{red, red},
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				outbox(t, fc, c)
				fc.SetHeadCommitSHAs(testPR, unmoved)
				fc.RelayBundleErr = fmt.Errorf("push refused: %w", forge.ErrWorkflowPermissionDenied)
			},
			want: relayFailed, wantPRClosed: true, wantLabels: failed, wantNoLabels: complete, wantFixes: 1,
			wantComments: []string{forge.WorkflowPermissionRemedy("1")},
		},
		{
			// A mark landing in the relay's final attempt is not a backoff, so the
			// retry loop returns an exhausted error rather than errAbandoned (issue
			// #3523): the park must see the mark and leave the released issue alone.
			name: "a stop during a read-only fix pass's final relay attempt abandons", shape: shapeGithub,
			wantStatuses: []Status{detailOnly, detailOnly, StatusRelayRetry, StatusRelayRetry, StatusRelayRetry},
			maxFix:       3, checks: []forge.RollupState{red, red},
			setup: func(t *testing.T, fc *forge.Fake, c *Config) {
				outbox(t, fc, c)
				fc.SetHeadCommitSHAs(testPR, unmoved)
				fc.RelayBundleErr = errors.New("ssh auth blip")
				c.Policy = retry.Policy{Max: 3, Unit: time.Second}
				c.Clock = dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) {}}
			},
			midCall: func(fc *forge.Fake, _ *dispatch.Fake, mark func()) {
				fc.On("RelayBundle", func(attempt int) {
					if attempt == 3+1 {
						mark()
					}
				})
			},
			wantAbandoned: true, wantFixes: 1,
			check: func(t *testing.T, fc *forge.Fake, _ *dispatch.Fake) {
				if n := len(fc.RelayBundleCalls); n != 3+1 {
					t.Errorf("RelayBundle calls = %d, want %d", n, 3+1)
				}
			},
		},
	}
}
