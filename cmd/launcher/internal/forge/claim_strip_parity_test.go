package forge_test

import (
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
)

// Six workflow files (agent-dispatch.yml and agent-recover.yml under both
// .github and .forgejo, agent-research.yml under both) hand-list the labels a
// claim removes, and only a human keeps them in sync with
// TransitionRemoveLabels (#2507). The check is a subset, not set equality:
// agent-trigger, agent-recover-trigger and agent-research-trigger are Actions
// trigger labels with no forge.DispatchState equivalent, so Go never emits
// them. The launcher's claim must strip no label the CI claim would leave
// behind.
func TestTransitionRemoveLabels_ClaimStripMatchesWorkflowFiles(t *testing.T) {
	dispatchLabels := forge.DispatchLabels{
		Dispatchable: "ready-for-agent",
		InProgress:   "agent-in-progress",
		Complete:     "agent-complete",
		Failed:       "agent-failed",
		Ambiguous:    "agent-ambiguous-spec",
	}
	dispatchWant := forge.TransitionRemoveLabels(dispatchLabels, forge.VerdictLabels{}, forge.Dispatchable, forge.InProgress)
	if len(dispatchWant) == 0 {
		t.Fatal("TransitionRemoveLabels(Dispatchable, InProgress) returned no labels — parity check would pass vacuously")
	}
	researchWant := forge.TransitionRemoveLabels(forge.ResearchDispatchLabels(), forge.ResearchVerdictLabels(), forge.Dispatchable, forge.InProgress)
	if len(researchWant) == 0 {
		t.Fatal("research claim removes no labels — parity check would pass vacuously")
	}

	repoRoot := filepath.Join("..", "..", "..", "..")

	cases := []struct {
		name string
		path string
		// The YAML key whose first match is the claim step's remove-label
		// list. The .forgejo dispatch and recover files also remove labels
		// later, when they release agent-in-progress on completion; the
		// claim step comes first, so the first match lands on it. A .forgejo
		// reorder could match the completion step, but that set fails the
		// subset check.
		key  string
		want []string
	}{
		{
			name: "github dispatch",
			path: filepath.Join(repoRoot, ".github", "workflows", "agent-dispatch.yml"),
			key:  "claim-remove-labels",
			want: dispatchWant,
		},
		{
			name: "github recover",
			path: filepath.Join(repoRoot, ".github", "workflows", "agent-recover.yml"),
			key:  "claim-remove-labels",
			want: dispatchWant,
		},
		{
			name: "forgejo dispatch",
			path: filepath.Join(repoRoot, ".forgejo", "workflows", "agent-dispatch.yml"),
			key:  "remove-labels",
			want: dispatchWant,
		},
		{
			name: "forgejo recover",
			path: filepath.Join(repoRoot, ".forgejo", "workflows", "agent-recover.yml"),
			key:  "remove-labels",
			want: dispatchWant,
		},
		{
			name: "github research",
			path: filepath.Join(repoRoot, ".github", "workflows", "agent-research.yml"),
			key:  "claim-remove-labels",
			want: researchWant,
		},
		{
			name: "forgejo research",
			path: filepath.Join(repoRoot, ".forgejo", "workflows", "agent-research.yml"),
			key:  "remove-labels",
			want: researchWant,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workflowSet, rawValue := forgetest.ParseWorkflowRemoveLabelSet(t, tc.path, tc.key)

			for _, label := range tc.want {
				if !workflowSet[label] {
					t.Errorf("%s: missing label %q (workflow claim-remove set: %q)", tc.path, label, rawValue)
				}
			}
		})
	}
}
