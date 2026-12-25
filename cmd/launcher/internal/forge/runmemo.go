package forge

import (
	"slices"
	"sync"
)

// RunMemo holds the tracker reads one launcher run has already made, keyed by
// the object read, so a later step of the same run reuses the answer instead of
// crossing to the tracker again. It sits above the Connectors and serves every
// Issue Tracker alike. Build one per run and drop it with the run: it is never
// a package global, so nothing it holds outlives the run.
type RunMemo struct {
	mu    sync.Mutex
	lists map[string][]Issue // issues carrying a label -> the list read
}

// NewRunMemo returns an empty memo for one run.
func NewRunMemo() *RunMemo {
	return &RunMemo{lists: map[string][]Issue{}}
}

// Tracker wraps it so its in-progress list is served from m. labels names that
// list; work and research trackers share one memo and their distinct labels
// keep their lists apart. Every other read and every write passes through.
func (m *RunMemo) Tracker(it IssueTracker, labels DispatchLabels) IssueTracker {
	return memoTracker{IssueTracker: it, memo: m, inProgress: labels.Label(InProgress)}
}

// memoTracker implements Unwrap so optional capabilities still resolve through
// it with As; embedding IssueTracker alone would hide them. Because As follows
// Unwrap, a capability resolves to the bare tracker, so one that lists the
// in-progress set would bypass the memo.
type memoTracker struct {
	IssueTracker
	memo       *RunMemo
	inProgress string
}

func (t memoTracker) Unwrap() IssueTracker { return t.IssueTracker }

func (t memoTracker) ListIssues(state DispatchState) ([]Issue, error) {
	if state != InProgress || t.inProgress == "" {
		return t.IssueTracker.ListIssues(state)
	}
	m := t.memo
	// Held across the tracker read on purpose: a concurrent caller waits for the
	// first read rather than repeating it, at the cost of serializing reads for
	// different labels (Demand reads sequentially).
	m.mu.Lock()
	defer m.mu.Unlock()
	if is, ok := m.lists[t.inProgress]; ok {
		return cloneIssues(is), nil
	}
	is, err := t.IssueTracker.ListIssues(state)
	if err != nil {
		return nil, err
	}
	m.lists[t.inProgress] = cloneIssues(is)
	return cloneIssues(is), nil
}

// cloneIssues copies the slice and each Issue's Labels, the only slice field,
// so a caller's edit cannot reach what a later step is served.
func cloneIssues(is []Issue) []Issue {
	out := slices.Clone(is)
	for i := range out {
		out[i].Labels = slices.Clone(out[i].Labels)
	}
	return out
}

var _ Unwrapper = memoTracker{}
