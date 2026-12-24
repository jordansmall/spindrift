package settle

import (
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
)

// deltaFallbackCases are the rows where the delta review BLOCKed the
// post-approval land delta (issue #8549). The ready the orchestrator appends
// settles as any approved run, and its note carries the findings, which only
// settle can post: the Box has no write token.
func deltaFallbackCases() []prCase {
	flipThenMerge := []string{"MarkReady:" + testPR, "Merge:" + testPR}
	const note = "bounded delta review blocked the post-approval land delta, so it was dropped and the approved commit abc123def456 landed (rebased as 0123456789ab) onto the base: the delta adds a debug flag"
	passes := func(fallback bool) []passmanifest.Entry {
		return []passmanifest.Entry{
			{Pass: 1, Kind: "implement", OutcomeFound: true},
			{Pass: 2, Kind: "review", Verdict: "APPROVE"},
			{Pass: 3, Kind: "land", OutcomeFound: true},
			{Pass: 4, Kind: "delta-review", Verdict: "BLOCK", ApprovedCommitLanded: fallback},
		}
	}
	result := func(fallback bool) *dispatch.Result {
		r := settleReadyResult("1", testPR)
		r.Resolved.Outcome.Note = note
		r.Passes = passes(fallback)
		return &r
	}
	parked := Settlement{Verdict: ForReason(dispatchrecord.ReasonDraftPRFailed), Note: "draft PR create failed; work preserved in outbox"}
	// A host-opened PR whose create never succeeds parks the run before
	// selfHeal: the findings must already be on the issue.
	parkedResult := handoffResult("ready")
	parkedResult.Resolved.Outcome.Note = note
	parkedResult.Passes = passes(true)
	return []prCase{
		{
			name: "the findings are posted even when the PR cannot be opened", shape: shapeGithub, noPR: true,
			result:       parkedResult,
			wantStatuses: []Status{detailOnly, StatusDraftPRFinalLookup, StatusDraftPRFailed},
			setup: (&handoffRig{}).readOnly(0, func(_ *testing.T, fc *forge.Fake, _ *Config) {
				fc.CreateDraftPRErr = errDraftPR504
			}),
			want: parked, wantPRClosed: true, wantLabels: []string{"agent-failed"},
			wantNoLabels: []string{"agent-in-progress", "agent-complete"},
			wantComments: []string{note, "draft PR create failed: HTTP 504"},
		},
		{
			name:         "a ready that landed the approved commit after a delta BLOCK merges and posts the findings",
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			result:       result(true),
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
			wantComments: []string{note},
		},
		{
			name:         "a plain ready with a note posts no note comment",
			wantStatuses: []Status{detailOnly, StatusVerifiedMerged},
			result:       result(false),
			want:         merged, wantLabels: complete, wantMerged: testPR, wantCalls: flipThenMerge,
		},
	}
}
