package forge

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/backend"
)

const listInProgress = "/tracker/listIssues?state=in-progress"

func memoFake(labels DispatchLabels, issues ...Issue) *Fake {
	f := NewFake(labels)
	for _, is := range issues {
		f.SetIssue(is)
	}
	return f
}

func numbers(is []Issue) []string {
	var ns []string
	for _, i := range is {
		ns = append(ns, i.Number)
	}
	return ns
}

func TestRunMemoReadsTheInProgressListOncePerRun(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoFake(labels,
		Issue{Number: "1", Labels: []string{"wip"}},
		Issue{Number: "2", Labels: []string{"wip"}},
		Issue{Number: "3", Labels: []string{"ready"}})
	snapshot, stop := f.CountReads()
	defer stop()

	memo := NewRunMemo()
	it := memo.Tracker(f, labels)
	first, err := it.ListIssues(InProgress)
	if err != nil {
		t.Fatal(err)
	}
	second, err := it.ListIssues(InProgress)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := snapshot()[listInProgress], 1; got != want {
		t.Errorf("reads of the in-progress list = %d, want %d", got, want)
	}
	direct := mustList(t, f, InProgress)
	if !slices.Equal(numbers(first), numbers(second)) || !slices.Equal(numbers(first), numbers(direct)) {
		t.Errorf("answers differ: %v, %v, %v", numbers(first), numbers(second), numbers(direct))
	}

	again := NewRunMemo().Tracker(f, labels)
	if _, err := again.ListIssues(InProgress); err != nil {
		t.Fatal(err)
	}
	// +1 for mustList above, +1 for the second run's own read.
	if got, want := snapshot()[listInProgress], 3; got != want {
		t.Errorf("reads after a second run and a direct read = %d, want %d: a fresh memo must read again", got, want)
	}
}

func mustList(t *testing.T, it IssueTracker, s DispatchState) []Issue {
	t.Helper()
	is, err := it.ListIssues(s)
	if err != nil {
		t.Fatal(err)
	}
	return is
}

func TestRunMemoKeepsDifferentInProgressLabelsApart(t *testing.T) {
	work := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	research := ResearchDispatchLabels()
	wf := memoFake(work, Issue{Number: "1", Labels: []string{"wip"}})
	rf := memoFake(research, Issue{Number: "2", Labels: []string{research.InProgress}})
	ws, wstop := wf.CountReads()
	defer wstop()
	rs, rstop := rf.CountReads()
	defer rstop()

	memo := NewRunMemo()
	wt, rt := memo.Tracker(wf, work), memo.Tracker(rf, research)
	for range 2 {
		if got := numbers(mustList(t, wt, InProgress)); !slices.Equal(got, []string{"1"}) {
			t.Errorf("work list = %v, want [1]", got)
		}
		if got := numbers(mustList(t, rt, InProgress)); !slices.Equal(got, []string{"2"}) {
			t.Errorf("research list = %v, want [2]", got)
		}
	}
	if got := ws()[listInProgress]; got != 1 {
		t.Errorf("work reads = %d, want 1", got)
	}
	if got := rs()[listInProgress]; got != 1 {
		t.Errorf("research reads = %d, want 1", got)
	}
}

func TestRunMemoPassesOtherStatesAndWritesThrough(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoFake(labels, Issue{Number: "1", Labels: []string{"ready"}})
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, labels)

	mustList(t, it, Dispatchable)
	mustList(t, it, Dispatchable)
	if got := snapshot()["/tracker/listIssues?state=dispatchable"]; got != 2 {
		t.Errorf("dispatchable reads = %d, want 2", got)
	}

	if err := it.TransitionState("1", Dispatchable, InProgress); err != nil {
		t.Fatal(err)
	}
	got, err := f.Issue("1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Labels, "wip") || slices.Contains(got.Labels, "ready") {
		t.Errorf("labels at the tracker after the write = %v, want wip only", got.Labels)
	}
}

