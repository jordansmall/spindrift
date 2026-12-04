package waves

import (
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
	for i, iss := range issues {
		r.fold(iss.Number, results[i].deps, results[i].err)
	}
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

// blockerReady is Readiness.Ready's logic, plus the forge.Issue it fetched. fi
// is nil when a merged or open PR, or a PRState error, settled readiness without
// calling it.Issue (a closed-unmerged PR defers to the issue's state, #4893), so
// blockerStatus can tell "no fetch happened" from "fetched and still open".
// A zero scope (no parent) keeps an IntegrationRef-landed blocker unready
// (#2130).
func blockerReady(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, dep string, scope forge.SeedScope) (ready bool, fi *forge.Issue) {
	if host, repo, num, ok := forge.ForeignRef(dep); ok {
		return foreignBlockerReady(caps, dep, host, repo, num)
	}
	label := forge.RefLabel(dep)
	closedReason, mergedReason := "no discoverable PR", "no discoverable agent branch"
	if pr := caps.PRForge; pr != nil {
		branch := forge.AgentBranchName(branchPrefix, dep)
		prURL, found, err := pr.PRForBranch(branch)
		if err == nil && found {
			state, stateErr := pr.PRState(prURL)
			if stateErr != nil {
				return false, nil
			}
			if state != forge.PRClosed {
				return state == forge.PRMerged, nil
			}
			closedReason = "agent PR closed unmerged"
			mergedReason = closedReason
		}
	}
	issue, err := it.Issue(dep)
	if err != nil {
		fmt.Printf("    .. blocker %s could not be fetched: %v; holding\n", label, err)
		return false, nil
	}
	switch issue.State {
	case forge.IssueClosed:
		fmt.Printf("    .. blocker %s is closed (%s); treating as satisfied\n", label, closedReason)
		return true, &issue
	case forge.IssueMerged:
		fmt.Printf("    .. blocker %s is a merged PR (%s); treating as satisfied\n", label, mergedReason)
		return true, &issue
	}
	if issue.Landing != "" {
		if landing, perr := forge.ParseLanding(issue.Landing); perr == nil && landing.Kind == forge.LandingIntegrationRef {
			if q := caps.LandingContainmentQuery; q != nil && scope.Parent() != "" {
				contained, cerr := q.LandingContained(landing, scope)
				if cerr != nil {
					fmt.Printf("    .. blocker %s seed-branch containment check failed: %v; holding\n", label, cerr)
				} else if contained {
					fmt.Printf("    .. blocker %s landing present on %s (this seam's own integration branch); treating as satisfied\n", label, scope)
					return true, &issue
				} else {
					fmt.Printf("    .. blocker %s landed but not yet on %s (this seam's own integration branch); holding\n", label, scope)
				}
			}
		}
	}
	return false, &issue
}

// foreignBlockerReady resolves a blocker in another repo closed-only: it is
// not dispatched here, so there is no agent PR or seed-branch containment to
// check. Another host, an unreadable tracker, or a failed read holds (the
// other-host case never reads: this tracker's credential is not that host's).
// The returned stub carries only Number and State, so no foreign body or label
// reaches blockerStatus.
func foreignBlockerReady(caps forge.Capabilities, dep, host, repo, num string) (bool, *forge.Issue) {
	stub := &forge.Issue{Number: dep}
	label := forge.RefLabel(dep)
	if host != "" {
		fmt.Printf("    .. unresolvable blocker %s: on another host (%s), not this tracker's; holding\n", label, host)
		return false, stub
	}
	reader := caps.ForeignIssueReader
	if reader == nil {
		fmt.Printf("    .. unresolvable blocker %s: this tracker cannot read another repo's issues; holding\n", label)
		return false, stub
	}
	issue, err := reader.ForeignIssue(repo, num)
	if err != nil {
		fmt.Printf("    .. unresolvable blocker %s: %v; holding\n", label, err)
		return false, stub
	}
	stub.State = issue.State
	if issue.State == forge.IssueClosed {
		fmt.Printf("    .. blocker %s is closed (another repo); treating as satisfied\n", label)
		return true, stub
	}
	return false, stub
}

func containsLabel(labels []string, target string) bool {
	for _, l := range labels {
		if l == target {
			return true
		}
	}
	return false
}

// unreadyBlockers returns num's declared blockers that are not yet satisfied,
// in edge order. A nil scopeOf yields a zero scope, which skips the seed-branch
// containment check, so an IntegrationRef-landed blocker stays unready (#2130).
func unreadyBlockers(it forge.IssueTracker, caps forge.Capabilities, branchPrefix, num string, edges map[string][]string, scopeOf func(num string) forge.SeedScope) []string {
	var scope forge.SeedScope
	if scopeOf != nil {
		scope = scopeOf(num)
	}
	var out []string
	for _, dep := range edges[num] {
		if ready, _ := blockerReady(it, caps, branchPrefix, dep, scope); !ready {
			out = append(out, dep)
		}
	}
	return out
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
