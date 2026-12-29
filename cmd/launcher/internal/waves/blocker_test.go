package waves

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/testutil"
)

// concurrencyTrackingFake wraps forge.Fake's NativeDepsOf, the first read
// forge.DepsOf makes, with an in-flight counter and a short sleep so a test
// can see whether NewReadiness's DepsOf calls overlap. A sequential caller
// never pushes inFlight above 1; a concurrent one does regardless of
// GOMAXPROCS, because the sleep yields the OS thread rather than spinning.
type concurrencyTrackingFake struct {
	*forge.Fake
	mu          sync.Mutex
	inFlight    int
	maxInFlight int
}

func (f *concurrencyTrackingFake) NativeDepsOf(num string) ([]string, error) {
	f.mu.Lock()
	f.inFlight++
	if f.inFlight > f.maxInFlight {
		f.maxInFlight = f.inFlight
	}
	f.mu.Unlock()

	time.Sleep(20 * time.Millisecond)

	f.mu.Lock()
	f.inFlight--
	f.mu.Unlock()

	return f.Fake.NativeDepsOf(num)
}

// TestNewReadiness_DepsOfCallsOverlap guards issue #1745: NewReadiness must fan
// its per-issue DepsOf calls out concurrently, not one at a time. A sequential
// loop never observes more than one in-flight call.
func TestNewReadiness_DepsOfCallsOverlap(t *testing.T) {
	fc := &concurrencyTrackingFake{Fake: forge.NewFake()}
	fc.SetIssue(forge.Issue{Number: "1", Body: ""})
	fc.SetIssue(forge.Issue{Number: "2", Body: ""})
	fc.SetIssue(forge.Issue{Number: "3", Body: ""})

	issues := []Issue{{Number: "1"}, {Number: "2"}, {Number: "3"}}
	if _, err := NewReadiness(fc, issues); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	if fc.maxInFlight <= 1 {
		t.Errorf("maxInFlight = %d, want > 1 (DepsOf calls must overlap)", fc.maxInFlight)
	}
}

// TestNewReadiness_DepsOfConcurrencyBounded guards issue #1745's other half: the
// fan-out must not spawn one unbounded goroutine per issue. With more issues
// than depsOfConcurrency, maxInFlight must never exceed the cap.
func TestNewReadiness_DepsOfConcurrencyBounded(t *testing.T) {
	fc := &concurrencyTrackingFake{Fake: forge.NewFake()}
	issues := make([]Issue, depsOfConcurrency*3)
	for i := range issues {
		num := fmt.Sprintf("%d", i+1)
		fc.SetIssue(forge.Issue{Number: num, Body: ""})
		issues[i] = Issue{Number: num}
	}

	if _, err := NewReadiness(fc, issues); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	if fc.maxInFlight > depsOfConcurrency {
		t.Errorf("maxInFlight = %d, want <= %d (bounded concurrency)", fc.maxInFlight, depsOfConcurrency)
	}
}

func TestNewReadiness_MultipleIssuesWithBlockers(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "1", Body: "## Blocked by\n- #2\n- #3"})
	fc.SetIssue(forge.Issue{Number: "2", Body: "## Blocked by\n- #3"})
	fc.SetIssue(forge.Issue{Number: "3", Body: ""})

	issues := []Issue{{Number: "1"}, {Number: "2"}, {Number: "3"}}
	got, err := NewReadiness(fc, issues)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	want := map[string][]string{
		"1": {"2", "3"},
		"2": {"3"},
	}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("got %v, want %v", got.Edges, want)
	}
}

func TestNewReadiness_NoBlockersOmitted(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "1", Body: "## Blocked by\n- #2"})
	fc.SetIssue(forge.Issue{Number: "2", Body: ""})

	issues := []Issue{{Number: "1"}, {Number: "2"}}
	got, err := NewReadiness(fc, issues)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if _, ok := got.Edges["2"]; ok {
		t.Errorf("issue 2 has no blockers, expected no map key, got %v", got.Edges["2"])
	}
	want := map[string][]string{"1": {"2"}}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("got %v, want %v", got.Edges, want)
	}
}

func TestNewReadiness_DepsOfErrorNonFatal(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "1", Body: "## Blocked by\n- #2"})
	// Issue "2" is deliberately not registered, so DepsOf("2") errors.
	fc.SetIssue(forge.Issue{Number: "3", Body: "## Blocked by\n- #1"})

	issues := []Issue{{Number: "1"}, {Number: "2"}, {Number: "3"}}
	got, err := NewReadiness(fc, issues)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	want := map[string][]string{
		"1": {"2"},
		"3": {"1"},
	}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("got %v, want %v", got.Edges, want)
	}
	if !got.Failed["2"] {
		t.Errorf("failed = %v, want it to name issue 2 (its DepsOf call errored)", got.Failed)
	}
}

// TestNewReadiness_MixedNativeAndBodySources verifies NewReadiness tags each
// blocker ref with the source DepsOf resolved it from. A native-relationship
// blocker and a body-parsed one must not collapse into the same source, or
// mixed-batch preview, skip and marker annotations cannot tell them apart.
func TestNewReadiness_MixedNativeAndBodySources(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "1", Body: ""})
	fc.SetIssue(forge.Issue{Number: "2", Body: "## Blocked by\n- #3"})
	fc.SetIssue(forge.Issue{Number: "3", Body: ""})
	fc.NativeDeps = map[string][]string{"1": {"3"}}

	issues := []Issue{{Number: "1"}, {Number: "2"}, {Number: "3"}}
	result, err := NewReadiness(fc, issues)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if got := result.Sources["1"]["3"]; got != forge.DepSourceNative {
		t.Errorf("issue 1's blocker 3 source = %v, want native", got)
	}
	if got := result.Sources["2"]["3"]; got != forge.DepSourceBody {
		t.Errorf("issue 2's blocker 3 source = %v, want body", got)
	}
}

// A body the listing already returned stands in for the per-issue read; an
// issue listed without one still reads the tracker.
func TestNewReadiness_ListedBodySkipsIssueRead(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "1", Body: "## Blocked by\n- #3"})
	fc.SetIssue(forge.Issue{Number: "2", Body: "## Blocked by\n- #3"})

	result, err := NewReadiness(fc, []Issue{{Number: "1", Body: "## Blocked by\n- #3"}, {Number: "2"}})
	if err != nil {
		t.Fatalf("NewReadiness: %v", err)
	}
	for _, num := range []string{"1", "2"} {
		if !reflect.DeepEqual(result.Edges[num], []string{"3"}) {
			t.Errorf("edges[%s] = %v, want [3]", num, result.Edges[num])
		}
	}
	if !reflect.DeepEqual(fc.IssueCalls, []string{"2"}) {
		t.Errorf("IssueCalls = %v, want only the issue listed without a body", fc.IssueCalls)
	}
}

