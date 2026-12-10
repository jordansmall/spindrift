//go:build integration

package promptassembly_test

import (
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/promptassembly"
	"spindrift.dev/launcher/internal/seamtest"
	"spindrift.dev/launcher/internal/testutil/repopath"
)

// Issue #8198: the worker's claim-check rule and the reviewer's warranted-change
// check both key on PR_REVIEW_AUTOMATED alone, never on the
// PR_REVIEW_BOT_FEEDBACK knob. The Env has no knob field, so a bot-only thread
// (knob on) and a mixed thread under a knob that is off (a human joined) are
// the same Env; forge decides only what text it renders. That a mixed thread
// still sets Automated with the knob off is proven by forge's
// TestPRReviewText_AutomatedReviewers, subtest "a mixed thread is kept with
// only its bot lines tagged".
func TestAssembleAutomatedReviewerFragments(t *testing.T) {
	reg, err := promptassembly.LoadRegistryFile(seamtest.Path(t, "fragments-registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	prompts := repopath.MergedPromptsDir(t)

	const text = "### `a.go:3`\nThread id: `T1`\n"
	cases := []struct {
		name       string
		reviewText string
		automated  bool
		fixPass    int
		wantWorker bool
		// The review fragment only reaches ReviewPromptText, which Assemble
		// sets on a fresh-work dispatch, so fix-pass rows leave it false.
		wantReviewer bool
	}{
		{name: "bot text rendered", reviewText: text, automated: true, wantWorker: true, wantReviewer: true},
		{name: "bot text on a fix pass", reviewText: text, automated: true, fixPass: 1, wantWorker: true},
		{name: "human-only review text", reviewText: text},
		{name: "no review text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := promptassembly.Env{
				IssueTracker: "github", TrackerAxisRead: "GITHUB", TrackerAxisWrite: "GITHUB", TrackerAxisFiler: "GH",
				CodeForge: "github", ForgeBackend: "GH", DispatchKind: "work",
				IssueNumber: "7", IssueTitle: "Do the thing", Branch: "agent/issue-7", BaseBranch: "main",
				InProgressLabel: "agent-in-progress", CompleteLabel: "agent-complete", RunNonce: "n0nce",
				AgentsPromptFiles: parityPromptMap,
				PromptsDir:        prompts,
				FixPass:           tc.fixPass,
				PRReviewText:      tc.reviewText,
				PRReviewAutomated: tc.automated,
			}
			result, err := promptassembly.Assemble(env, reg)
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			if got := slices.Contains(result.Fragments, "thread-dispositions-automated.md"); got != tc.wantWorker {
				t.Errorf("worker prompt carries the claim-check rule = %v, want %v", got, tc.wantWorker)
			}
			if got := slices.Contains(result.Fragments, "thread-dispositions-automated-review.md"); got != tc.wantReviewer {
				t.Errorf("review prompt carries the warranted-change check = %v, want %v", got, tc.wantReviewer)
			}
		})
	}
}
