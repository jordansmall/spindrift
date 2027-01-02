package github

import (
	"errors"
	"fmt"
	"strings"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/forge"
)

func (e *execClient) ListIssues(state forge.DispatchState) ([]forge.Issue, error) {
	return viaTracker(e, coreTracker, "list issues", func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListIssues(state) })
}

func (e *execClient) ListDispatchablePage() ([]forge.Issue, error) {
	return viaTrackerCap(e, coreTracker, "list a page of dispatchable issues", func(p forge.DispatchablePageLister) ([]forge.Issue, error) { return p.ListDispatchablePage() })
}

// ListOpenIssues returns every open issue in ascending number order. Unlike
// ListIssues it filters on no label, so issues with no dispatch label
// yet are included.
func (e *execClient) ListOpenIssues() ([]forge.Issue, error) {
	return viaTracker(e, coreTracker, "list open issues", func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListOpenIssues() })
}

// ListIssuesWithLabels implements forge.LabeledBacklogLister (issues #3873,
// #3609). state scopes the scan to open or closed issues -- a closed finding
// is a durable triage decision the host must not refile. The Connector scans
// one label at a time and merges them (forge.MergeLabeledIssues).
func (e *execClient) ListIssuesWithLabels(state forge.IssueState, labels []string) ([]forge.Issue, error) {
	return viaTrackerCap(e, connectortracker.CapLabeled, "scan labeled issues", func(l forge.LabeledBacklogLister) ([]forge.Issue, error) {
		return l.ListIssuesWithLabels(state, labels)
	})
}

func (e *execClient) Issue(num string) (forge.Issue, error) {
	return viaTracker(e, coreTracker, "read an issue", func(tr forge.IssueTracker) (forge.Issue, error) { return tr.Issue(num) })
}

// Comments returns issue num's comments oldest-first, the order
// forge.IssueText assumes when it windows to the last 10. It keeps the
// Connector's attestation that each comment's minimized state is faithful; the
// tracker view serves no comments without it.
func (e *execClient) Comments(num string) ([]forge.Comment, error) {
	return viaTrackerCap(e, connectortracker.CapComments, "read an issue's comments", func(cl forge.CommentLister) ([]forge.Comment, error) { return cl.Comments(num) })
}

var _ forge.CommentLister = (*execClient)(nil)
var _ forge.DispatchablePageLister = (*execClient)(nil)

// StateLabels returns the DispatchLabels e resolves DispatchState values through.
func (e *execClient) StateLabels() forge.DispatchLabels {
	return e.labels
}

// TransitionState swaps the from-state label for the to-state label on issue
// num, also removing forge.TransitionRemoveLabels: a claim strips stale
// terminal and research verdict labels, as the dispatch workflow does
// (#1985), so a re-triggered or recovered issue cannot run still wearing a
// prior run's terminal label; a landing strips a stale Failed (#4651). A
// claim errors with forge.ErrAlreadyClaimed, editing nothing, when InProgress
// is already present (#3887); the check is read-then-edit, not atomic. It needs
// the label-edit primitive for the stale-label strip, as CompleteVerdict does.
func (e *execClient) TransitionState(num string, from, to forge.DispatchState) error {
	return e.trackerOp(connectortracker.CapTransition, "transition an issue", func(tr forge.IssueTracker) error {
		return tr.TransitionState(num, from, to)
	}, connectortracker.CapEditLabels)
}

// AddLabels implements forge.IssueLabeler (issue #4074).
func (e *execClient) AddLabels(num string, labels []string) error {
	return trackerCapOp(e, connectortracker.CapEditLabels, "add labels to an issue", func(l forge.IssueLabeler) error {
		return l.AddLabels(num, labels)
	})
}

var _ forge.IssueLabeler = (*execClient)(nil)

// RemoveLabels implements forge.IssueUnlabeler (issue #8273).
func (e *execClient) RemoveLabels(num string, labels []string) error {
	return trackerCapOp(e, connectortracker.CapEditLabels, "remove labels from an issue", func(l forge.IssueUnlabeler) error {
		return l.RemoveLabels(num, labels)
	})
}

var _ forge.IssueUnlabeler = (*execClient)(nil)

// CompleteVerdict swaps the InProgress label on issue num for verdict's
// terminal label, resolved from verdictLabels rather than DispatchLabels.
// It first asserts num carries InProgress, so a double-dispatched issue errors
// instead of silently keeping InProgress alongside the verdict label. The check
// is not atomic: another process can flip the label between the read and edit.
func (e *execClient) CompleteVerdict(num string, verdict forge.Verdict) error {
	return e.trackerOp(connectortracker.CapTransition, "settle a research verdict", func(tr forge.IssueTracker) error {
		return tr.CompleteVerdict(num, verdict)
	}, connectortracker.CapEditLabels)
}

var (
	_ forge.NativeDepsReader   = (*execClient)(nil)
	_ forge.PullRequestReader  = (*execClient)(nil)
	_ forge.TargetRepoNamer    = (*execClient)(nil)
	_ forge.TrackerHostNamer   = (*execClient)(nil)
	_ forge.ForeignIssueReader = (*execClient)(nil)
)

// ForeignIssue implements forge.ForeignIssueReader: the state of issue num in
// repo, another repository on this host, read with the tracker credential.
func (e *execClient) ForeignIssue(repo, num string) (forge.Issue, error) {
	const op = "read a cross-repo blocker"
	row, err := routeRow(e.connectors)
	if err != nil {
		return forge.Issue{}, err
	}
	if strings.Count(repo, "/") != 1 {
		return forge.Issue{}, fmt.Errorf("%q is not an owner/repo on this tracker", repo)
	}
	tr, err := e.foreignTracker(row, repo)
	var iss forge.Issue
	if err == nil {
		iss, err = tr.Issue(num)
	}
	if err != nil {
		return forge.Issue{}, noteRouted(op, err)
	}
	// Only the state decides a blocker; the foreign text stays out of core.
	return forge.Issue{Number: iss.Number, State: iss.State, ClosedAt: iss.ClosedAt, ClosedNotPlanned: iss.ClosedNotPlanned}, noteRouted(op, nil)
}

