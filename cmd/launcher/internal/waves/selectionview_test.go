package waves

import (
	"slices"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/testutil"
)

// memoView is a Batch carrying a fresh memo view, like the per-pass one
// production builds.
func memoView(fc *forge.Fake, labels forge.DispatchLabels) Batch {
	m := forge.NewRunMemo()
	return Batch{Tracker: m.Tracker(fc, labels), CodeForge: m.CodeForge(fc)}
}

const (
	readIssue      = "/tracker/issue"
	readInProgress = "/tracker/listIssues?state=in-progress"
)

// A drain's selection reads through the batch's view yet picks the same issues.
// Blocker #10 holds back candidates 1, 2 and 6; candidate #5 is also the
// blocker of 4 and 6. Only 3 and 5 are unblocked. The selection reads the
// distinct objects it needs once each: #10 (blocker), #5 (blocker, and its own
// touch-set) and #3 (touch-set) is 3 issue reads, against the live pair's 7
// (10 three times, 5 twice, then touches of 3 and 5). Dispatch's own reads go
// to the live pair either way, so the totals differ by exactly 4.
func TestDispatch_SelectionViewReadsEachObjectOnce(t *testing.T) {
	run := func(withView bool) (dispatched []string, issueReads int) {
		c := baseConfig()
		c.MaxParallel = 1
		c.OverlapGate = "defer"
		label := "agent-trigger"
		labels := dispatchLabels(c, label)
		fc := forge.NewFake(labels)
		for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
			fc.SetIssue(forge.Issue{Number: n, Labels: []string{label}})
		}
		fc.SetIssue(forge.Issue{Number: "10", State: "OPEN"})
		snapshot, stop := fc.CountReads()
		defer stop()

		in := Input{Origin: OriginDiscovered, Batch: Batch{
			Issues: numberedIssues("1", "2", "3", "4", "5", "6"),
			Edges:  map[string][]string{"1": {"10"}, "2": {"10"}, "4": {"5"}, "6": {"10", "5"}},
		}}
		if withView {
			v := memoView(fc, labels)
			in.Tracker, in.CodeForge = v.Tracker, v.CodeForge
		}
		fr := runner.NewFake()
		dir := tempLogDir(t)
		claimer := NewLabelClaimer(fc, label, testInProgressLabel)
		testutil.CaptureStdout(t, func() {
			if err := Dispatch(c, nil, fc, fc, dir, testFactory(t, dir, fr), newSettle(fc, fc), in, claimer); err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
		})
		for _, call := range fr.RunCalls {
			dispatched = append(dispatched, call.Issue)
		}
		slices.Sort(dispatched) // Boxes launch concurrently; selection order is not observable here.
		return dispatched, snapshot()[readIssue]
	}

	live, liveReads := run(false)
	viewed, viewReads := run(true)
	if want := []string{"3", "5"}; !slices.Equal(live, want) || !slices.Equal(viewed, want) {
		t.Errorf("dispatched live=%v viewed=%v, want %v for both", live, viewed, want)
	}
	if got := liveReads - viewReads; got != 4 {
		t.Errorf("issue reads live=%d viewed=%d, saved %d, want the view to save exactly 4", liveReads, viewReads, got)
	}
}

