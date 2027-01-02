package forge

import (
	"fmt"
	"os"
	"sort"
	"time"
)

// DepSource records whether a Dependency came from the tracker's native
// dependency API or was parsed from issue body text.
type DepSource int

const (
	// DepSourceUnknown is the zero value, so a sources map miss renders
	// "unknown" rather than silently misreporting "native".
	DepSourceUnknown DepSource = iota
	// DepSourceNative means a native relationship (GitHub's
	// issue-dependencies API, Jira "is blocked by" links).
	DepSourceNative
	// DepSourceBody means the ref came from body text: inline "blocked by
	// #N" / "depends on #N", or a "## Blocked by" section.
	DepSourceBody
)

// String renders the source for operator-facing diagnostics.
func (s DepSource) String() string {
	switch s {
	case DepSourceNative:
		return "native"
	case DepSourceBody:
		return "body"
	default:
		return "unknown"
	}
}

// Dependency is a single resolved blocker reference.
type Dependency struct {
	ID     string
	Source DepSource
}

// Ref formats a blocker ID with its source annotation, e.g. "#42 (native)".
// The preview, blocked-skip, and blocked-claim markers all call it so the
// format exists once.
func Ref(id string, source DepSource) string {
	return fmt.Sprintf("%s (%s)", RefLabel(id), source)
}

// RefLabel renders a blocker ID as a reader sees it: "#42" for a local issue,
// "owner/repo#7" or "https://host/owner/repo#7" for a foreign one (ForeignRef).
func RefLabel(id string) string {
	if _, _, _, ok := ForeignRef(id); ok {
		return id
	}
	return "#" + id
}

// WithSource tags a batch of same-sourced IDs.
func WithSource(ids []string, source DepSource) []Dependency {
	deps := make([]Dependency, len(ids))
	for i, id := range ids {
		deps[i] = Dependency{ID: id, Source: source}
	}
	return deps
}

// IssueTracker reads issues and transitions their dispatch state.
// Implementations map DispatchState to their own mechanism: GitHub labels,
// Jira workflow statuses, local file frontmatter.
type IssueTracker interface {
	// ListIssues returns open issues in the given dispatch state, in
	// canonical order (GitHub: ascending issue number). A state the tracker
	// maps to no label or status lists no issue.
	ListIssues(state DispatchState) ([]Issue, error)
	// ListOpenIssues returns every open issue in canonical order whatever
	// its dispatch state, including issues the operator has not yet
	// triaged: the full backlog reconcile and the finding dedup fallback read.
	ListOpenIssues() ([]Issue, error)
	// Issue returns full details (body, labels, state) for the given number.
	Issue(num string) (Issue, error)
	// TransitionState moves issue num from state from to state to, adding
	// the label for to and removing the label for from.
	TransitionState(num string, from, to DispatchState) error
	// CompleteVerdict moves issue num from InProgress to its verdict-specific
	// terminal label, the research kind's Complete transition (ADR 0022).
	// Work-kind dispatches never call this.
	CompleteVerdict(num string, verdict Verdict) error
	// Comment posts a comment on the issue.
	Comment(num, body string) error
	// Probe checks issue tracker connectivity and returns the resolved slug.
	Probe() (string, error)
	// ListLabels returns the names of all labels defined in the repository.
	ListLabels() ([]string, error)
	// CreateLabel creates a label with the given name, description, and hex
	// color (without the leading #).
	CreateLabel(name, description, color string) error
}

// BlockersLister is the optional IssueTracker capability for adapters with a
// native reverse-dependency concept, so the issues a given issue blocks cost
// one native call rather than a whole-backlog scan.
type BlockersLister interface {
	// BlocksOf returns the issues that num blocks, DepsOf's reverse direction.
	// Always DepSourceNative: no body-text grammar declares a forward "blocks"
	// relationship.
	BlocksOf(num string) ([]Dependency, error)
}

