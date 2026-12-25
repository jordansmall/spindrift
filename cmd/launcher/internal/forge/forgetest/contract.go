// Package forgetest is the executable contract for forge.IssueTracker: every
// adapter (github, forgejo, jira, local, and the shared Fake) runs this one
// suite against its own scripted-backend harness, so drift between the Fake
// and a real adapter fails CI.
package forgetest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/forge"
)

// Harness lets RunTrackerContract drive an IssueTracker's scripted backend
// without knowing which adapter it is.
type Harness interface {
	Tracker() forge.IssueTracker
	SeedIssue(forge.Issue)
	// FailNativeDeps scripts a native-API error for issue num's next DepsOf
	// call, on harnesses that implement NativeFailureIsolatable.
	FailNativeDeps(num string)
}

// NativeCapable is implemented by harnesses whose backend has a native
// dependency-relationship concept distinct from body-text parsing, so the
// native-wins scenario applies to them. The local adapter has none.
type NativeCapable interface {
	// SeedNativeDeps registers ids as num's native dependencies, independent
	// of whatever body text SeedIssue wrote.
	SeedNativeDeps(num string, ids []string)
}

// SubIssueCapable is implemented by harnesses whose backend has a native
// parent and sub-issue link.
type SubIssueCapable interface {
	// SeedParent links the seeded issue child under the seeded issue parent.
	SeedParent(child, parent string)
}

// PullRequestCapable is implemented by harnesses whose backend serves pull
// requests under issue numbers (github, forgejo), so a blocker ref can name one.
type PullRequestCapable interface {
	// SeedPullRequest registers a pull request numbered num in state. It
	// answers under the issue number space but is not an issue.
	SeedPullRequest(num string, state forge.PRState)
}

// NativeFailureIsolatable is implemented by harnesses where a native lookup
// failure can be exercised independent of body-content availability (issue
// #1544 AC2). Jira's native lookup and its Issue body fetch share one request,
// so the two cannot be decoupled; local has no native concept to fail.
type NativeFailureIsolatable interface {
	IsolatesNativeFailure()
}

// PriorityCapable is implemented by harnesses whose adapter resolves the
// agent-priority-* label family (ADR 0040) into a forge.Priority tier: github
// and the Fake (#2281), forgejo (#2283). jira and local default every issue to
// PriorityNormal permanently, so testLabelToPriority asserts that instead.
type PriorityCapable interface {
	IsPriorityCapable()
}

// ListedBodyCapable is implemented by harnesses whose tracker's ListIssues
// carries each issue's body, so testIssueFields requires it exact: every
// first-party harness (github, forgejo, jira, local, the Fake and
// connectortrackertest). Without it the listing may omit the body, which the
// protocol allows.
type ListedBodyCapable interface {
	IsListedBodyCapable()
}

// CommentCapable is implemented by harnesses whose adapter satisfies
// forge.CommentLister. The local adapter inlines its thread into the body, so
// the Comments case skips it; a harness and tracker that disagree fail it.
type CommentCapable interface {
	// SeedComments scripts comments as num's thread, oldest first.
	SeedComments(num string, comments []forge.Comment)
}

// StateSeeder is implemented by harnesses whose tracker cannot write (a
// read-only Connector-backed one): the read cases seed a dispatch state in the
// scripted backend instead of calling TransitionState.
type StateSeeder interface {
	SeedState(num string, state forge.DispatchState)
}

// RouteCapable is implemented by harnesses whose adapter applies an Issue route
// (ADR 0075) that the harness can set. Without it the Route case skips.
type RouteCapable interface {
	// RoutedTracker returns a tracker over the same seeded backend with route
	// applied. The harness's own Tracker must stay unrouted for the cases
	// after Route.
	RoutedTracker(t *testing.T, route forge.Route) forge.IssueTracker
}

// IDMinter is implemented by harnesses whose tracker's ids are not bare
// decimals (jira keys such as PROJ-7). The read cases spell every issue id
// they seed or compare through it; a harness without it gets the id unchanged.
type IDMinter interface {
	// ID spells the case's decimal id n as the tracker's own id.
	ID(n string) string
}

func id(h Harness, n string) string {
	if m, ok := h.(IDMinter); ok {
		return m.ID(n)
	}
	return n
}

// seedState puts issue num, already seeded via SeedIssue, into state.
func seedState(t *testing.T, h Harness, num string, state forge.DispatchState) {
	t.Helper()
	if s, ok := h.(StateSeeder); ok {
		s.SeedState(num, state)
		return
	}
	if err := h.Tracker().TransitionState(num, forge.Untriaged, state); err != nil {
		t.Fatalf("%s: TransitionState(Untriaged, %v): %v", num, state, err)
	}
}

// RunTrackerReadContract runs only the read cases of RunTrackerContract, for
// a tracker that cannot write. It never calls TransitionState, CompleteVerdict,
// or Comment.
func RunTrackerReadContract(t *testing.T, h Harness) {
	requireKnownGapsDeclared(t, h)
	runReadCases(t, h)
}

func runReadCases(t *testing.T, h Harness) {
	for _, c := range readCases {
		t.Run(c.name, func(t *testing.T) { c.run(t, h) })
	}
}

// readCases are the cases that never write; RunTrackerContract runs them too.
var readCases = []struct {
	name string
	run  func(*testing.T, Harness)
}{
	{"DepsOf", testDepsOf},
	{"DispatchOrder", testDispatchOrder},
	{"LabelToPriority", testLabelToPriority},
	{"IssueFields", testIssueFields},
	{"Comments", testComments},
	{"DemandCount", testDemandCount},
	{"Route", testRoute},
	{"ListOpenIssues", testListOpenIssues},
	{"BlocksOf", testBlocksOf},
	{"SubIssuesOf", testSubIssuesOf},
	{"TouchesOf", testTouchesOf},
	{"SearchIssues", testSearchIssues},
	{"PullRequestState", testPullRequestState},
	{"LabeledBacklog", testLabeledBacklog},
}

// RunTrackerContract runs the shared IssueTracker conformance suite against h,
// backed by the calling adapter's own scripted-backend Harness.
func RunTrackerContract(t *testing.T, h Harness) {
	requireKnownGapsDeclared(t, h)
	runWorkCases(t, h)
	runReadCases(t, h)
	runVerdictCases(t, h)
}

// RunTrackerWorkContract runs the cases a work tracker answers whatever its
// lifecycle: state transitions, the claim check, and the read cases.
func RunTrackerWorkContract(t *testing.T, h Harness) {
	requireKnownGapsDeclared(t, h)
	runWorkCases(t, h)
	runReadCases(t, h)
}

func runWorkCases(t *testing.T, h Harness) {
	t.Run("DispatchLifecycle", func(t *testing.T) { testDispatchLifecycle(t, h) })
	t.Run("ClaimAlreadyInProgress", func(t *testing.T) { testClaimAlreadyInProgress(t, h) })
	t.Run("ClaimStripsStaleTerminal", func(t *testing.T) { testClaimStripsStaleTerminal(t, h) })
	t.Run("TransitionMissingIssue", func(t *testing.T) { testTransitionMissingIssue(t, h) })
	t.Run("LabelRegistry", func(t *testing.T) { testLabelRegistry(t, h) })
	t.Run("AddLabels", func(t *testing.T) { testAddLabels(t, h) })
	t.Run("CloseIssue", func(t *testing.T) { testCloseIssue(t, h) })
	t.Run("PriorClaimState", func(t *testing.T) { testPriorClaimState(t, h) })
}

// RunTrackerVerdictContract runs the cases that land a verdict as a label over
// the InProgress label, and the refusal of a transition to a state its label
// family leaves unmapped. A tracker whose claim is a native status change
// carries no InProgress label for them to guard, so it runs these on a
// label-only tracker (research's, ADR 0022).
func RunTrackerVerdictContract(t *testing.T, h Harness) {
	requireKnownGapsDeclared(t, h)
	runVerdictCases(t, h)
}

// RunTrackerUnmappedClaimContract runs the refusal of a claim into an
// InProgress its label family leaves unmapped. It stays out of
// RunTrackerVerdictContract because that runner's cases need a working claim.
func RunTrackerUnmappedClaimContract(t *testing.T, h Harness) {
	requireKnownGapsDeclared(t, h)
	t.Run("ClaimUnmappedInProgress", func(t *testing.T) { testClaimUnmappedInProgress(t, h) })
}

func runVerdictCases(t *testing.T, h Harness) {
	t.Run("TransitionUnmappedTarget", func(t *testing.T) { testTransitionUnmappedTarget(t, h) })
	t.Run("ListUnmappedState", func(t *testing.T) { testListUnmappedState(t, h) })
	t.Run("DoubleDispatchGuard", func(t *testing.T) { testDoubleDispatchGuard(t, h) })
	t.Run("ResearchVerdictTerminals", func(t *testing.T) { testResearchVerdictTerminals(t, h) })
	t.Run("CompleteVerdictMissingIssue", func(t *testing.T) { testCompleteVerdictMissingIssue(t, h) })
}