// captureStdout returns what fn printed. It restores os.Stdout on cleanup so a
// panic inside fn cannot strand the rest of the package writing to a closed
// pipe.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	orig := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = orig })

	fn()

	if err := w.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	return string(captured)
}

// TestReadinessStatus_LocalTracker_HoldsAndReportsUnfetchableBlocker drives the
// body-parsed blocker path end to end through a real LocalTracker, not a
// forge.Fake stub, so a blocker slug that fails LocalTracker's path-containment
// guard (issue #3075) is hit the way a live dispatch hits it: it must come back
// unready, not silently satisfied, and the failure must show on stdout.
func TestReadinessStatus_LocalTracker_HoldsAndReportsUnfetchableBlocker(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "issues")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	const traversal = "../../x"
	lt := local.NewLocalTracker(dir, forge.DispatchLabels{Dispatchable: "ready-for-agent"})
	ref, err := lt.PostIssue("depends-on-traversal", "## Blocked by\n\n- "+traversal+"\n", nil)
	if err != nil {
		t.Fatalf("PostIssue: %v", err)
	}
	num := strings.TrimPrefix(ref.URL, forge.LocalIssueURLScheme+":")

	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	deps, err := forge.DepsOf(lt, num)
	if err != nil {
		t.Fatalf("DepsOf: %v", err)
	}
	edges := map[string][]string{num: {deps[0].ID}}

	var ready bool
	var unready []string
	captured := captureStdout(t, func() {
		ready, _, unready = (Readiness{Edges: edges}).Status(c, lt, capsFor(lt, nil), num)
	})

	if ready {
		t.Error("Readiness.Status: want ready=false for a traversal blocker slug, got true")
	}
	if !reflect.DeepEqual(unready, []string{traversal}) {
		t.Errorf("Readiness.Status: want unready=[%s], got %v", traversal, unready)
	}
	if !strings.Contains(captured, traversal) {
		t.Errorf("stdout must name the unreadable blocker %q, got: %s", traversal, captured)
	}
}

// assertCycleMember fails t unless node is one of members, the cycle's nodes.
func assertCycleMember(t *testing.T, node string, members ...string) {
	t.Helper()
	if !slices.Contains(members, node) {
		t.Errorf("returned node %q is not on the cycle %v", node, members)
	}
}

func TestDetectCycle_Empty(t *testing.T) {
	_, hasCycle := detectCycle(map[string][]string{}, []string{})
	if hasCycle {
		t.Error("expected no cycle in empty graph")
	}
}

func TestDetectCycle_NoCycle_Linear(t *testing.T) {
	edges := map[string][]string{
		"1": {"2"},
		"2": {"3"},
	}
	node, hasCycle := detectCycle(edges, []string{"1", "2", "3"})
	if hasCycle {
		t.Errorf("expected no cycle, got cycle member %s", node)
	}
}

func TestDetectCycle_NoCycle_Parallel(t *testing.T) {
	edges := map[string][]string{
		"1": {"3"},
		"2": {"3"},
	}
	node, hasCycle := detectCycle(edges, []string{"1", "2", "3"})
	if hasCycle {
		t.Errorf("expected no cycle, got cycle member %s", node)
	}
}

func TestDetectCycle_DirectCycle(t *testing.T) {
	edges := map[string][]string{
		"1": {"2"},
		"2": {"1"},
	}
	node, hasCycle := detectCycle(edges, []string{"1", "2"})
	if !hasCycle {
		t.Fatal("expected cycle, got none")
	}
	assertCycleMember(t, node, "1", "2")
}

func TestDetectCycle_TransitiveCycle(t *testing.T) {
	edges := map[string][]string{
		"1": {"2"},
		"2": {"3"},
		"3": {"1"},
	}
	node, hasCycle := detectCycle(edges, []string{"1", "2", "3"})
	if !hasCycle {
		t.Fatal("expected cycle, got none")
	}
	assertCycleMember(t, node, "1", "2", "3")
}

// TestDetectCycle_ReturnsCycleMemberNotDownstream guards #6097: a node
// downstream of a cycle keeps residual indegree after Kahn's pass but is not
// itself on the cycle; detectCycle must name a true member.
func TestDetectCycle_ReturnsCycleMemberNotDownstream(t *testing.T) {
	cases := []struct {
		name  string
		edges map[string][]string
		nums  []string
	}{
		{
			name: "one hop",
			edges: map[string][]string{
				"A": {"B"},
				"B": {"A"},
				"C": {"A"},
			},
			nums: []string{"C", "A", "B"},
		},
		{
			name: "two hops",
			edges: map[string][]string{
				"A": {"B"},
				"B": {"A"},
				"C": {"A"},
				"D": {"C"},
			},
			nums: []string{"D", "C", "A", "B"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node, hasCycle := detectCycle(tc.edges, tc.nums)
			if !hasCycle {
				t.Fatal("expected cycle, got none")
			}
			assertCycleMember(t, node, "A", "B")
		})
	}
}

// TestDetectCycle_DuplicateNumsNoCycle: duplicate entries in nums can leave
// Kahn's drained count short of len(nums) with no residual node, which must not
// read as a cycle.
func TestDetectCycle_DuplicateNumsNoCycle(t *testing.T) {
	edges := map[string][]string{"2": {"1"}}
	for _, nums := range [][]string{{"2", "1", "1"}, {"1", "2", "2"}} {
		node, hasCycle := detectCycle(edges, nums)
		if hasCycle {
			t.Errorf("nums %v: expected no cycle, got cycle member %q", nums, node)
		}
	}
}

func TestDetectCycle_ExternalBlockerIgnored(t *testing.T) {
	edges := map[string][]string{
		"1": {"99"},
	}
	node, hasCycle := detectCycle(edges, []string{"1"})
	if hasCycle {
		t.Errorf("expected no cycle (external blockers ignored in batch), got cycle member %s", node)
	}
}

func TestUnreadyBlockers_Pending(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN"})
	edges := map[string][]string{"10": {"11"}}
	got := unreadyBlockers(fc, capsFor(fc, fc), "agent/issue-", "10", edges, nil)
	if !reflect.DeepEqual(got, []string{"11"}) {
		t.Errorf("expected [11], got %v", got)
	}
}

func TestUnreadyBlockers_MergedAndClosedAreReady(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN"})
	fc.SetPR("agent/issue-11", forge.PR{URL: "https://github.com/owner/repo/pull/11"})
	fc.SetPRState("https://github.com/owner/repo/pull/11", "MERGED")
	fc.SetIssue(forge.Issue{Number: "12", State: "CLOSED"})
	edges := map[string][]string{"10": {"11", "12"}}
	if got := unreadyBlockers(fc, capsFor(fc, fc), "agent/issue-", "10", edges, nil); len(got) != 0 {
		t.Errorf("expected no unready blockers, got %v", got)
	}
}

