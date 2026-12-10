//go:build integration

package promptassembly_test

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/promptassembly"
	"spindrift.dev/launcher/internal/seamtest"
	"spindrift.dev/launcher/internal/testutil/repopath"
)

// automatedWorkerMarker is a sentence only thread-dispositions-automated.md
// carries, so the test reads the fragment's presence from the rendered prompt.
const automatedWorkerMarker = "doubt resolves toward leaving the code unchanged"

// Issue #8198: the worker's claim-check rule keys on PR_REVIEW_AUTOMATED
// alone, never on the PR_REVIEW_BOT_FEEDBACK knob. The Env has no knob field,
// so a bot-only thread (knob on) and a mixed thread read as bot text under a
// knob that is off (a human joined) are the same Env; forge decides only what
// text it renders.
func TestAssembleAutomatedReviewerFragments(t *testing.T) {
	reg, err := promptassembly.LoadRegistryFile(seamtest.Path(t, "fragments-registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	prompts := repopath.MergedPromptsDir(t)

	cases := []struct {
		name       string
		reviewText string
		automated  bool
		fixPass    int
		wantWorker bool
	}{
		{"bot-only thread, knob on", "### `a.go:3`\nThread id: `T1`\n", true, 0, true},
		{"mixed thread, knob off", "### `a.go:3`\nThread id: `T1`\n", true, 0, true},
		{"bot-only thread on a fix pass", "### `a.go:3`\nThread id: `T1`\n", true, 1, true},
		{"human-only review text", "### `a.go:3`\nThread id: `T1`\n", false, 0, false},
		{"no review text", "", false, 0, false},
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
			if got := strings.Contains(result.Prompt, automatedWorkerMarker); got != tc.wantWorker {
				t.Errorf("worker prompt carries the claim-check rule = %v, want %v", got, tc.wantWorker)
			}
		})
	}
}
