package forge

import (
	"maps"
	"testing"
)

func TestCountReadsKeysEachDemandReadKindApart(t *testing.T) {
	f := NewFake(DispatchLabels{Dispatchable: "ready", InProgress: "wip"})
	f.SetIssue(Issue{Number: "1", Labels: []string{"ready"}})
	f.SetPR("b", PR{URL: "u"})
	snapshot, stop := f.CountReads()
	defer stop()

	reads := []func() error{
		func() error { _, err := f.ListIssues(InProgress); return err },
		func() error { _, err := f.ListIssues(InProgress); return err },
		func() error { _, err := f.ListIssues(Dispatchable); return err },
		func() error { _, err := f.CountReady(false); return err },
		func() error { _, err := f.Issue("1"); return err },
		func() error { _, err := f.MatchesRoute("1"); return err },
		func() error { _, err := f.ForeignIssue("o/r", "2"); return err },
		func() error { _, err := f.NativeDepsOf("1"); return err },
		func() error { _, err := f.BlocksOf("1"); return err },
		func() error { _, err := f.SubIssuesOf("1"); return err },
		func() error { _, _, err := f.PRForBranch("b"); return err },
		func() error { _, err := f.PRState("u"); return err },
		func() error { _, err := f.ListPRFiles("u"); return err },
		func() error {
			_, err := f.AsLabeledBacklogListed().(LabeledBacklogLister).ListIssuesWithLabels(IssueOpen, []string{"x"})
			return err
		},
	}
	for _, read := range reads {
		_ = read() // a not-found answer still crosses; only the crossing is counted
	}

	want := map[string]int{
		"/tracker/listIssues?state=in-progress":  2,
		"/tracker/listIssues?state=dispatchable": 1,
		"/tracker/listIssues?count=ready":        1,
		"/tracker/issue":                         1,
		"/tracker/issue?for=route":               1,
		"/tracker/foreignIssue":                  1,
		"/tracker/nativeDeps":                    1,
		"/tracker/blocks":                        1,
		"/tracker/subIssues":                     1,
		"/forge/prsForBranch":                    1,
		"/forge/pr":                              1,
		"/forge/files":                           1,
		"/tracker/labeledIssues":                 1,
	}
	if got := snapshot(); !maps.Equal(got, want) {
		t.Errorf("counts = %v, want %v", got, want)
	}
}

func TestCountReadsSkipsWritesAndStopEndsCounting(t *testing.T) {
	f := NewFake(DispatchLabels{Dispatchable: "ready", InProgress: "wip"})
	f.SetIssue(Issue{Number: "1", Labels: []string{"ready"}})
	snapshot, stop := f.CountReads()
	if err := f.TransitionState("1", Dispatchable, InProgress); err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"/tracker/issue": 1}
	if got := snapshot(); !maps.Equal(got, want) {
		t.Errorf("counts after a write = %v, want only the write's own read %v", got, want)
	}
	stop()
	_, _ = f.Issue("1")
	if got := snapshot(); !maps.Equal(got, want) {
		t.Errorf("counts after stop = %v, want unchanged %v", got, want)
	}
}

func TestAsLabeledBacklogListedUnwrapsAndLeavesTheBareFakeWithoutLister(t *testing.T) {
	f := NewFake(DispatchLabels{Dispatchable: "ready"})
	it := f.AsLabeledBacklogListed()
	if _, ok := As[LabeledBacklogLister](it); !ok {
		t.Fatal("shape has no LabeledBacklogLister")
	}
	if _, ok := As[IssueUnlabeler](it); !ok {
		t.Error("shape hides the Fake's IssueUnlabeler")
	}
	if _, ok := As[LabeledBacklogLister](f); ok {
		t.Error("bare Fake gained LabeledBacklogLister")
	}
}

func TestCountReadsNestsAndStopRestoresTheOuterCount(t *testing.T) {
	f := NewFake(DispatchLabels{Dispatchable: "ready"})
	f.SetIssue(Issue{Number: "1", Labels: []string{"ready"}})
	outer, stopOuter := f.CountReads()
	defer stopOuter()
	inner, stopInner := f.CountReads()

	_, _ = f.Issue("1")
	if got, want := inner(), map[string]int{"/tracker/issue": 1}; !maps.Equal(got, want) {
		t.Errorf("inner counts = %v, want %v", got, want)
	}
	if got, want := outer(), map[string]int{"/tracker/issue": 1}; !maps.Equal(got, want) {
		t.Errorf("outer counts while nested = %v, want %v", got, want)
	}

	stopInner()
	_, _ = f.Issue("1")
	if got, want := inner(), map[string]int{"/tracker/issue": 1}; !maps.Equal(got, want) {
		t.Errorf("inner counts after its stop = %v, want unchanged %v", got, want)
	}
	if got, want := outer(), map[string]int{"/tracker/issue": 2}; !maps.Equal(got, want) {
		t.Errorf("outer counts after the inner stop = %v, want %v", got, want)
	}
}