// SubIssues is an issue's place in the tracker's native sub-issue hierarchy.
type SubIssues struct {
	// Parent is the issue's native parent, nil when it has none.
	Parent *Issue
	// Siblings are the parent's other sub-issues, never the issue itself, in
	// the tracker's order; empty when there is no parent.
	Siblings []Issue
}

// SubIssueReader is the optional IssueTracker capability for a tracker with a
// native parent and sub-issue link. Read it through SubIssuesOf, which treats a
// tracker without it as one that knows no siblings.
type SubIssueReader interface {
	// SubIssuesOf returns num's native parent and that parent's other
	// sub-issues. An issue with no parent is not an error: it returns the zero
	// SubIssues.
	SubIssuesOf(num string) (SubIssues, error)
}

// SubIssuesOf is the launcher's one read of an issue's native parent and
// siblings. A tracker that cannot serve it answers the zero SubIssues and a nil
// error: "no siblings known" is not a failure.
func SubIssuesOf(it IssueTracker, num string) (SubIssues, error) {
	r, ok := As[SubIssueReader](it)
	if !ok {
		return SubIssues{}, nil
	}
	return r.SubIssuesOf(num)
}

// LabeledBacklogLister is the optional IssueTracker capability for the
// finding-backlog dedup scan, which reads closed findings too: a closed finding
// is a triage decision the host must not refile. An implementation may fail
// only when every label failed.
type LabeledBacklogLister interface {
	// ListIssuesWithLabels returns every issue in state carrying at least
	// one of labels, Body populated, newest first. state must be IssueOpen
	// or IssueClosed. An empty labels returns no issues and a nil error.
	ListIssuesWithLabels(state IssueState, labels []string) ([]Issue, error)
}

// RouteMatcher is the optional IssueTracker capability that tells whether one
// issue belongs to the tracker's Issue route (ADR 0075). Issue reads stay
// unrouted, so a caller holding a number from outside the route's listings asks.
type RouteMatcher interface {
	// MatchesRoute reports whether issue number carries every route selector.
	// A missing issue is an error, as for Issue.
	MatchesRoute(number string) (bool, error)
}

// IssueSearcher is the optional IssueTracker capability for a free-text search
// of the backlog, so the in-Box Filer can dedup without a forge token. The
// query comes from an untrusted Box: treat it as plain terms, never as tracker
// query syntax that could widen the search past this repo.
type IssueSearcher interface {
	// SearchIssues returns at most limit issues in state whose title or body
	// contains any whitespace-separated term of text, so it finds
	// near-duplicates. An implementation MAY return an error for text it cannot
	// search verbatim.
	SearchIssues(text string, state IssueState, label string, limit int) ([]Issue, error)
}

// MergeLabeledIssues calls fetch once per label, merges the results by Number,
// and sorts them newest first by less (the caller's oldest-first id order). A
// failed label is logged and skipped; only a failure on every label is returned.
func MergeLabeledIssues(source string, labels []string, less func(a, b string) bool, fetch func(label string) ([]Issue, error)) ([]Issue, error) {
	seen := make(map[string]bool)
	var issues []Issue
	failures := 0
	var lastErr error
	for _, label := range labels {
		got, err := fetch(label)
		if err != nil {
			lastErr = err
			fmt.Fprintf(os.Stderr, "WARNING: %s: label %s failed: %v\n", source, label, err)
			failures++
			continue
		}
		for _, iss := range got {
			if seen[iss.Number] {
				continue
			}
			seen[iss.Number] = true
			issues = append(issues, iss)
		}
	}
	if len(labels) > 0 && failures == len(labels) {
		return nil, fmt.Errorf("%s: all %d label(s) failed: %w", source, len(labels), lastErr)
	}
	// LabeledBacklogLister promises newest-first.
	sort.SliceStable(issues, func(i, j int) bool { return less(issues[j].Number, issues[i].Number) })
	return issues, nil
}