// The claim's own freshness check must reach the Connector: a rival that wins
// #1 after selection read it through the view is not served a cached "still
// dispatchable". OverlapGate "defer" makes selection read #1's touch-set through
// the view, so the rival's write lands between that read and the claim.
func TestRunContinuous_SelectionViewNeverHidesARivalClaim(t *testing.T) {
	c := baseConfig()
	c.MaxParallel = 1
	c.OverlapGate = "defer"
	label := "agent-trigger"
	labels := dispatchLabels(c, label)
	fc := forge.NewFake(labels)
	body := "## Touches\n- lib/a.nix"
	fc.SetIssue(forge.Issue{Number: "1", Body: body, Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "2", Body: "## Touches\n- lib/b.nix", Labels: []string{label}})
	snapshot, stop := fc.CountReads()
	defer stop()

	var readsBeforeRival, readsBeforeClaim, readsAfterClaim int
	claimer := &aroundClaimer{Claimer: NewLabelClaimer(fc, label, labels.InProgress), num: "1",
		before: func() {
			readsBeforeRival = snapshot()[readIssue]
			fc.SetIssue(forge.Issue{Number: "1", Body: body, Labels: []string{testInProgressLabel}})
			readsBeforeClaim = snapshot()[readIssue]
		},
		after: func() { readsAfterClaim = snapshot()[readIssue] },
	}

	fr := runner.NewFake()
	dir := tempLogDir(t)
	fresh := func() (bool, bool, string) { return true, true, "fresh" }
	testutil.CaptureStdout(t, func() {
		if err := RunContinuous(c, nil, fc, fc, testFactory(t, dir, fr), newSettle(fc, fc), forgeQueueOver(fc, c, label, dir, claimer, true), fresh); err != nil {
			t.Fatalf("RunContinuous: %v", err)
		}
	})

	if len(fr.RunCalls) != 1 || fr.RunCalls[0].Issue != "2" {
		t.Fatalf("RunCalls = %v, want only issue 2 (the rival owns #1)", fr.RunCalls)
	}
	if readsBeforeRival == 0 {
		t.Error("selection read no issue before the rival wrote; the test pins nothing")
	}
	// The guarantee rests on writes passing through the view: the fresh check
	// runs inside the tracker's own TransitionState, so this pins the claim
	// path, not the memo.
	if readsAfterClaim <= readsBeforeClaim {
		t.Errorf("issue reads across Claim(1) = %d -> %d, want the claim's freshness check to reach the Connector", readsBeforeClaim, readsAfterClaim)
	}
}

// aroundClaimer runs before and after the delegate's first Claim of num.
type aroundClaimer struct {
	Claimer
	num           string
	before, after func()
	once          sync.Once
}

func (a *aroundClaimer) Claim(num string) error {
	first := false
	if num == a.num {
		a.once.Do(func() { first = true })
	}
	if !first {
		return a.Claimer.Claim(num)
	}
	a.before()
	defer a.after()
	return a.Claimer.Claim(num)
}

// Each refill's overlap check sees the run's own earlier claims: #B touches
// what #A touches, so B waits until A's Box has ended even though both fit in
// MaxParallel. A view cached from before A's claim would launch them together.
func TestRunContinuous_SelectionViewSeesTheRunsOwnClaims(t *testing.T) {
	c := baseConfig()
	c.MaxParallel = 2
	c.OverlapGate = "defer"
	label := "agent-trigger"
	fc := forge.NewFake(dispatchLabels(c, label))
	body := "## Touches\n- lib/foo.nix"
	fc.SetIssue(forge.Issue{Number: "1", Body: body, Labels: []string{label}})
	fc.SetIssue(forge.Issue{Number: "2", Body: body, Labels: []string{label}})
	snapshot, stop := fc.CountReads()
	defer stop()

	var mu sync.Mutex
	var events []string
	log := func(e string) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	}
	fr := runner.NewFake()
	fr.RunFunc = func(b runner.Box) error {
		log("start " + b.Issue)
		if b.Issue == "1" {
			// Hold #1 until the second refill has listed in-progress (so its overlap
			// snapshot holds #1), keeping #2 waiting when #1 ends.
			for deadline := time.Now().Add(5 * time.Second); snapshot()[readInProgress] < 2 && time.Now().Before(deadline); {
				time.Sleep(5 * time.Millisecond)
			}
		}
		log("end " + b.Issue)
		return nil
	}

	dir := tempLogDir(t)
	fresh := func() (bool, bool, string) { return true, true, "fresh" }
	testutil.CaptureStdout(t, func() {
		if err := RunContinuous(c, nil, fc, fc, testFactory(t, dir, fr), newSettle(fc, fc), forgeQueueOver(fc, c, label, dir, NewLabelClaimer(fc, label, testInProgressLabel), true), fresh); err != nil {
			t.Fatalf("RunContinuous: %v", err)
		}
	})

	if want := []string{"start 1", "end 1", "start 2", "end 2"}; !slices.Equal(events, want) {
		t.Errorf("events = %v, want %v", events, want)
	}
}