func TestRunMemoAnswersAreCopies(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoFake(labels, Issue{Number: "1", Labels: []string{"wip", "extra"}})
	it := NewRunMemo().Tracker(f, labels)

	first := mustList(t, it, InProgress)
	first[0].Labels[0] = "mutated"
	first[0].Number = "mutated"

	next := mustList(t, it, InProgress)
	if len(next) != 1 || next[0].Number != "1" || !slices.Equal(next[0].Labels, []string{"wip", "extra"}) {
		t.Errorf("later answer = %+v, want the issue untouched by a caller's mutation", next)
	}
}

func TestRunMemoDoesNotCacheAnError(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoFake(labels, Issue{Number: "1", Labels: []string{"wip"}})
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, labels)

	sentinel := errors.New("boom")
	f.ListIssuesErr = sentinel
	if _, err := it.ListIssues(InProgress); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	f.ListIssuesErr = nil
	if got := numbers(mustList(t, it, InProgress)); !slices.Equal(got, []string{"1"}) {
		t.Errorf("list after the error = %v, want [1]", got)
	}
	mustList(t, it, InProgress)
	if got := snapshot()[listInProgress]; got != 2 {
		t.Errorf("reads = %d, want 2: the failed read, then one that stuck", got)
	}
}

func TestRunMemoPassesAnUnkeyableListThrough(t *testing.T) {
	f := memoFake(DispatchLabels{Dispatchable: "ready"})
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, DispatchLabels{Dispatchable: "ready"})
	mustList(t, it, InProgress)
	mustList(t, it, InProgress)
	if got := snapshot()[listInProgress]; got != 2 {
		t.Errorf("reads = %d, want 2 with no in-progress label to key on", got)
	}
}

func TestRunMemoTrackerKeepsOptionalCapabilitiesReachable(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	it := NewRunMemo().Tracker(NewFake(labels).AsLabeledBacklogListed(), labels)

	if _, ok := As[LabeledBacklogLister](it); !ok {
		t.Error("As[LabeledBacklogLister] lost the capability through the memo")
	}
	c := ResolveCapabilities(NewFake().AsGithub(), it, backend.Descriptor{}, backend.Descriptor{})
	if c.LabeledBacklogLister == nil {
		t.Error("ResolveCapabilities did not resolve LabeledBacklogLister through the memo")
	}
	if _, ok := As[LabeledBacklogLister](NewRunMemo().Tracker(NewFake(labels), labels)); ok {
		t.Error("memo invented a LabeledBacklogLister the tracker lacks")
	}
}

const (
	readIssue   = "/tracker/issue"
	readRoute   = "/tracker/issue?for=route"
	readForeign = "/tracker/foreignIssue"
	readDeps    = "/tracker/nativeDeps"
	readPull    = "/tracker/pullRequest"
)

func memoObjectFake(labels DispatchLabels) *Fake {
	f := memoFake(labels,
		Issue{Number: "1", Labels: []string{"ready", "a"}},
		Issue{Number: "2", Labels: []string{"ready"}})
	f.Foreign = map[string]Issue{
		"o/r#7": {Number: "7", Labels: []string{"x"}},
		"o/r#8": {Number: "8"},
	}
	f.NativeDeps = map[string][]string{"1": {"2", "3"}, "2": {"3"}}
	return f
}

func TestRunMemoReadsEachObjectOncePerRun(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoObjectFake(labels)
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, labels)
	rm, _ := As[RouteMatcher](it)
	fr, _ := As[ForeignIssueReader](it)
	nd, _ := As[NativeDepsReader](it)
	if rm == nil || fr == nil || nd == nil {
		t.Fatalf("capabilities lost through the memo: %v %v %v", rm, fr, nd)
	}

	for range 2 {
		for _, n := range []string{"1", "2"} {
			if got, err := it.Issue(n); err != nil || got.Number != n {
				t.Fatalf("Issue(%s) = %+v, %v", n, got, err)
			}
			if ok, err := rm.MatchesRoute(n); err != nil || !ok {
				t.Fatalf("MatchesRoute(%s) = %v, %v", n, ok, err)
			}
			if got, err := nd.NativeDepsOf(n); err != nil || len(got) == 0 {
				t.Fatalf("NativeDepsOf(%s) = %v, %v", n, got, err)
			}
		}
		for _, n := range []string{"7", "8"} {
			if got, err := fr.ForeignIssue("o/r", n); err != nil || got.Number != n {
				t.Fatalf("ForeignIssue(o/r, %s) = %+v, %v", n, got, err)
			}
		}
	}
	got := snapshot()
	for _, path := range []string{readIssue, readRoute, readForeign, readDeps} {
		if got[path] != 2 {
			t.Errorf("reads of %s = %d, want 2: one per distinct object", path, got[path])
		}
	}
}

