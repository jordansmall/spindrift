package main

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/waves"
)

// selectionFixture stages the graph the selection-read tests share, on route
// team-a:
//
//	#1 #2  ready, both blocked by the shared open blocker #5 (not ready)
//	#3 #4  ready; #3 is also #4's blocker
//	#6     ready, unblocked
func selectionFixture() (*forge.Fake, config) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	c.MaxParallel = 1
	c.IssueRoute = "label=" + demandRouteLabel
	fc := forge.NewFake(dispatchLabels(c))
	fc.Route = forge.Route{{Kind: forge.RouteKindLabel, Value: demandRouteLabel}}
	for _, n := range []string{"1", "2", "3", "4", "6"} {
		fc.SetIssue(forge.Issue{Number: n, Labels: []string{c.Label, demandRouteLabel}})
	}
	fc.SetIssue(forge.Issue{Number: "5", Labels: []string{demandRouteLabel}})
	fc.NativeDeps = map[string][]string{"1": {"5"}, "2": {"5"}, "4": {"3"}}
	return fc, c
}

// dispatchedSet is what fr ran, sorted: the Runs of one wave are concurrent, so
// their order is not stable.
func dispatchedSet(fr *runner.Fake) []string {
	var got []string
	for _, call := range fr.RunCalls {
		got = append(got, call.Issue)
	}
	slices.Sort(got)
	return got
}

// selectiveReads runs a selective dispatch of nums over the fixture and returns
// what it dispatched and the Connector reads it cost.
func selectiveReads(t *testing.T, nums ...string) ([]string, map[string]int) {
	t.Helper()
	fc, c := selectionFixture()
	fr := runner.NewFake()
	dir := tempLogDir(t)
	f := testFactory(t, dir, fr)
	s := testNewSettle(c, fc, testWired(fc), fc)
	reads, stop := fc.CountReads()
	defer stop()
	err := selectiveListDispatch(c, fc, fc, capsFor(fc, fc), dir, f, s, s.Registry(), nums, false, true, &bytes.Buffer{}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("selectiveListDispatch: %v", err)
	}
	return dispatchedSet(fr), reads()
}

// A selective dispatch reads each distinct object once while it chooses. Where
// the blockers sit (#5 shared by #1 and #2, #3 both a candidate and #4's
// blocker) is what the unmemoized walk read repeatedly.
func TestSelectiveListDispatchSelectionReadsEachObjectOnce(t *testing.T) {
	// Nothing dispatches, so every read is selection's. Each count is the
	// number of distinct objects of that kind:
	//   issue 3: the candidates #1 and #2, and their shared blocker #5
	//   route 2: the candidates #1 and #2
	//   nativeDeps 2: the candidates #1 and #2
	//   prsForBranch 1: the blocker #5 (before: once per dependent, twice over)
	t.Run("all evicted", func(t *testing.T) {
		got, reads := selectiveReads(t, "1", "2")
		want := map[string]int{
			"/forge/prsForBranch":      1,
			"/tracker/issue":           3,
			"/tracker/issue?for=route": 2,
			"/tracker/nativeDeps":      2,
		}
		if len(got) != 0 || !maps.Equal(reads, want) {
			t.Errorf("dispatched %v, reads = %#v, want none dispatched and %#v", got, reads, want)
		}
	})

	// #1 and #2 are evicted behind the open #5; #4 waits on #3, which the fake
	// runner never completes, so #3 and #6 run.
	//   issue 10: 6 distinct selection reads (the candidates #1 #2 #3 #4 #6 and
	//     the blocker #5) plus 4 the claims of #3 and #6 make live
	//   route 5, nativeDeps 5: the candidates #1 #2 #3 #4 #6
	//   prsForBranch 2: the distinct blockers #5 and #3
	//   prsForBranch?open=1 2: the claims, live
	t.Run("claims two", func(t *testing.T) {
		got, reads := selectiveReads(t, "1", "2", "3", "4", "6")
		want := map[string]int{
			"/forge/prsForBranch":        2,
			"/forge/prsForBranch?open=1": 2,
			"/tracker/issue":             10,
			"/tracker/issue?for=route":   5,
			"/tracker/nativeDeps":        5,
		}
		if !slices.Equal(got, []string{"3", "6"}) || !maps.Equal(reads, want) {
			t.Errorf("dispatched %v, reads = %#v, want [3 6] and %#v", got, reads, want)
		}
	})
}

// drainReads runs the one-shot drain over the fixture, with every issue not in
// only stripped of its dispatch label, and returns the order it dispatched and
// the Connector reads it cost.
func drainReads(t *testing.T, only ...string) ([]string, map[string]int) {
	t.Helper()
	fc, c := selectionFixture()
	c = applyDispatchKind(c, dispatchkind.Work)
	c.Label = "ready-for-agent"
	c.runnerKind = "bwrap"
	for _, n := range []string{"1", "2", "3", "4", "6"} {
		if !slices.Contains(only, n) {
			fc.SetIssue(forge.Issue{Number: n})
		}
	}
	dir := tempLogDir(t)
	fr := runner.NewFake()
	lc := &launchContext{config: c, pwd: dir, issueTracker: fc, codeForge: fc, factory: testFactory(t, dir, fr), merge: settle.NewFake(), terminated: terminate.NewRegistry()}
	reads, stop := fc.CountReads()
	defer stop()
	if err := run(lc, io.Discard, io.Discard); err != nil && !errors.Is(err, waves.ErrOpenNoneDispatchable) {
		t.Fatalf("run: %v", err)
	}
	var order []string
	for _, call := range fr.RunCalls {
		order = append(order, call.Issue)
	}
	return order, reads()
}

