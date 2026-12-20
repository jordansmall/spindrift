package waves

import (
	"errors"
	"fmt"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/testutil"
)

// Regression test for issue #2939: the headless stale-drain heldBack count
// filters on dispatch readiness, so an issue blocked by an unresolved edge
// does not count.
func TestCountReady_ExcludesBlockedIssue(t *testing.T) {
	c := baseConfig()
	label := "agent-trigger"

	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "9", State: "OPEN"}) // #2's blocker, unmet

	batch := Batch{
		Issues: []Issue{
			{Number: "1", Title: "ready"},
			{Number: "2", Title: "blocked"},
		},
		Edges: map[string][]string{"2": {"9"}},
	}

	var got int
	testutil.CaptureStdout(t, func() {
		got, _ = CountReady(c, fc, fc, batch, nil)
	})

	if got != 1 {
		t.Errorf("CountReady: got %d, want 1 (issue #2 excluded by its unresolved blocker)", got)
	}
}

// Regression test for the dropClaimed omission a review flagged on #2939:
// main.go built the headless stale-drain pending closure before RunContinuous
// ran, so it could not see the in-run claimed set, and an eventually
// consistent GitHub listing inflated heldBack. CountReady now takes that
// claimed set and applies dropClaimed before scanning.
func TestCountReady_ExcludesClaimedIssue(t *testing.T) {
	c := baseConfig()
	label := "agent-trigger"

	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{label}})

	batch := Batch{
		Issues: []Issue{
			{Number: "1", Title: "ready"},
			{Number: "2", Title: "claimed this run"},
		},
	}

	got, _ := CountReady(c, fc, fc, batch, map[string]bool{"2": true})

	if got != 1 {
		t.Errorf("CountReady: got %d, want 1 (issue #2 excluded as already claimed this run)", got)
	}
}

func TestCountReady_AllReadyCountsEveryIssue(t *testing.T) {
	c := baseConfig()
	label := "agent-trigger"

	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{label}})

	batch := Batch{
		Issues: []Issue{
			{Number: "1", Title: "first"},
			{Number: "2", Title: "second"},
		},
		Edges: map[string][]string{},
	}

	got, _ := CountReady(c, fc, fc, batch, nil)

	if got != 2 {
		t.Errorf("CountReady: got %d, want 2 (no blockers, both ready)", got)
	}
}

// CountReady is a quiet query: the per-blocker reason and the overlap note that
// dispatch prints stay off stdout, so a caller can reserve stdout for a record.
func TestCountReady_PrintsNothing(t *testing.T) {
	c := baseConfig()
	c.OverlapGate = "defer"
	label := "agent-trigger"

	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "8", State: forge.IssueClosed}) // a reason line when printed
	fc.SetIssue(forge.Issue{Number: "9", State: "OPEN"})            // held
	fc.SetIssue(forge.Issue{Number: "20", State: "OPEN", Labels: []string{"agent-in-progress"}})
	fc.IssueErrByNum = map[string]error{"20": errors.New("boom")} // an overlap note

	batch := Batch{
		Issues: []Issue{{Number: "1"}, {Number: "2"}},
		Edges:  map[string][]string{"1": {"9"}, "2": {"8"}},
	}

	var got int
	var err error
	out := testutil.CaptureStdout(t, func() {
		got, err = CountReady(c, fc, fc, batch, nil)
	})

	if out != "" {
		t.Errorf("CountReady wrote to stdout: %q", out)
	}
	if err != nil || got != 1 {
		t.Errorf("CountReady = %d, %v; want 1, nil", got, err)
	}
}

// A rate limit met reading a blocker surfaces as an error rather than reading as
// "not ready"; the count is still the best one available.
func TestCountReady_SurfacesBlockerRateLimit(t *testing.T) {
	c := baseConfig()
	label := "agent-trigger"

	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "2", Labels: []string{label}})
	fc.IssueErrByNum = map[string]error{"9": fmt.Errorf("get #9: %w", forge.ErrRateLimit)}

	batch := Batch{
		Issues: []Issue{{Number: "1"}, {Number: "2"}},
		Edges:  map[string][]string{"1": {"9"}},
	}

	got, err := CountReady(c, fc, fc, batch, nil)

	if !errors.Is(err, forge.ErrRateLimit) {
		t.Errorf("CountReady err = %v, want one matching forge.ErrRateLimit", err)
	}
	if got != 1 {
		t.Errorf("CountReady = %d, want 1 (the unblocked issue)", got)
	}
}

// Advise-only dispatch ignores the dependency read, so a rate limit met there
// must not fail the count of a candidate dispatch would take.
func TestCountReady_IgnoreBlockersIgnoresDependencyRateLimit(t *testing.T) {
	c := baseConfig()
	c.IgnoreBlockers = true
	label := "agent-trigger"

	fc := forge.NewFake(dispatchLabels(c, label))
	fc.SetIssue(forge.Issue{Number: "1", Labels: []string{label}})

	batch := Batch{
		Issues:    []Issue{{Number: "1"}},
		Edges:     map[string][]string{"1": {"9"}},
		Failed:    map[string]bool{"1": true}, // NewReadiness marks a rate-limited read Failed too
		RateLimit: fmt.Errorf("deps of #1: %w", forge.ErrRateLimit),
	}

	got, err := CountReady(c, fc, fc, batch, nil)

	if err != nil || got != 1 {
		t.Errorf("CountReady = %d, %v; want 1, nil", got, err)
	}
}