// testDispatchLifecycle checks that ListIssues(state) reflects the current
// state after each TransitionState, never a stale one.
func testDispatchLifecycle(t *testing.T, h Harness) {
	tr := h.Tracker()
	h.SeedIssue(forge.Issue{Number: id(h, "101"), Title: "lifecycle"})

	if err := tr.TransitionState(id(h, "101"), forge.Untriaged, forge.Dispatchable); err != nil {
		t.Fatalf("TransitionState(Untriaged, Dispatchable): %v", err)
	}
	requireIn(t, tr, forge.Dispatchable, id(h, "101"))
	requireNotIn(t, tr, forge.InProgress, id(h, "101"))

	if err := tr.TransitionState(id(h, "101"), forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState(Dispatchable, InProgress): %v", err)
	}
	requireIn(t, tr, forge.InProgress, id(h, "101"))
	requireNotIn(t, tr, forge.Dispatchable, id(h, "101"))

	if err := tr.TransitionState(id(h, "101"), forge.InProgress, forge.Complete); err != nil {
		t.Fatalf("TransitionState(InProgress, Complete): %v", err)
	}
	requireIn(t, tr, forge.Complete, id(h, "101"))
	requireNotIn(t, tr, forge.InProgress, id(h, "101"))

	h.SeedIssue(forge.Issue{Number: id(h, "102"), Title: "failed path"})
	if err := tr.TransitionState(id(h, "102"), forge.Untriaged, forge.Dispatchable); err != nil {
		t.Fatalf("TransitionState(Untriaged, Dispatchable): %v", err)
	}
	if err := tr.TransitionState(id(h, "102"), forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState(Dispatchable, InProgress): %v", err)
	}
	if err := tr.TransitionState(id(h, "102"), forge.InProgress, forge.Failed); err != nil {
		t.Fatalf("TransitionState(InProgress, Failed): %v", err)
	}
	requireIn(t, tr, forge.Failed, id(h, "102"))
	requireNotIn(t, tr, forge.InProgress, id(h, "102"))
}

// testClaimAlreadyInProgress checks that a second claim (TransitionState to
// InProgress) on an issue that already carries the InProgress marker errors
// with forge.ErrAlreadyClaimed and changes no labels, while a first, genuine
// claim still succeeds (#3887).
func testClaimAlreadyInProgress(t *testing.T, h Harness) {
	tr := h.Tracker()
	h.SeedIssue(forge.Issue{Number: id(h, "111"), Title: "already claimed"})

	if err := tr.TransitionState(id(h, "111"), forge.Untriaged, forge.Dispatchable); err != nil {
		t.Fatalf("TransitionState(Untriaged, Dispatchable): %v", err)
	}
	if err := tr.TransitionState(id(h, "111"), forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState(Dispatchable, InProgress): %v", err)
	}
	requireIn(t, tr, forge.InProgress, id(h, "111"))

	err := tr.TransitionState(id(h, "111"), forge.Dispatchable, forge.InProgress)
	if !errors.Is(err, forge.ErrAlreadyClaimed) {
		t.Fatalf("second claim: err = %v, want errors.Is(forge.ErrAlreadyClaimed)", err)
	}
	requireIn(t, tr, forge.InProgress, id(h, "111"))
	requireNotIn(t, tr, forge.Dispatchable, id(h, "111"))
}

// testClaimStripsStaleTerminal checks that a claim sheds a terminal state left
// by a prior run (Complete, Failed, Ambiguous) rather than only the from-state:
// a re-queued issue that still carries its old terminal reads as InProgress
// alone after the claim. If an adapter diverges here, a launcher-level test can
// pass while the real backend misbehaves (#1985, #7896).
func testClaimStripsStaleTerminal(t *testing.T, h Harness) {
	tr := h.Tracker()
	for i, stale := range []forge.DispatchState{forge.Complete, forge.Failed, forge.Ambiguous} {
		num := id(h, []string{"121", "122", "123"}[i])
		h.SeedIssue(forge.Issue{Number: num, Title: "stale terminal"})
		walk(t, tr, num, forge.Dispatchable, forge.InProgress, stale)
		walk(t, tr, num, forge.Dispatchable, forge.InProgress)
		requireIn(t, tr, forge.InProgress, num)
		requireNotIn(t, tr, stale, num)
		requireNotIn(t, tr, forge.Dispatchable, num)
	}
}

// walk transitions num from Untriaged through steps in order, failing the test
// on the first refusal.
func walk(t *testing.T, tr forge.IssueTracker, num string, steps ...forge.DispatchState) {
	t.Helper()
	from := forge.Untriaged
	for _, to := range steps {
		if err := tr.TransitionState(num, from, to); err != nil {
			t.Fatalf("%s: TransitionState(%v, %v): %v", num, from, to, err)
		}
		from = to
	}
}

// testTransitionMissingIssue checks that TransitionState on an issue the
// tracker never held errors, and conjures no issue into the failed list
// (#7896). Claim reads a nil return as a won claim, so a no-op would dispatch
// a Box for an issue that is gone.
func testTransitionMissingIssue(t *testing.T, h Harness) {
	skipKnownGap(t, h, "TransitionMissingIssue")
	tr := h.Tracker()
	num := id(h, "999")
	if err := tr.TransitionState(num, forge.InProgress, forge.Failed); err == nil {
		t.Fatalf("TransitionState on missing issue %s: want error, got nil", num)
	}
	requireNotIn(t, tr, forge.Failed, num)
}

// testCompleteVerdictMissingIssue checks that CompleteVerdict on an issue the
// tracker never held errors rather than reporting a verdict as landed, and
// conjures no issue into the Complete, Failed or Ambiguous list.
func testCompleteVerdictMissingIssue(t *testing.T, h Harness) {
	skipKnownGap(t, h, "CompleteVerdictMissingIssue")
	tr := h.Tracker()
	num := id(h, "999")
	if err := tr.CompleteVerdict(num, forge.Recommend); err == nil {
		t.Fatalf("CompleteVerdict on missing issue %s: want error, got nil", num)
	}
	for _, st := range []forge.DispatchState{forge.Complete, forge.Failed, forge.Ambiguous} {
		requireNotIn(t, tr, st, num)
	}
}

// testDoubleDispatchGuard checks that CompleteVerdict requires InProgress: it
// succeeds once, then errors on a second call without changing the terminal
// label already landed (#701), and errors on an issue never claimed, leaving
// its labels untouched (#7896).
func testDoubleDispatchGuard(t *testing.T, h Harness) {
	tr := h.Tracker()
	h.SeedIssue(forge.Issue{Number: id(h, "201"), Title: "double dispatch"})
	walk(t, tr, id(h, "201"), forge.Dispatchable, forge.InProgress)

	if err := tr.CompleteVerdict(id(h, "201"), forge.Recommend); err != nil {
		t.Fatalf("first CompleteVerdict: %v", err)
	}

	landed := issueLabels(t, tr, id(h, "201"))

	if err := tr.CompleteVerdict(id(h, "201"), forge.Reject); err == nil {
		t.Fatal("second CompleteVerdict on an issue that already left InProgress: want error, got nil")
	}
	requireLabelsUnchanged(t, tr, id(h, "201"), landed)

	// Never claimed: dispatchable but not InProgress.
	h.SeedIssue(forge.Issue{Number: id(h, "202"), Title: "never claimed"})
	walk(t, tr, id(h, "202"), forge.Dispatchable)
	queued := issueLabels(t, tr, id(h, "202"))
	if err := tr.CompleteVerdict(id(h, "202"), forge.Recommend); err == nil {
		t.Fatal("CompleteVerdict on an issue never claimed: want error, got nil")
	}
	requireLabelsUnchanged(t, tr, id(h, "202"), queued)
}

// testTransitionUnmappedTarget checks that a TransitionState to a state the
// tracker's label family maps to no label is refused and changes no labels.
// Research's family leaves Complete unmapped (its verdicts land through
// CompleteVerdict), so a tracker carrying it exercises the refusal; one whose
// family maps every terminal state, or that exposes no family, skips.
func testTransitionUnmappedTarget(t *testing.T, h Harness) {
	skipKnownGap(t, h, "TransitionUnmappedTarget")
	tr := h.Tracker()
	target := unmappedTerminal(t, tr)

	num := id(h, "203")
	h.SeedIssue(forge.Issue{Number: num, Title: "unmapped target"})
	walk(t, tr, num, forge.Dispatchable, forge.InProgress)
	before := issueLabels(t, tr, num)

	if err := tr.TransitionState(num, forge.InProgress, target); err == nil {
		t.Fatalf("TransitionState(InProgress, %v) with no label for it: want error, got nil", target)
	}
	requireLabelsUnchanged(t, tr, num, before)
}