// TargetRepo implements forge.TargetRepoNamer.
func (e *execClient) TargetRepo() string { return e.repo }

// TrackerHost implements forge.TrackerHostNamer.
func (e *execClient) TrackerHost() string { return Host() }

// NativeDepsOf reads issue num's blocked_by relationships from GitHub's
// native issue-dependencies API.
func (e *execClient) NativeDepsOf(num string) ([]string, error) {
	return viaTrackerCap(e, connectortracker.CapNativeDeps, "read an issue's native dependencies", func(nr forge.NativeDepsReader) ([]string, error) { return nr.NativeDepsOf(num) })
}

// PullRequestState reads the state of the pull request served under issue
// number num. A blocker ref names it only after Issue refused the number, so a
// Connector without the read leaves that refusal standing.
func (e *execClient) PullRequestState(num string) (forge.PRState, error) {
	return viaTrackerCap(e, connectortracker.CapPullRequest, "read a pull request's state", func(pr forge.PullRequestReader) (forge.PRState, error) { return pr.PullRequestState(num) })
}

// MatchesRoute reports whether issue num is in the client's Issue route, the
// per-issue read of the route Issue itself leaves unnarrowed (ADR 0075). It
// gates on the route, not the handshake: an unrouted client matches every issue
// even on a Connector that lacks tracker.route, and a routed one is refused by
// the tracker view itself.
func (e *execClient) MatchesRoute(num string) (bool, error) {
	return viaTrackerCap(e, coreTracker, "match an issue against the route", func(rm forge.RouteMatcher) (bool, error) { return rm.MatchesRoute(num) })
}

// BlocksOf returns the issues num blocks, read from GitHub's native
// issue-dependencies API. No prose grammar declares a forward "blocks"
// relationship, so unlike DepsOf there is no body-text fallback and a lookup
// failure is returned directly (issue #1744).
func (e *execClient) BlocksOf(num string) ([]forge.Dependency, error) {
	return viaTrackerCap(e, connectortracker.CapBlocks, "read the issues an issue blocks", func(bl forge.BlockersLister) ([]forge.Dependency, error) { return bl.BlocksOf(num) })
}

// SubIssuesOf returns num's native parent and the parent's other sub-issues.
// A Connector that does not serve the read answers the zero SubIssues, "no
// siblings known", not the unsupported error its other optional reads return.
func (e *execClient) SubIssuesOf(num string) (forge.SubIssues, error) {
	subs, err := viaTrackerCap(e, connectortracker.CapSubIssues, "read an issue's sub-issues", func(sr forge.SubIssueReader) (forge.SubIssues, error) { return sr.SubIssuesOf(num) })
	if errors.Is(err, backendkit.ErrUnsupported) {
		return forge.SubIssues{}, nil
	}
	return subs, err
}

// PriorClaimState reads issue num's timeline for the most recent "unlabeled"
// event naming the Complete or Failed label (issue #2477). A claim's
// TransitionState(_, InProgress) strips that label before the recovery Taker runs,
// so the timeline is the only route back to it.
func (e *execClient) PriorClaimState(num string) (state forge.DispatchState, found bool, err error) {
	err = trackerCapOp(e, connectortracker.CapRemovedLabels, "read an issue's removed labels", func(pr forge.PriorClaimStateReader) error {
		var rerr error
		state, found, rerr = pr.PriorClaimState(num)
		return rerr
	})
	return state, found, err
}

// CloseMergedIssue closes issue num as a backstop for a merged agent PR whose
// Closes #<N> keyword GitHub's auto-close missed (issue #1892), and as the
// close for a status=already-resolved outcome (issue #4015), which must never
// read as "not planned". An already-closed issue is a no-op.
func (e *execClient) CloseMergedIssue(num string) error {
	return trackerCapOp(e, connectortracker.CapCloseIssue, "close a merged issue", func(c forge.MergeCloser) error {
		return c.CloseMergedIssue(num)
	})
}

func (e *execClient) Comment(num, body string) error {
	return trackerCapOp(e, connectortracker.CapComment, "comment on an issue", func(c forge.HostPostedCommenter) error {
		return c.Comment(num, body)
	})
}

// PostIssue files an issue against this adapter's own repo, never a
// caller-supplied one, per the do-not-trust-the-agent-target invariant (issues
// #2028, #1949). It returns the created issue's reference.
func (e *execClient) PostIssue(title, body string, labels []string) (forge.IssueRef, error) {
	return viaTrackerCap(e, connectortracker.CapFileIssue, "file an issue", func(f forge.HostPostedIssueFiler) (forge.IssueRef, error) {
		return f.PostIssue(title, body, labels)
	})
}

var _ forge.HostPostedCommenter = (*execClient)(nil)
var _ forge.HostPostedIssueFiler = (*execClient)(nil)

// SearchIssues implements forge.IssueSearcher (issue #6895). text comes from an
// untrusted Box; the Connector quotes each term and rejects text that could
// break out of the quoting.
func (e *execClient) SearchIssues(text string, state forge.IssueState, label string, limit int) ([]forge.Issue, error) {
	return viaTrackerCap(e, connectortracker.CapSearchIssues, "search issues", func(s forge.IssueSearcher) ([]forge.Issue, error) { return s.SearchIssues(text, state, label, limit) })
}
