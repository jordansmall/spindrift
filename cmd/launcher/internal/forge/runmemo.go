package forge

import (
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
)

// RunMemo holds the tracker reads one launcher run has already made, keyed by
// the object read, so a later step of the same run reuses the answer instead of
// crossing to the tracker again. Only successes are kept. It sits above the
// Connectors and serves every Issue Tracker alike. Build one per read-only phase
// (a run's Demand probe, or one dispatch selection pass) and drop it with that
// phase: it is never a package global, so nothing it holds outlives the phase.
// Nothing invalidates an entry on a write, so it must not serve a read that
// follows a write.
type RunMemo struct {
	mu    sync.Mutex
	lists map[string][]Issue // issues carrying a label -> the list read

	issues          objectCache[Issue]
	routes          objectCache[bool]
	foreign         objectCache[Issue]
	deps            objectCache[[]string]
	trackerPRStates objectCache[PRState]

	codeForges atomic.Int64 // CodeForge wrappers handed out, to scope each apart
	prBranches objectCache[branchPR]
	prStates   objectCache[PRState]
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

// memoRead serves ref from c, or fetches uncached when there is no scope to
// key by (two such trackers would collide).
func memoRead[V any](scope string, c *objectCache[V], ref string, clone func(V) V, fetch func() (V, error)) (V, error) {
	if scope == "" {
		return fetch()
	}
	return c.read(objKey{scope, ref}, clone, fetch)
}

// memoHas reports whether c holds ref under scope, keyed as memoRead keys it.
func memoHas[V any](scope string, c *objectCache[V], ref string) bool {
	return scope != "" && c.has(objKey{scope, ref})
}

func (t memoTracker) Issue(num string) (Issue, error) {
	// The forgetest contract makes PullRequestState error for a plain issue, so
	// a cached success proves num is a pull request, which Issue refuses:
	// answer that without crossing again.
	if memoHas(t.inProgress, &t.memo.trackerPRStates, num) {
		return Issue{}, fmt.Errorf("#%s is a pull request, not an issue", num)
	}
	return memoRead(t.inProgress, &t.memo.issues, num, cloneIssue, func() (Issue, error) { return t.IssueTracker.Issue(num) })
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
	return memoRead(r.t.inProgress, &r.t.memo.routes, num, identity,
		func() (bool, error) { return r.RouteMatcher.MatchesRoute(num) })
}

type memoForeignIssueReader struct {
	ForeignIssueReader
	t memoTracker
}

func (r memoForeignIssueReader) ForeignIssue(repo, num string) (Issue, error) {
	return memoRead(r.t.inProgress, &r.t.memo.foreign, QualifiedRef(repo, num), cloneIssue,
		func() (Issue, error) { return r.ForeignIssueReader.ForeignIssue(repo, num) })
}

type memoNativeDepsReader struct {
	NativeDepsReader
	t memoTracker
}

func (r memoNativeDepsReader) NativeDepsOf(num string) ([]string, error) {
	return memoRead(r.t.inProgress, &r.t.memo.deps, num, slices.Clone[[]string],
		func() ([]string, error) { return r.NativeDepsReader.NativeDepsOf(num) })
}

type memoPullRequestReader struct {
	PullRequestReader
	t memoTracker
}

func (r memoPullRequestReader) PullRequestState(num string) (PRState, error) {
	return memoRead(r.t.inProgress, &r.t.memo.trackerPRStates, num, identity,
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

// CodeForge wraps cf so its PR lookups (PRForBranch, PRState) are served from
// m. Every call gets its own scope: the work and research code forges may be
// different repos, where one branch name or PR URL means different PRs, and the
// wrapper cannot tell. Writes and every other read pass through.
func (m *RunMemo) CodeForge(cf CodeForge) CodeForge {
	return memoCodeForge{CodeForge: cf, memo: m, scope: strconv.FormatInt(m.codeForges.Add(1), 10)}
}

// branchPR is PRForBranch's answer; a branch with no PR is a success worth
// keeping.
type branchPR struct {
	url   string
	found bool
}

// memoCodeForge is memoTracker's counterpart: it implements UnwrapCodeForge so
// capabilities resolve through it, and claims none itself.
type memoCodeForge struct {
	CodeForge
	memo  *RunMemo
	scope string
}

func (c memoCodeForge) UnwrapCodeForge() CodeForge { return c.CodeForge }

func (c memoCodeForge) decorate(p any) {
	if p, ok := p.(*PRForge); ok {
		*p = memoPRForge{*p, c}
	}
}

type memoPRForge struct {
	PRForge
	c memoCodeForge
}

func (p memoPRForge) PRForBranch(branch string) (string, bool, error) {
	got, err := memoRead(p.c.scope, &p.c.memo.prBranches, branch, identity,
		func() (branchPR, error) {
			url, found, err := p.PRForge.PRForBranch(branch)
			return branchPR{url, found}, err
		})
	return got.url, got.found, err
}

func (p memoPRForge) PRState(url string) (PRState, error) {
	return memoRead(p.c.scope, &p.c.memo.prStates, url, identity,
		func() (PRState, error) { return p.PRForge.PRState(url) })
}

var (
	_ CodeForgeUnwrapper  = memoCodeForge{}
	_ capabilityDecorator = memoCodeForge{}
)

func identity[V any](v V) V { return v }