// HostPostedCommenter is the optional IssueTracker capability for adapters
// whose Comment the Launcher may call host-side on behalf of a read-only Box.
// Every adapter satisfies it; it gives the read-only gate a name to assert.
type HostPostedCommenter interface {
	// Comment posts a comment on the issue.
	Comment(num, body string) error
}

// HostPostedIssueFiler is the optional IssueTracker capability for host-side
// issue filing on behalf of a read-only Box (ADR 0034). Labels always come from
// the caller and the destination repo from the tracker instance, never from the
// Box's payload.
type HostPostedIssueFiler interface {
	// PostIssue files a new issue and returns its reference.  An error wrapping
	// ErrFiledUnusableURL means the issue WAS filed, only its URL was unusable:
	// the caller must not file it again, and no reference is returned.
	PostIssue(title, body string, labels []string) (IssueRef, error)
}

// LocalIssueURLScheme is the scheme of the local tracker's filed-issue URL,
// "local:<slug>", which carries no id.
const LocalIssueURLScheme = "local"

// IssueRef names a filed issue: ID is its number, or its key on a
// project-key tracker such as Jira, and URL its web address. The local
// tracker's ref has no ID, so its slug never reads as an issue number.
type IssueRef struct {
	ID  string
	URL string
}

// DemandCounter is the optional IssueTracker capability behind the daemon's
// Demand probe (ADR 0059). The count is advisory: it tallies labelled
// candidates, not issues whose blockers have cleared.
type DemandCounter interface {
	// CountReady returns the number of open issues in the Dispatchable state.
	// fresh asks an adapter that caches change tokens (e.g. an ETag) to skip its
	// conditional request and re-read.
	CountReady(fresh bool) (int, error)
	// ProbeInterval is the adapter's default cadence for re-asking
	// CountReady; a cheap in-process scan answers faster than a
	// rate-limited API.
	ProbeInterval() time.Duration
}

// IssueLabeler is the optional IssueTracker capability for adding labels
// outside TransitionState's DispatchState mapping: the butler's patch rung
// promotes its finding issue to a work label, and the butler label family has
// no Ready label to transition through.
type IssueLabeler interface {
	// AddLabels adds labels to issue num, leaving any labels already present
	// untouched.
	AddLabels(num string, labels []string) error
}

// IssueUnlabeler is the optional IssueTracker capability for removing labels
// outside TransitionState's DispatchState mapping: the recover kind clears the
// operator's agent-recover label on claim.
type IssueUnlabeler interface {
	// RemoveLabels removes labels from issue num, ignoring any it does not
	// carry.
	RemoveLabels(num string, labels []string) error
}

// IssueTypeChecker is the optional IssueTracker capability for adapters whose
// issue creation needs a configured issue type (Jira's JIRA_ISSUE_TYPE), so
// doctor can catch a mismatch before the first host-side filing fails.
type IssueTypeChecker interface {
	// CheckIssueType returns an error wrapping ErrUnknownIssueType when the
	// configured type is absent from the project, and otherwise the required
	// create fields the host's create request does not fill.
	CheckIssueType() (unfilled []string, err error)
}

// StatusMappingChecker is the optional IssueTracker capability for adapters
// that map dispatch states to workflow statuses (Jira's JIRA_STATUS_MAPPING),
// so doctor can catch a mapped status the project's workflow lacks.
type StatusMappingChecker interface {
	// CheckMappedStatuses returns the mapped status names absent from the
	// project's workflow, deduplicated and sorted; empty when none is missing
	// or nothing is mapped. An error means the check could not run.
	CheckMappedStatuses() (missing []string, err error)
}

// StatusCategoryDone is the category of a terminal workflow status (Jira's
// Done category) on a StatusCategoryReader's answer.
const StatusCategoryDone = "done"