func TestUnreadyBlockers_Mixed(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN"})
	fc.SetPR("agent/issue-11", forge.PR{URL: "https://github.com/owner/repo/pull/11"})
	fc.SetPRState("https://github.com/owner/repo/pull/11", "MERGED")
	fc.SetIssue(forge.Issue{Number: "12", State: "OPEN"})
	edges := map[string][]string{"10": {"11", "12"}}
	if got := unreadyBlockers(fc, capsFor(fc, fc), "agent/issue-", "10", edges, nil); !reflect.DeepEqual(got, []string{"12"}) {
		t.Errorf("expected [12], got %v", got)
	}
}

func TestReadinessReady_MergedPR(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN"})
	fc.SetPR("agent/issue-99", forge.PR{URL: "https://github.com/owner/repo/pull/99"})
	fc.SetPRState("https://github.com/owner/repo/pull/99", forge.PRMerged)

	if !(Readiness{}).Ready(fc, capsFor(fc, fc), "agent/issue-", "99", forge.SeedScope{}) {
		t.Error("Readiness.Ready: want true for merged PR, got false")
	}
}

func TestReadinessReady_OpenPRWithCompleteLabel(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Labels: []string{testCompleteLabel}})
	fc.SetPR("agent/issue-99", forge.PR{URL: "https://github.com/owner/repo/pull/99"})
	// SetPR without a SetPRState override leaves the PR state OPEN.

	if (Readiness{}).Ready(fc, capsFor(fc, fc), "agent/issue-", "99", forge.SeedScope{}) {
		t.Error("Readiness.Ready: want false for open PR with agent-complete label, got true")
	}
}

// A blocker in another route is read by key, so the route never hides it. With
// no PR visible from this forge only its issue closing satisfies the
// dependent; agent-complete on the open issue is not a readiness signal.
func TestReadinessReady_CrossRouteBlockerWaitsUntilIssueCloses(t *testing.T) {
	fc := forge.NewFake()
	fc.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: "orders-api"}}
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Labels: []string{"billing", testCompleteLabel}})
	ready := func() bool {
		var ok bool
		testutil.CaptureStdout(t, func() {
			ok = (Readiness{}).Ready(fc, capsFor(fc, fc), "agent/issue-", "99", forge.SeedScope{})
		})
		return ok
	}
	if ready() {
		t.Error("Readiness.Ready: want false for an open cross-route blocker wearing agent-complete, got true")
	}
	fc.SetIssue(forge.Issue{Number: "99", State: "CLOSED", Labels: []string{"billing", testCompleteLabel}})
	if !ready() {
		t.Error("Readiness.Ready: want true once the cross-route blocker's issue closes, got false")
	}
}

func TestReadinessReady_ClosedIssueFallback(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "99", State: "CLOSED"})
	// No PR registered: this is human-handled work absorbed outside spindrift.

	var ready bool
	out := testutil.CaptureStdout(t, func() {
		ready = (Readiness{}).Ready(fc, capsFor(fc, fc), "agent/issue-", "99", forge.SeedScope{})
	})
	if !ready {
		t.Error("Readiness.Ready: want true for closed issue with no PR, got false")
	}
	if !strings.Contains(out, "blocker #99 is closed (no discoverable PR); treating as satisfied") {
		t.Errorf("output must explain the closed-blocker fallback; got:\n%s", out)
	}
}

// TestReadinessReady_ClosedPRDefersToIssueState guards #4893: a PR closed
// unmerged settles nothing, so readiness falls through to the issue's state
// (a human absorbing the work and closing the issue still satisfies the blocker).
func TestReadinessReady_ClosedPRDefersToIssueState(t *testing.T) {
	const prURL = "https://github.com/owner/repo/pull/99"
	setup := func(issueState forge.IssueState) *forge.Fake {
		fc := forge.NewFake()
		fc.SetIssue(forge.Issue{Number: "99", State: issueState})
		fc.SetPR("agent/issue-99", forge.PR{URL: prURL})
		fc.SetPRState(prURL, forge.PRClosed)
		return fc
	}

	t.Run("closed issue is satisfied", func(t *testing.T) {
		fc := setup(forge.IssueClosed)
		var ready bool
		out := testutil.CaptureStdout(t, func() {
			ready = (Readiness{}).Ready(fc, capsFor(fc, fc), "agent/issue-", "99", forge.SeedScope{})
		})
		if !ready {
			t.Error("Readiness.Ready: want true for closed PR + closed issue, got false")
		}
		if !strings.Contains(out, "blocker #99 is closed (agent PR closed unmerged); treating as satisfied") {
			t.Errorf("output must name the closed-unmerged PR; got:\n%s", out)
		}
	})

	t.Run("open issue is held", func(t *testing.T) {
		fc := setup(forge.IssueOpen)
		if (Readiness{}).Ready(fc, capsFor(fc, fc), "agent/issue-", "99", forge.SeedScope{}) {
			t.Error("Readiness.Ready: want false for closed PR + open issue, got true")
		}
		if len(fc.IssueCalls) != 1 {
			t.Errorf("IssueCalls = %v, want exactly 1 (closed PR must fall through to the issue)", fc.IssueCalls)
		}
	})
}

// TestReadinessStatus_ClosedPRClosedIssueFetchesOnce guards #4893 and #1098: the
// closed-PR fall-through already fetched the issue, so blockerStatus must reuse it.
func TestReadinessStatus_ClosedPRClosedIssueFetchesOnce(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: forge.IssueClosed})
	fc.SetPR("agent/issue-11", forge.PR{URL: "https://github.com/owner/repo/pull/11"})
	fc.SetPRState("https://github.com/owner/repo/pull/11", forge.PRClosed)
	edges := map[string][]string{"10": {"11"}}

	_, _, unready := (Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")

	if len(unready) != 0 {
		t.Errorf("Readiness.Status: want unready=[], got %v", unready)
	}
	if len(fc.IssueCalls) != 1 {
		t.Errorf("IssueCalls = %v, want exactly 1", fc.IssueCalls)
	}
}

func TestReadinessReady_LocalLandingVerifiedMerged(t *testing.T) {
	fc := forge.NewFake()
	landing := "agent/issue-99@abc123"
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "dependent-parent", true, nil)
	scope := forge.NewSeedScope("dependent-parent", "integration/dependent-parent")

	if !(Readiness{}).Ready(fc, capsFor(fc, fc.AsLocal()), "agent/issue-", "99", scope) {
		t.Error("Readiness.Ready: want true for blocker whose landing is contained, got false")
	}
}

