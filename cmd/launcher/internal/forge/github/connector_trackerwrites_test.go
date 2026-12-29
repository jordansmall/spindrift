package github

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/dedupmarker"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/retry"
)

// trackerWriteLifecycle is the label-only lifecycle GitHub has: the Connector
// maps no status, so core swaps labels.
var trackerWriteLifecycle = connectortracker.Lifecycle{Labels: testLabels, VerdictLabels: forge.ResearchVerdictLabels()}

// trackerWriteHarness drives the tracker contracts through the Connector's write
// primitives. It forwards only what the contracts drive and omits
// forgetest.StateSeeder, so state moves through TransitionState; the native
// adapter behind connectortracker.New still fails every call, so a write that
// reaches it fails the run.
type trackerWriteHarness struct{ h *connectorHarness }

var (
	_ forgetest.Harness                  = trackerWriteHarness{}
	_ forgetest.NativeCapable            = trackerWriteHarness{}
	_ forgetest.SubIssueCapable          = trackerWriteHarness{}
	_ forgetest.NativeFailureIsolatable  = trackerWriteHarness{}
	_ forgetest.PriorityCapable          = trackerWriteHarness{}
	_ forgetest.HostPostedCommentHarness = trackerWriteHarness{}
	_ forgetest.CommentCapable           = trackerWriteHarness{}
	_ forgetest.IssueFilerHarness        = trackerWriteHarness{}
	_ forgetest.RouteCapable             = trackerWriteHarness{}
)

func newTrackerWriteHarness(t *testing.T) trackerWriteHarness {
	return trackerWriteHarness{newHarnessWith(t, connectorRepo, trackerWriteLifecycle, nil)}
}

func (w trackerWriteHarness) Tracker() forge.IssueTracker           { return w.h.tr }
func (w trackerWriteHarness) IssueFilerTracker() forge.IssueTracker { return w.h.tr }
func (w trackerWriteHarness) RoutedTracker(t *testing.T, r forge.Route) forge.IssueTracker {
	return w.h.RoutedTracker(t, r)
}
func (w trackerWriteHarness) SeedIssue(i forge.Issue) { w.h.SeedIssue(i) }
func (w trackerWriteHarness) FailNativeDeps(n string) { w.h.FailNativeDeps(n) }
func (w trackerWriteHarness) SeedNativeDeps(n string, ids []string) {
	w.h.SeedNativeDeps(n, ids)
}
func (w trackerWriteHarness) SeedParent(child, parent string)           { w.h.SeedParent(child, parent) }
func (w trackerWriteHarness) SeedComments(n string, c []forge.Comment)  { w.h.SeedComments(n, c) }
func (w trackerWriteHarness) SeedPullRequest(n string, s forge.PRState) { w.h.SeedPullRequest(n, s) }
func (trackerWriteHarness) KnownGaps() map[string]string                { return connectorGaps }
func (trackerWriteHarness) IsolatesNativeFailure()                      {}
func (trackerWriteHarness) IsPriorityCapable()                          {}
func (trackerWriteHarness) IsListedBodyCapable()                        {}

// SeedCommentTarget is a seeded issue, or one GitHub has no record of.
func (w trackerWriteHarness) SeedCommentTarget(failing bool) string {
	if failing {
		return "901"
	}
	w.h.SeedIssue(forge.Issue{Number: "902", Title: "comment target"})
	return "902"
}

// PostedComments reads the bodies the scripted backend recorded from each POST:
// the contract is that they reached the forge, whatever the Connector's read
// path serves.
// The backend keeps POSTed bodies apart from the seeded GraphQL thread.
func (w trackerWriteHarness) PostedComments(num string) []string {
	w.h.backend.mu.Lock()
	defer w.h.backend.mu.Unlock()
	i := w.h.backend.find(num)
	if i == nil {
		return nil
	}
	return slices.Clone(i.comments)
}

// SeedIssueFilerTarget fails on an empty title, which GitHub refuses.
func (w trackerWriteHarness) SeedIssueFilerTarget(failing bool) (title, body string, labels []string) {
	if failing {
		return "", "body", nil
	}
	marker := dedupmarker.Build([]string{"chore=widget-audit", "widget:leak"})
	return "widget leak", "## Finding\n\nThe widget leaks.\n\n" + marker, []string{"agent-review-finding"}
}