// StatusCategoryReader is the optional IssueTracker capability for reading a
// mapped workflow status's category, so a routed daemon can warn when Complete
// maps to a terminal status: closing on a green PR releases cross-route
// dependents before that PR merges (ADR 0075).
type StatusCategoryReader interface {
	// MappedStatusCategory returns the category of the workflow status state
	// maps to: "" when state maps to none or the tracker reports no category
	// for it. An error means the read could not run.
	MappedStatusCategory(state DispatchState) (string, error)
}

// LandingRecorder is the optional IssueTracker capability for adapters that
// can persist where a Dispatch's work landed (ADR 0029). Only the local
// adapter implements it.
type LandingRecorder interface {
	// RecordLanding persists landing (a PR URL or push-only branch ref) as
	// issue num's immutable landing reference. Only the ref is stored, no
	// merge state, so a later reconcile re-checks the forge live.
	RecordLanding(num, landing string) error
}

// LandingPassRecorder is the optional IssueTracker capability for recording
// which pass produced a landing's outcome (ADR 0029). It is advisory
// provenance: no settle decision reads it.
type LandingPassRecorder interface {
	// RecordLandingPass persists the 1-indexed pass number and role of the pass
	// that produced issue num's recorded landing. Best-effort. Pass 0 with an
	// empty kind clears it.
	RecordLandingPass(num string, pass int, kind string) error
}

// IssueCloser is the optional IssueTracker capability for adapters with a
// native open/closed axis reconcile can flip (ADR 0029). Only the local
// adapter implements it.
type IssueCloser interface {
	// CloseIssue marks issue num closed (the local closed: axis, ADR 0029).
	// Reconcile is its usual caller; settle's already-resolved arm (issue
	// #4017) also calls it directly.
	CloseIssue(num string) error
}

// MergeCloser is the optional IssueTracker capability for settle's close after
// a forge merge and on an already-resolved outcome. It is not named CloseIssue:
// ISSUE_TRACKER=local with CODE_FORGE=github is valid, and a shared name would
// let the merge backstop close a local issue, which only reconcile may.
type MergeCloser interface {
	// CloseMergedIssue closes issue num once settle has independently
	// confirmed either a genuine merge or that the work is already resolved
	// (status=already-resolved, issue #4015). Idempotent.
	CloseMergedIssue(num string) error
}

// AbandonedFlagger is the optional IssueTracker capability for adapters with a
// native abandoned axis reconcile can flip (ADR 0029). Only the local adapter
// implements it.
type AbandonedFlagger interface {
	// FlagAbandoned marks issue num abandoned (the local abandoned: axis,
	// ADR 0029) when its landing PR was closed without merging. Reconcile
	// is its sole caller.
	FlagAbandoned(num string) error
}

// SeamLister is the optional IssueTracker capability for adapters that group
// issues under a parent/broad-ticket field (ADR 0033). Only the local adapter
// implements it; github and jira have no such grouping to query.
type SeamLister interface {
	// AllIssues returns every issue the tracker holds, open or closed, in
	// canonical order. The auto-surface sweep uses it to find every distinct
	// resolved parent across a mixed batch (ADR 0033).
	AllIssues() ([]Issue, error)
}

// PriorClaimStateReader is the optional IssueTracker capability for reading
// the terminal dispatch state an issue held before its latest claim, which the
// claim's label strip destroys. agent-recover.yml claims ahead of the launcher,
// so this is the recover path's one route back to agent-complete.
type PriorClaimStateReader interface {
	// PriorClaimState returns the terminal DispatchState (Complete or Failed)
	// the issue carried before its most recent claim, and whether its history
	// holds one.
	PriorClaimState(num string) (DispatchState, bool, error)
}

// LabeledTracker is the optional IssueTracker capability for adapters whose
// whole DispatchState space reduces to one DispatchLabels value (jira's
// StatusMapping blend does not). Callers use it to spot a state the labels
// leave unmapped, like research's Complete (ADR 0022).
type LabeledTracker interface {
	// StateLabels returns the DispatchLabels family this tracker resolves
	// DispatchState values through.
	StateLabels() DispatchLabels
}