func TestReadinessReady_LocalLandingNotYetMerged(t *testing.T) {
	fc := forge.NewFake()
	landing := "agent/issue-99@abc123"
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "dependent-parent", false, nil)
	scope := forge.NewSeedScope("dependent-parent", "integration/dependent-parent")

	if (Readiness{}).Ready(fc, capsFor(fc, fc.AsLocal()), "agent/issue-", "99", scope) {
		t.Error("Readiness.Ready: want false for blocker whose landing is not yet contained, got true")
	}
}

func TestReadinessReady_LocalLandingBranchRefStaysHeld(t *testing.T) {
	fc := forge.NewFake()
	// A raw, pre-merge branch ref (no "@sha") is settle's LandingBranchRef
	// shape, not yet upgraded to the containment-checkable IntegrationRef form,
	// so it must never reach LandingContained and must stay held.
	landing := "agent/issue-99"
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Landing: landing})
	branchLanding := forge.Landing{Kind: forge.LandingBranchRef, Branch: landing}
	fc.SetLandingContained(branchLanding.String(), "dependent-parent", true, nil)
	scope := forge.NewSeedScope("dependent-parent", "integration/dependent-parent")

	if (Readiness{}).Ready(fc, capsFor(fc, fc.AsLocal()), "agent/issue-", "99", scope) {
		t.Error("Readiness.Ready: want false for unmerged LandingBranchRef, got true")
	}
}

func TestReadinessReady_OpenIssueFallback(t *testing.T) {
	fc := forge.NewFake()
	// No PR registered, so it falls back to it.Issue(ref), which returns a
	// still-open issue that must keep blocking.
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN"})

	if (Readiness{}).Ready(fc, capsFor(fc, fc), "agent/issue-", "99", forge.SeedScope{}) {
		t.Error("Readiness.Ready: want false for open issue fallback, got true")
	}
}

// TestReadinessStatus_ClosedAndFailed: a satisfied blocker never holds a
// dependent, whatever its labels (#4911), so a closed blocker still wearing the
// Failed label must not surface in failed.
func TestReadinessStatus_ClosedAndFailed(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "CLOSED", Labels: []string{c.FailedLabel}})
	edges := map[string][]string{"10": {"11"}}

	ready, failed, unready := (Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")
	if !ready {
		t.Error("Readiness.Status: want ready=true for closed+failed blocker, got false")
	}
	if len(failed) != 0 {
		t.Errorf("Readiness.Status: want failed=[] for closed+failed blocker, got %v", failed)
	}
	if len(unready) != 0 {
		t.Errorf("Readiness.Status: want unready=[] for closed+failed blocker, got %v", unready)
	}
}

// TestReadinessStatus_OpenAndFailed: an unready blocker wearing the Failed
// label lands in both failed (Reason) and unready (BlockedBy); View, not
// Status, dedups the two on the row (#755).
func TestReadinessStatus_OpenAndFailed(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN", Labels: []string{c.FailedLabel}})
	edges := map[string][]string{"10": {"11"}}

	ready, failed, unready := (Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")
	if ready {
		t.Error("Readiness.Status: want ready=false for open+failed blocker, got true")
	}
	if !reflect.DeepEqual(failed, []string{"11"}) {
		t.Errorf("Readiness.Status: want failed=[11], got %v", failed)
	}
	if !reflect.DeepEqual(unready, []string{"11"}) {
		t.Errorf("Readiness.Status: want unready=[11], got %v", unready)
	}
	if len(fc.IssueCalls) != 1 {
		t.Errorf("IssueCalls = %v, want exactly 1", fc.IssueCalls)
	}
}

// TestReadinessStatus_ClosedPRClosedIssueFailedLabelIsReady guards #4893 and
// #4911: an agent PR closed unmerged with its issue CLOSED is satisfied even
// when the issue still wears the Failed label, and costs one fetch.
func TestReadinessStatus_ClosedPRClosedIssueFailedLabelIsReady(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "CLOSED", Labels: []string{c.FailedLabel}})
	fc.SetPR("agent/issue-11", forge.PR{URL: "https://github.com/owner/repo/pull/11"})
	fc.SetPRState("https://github.com/owner/repo/pull/11", forge.PRClosed)
	edges := map[string][]string{"10": {"11"}}

	ready, failed, unready := (Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")

	if !ready || len(failed) != 0 || len(unready) != 0 {
		t.Errorf("Readiness.Status: want ready with no failed/unready, got ready=%v failed=%v unready=%v", ready, failed, unready)
	}
	if len(fc.IssueCalls) != 1 {
		t.Errorf("IssueCalls = %v, want exactly 1", fc.IssueCalls)
	}
}