// IssuePosted looks for a filed issue by title and reads it back through the
// tracker; the marker is compared by its terms, as it round-trips only in the
// canonical layout.
func (w trackerWriteHarness) IssuePosted(title, body string, labels []string) bool {
	for _, num := range w.numbersTitled(title) {
		iss, err := w.h.tr.Issue(num)
		if err == nil && iss.Body == body && slices.Equal(iss.Labels, labels) &&
			slices.Equal(dedupmarker.Parse(iss.Body), dedupmarker.Parse(body)) {
			return true
		}
	}
	return false
}

func (w trackerWriteHarness) numbersTitled(title string) []string {
	w.h.backend.mu.Lock()
	defer w.h.backend.mu.Unlock()
	var nums []string
	for n, i := range w.h.backend.issues {
		if i.title == title {
			nums = append(nums, strconv.Itoa(n))
		}
	}
	return nums
}

// testTrackerWrites runs the tracker contract through the Connector's write
// layers, then the label registry.
func testTrackerWrites(t *testing.T, w trackerWriteHarness) {
	forgetest.RunTrackerContract(t, w)
	t.Run("LabelRegistryPaging", func(t *testing.T) { testLabelRegistry(t, w.h) })
	t.Run("ResearchMarker", func(t *testing.T) { testResearchMarkerSurvives(t, w) })
	t.Run("FindingDedup", func(t *testing.T) { testFindingDedupMarkerSurvivesFiling(t, w) })
}

// A registry longer than one page lists whole, a created label joins it, and
// creating one that exists is an error core can tell from success.
func testLabelRegistry(t *testing.T, h *connectorHarness) {
	h.backend.mu.Lock()
	defined := len(h.backend.labels)
	for i := range 230 {
		h.backend.labels = append(h.backend.labels, fmt.Sprintf("seeded-%03d", i))
	}
	h.backend.mu.Unlock()

	if err := h.tr.CreateLabel("fresh", "a new label", "ededed"); err != nil {
		t.Fatalf("CreateLabel: %v", err)
	}
	got, err := h.tr.ListLabels()
	if err != nil || len(got) != defined+231 || !slices.Contains(got, "fresh") || !slices.Contains(got, "seeded-229") {
		t.Fatalf("ListLabels = %d labels, %v; want the %d already defined, the 230 seeded and the created one", len(got), err, defined)
	}
	if err := h.tr.CreateLabel("fresh", "", ""); err == nil {
		t.Error("CreateLabel of an existing label = nil, want an error")
	}
}

// A research verdict reaches the thread with the marker line first, which is
// what the Box greps for to dedup research.
func testResearchMarkerSurvives(t *testing.T, w trackerWriteHarness) {
	w.h.SeedIssue(forge.Issue{Number: "911", Title: "research"})
	body := forge.ResearchMarker + "\n## Verdict\n\nstatus=recommend"
	if err := w.h.tr.(forge.HostPostedCommenter).Comment("911", body); err != nil {
		t.Fatalf("Comment: %v", err)
	}
	if !slices.Contains(w.PostedComments("911"), body) {
		t.Errorf("thread = %q, want the verdict with the marker as its first line", w.h.backend.find("911").comments)
	}
}

// A finding's dedup marker survives filing: the filed issue reads back
// carrying the marker's terms, and the new issue's URL names it.
func testFindingDedupMarkerSurvivesFiling(t *testing.T, w trackerWriteHarness) {
	title, body, labels := w.SeedIssueFilerTarget(false)
	title += " (dedup)"
	ref, err := w.h.tr.(forge.HostPostedIssueFiler).PostIssue(title, body, labels)
	if err != nil {
		t.Fatalf("PostIssue: %v", err)
	}
	nums := w.numbersTitled(title)
	if len(nums) != 1 {
		t.Fatalf("filed issues titled %q = %v, want one", title, nums)
	}
	if want := w.h.backend.web + "/issues/" + nums[0]; ref.URL != want {
		t.Errorf("url = %q, want %q", ref.URL, want)
	}
	got, err := w.h.tr.Issue(nums[0])
	if err != nil {
		t.Fatalf("Issue(%s): %v", nums[0], err)
	}
	if !slices.Equal(dedupmarker.Parse(got.Body), dedupmarker.Parse(body)) {
		t.Errorf("Issue(%s) = %+v, want the marker's terms", nums[0], got)
	}
}