// testClaimUnmappedInProgress checks that a TransitionState into InProgress
// is refused, changing no labels, when the label family maps InProgress to no
// label: the claim would otherwise record nothing and the issue be re-claimed.
// A tracker exposing no family, or mapping InProgress, skips.
func testClaimUnmappedInProgress(t *testing.T, h Harness) {
	skipKnownGap(t, h, "ClaimUnmappedInProgress")
	tr := h.Tracker()
	if stateLabels(t, tr).Label(forge.InProgress) != "" {
		t.Skip("the tracker's label family maps InProgress")
	}

	num := id(h, "207")
	h.SeedIssue(forge.Issue{Number: num, Title: "unmapped claim"})
	walk(t, tr, num, forge.Dispatchable)
	before := issueLabels(t, tr, num)

	if err := tr.TransitionState(num, forge.Dispatchable, forge.InProgress); err == nil {
		t.Fatal("TransitionState(Dispatchable, InProgress) with no label for it: want error, got nil")
	}
	requireLabelsUnchanged(t, tr, num, before)
}

// stateLabels returns the tracker's label family, skipping when it exposes
// none. It reads only StateLabels, so it assumes a label-only family: a state
// with an empty label but a native status mapping would be misread as unmapped.
func stateLabels(t *testing.T, tr forge.IssueTracker) forge.DispatchLabels {
	t.Helper()
	lt, ok := forge.As[forge.LabeledTracker](tr)
	if !ok {
		t.Skip("adapter does not implement forge.LabeledTracker")
	}
	return lt.StateLabels()
}

// unmappedTerminal returns the terminal state the tracker's label family maps
// to no label, skipping when the tracker exposes no family or maps them all.
func unmappedTerminal(t *testing.T, tr forge.IssueTracker) forge.DispatchState {
	t.Helper()
	labels := stateLabels(t, tr)
	for _, st := range []forge.DispatchState{forge.Complete, forge.Failed, forge.Ambiguous} {
		if labels.Label(st) == "" {
			return st
		}
	}
	t.Skip("the tracker's label family maps every terminal state")
	return forge.Untriaged
}

// testListUnmappedState checks that listing a state the label family maps to
// no label lists no issue, so an empty label never matches every open issue
// (the #1742 false match): an untriaged one, a claimed one and a closed one are
// all absent.
func testListUnmappedState(t *testing.T, h Harness) {
	skipKnownGap(t, h, "ListUnmappedState")
	tr := h.Tracker()
	target := unmappedTerminal(t, tr)

	untriaged, claimed := id(h, "211"), id(h, "212")
	h.SeedIssue(forge.Issue{Number: untriaged, Title: "unmapped list, untriaged"})
	h.SeedIssue(forge.Issue{Number: claimed, Title: "unmapped list, claimed"})
	walk(t, tr, claimed, forge.Dispatchable, forge.InProgress)

	requireNotIn(t, tr, target, untriaged)
	requireNotIn(t, tr, target, claimed)

	t.Run("Closed", func(t *testing.T) {
		c, ok := forge.As[forge.IssueCloser](tr)
		if !ok {
			t.Skip("adapter does not implement forge.IssueCloser")
		}
		closed := id(h, "213")
		h.SeedIssue(forge.Issue{Number: closed, Title: "unmapped list, closed"})
		if err := c.CloseIssue(closed); err != nil {
			t.Fatalf("CloseIssue(%s): %v", closed, err)
		}
		requireNotIn(t, tr, target, closed)
	})
}

// testLabelRegistry checks that a label CreateLabel defines is one ListLabels
// then names, and that creating it drops none already defined.
func testLabelRegistry(t *testing.T, h Harness) {
	skipKnownGap(t, h, "LabelRegistry")
	tr := h.Tracker()
	const name = "contract-created-label"
	before, err := tr.ListLabels()
	if errors.Is(err, connectorhost.ErrProtocolUnsupported) {
		t.Skipf("connector does not serve the label registry: %v", err)
	}
	if err != nil {
		t.Fatalf("ListLabels: %v", err)
	}
	if slices.Contains(before, name) {
		t.Fatalf("ListLabels already names %q before it was created: %v", name, before)
	}
	if err := tr.CreateLabel(name, "created by the contract", "0075ca"); err != nil {
		t.Fatalf("CreateLabel(%q): %v", name, err)
	}
	after, err := tr.ListLabels()
	if err != nil {
		t.Fatalf("ListLabels after CreateLabel: %v", err)
	}
	if !slices.Contains(after, name) {
		t.Errorf("ListLabels after CreateLabel(%q) = %v, want it named", name, after)
	}
	for _, l := range before {
		if !slices.Contains(after, l) {
			t.Errorf("ListLabels after CreateLabel lost %q: before %v, after %v", l, before, after)
		}
	}
}

// testAddLabels checks that an adapter implementing forge.IssueLabeler adds the
// labels it lacks to an issue, keeps the ones already there without doubling
// them, and errors on an issue it does not hold (#4074). Adapters without the
// capability skip it.
func testAddLabels(t *testing.T, h Harness) {
	tr := h.Tracker()
	lb, ok := forge.As[forge.IssueLabeler](tr)
	if !ok {
		t.Skip("adapter does not implement forge.IssueLabeler")
	}

	t.Run("AppendsAndDedups", func(t *testing.T) {
		skipKnownGap(t, h, "AddLabels/AppendsAndDedups")
		num := id(h, "131")
		h.SeedIssue(forge.Issue{Number: num, Title: "labeler"})
		if err := lb.AddLabels(num, []string{"contract-first"}); err != nil {
			t.Fatalf("AddLabels(first): %v", err)
		}
		if err := lb.AddLabels(num, []string{"contract-first", "contract-second"}); err != nil {
			t.Fatalf("AddLabels(first, second): %v", err)
		}
		got := issueLabels(t, tr, num)
		for _, l := range []string{"contract-first", "contract-second"} {
			n := 0
			for _, g := range got {
				if g == l {
					n++
				}
			}
			if n != 1 {
				t.Errorf("labels = %v, want %q exactly once, got %d", got, l, n)
			}
		}
	})

	t.Run("UnknownIssue", func(t *testing.T) {
		skipKnownGap(t, h, "AddLabels/UnknownIssue")
		if err := lb.AddLabels(id(h, "139"), []string{"contract-first"}); err == nil {
			t.Fatal("AddLabels on an issue the tracker does not hold: want error, got nil")
		}
	})
}

// issueLabels returns num's labels, sorted so two reads compare regardless of
// the order a backend returns them in.
func issueLabels(t *testing.T, tr forge.IssueTracker, num string) []string {
	t.Helper()
	iss, err := tr.Issue(num)
	if err != nil {
		t.Fatalf("%s: Issue: %v", num, err)
	}
	labels := slices.Clone(iss.Labels)
	slices.Sort(labels)
	return labels
}

// requireLabelsUnchanged fails when num's sorted labels differ from want, the
// snapshot taken before a call the tracker was meant to refuse.
func requireLabelsUnchanged(t *testing.T, tr forge.IssueTracker, num string, want []string) {
	t.Helper()
	if got := issueLabels(t, tr, num); !slices.Equal(got, want) {
		t.Fatalf("%s: labels = %v after a refused call, want unchanged %v", num, got, want)
	}
}

