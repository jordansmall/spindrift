package forge

import (
	"fmt"
	"slices"
	"sync"
)

// RunMemo holds the tracker reads one launcher run has already made, keyed by
// the object read, so a later step of the same run reuses the answer instead of
// crossing to the tracker again. Only successes are kept. It sits above the
// Connectors and serves every Issue Tracker alike. Build one per run and drop
// it with the run: it is never a package global, so nothing it holds outlives
// the run. Nothing invalidates an entry on a write, so it suits a run that only
// reads.
type RunMemo struct {
	mu    sync.Mutex
	lists map[string][]Issue // issues carrying a label -> the list read

	issues  objectCache[Issue]
	routes  objectCache[bool]
	foreign objectCache[Issue]
	deps    objectCache[[]string]
	pulls   objectCache[PRState] // issue-tracker PR states by number
}

// NewRunMemo returns an empty memo for one run.
func NewRunMemo() *RunMemo {
	return &RunMemo{lists: map[string][]Issue{}}
}

// Tracker wraps it so its reads are served from m. labels names the tracker:
// work and research trackers share one memo, and their distinct in-progress
// labels keep their lists and same-numbered issues apart. Writes and every
// other read pass through.
func (m *RunMemo) Tracker(it IssueTracker, labels DispatchLabels) IssueTracker {
	return memoTracker{IssueTracker: it, memo: m, inProgress: labels.Label(InProgress)}
}

// objKey names one object read; scope is the tracker's in-progress label.
type objKey struct{ scope, ref string }

// objectCache holds the successful reads of one kind. Unlike the lists, its
// lock is not held across a read: NewReadiness fans DepsOf out over several
// goroutines, and holding it would serialize them. Two racing first reads of
// one object may both cross; the answers are equal and the later store wins.
type objectCache[V any] struct {
	mu sync.Mutex
	m  map[objKey]V
}

// read returns the stored answer for k, or calls fetch and stores a success. An
// error is returned as-is and never stored, so a later caller reads again.
func (c *objectCache[V]) read(k objKey, clone func(V) V, fetch func() (V, error)) (V, error) {
	c.mu.Lock()
	v, ok := c.m[k]
	c.mu.Unlock()
	if ok {
		return clone(v), nil
	}
	v, err := fetch()
	if err != nil {
		return v, err
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[objKey]V{}
	}
	c.m[k] = clone(v)
	c.mu.Unlock()
	return v, nil
}

func (c *objectCache[V]) has(k objKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.m[k]
	return ok
}

// memoTracker implements Unwrap so optional capabilities still resolve through
// it with As; embedding IssueTracker alone would hide them. It does not
// implement those capabilities itself, which would make every wrapped tracker
// claim them: As resolves each below it and hands the result to decorate, which
// swaps in a memoized wrapper for the ones that read an object.
type memoTracker struct {
	IssueTracker
	memo       *RunMemo
	inProgress string
}

func (t memoTracker) Unwrap() IssueTracker { return t.IssueTracker }

// memoRead serves ref from c, or fetches uncached when the tracker has no
// in-progress label to scope the key by (two such trackers would collide).
func memoRead[V any](t memoTracker, c *objectCache[V], ref string, clone func(V) V, fetch func() (V, error)) (V, error) {
	if t.inProgress == "" {
		return fetch()
	}
	return c.read(objKey{t.inProgress, ref}, clone, fetch)
}

// memoHas reports whether c holds ref under scope, keyed as memoRead keys it.
func memoHas[V any](scope string, c *objectCache[V], ref string) bool {
	return scope != "" && c.has(objKey{scope, ref})
}

func (t memoTracker) Issue(num string) (Issue, error) {
	// The forgetest contract makes PullRequestState error for a plain issue, so
	// a cached success proves num is a pull request, which Issue refuses:
	// answer that without crossing again.
	if memoHas(t.inProgress, &t.memo.pulls, num) {
		return Issue{}, fmt.Errorf("#%s is a pull request, not an issue", num)
	}
	return memoRead(t, &t.memo.issues, num, cloneIssue, func() (Issue, error) { return t.IssueTracker.Issue(num) })
}

// decorate chooses by the pointer type p, never by the dynamic type of *p: a
// bare tracker implements every capability at once.
func (t memoTracker) decorate(p any) {
	switch p := p.(type) {
	case *RouteMatcher:
		*p = memoRouteMatcher{*p, t}
	case *ForeignIssueReader:
		*p = memoForeignIssueReader{*p, t}
	case *NativeDepsReader:
		*p = memoNativeDepsReader{*p, t}
	case *PullRequestReader:
		*p = memoPullRequestReader{*p, t}
	}
}

type memoRouteMatcher struct {
	RouteMatcher
	t memoTracker
}

func (r memoRouteMatcher) MatchesRoute(num string) (bool, error) {
	return memoRead(r.t, &r.t.memo.routes, num, func(b bool) bool { return b },
		func() (bool, error) { return r.RouteMatcher.MatchesRoute(num) })
}

type memoForeignIssueReader struct {
	ForeignIssueReader
	t memoTracker
}

func (r memoForeignIssueReader) ForeignIssue(repo, num string) (Issue, error) {
	return memoRead(r.t, &r.t.memo.foreign, QualifiedRef(repo, num), cloneIssue,
		func() (Issue, error) { return r.ForeignIssueReader.ForeignIssue(repo, num) })
}

type memoNativeDepsReader struct {
	NativeDepsReader
	t memoTracker
}

func (r memoNativeDepsReader) NativeDepsOf(num string) ([]string, error) {
	return memoRead(r.t, &r.t.memo.deps, num, slices.Clone[[]string],
		func() ([]string, error) { return r.NativeDepsReader.NativeDepsOf(num) })
}

type memoPullRequestReader struct {
	PullRequestReader
	t memoTracker
}

func (r memoPullRequestReader) PullRequestState(num string) (PRState, error) {
	return memoRead(r.t, &r.t.memo.pulls, num, func(s PRState) PRState { return s },
		func() (PRState, error) { return r.PullRequestReader.PullRequestState(num) })
}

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

// cloneIssue copies the Issue's Labels, its only slice field, so a caller's
// edit cannot reach what a later step is served.
func cloneIssue(is Issue) Issue {
	is.Labels = slices.Clone(is.Labels)
	return is
}

func cloneIssues(is []Issue) []Issue {
	out := slices.Clone(is)
	for i := range out {
		out[i] = cloneIssue(out[i])
	}
	return out
}

var (
	_ Unwrapper           = memoTracker{}
	_ capabilityDecorator = memoTracker{}
)
