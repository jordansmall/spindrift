package main

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/forge"
)

// completionHangGuard is the timeout for tests that assert what completion
// returns, not how fast: the Fake's first read compiles its WASM Connector,
// which on a cold cache and a loaded core outlasts a second.
const completionHangGuard = time.Minute

// The completion helper must list only issues carrying the tracker's
// Dispatchable label, the same candidate set that dispatch, preview and
// recover discovery use (issue #556).
func TestDiscoverCompletionIssues_ReturnsDispatchableIssues(t *testing.T) {
	f := forge.NewFake(testDispatchLabels)
	f.SetIssue(forge.Issue{Number: "12", Title: "Fix the thing", State: forge.IssueOpen, Labels: []string{"ready-for-agent"}})
	f.SetIssue(forge.Issue{Number: "13", Title: "In progress already", State: forge.IssueOpen, Labels: []string{"agent-in-progress"}})

	got := discoverCompletionIssues(f, completionHangGuard)

	want := []issue{{number: "12", title: "Fix the thing"}}
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("discoverCompletionIssues() = %+v, want %+v", got, want)
	}
}

// The completion path has never printed priority (printCompletionIssues
// writes number and title only), so issue #2925 pins the drop to zero as
// deliberate rather than an accident of an unread field.
func TestDiscoverCompletionIssues_DropsPriority(t *testing.T) {
	f := forge.NewFake(testDispatchLabels)
	f.SetIssue(forge.Issue{Number: "12", Title: "Fix the thing", State: forge.IssueOpen, Labels: []string{"ready-for-agent", "agent-priority-high"}})

	got := discoverCompletionIssues(f, completionHangGuard)

	want := []issue{{number: "12", title: "Fix the thing", priority: forge.PriorityNormal}}
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("discoverCompletionIssues() = %+v, want %+v (priority dropped to zero value)", got, want)
	}
}

// discoverCompletionIssues must turn a tracker error into zero candidates
// rather than return it, because a shell mid-<TAB> has nowhere to show it
// (issue #556 acceptance: "never an error, never a hang").
func TestDiscoverCompletionIssues_TrackerError_ReturnsEmpty(t *testing.T) {
	f := forge.NewFake(testDispatchLabels)
	f.ListIssuesErr = forge.ErrAuthFailure

	got := discoverCompletionIssues(f, completionHangGuard)

	if len(got) != 0 {
		t.Errorf("discoverCompletionIssues() = %+v, want empty", got)
	}
}

// slowTracker's ListIssues blocks for delay, standing in for a slow gh or
// Jira query. Production adapters shell out with no context, so
// discoverCompletionIssues has to bound the wait itself.
type slowTracker struct {
	forge.IssueTracker
	delay time.Duration
}

func (s slowTracker) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	time.Sleep(s.delay)
	return []forge.Issue{{Number: "99", Title: "too slow to matter"}}, nil
}

// A query that outlives timeout must return empty in roughly timeout, not
// the full query duration, so a hung tracker cannot stall an interactive
// shell's tab-completion (issue #556).
func TestDiscoverCompletionIssues_SlowTracker_BoundedByTimeout(t *testing.T) {
	// timeout and delay are far apart and the ceiling is well under delay,
	// so scheduler jitter on a loaded CI runner does not fail this test.
	slow := slowTracker{delay: 2 * time.Second}
	timeout := 30 * time.Millisecond
	ceiling := 500 * time.Millisecond

	start := time.Now()
	got := discoverCompletionIssues(slow, timeout)
	elapsed := time.Since(start)

	if len(got) != 0 {
		t.Errorf("discoverCompletionIssues() = %+v, want empty", got)
	}
	if elapsed >= ceiling {
		t.Errorf("discoverCompletionIssues() took %s, want well under the %s tracker delay", elapsed, slow.delay)
	}
}

// The `__complete-issues` stdout contract is one `<number>\t<title>` line
// per candidate, in discovery order. fish's `complete -a` splits a
// tab-separated candidate into value and description, so the fish renderer
// (issue #556) passes this output through with no shell-side parsing.
func TestPrintCompletionIssues_TabSeparatedNumberAndTitle(t *testing.T) {
	f := forge.NewFake(testDispatchLabels)
	f.SetIssue(forge.Issue{Number: "12", Title: "Fix the thing", State: forge.IssueOpen, Labels: []string{"ready-for-agent"}})

	var buf bytes.Buffer
	printCompletionIssues(&buf, f, completionHangGuard)

	if got, want := buf.String(), "12\tFix the thing\n"; got != want {
		t.Errorf("printCompletionIssues() wrote %q, want %q", got, want)
	}
}

// pageTracker stands in for the Connector tracker: it offers the one-page
// Dispatchable read, and its pool read blocks until release closes, standing
// in for ten sequential Connector pages that outlast the completion timeout.
type pageTracker struct {
	forge.IssueTracker
	page      []forge.Issue
	release   <-chan struct{}
	pageCalls atomic.Int32
	listCalls atomic.Int32
}

func (p *pageTracker) ListDispatchablePage() ([]forge.Issue, error) {
	p.pageCalls.Add(1)
	return p.page, nil
}

func (p *pageTracker) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	p.listCalls.Add(1)
	<-p.release
	return nil, nil
}

// unwrapLayer embeds forge.IssueTracker, so it hides pageTracker's capability from a
// bare type assertion; only forge.As, following Unwrap, finds it.
type unwrapLayer struct{ forge.IssueTracker }

func (l unwrapLayer) Unwrap() forge.IssueTracker { return l.IssueTracker }

// With the real production bound, completion must read one page, not the pool:
// a pool read slower than completeIssuesTimeout would print nothing.
func TestPrintCompletionIssues_PageLister_ReadsOnePage(t *testing.T) {
	cases := []struct {
		name string
		wrap func(*testing.T, *pageTracker) forge.IssueTracker
	}{
		{"bare", func(_ *testing.T, p *pageTracker) forge.IssueTracker { return p }},
		{"wrapped", func(t *testing.T, p *pageTracker) forge.IssueTracker {
			wrapped := unwrapLayer{p}
			if _, ok := forge.IssueTracker(wrapped).(forge.DispatchablePageLister); ok {
				t.Fatal("unwrapLayer exposes the capability to a bare type assertion; the case would not prove forge.As")
			}
			return wrapped
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &pageTracker{
				page:    []forge.Issue{{Number: "12", Title: "Fix the thing"}},
				release: t.Context().Done(),
			}

			var buf bytes.Buffer
			printCompletionIssues(&buf, tc.wrap(t, p), completeIssuesTimeout)

			if p.pageCalls.Load() != 1 || p.listCalls.Load() != 0 {
				t.Errorf("page reads = %d, ListIssues calls = %d, want 1 and 0", p.pageCalls.Load(), p.listCalls.Load())
			}
			if got, want := buf.String(), "12\tFix the thing\n"; got != want {
				t.Errorf("printCompletionIssues() wrote %q, want %q", got, want)
			}
		})
	}
}

// The fake offers no page read, so the other completion tests cover the
// ListIssues fallback only while this holds.
func TestFake_IsNotADispatchablePageLister(t *testing.T) {
	var it forge.IssueTracker = forge.NewFake(testDispatchLabels)
	if _, ok := forge.As[forge.DispatchablePageLister](it); ok {
		t.Error("forge.NewFake implements DispatchablePageLister; fallback tests no longer cover ListIssues")
	}
}