// testDepsOf checks DepsOf's native-wins-when-non-empty rule, the body
// fallback for an issue with no native entry (every ref the body names, none
// when it names none), the error for a missing issue and, where the harness can
// decouple native failure from body-content availability, the fallback to body
// after a native error (issue #1544 AC2).
func testDepsOf(t *testing.T, h Harness) {
	nc, hasNative := h.(NativeCapable)

	t.Run("MissingIssue", func(t *testing.T) {
		skipKnownGap(t, h, "DepsOf/MissingIssue")
		if deps, err := forge.DepsOf(h.Tracker(), id(h, "998")); err == nil {
			t.Fatalf("DepsOf(unknown issue) = %v, want error", deps)
		}
	})

	t.Run("NoRefs", func(t *testing.T) {
		h.SeedIssue(forge.Issue{Number: id(h, "304"), Body: "No deps here."})
		deps, err := forge.DepsOf(h.Tracker(), id(h, "304"))
		if err != nil {
			t.Fatalf("DepsOf: %v", err)
		}
		if len(deps) != 0 {
			t.Fatalf("DepsOf = %v, want none", deps)
		}
	})

	if !hasNative {
		// local has no native concept and uses its own body grammar: a
		// slug-bullet "## Blocked by" section, not github/Fake's inline
		// "blocked by #N" prose.
		h.SeedIssue(forge.Issue{Number: id(h, "301"), Body: "## Blocked by\n- 7\n- 8\n"})
		deps, err := forge.DepsOf(h.Tracker(), id(h, "301"))
		if err != nil {
			t.Fatalf("DepsOf: %v", err)
		}
		want := []forge.Dependency{{ID: "7", Source: forge.DepSourceBody}, {ID: "8", Source: forge.DepSourceBody}}
		if !equalDeps(sortedDeps(deps), want) {
			t.Fatalf("DepsOf = %v, want %v", deps, want)
		}
		return
	}

	t.Run("BodyWithoutNative", func(t *testing.T) {
		skipKnownGap(t, h, "DepsOf/BodyWithoutNative")
		h.SeedIssue(forge.Issue{Number: id(h, "305"), Body: "This issue depends on #3 and #5."})
		deps, err := forge.DepsOf(h.Tracker(), id(h, "305"))
		if err != nil {
			t.Fatalf("DepsOf: %v", err)
		}
		want := []forge.Dependency{{ID: "3", Source: forge.DepSourceBody}, {ID: "5", Source: forge.DepSourceBody}}
		if !equalDeps(sortedDeps(deps), want) {
			t.Fatalf("DepsOf = %v, want %v (no native entry, so every body ref)", deps, want)
		}
	})

	t.Run("NativeWins", func(t *testing.T) {
		h.SeedIssue(forge.Issue{Number: id(h, "302"), Body: "Blocked by #7"})
		nc.SeedNativeDeps(id(h, "302"), []string{id(h, "999")})
		deps, err := forge.DepsOf(h.Tracker(), id(h, "302"))
		if err != nil {
			t.Fatalf("DepsOf: %v", err)
		}
		want := []forge.Dependency{{ID: id(h, "999"), Source: forge.DepSourceNative}}
		if !equalDeps(deps, want) {
			t.Fatalf("DepsOf = %v, want %v (native must win over body, never merge)", deps, want)
		}
	})

	if _, isolatable := h.(NativeFailureIsolatable); isolatable {
		t.Run("NativeErrorFallsBackToBody", func(t *testing.T) {
			h.SeedIssue(forge.Issue{Number: "303", Body: "Blocked by #7"})
			nc.SeedNativeDeps("303", []string{"999"})
			h.FailNativeDeps("303")
			deps, err := forge.DepsOf(h.Tracker(), "303")
			if err != nil {
				t.Fatalf("DepsOf: %v", err)
			}
			want := []forge.Dependency{{ID: "7", Source: forge.DepSourceBody}}
			if !equalDeps(deps, want) {
				t.Fatalf("DepsOf = %v, want %v (native error must fall back to body)", deps, want)
			}
		})
	}
}

// testResearchVerdictTerminals checks CompleteVerdict lands each research
// verdict terminal (ADR 0022) and clears InProgress. The harness's Tracker
// must be constructed with forge.ResearchVerdictLabels() for the expected
// label strings to hold.
func testResearchVerdictTerminals(t *testing.T, h Harness) {
	verdictLabels := forge.ResearchVerdictLabels()
	cases := []struct {
		num       string
		verdict   forge.Verdict
		wantLabel string
	}{
		{id(h, "401"), forge.Recommend, verdictLabels.Label(forge.Recommend)},
		{id(h, "402"), forge.Reject, verdictLabels.Label(forge.Reject)},
		{id(h, "403"), forge.Unclear, verdictLabels.Label(forge.Unclear)},
	}
	tr := h.Tracker()
	for _, tc := range cases {
		h.SeedIssue(forge.Issue{Number: tc.num, Title: "research verdict"})
		if err := tr.TransitionState(tc.num, forge.Untriaged, forge.Dispatchable); err != nil {
			t.Fatalf("%s: TransitionState(Untriaged, Dispatchable): %v", tc.num, err)
		}
		if err := tr.TransitionState(tc.num, forge.Dispatchable, forge.InProgress); err != nil {
			t.Fatalf("%s: TransitionState(Dispatchable, InProgress): %v", tc.num, err)
		}
		if err := tr.CompleteVerdict(tc.num, tc.verdict); err != nil {
			t.Fatalf("%s: CompleteVerdict(%v): %v", tc.num, tc.verdict, err)
		}
		requireNotIn(t, tr, forge.InProgress, tc.num)

		iss, err := tr.Issue(tc.num)
		if err != nil {
			t.Fatalf("%s: Issue: %v", tc.num, err)
		}
		found := false
		for _, l := range iss.Labels {
			if l == tc.wantLabel {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s: labels = %v, want to contain verdict terminal %q", tc.num, iss.Labels, tc.wantLabel)
		}

		// Re-queue and re-claim: the claim must shed the prior verdict.
		if err := tr.TransitionState(tc.num, forge.Untriaged, forge.Dispatchable); err != nil {
			t.Fatalf("%s: re-queue TransitionState(Untriaged, Dispatchable): %v", tc.num, err)
		}
		if err := tr.TransitionState(tc.num, forge.Dispatchable, forge.InProgress); err != nil {
			t.Fatalf("%s: re-claim TransitionState(Dispatchable, InProgress): %v", tc.num, err)
		}
		iss, err = tr.Issue(tc.num)
		if err != nil {
			t.Fatalf("%s: Issue after re-claim: %v", tc.num, err)
		}
		if slices.Contains(iss.Labels, tc.wantLabel) {
			t.Fatalf("%s: labels = %v after re-claim, want stale verdict %q stripped", tc.num, iss.Labels, tc.wantLabel)
		}
	}
}

// testDispatchOrder checks ListIssues returns issues in each adapter's
// canonical order. Seeding in ascending-number order makes the assertion hold
// whether the adapter orders by issue number or by creation time, which
// matches insertion order in a scripted backend.
func testDispatchOrder(t *testing.T, h Harness) {
	tr := h.Tracker()
	want := []string{id(h, "501"), id(h, "502"), id(h, "503")}
	for _, num := range want {
		h.SeedIssue(forge.Issue{Number: num, Title: "order"})
		seedState(t, h, num, forge.Dispatchable)
	}

	issues, err := tr.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatalf("ListIssues(Dispatchable): %v", err)
	}
	var got []string
	inWant := map[string]bool{}
	for _, n := range want {
		inWant[n] = true
	}
	for _, iss := range issues {
		if inWant[iss.Number] {
			got = append(got, iss.Number)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("ListIssues(Dispatchable) contains %v of our seeded issues, want all of %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ListIssues(Dispatchable) order = %v, want %v", got, want)
		}
	}
}

// testLabelToPriority checks label-to-Priority resolution (ADR 0040). An
// unlabeled issue resolves to PriorityNormal on every adapter. A
// PriorityCapable harness resolves each agent-priority-* label to its tier and
// a conflicting pair to the highest; jira and local stay at PriorityNormal
// even when an issue carries one of those labels. ListIssues and ListOpenIssues
// report the same Priority as Issue.
func testLabelToPriority(t *testing.T, h Harness) {
	tr := h.Tracker()
	_, capable := h.(PriorityCapable)

	h.SeedIssue(forge.Issue{Number: id(h, "601"), Title: "unlabeled"})
	requirePriority(t, tr, id(h, "601"), forge.PriorityNormal)

	cases := []struct {
		num    string
		labels []string
		want   forge.Priority
	}{
		{"602", []string{"agent-priority-critical"}, forge.PriorityCritical},
		{"603", []string{"agent-priority-high"}, forge.PriorityHigh},
		{"604", []string{"agent-priority-low"}, forge.PriorityLow},
		{"605", []string{"agent-priority-low", "agent-priority-critical"}, forge.PriorityCritical},
	}
	for _, tc := range cases {
		h.SeedIssue(forge.Issue{Number: id(h, tc.num), Title: "labeled", Labels: tc.labels})
		want := forge.PriorityNormal
		if capable {
			want = tc.want
		}
		requirePriority(t, tr, id(h, tc.num), want)
	}

	// Priority is resolved from Labels on every read path, so the list reads
	// must agree with Issue.
	num := id(h, "606")
	h.SeedIssue(forge.Issue{Number: num, Title: "listed", Labels: []string{"agent-priority-high"}})
	seedState(t, h, num, forge.Dispatchable)
	want := forge.PriorityNormal
	if capable {
		want = forge.PriorityHigh
	}
	for _, read := range []struct {
		name string
		list func() ([]forge.Issue, error)
	}{
		{"ListIssues(Dispatchable)", func() ([]forge.Issue, error) { return tr.ListIssues(forge.Dispatchable) }},
		{"ListOpenIssues", tr.ListOpenIssues},
	} {
		listed, err := read.list()
		if err != nil {
			t.Fatalf("%s: %v", read.name, err)
		}
		i := slices.IndexFunc(listed, func(iss forge.Issue) bool { return iss.Number == num })
		if i < 0 {
			t.Fatalf("%s = %v, missing %s", read.name, numbers(listed), num)
		}
		if listed[i].Priority != want {
			t.Fatalf("%s: %s Priority = %v, want %v", read.name, num, listed[i].Priority, want)
		}
	}
}

