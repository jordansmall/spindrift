package waves

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/panicguard"
)

// depsOfConcurrency bounds how many DepsOf calls NewReadiness has in flight at
// once (#1745). It is a small fixed pool, not cfg.MaxParallel, because this
// fans out per-issue lookups within one wave, not whole-dispatch parallelism.
const depsOfConcurrency = 8

// Sources maps an issue number to the source DepsOf resolved each of its
// blockers from, keyed like the edges map a Readiness carries. Source as data
// lets Jira (always native) and the local tracker (always body) render
// without display-layer special cases. Keying per blocker, not per issue,
// allows a tracker that mixes sources within one issue.
type Sources map[string]map[string]forge.DepSource

// Readiness answers "may this issue dispatch now, and if not, why" ahead of a
// Plan (#1547): the dependency graph for a batch of issues, the source each
// blocker ref was resolved from, and the issues whose own DepsOf call failed.
type Readiness struct {
	Edges   map[string][]string
	Sources Sources
	Failed  map[string]bool

	// RateLimit is the first forge.ErrRateLimit a DepsOf call met, in issue
	// order. The issue stays in Failed and held as ever; this lets a read-only
	// caller tell a rate-limited tracker from a confirmed zero-blocker batch.
	RateLimit error
}

// NewReadiness resolves the dependency graph for a batch of issues by calling
// DepsOf for each. A per-issue error is non-fatal but names the issue in Failed
// so a caller can tell a transient DepsOf failure from a confirmed zero-blocker
// issue (#752); Edges alone cannot, because both omit the issue's key.
func NewReadiness(it forge.IssueTracker, issues []Issue) (Readiness, error) {
	type depsResult struct {
		deps []forge.Dependency
		err  error
	}
	results := make([]depsResult, len(issues))

	limiter := NewLimiter(depsOfConcurrency)
	var wg sync.WaitGroup
	for i, iss := range issues {
		wg.Add(1)
		panicguard.Go(func() {
			defer wg.Done()
			limiter.Acquire()
			defer limiter.Release()
			deps, depsErr := forge.DepsOfListed(it, iss.Number, iss.Body)
			results[i] = depsResult{deps: deps, err: depsErr}
		})
	}
	wg.Wait()

	r := newEmptyReadiness()
	var rl firstRateLimit
	for i, iss := range issues {
		r.fold(iss.Number, results[i].deps, results[i].err)
		rl.see(results[i].err)
	}
	r.RateLimit = rl.err
	return r, nil
}

func newEmptyReadiness() Readiness {
	return Readiness{Edges: map[string][]string{}, Sources: Sources{}, Failed: map[string]bool{}}
}

// fold records one issue's DepsOf result in r, shared by NewReadiness and the
// lazy drain (see Batch.Lazy). An error marks num Failed and adds no edges; no
// deps adds nothing.
func (r Readiness) fold(num string, deps []forge.Dependency, depsErr error) {
	if depsErr != nil {
		r.Failed[num] = true
		return
	}
	if len(deps) == 0 {
		return
	}
	ids := make([]string, len(deps))
	srcs := make(map[string]forge.DepSource, len(deps))
	for j, d := range deps {
		ids[j] = d.ID
		srcs[d.ID] = d.Source
	}
	r.Edges[num] = ids
	r.Sources[num] = srcs
}

// Status reports num's blocker readiness against r.Edges without transitioning
// tracker state: the engine holds a pick rather than cascade the dependent to
// Failed (#1984). A satisfied blocker never holds, whatever its labels
// (#4911), so failed lists only unready blockers wearing cfg.FailedLabel; it
// drives Reason, unready drives BlockedBy (#755).
func (r Readiness) Status(cfg Config, it forge.IssueTracker, caps forge.Capabilities, num string) (ready bool, failed, unready []string) {
	return blockerStatus(cfg, it, caps, num, r.Edges)
}

// Ready reports whether a single blocker ref is satisfied. The ref need not be
// one of r's Edges entries: the selective dispatch path checks blockers outside
// the batch r was resolved from. A nil caps.PRForge falls straight to the
// issue-closed check; a zero scope (no parent) skips the containment check, so
// an IntegrationRef-landed blocker stays unready until it closes (#2130).
func (r Readiness) Ready(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, dep string, scope forge.SeedScope) bool {
	ready, _ := blockerReady(it, caps, branchPrefix, dep, scope)
	return ready
}