// TestReadinessStatus_OneIssueFetchPerBlocker guards the double fetch #1098
// found: unreadyBlockers' Ready call and the FailedLabel loop each called
// it.Issue(dep) for the same blocker. No PR is registered here, so Ready falls
// through to it.Issue, the path where the duplicate always fired.
func TestReadinessStatus_OneIssueFetchPerBlocker(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN"})
	edges := map[string][]string{"10": {"11"}}

	(Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")

	if len(fc.IssueCalls) != 1 {
		t.Errorf("IssueCalls = %v, want exactly 1 (no duplicate fetch)", fc.IssueCalls)
	}
}

// TestReadinessStatus_MergedPRIgnoresFailedLabel: a merged PR settles readiness
// without any issue fetch, and a stale Failed label on the issue cannot hold the
// dependent (#4911).
func TestReadinessStatus_MergedPRIgnoresFailedLabel(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN", Labels: []string{c.FailedLabel}})
	fc.SetPR("agent/issue-11", forge.PR{URL: "https://github.com/owner/repo/pull/11"})
	fc.SetPRState("https://github.com/owner/repo/pull/11", forge.PRMerged)
	edges := map[string][]string{"10": {"11"}}

	ready, failed, unready := (Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")

	if !ready || len(failed) != 0 || len(unready) != 0 {
		t.Errorf("Readiness.Status: want ready with no failed/unready, got ready=%v failed=%v unready=%v", ready, failed, unready)
	}
	if len(fc.IssueCalls) != 0 {
		t.Errorf("IssueCalls = %v, want none (merged PR needs no fetch)", fc.IssueCalls)
	}
}

// TestReadinessStatus_OpenPRFailedLabelFetchesOnce covers blockerStatus's
// fi == nil branch: an open PR holds the blocker without blockerReady calling
// it.Issue, so the FailedLabel fetch is the only call.
func TestReadinessStatus_OpenPRFailedLabelFetchesOnce(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN", Labels: []string{c.FailedLabel}})
	fc.SetPR("agent/issue-11", forge.PR{URL: "https://github.com/owner/repo/pull/11"})
	fc.SetPRState("https://github.com/owner/repo/pull/11", forge.PROpen)
	edges := map[string][]string{"10": {"11"}}

	ready, failed, unready := (Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")

	if ready {
		t.Error("Readiness.Status: want ready=false for open PR, got true")
	}
	if !reflect.DeepEqual(failed, []string{"11"}) || !reflect.DeepEqual(unready, []string{"11"}) {
		t.Errorf("Readiness.Status: want failed=[11] unready=[11], got failed=%v unready=%v", failed, unready)
	}
	if len(fc.IssueCalls) != 1 {
		t.Errorf("IssueCalls = %v, want exactly 1", fc.IssueCalls)
	}
}

// TestReadinessStatus_OpenPullRequestBlockerFetchesOnce: a blocker ref naming
// an open pull request holds the dependent after the one failed tracker.issue
// read; blockerStatus must not re-read it, and says what holds it.
func TestReadinessStatus_OpenPullRequestBlockerFetchesOnce(t *testing.T) {
	c := baseConfig()
	fc := forge.NewFake()
	fc.PullRequests = map[string]forge.PRState{"99": forge.PROpen}
	edges := map[string][]string{"10": {"99"}}

	var ready bool
	var failed, unready []string
	out := captureStdout(t, func() {
		ready, failed, unready = (Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")
	})

	if ready || len(failed) != 0 || !reflect.DeepEqual(unready, []string{"99"}) {
		t.Errorf("Status = ready=%v failed=%v unready=%v, want unready=[99] and no failed", ready, failed, unready)
	}
	if len(fc.IssueCalls) != 1 {
		t.Errorf("IssueCalls = %v, want exactly 1", fc.IssueCalls)
	}
	if strings.Contains(out, "could not be fetched") {
		t.Errorf("output reports a fetch failure for a pull request blocker: %q", out)
	}
	if !strings.Contains(out, "blocker #99 is an open PR; holding") {
		t.Errorf("output = %q, want the open-PR reason", out)
	}
}

// TestReadinessStatus_MultipleBlockersAtMostOneFetchEach extends the one-fetch
// invariant across a mixed set of blockers (push-only-style fall-through and
// merged PR) so the dedup holds per dep, not just for a single blocker.
func TestReadinessStatus_MultipleBlockersAtMostOneFetchEach(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "11", State: "OPEN"})
	fc.SetIssue(forge.Issue{Number: "12", State: "CLOSED"})
	fc.SetPR("agent/issue-12", forge.PR{URL: "https://github.com/owner/repo/pull/12"})
	fc.SetPRState("https://github.com/owner/repo/pull/12", forge.PRMerged)
	edges := map[string][]string{"10": {"11", "12"}}

	(Readiness{Edges: edges}).Status(c, fc, capsFor(fc, fc), "10")

	// #12's merged PR settles readiness with no fetch; #11 is fetched once.
	if len(fc.IssueCalls) != 1 {
		t.Errorf("IssueCalls = %v, want exactly 1 (at most one per blocker)", fc.IssueCalls)
	}
}

// TestBlockerStatus_SeedBranchGate_NotContainedOnDependentParentHolds guards the
// #2130 dependent seed-branch gate: a blocker whose landing has not reached the
// dependent's own integration/<parent> seed branch stays unready even though the
// blocker issue is still open. The gate must check the dependent's own seed
// branch, not the blocker's.
func TestBlockerStatus_SeedBranchGate_NotContainedOnDependentParentHolds(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	landing := "integration/999@shaXYZ"
	fc.SetIssue(forge.Issue{Number: "12", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "dependent-parent", false, nil)
	cf := fc.AsLocal()
	cfg := c
	cfg.SeedScopeOf = func(string) forge.SeedScope {
		return forge.NewSeedScope("dependent-parent", "integration/dependent-parent")
	}
	edges := map[string][]string{"10": {"12"}}

	ready, _, unready := (Readiness{Edges: edges}).Status(cfg, fc, capsFor(fc, cf), "10")

	if ready {
		t.Error("Status: want ready=false when blocker's landing has not reached the dependent's seed branch, got true")
	}
	if !reflect.DeepEqual(unready, []string{"12"}) {
		t.Errorf("Status: want unready=[12], got %v", unready)
	}
	// The blocker issue is still open with no PR, so the seed-branch containment
	// check, not a closed or merged fallback, must be what held it.
	found := false
	for _, n := range fc.IssueCalls {
		if n == "12" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected blocker #12 to be fetched at least once, got %v", fc.IssueCalls)
	}
}

// TestBlockerStatus_SeedBranchGate_ContainmentErrorHolds verifies that when the
// local Code Forge's LandingContained call errors (a git merge-base failure,
// say), the dependent stays unready rather than treating the blocker as
// satisfied.
func TestBlockerStatus_SeedBranchGate_ContainmentErrorHolds(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	landing := "integration/999@shaXYZ"
	fc.SetIssue(forge.Issue{Number: "12", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "dependent-parent", false, errors.New("git merge-base exploded"))
	cf := fc.AsLocal()
	cfg := c
	cfg.SeedScopeOf = func(string) forge.SeedScope {
		return forge.NewSeedScope("dependent-parent", "integration/dependent-parent")
	}
	edges := map[string][]string{"10": {"12"}}

	ready, _, unready := (Readiness{Edges: edges}).Status(cfg, fc, capsFor(fc, cf), "10")

	if ready {
		t.Error("Status: want ready=false when the seed-branch containment check errors, got true")
	}
	if !reflect.DeepEqual(unready, []string{"12"}) {
		t.Errorf("Status: want unready=[12], got %v", unready)
	}
}

// TestBlockerStatus_SeedBranchGate_ContainedOnDependentParentReady verifies the
// gate satisfies a blocker whose landing HAS reached the dependent's own
// integration/<parent> seed branch.
func TestBlockerStatus_SeedBranchGate_ContainedOnDependentParentReady(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	landing := "integration/999@shaXYZ"
	fc.SetIssue(forge.Issue{Number: "12", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "dependent-parent", true, nil)
	cf := fc.AsLocal()
	cfg := c
	cfg.SeedScopeOf = func(string) forge.SeedScope {
		return forge.NewSeedScope("dependent-parent", "integration/dependent-parent")
	}
	edges := map[string][]string{"10": {"12"}}

	ready, _, unready := (Readiness{Edges: edges}).Status(cfg, fc, capsFor(fc, cf), "10")

	if !ready {
		t.Error("Status: want ready=true when blocker's landing is contained in the dependent's seed branch, got false")
	}
	if len(unready) != 0 {
		t.Errorf("Status: want unready=[], got %v", unready)
	}
}

// TestBlockerStatus_SeedBranchGate_ClosedBlockerReadyRegardlessOfContainment
// verifies a closed blocker still satisfies the gate regardless of seed-branch
// containment: the IssueClosed fallback runs before the containment check, and
// the containment check must not short-circuit it.
func TestBlockerStatus_SeedBranchGate_ClosedBlockerReadyRegardlessOfContainment(t *testing.T) {
	c := baseConfig()
	c.BranchPrefix = "agent/issue-"
	fc := forge.NewFake()
	landing := "integration/999@shaXYZ"
	fc.SetIssue(forge.Issue{Number: "12", State: "CLOSED", Landing: landing})
	fc.SetLandingContained(landing, "dependent-parent", false, nil)
	cf := fc.AsLocal()
	cfg := c
	cfg.SeedScopeOf = func(string) forge.SeedScope {
		return forge.NewSeedScope("dependent-parent", "integration/dependent-parent")
	}
	edges := map[string][]string{"10": {"12"}}

	ready, _, unready := (Readiness{Edges: edges}).Status(cfg, fc, capsFor(fc, cf), "10")

	if !ready {
		t.Error("Status: want ready=true for a closed blocker regardless of seed-branch containment, got false")
	}
	if len(unready) != 0 {
		t.Errorf("Status: want unready=[], got %v", unready)
	}
}

// TestReadinessReady_SeedBranchGate_EmptySeedScopeNeverChecksContainment
// verifies a zero SeedScope (nil SeedScopeOf) skips the containment check
// entirely, since issue #2151 dropped the pre-#2130 no-scope self-verification
// fallback. An open IntegrationRef-landed blocker stays unready even when
// LandingContained is scripted true, because blockerReady never calls it.
func TestReadinessReady_SeedBranchGate_EmptySeedScopeNeverChecksContainment(t *testing.T) {
	fc := forge.NewFake()
	landing := "agent/issue-99@abc123"
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Landing: landing})
	fc.SetLandingContained(landing, "", true, nil)

	if (Readiness{}).Ready(fc, capsFor(fc, fc.AsLocal()), "agent/issue-", "99", forge.SeedScope{}) {
		t.Error("Ready: want false for an open IntegrationRef-landed blocker with an empty SeedScope, got true")
	}
}

// The PR lookup names the branch from the branchPrefix argument, not from the
// Code Forge's own naming: the fake's BranchPrefix stays empty here.
func TestReadinessReady_NamesBranchFromPrefix(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "99", State: "OPEN"})
	fc.SetPR("custom/99", forge.PR{URL: "https://github.com/owner/repo/pull/99"})
	fc.SetPRState("https://github.com/owner/repo/pull/99", forge.PRMerged)

	if !(Readiness{}).Ready(fc, capsFor(fc, fc), "custom/", "99", forge.SeedScope{}) {
		t.Error("Readiness.Ready: want true for a merged PR on the prefix-named branch")
	}
	if (Readiness{}).Ready(fc, capsFor(fc, fc), "other/", "99", forge.SeedScope{}) {
		t.Error("Readiness.Ready: a different prefix must not find the PR")
	}
}

// TestReadinessStatus_ForeignBlocker: a cross-repo blocker resolves closed-only
// through ForeignIssueReader. The agent PR a local blocker would be judged by
// is seeded merged under the foreign ref's would-be branch, so a held case
// proves the PR path is skipped, and an unreadable ref holds, never satisfies.
func TestReadinessStatus_ForeignBlocker(t *testing.T) {
	const dep = "acme/lib#7"
	cases := []struct {
		name       string
		foreign    *forge.Issue
		foreignErr error
		noReader   bool
		wantReady  bool
		wantNotice string
	}{
		{name: "closed", foreign: &forge.Issue{State: forge.IssueClosed}, wantReady: true, wantNotice: "blocker acme/lib#7 is closed"},
		{name: "merged holds: closed-only", foreign: &forge.Issue{State: forge.IssueState("MERGED")}},
		{name: "open holds despite merged agent PR", foreign: &forge.Issue{State: forge.IssueOpen}, wantNotice: ""},
		{name: "open with the failed label is not a failed blocker", foreign: &forge.Issue{State: forge.IssueOpen, Labels: []string{"agent-failed"}}},
		{name: "read error holds", foreignErr: errors.New("boom"), wantNotice: "unresolvable blocker acme/lib#7: boom; holding"},
		{name: "no ForeignIssueReader holds", noReader: true, wantNotice: "unresolvable blocker acme/lib#7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := forge.NewFake()
			fc.SetPR(forge.AgentBranchName("agent/issue-", dep), forge.PR{URL: "https://github.com/acme/lib/pull/7"})
			fc.SetPRState("https://github.com/acme/lib/pull/7", forge.PRMerged)
			fc.Foreign = map[string]forge.Issue{}
			if tc.foreign != nil {
				fc.Foreign[dep] = *tc.foreign
			}
			if tc.foreignErr != nil {
				fc.ForeignErr = map[string]error{dep: tc.foreignErr}
			}
			caps := capsFor(fc, fc)
			if tc.noReader {
				caps.ForeignIssueReader = nil
			}
			c := baseConfig()
			c.BranchPrefix = "agent/issue-"

			var ready bool
			var failed, unready []string
			out := captureStdout(t, func() {
				ready, failed, unready = (Readiness{Edges: map[string][]string{"1": {dep}}}).Status(c, fc, caps, "1")
			})

			if ready != tc.wantReady {
				t.Errorf("ready = %v, want %v\n%s", ready, tc.wantReady, out)
			}
			if tc.wantReady == (len(unready) != 0) {
				t.Errorf("unready = %v with ready = %v", unready, ready)
			}
			if len(failed) != 0 {
				t.Errorf("failed = %v, want none: a foreign repo's labels never mark a blocker failed", failed)
			}
			if !strings.Contains(out, tc.wantNotice) {
				t.Errorf("stdout lacks %q:\n%s", tc.wantNotice, out)
			}
			if strings.Contains(out, "#acme/") {
				t.Errorf("foreign ref rendered with a local '#' prefix:\n%s", out)
			}
		})
	}
}

