package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"testing"

	"spindrift.dev/launcher/internal/connectortest"
	"spindrift.dev/launcher/internal/connectortracker/connectortrackertest"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
	"spindrift.dev/launcher/internal/testutil"
)

// seedPriorityPool seeds a Connector tracker, not forge.Fake (which never
// truncates), with lowCount agent-priority-low Dispatchable issues
// (#1..lowCount), normalCount unlabelled-priority ones after them and, when
// withHigh, a newest agent-priority-high one (#7819).
func seedPriorityPool(t *testing.T, lowCount, normalCount int, withHigh bool) forge.IssueTracker {
	t.Helper()
	h := connectortrackertest.New(t, connectortest.Connector{
		Wasm:   connectortest.FixtureWasm(t, "tracker-writes.wasm"),
		Routes: connectortest.RoutePerMethod("tracker.example", http.MethodGet, http.MethodPost, http.MethodDelete),
	})
	seed := func(n int, extra ...string) {
		h.SeedIssue(forge.Issue{Number: strconv.Itoa(n), Title: fmt.Sprintf("issue %d", n), Labels: extra})
		h.(forgetest.StateSeeder).SeedState(strconv.Itoa(n), forge.Dispatchable)
	}
	for n := 1; n <= lowCount; n++ {
		seed(n, "agent-priority-low")
	}
	for n := lowCount + 1; n <= lowCount+normalCount; n++ {
		seed(n)
	}
	if withHigh {
		seed(lowCount+normalCount+1, "agent-priority-high")
	}
	return h.Tracker()
}

// Discovery hands readinessFor the head of the priority-sorted pool, so the
// DepsOf fan-out is bounded by ResultPageLimit without hiding newer
// higher-priority issues behind older Low ones.
func TestQueryOpenIssues_PrioritySortsTheWholePoolThenCutsToResultPageLimit(t *testing.T) {
	c := baseConfig()
	c.Label = "ready-for-agent"
	tr := seedPriorityPool(t, 100, 50, true)

	issues, _, err := queryOpenIssues(c, tr)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != forge.ResultPageLimit {
		t.Fatalf("got %d candidates, want the %d-issue window", len(issues), forge.ResultPageLimit)
	}
	// #151 high, then Normal #101..#150, then the oldest 49 Low issues.
	last := issues[forge.ResultPageLimit-1].number
	if issues[0].number != "151" || issues[1].number != "101" || issues[50].number != "150" || issues[51].number != "1" || last != "49" {
		t.Errorf("window = %s, %s ... %s, %s ... %s, want #151, #101 ... #150, #1 ... #49", issues[0].number, issues[1].number, issues[50].number, issues[51].number, last)
	}
}

// The first dispatched issue is the highest-priority one in the whole pool,
// not the highest-priority one among the oldest ResultPageLimit.
func TestDispatch_PriorityOrdersWholePoolBeforeTheCandidateCut(t *testing.T) {
	cases := []struct {
		name       string
		withHigh   bool
		continuous bool
		want       string
	}{
		{"drain, normal beats older low", false, false, "101"},
		{"continuous, normal beats older low", false, true, "101"},
		{"drain, newest high first", true, false, "151"},
		{"continuous, newest high first", true, true, "151"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := baseConfig()
			c.Label = "ready-for-agent"
			c.runnerKind = "bwrap"
			c.MaxParallel = 1
			if tc.continuous {
				c.ContinuousDispatch = true
			} else {
				c.MaxJobs = 1
			}
			dir := tempCheckoutLogDir(t)
			fc := forge.NewFake(testDispatchLabels)
			tr := &emptiesAfterFirstRun{IssueTracker: seedPriorityPool(t, 100, 50, tc.withHigh)}
			fr := runner.NewFake()
			fr.RunFunc = func(runner.Box) error { tr.drained.Store(true); return nil }
			lc := &launchContext{
				config:       c,
				pwd:          dir,
				issueTracker: tr,
				codeForge:    fc,
				factory:      testFactory(t, dir, fr),
				merge:        settle.NewFake(),
				terminated:   terminate.NewRegistry(),
			}
			testutil.CaptureStdout(t, func() { runExitCode(lc, os.Stdout, io.Discard) })
			if len(fr.RunCalls) == 0 || fr.RunCalls[0].Issue != tc.want {
				t.Fatalf("RunCalls = %v, want first dispatched #%s", fr.RunCalls, tc.want)
			}
		})
	}
}

// emptiesAfterFirstRun reports no Dispatchable issues once the first Box has
// run, so a continuous refill ends after the dispatch under test instead of
// draining the whole seeded pool through the Connector.
type emptiesAfterFirstRun struct {
	forge.IssueTracker
	drained atomic.Bool
}

func (e *emptiesAfterFirstRun) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	if state == forge.Dispatchable && e.drained.Load() {
		return nil, nil
	}
	return e.IssueTracker.ListIssues(state)
}
