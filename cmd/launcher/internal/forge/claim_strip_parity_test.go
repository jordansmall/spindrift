package forge_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
)

// Six workflow files (agent-dispatch.yml and agent-recover.yml under both
// .github and .forgejo, agent-research.yml under both) hand-list the labels a
// claim removes, and only a human keeps them in sync with
// TransitionRemoveLabels (#2507). The check is a subset, not set equality:
// agent-trigger and agent-research-trigger are Actions trigger labels with no
// forge.DispatchState equivalent, so Go never emits them. The launcher's claim
// must strip no label the CI claim would leave behind.
//
// Go's claim also strips both recover hand-off labels (#8545): agent-recover,
// the queue-mode label, and agent-recover-trigger, which only fires the Actions
// recover workflows. A GitHub claim runs through agent-setup, which strips
// both itself ahead of the workflow's claim-remove-labels, so a GitHub case's
// effective set is that union. A Forgejo claim has no such step and must name
// both in its own list.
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
		key string
		// viaSetup marks a GitHub claim, which runs through agent-setup and
		// so also strips the labels that action names itself.
		viaSetup bool
		want     []string
	}{
		{
			name:     "github dispatch",
			path:     filepath.Join(repoRoot, ".github", "workflows", "agent-dispatch.yml"),
			key:      "claim-remove-labels",
			viaSetup: true,
			want:     dispatchWant,
		},
		{
			name:     "github recover",
			path:     filepath.Join(repoRoot, ".github", "workflows", "agent-recover.yml"),
			key:      "claim-remove-labels",
			viaSetup: true,
			want:     dispatchWant,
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
			name:     "github research",
			path:     filepath.Join(repoRoot, ".github", "workflows", "agent-research.yml"),
			key:      "claim-remove-labels",
			viaSetup: true,
			want:     researchWant,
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
			if tc.viaSetup {
				for _, l := range agentSetupClaimLabels(t, repoRoot) {
					workflowSet[l] = true
				}
			}

			for _, label := range tc.want {
				if !workflowSet[label] {
					t.Errorf("%s: missing label %q (workflow claim-remove set: %q)", tc.path, label, rawValue)
				}
			}
		})
	}
}

// agentSetupClaimLabels returns the labels agent-setup's claim step strips
// ahead of its claim-remove-labels input: the literals between `for label in`
// and the input's expansion.
func agentSetupClaimLabels(t *testing.T, repoRoot string) []string {
	t.Helper()
	path := filepath.Join(repoRoot, ".github", "actions", "agent-setup", "action.yml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	m := regexp.MustCompile(`for label in ([^$\n]*)\$\{\{ inputs\.claim-remove-labels \}\}`).FindSubmatch(raw)
	if m == nil {
		t.Fatalf("%s: no `for label in ... ${{ inputs.claim-remove-labels }}` claim loop found", path)
	}
	return strings.Fields(string(m[1]))
}

// The GitHub claim path names the recover labels only in agent-setup (and
// Go's claim strip), so each source must carry exactly the pair doctor lists.
func TestRecoverLabels_MatchDoctor(t *testing.T) {
	want := doctor.RecoverLabelNames()
	// Zero DispatchLabels and VerdictLabels leave only the recover labels in
	// the claim strip, so an extra hand-off label fails the comparison too.
	got := forge.TransitionRemoveLabels(forge.DispatchLabels{}, forge.VerdictLabels{}, forge.Dispatchable, forge.InProgress)
	if !slices.Equal(got, want) {
		t.Errorf("claim strips recover labels %v, doctor.RecoverLabelNames = %v", got, want)
	}
	agentSetup := agentSetupClaimLabels(t, filepath.Join("..", "..", "..", ".."))
	for _, l := range want {
		if !slices.Contains(agentSetup, l) {
			t.Errorf("agent-setup claim loop does not strip %q (has %v)", l, agentSetup)
		}
	}
}
