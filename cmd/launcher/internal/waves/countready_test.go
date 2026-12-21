package waves

import (
	"errors"
	"fmt"
	"slices"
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

// demandFixture is a Fake whose issue route is label "orders", with #1..#3
// dispatchable candidates and the given blocker issues.
func demandFixture(t *testing.T, edges map[string][]string, blockers ...forge.Issue) (Config, *forge.Fake, Batch) {
	t.Helper()
	c := baseConfig()
	fc := forge.NewFake(dispatchLabels(c, "agent-trigger"))
	fc.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: "orders"}}
	var issues []Issue
	for _, n := range []string{"1", "2", "3"} {
		fc.SetIssue(forge.Issue{Number: n, Labels: []string{"agent-trigger"}})
		issues = append(issues, Issue{Number: n})
	}
	for _, b := range blockers {
		fc.SetIssue(b)
	}
	return c, fc, Batch{Issues: issues, Edges: edges}
}

func TestCountDemand_ClassifiesHeldCandidates(t *testing.T) {
	c, fc, batch := demandFixture(t,
		map[string][]string{
			"1": {"acme/x#4"},
			"2": {"20", "21"}, // on-route then off-route: listed by the off-route one only
			"3": {"22"},
		},
		forge.Issue{Number: "20", State: forge.IssueOpen, Labels: []string{"orders"}},
		forge.Issue{Number: "21", State: forge.IssueOpen},
		forge.Issue{Number: "22", State: forge.IssueOpen, Labels: []string{"orders"}},
	)
	fc.Foreign = map[string]forge.Issue{"acme/x#4": {Number: "4", State: forge.IssueOpen}}

	var d DemandCount
	var err error
	out := testutil.CaptureStdout(t, func() { d, err = CountDemand(c, fc, fc, batch, nil) })

	want := []HeldBlocker{
		{Issue: "1", Blocker: "acme/x#4", State: BlockerOffRoute},
		{Issue: "2", Blocker: "21", State: BlockerOffRoute},
	}
	if err != nil || d.Ready != 0 || d.HeldOnRoute != 1 || !slices.Equal(d.Held, want) {
		t.Errorf("CountDemand = %+v, %v; want ready 0, held %+v, on-route 1", d, err, want)
	}
	if out != "" {
		t.Errorf("CountDemand wrote to stdout: %q", out)
	}
}

func TestCountDemand_UnreadableBlockerCarriesItsError(t *testing.T) {
	c, fc, batch := demandFixture(t, map[string][]string{"1": {"acme/x#4"}, "2": {"9"}})
	boom := errors.New("boom")
	fc.ForeignErr = map[string]error{"acme/x#4": boom}
	fc.IssueErrByNum = map[string]error{"9": boom}

	d, err := CountDemand(c, fc, fc, batch, nil)

	if err != nil || d.Ready != 1 || d.HeldOnRoute != 0 || len(d.Held) != 2 {
		t.Fatalf("CountDemand = %+v, %v; want ready 1, two held", d, err)
	}
	for i, ref := range []string{"acme/x#4", "9"} {
		if h := d.Held[i]; h.Blocker != ref || h.State != BlockerUnreadable || !errors.Is(h.Err, boom) {
			t.Errorf("Held[%d] = %+v; want unreadable %s carrying boom", i, h, ref)
		}
	}
}

func TestCountDemand_LeavesTransientCandidatesOut(t *testing.T) {
	c, fc, batch := demandFixture(t, map[string][]string{"1": {"20"}, "2": {"20"}})
	fc.SetIssue(forge.Issue{Number: "20", State: forge.IssueOpen})
	batch.Failed = map[string]bool{"1": true}

	d, err := CountDemand(c, fc, fc, batch, map[string]bool{"2": true})

	if err != nil || d.Ready != 1 || d.HeldOnRoute != 0 || len(d.Held) != 0 {
		t.Errorf("CountDemand = %+v, %v; want only #3 ready (#1 DepsOf-failed, #2 claimed)", d, err)
	}

	c.IgnoreBlockers = true
	if d, err = CountDemand(c, fc, fc, batch, nil); err != nil || d.Ready != 3 || len(d.Held) != 0 {
		t.Errorf("IgnoreBlockers: CountDemand = %+v, %v; want 3 ready, nothing held", d, err)
	}
}

// rateLimitedRoute fails every route read with a rate limit.
type rateLimitedRoute struct{ *forge.Fake }

func (rateLimitedRoute) MatchesRoute(string) (bool, error) {
	return false, fmt.Errorf("route: %w", forge.ErrRateLimit)
}

func TestCountDemand_RouteReadRateLimitIsTheError(t *testing.T) {
	c, fc, batch := demandFixture(t, map[string][]string{"1": {"20"}},
		forge.Issue{Number: "20", State: forge.IssueOpen, Labels: []string{"orders"}})

	if _, err := CountDemand(c, rateLimitedRoute{fc}, fc, batch, nil); !errors.Is(err, forge.ErrRateLimit) {
		t.Errorf("CountDemand err = %v, want one matching forge.ErrRateLimit", err)
	}
}

// CountReady stays route-free: continuous dispatch's pending count must not pay
// a MatchesRoute read per held blocker.
func TestCountReady_ReadsNoRoute(t *testing.T) {
	c, fc, batch := demandFixture(t, map[string][]string{"1": {"20"}},
		forge.Issue{Number: "20", State: forge.IssueOpen, Labels: []string{"orders"}})

	got, err := CountReady(c, rateLimitedRoute{fc}, fc, batch, nil)

	if err != nil || got != 2 {
		t.Errorf("CountReady = %d, %v; want 2, nil", got, err)
	}
}
