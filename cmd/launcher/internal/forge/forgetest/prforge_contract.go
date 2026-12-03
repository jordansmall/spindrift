package forgetest

import (
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// PRForgeReadHarness is the part of a PRForge's scripted backend the read
// cases drive, so a read-only Connector-backed PRForge can run them alone via
// RunPRForgeReadContract. In that run CodeForge may be a stand-in whose Merge
// marks the scripted PR merged, since the read-only PRForge cannot merge.
type PRForgeReadHarness interface {
	Forge() forge.PRForge
	// CodeForge returns the same adapter as the statically-typed handle
	// callers hold before discovering PRForge via forge.AsCodeForge.
	CodeForge() forge.CodeForge
	// BranchPrefix returns the prefix forge.AgentBranchName prepends to an
	// issue number.
	BranchPrefix() string
	// SeedOpenPR returns the PR's URL, the ref every PRForge method takes.
	SeedOpenPR(num string) string
	// SeedDraftPR seeds a PR whose backend draft state is true, so IsDraft
	// confirms it, and returns its URL. Covers issue #2408: OpenPRForBranch must
	// adopt a stranded draft PR exactly as it adopts a non-draft one.
	SeedDraftPR(num string) string
	// IsDraft is an out-of-band oracle reading the backend's own draft state for
	// url, because forge.PR carries no draft field (#2503). url must name a PR
	// the harness seeded; a harness may fail the test otherwise.
	IsDraft(url string) bool
	// SeedCheckStates scripts the RollupState values CheckState returns for
	// url on successive calls, in order.
	SeedCheckStates(url string, states []forge.RollupState)
	SeedFailingCheck(url, name, conclusion, summary string)
	// SeedFailingCheckLog seeds a failing check named check whose job log is
	// log, in the form the backend serves a CI job's log (its own check, not
	// the log of one SeedFailingCheck seeded).
	SeedFailingCheckLog(url, check, log string)
	// SeedPRFiles scripts the paths the backend reports url's PR as changing.
	SeedPRFiles(url string, files []string)
}

// PRForgeHarness lets RunPRForgeContract drive a PRForge's scripted backend
// without knowing which adapter it is. The push-only git adapter has no
// harness here; its absence of PRForge is pinned by PushOnlyCodeForgeProvider
// below and by the CodeForge contract's PushOnly marker (issue #1545).
type PRForgeHarness interface {
	PRForgeReadHarness
	SeedAutoMergeAllowed(allowed bool)
	// SeedNeedsUpdate scripts url's NeedsUpdate result: true when the PR's
	// base branch has commits its head has not incorporated yet.
	SeedNeedsUpdate(url string, needsUpdate bool)
	// AutoMergeEnqueued reports whether EnqueueAutoMerge recorded url as
	// enqueued, which is proof of a side effect rather than a nil error.
	AutoMergeEnqueued(url string) bool
}

// PushOnlyCodeForgeProvider is implemented by harnesses that can also produce
// a push-only CodeForge from the same adapter, so the discovery scenario can
// prove a push-only forge fails the PRForge type assertion. A github CodeForge
// always opens PRs, so its harness leaves this unimplemented and the scenario
// no-ops for it (issue #1545).
type PushOnlyCodeForgeProvider interface {
	PushOnlyCodeForge() forge.CodeForge
}

// RunPRForgeReadContract runs only the read cases of RunPRForgeContract, for a
// PRForge that cannot write. It never calls MarkReady, MarkDraft,
// EnqueueAutoMerge, or NeedsUpdate; CodeForge().Merge is the harness's
// stand-in (see PRForgeReadHarness).
func RunPRForgeReadContract(t *testing.T, h PRForgeReadHarness) {
	for _, c := range prforgeReadCases {
		t.Run(c.name, func(t *testing.T) { c.run(t, h) })
	}
}

// prforgeReadCases are the cases that never write through the PRForge;
// RunPRForgeContract runs them too.
var prforgeReadCases = []struct {
	name string
	run  func(*testing.T, PRForgeReadHarness)
}{
	{"PRForBranchResolution", testPRForBranchResolution},
	{"OpenPRForBranchAdoptsDraft", testOpenPRForBranchAdoptsDraft},
	{"CheckStateSequence", testCheckStateSequence},
	{"MergeTransitionsPRState", testMergeTransitionsPRState},
	{"FailureDetailOnFailingCheck", testFailureDetailOnFailingCheck},
	{"ListPRFiles", testListPRFiles},
	{"PRStateUnknownPRErrors", testPRStateUnknownPRErrors},
}

// RunPRForgeContract runs the shared PRForge conformance suite against h.
func RunPRForgeContract(t *testing.T, h PRForgeHarness) {
	t.Run("OptionalInterfaceDiscovery", func(t *testing.T) { testOptionalInterfaceDiscovery(t, h) })
	RunPRForgeReadContract(t, h)
	t.Run("MarkReadyClearsAdoptedDraftThenMerges", func(t *testing.T) { testMarkReadyClearsAdoptedDraftThenMerges(t, h) })
	t.Run("AutoMergeEligibility", func(t *testing.T) { testAutoMergeEligibility(t, h) })
	t.Run("MarkDraftIdempotent", func(t *testing.T) { testMarkDraftIdempotent(t, h) })
	t.Run("NeedsUpdate", func(t *testing.T) { testNeedsUpdate(t, h) })
}

func testOptionalInterfaceDiscovery(t *testing.T, h PRForgeHarness) {
	if _, ok := forge.AsCodeForge[forge.PRForge](h.CodeForge()); !ok {
		t.Fatal("PR-capable harness's CodeForge does not satisfy forge.PRForge")
	}
	p, ok := h.(PushOnlyCodeForgeProvider)
	if !ok {
		return
	}
	if _, ok := forge.AsCodeForge[forge.PRForge](p.PushOnlyCodeForge()); ok {
		t.Fatal("push-only CodeForge satisfies forge.PRForge, want it hidden")
	}
}

// testListPRFiles pins that ListPRFiles feeds the merge guard's path globs, so a
// workflow path must come back exactly as the backend reported it.
func testListPRFiles(t *testing.T, h PRForgeReadHarness) {
	url := h.SeedOpenPR("215")
	want := []string{"src/main.go", ".github/workflows/ci.yml"}
	h.SeedPRFiles(url, want)

	got, err := h.Forge().ListPRFiles(url)
	if err != nil {
		t.Fatalf("ListPRFiles(%q): %v", url, err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListPRFiles(%q) = %v, want %v", url, got, want)
	}
}

// testPRStateUnknownPRErrors pins that a PR the forge has never heard of is an
// error, not a zero PRState. The unseeded URL reuses a seeded URL's shape with
// a different trailing number.
func testPRStateUnknownPRErrors(t *testing.T, h PRForgeReadHarness) {
	seeded := h.SeedOpenPR("216")
	if !strings.HasSuffix(seeded, "216") {
		t.Fatalf("SeedOpenPR(%q) = %q, want a URL ending in the PR number", "216", seeded)
	}
	missing := strings.TrimSuffix(seeded, "216") + "9216"

	if got, err := h.Forge().PRState(missing); err == nil {
		t.Fatalf("PRState(%q) = (%q, nil) for a PR never seeded, want an error", missing, got)
	}
}

func testPRForBranchResolution(t *testing.T, h PRForgeReadHarness) {
	const num = "201"
	branch := forge.AgentBranchName(h.BranchPrefix(), num)
	wantURL := h.SeedOpenPR(num)

	pr, ok, err := h.Forge().OpenPRForBranch(branch)
	if err != nil {
		t.Fatalf("OpenPRForBranch(%q): %v", branch, err)
	}
	if !ok || pr.URL != wantURL {
		t.Fatalf("OpenPRForBranch(%q) = (%+v, %v), want URL %q", branch, pr, ok, wantURL)
	}

	url, ok, err := h.Forge().PRForBranch(branch)
	if err != nil {
		t.Fatalf("PRForBranch(%q): %v", branch, err)
	}
	if !ok || url != wantURL {
		t.Fatalf("PRForBranch(%q) = (%q, %v), want %q", branch, url, ok, wantURL)
	}

	const unknownBranch = "agent/issue-no-such-pr"
	if _, ok, err := h.Forge().OpenPRForBranch(unknownBranch); ok || err != nil {
		t.Fatalf("OpenPRForBranch(%q) = (_, %v, %v), want (_, false, nil)", unknownBranch, ok, err)
	}
	if _, ok, err := h.Forge().PRForBranch(unknownBranch); ok || err != nil {
		t.Fatalf("PRForBranch(%q) = (_, %v, %v), want (_, false, nil)", unknownBranch, ok, err)
	}
}

// testOpenPRForBranchAdoptsDraft pins issue #2408: a stranded draft PR is as
// adoptable as a ready one, on every PRForge-capable adapter.
func testOpenPRForBranchAdoptsDraft(t *testing.T, h PRForgeReadHarness) {
	const num = "202"
	branch := forge.AgentBranchName(h.BranchPrefix(), num)
	wantURL := h.SeedDraftPR(num)

	pr, ok, err := h.Forge().OpenPRForBranch(branch)
	if err != nil {
		t.Fatalf("OpenPRForBranch(%q): %v", branch, err)
	}
	if !ok || pr.URL != wantURL {
		t.Fatalf("OpenPRForBranch(%q) = (%+v, %v), want URL %q", branch, pr, ok, wantURL)
	}
	if !h.IsDraft(wantURL) {
		t.Fatalf("IsDraft(%q) = false after adopting a draft PR, want true", wantURL)
	}
}

// testMarkReadyClearsAdoptedDraftThenMerges is the companion half of issue
// #2408: MarkReady must clear whatever draft signal the adapter uses, so an
// adopted draft becomes mergeable. CodeForgeFake.Merge ignores draft state, so
// on the Fake the merge half proves nothing.
func testMarkReadyClearsAdoptedDraftThenMerges(t *testing.T, h PRForgeHarness) {
	const num = "214"
	branch := forge.AgentBranchName(h.BranchPrefix(), num)
	wantURL := h.SeedDraftPR(num)

	pr, ok, err := h.Forge().OpenPRForBranch(branch)
	if err != nil {
		t.Fatalf("OpenPRForBranch(%q): %v", branch, err)
	}
	if !ok || pr.URL != wantURL {
		t.Fatalf("OpenPRForBranch(%q) = (%+v, %v), want URL %q", branch, pr, ok, wantURL)
	}

	if !h.IsDraft(wantURL) {
		t.Fatalf("IsDraft(%q) = false before MarkReady, want true", wantURL)
	}

	if err := h.Forge().MarkReady(wantURL); err != nil {
		t.Fatalf("MarkReady(%q): %v", wantURL, err)
	}
	if h.IsDraft(wantURL) {
		t.Fatalf("IsDraft(%q) = true after MarkReady, want false", wantURL)
	}

	pr, ok, err = h.Forge().OpenPRForBranch(branch)
	if err != nil {
		t.Fatalf("OpenPRForBranch(%q) after MarkReady: %v", branch, err)
	}
	if !ok || pr.URL != wantURL {
		t.Fatalf("OpenPRForBranch(%q) after MarkReady = (%+v, %v), want URL %q", branch, pr, ok, wantURL)
	}

	if err := h.CodeForge().Merge(wantURL); err != nil {
		t.Fatalf("Merge(%q) after MarkReady: %v", wantURL, err)
	}

	if got, err := h.Forge().PRState(wantURL); err != nil || got != forge.PRMerged {
		t.Fatalf("PRState(%q) after Merge = (%q, %v), want (%q, nil)", wantURL, got, err, forge.PRMerged)
	}
}

// testCheckStateSequence covers the three shapes settle's gate-to-green
// polling loop meets, then the exhausted case that must report StateNone.
func testCheckStateSequence(t *testing.T, h PRForgeReadHarness) {
	cases := []struct {
		name   string
		num    string
		states []forge.RollupState
	}{
		{"green", "210", []forge.RollupState{forge.StateSuccess}},
		{"red", "203", []forge.RollupState{forge.StateFailure}},
		{"blocked-then-green", "204", []forge.RollupState{forge.StatePending, forge.StatePending, forge.StateSuccess}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := h.SeedOpenPR(tc.num)
			h.SeedCheckStates(url, tc.states)

			for i, want := range tc.states {
				got, err := h.Forge().CheckState(url)
				if err != nil {
					t.Fatalf("CheckState poll %d: %v", i, err)
				}
				if got != want {
					t.Fatalf("CheckState poll %d = %q, want %q", i, got, want)
				}
			}
			got, err := h.Forge().CheckState(url)
			if err != nil {
				t.Fatalf("CheckState poll (exhausted): %v", err)
			}
			if got != forge.StateNone {
				t.Fatalf("CheckState poll (exhausted) = %q, want %q", got, forge.StateNone)
			}
		})
	}
}

// testMergeTransitionsPRState pins Merge as the one event flipping PRState
// from OPEN to MERGED, which is how settle's merge gate stops polling. Merge
// also drops the PR from OpenPRForBranch so settle never adopts a dead PR.
func testMergeTransitionsPRState(t *testing.T, h PRForgeReadHarness) {
	const num = "205"
	url := h.SeedOpenPR(num)

	if got, err := h.Forge().PRState(url); err != nil || got != forge.PROpen {
		t.Fatalf("PRState before Merge = (%q, %v), want (%q, nil)", got, err, forge.PROpen)
	}

	if err := h.CodeForge().Merge(url); err != nil {
		t.Fatalf("Merge(%q): %v", url, err)
	}

	got, err := h.Forge().PRState(url)
	if err != nil {
		t.Fatalf("PRState after Merge: %v", err)
	}
	if got != forge.PRMerged {
		t.Fatalf("PRState after Merge = %q, want %q", got, forge.PRMerged)
	}

	branch := forge.AgentBranchName(h.BranchPrefix(), num)
	if _, ok, err := h.Forge().OpenPRForBranch(branch); ok || err != nil {
		t.Fatalf("OpenPRForBranch(%q) after Merge = (_, %v, %v), want (_, false, nil)", branch, ok, err)
	}
}

// testAutoMergeEligibility pins MarkReady as idempotent: settle's self-heal
// merge gate calls it on every green PR whether or not the driver already
// flipped it.
func testAutoMergeEligibility(t *testing.T, h PRForgeHarness) {
	h.SeedAutoMergeAllowed(true)
	if allowed, err := h.Forge().CanAutoMerge(); err != nil || !allowed {
		t.Fatalf("CanAutoMerge() = (%v, %v), want (true, nil)", allowed, err)
	}

	h.SeedAutoMergeAllowed(false)
	if allowed, err := h.Forge().CanAutoMerge(); err != nil || allowed {
		t.Fatalf("CanAutoMerge() = (%v, %v), want (false, nil)", allowed, err)
	}

	const num = "206"
	url := h.SeedOpenPR(num)
	if h.IsDraft(url) {
		t.Fatalf("IsDraft(%q) = true before MarkReady, want false", url)
	}

	if err := h.Forge().EnqueueAutoMerge(url); err != nil {
		t.Fatalf("EnqueueAutoMerge(%q): %v", url, err)
	}
	if !h.AutoMergeEnqueued(url) {
		t.Fatalf("AutoMergeEnqueued(%q) = false after a successful EnqueueAutoMerge call", url)
	}

	if err := h.Forge().MarkReady(url); err != nil {
		t.Fatalf("MarkReady(%q) first call: %v", url, err)
	}
	if err := h.Forge().MarkReady(url); err != nil {
		t.Fatalf("MarkReady(%q) second call (already ready): %v", url, err)
	}
	if h.IsDraft(url) {
		t.Fatalf("IsDraft(%q) = true after MarkReady on a ready PR, want false", url)
	}
}

// testMarkDraftIdempotent holds MarkDraft to MarkReady's idempotence rule.
func testMarkDraftIdempotent(t *testing.T, h PRForgeHarness) {
	const num = "209"
	url := h.SeedOpenPR(num)
	if h.IsDraft(url) {
		t.Fatalf("IsDraft(%q) = true before MarkDraft, want false", url)
	}

	if err := h.Forge().MarkDraft(url); err != nil {
		t.Fatalf("MarkDraft(%q) first call: %v", url, err)
	}
	if err := h.Forge().MarkDraft(url); err != nil {
		t.Fatalf("MarkDraft(%q) second call (already draft): %v", url, err)
	}
	if !h.IsDraft(url) {
		t.Fatalf("IsDraft(%q) = false after MarkDraft, want true", url)
	}
}

// testFailureDetailOnFailingCheck pins the detail settle renders into
// fix-pass prompts (gateRedRetry).
func testFailureDetailOnFailingCheck(t *testing.T, h PRForgeReadHarness) {
	const cleanNum = "207"
	cleanURL := h.SeedOpenPR(cleanNum)
	if detail, err := h.Forge().FailureDetail(cleanURL); err != nil || detail != "" {
		t.Fatalf("FailureDetail(%q) with nothing failing = (%q, %v), want (\"\", nil)", cleanURL, detail, err)
	}

	const failingNum = "208"
	failingURL := h.SeedOpenPR(failingNum)
	h.SeedFailingCheck(failingURL, "build", "FAILURE", "exit status 1")

	detail, err := h.Forge().FailureDetail(failingURL)
	if err != nil {
		t.Fatalf("FailureDetail(%q): %v", failingURL, err)
	}
	if !strings.Contains(detail, "build") || !strings.Contains(detail, "FAILURE") {
		t.Fatalf("FailureDetail(%q) = %q, want it to mention the failing check's name and conclusion", failingURL, detail)
	}
	// The log's head and tail are distinguishable and it is over the cap, so
	// only an excerpt that keeps the tail and the early error line passes.
	// Each early line exercises one alternative of the error-line pattern that
	// forge and the Connector SDK each carry a copy of, and the decoy matches
	// none, so drift in either copy fails the contract on that harness.
	const loggedNum = "291"
	loggedURL := h.SeedOpenPR(loggedNum)
	const earlyError = "error: experimental Nix feature 'nix-command' is disabled"
	earlyMatches := []string{
		earlyError,
		"--- FAIL: TestEarly",
		"panic: boom",
		"Error: mixed-case report",
	}
	const earlyDecoy = "FAILURES: 0 errors, fail soft, Panic: capital, no panic raised"
	log := "HEAD-OF-LOG\n" + strings.Join(earlyMatches, "\n") + "\n" + earlyDecoy + "\n" +
		strings.Repeat("padding line of test output\n", 400) + "--- FAIL: TestX\nTAIL-OF-LOG\n"
	if len(log) <= 2*forge.MaxLogExcerptBytes {
		t.Fatalf("contract log is %d bytes, want over twice the %d-byte excerpt cap", len(log), forge.MaxLogExcerptBytes)
	}
	h.SeedFailingCheckLog(loggedURL, "build", log)

	detail, err = h.Forge().FailureDetail(loggedURL)
	if err != nil {
		t.Fatalf("FailureDetail(%q) with a job log: %v", loggedURL, err)
	}
	if !strings.Contains(detail, "--- FAIL: TestX\nTAIL-OF-LOG") {
		t.Errorf("FailureDetail(%q) = %q, want the tail of the failing job's log", loggedURL, detail)
	}
	for _, line := range earlyMatches {
		if !strings.Contains(detail, line) {
			t.Errorf("FailureDetail(%q) = %q, want the error line %q from before the tail window", loggedURL, detail, line)
		}
	}
	if strings.Contains(detail, earlyDecoy) {
		t.Errorf("FailureDetail(%q) = %q, kept the early line %q that is no error line", loggedURL, detail, earlyDecoy)
	}
	if strings.Contains(detail, "HEAD-OF-LOG") {
		t.Errorf("FailureDetail(%q) = %q, kept the head of a log over the excerpt cap", loggedURL, detail)
	}
	if want := `[log excerpt for "build" trimmed`; !strings.Contains(detail, want) {
		t.Errorf("FailureDetail(%q) = %q, want the trim notice %q", loggedURL, detail, want)
	}
}

// testNeedsUpdate pins the shared behind-detection semantics every adapter
// must agree on for the same scripted fact (issue #936, issue #2258).
func testNeedsUpdate(t *testing.T, h PRForgeHarness) {
	cases := []struct {
		name        string
		num         string
		needsUpdate bool
	}{
		{"stale", "212", true},
		{"upToDate", "213", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := h.SeedOpenPR(tc.num)
			h.SeedNeedsUpdate(url, tc.needsUpdate)
			got, err := h.Forge().NeedsUpdate(url)
			if err != nil {
				t.Fatalf("NeedsUpdate(%q): %v", url, err)
			}
			if got != tc.needsUpdate {
				t.Fatalf("NeedsUpdate(%q) = %v, want %v", url, got, tc.needsUpdate)
			}
		})
	}
}
