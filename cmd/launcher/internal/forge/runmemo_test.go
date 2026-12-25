package forge

import (
	"errors"
	"slices"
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