// A blocker on another host holds without a read: this tracker's credential and
// API are not that host's, and the same path there is another repository.
func TestReadinessStatus_OtherHostBlockerHoldsWithoutARead(t *testing.T) {
	const dep = "https://gitlab.com/o/r#7"
	fc := forge.NewFake()
	fc.Foreign = map[string]forge.Issue{"o/r#7": {State: forge.IssueClosed}} // a read of the bare path would satisfy
	c := baseConfig()

	var ready bool
	var unready []string
	out := captureStdout(t, func() {
		ready, _, unready = (Readiness{Edges: map[string][]string{"1": {dep}}}).Status(c, fc, capsFor(fc, fc), "1")
	})

	if ready || len(unready) != 1 {
		t.Errorf("ready = %v, unready = %v; want held on %s", ready, unready, dep)
	}
	want := "unresolvable blocker https://gitlab.com/o/r#7: on another host (gitlab.com), not this tracker's; holding"
	if !strings.Contains(out, want) {
		t.Errorf("stdout lacks %q:\n%s", want, out)
	}
	if strings.Contains(out, "#https://") {
		t.Errorf("foreign ref rendered with a local '#' prefix:\n%s", out)
	}
}

func evalBlocker(t *testing.T, fc *forge.Fake, caps forge.Capabilities, dep string) (BlockerVerdict, error) {
	t.Helper()
	return evalBlockerScoped(t, fc, caps, dep, forge.SeedScope{})
}

