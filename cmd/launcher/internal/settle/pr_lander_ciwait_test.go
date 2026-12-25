package settle

import (
	"errors"

	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/report"
)

// ciWaitCases are the rows where the CI wait the host enters announces itself:
// one ci_wait record per wait, carrying the PR and, on a run URL-capable
// forge, the run URL as it appears, changes or disappears, so the daemon's
// dashboard can show "waiting on CI".
func ciWaitCases() []prCase {
	const runA, runB = "https://example.test/actions/runs/1", "https://example.test/actions/runs/2"
	errBadGateway, errForbidden := errors.New("forge.ciRun: status 502"), errors.New("forge.ciRun: status 403")
	flipThenMerge := []string{"MarkReady:" + testPR, "Merge:" + testPR}
	rebased := []string{"MarkReady:" + testPR, "Merge:" + testPR, "MarkDraft:" + testPR, "MarkReady:" + testPR, "Merge:" + testPR}
	pending, failed := forge.StatePending, []string{"agent-failed"}
	three := []forge.RollupState{forge.StatePending, forge.StatePending, forge.StatePending, forge.StateSuccess, forge.StateSuccess}
	lookupFails := []error{nil, nil, errBadGateway, nil, nil}

	waits := func(c prCase) prCase {
		c.maxFix = 3
		c.want, c.wantLabels, c.wantMerged = merged, complete, testPR
		if c.wantCalls == nil {
			c.wantCalls = flipThenMerge
		}
		return c
	}
	return []prCase{
		waits(prCase{
			name: "an initial green wait announces itself once", checks: []forge.RollupState{green, green}, wantCIWaits: []string{""},
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
		}),
		waits(prCase{
			name: "the wait after a fix pass announces itself again", checks: []forge.RollupState{red, green, green},
			wantStatuses: []Status{detailOnly, detailOnly, StatusVerifiedMerged},
			wantCIWaits:  []string{"", ""}, wantFixes: 1,
		}),
		waits(prCase{
			name: "the re-wait after a force-push announces itself again", checks: []forge.RollupState{green, green, green, green},
			wantStatuses: []Status{detailOnly, StatusRebaseRetry, StatusPostForcePushWait, StatusVerifiedMerged},
			maxRebase:    1, mergeErrs: []error{forge.ErrMergeConflict, nil}, wantCalls: rebased, wantRebases: 1, wantCIWaits: []string{"", ""},
		}),
		waits(prCase{
			name: "a run URL that appears and then changes re-announces the wait", checks: three,
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			runURLs:      []string{"", runA, runA, runB, runB}, wantCIWaits: []string{"", runA, runB},
		}),
		waits(prCase{
			name: "a run URL that appears and then disappears re-announces the wait", checks: three,
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			runURLs:      []string{"", runA, "", "", ""}, wantCIWaits: []string{"", runA, ""},
		}),
		waits(prCase{
			name:         "a run URL that never appears announces the wait once",
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			checks:       []forge.RollupState{forge.StatePending, forge.StatePending, green, green},
			runURLs:      []string{"", "", "", ""}, wantCIWaits: []string{""},
		}),
		waits(prCase{
			name: "a failed run-link lookup neither announces nor clears the announced URL", checks: three,
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			runURLs:      []string{"", runA, "", runA, runA}, runURLErrs: lookupFails, wantCIWaits: []string{"", runA},
		}),
		waits(prCase{
			name: "a run URL read after a failed lookup still announces when it is new", checks: three,
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			runURLs:      []string{"", runA, "", runB, runB}, runURLErrs: lookupFails, wantCIWaits: []string{"", runA, runB},
		}),
		waits(prCase{
			name:         "a run-link lookup that fails on every poll still lands on green",
			checks:       []forge.RollupState{forge.StatePending, green, green},
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			runURLs:      []string{"", "", ""}, runURLErrs: []error{errBadGateway, errBadGateway, errBadGateway}, wantCIWaits: []string{""},
		}),
		waits(prCase{
			name:         "a run-link lookup failure of any class never ends the watch in ci-check-error",
			checks:       []forge.RollupState{forge.StatePending, green, green},
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			runURLs:      []string{"", "", ""}, runURLErrs: []error{errForbidden, errors.New("connection reset"), errBadGateway}, wantCIWaits: []string{""},
		}),
		// One /forge/checks request per poll, on a forge that reports the run
		// link (the link rides the checks answer) and on one that does not.
		{
			name: "a pending then red run ends ci-red on one checks request per poll", maxFix: 0, checks: []forge.RollupState{pending, red},
			runURLs: []string{"", runA}, wantCIWaits: []string{"", runA}, wantChecksReads: 2,
			wantStatuses: []Status{detailOnly, StatusFailed},
			wantPRClosed: true, want: settledAs(dispatchrecord.ReasonCIRed, "ci-red: still red after exhausting 0 fix pass(es)"),
			wantLabels: failed, wantNoLabels: complete,
		},
		waits(prCase{
			name: "a pending then green run, confirming poll included, makes one checks request per poll", checks: []forge.RollupState{pending, green, green},
			runURLs: []string{"", runA, runA}, wantCIWaits: []string{"", runA}, wantChecksReads: 3,
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
		}),
		waits(prCase{
			name: "a forge with no run reporter, as Forgejo, makes one checks request per poll", checks: []forge.RollupState{pending, green, green},
			wantCIWaits: []string{""}, wantChecksReads: 3,
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
		}),
	}
}

// withoutCIWait drops the ci_wait progress records, for tests that assert on
// the settled record a run ends with.
func withoutCIWait(recs []report.Record) []report.Record {
	var out []report.Record
	for _, r := range recs {
		if r.Event != report.EventCIWait {
			out = append(out, r)
		}
	}
	return out
}