// testListOpenIssues checks ListOpenIssues returns the whole open backlog in
// canonical order whatever each issue's dispatch state, untriaged included,
// and never a closed issue. The closed leg runs only where the harness's
// SeedIssue honours Issue.State: an issue it seeds that Issue does not then
// report as closed is not a closed issue.
func testListOpenIssues(t *testing.T, h Harness) {
	tr := h.Tracker()
	want := []string{id(h, "701"), id(h, "702"), id(h, "703")}
	h.SeedIssue(forge.Issue{Number: want[0], Title: "open dispatchable"})
	seedState(t, h, want[0], forge.Dispatchable)
	h.SeedIssue(forge.Issue{Number: want[1], Title: "open in progress"})
	seedState(t, h, want[1], forge.InProgress)
	h.SeedIssue(forge.Issue{Number: want[2], Title: "open untriaged"})

	closed := id(h, "709")
	h.SeedIssue(forge.Issue{Number: closed, Title: "closed", State: forge.IssueClosed})
	seeded, err := tr.Issue(closed)
	if err != nil {
		t.Fatalf("Issue(%s): %v", closed, err)
	}
	seededClosed := seeded.State == forge.IssueClosed

	issues, err := tr.ListOpenIssues()
	if err != nil {
		t.Fatalf("ListOpenIssues: %v", err)
	}
	var got []string
	for _, iss := range issues {
		if slices.Contains(want, iss.Number) {
			got = append(got, iss.Number)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListOpenIssues contains %v of our seeded open issues, want %v in that order", got, want)
	}

	t.Run("Closed", func(t *testing.T) {
		if !seededClosed {
			t.Skipf("harness SeedIssue does not honour Issue.State (Issue(%s).State = %q)", closed, seeded.State)
		}
		for _, iss := range issues {
			if iss.Number == closed {
				t.Errorf("ListOpenIssues returned closed issue %s", closed)
			}
		}
	})
}

// testIssueFields checks that Title, Body and seeded Labels survive the read
// contract. It reads both Issue and ListIssues because an adapter may convert
// the two through separate code paths.
func testIssueFields(t *testing.T, h Harness) {
	tr := h.Tracker()
	num := id(h, "801")
	seed := forge.Issue{
		Number: num,
		Title:  "fields title",
		Body:   "fields body\nsecond line",
		Labels: []string{"area-docs", "needs-review"},
	}
	h.SeedIssue(seed)
	seedState(t, h, num, forge.Dispatchable)

	// Labels is a subset check: the tracker adds its own dispatch-state label.
	check := func(path string, got forge.Issue) {
		t.Helper()
		if got.Title != seed.Title {
			t.Errorf("%s Title = %q, want %q", path, got.Title, seed.Title)
		}
		for _, l := range seed.Labels {
			if !slices.Contains(got.Labels, l) {
				t.Errorf("%s Labels = %v, missing %q", path, got.Labels, l)
			}
		}
	}

	one, err := tr.Issue(num)
	if err != nil {
		t.Fatalf("Issue(%s): %v", num, err)
	}
	check("Issue", one)
	if one.Body != seed.Body {
		t.Errorf("Issue Body = %q, want %q", one.Body, seed.Body)
	}

	listed, err := tr.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatalf("ListIssues(Dispatchable): %v", err)
	}
	for _, iss := range listed {
		if iss.Number == num {
			check("ListIssues", iss)
			if _, ok := h.(ListedBodyCapable); ok {
				if iss.Body != seed.Body {
					t.Errorf("ListIssues Body = %q, want %q", iss.Body, seed.Body)
				}
			} else if iss.Body != "" && iss.Body != seed.Body {
				// The protocol lets a listing omit the body.
				t.Errorf("ListIssues Body = %q, want empty or %q", iss.Body, seed.Body)
			}
			return
		}
	}
	t.Fatalf("ListIssues(Dispatchable) = %v, missing %s", numbers(listed), num)
}

func requirePriority(t *testing.T, tr forge.IssueTracker, num string, want forge.Priority) {
	t.Helper()
	iss, err := tr.Issue(num)
	if err != nil {
		t.Fatalf("Issue(%s): %v", num, err)
	}
	if iss.Priority != want {
		t.Fatalf("Issue(%s).Priority = %v, want %v", num, iss.Priority, want)
	}
}

func equalDeps(a, b []forge.Dependency) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func requireIn(t *testing.T, tr forge.IssueTracker, state forge.DispatchState, num string) {
	t.Helper()
	issues, err := tr.ListIssues(state)
	if err != nil {
		t.Fatalf("ListIssues(%v): %v", state, err)
	}
	for _, iss := range issues {
		if iss.Number == num {
			return
		}
	}
	t.Fatalf("ListIssues(%v) = %v, want it to contain %q", state, numbers(issues), num)
}

func requireNotIn(t *testing.T, tr forge.IssueTracker, state forge.DispatchState, num string) {
	t.Helper()
	issues, err := tr.ListIssues(state)
	if err != nil {
		t.Fatalf("ListIssues(%v): %v", state, err)
	}
	for _, iss := range issues {
		if iss.Number == num {
			t.Fatalf("ListIssues(%v) = %v, want it to NOT contain %q", state, numbers(issues), num)
		}
	}
}

func numbers(issues []forge.Issue) []string {
	out := make([]string, len(issues))
	for i, iss := range issues {
		out[i] = iss.Number
	}
	return out
}