// evalBlockerScoped runs Readiness.Evaluate and fails the test if it printed: a
// verdict is data, only dispatch's blockerReady prints it.
func evalBlockerScoped(t *testing.T, fc *forge.Fake, caps forge.Capabilities, dep string, scope forge.SeedScope) (BlockerVerdict, error) {
	t.Helper()
	var v BlockerVerdict
	var err error
	if out := captureStdout(t, func() {
		v, err = (Readiness{}).Evaluate(fc, caps, "agent/issue-", dep, scope)
	}); out != "" {
		t.Errorf("Evaluate wrote to stdout: %q", out)
	}
	return v, err
}

// failingRoute is a RouteMatcher whose every lookup fails with err.
type failingRoute struct{ err error }

func (r failingRoute) MatchesRoute(string) (bool, error) { return false, r.err }

func TestReadinessEvaluate_Verdicts(t *testing.T) {
	const prURL = "https://github.com/acme/lib/pull/7"
	const landing = "integration/999@shaXYZ"
	scope := forge.NewSeedScope("dependent-parent", "integration/dependent-parent")
	cases := []struct {
		name       string
		setup      func(fc *forge.Fake, caps *forge.Capabilities)
		dep        string
		scope      forge.SeedScope
		want       BlockerState
		wantReason string
		wantErr    bool
	}{
		{
			name:       "closed issue is ready",
			setup:      func(fc *forge.Fake, _ *forge.Capabilities) { fc.SetIssue(forge.Issue{Number: "99", State: "CLOSED"}) },
			dep:        "99",
			want:       BlockerReady,
			wantReason: "blocker #99 is closed (no discoverable PR); treating as satisfied",
		},
		{
			name: "open without a route matcher is on route",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.SetIssue(forge.Issue{Number: "99", State: "OPEN"})
				caps.RouteMatcher = nil
			},
			dep:  "99",
			want: BlockerOnRoute,
		},
		{
			name: "open inside the route",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: "orders"}}
				fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Labels: []string{"orders"}})
			},
			dep:  "99",
			want: BlockerOnRoute,
		},
		{
			name: "open outside the route",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: "orders"}}
				fc.SetIssue(forge.Issue{Number: "99", State: "OPEN", Labels: []string{"billing"}})
			},
			dep:  "99",
			want: BlockerOffRoute,
		},
		{
			name: "open agent PR is held on route",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.SetPR(forge.AgentBranchName("agent/issue-", "99"), forge.PR{URL: prURL})
				fc.SetPRState(prURL, forge.PROpen)
				fc.SetIssue(forge.Issue{Number: "99", State: "OPEN"})
			},
			dep:  "99",
			want: BlockerOnRoute,
		},
		{
			name: "merged agent PR is ready",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.SetPR(forge.AgentBranchName("agent/issue-", "99"), forge.PR{URL: prURL})
				fc.SetPRState(prURL, forge.PRMerged)
			},
			dep:  "99",
			want: BlockerReady,
		},
		{
			name: "open cross-repo blocker is off route and never reaches the matcher",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: "orders"}}
				fc.Foreign = map[string]forge.Issue{"acme/lib#7": {State: forge.IssueOpen}}
			},
			dep:  "acme/lib#7",
			want: BlockerOffRoute,
		},
		{
			name: "closed cross-repo blocker is ready",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.Foreign = map[string]forge.Issue{"acme/lib#7": {State: forge.IssueClosed}}
			},
			dep:        "acme/lib#7",
			want:       BlockerReady,
			wantReason: "blocker acme/lib#7 is closed (another repo); treating as satisfied",
		},
		{
			name: "foreign read error is unreadable",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.ForeignErr = map[string]error{"acme/lib#7": errors.New("boom")}
			},
			dep:        "acme/lib#7",
			want:       BlockerUnreadable,
			wantReason: "unresolvable blocker acme/lib#7: boom; holding",
		},
		{
			name:       "other host is unreadable",
			setup:      func(*forge.Fake, *forge.Capabilities) {},
			dep:        "https://gitlab.com/o/r#7",
			want:       BlockerUnreadable,
			wantReason: "unresolvable blocker https://gitlab.com/o/r#7: on another host (gitlab.com), not this tracker's; holding",
		},
		{
			name: "no foreign reader is unreadable",
			setup: func(_ *forge.Fake, caps *forge.Capabilities) {
				caps.ForeignIssueReader = nil
			},
			dep:  "acme/lib#7",
			want: BlockerUnreadable,
		},
		{
			name: "PRState error is unreadable",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.SetPR(forge.AgentBranchName("agent/issue-", "99"), forge.PR{URL: prURL})
				fc.PRStateErr = errors.New("state boom")
			},
			dep:  "99",
			want: BlockerUnreadable,
		},
		{
			name: "merged pull request blocker is ready",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.PullRequests = map[string]forge.PRState{"99": forge.PRMerged}
			},
			dep:        "99",
			want:       BlockerReady,
			wantReason: "blocker #99 is a merged PR; treating as satisfied",
		},
		{
			name: "pull request closed without merging is ready",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.PullRequests = map[string]forge.PRState{"99": forge.PRClosed}
			},
			dep:        "99",
			want:       BlockerReady,
			wantReason: "blocker #99 is a PR closed unmerged; treating as satisfied",
		},
		{
			name: "open pull request blocker is off route and never reaches the matcher",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.PullRequests = map[string]forge.PRState{"99": forge.PROpen}
				caps.RouteMatcher = failingRoute{errors.New("route boom")}
			},
			dep:  "99",
			want: BlockerOffRoute,
		},
		{
			name: "open pull request blocker without a route matcher is off route",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.PullRequests = map[string]forge.PRState{"99": forge.PROpen}
				caps.RouteMatcher = nil
			},
			dep:  "99",
			want: BlockerOffRoute,
		},
		{
			name: "neither issue nor pull request is unreadable with the issue error",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.IssueErr = errors.New("issue boom")
				fc.PullRequestErr = map[string]error{"99": errors.New("pr boom")}
			},
			dep:        "99",
			want:       BlockerUnreadable,
			wantReason: "blocker #99 could not be fetched: issue boom; holding",
		},
		{
			name: "no pull request reader keeps the issue error",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.PullRequests = map[string]forge.PRState{"99": forge.PRMerged}
				caps.PullRequestReader = nil
			},
			dep:  "99",
			want: BlockerUnreadable,
		},
		{
			name: "rate-limited pull request read",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.PullRequestErr = map[string]error{"99": &forge.RateLimitError{}}
			},
			dep:     "99",
			want:    BlockerUnreadable,
			wantErr: true,
		},
		{
			name: "Issue error is unreadable",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.IssueErr = errors.New("issue boom")
			},
			dep:        "99",
			want:       BlockerUnreadable,
			wantReason: "blocker #99 could not be fetched: issue boom; holding",
		},
		{
			name: "rate-limited PRState",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.SetPR(forge.AgentBranchName("agent/issue-", "99"), forge.PR{URL: prURL})
				fc.PRStateErr = &forge.RateLimitError{}
			},
			dep:     "99",
			want:    BlockerUnreadable,
			wantErr: true,
		},
		{
			name: "rate-limited Issue skips the pull request read",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.IssueErr = &forge.RateLimitError{}
				fc.PullRequests = map[string]forge.PRState{"99": forge.PRMerged}
			},
			dep:     "99",
			want:    BlockerUnreadable,
			wantErr: true,
		},
		{
			name: "rate-limited Issue",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.IssueErr = &forge.RateLimitError{}
			},
			dep:     "99",
			want:    BlockerUnreadable,
			wantErr: true,
		},
		{
			name: "route lookup error is unreadable",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.SetPR(forge.AgentBranchName("agent/issue-", "99"), forge.PR{URL: prURL})
				fc.SetPRState(prURL, forge.PROpen)
				caps.RouteMatcher = failingRoute{errors.New("route boom")}
			},
			dep:        "99",
			want:       BlockerUnreadable,
			wantReason: "blocker #99 route could not be read: route boom; holding",
		},
		{
			name: "rate-limited route lookup",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.SetIssue(forge.Issue{Number: "99", State: "OPEN"})
				caps.RouteMatcher = failingRoute{&forge.RateLimitError{}}
			},
			dep:     "99",
			want:    BlockerUnreadable,
			wantErr: true,
		},
		{
			name: "seed-branch containment error is unreadable",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.SetIssue(forge.Issue{Number: "12", State: "OPEN", Landing: landing})
				fc.SetLandingContained(landing, "dependent-parent", false, errors.New("merge-base boom"))
				*caps = capsFor(fc, fc.AsLocal())
			},
			dep:        "12",
			scope:      scope,
			want:       BlockerUnreadable,
			wantReason: "blocker #12 seed-branch containment check failed: merge-base boom; holding",
		},
		{
			name: "rate-limited seed-branch containment",
			setup: func(fc *forge.Fake, caps *forge.Capabilities) {
				fc.SetIssue(forge.Issue{Number: "12", State: "OPEN", Landing: landing})
				fc.SetLandingContained(landing, "dependent-parent", false, &forge.RateLimitError{})
				*caps = capsFor(fc, fc.AsLocal())
			},
			dep:     "12",
			scope:   scope,
			want:    BlockerUnreadable,
			wantErr: true,
		},
		{
			name: "rate-limited ForeignIssue",
			setup: func(fc *forge.Fake, _ *forge.Capabilities) {
				fc.ForeignErr = map[string]error{"acme/lib#7": &forge.RateLimitError{}}
			},
			dep:     "acme/lib#7",
			want:    BlockerUnreadable,
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := forge.NewFake()
			caps := capsFor(fc, fc)
			tc.setup(fc, &caps)

			v, err := evalBlockerScoped(t, fc, caps, tc.dep, tc.scope)

			if v.State != tc.want {
				t.Errorf("State = %v, want %v (reason %q, err %v)", v.State, tc.want, v.Reason, v.Err)
			}
			if tc.wantReason != "" && v.Reason != tc.wantReason {
				t.Errorf("Reason = %q, want %q", v.Reason, tc.wantReason)
			}
			if (v.State == BlockerUnreadable) != (v.Err != nil) {
				t.Errorf("State = %v with Err = %v: Err is set exactly for unreadable", v.State, v.Err)
			}
			if got := errors.Is(err, forge.ErrRateLimit); got != tc.wantErr {
				t.Errorf("rate-limit error = %v, want %v", err, tc.wantErr)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("err = %v, want nil", err)
			}
		})
	}
}