// detectCycle runs Kahn's algorithm over the in-batch portion of the graph. An
// edge counts only when both endpoints appear in nums, so a blocker outside the
// batch cannot register as a cycle. The returned node lies on a cycle, not
// merely downstream of one.
func detectCycle(edges map[string][]string, nums []string) (string, bool) {
	inBatch := make(map[string]bool, len(nums))
	for _, n := range nums {
		inBatch[n] = true
	}

	indegree := make(map[string]int, len(nums))
	adj := map[string][]string{}
	for _, n := range nums {
		indegree[n] = 0
	}
	for child, blockers := range edges {
		if !inBatch[child] {
			continue
		}
		for _, blocker := range blockers {
			if !inBatch[blocker] {
				continue
			}
			indegree[child]++
			adj[blocker] = append(adj[blocker], child)
		}
	}

	queue := make([]string, 0, len(nums))
	for _, n := range nums {
		if indegree[n] == 0 {
			queue = append(queue, n)
		}
	}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		for _, dep := range adj[node] {
			indegree[dep]--
			if indegree[dep] == 0 {
				queue = append(queue, dep)
			}
		}
	}
	return cycleMember(edges, indegree, inBatch, nums)
}

// cycleMember names a node on a cycle from the indegrees Kahn's pass left, or
// reports false when none is residual. A residual node merely downstream of a
// cycle still has an undrained in-batch blocker, so walking blockers must
// revisit a node, and the first revisit is on a cycle. Residual indegree, not
// Kahn's drained count, is the signal, so duplicates in nums are harmless.
func cycleMember(edges map[string][]string, indegree map[string]int, inBatch map[string]bool, nums []string) (string, bool) {
	cur, found := "", false
	for _, n := range nums {
		if indegree[n] > 0 {
			cur, found = n, true
			break
		}
	}
	if !found {
		return "", false
	}
	seen := make(map[string]bool, len(nums))
	for !seen[cur] {
		seen[cur] = true
		for _, b := range edges[cur] {
			if inBatch[b] && indegree[b] > 0 {
				cur = b
				break
			}
		}
	}
	return cur, true
}

// BlockerState is how one blocker ref stands against the dependent waiting on it.
type BlockerState int

const (
	// BlockerReady: the blocker is satisfied.
	BlockerReady BlockerState = iota
	// BlockerOnRoute: held, on this tracker, inside this launcher's Issue route
	// (every same-tracker blocker when the Connector has no route capability).
	BlockerOnRoute
	// BlockerOffRoute: held and open, but outside the route, in another repo
	// (never on this launcher's route), or an open pull request (not an issue,
	// so never routed).
	BlockerOffRoute
	// BlockerUnreadable: a read failed or no read was possible, so the
	// blocker's standing is unknown; Err carries the failure. It holds like any
	// unready blocker.
	BlockerUnreadable
)

// BlockerVerdict is evaluateBlocker's answer for one blocker ref.
type BlockerVerdict struct {
	State BlockerState
	// Reason is the human-readable sentence for this verdict, empty when it has
	// none; dispatch prints it unless the verdict is quiet.
	Reason string
	// Err is the failed lookup behind a BlockerUnreadable verdict.
	Err error

	// quiet marks a verdict dispatch prints no line for (agent PR open or
	// merged, or its state unreadable).
	quiet bool
	// issue, when non-nil, tells blockerStatus not to re-read the blocker: the
	// fetched issue its failed-label check reuses, or for a pull request blocker
	// a label-free stub no fetch produced. Nil when no tracker fetch settled the
	// verdict.
	issue *forge.Issue
}

// Evaluate classifies one blocker ref without printing. It is Ready's logic with
// a verdict in place of a bool: a held blocker is on or off this launcher's
// Issue route (caps.RouteMatcher; no matcher puts every same-tracker blocker on
// route), and a failed read is BlockerUnreadable. The returned error is non-nil
// only when a read met forge.ErrRateLimit, the first such error as the read
// returned it; the verdict is unchanged by it.
func (r Readiness) Evaluate(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, dep string, scope forge.SeedScope) (BlockerVerdict, error) {
	return evaluateBlocker(it, caps, branchPrefix, dep, scope, caps.RouteMatcher)
}

