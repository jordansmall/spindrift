package connectortracker

import (
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

func TestSearchLayerRefusesAStateTheSearchDoesNotCover(t *testing.T) {
	call, calls := stubGuest(t, nil)
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapSearchIssues})
	s, ok := forge.As[forge.IssueSearcher](tr)
	if !ok {
		t.Fatal("IssueSearcher did not resolve with tracker.searchIssues")
	}
	if _, err := s.SearchIssues("x", forge.IssueState("MERGED"), "", 10); err == nil || len(*calls) != 0 {
		t.Errorf("err = %v with %d calls; want a refusal before any call", err, len(*calls))
	}
}