func TestRunMemoDoesNotCacheAnObjectReadError(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoObjectFake(labels)
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, labels)
	rm, _ := As[RouteMatcher](it)
	fr, _ := As[ForeignIssueReader](it)
	nd, _ := As[NativeDepsReader](it)

	boom := errors.New("boom")
	f.IssueErrByNum = map[string]error{"1": boom}
	f.ForeignErr = map[string]error{"o/r#7": boom}
	f.NativeDepsErr = map[string]error{"1": boom}
	if _, err := it.Issue("1"); !errors.Is(err, boom) {
		t.Errorf("Issue err = %v, want %v", err, boom)
	}
	if _, err := fr.ForeignIssue("o/r", "7"); !errors.Is(err, boom) {
		t.Errorf("ForeignIssue err = %v, want %v", err, boom)
	}
	if _, err := nd.NativeDepsOf("1"); !errors.Is(err, boom) {
		t.Errorf("NativeDepsOf err = %v, want %v", err, boom)
	}
	if _, err := rm.MatchesRoute("99"); err == nil {
		t.Error("MatchesRoute of a missing issue succeeded")
	}

	f.IssueErrByNum, f.ForeignErr, f.NativeDepsErr = nil, nil, nil
	f.SetIssue(Issue{Number: "99", Labels: []string{"ready"}})
	for range 2 {
		if _, err := it.Issue("1"); err != nil {
			t.Errorf("Issue after the error: %v", err)
		}
		if _, err := fr.ForeignIssue("o/r", "7"); err != nil {
			t.Errorf("ForeignIssue after the error: %v", err)
		}
		if _, err := nd.NativeDepsOf("1"); err != nil {
			t.Errorf("NativeDepsOf after the error: %v", err)
		}
		if ok, err := rm.MatchesRoute("99"); err != nil || !ok {
			t.Errorf("MatchesRoute after the error = %v, %v", ok, err)
		}
	}
	got := snapshot()
	for _, path := range []string{readIssue, readForeign, readDeps} {
		if got[path] != 2 {
			t.Errorf("reads of %s = %d, want 2: the failed read, then one that stuck", path, got[path])
		}
	}
	if got[readRoute] != 2 {
		t.Errorf("route reads = %d, want 2: the failed read, then one that stuck", got[readRoute])
	}
}

func TestRunMemoObjectAnswersAreCopies(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoObjectFake(labels)
	it := NewRunMemo().Tracker(f, labels)
	fr, _ := As[ForeignIssueReader](it)
	nd, _ := As[NativeDepsReader](it)

	for range 2 {
		is, _ := it.Issue("1")
		is.Labels[0] = "mutated"
		fi, _ := fr.ForeignIssue("o/r", "7")
		fi.Labels[0] = "mutated"
		ds, _ := nd.NativeDepsOf("1")
		ds[0] = "mutated"
	}
	if is, _ := it.Issue("1"); !slices.Equal(is.Labels, []string{"ready", "a"}) {
		t.Errorf("Issue labels = %v, want them untouched by a caller's mutation", is.Labels)
	}
	if fi, _ := fr.ForeignIssue("o/r", "7"); !slices.Equal(fi.Labels, []string{"x"}) {
		t.Errorf("ForeignIssue labels = %v, want them untouched", fi.Labels)
	}
	if ds, _ := nd.NativeDepsOf("1"); !slices.Equal(ds, []string{"2", "3"}) {
		t.Errorf("NativeDepsOf = %v, want it untouched", ds)
	}
}