// blockerReady is Readiness.Ready's logic, plus the forge.Issue it fetched. fi
// is nil when a merged or open agent PR, or a pr.PRState error, settled
// readiness without calling it.Issue (a closed-unmerged PR defers to the issue's
// state, #4893), or when it.Issue and its PullRequestReader.PullRequestState
// fallback both failed, so blockerStatus can tell "no fetch happened" from
// "fetched and still open". A blocker ref naming a pull request returns a
// label-free stub instead.
// A zero scope (no parent) keeps an IntegrationRef-landed blocker unready
// (#2130). Dispatch has no use for the route split, so it passes no matcher and
// pays no MatchesRoute read.
func blockerReady(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, dep string, scope forge.SeedScope) (ready bool, fi *forge.Issue) {
	v, _ := evaluateBlocker(it, caps, branchPrefix, dep, scope, nil)
	if r := v.printable(); r != "" {
		fmt.Printf("    .. %s\n", r)
	}
	return v.State == BlockerReady, v.issue
}

// printable is the line dispatch prints for v: Reason, or empty for a quiet or
// reasonless verdict.
func (v BlockerVerdict) printable() string {
	if v.quiet {
		return ""
	}
	return v.Reason
}

// evaluateBlocker decides one blocker ref and prints nothing. A nil route marks
// every held same-tracker blocker BlockerOnRoute; otherwise only a held one is
// passed to route.MatchesRoute. The error is non-nil only for the first
// forge.ErrRateLimit met in any read; it never changes the verdict, so a
// rate-limited PRForBranch still falls through to it.Issue.
func evaluateBlocker(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, dep string, scope forge.SeedScope, route forge.RouteMatcher) (BlockerVerdict, error) {
	var rl firstRateLimit
	note := rl.see
	if host, repo, num, ok := forge.ForeignRef(dep); ok {
		v := foreignBlockerVerdict(caps, dep, host, repo, num, note)
		return v, rl.err
	}
	label := forge.RefLabel(dep)
	held := func(v BlockerVerdict) BlockerVerdict {
		v.State = BlockerOnRoute
		if route == nil {
			return v
		}
		onRoute, err := route.MatchesRoute(dep)
		note(err)
		switch {
		case err != nil:
			v.State, v.Err = BlockerUnreadable, err
			v.Reason = fmt.Sprintf("blocker %s route could not be read: %v; holding", label, err)
		case !onRoute:
			v.State = BlockerOffRoute
		}
		return v
	}
	closedReason := "no discoverable PR"
	if pr := caps.PRForge; pr != nil {
		branch := forge.AgentBranchName(branchPrefix, dep)
		prURL, found, err := pr.PRForBranch(branch)
		note(err)
		if err == nil && found {
			state, stateErr := pr.PRState(prURL)
			if stateErr != nil {
				note(stateErr)
				return BlockerVerdict{
					State:  BlockerUnreadable,
					Reason: fmt.Sprintf("blocker %s agent PR state could not be read: %v; holding", label, stateErr),
					Err:    stateErr,
					quiet:  true,
				}, rl.err
			}
			if state != forge.PRClosed {
				if state == forge.PRMerged {
					return BlockerVerdict{State: BlockerReady, quiet: true}, rl.err
				}
				return held(BlockerVerdict{quiet: true}), rl.err
			}
			closedReason = "agent PR closed unmerged"
		}
	}
	issue, err := it.Issue(dep)
	if err != nil {
		note(err)
		// A pull request fails tracker.issue, so ask for its state before
		// calling the blocker unreadable; a rate limit would only spend another
		// call.
		if !errors.Is(err, forge.ErrRateLimit) {
			if v, ok := pullRequestVerdict(caps, dep, label, note); ok {
				return v, rl.err
			}
		}
		return BlockerVerdict{
			State:  BlockerUnreadable,
			Reason: fmt.Sprintf("blocker %s could not be fetched: %v; holding", label, err),
			Err:    err,
		}, rl.err
	}
	switch issue.State {
	case forge.IssueClosed:
		return BlockerVerdict{State: BlockerReady, Reason: fmt.Sprintf("blocker %s is closed (%s); treating as satisfied", label, closedReason), issue: &issue}, rl.err
	}
	v := BlockerVerdict{issue: &issue}
	if issue.Landing != "" {
		if landing, perr := forge.ParseLanding(issue.Landing); perr == nil && landing.Kind == forge.LandingIntegrationRef {
			if q := caps.LandingContainmentQuery; q != nil && scope.Parent() != "" {
				contained, cerr := q.LandingContained(landing, scope)
				note(cerr)
				if cerr != nil {
					v.State, v.Err = BlockerUnreadable, cerr
					v.Reason = fmt.Sprintf("blocker %s seed-branch containment check failed: %v; holding", label, cerr)
					return v, rl.err
				}
				if contained {
					v.State = BlockerReady
					v.Reason = fmt.Sprintf("blocker %s landing present on %s (this seam's own integration branch); treating as satisfied", label, scope)
					return v, rl.err
				}
				v.Reason = fmt.Sprintf("blocker %s landed but not yet on %s (this seam's own integration branch); holding", label, scope)
			}
		}
	}
	return held(v), rl.err
}