// testComments checks that Comments returns a seeded thread field-for-field,
// oldest first, and an empty thread for an issue with no comments. Lengths are
// compared rather than nil-ness: adapters differ on nil versus empty.
func testComments(t *testing.T, h Harness) {
	lister, lists := forge.As[forge.CommentLister](h.Tracker())
	ch, capable := h.(CommentCapable)
	if !lists && !capable {
		t.Skip("tracker does not list its comments (not a forge.CommentLister)")
	}
	if !lists || !capable {
		t.Fatalf("tracker %T is a forge.CommentLister: %v; harness %T is CommentCapable: %v; the two must agree", h.Tracker(), lists, h, capable)
	}

	h.SeedIssue(forge.Issue{Number: id(h, "701"), Title: "threaded"})
	want := []forge.Comment{
		{Author: "alice", CreatedAt: "2026-01-02T03:04:05Z", Body: "first"},
		{Author: "bob", CreatedAt: "2026-01-03T04:05:06Z", Body: "second"},
		{Author: "carol", CreatedAt: "2026-01-04T05:06:07Z", Body: "third"},
	}
	ch.SeedComments(id(h, "701"), want)

	got, err := lister.Comments(id(h, "701"))
	if err != nil {
		t.Fatalf("Comments(701): %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("Comments(701) returned %d comments, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Comments(701)[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	h.SeedIssue(forge.Issue{Number: id(h, "702"), Title: "silent"})
	empty, err := lister.Comments(id(h, "702"))
	if err != nil {
		t.Fatalf("Comments(702): %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("Comments(702) = %+v, want no comments", empty)
	}
}

// testDemandCount checks that an adapter implementing forge.DemandCounter
// reports exactly the Dispatchable set ListIssues returns, however many
// issues sit in other states. Adapters without the capability skip it.
func testDemandCount(t *testing.T, h Harness) {
	tr := h.Tracker()
	dc, ok := forge.As[forge.DemandCounter](tr)
	if !ok {
		t.Skip("adapter does not implement forge.DemandCounter")
	}
	if dc.ProbeInterval() <= 0 {
		t.Fatalf("ProbeInterval() = %v, want > 0", dc.ProbeInterval())
	}

	// Earlier scenarios share this tracker and may leave Dispatchable issues
	// behind, so the mix is asserted as a delta from the starting count.
	before, err := dc.CountReady(false)
	if err != nil {
		t.Fatalf("CountReady: %v", err)
	}

	for _, seed := range []struct {
		num   string
		state forge.DispatchState
	}{
		{"121", forge.Dispatchable},
		{"122", forge.InProgress},
		{"123", forge.Complete},
		{"124", forge.Dispatchable},
		{"125", forge.Untriaged},
	} {
		num := id(h, seed.num)
		h.SeedIssue(forge.Issue{Number: num, Title: "demand " + seed.num})
		if seed.state != forge.Untriaged {
			seedState(t, h, num, seed.state)
		}
	}

	listed, err := tr.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatalf("ListIssues(Dispatchable): %v", err)
	}
	got, err := dc.CountReady(false)
	if err != nil {
		t.Fatalf("CountReady: %v", err)
	}
	if got != len(listed) || got-before != 2 {
		t.Fatalf("CountReady() = %d, want %d (== len(ListIssues(Dispatchable)) = %v)", got, before+2, numbers(listed))
	}
}

// sortedDeps returns deps ordered by id: body order is not part of the
// contract.
func sortedDeps(deps []forge.Dependency) []forge.Dependency {
	out := slices.Clone(deps)
	slices.SortFunc(out, func(a, b forge.Dependency) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// testRoute checks that an Issue route narrows the queue reads (ListIssues,
// CountReady) and answers MatchesRoute, while a read by key stays unnarrowed so
// a blocker or parent outside the route still resolves (ADR 0075).
func testRoute(t *testing.T, h Harness) {
	rc, ok := h.(RouteCapable)
	if !ok {
		t.Skip("harness cannot apply an Issue route to its tracker")
	}
	const orders, billing = "route-orders", "route-billing"
	inRoute, plain, foreign, missing := id(h, "811"), id(h, "812"), id(h, "813"), id(h, "819")
	for _, s := range []struct {
		num    string
		labels []string
	}{{inRoute, []string{orders}}, {plain, nil}, {foreign, []string{billing}}} {
		h.SeedIssue(forge.Issue{Number: s.num, Title: "route " + s.num, Labels: s.labels})
		seedState(t, h, s.num, forge.Dispatchable)
	}

	// Read before the routed tracker exists: a route belongs to the routed
	// tracker alone, never to the harness's own.
	unrouted := h.Tracker()
	listed, err := unrouted.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatalf("unrouted ListIssues(Dispatchable): %v", err)
	}
	for _, n := range []string{inRoute, plain, foreign} {
		if !slices.Contains(numbers(listed), n) {
			t.Errorf("unrouted ListIssues = %v, want it to include %s", numbers(listed), n)
		}
	}

	// An empty route matches every issue.
	if m, ok := forge.As[forge.RouteMatcher](unrouted); ok {
		if got, err := m.MatchesRoute(plain); err != nil || !got {
			t.Errorf("unrouted MatchesRoute(%s) = %v, %v, want true", plain, got, err)
		}
	}

	routed := rc.RoutedTracker(t, forge.Route{{Kind: forge.RouteKindLabel, Value: orders}})

	t.Run("NarrowsList", func(t *testing.T) {
		skipKnownGap(t, h, "Route/NarrowsList")
		got, err := routed.ListIssues(forge.Dispatchable)
		if err != nil {
			t.Fatalf("routed ListIssues(Dispatchable): %v", err)
		}
		if want := []string{inRoute}; !slices.Equal(numbers(got), want) {
			t.Errorf("routed ListIssues = %v, want %v", numbers(got), want)
		}
	})

	t.Run("NarrowsCount", func(t *testing.T) {
		skipKnownGap(t, h, "Route/NarrowsCount")
		dc, ok := forge.As[forge.DemandCounter](routed)
		if !ok {
			t.Skip("adapter does not implement forge.DemandCounter")
		}
		if n, err := dc.CountReady(false); err != nil || n != 1 {
			t.Errorf("routed CountReady = %d, %v, want 1", n, err)
		}
	})

	t.Run("IssueReadByKeyIsNotNarrowed", func(t *testing.T) {
		skipKnownGap(t, h, "Route/IssueReadByKeyIsNotNarrowed")
		got, err := routed.Issue(foreign)
		if err != nil || got.Number != foreign {
			t.Errorf("Issue(%s) under a foreign route = %+v, %v, want the issue", foreign, got, err)
		}
	})

	t.Run("MatchesRoute", func(t *testing.T) {
		skipKnownGap(t, h, "Route/MatchesRoute")
		rm, ok := forge.As[forge.RouteMatcher](routed)
		if !ok {
			t.Skip("adapter does not implement forge.RouteMatcher")
		}
		for num, want := range map[string]bool{inRoute: true, plain: false, foreign: false} {
			if got, err := rm.MatchesRoute(num); err != nil || got != want {
				t.Errorf("MatchesRoute(%s) = %v, %v, want %v", num, got, err, want)
			}
		}
	})

	t.Run("MatchesRouteMissingIssue", func(t *testing.T) {
		skipKnownGap(t, h, "Route/MatchesRouteMissingIssue")
		rm, ok := forge.As[forge.RouteMatcher](routed)
		if !ok {
			t.Skip("adapter does not implement forge.RouteMatcher")
		}
		if _, err := rm.MatchesRoute(missing); err == nil {
			t.Errorf("MatchesRoute(%s) of a missing issue = nil error, want not found", missing)
		}
	})
}

// KnownGaps is implemented by a harness whose adapter fails a case for a reason
// the adapter's maintainers have named: the case skips for that harness alone
// and states the reason, so no other adapter's run is weakened. Keys are the
// case's path under the contract, such as "DepsOf/MissingIssue"; a key outside
// knownGapPaths fails the run. A case renamed without its knownGapPaths entry
// fails skipKnownGap; renaming the entry too leaves the old harness key
// undeclared, which fails the run.
type KnownGaps interface {
	KnownGaps() map[string]string
}

// knownGapPaths is every path a case passes to skipKnownGap. It is declared
// rather than collected from the cases that ran, because a capability skip or
// a -run filter would otherwise hide the keys of cases that never reached the
// lookup. Deleting a case must delete its entry: nothing flags an unused one.
var knownGapPaths = map[string]bool{
	"TransitionMissingIssue":                       true,
	"CompleteVerdictMissingIssue":                  true,
	"TransitionUnmappedTarget":                     true,
	"ClaimUnmappedInProgress":                      true,
	"ListUnmappedState":                            true,
	"LabelRegistry":                                true,
	"AddLabels/AppendsAndDedups":                   true,
	"AddLabels/UnknownIssue":                       true,
	"DepsOf/MissingIssue":                          true,
	"DepsOf/BodyWithoutNative":                     true,
	"Route/NarrowsList":                            true,
	"Route/NarrowsCount":                           true,
	"Route/IssueReadByKeyIsNotNarrowed":            true,
	"Route/MatchesRoute":                           true,
	"Route/MatchesRouteMissingIssue":               true,
	"BlocksOf/ReverseOfNativeDeps":                 true,
	"SearchIssues/OpenMatchesAnyTermInTitleOrBody": true,
	"SearchIssues/CaseInsensitive":                 true,
	"SearchIssues/Closed":                          true,
	"SearchIssues/Label":                           true,
	"SearchIssues/Limit":                           true,
	"SearchIssues/RejectsOtherStates":              true,
	"SearchIssues/NegativeLimitMatchesNothing":     true,
	"LabeledBacklog/NewestFirst":                   true,
	"PriorClaimState/ReclaimedComplete":            true,
	"PriorClaimState/ReclaimedFailed":              true,
}

// requireKnownGapsDeclared fails the run, naming every h.KnownGaps key that is
// not in knownGapPaths.
func requireKnownGapsDeclared(t testing.TB, h Harness) {
	t.Helper()
	g, ok := h.(KnownGaps)
	if !ok {
		return
	}
	var stale []string
	for path := range g.KnownGaps() {
		if !knownGapPaths[path] {
			stale = append(stale, path)
		}
	}
	if len(stale) > 0 {
		slices.Sort(stale)
		t.Fatalf("KnownGaps keys name no contract case: %q", stale)
	}
}

func skipKnownGap(t testing.TB, h Harness, path string) {
	t.Helper()
	if !knownGapPaths[path] {
		t.Fatalf("skipKnownGap(%q): path missing from knownGapPaths", path)
	}
	if g, ok := h.(KnownGaps); ok {
		if reason, ok := g.KnownGaps()[path]; ok {
			t.Skipf("known gap in this adapter: %s", reason)
		}
	}
}

// testBlocksOf checks that an adapter implementing forge.BlockersLister
// reports, for an issue, every issue natively declared blocked by it (DepsOf's
// reverse direction, always native), none for an issue nothing waits on, and
// nothing for another issue's blockers. Adapters without the capability, or
// whose backend has no native dependency concept, skip it.
func testBlocksOf(t *testing.T, h Harness) {
	tr := h.Tracker()
	bl, ok := forge.As[forge.BlockersLister](tr)
	if !ok {
		t.Skip("adapter does not implement forge.BlockersLister")
	}
	nc, ok := h.(NativeCapable)
	if !ok {
		t.Skip("harness has no native dependency concept to seed")
	}
	blocker, a, b, other, otherBlocker, free := id(h, "411"), id(h, "412"), id(h, "413"), id(h, "414"), id(h, "415"), id(h, "416")
	for _, n := range []string{blocker, a, b, other, otherBlocker, free} {
		h.SeedIssue(forge.Issue{Number: n, Title: "blocks " + n})
	}
	nc.SeedNativeDeps(a, []string{blocker})
	nc.SeedNativeDeps(b, []string{blocker})
	nc.SeedNativeDeps(other, []string{otherBlocker})

	t.Run("ReverseOfNativeDeps", func(t *testing.T) {
		skipKnownGap(t, h, "BlocksOf/ReverseOfNativeDeps")
		got, err := bl.BlocksOf(blocker)
		if err != nil {
			t.Fatalf("BlocksOf(%s): %v", blocker, err)
		}
		want := []forge.Dependency{{ID: a, Source: forge.DepSourceNative}, {ID: b, Source: forge.DepSourceNative}}
		if !equalDeps(sortedDeps(got), sortedDeps(want)) {
			t.Fatalf("BlocksOf(%s) = %v, want %v", blocker, got, want)
		}
	})

	t.Run("NoneDeclareIt", func(t *testing.T) {
		got, err := bl.BlocksOf(free)
		if err != nil {
			t.Fatalf("BlocksOf(%s): %v", free, err)
		}
		if len(got) != 0 {
			t.Fatalf("BlocksOf(%s) = %v, want none", free, got)
		}
	})
}

// testSubIssuesOf checks that an adapter implementing forge.SubIssueReader
// reports an issue's native parent and the parent's other children, never the
// issue itself, and that an issue with no parent is neither an error nor given
// siblings. Adapters without the capability, or whose backend has no native
// sub-issue link, skip it.
func testSubIssuesOf(t *testing.T, h Harness) {
	tr := h.Tracker()
	if _, ok := forge.As[forge.SubIssueReader](tr); !ok {
		t.Skip("adapter does not implement forge.SubIssueReader")
	}
	sc, ok := h.(SubIssueCapable)
	if !ok {
		t.Skip("harness has no native sub-issue link to seed")
	}
	parent, a, b, c, orphan := id(h, "431"), id(h, "432"), id(h, "433"), id(h, "434"), id(h, "435")
	for _, n := range []string{parent, a, b, c, orphan} {
		h.SeedIssue(forge.Issue{Number: n, Title: "sub " + n})
	}
	sc.SeedParent(a, parent)
	sc.SeedParent(b, parent)
	sc.SeedParent(c, parent)

	t.Run("ParentAndSiblings", func(t *testing.T) {
		got, err := forge.SubIssuesOf(tr, b)
		if err != nil {
			t.Fatalf("SubIssuesOf(%s): %v", b, err)
		}
		if got.Parent == nil || got.Parent.Number != parent {
			t.Fatalf("SubIssuesOf(%s).Parent = %+v, want issue %s", b, got.Parent, parent)
		}
		var nums []string
		for _, s := range got.Siblings {
			nums = append(nums, s.Number)
		}
		slices.Sort(nums)
		if want := []string{a, c}; !slices.Equal(nums, want) {
			t.Fatalf("SubIssuesOf(%s).Siblings = %v, want %v", b, nums, want)
		}
	})

	t.Run("NoParent", func(t *testing.T) {
		got, err := forge.SubIssuesOf(tr, orphan)
		if err != nil {
			t.Fatalf("SubIssuesOf(%s): %v", orphan, err)
		}
		if got.Parent != nil || len(got.Siblings) != 0 {
			t.Fatalf("SubIssuesOf(%s) = %+v, want no parent and no siblings", orphan, got)
		}
	})
}

// testTouchesOf checks that TouchesOf reads the path globs an issue's body
// names under its Touches section, in the order the body lists them, through
// the tracker's own Issue read.
func testTouchesOf(t *testing.T, h Harness) {
	num := id(h, "421")
	h.SeedIssue(forge.Issue{Number: num, Body: "## Touches\n- lib/env-schema.nix\n- cmd/launcher/*.go"})
	got, err := forge.TouchesOf(h.Tracker(), num)
	if err != nil {
		t.Fatalf("TouchesOf(%s): %v", num, err)
	}
	want := []string{"lib/env-schema.nix", "cmd/launcher/*.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("TouchesOf(%s) = %v, want %v", num, got, want)
	}
}

// testSearchIssues checks that an adapter implementing forge.IssueSearcher
// returns the issues of the asked state whose title or body holds any term,
// narrowed by an exact label and capped by limit, and refuses a state other
// than open or closed. Result order is the tracker's own, so legs compare
// sets. A text the adapter cannot search verbatim may error, so the case
// searches plain words only. The closed leg runs only where the harness's
// SeedIssue honours Issue.State, as in testListOpenIssues.
func testSearchIssues(t *testing.T, h Harness) {
	tr := h.Tracker()
	s, ok := forge.As[forge.IssueSearcher](tr)
	if !ok {
		t.Skip("adapter does not implement forge.IssueSearcher")
	}
	// zqsearch keeps every query off the other cases' issues.
	titleHit, bodyHit, closedHit, partial, unrelated := id(h, "441"), id(h, "442"), id(h, "443"), id(h, "444"), id(h, "445")
	h.SeedIssue(forge.Issue{Number: titleHit, Title: "Zqflaky zqsearch zqlogin test", Labels: []string{"zq-bug"}})
	h.SeedIssue(forge.Issue{Number: bodyHit, Title: "other", Body: "the zqsearch zqlogin is zqflaky", Labels: []string{"zq-bug", "zq-x"}})
	h.SeedIssue(forge.Issue{Number: closedHit, Title: "zqflaky zqsearch zqlogin", State: forge.IssueClosed, Labels: []string{"zq-bug"}})
	h.SeedIssue(forge.Issue{Number: partial, Title: "zqflaky zqsearch only"})
	h.SeedIssue(forge.Issue{Number: unrelated, Title: "zqother noise"})
	seeded, err := tr.Issue(closedHit)
	if err != nil {
		t.Fatalf("Issue(%s): %v", closedHit, err)
	}
	seededClosed := seeded.State == forge.IssueClosed

	leg := func(name string, run func(*testing.T)) {
		t.Run(name, func(t *testing.T) {
			skipKnownGap(t, h, "SearchIssues/"+name)
			run(t)
		})
	}
	search := func(t *testing.T, text string, state forge.IssueState, label string, limit int) []string {
		t.Helper()
		got, err := s.SearchIssues(text, state, label, limit)
		if err != nil {
			t.Fatalf("SearchIssues(%q, %v, %q, %d): %v", text, state, label, limit, err)
		}
		return numbers(got)
	}
	requireSet := func(t *testing.T, got []string, want ...string) {
		t.Helper()
		g, w := slices.Clone(got), slices.Clone(want)
		slices.Sort(g)
		slices.Sort(w)
		if !slices.Equal(g, w) {
			t.Fatalf("search matched %v, want %v", got, want)
		}
	}

	leg("OpenMatchesAnyTermInTitleOrBody", func(t *testing.T) {
		// partial lacks "zqlogin" yet matches; unrelated shares no term.
		requireSet(t, search(t, "zqsearch zqlogin zqflaky", forge.IssueOpen, "", 10), titleHit, bodyHit, partial)
	})
	leg("CaseInsensitive", func(t *testing.T) {
		requireSet(t, search(t, "ZQSEARCH ZQLOGIN zqflaky", forge.IssueOpen, "", 10), titleHit, bodyHit, partial)
	})
	leg("Closed", func(t *testing.T) {
		if !seededClosed {
			t.Skipf("harness SeedIssue does not honour Issue.State (Issue(%s).State = %q)", closedHit, seeded.State)
		}
		requireSet(t, search(t, "zqsearch zqlogin", forge.IssueClosed, "", 10), closedHit)
	})
	leg("Label", func(t *testing.T) {
		requireSet(t, search(t, "zqsearch zqlogin", forge.IssueOpen, "zq-x", 10), bodyHit)
	})
	leg("Limit", func(t *testing.T) {
		got := search(t, "zqsearch zqflaky", forge.IssueOpen, "", 1)
		if len(got) != 1 || !slices.Contains([]string{titleHit, bodyHit, partial}, got[0]) {
			t.Fatalf("limit 1 matched %v, want exactly one of the open matches", got)
		}
	})
	leg("RejectsOtherStates", func(t *testing.T) {
		if got, err := s.SearchIssues("zqsearch", forge.IssueState("MERGED"), "", 10); err == nil {
			t.Fatalf("SearchIssues(MERGED) = %v, want an error", numbers(got))
		}
	})
	leg("NegativeLimitMatchesNothing", func(t *testing.T) {
		// "At most limit" leaves a negative one to the adapter, which may
		// refuse it, but it may never return a result.
		if got, err := s.SearchIssues("zqsearch", forge.IssueOpen, "", -1); err == nil && len(got) != 0 {
			t.Fatalf("SearchIssues(limit -1) = %v, want no results", numbers(got))
		}
	})
}

// testCloseIssue checks that an adapter implementing forge.IssueCloser flips
// an open issue to closed, as its Issue read then reports. Adapters without
// the capability skip it.
func testCloseIssue(t *testing.T, h Harness) {
	tr := h.Tracker()
	c, ok := forge.As[forge.IssueCloser](tr)
	if !ok {
		t.Skip("adapter does not implement forge.IssueCloser")
	}
	num := id(h, "451")
	h.SeedIssue(forge.Issue{Number: num, Title: "to close"})
	if err := c.CloseIssue(num); err != nil {
		t.Fatalf("CloseIssue(%s): %v", num, err)
	}
	iss, err := tr.Issue(num)
	if err != nil {
		t.Fatalf("Issue(%s): %v", num, err)
	}
	if iss.State != forge.IssueClosed {
		t.Fatalf("Issue(%s).State = %q after CloseIssue, want %q", num, iss.State, forge.IssueClosed)
	}
}

// testPriorClaimState checks that an adapter implementing
// forge.PriorClaimStateReader reports the terminal state a claim onto
// InProgress stripped (Complete or Failed), and none for an issue never
// terminal before its claim. Adapters without the capability skip it.
func testPriorClaimState(t *testing.T, h Harness) {
	tr := h.Tracker()
	pr, ok := forge.As[forge.PriorClaimStateReader](tr)
	if !ok {
		t.Skip("adapter does not implement forge.PriorClaimStateReader")
	}

	t.Run("FreshDispatch", func(t *testing.T) {
		num := id(h, "431")
		h.SeedIssue(forge.Issue{Number: num, Title: "never terminal"})
		walk(t, tr, num, forge.Dispatchable, forge.InProgress)
		if state, found, err := pr.PriorClaimState(num); err != nil || found {
			t.Fatalf("PriorClaimState(%s) = %v, %v, %v; want none", num, state, found, err)
		}
	})

	for i, stale := range []forge.DispatchState{forge.Complete, forge.Failed} {
		name := []string{"Complete", "Failed"}[i]
		num := id(h, []string{"432", "433"}[i])
		t.Run("Reclaimed"+name, func(t *testing.T) {
			skipKnownGap(t, h, "PriorClaimState/Reclaimed"+name)
			h.SeedIssue(forge.Issue{Number: num, Title: "reclaimed"})
			walk(t, tr, num, forge.Dispatchable, forge.InProgress, stale)
			// The reclaim goes from the terminal state through Dispatchable, as
			// agent-recover.yml does.
			walk(t, tr, num, forge.Dispatchable, forge.InProgress)
			state, found, err := pr.PriorClaimState(num)
			if err != nil || !found || state != stale {
				t.Fatalf("PriorClaimState(%s) = %v, %v, %v; want %v, true", num, state, found, err, stale)
			}
		})
	}
}

// testPullRequestState checks that an adapter whose backend numbers pull
// requests with issues answers a pull request's state through
// forge.PullRequestReader while Issue still refuses the number, so a blocker
// ref naming a merged pull request reads as satisfied and an open one as not.
// A third adapter cannot drop the read without failing here.
func testPullRequestState(t *testing.T, h Harness) {
	pc, ok := h.(PullRequestCapable)
	if !ok {
		t.Skip("harness serves no pull requests under issue numbers")
	}
	tr := h.Tracker()
	pr, ok := forge.As[forge.PullRequestReader](tr)
	if !ok {
		t.Fatal("adapter serves pull requests under issue numbers but does not implement forge.PullRequestReader")
	}
	for num, want := range map[string]forge.PRState{
		id(h, "461"): forge.PRMerged,
		id(h, "462"): forge.PRClosed,
		id(h, "463"): forge.PROpen,
	} {
		pc.SeedPullRequest(num, want)
		t.Run("State"+string(want), func(t *testing.T) {
			if got, err := pr.PullRequestState(num); err != nil || got != want {
				t.Errorf("PullRequestState(%s) = %q, %v, want %q", num, got, err, want)
			}
			if got, err := tr.Issue(num); err == nil {
				t.Errorf("Issue(%s) of a pull request = %+v, nil error, want a refusal", num, got)
			}
		})
	}

	t.Run("NeitherIssueNorPullRequest", func(t *testing.T) {
		missing := id(h, "469")
		if got, err := pr.PullRequestState(missing); err == nil {
			t.Errorf("PullRequestState(%s) = %q, nil error, want an error", missing, got)
		}
	})

	t.Run("IssueIsNoPullRequest", func(t *testing.T) {
		issue := id(h, "468")
		h.SeedIssue(forge.Issue{Number: issue, Title: "plain issue"})
		if got, err := pr.PullRequestState(issue); err == nil {
			t.Errorf("PullRequestState(%s) of an issue = %q, nil error, want an error", issue, got)
		}
	})
}

// testLabeledBacklog checks that an adapter implementing
// forge.LabeledBacklogLister lists the issues in a state carrying at least one
// of the labels, newest first with Body populated and each issue once, keeps
// open and closed apart, and returns nothing for no labels. Adapters without
// the capability skip it. The closed leg runs only where the harness's
// SeedIssue honours Issue.State.
func testLabeledBacklog(t *testing.T, h Harness) {
	tr := h.Tracker()
	lister, ok := forge.As[forge.LabeledBacklogLister](tr)
	if !ok {
		t.Skip("adapter does not implement forge.LabeledBacklogLister")
	}
	const find, other = "zq-find", "zq-other"
	oldest, mid, otherOnly, closed, both, unrelated := id(h, "721"), id(h, "722"), id(h, "723"), id(h, "724"), id(h, "725"), id(h, "726")
	h.SeedIssue(forge.Issue{Number: oldest, Title: "backlog oldest", Body: "body " + oldest, Labels: []string{find}})
	h.SeedIssue(forge.Issue{Number: mid, Title: "backlog mid", Body: "body " + mid, Labels: []string{find}})
	h.SeedIssue(forge.Issue{Number: otherOnly, Title: "backlog other", Body: "body " + otherOnly, Labels: []string{other}})
	h.SeedIssue(forge.Issue{Number: closed, Title: "backlog closed", Body: "body " + closed, State: forge.IssueClosed, Labels: []string{find}})
	h.SeedIssue(forge.Issue{Number: both, Title: "backlog both", Body: "body " + both, Labels: []string{find, other}})
	h.SeedIssue(forge.Issue{Number: unrelated, Title: "backlog unrelated", Labels: []string{"zq-unrelated"}})
	seeded, err := tr.Issue(closed)
	if err != nil {
		t.Fatalf("Issue(%s): %v", closed, err)
	}
	seededClosed := seeded.State == forge.IssueClosed
	ours := []string{oldest, mid, otherOnly, both, unrelated}
	if seededClosed {
		ours = append(ours, closed)
	}

	list := func(t *testing.T, state forge.IssueState, labels ...string) []forge.Issue {
		t.Helper()
		issues, err := lister.ListIssuesWithLabels(state, labels)
		if err != nil {
			t.Fatalf("ListIssuesWithLabels(%s, %v): %v", state, labels, err)
		}
		var got []forge.Issue
		for _, iss := range issues {
			if slices.Contains(ours, iss.Number) {
				got = append(got, iss)
			}
		}
		return got
	}
	sorted := func(s []string) []string { return slices.Sorted(slices.Values(s)) }

	t.Run("OpenWithBody", func(t *testing.T) {
		got := list(t, forge.IssueOpen, find)
		if want := []string{both, mid, oldest}; !slices.Equal(sorted(numbers(got)), sorted(want)) {
			t.Fatalf("open %q = %v, want %v in any order", find, numbers(got), want)
		}
		for _, iss := range got {
			if want := "body " + iss.Number; iss.Body != want {
				t.Errorf("issue %s Body = %q, want %q", iss.Number, iss.Body, want)
			}
		}
	})

	t.Run("AnyLabelOnceEach", func(t *testing.T) {
		got := numbers(list(t, forge.IssueOpen, find, other))
		if want := []string{both, otherOnly, mid, oldest}; !slices.Equal(sorted(got), sorted(want)) {
			t.Fatalf("open %q = %v, want %v in any order", []string{find, other}, got, want)
		}
	})

	t.Run("NewestFirst", func(t *testing.T) {
		skipKnownGap(t, h, "LabeledBacklog/NewestFirst")
		got := numbers(list(t, forge.IssueOpen, find, other))
		if want := []string{both, otherOnly, mid, oldest}; !slices.Equal(got, want) {
			t.Fatalf("open %q = %v, want %v", []string{find, other}, got, want)
		}
	})

	t.Run("Closed", func(t *testing.T) {
		if !seededClosed {
			t.Skipf("harness SeedIssue does not honour Issue.State (Issue(%s).State = %q)", closed, seeded.State)
		}
		if got, want := numbers(list(t, forge.IssueClosed, find)), []string{closed}; !slices.Equal(got, want) {
			t.Fatalf("closed %q = %v, want %v", find, got, want)
		}
		if got := numbers(list(t, forge.IssueOpen, find)); slices.Contains(got, closed) {
			t.Fatalf("open %q = %v, includes closed issue %s", find, got, closed)
		}
	})

	t.Run("NoLabels", func(t *testing.T) {
		if got := list(t, forge.IssueOpen); len(got) != 0 {
			t.Fatalf("open with no labels = %v, want none", numbers(got))
		}
	})
}