func TestRunMemoKeepsSameNumberedIssuesOfDifferentTrackersApart(t *testing.T) {
	work := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	research := ResearchDispatchLabels()
	wf := memoFake(work, Issue{Number: "1", Title: "work"})
	rf := memoFake(research, Issue{Number: "1", Title: "research"})
	memo := NewRunMemo()
	for range 2 {
		if is, _ := memo.Tracker(wf, work).Issue("1"); is.Title != "work" {
			t.Errorf("work issue 1 = %q", is.Title)
		}
		if is, _ := memo.Tracker(rf, research).Issue("1"); is.Title != "research" {
			t.Errorf("research issue 1 = %q", is.Title)
		}
	}
}

func TestRunMemoDoesNotInventObjectCapabilities(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	it := NewRunMemo().Tracker(NewFake(labels).AsIssueFiler(), labels)
	if _, ok := As[RouteMatcher](it); ok {
		t.Error("memo invented a RouteMatcher the tracker lacks")
	}
	if _, ok := As[ForeignIssueReader](it); ok {
		t.Error("memo invented a ForeignIssueReader the tracker lacks")
	}
	if _, ok := As[NativeDepsReader](it); !ok {
		t.Error("memo lost the NativeDepsReader the shape promotes")
	}
}

func TestRunMemoObjectReadsAreRaceFree(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	it := NewRunMemo().Tracker(memoObjectFake(labels), labels)
	nd, _ := As[NativeDepsReader](it)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, n := range []string{"1", "2"} {
				_, _ = it.Issue(n)
				_, _ = nd.NativeDepsOf(n)
			}
		}()
	}
	wg.Wait()
}

const (
	readPRsForBranch = "/forge/prsForBranch"
	readPR           = "/forge/pr"
)

func memoPRFake() *Fake {
	f := NewFake()
	f.SetPR("agent/issue-1", PR{URL: "u1"})
	return f
}

func TestRunMemoReadsEachPRObjectOncePerRun(t *testing.T) {
	f := memoPRFake()
	snapshot, stop := f.CountReads()
	defer stop()
	pr, ok := AsCodeForge[PRForge](NewRunMemo().CodeForge(f))
	if !ok {
		t.Fatal("PRForge lost through the memo")
	}

	for range 2 {
		if url, found, err := pr.PRForBranch("agent/issue-1"); err != nil || !found || url != "u1" {
			t.Fatalf("PRForBranch = %q, %v, %v", url, found, err)
		}
		if _, found, err := pr.PRForBranch("agent/issue-2"); err != nil || found {
			t.Fatalf("PRForBranch of a branch with no PR = %v, %v", found, err)
		}
		if _, err := pr.PRState("u1"); err != nil {
			t.Fatalf("PRState: %v", err)
		}
	}
	got := snapshot()
	if got[readPRsForBranch] != 2 || got[readPR] != 1 {
		t.Errorf("reads = %v, want 2 branch lookups and 1 state read: one per distinct object, a no-PR answer included", got)
	}
}

func TestRunMemoDoesNotCacheAPRReadError(t *testing.T) {
	f := memoPRFake()
	snapshot, stop := f.CountReads()
	defer stop()
	pr, _ := AsCodeForge[PRForge](NewRunMemo().CodeForge(f))

	boom := errors.New("boom")
	f.PRForBranchErrs = []error{boom}
	f.PRStateErrs = []error{boom}
	if _, _, err := pr.PRForBranch("agent/issue-1"); !errors.Is(err, boom) {
		t.Errorf("PRForBranch err = %v, want %v", err, boom)
	}
	if _, err := pr.PRState("u1"); !errors.Is(err, boom) {
		t.Errorf("PRState err = %v, want %v", err, boom)
	}
	for range 2 {
		if _, found, err := pr.PRForBranch("agent/issue-1"); err != nil || !found {
			t.Errorf("PRForBranch after the error = %v, %v", found, err)
		}
		if _, err := pr.PRState("u1"); err != nil {
			t.Errorf("PRState after the error: %v", err)
		}
	}
	got := snapshot()
	if got[readPRsForBranch] != 2 || got[readPR] != 2 {
		t.Errorf("reads = %v, want 2 each: the failed read, then one that stuck", got)
	}
}

func TestRunMemoCodeForgeDoesNotInventAPRForge(t *testing.T) {
	cf := NewRunMemo().CodeForge(NewFake().AsPushOnly())
	if _, ok := AsCodeForge[PRForge](cf); ok {
		t.Error("memo invented a PRForge the code forge lacks")
	}
	if _, err := cf.Probe(); err != nil {
		t.Errorf("Probe through the memo: %v", err)
	}
}

