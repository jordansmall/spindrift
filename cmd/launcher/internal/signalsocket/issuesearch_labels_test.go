package signalsocket

import (
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
)

func TestIssueSearchLabelAcceptsOnlyTheFixedSet(t *testing.T) {
	for _, l := range []string{"agent-review-finding", "agent-research-reject", "agent-research-finding", "agent-butler-finding"} {
		if !issueSearchLabel(l) {
			t.Errorf("issueSearchLabel(%q) = false", l)
		}
	}
	for _, l := range []string{"", "agent-trigger", "ready-for-agent", "Agent-Review-Finding", "agent-review-finding ", "agent-butler-patch", "agent-research-recommend"} {
		if issueSearchLabel(l) {
			t.Errorf("issueSearchLabel(%q) = true", l)
		}
	}
}

func TestIssueSearchLabelsCoverTheFindingLabels(t *testing.T) {
	for _, d := range dispatchkind.All {
		if !issueSearchLabel(d.FindingLabel) {
			t.Errorf("%s: FindingLabel %q is not an accepted issue-search label", d.Name, d.FindingLabel)
		}
	}
}

// A second ledger-keyed kind's finding label becomes searchable by adding its
// row alone.
func TestIssueSearchLabelsFollowTheKindRows(t *testing.T) {
	security := &dispatchkind.Descriptor{Name: "security", Keying: dispatchkind.ByChore, FindingLabel: "agent-security-finding"}
	base := searchLabelsFor(dispatchkind.All)
	if slices.Contains(base, "agent-security-finding") {
		t.Fatalf("%v already holds the synthetic label", base)
	}
	got := searchLabelsFor(append(slices.Clone(dispatchkind.All), security))
	if !slices.Contains(got, "agent-security-finding") {
		t.Errorf("searchLabelsFor = %v, want agent-security-finding", got)
	}
	if len(got) != len(base)+1 {
		t.Errorf("searchLabelsFor = %v, want base %v plus one label", got, base)
	}
}