// A rate-limited PRForBranch is ignored by dispatch and falls through to the
// issue's own state; Evaluate keeps that verdict and still reports the limit.
func TestReadinessEvaluate_RateLimitedPRLookupFallsThrough(t *testing.T) {
	fc := forge.NewFake()
	fc.SetIssue(forge.Issue{Number: "99", State: "CLOSED"})
	fc.PRForBranchErr = &forge.RateLimitError{}

	v, err := evalBlocker(t, fc, capsFor(fc, fc), "99")

	if v.State != BlockerReady {
		t.Errorf("State = %v, want BlockerReady", v.State)
	}
	if !errors.Is(err, forge.ErrRateLimit) {
		t.Errorf("err = %v, want a rate-limit error", err)
	}
}

func TestNewReadiness_SurfacesFirstRateLimit(t *testing.T) {
	fc := forge.NewFake()
	// An empty listed body makes DepsOfListed read the issue; that read's
	// failure is what reaches Failed on a body-grammar tracker.
	fc.IssueErrByNum = map[string]error{
		"1": errors.New("down"),
		"2": &forge.RateLimitError{},
	}
	fc.SetIssue(forge.Issue{Number: "3"})
	issues := []Issue{{Number: "1"}, {Number: "2"}, {Number: "3"}}

	r, err := NewReadiness(fc, issues)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(r.RateLimit, forge.ErrRateLimit) {
		t.Errorf("RateLimit = %v, want forge.ErrRateLimit", r.RateLimit)
	}
	if !r.Failed["1"] || !r.Failed["2"] || r.Failed["3"] {
		t.Errorf("Failed = %v, want 1 and 2 held as before", r.Failed)
	}

	fc.IssueErrByNum = map[string]error{"1": errors.New("down")}
	if r, _ = NewReadiness(fc, issues); r.RateLimit != nil {
		t.Errorf("RateLimit = %v, want nil for a non-rate-limit failure", r.RateLimit)
	}
}