// A tracker write to a repository the Route table does not declare is refused
// by the host before it is sent, with the refusal named and audited. A refusal
// ends the Connector (ErrUnusable), so each write runs on its own.
func TestConnector_UndeclaredTrackerWritesAreRefusedUnsentAndAudited(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(forge.IssueTracker) error
	}{
		{"transition", func(tr forge.IssueTracker) error { return tr.TransitionState("1", forge.Untriaged, forge.Dispatchable) }},
		{"comment", func(tr forge.IssueTracker) error { return tr.(forge.HostPostedCommenter).Comment("1", "note") }},
		{"file", func(tr forge.IssueTracker) error {
			_, err := tr.(forge.HostPostedIssueFiler).PostIssue("t", "b", nil)
			return err
		}},
		{"createLabel", func(tr forge.IssueTracker) error { return tr.CreateLabel("x", "", "") }},
		{"listLabels", func(tr forge.IssueTracker) error { _, err := tr.ListLabels(); return err }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newComposedHarness(t)
			tr, err := connectortracker.New(h.conn, trackerWriteLifecycle,
				connectortracker.Target{API: h.backend.URL, Repo: hostileRepo}, retry.NoSleepClock())
			if err != nil {
				t.Fatal(err)
			}
			h.audit.Reset()
			h.backend.mu.Lock()
			before := h.backend.hits
			h.backend.mu.Unlock()

			err = c.do(tr)
			if !errors.Is(err, connectorhost.ErrRouteRefused) {
				t.Fatalf("write = %v, want ErrRouteRefused", err)
			}
			if !strings.Contains(err.Error(), "/repos/"+hostileRepo+"/") {
				t.Errorf("write = %v, want it to name the undeclared path", err)
			}
			h.backend.mu.Lock()
			sent := h.backend.hits - before
			h.backend.mu.Unlock()
			if sent != 0 {
				t.Errorf("backend saw %d requests, want none", sent)
			}
			entries := h.auditEntries(t)
			if len(entries) != 1 || entries[0].Decision != connectorhost.DecisionRefused ||
				!strings.HasPrefix(entries[0].Path, "/repos/"+hostileRepo+"/") {
				t.Errorf("audit = %+v, want one refused entry for the undeclared path", entries)
			}
		})
	}
}

// A lifecycle label with a "/" in it moves through the real host: the claim
// removes agent/ready and adds agent-in-progress. Removal must ride a Route the
// host's canonical-path check admits; an escaped "/" in a REST DELETE path
// would be refused after the add had already landed.
func TestConnectorClaimRemovesSlashBearingLabel(t *testing.T) {
	lc := trackerWriteLifecycle
	lc.Labels.Dispatchable = "agent/ready"
	h := newHarnessWith(t, connectorRepo, lc, nil)
	h.SeedIssue(forge.Issue{Number: "930", Title: "slash label", Labels: []string{"agent/ready", "keep me"}})

	if err := h.tr.TransitionState("930", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState(Dispatchable, InProgress): %v", err)
	}
	iss, err := h.tr.Issue("930")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if slices.Contains(iss.Labels, "agent/ready") || !slices.Contains(iss.Labels, "agent-in-progress") || !slices.Contains(iss.Labels, "keep me") {
		t.Errorf("labels = %v, want agent/ready gone, agent-in-progress added, keep me kept", iss.Labels)
	}
}

// A label removal on an issue GitHub has no record of surfaces as an error,
// not as a silent success: GitHub's NOT_FOUND GraphQL error reaches the caller.
func TestConnector_TransitionOfMissingIssueIsAnError(t *testing.T) {
	w := newTrackerWriteHarness(t)
	if err := w.h.tr.TransitionState("424242", forge.Dispatchable, forge.InProgress); err == nil {
		t.Fatal("TransitionState of a missing issue = nil, want an error")
	}
}