// The one-shot drain reads each distinct object once while it chooses, and
// chooses what it chose before.
func TestRunDrainSelectionReadsEachObjectOnce(t *testing.T) {
	// Nothing dispatches, so every read is selection's:
	//   issue 1, prsForBranch 1: the blocker #5, shared by #1 and #2
	//   nativeDeps 2: the candidates #1 and #2
	//   the dispatchable list 1
	t.Run("all held", func(t *testing.T) {
		got, reads := drainReads(t, "1", "2")
		want := map[string]int{
			"/forge/prsForBranch":                    1,
			"/tracker/issue":                         1,
			"/tracker/listIssues?state=dispatchable": 1,
			"/tracker/nativeDeps":                    2,
		}
		if len(got) != 0 || !maps.Equal(reads, want) {
			t.Errorf("dispatched %v, reads = %#v, want none dispatched and %#v", got, reads, want)
		}
	})

	// #1 and #2 are held by #5 and #4 by #3, which the fake runner never
	// completes, so #6 then #3 run.
	//   issue 5: the blocker #5 once, plus 4 the claims of #6 and #3 make live
	//   prsForBranch 2: the distinct blockers #5 and #3
	//   nativeDeps 5: the candidates #1 #2 #3 #4 #6
	t.Run("claims two", func(t *testing.T) {
		got, reads := drainReads(t, "1", "2", "3", "4", "6")
		want := map[string]int{
			"/forge/prsForBranch":                    2,
			"/tracker/issue":                         5,
			"/tracker/listIssues?state=dispatchable": 1,
			"/tracker/nativeDeps":                    5,
		}
		if !slices.Equal(got, []string{"6", "3"}) || !maps.Equal(reads, want) {
			t.Errorf("dispatched %v, reads = %#v, want [6 3] and %#v", got, reads, want)
		}
	})
}

// continuousReads runs the continuous drain over the fixture, with every issue
// not in only stripped of its dispatch label, and returns the order it
// dispatched and the Connector reads it cost.
func continuousReads(t *testing.T, only ...string) ([]string, map[string]int) {
	t.Helper()
	fc, c := selectionFixture()
	c = applyDispatchKind(c, dispatchkind.Work)
	c.Label = "ready-for-agent"
	c.runnerKind = "bwrap"
	c.ContinuousDispatch = true
	for _, n := range []string{"1", "2", "3", "4", "6"} {
		if !slices.Contains(only, n) {
			fc.SetIssue(forge.Issue{Number: n})
		}
	}
	dir := tempCheckoutLogDir(t)
	fr := runner.NewFake()
	lc := &launchContext{config: c, pwd: dir, issueTracker: fc, codeForge: fc, factory: testFactory(t, dir, fr), merge: settle.NewFake(), terminated: terminate.NewRegistry()}
	reads, stop := fc.CountReads()
	defer stop()
	if err := run(lc, io.Discard, io.Discard); err != nil && !errors.Is(err, waves.ErrOpenNoneDispatchable) {
		t.Fatalf("run: %v", err)
	}
	var order []string
	for _, call := range fr.RunCalls {
		order = append(order, call.Issue)
	}
	return order, reads()
}

// A continuous poll reads each distinct object once, and each poll reads anew.
func TestRunContinuousSelectionReadsEachObjectOncePerPoll(t *testing.T) {
	// One poll finds nothing dispatchable, so every read is that poll's:
	//   issue 1, prsForBranch 1: the blocker #5, shared by #1 and #2
	//   nativeDeps 2: the candidates #1 and #2
	t.Run("all held", func(t *testing.T) {
		got, reads := continuousReads(t, "1", "2")
		want := map[string]int{
			"/forge/prsForBranch":                    1,
			"/tracker/issue":                         1,
			"/tracker/listIssues?state=dispatchable": 1,
			"/tracker/nativeDeps":                    2,
		}
		if len(got) != 0 || !maps.Equal(reads, want) {
			t.Errorf("dispatched %v, reads = %#v, want none dispatched and %#v", got, reads, want)
		}
	})

	// The refill after #3 and #6 were claimed must see what the wave changed,
	// so a poll never reuses the last one's reads: a memo shared across polls
	// would read each of the five candidates' dependencies once, 5 in all.
	t.Run("a memo does not outlive its poll", func(t *testing.T) {
		got, reads := continuousReads(t, "1", "2", "3", "4", "6")
		if !slices.Equal(got, []string{"3", "6"}) {
			t.Errorf("dispatched %v, want [3 6]", got)
		}
		// Three polls (the dispatchable list 3), each reading anew: the candidates'
		// nativeDeps summed over the polls is 12, where one memo shared across them
		// would read each of the five once. The issue reads include the claims' own.
		want := map[string]int{
			"/forge/prsForBranch":                    5,
			"/tracker/issue":                         10,
			"/tracker/listIssues?state=dispatchable": 3,
			"/tracker/nativeDeps":                    12,
		}
		if !maps.Equal(reads, want) {
			t.Errorf("reads = %#v, want %#v", reads, want)
		}
	})
}