// foreignBlockerVerdict resolves a blocker in another repo closed-only: it is
// not dispatched here, so there is no agent PR or seed-branch containment to
// check. Another host, an unreadable tracker, or a failed read holds, as
// BlockerUnreadable (the other-host case never reads: this tracker's credential
// is not that host's); an open one is BlockerOffRoute, since another repo is
// never on this launcher's route. The stub issue carries only Number and State,
// so no foreign body or label reaches blockerStatus.
func foreignBlockerVerdict(caps forge.Capabilities, dep, host, repo, num string, note func(error)) BlockerVerdict {
	stub := &forge.Issue{Number: dep}
	label := forge.RefLabel(dep)
	unreadable := func(err error) BlockerVerdict {
		return BlockerVerdict{
			State:  BlockerUnreadable,
			Reason: fmt.Sprintf("unresolvable blocker %s: %v; holding", label, err),
			Err:    err,
			issue:  stub,
		}
	}
	if host != "" {
		return unreadable(fmt.Errorf("on another host (%s), not this tracker's", host))
	}
	reader := caps.ForeignIssueReader
	if reader == nil {
		return unreadable(errors.New("this tracker cannot read another repo's issues"))
	}
	issue, err := reader.ForeignIssue(repo, num)
	if err != nil {
		note(err)
		return unreadable(err)
	}
	stub.State = issue.State
	if issue.State == forge.IssueClosed {
		return BlockerVerdict{State: BlockerReady, Reason: fmt.Sprintf("blocker %s is closed (another repo); treating as satisfied", label), issue: stub}
	}
	return BlockerVerdict{State: BlockerOffRoute, issue: stub}
}

// firstRateLimit keeps the first forge.ErrRateLimit among the errors it sees.
type firstRateLimit struct{ err error }

func (r *firstRateLimit) see(err error) {
	if r.err == nil && errors.Is(err, forge.ErrRateLimit) {
		r.err = err
	}
}

func containsLabel(labels []string, target string) bool {
	for _, l := range labels {
		if l == target {
			return true
		}
	}
	return false
}

// HeldBlocker is one unsatisfied blocker edge of a candidate. Blocker is the raw
// ref as the edges map holds it ("33", "acme/x#4"); State is never BlockerReady,
// and Err is the failed lookup behind a BlockerUnreadable one.
type HeldBlocker struct {
	Issue   string
	Blocker string
	State   BlockerState
	Err     error
}

// blockerRefs is the Blocker of each of hs, in order.
func blockerRefs(hs []HeldBlocker) []string {
	refs := make([]string, len(hs))
	for i, h := range hs {
		refs[i] = h.Blocker
	}
	return refs
}