func TestRunMemoKeepsPRReadsOfDifferentCodeForgesApart(t *testing.T) {
	a, b := NewFake(), NewFake()
	a.SetPR("agent/issue-1", PR{URL: "ua"})
	b.SetPR("agent/issue-1", PR{URL: "ub"})
	memo := NewRunMemo()
	pa, _ := AsCodeForge[PRForge](memo.CodeForge(a))
	pb, _ := AsCodeForge[PRForge](memo.CodeForge(b))
	for range 2 {
		if url, _, _ := pa.PRForBranch("agent/issue-1"); url != "ua" {
			t.Errorf("first forge PR = %q, want ua", url)
		}
		if url, _, _ := pb.PRForBranch("agent/issue-1"); url != "ub" {
			t.Errorf("second forge PR = %q, want ub", url)
		}
	}
}

func TestRunMemoCodeForgeKeepsOtherCapabilitiesReachable(t *testing.T) {
	cf := NewRunMemo().CodeForge(NewRunURLFake())
	c := ResolveCodeForge(cf)
	if c.PRForge == nil || c.CIRunReporter == nil {
		t.Errorf("ResolveCodeForge through the memo = PRForge %v, CIRunReporter %v; want both", c.PRForge, c.CIRunReporter)
	}
}

func TestRunMemoReadsAPullRequestStateOncePerRun(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoObjectFake(labels)
	f.PullRequests = map[string]PRState{"77": PRMerged, "78": PROpen}
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, labels)
	pr, _ := As[PullRequestReader](it)
	if pr == nil {
		t.Fatal("PullRequestReader lost through the memo")
	}

	for range 2 {
		for num, want := range f.PullRequests {
			if got, err := pr.PullRequestState(num); err != nil || got != want {
				t.Fatalf("PullRequestState(%s) = %v, %v; want %v", num, got, err, want)
			}
		}
	}
	if got := snapshot()[readPull]; got != 2 {
		t.Errorf("reads of %s = %d, want 2: one per distinct pull request", readPull, got)
	}
}

func TestRunMemoDoesNotCacheAPullRequestStateError(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoObjectFake(labels)
	f.PullRequests = map[string]PRState{"77": PRMerged}
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, labels)
	pr, _ := As[PullRequestReader](it)
	if pr == nil {
		t.Fatal("PullRequestReader lost through the memo")
	}

	boom := errors.New("boom")
	f.PullRequestErr = map[string]error{"77": boom}
	if _, err := pr.PullRequestState("77"); !errors.Is(err, boom) {
		t.Errorf("PullRequestState err = %v, want %v", err, boom)
	}
	f.PullRequestErr = nil
	for range 2 {
		if got, err := pr.PullRequestState("77"); err != nil || got != PRMerged {
			t.Errorf("PullRequestState after the error = %v, %v", got, err)
		}
	}
	if got := snapshot()[readPull]; got != 2 {
		t.Errorf("reads = %d, want 2: the failed read, then one that stuck", got)
	}
}

func TestRunMemoAnswersIssueOfAKnownPullRequestWithoutReading(t *testing.T) {
	labels := DispatchLabels{Dispatchable: "ready", InProgress: "wip"}
	f := memoObjectFake(labels)
	f.PullRequests = map[string]PRState{"77": PROpen}
	snapshot, stop := f.CountReads()
	defer stop()
	it := NewRunMemo().Tracker(f, labels)
	pr, _ := As[PullRequestReader](it)
	if pr == nil {
		t.Fatal("PullRequestReader lost through the memo")
	}

	// Before the pull request is known, Issue's refusal is read, not cached.
	if _, err := it.Issue("77"); err == nil {
		t.Fatal("Issue of a pull request succeeded")
	}
	if _, err := pr.PullRequestState("77"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := it.Issue("77"); err == nil {
			t.Error("Issue of a known pull request succeeded")
		}
	}
	if got := snapshot()[readIssue]; got != 1 {
		t.Errorf("issue reads = %d, want 1: only the one before the pull request was known", got)
	}
}