// A claim, a release and a completion each leave the issue with the labels they
// always did, and look up a node id only for the labels the issue carries: the
// claim's removal set names every settled, verdict and recover label, nearly
// all of which an issue never holds.
func TestConnectorTransitionsLookUpOnlyCarriedLabels(t *testing.T) {
	for _, c := range []struct {
		name        string
		from, to    forge.DispatchState
		labels      []string
		wantLabels  []string
		wantLookups []string
	}{
		// A claim's own fresh check is its one read; a release or completion has
		// none of its own, so the Connector reads for it.
		{"claim", forge.Dispatchable, forge.InProgress,
			[]string{"ready-for-agent", "agent-failed", "keep me"},
			[]string{"agent-in-progress", "keep me"},
			[]string{"agent-failed", "ready-for-agent"}},
		{"release", forge.InProgress, forge.Dispatchable,
			[]string{"agent-in-progress", "keep me"},
			[]string{"keep me", "ready-for-agent"},
			[]string{"agent-in-progress"}},
		{"complete", forge.InProgress, forge.Complete,
			[]string{"agent-in-progress", "keep me"},
			[]string{"agent-complete", "keep me"},
			[]string{"agent-in-progress"}},
		{"release of an issue carrying none of the removals", forge.InProgress, forge.Dispatchable,
			[]string{"keep me"},
			[]string{"keep me", "ready-for-agent"},
			nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarnessWith(t, connectorRepo, trackerWriteLifecycle, nil)
			h.SeedIssue(forge.Issue{Number: "940", Title: c.name, Labels: c.labels})
			if err := h.tr.TransitionState("940", c.from, c.to); err != nil {
				t.Fatalf("TransitionState(%v, %v): %v", c.from, c.to, err)
			}
			h.backend.mu.Lock()
			reads := h.backend.issueReads
			h.backend.mu.Unlock()
			if reads != 1 {
				t.Errorf("issue reads = %d, want 1", reads)
			}
			iss, err := h.tr.Issue("940")
			if err != nil {
				t.Fatalf("Issue: %v", err)
			}
			got := slices.Sorted(slices.Values(iss.Labels))
			if !slices.Equal(got, c.wantLabels) {
				t.Errorf("labels = %v, want %v", got, c.wantLabels)
			}
			h.backend.mu.Lock()
			lookups := slices.Sorted(slices.Values(h.backend.labelLookups))
			h.backend.mu.Unlock()
			if !slices.Equal(lookups, c.wantLookups) {
				t.Errorf("label lookups = %v, want %v", lookups, c.wantLookups)
			}
		})
	}
}

func TestConnectorCompleteVerdictMakesOnlyItsGuardRead(t *testing.T) {
	h := newHarnessWith(t, connectorRepo, trackerWriteLifecycle, nil)
	h.SeedIssue(forge.Issue{Number: "941", Title: "verdict", Labels: []string{"agent-in-progress", "keep me"}})
	if err := h.tr.CompleteVerdict("941", "recommend"); err != nil {
		t.Fatal(err)
	}
	h.backend.mu.Lock()
	reads, lookups := h.backend.issueReads, h.backend.labelLookups
	h.backend.mu.Unlock()
	if reads != 1 {
		t.Errorf("issue reads = %d, want the guard's one", reads)
	}
	if !slices.Equal(lookups, []string{"agent-in-progress"}) {
		t.Errorf("label lookups = %v, want only agent-in-progress", lookups)
	}
	iss, err := h.tr.Issue("941")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := slices.Sorted(slices.Values(iss.Labels)), []string{"agent-research-recommend", "keep me"}; !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}

// A claim adds the in-progress label after its read, so a later removal that
// reused that read would see no such label and leave it behind.
func TestConnectorRemovesALabelAddedEarlierInTheRun(t *testing.T) {
	h := newHarnessWith(t, connectorRepo, trackerWriteLifecycle, nil)
	h.SeedIssue(forge.Issue{Number: "942", Title: "claimed", Labels: []string{"ready-for-agent", "keep me"}})
	if err := h.tr.TransitionState("942", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatal(err)
	}
	if err := h.tr.TransitionState("942", forge.InProgress, forge.Complete); err != nil {
		t.Fatal(err)
	}
	h.backend.mu.Lock()
	reads := h.backend.issueReads
	h.backend.mu.Unlock()
	if reads != 2 {
		t.Errorf("issue reads = %d, want the claim's check and the completion's fresh one", reads)
	}
	iss, err := h.tr.Issue("942")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := slices.Sorted(slices.Values(iss.Labels)), []string{"agent-complete", "keep me"}; !slices.Equal(got, want) {
		t.Errorf("labels = %v, want %v", got, want)
	}
}