// unreadyBlockers is evalBlockers, printing each reason as a "    .. " line. It
// passes no route matcher: dispatch has no use for the route split.
func unreadyBlockers(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, num string, edges map[string][]string, scopeOf func(num string) forge.SeedScope) []string {
	unready, reasons, _ := evalBlockers(it, caps, branchPrefix, num, edges, scopeOf, nil)
	for _, r := range reasons {
		fmt.Printf("    .. %s\n", r)
	}
	return blockerRefs(unready)
}

// evalBlockers is a pure query: num's declared blockers that are not yet
// satisfied, in edge order, and the printable reason for each blocker it
// evaluated. A nil scopeOf yields a zero scope, which skips the seed-branch
// containment check, so an IntegrationRef-landed blocker stays unready (#2130).
// A nil route marks every held same-tracker blocker BlockerOnRoute and reads no
// route. The error is the first forge.ErrRateLimit any read met.
func evalBlockers(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, num string, edges map[string][]string, scopeOf func(num string) forge.SeedScope, route forge.RouteMatcher) (unready []HeldBlocker, reasons []string, err error) {
	var scope forge.SeedScope
	if scopeOf != nil {
		scope = scopeOf(num)
	}
	var rl firstRateLimit
	for _, dep := range edges[num] {
		v, e := evaluateBlocker(it, caps, branchPrefix, dep, scope, route)
		rl.see(e)
		if r := v.printable(); r != "" {
			reasons = append(reasons, r)
		}
		if v.State != BlockerReady {
			unready = append(unready, HeldBlocker{Issue: num, Blocker: dep, State: v.State, Err: v.Err})
		}
	}
	return unready, reasons, rl.err
}

// blockerStatus is Readiness.Status's logic against an arbitrary edges map.
func blockerStatus(cfg Config, it forge.IssueTracker, caps forge.Capabilities, num string, edges map[string][]string) (ready bool, failed, unready []string) {
	var scope forge.SeedScope
	if cfg.SeedScopeOf != nil {
		scope = cfg.SeedScopeOf(num)
	}
	for _, dep := range edges[num] {
		depReady, fi := blockerReady(it, caps, cfg.BranchPrefix, dep, scope)
		if depReady {
			continue
		}
		unready = append(unready, dep)
		if fi == nil {
			issue, err := it.Issue(dep)
			if err != nil {
				fmt.Printf("    .. blocker %s could not be fetched: %v; skipping failed-label check\n", forge.RefLabel(dep), err)
				continue
			}
			fi = &issue
		}
		if containsLabel(fi.Labels, cfg.FailedLabel) {
			failed = append(failed, dep)
		}
	}
	return len(unready) == 0, failed, unready
}

// joinBlockers renders unready blocker refs for a "blocked by" line.
func joinBlockers(deps []string) string {
	labels := make([]string, len(deps))
	for i, d := range deps {
		labels[i] = forge.RefLabel(d)
	}
	return strings.Join(labels, ", ")
}

// pullRequestVerdict is the verdict for a blocker ref that names a pull request
// rather than an issue; ok is false when caps cannot read pull requests or the
// read failed, leaving the caller's issue error to speak. An open pull request
// is BlockerOffRoute without a route read: MatchesRoute reads the number as an
// issue, which a pull request is not. The label-free stub issue keeps
// blockerStatus from re-reading the number or checking a failed label.
func pullRequestVerdict(caps forge.Capabilities, dep, label string, note func(error)) (BlockerVerdict, bool) {
	if caps.PullRequestReader == nil {
		return BlockerVerdict{}, false
	}
	state, err := caps.PullRequestReader.PullRequestState(dep)
	if err != nil {
		note(err)
		return BlockerVerdict{}, false
	}
	v := BlockerVerdict{issue: &forge.Issue{Number: dep}}
	switch state {
	case forge.PRMerged:
		v.State, v.Reason = BlockerReady, fmt.Sprintf("blocker %s is a merged PR; treating as satisfied", label)
	case forge.PRClosed:
		v.State, v.Reason = BlockerReady, fmt.Sprintf("blocker %s is a PR closed unmerged; treating as satisfied", label)
	default:
		v.State, v.Reason = BlockerOffRoute, fmt.Sprintf("blocker %s is an open PR; holding", label)
	}
	return v, true
}
