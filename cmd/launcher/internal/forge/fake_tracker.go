package forge

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// IssueTrackerFake is the tracker-capability slice of Fake: every field
// IssueTracker and its optional LandingRecorder, IssueCloser, MergeCloser, and
// AbandonedFlagger interfaces read or write.
type IssueTrackerFake struct {
	*core

	labels DispatchLabels
	// Route narrows ListIssues and CountReady to issues carrying every label
	// selector, and the AsIssueFiler and AsLocalIssueFiler wrappers stamp it
	// onto the labels PostIssue records. Set it directly; nil is the whole
	// scope. A bare fake has no ListIssuesWithLabels (AsLabeledBacklogListed adds
	// it), so the findings dedup reads fall back to its unrouted ListOpenIssues.
	Route Route
	// VerdictLabels maps a Verdict to the label CompleteVerdict writes. Set it
	// directly: there is no constructor argument.
	VerdictLabels VerdictLabels
	issues        map[string]Issue
	// NativeDeps, keyed by issue number, is returned by NativeDepsOf and wins
	// over body parsing in DepsOf when non-empty.
	// forgetest.RunTrackerContract pins that rule across every adapter.
	NativeDeps map[string][]string
	// NativeDepsErr, keyed by issue number, is returned by NativeDepsOf instead
	// of consulting NativeDeps, scripting the native-API failure DepsOf falls
	// back to body parsing for (issue #1544).
	NativeDepsErr map[string]error
	// SubIssueParents maps a child issue number to its native parent's, the
	// link SubIssuesOf reads. An issue absent from it has no parent.
	SubIssueParents map[string]string
	// SubIssuesErr, keyed by issue number, is returned by SubIssuesOf for that
	// issue.
	SubIssuesErr map[string]error
	// Foreign and ForeignErr, keyed "owner/repo#N", script ForeignIssue: the
	// state of a cross-repo blocker, or the error reading it.
	Foreign    map[string]Issue
	ForeignErr map[string]error
	// PullRequests and PullRequestErr, keyed by number, script
	// PullRequestState: the state of a pull request served under an issue
	// number, or the error reading it. Issue refuses a number in PullRequests,
	// as a Connector does.
	PullRequests   map[string]PRState
	PullRequestErr map[string]error

	// IssueErrByNum, keyed by issue number, is returned by Issue for that
	// number alone, scripting a failed raw issue read. Per-number, because one
	// overlap-gate check reads both issues and a blanket IssueErr hides which
	// side failed.
	IssueErrByNum map[string]error

	TransitionStateCalls []TransitionStateCall
	TransitionStateErr   error
	// TransitionStateErrByNum, keyed by issue number, fails TransitionState for
	// that issue alone, ahead of TransitionStateErr.
	TransitionStateErrByNum map[string]error
	CompleteVerdictCalls    []CompleteVerdictCall
	CompleteVerdictErr      error
	CommentCalls            []CommentCall
	CommentErr              error

	ListIssuesErr error
	// ListIssuesCalls records each call's state argument so a test can assert
	// the call count directly instead of inferring it (#987).
	ListIssuesCalls []DispatchState

	// IssueCalls records each call's issue number so a test can assert the
	// call count directly instead of inferring it (#1098).
	IssueCalls []string
	// IssueErr, if non-nil, is returned by every Issue call once IssueErrs is
	// drained. ListOpenIssues and ListIssues read the same issues map but never
	// consult it, so a body-fetch failure can be simulated independently (issue
	// #1632).
	IssueErr error

	// IssueErrs is a per-call queue drained before IssueErr is checked. A nil
	// entry falls through to the normal issue lookup. DepsOf and TouchesOf read
	// through Issue, so they record IssueCalls and drain both too.
	IssueErrs []error

	// NativeDepsCalls records each NativeDepsOf call's issue number, the native
	// read core's DepsOf makes, so a test can assert a dependency-graph build's
	// exact call count (issue #1632).
	NativeDepsCalls []string

	Labels []string
	// LabelsSeq, when non-empty, is a per-call queue drained by ListLabels:
	// each call pops the first slice, and Labels is used once it is exhausted.
	LabelsSeq     [][]string
	ListLabelsErr error

	CreateLabelCalls []CreateLabelCall
	CreateLabelErr   error
	// RequireLabelsExist makes the filer's PostIssue fail on any label not in
	// Labels, as GitHub's `gh issue create --label` does (issue #4400).
	RequireLabelsExist bool

	// AddLabelsCalls records each AddLabels invocation so a test can assert
	// call count and arguments directly (issue #4074).
	AddLabelsCalls []AddLabelsCall
	AddLabelsErr   error
	// RemoveLabelsErr is returned by RemoveLabels.
	RemoveLabelsErr error

	RecordLandingCalls []RecordLandingCall
	RecordLandingErr   error

	// RecordLandingPassCalls records each call in order (issue #2983).
	RecordLandingPassCalls []RecordLandingPassCall
	RecordLandingPassErr   error

	CloseIssueCalls []string
	CloseIssueErr   error

	// CloseMergedIssueCalls logs the optional MergeCloser calls separately
	// from CloseIssueCalls so a test can tell settle's post-merge backstop
	// apart from reconcile's closed: axis write (issue #1892).
	CloseMergedIssueCalls []string
	CloseMergedIssueErr   error

	FlagAbandonedCalls []string
	FlagAbandonedErr   error

	CommentsFor map[string][]Comment
	// CommentsErr, keyed by issue number, is returned by Comments instead of
	// consulting CommentsFor: the fetch failure IssueText degrades to
	// body-only for (issue #3445).
	CommentsErr map[string]error

	// PriorClaimStates, keyed by issue number, scripts the terminal label a
	// claim stripped immediately before, ahead of the claims TransitionState
	// itself observed. An absent key with no observed claim means not found
	// (ok=false), like a fresh dispatch carrying no prior terminal label.
	PriorClaimStates   map[string]DispatchState
	PriorClaimStateErr error
	// priorClaims is the terminal state the latest claim that stripped one
	// stripped, per issue. A claim stripping none keeps the older entry, as
	// github's latest-unlabeled-event read does.
	priorClaims map[string]DispatchState
}

var _ IssueTracker = (*IssueTrackerFake)(nil)
var _ CommentLister = (*IssueTrackerFake)(nil)
var _ IssueLabeler = (*IssueTrackerFake)(nil)
var _ IssueUnlabeler = (*IssueTrackerFake)(nil)

// TransitionStateCall records a single TransitionState invocation.
type TransitionStateCall struct {
	Num      string
	From, To DispatchState
}

// CompleteVerdictCall records a single CompleteVerdict invocation.
type CompleteVerdictCall struct {
	Num     string
	Verdict Verdict
}

// CreateLabelCall records a single CreateLabel invocation.
type CreateLabelCall struct {
	Name, Description, Color string
}

// AddLabelsCall records a single AddLabels invocation.
type AddLabelsCall struct {
	Num    string
	Labels []string
}

// CommentCall records a single Comment invocation.
type CommentCall struct {
	Num, Body string
}

// CommentBodies returns the bodies Comment recorded against num, oldest first.
func (tf *IssueTrackerFake) CommentBodies(num string) []string {
	var bodies []string
	for _, c := range tf.CommentCalls {
		if c.Num == num {
			bodies = append(bodies, c.Body)
		}
	}
	return bodies
}

func (tf *IssueTrackerFake) ListIssues(state DispatchState) ([]Issue, error) {
	var out []Issue
	err := tf.read(kindListIssues(state), &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		tf.ListIssuesCalls = append(tf.ListIssuesCalls, state)
		if tf.ListIssuesErr != nil {
			return nil, tf.ListIssuesErr
		}
		return tf.listState(state), nil
	})
	return out, err
}

// CountReady implements DemandCounter. It shares ListIssuesErr with
// ListIssues (a failing tracker fails both) but, unlike ListIssues, is not
// recorded in ListIssuesCalls, so a demand probe never perturbs a test that
// asserts which states the dispatch loop listed.
func (tf *IssueTrackerFake) CountReady(_ bool) (int, error) {
	var n int
	err := tf.read(kindCountReady, &n, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		if tf.ListIssuesErr != nil {
			return nil, tf.ListIssuesErr
		}
		return len(tf.listState(Dispatchable)), nil
	})
	return n, err
}

// ProbeInterval implements DemandCounter.
func (tf *IssueTrackerFake) ProbeInterval() time.Duration { return time.Second }

// listState returns the open issues in state, ascending by number; the
// caller holds tf.mu.
func (tf *IssueTrackerFake) listState(state DispatchState) []Issue {
	label := tf.labels.Label(state)
	if label == "" {
		// An unmapped state lists nothing (forgetest ListUnmappedState, #1742).
		return nil
	}
	var out []Issue
	for _, iss := range tf.issues {
		if iss.State == IssueClosed {
			continue
		}
		// Resolved from Labels at read time, not stored, so a test that sets
		// Labels without Priority cannot drift the two apart (#2281).
		// connectortracker resolves at its own read edge for the same reason.
		iss.Priority = ResolvePriority(iss.Labels)
		if !tf.Route.MatchesLabels(iss.Labels) {
			continue
		}
		for _, l := range iss.Labels {
			if l == label {
				out = append(out, iss)
				break
			}
		}
	}
	sortByNumber(out, false)
	return out
}

// ListOpenIssues returns every non-closed issue, ascending by number, whatever
// its dispatch label.
func (tf *IssueTrackerFake) ListOpenIssues() ([]Issue, error) {
	var out []Issue
	err := tf.read(pathListIssues, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		var open []Issue
		for _, iss := range tf.issues {
			if iss.State == IssueClosed {
				continue
			}
			iss.Priority = ResolvePriority(iss.Labels)
			open = append(open, iss)
		}
		sortByNumber(open, false)
		return open, nil
	})
	return out, err
}

// listIssuesWithLabels returns the issues in state carrying at least one of
// labels, newest (highest number) first, Body included. It stays lowercase so
// a bare *IssueTrackerFake never satisfies LabeledBacklogLister; only
// labeledBacklogIssueTracker promotes it to the exported name. Unlike listState
// it ignores Route, as the real listers do.
func (tf *IssueTrackerFake) listIssuesWithLabels(state IssueState, labels []string) ([]Issue, error) {
	var out []Issue
	err := tf.read(pathLabeledIssues, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		var found []Issue
		for _, iss := range tf.issues {
			if (iss.State == IssueClosed) != (state == IssueClosed) {
				continue
			}
			if !slices.ContainsFunc(iss.Labels, func(l string) bool { return slices.Contains(labels, l) }) {
				continue
			}
			iss.Priority = ResolvePriority(iss.Labels)
			found = append(found, iss)
		}
		sortByNumber(found, true)
		return found, nil
	})
	return out, err
}

// allIssues returns every issue, open or closed, ascending by number. It stays
// lowercase so a bare *IssueTrackerFake never satisfies SeamLister; only
// seamListedIssueTracker promotes it to the exported AllIssues name.
func (tf *IssueTrackerFake) allIssues() ([]Issue, error) {
	var out []Issue
	err := tf.read(pathAllIssues, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		var all []Issue
		for _, iss := range tf.issues {
			iss.Priority = ResolvePriority(iss.Labels)
			all = append(all, iss)
		}
		sortByNumber(all, false)
		return all, nil
	})
	return out, err
}

func (tf *IssueTrackerFake) Issue(num string) (Issue, error) {
	var out Issue
	err := tf.read(pathIssue, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		tf.IssueCalls = append(tf.IssueCalls, num)
		if err, ok := tf.IssueErrByNum[num]; ok {
			return nil, err
		}
		if err := popErr(&tf.IssueErrs, tf.IssueErr); err != nil {
			return nil, err
		}
		if _, ok := tf.PullRequests[num]; ok {
			return nil, fmt.Errorf("#%s is a pull request, not an issue", num)
		}
		iss, ok := tf.issues[num]
		if !ok {
			return nil, fmt.Errorf("issue %s not found", num)
		}
		iss.Priority = ResolvePriority(iss.Labels)
		return iss, nil
	})
	return out, err
}

// TransitionState swaps the from-state label for the to-state label on issue
// num, and errors on a missing issue, as every adapter does. The Fake wraps
// ErrNotFound there; adapters are not pinned to the sentinel. It mirrors the
// real adapters so a test on the Fake cannot pass while they misbehave: a claim
// strips the TransitionRemoveLabels set (#1985) and any verdict label, and
// errors on ErrAlreadyClaimed without mutating labels when num already carries
// InProgress (#3887, not atomic, as for the adapters); a landing strips a stale
// Failed (#4651); a target state with no label is refused, as connectortracker
// does (#6995).
//
// That policy runs here in core, as for every Connector-backed tracker: the
// backend only answers the transition primitive, the issue read, and
// editLabels.
func (tf *IssueTrackerFake) TransitionState(num string, from, to DispatchState) error {
	tf.Fire("TransitionState")
	// The transition primitive is a no-op carrying only the spy and scripted
	// refusals; the labels below carry the change. Unlike connectortracker
	// (writes.go), it crosses before the claim check, keeping the
	// TransitionStateCalls/TransitionStateErr order tests rely on.
	err := tf.call(http.MethodPost, pathTransition, nil, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		tf.TransitionStateCalls = append(tf.TransitionStateCalls, TransitionStateCall{num, from, to})
		if err := tf.TransitionStateErrByNum[num]; err != nil {
			return nil, err
		}
		return nil, tf.TransitionStateErr
	})
	if err != nil {
		return err
	}
	labels, err := tf.existingLabels(num)
	if err != nil {
		return err
	}
	dl, vl := tf.labelSets()
	if dl.AlreadyClaimed(from, to, labels) {
		return fmt.Errorf("fake: issue %s: %w (%q)", num, ErrAlreadyClaimed, dl.Label(to))
	}
	toLabel := dl.Label(to)
	if toLabel == "" {
		return fmt.Errorf("fake: no status mapping or fallback label configured for state %v", to)
	}
	if to == InProgress {
		tf.notePriorClaim(num, dl, labels)
	}
	return tf.editLabels(num, []string{toLabel}, TransitionRemoveLabels(dl, vl, from, to), nil)
}

// notePriorClaim remembers the terminal label a claim of num is about to strip,
// the one trace of it PriorClaimState can read back. When labels carry both
// terminals, Complete wins.
func (tf *IssueTrackerFake) notePriorClaim(num string, dl DispatchLabels, labels []string) {
	tf.mu.Lock()
	defer tf.mu.Unlock()
	for _, st := range []DispatchState{Complete, Failed} {
		if l := dl.Label(st); l != "" && slices.Contains(labels, l) {
			if tf.priorClaims == nil {
				tf.priorClaims = map[string]DispatchState{}
			}
			tf.priorClaims[num] = st
			return
		}
	}
}

// labelSets snapshots the dispatch and verdict labels under tf.mu.
func (tf *IssueTrackerFake) labelSets() (DispatchLabels, VerdictLabels) {
	tf.mu.Lock()
	defer tf.mu.Unlock()
	return tf.labels, tf.VerdictLabels
}

// CompleteVerdict swaps the InProgress label for verdict's terminal label on
// issue num, erroring on a missing issue like TransitionState. It first errors
// without mutating labels unless num carries InProgress, the double-dispatch
// guard forgetest.RunTrackerContract pins (#701). CompleteVerdictErr rides the
// editLabels pre hook, so it is consulted only after the missing-issue,
// no-verdict-label and not-in-progress checks: scripting it on an unseeded
// issue yields ErrNotFound, not the scripted error.
func (tf *IssueTrackerFake) CompleteVerdict(num string, verdict Verdict) error {
	tf.mu.Lock()
	tf.CompleteVerdictCalls = append(tf.CompleteVerdictCalls, CompleteVerdictCall{num, verdict})
	tf.mu.Unlock()
	dl, vl := tf.labelSets()
	add := vl.Label(verdict)
	labels, err := tf.existingLabels(num)
	if err != nil {
		return err
	}
	if add == "" {
		return fmt.Errorf("issue %s: no label configured for verdict %v", num, verdict)
	}
	var remove []string
	if r := dl.Label(InProgress); r != "" {
		if !slices.Contains(labels, r) {
			return fmt.Errorf("issue %s: expected %q label, issue has %v", num, r, labels)
		}
		remove = []string{r}
	}
	return tf.editLabels(num, []string{add}, remove, func() error {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		return tf.CompleteVerdictErr
	})
}

// issueAnswer is issueLabels' answer over pathIssue.
type issueAnswer struct {
	Labels []string
	OK     bool
}

// issueLabels reads num's labels through the Connector for core-side policy. It
// is not the public Issue read: it records no IssueCalls and consumes none of
// the IssueErr scripting, which belongs to callers' own reads of the issue.
func (tf *IssueTrackerFake) issueLabels(num string) ([]string, bool, error) {
	return tf.issueLabelsAt(pathIssue, num)
}

// issueLabelsAt is issueLabels crossing as kind, so a caller can give its read
// a kind of its own.
func (tf *IssueTrackerFake) issueLabelsAt(kind, num string) ([]string, bool, error) {
	var out issueAnswer
	err := tf.read(kind, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		iss, ok := tf.issues[num]
		return issueAnswer{append([]string(nil), iss.Labels...), ok}, nil
	})
	return out.Labels, out.OK, err
}

// existingLabels is issueLabels for a write: a missing issue is an error
// wrapping ErrNotFound.
func (tf *IssueTrackerFake) existingLabels(num string) ([]string, error) {
	labels, ok, err := tf.issueLabels(num)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("fake: issue %s: %w", num, ErrNotFound)
	}
	return labels, nil
}

// editLabels is the editLabels primitive: it strips remove from num's labels,
// then appends each add not already present. It holds no policy. pre, if
// non-nil, runs first in the backend, outside the Fake's lock, and may refuse the
// write, the seam for a caller's spy and scripted error.
func (tf *IssueTrackerFake) editLabels(num string, add, remove []string, pre func() error) error {
	return tf.call(http.MethodPost, pathEditLabels, nil, func() (any, error) {
		if pre != nil {
			if err := pre(); err != nil {
				return nil, err
			}
		}
		tf.mu.Lock()
		defer tf.mu.Unlock()
		iss, ok := tf.issues[num]
		if !ok {
			return nil, fmt.Errorf("issue %s not found", num)
		}
		next := slices.DeleteFunc(slices.Clone(iss.Labels), func(l string) bool { return slices.Contains(remove, l) })
		for _, l := range add {
			if !slices.Contains(next, l) {
				next = append(next, l)
			}
		}
		iss.Labels = next
		tf.issues[num] = iss
		return nil, nil
	})
}

var _ NativeDepsReader = (*IssueTrackerFake)(nil)

// NativeDepsOf returns num's scripted NativeDeps, or NativeDepsErr[num] when
// set. It records num in NativeDepsCalls, the spy for a dependency-graph build
// (forge.DepsOf calls it once per issue).
func (tf *IssueTrackerFake) NativeDepsOf(num string) ([]string, error) {
	var out []string
	err := tf.read(pathNativeDeps, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		tf.NativeDepsCalls = append(tf.NativeDepsCalls, num)
		if err := tf.NativeDepsErr[num]; err != nil {
			return nil, err
		}
		return tf.NativeDeps[num], nil
	})
	return out, err
}

// BlocksOf returns every issue number keyed in NativeDeps whose own deps name
// num as a blocker, the reverse of DepsOf (issue #1744), always
// DepSourceNative. It sorts numerically only for deterministic assertions; a
// real adapter may order the set its way.
func (tf *IssueTrackerFake) BlocksOf(num string) ([]Dependency, error) {
	var out []Dependency
	err := tf.read(pathBlocks, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		var ids []string
		for child, blockers := range tf.NativeDeps {
			if slices.Contains(blockers, num) {
				ids = append(ids, child)
			}
		}
		sort.Slice(ids, func(i, j int) bool {
			ni, ei := strconv.Atoi(ids[i])
			nj, ej := strconv.Atoi(ids[j])
			if ei == nil && ej == nil {
				return ni < nj
			}
			return ids[i] < ids[j]
		})
		return WithSource(ids, DepSourceNative), nil
	})
	return out, err
}

var _ SubIssueReader = (*IssueTrackerFake)(nil)

// SubIssuesOf returns num's parent per SubIssueParents and that parent's other
// children, ascending by number. An issue with no parent returns the zero
// SubIssues.
func (tf *IssueTrackerFake) SubIssuesOf(num string) (SubIssues, error) {
	var out SubIssues
	err := tf.read(pathSubIssues, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		if err, ok := tf.SubIssuesErr[num]; ok {
			return nil, err
		}
		parent, ok := tf.SubIssueParents[num]
		if !ok {
			return SubIssues{}, nil
		}
		p := tf.issues[parent]
		p.Number = parent
		res := SubIssues{Parent: &p}
		for child, par := range tf.SubIssueParents {
			if par == parent && child != num {
				c := tf.issues[child]
				c.Number = child
				res.Siblings = append(res.Siblings, c)
			}
		}
		sortByNumber(res.Siblings, false)
		return res, nil
	})
	return out, err
}

func (tf *IssueTrackerFake) Comment(num, body string) error {
	tf.Fire("Comment")
	return tf.call(http.MethodPost, pathComment, nil, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		tf.CommentCalls = append(tf.CommentCalls, CommentCall{num, body})
		return nil, tf.CommentErr
	})
}

// Comments returns num's scripted CommentsFor entry. An unscripted number
// yields nil and no error, matching an issue with no comments.
func (tf *IssueTrackerFake) Comments(num string) ([]Comment, error) {
	var out []Comment
	err := tf.read(pathComments, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		if err, ok := tf.CommentsErr[num]; ok {
			return nil, err
		}
		return tf.CommentsFor[num], nil
	})
	return out, err
}

func (tf *IssueTrackerFake) ListLabels() ([]string, error) {
	var out []string
	err := tf.read(pathLabels, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		if tf.ListLabelsErr != nil {
			return nil, tf.ListLabelsErr
		}
		src := tf.Labels
		if len(tf.LabelsSeq) > 0 {
			src = tf.LabelsSeq[0]
			tf.LabelsSeq = tf.LabelsSeq[1:]
		}
		return append([]string{}, src...), nil
	})
	return out, err
}

func (tf *IssueTrackerFake) CreateLabel(name, description, color string) error {
	return tf.call(http.MethodPost, pathLabels, nil, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		tf.CreateLabelCalls = append(tf.CreateLabelCalls, CreateLabelCall{name, description, color})
		if tf.CreateLabelErr == nil {
			tf.Labels = append(tf.Labels, name)
		}
		return nil, tf.CreateLabelErr
	})
}

// missingLabels returns the labels a RequireLabelsExist PostIssue rejects. The
// caller holds tf.mu.
func (tf *IssueTrackerFake) missingLabels(labels []string) []string {
	if !tf.RequireLabelsExist {
		return nil
	}
	var out []string
	for _, l := range labels {
		if !slices.Contains(tf.Labels, l) {
			out = append(out, l)
		}
	}
	return out
}

// AddLabels implements the optional IssueLabeler interface (issue #4074). It
// errors on an unknown num, unlike TransitionState: its caller always names an
// issue it just filed, so a missing one is a fake-setup bug.
func (tf *IssueTrackerFake) AddLabels(num string, labels []string) error {
	return tf.editLabels(num, labels, nil, func() error {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		tf.AddLabelsCalls = append(tf.AddLabelsCalls, AddLabelsCall{Num: num, Labels: append([]string(nil), labels...)})
		return tf.AddLabelsErr
	})
}

// RemoveLabels implements the optional IssueUnlabeler interface (issue #8273).
// It errors on an unknown num, like AddLabels.
func (tf *IssueTrackerFake) RemoveLabels(num string, labels []string) error {
	return tf.editLabels(num, nil, labels, func() error {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		return tf.RemoveLabelsErr
	})
}

// SetIssue upserts an issue into the fake store.
func (tf *IssueTrackerFake) SetIssue(iss Issue) {
	tf.mu.Lock()
	defer tf.mu.Unlock()
	tf.issues[iss.Number] = iss
}

func (tf *IssueTrackerFake) Probe() (string, error) { return tf.probe(pathTrackerProbe) }

// StateLabels implements LabeledTracker, returning the DispatchLabels the Fake
// was constructed with.
func (tf *IssueTrackerFake) StateLabels() DispatchLabels {
	return tf.labels
}

var _ IssueSearcher = (*IssueTrackerFake)(nil)

// SearchIssues filters the fake store by state (an unset stored State counts
// as open; a searched state other than IssueOpen or IssueClosed is an error),
// exact label, and case-insensitive substring of any term in title or body,
// newest (highest number) first, capped at limit (a negative limit is zero, as
// in the Connector path).
func (tf *IssueTrackerFake) SearchIssues(text string, state IssueState, label string, limit int) ([]Issue, error) {
	var out []Issue
	// Reads on pathListIssues's Route on purpose: an error injected for
	// list-issues also fails search. The state check sits inside the read so a
	// Connector-backed fake still crosses the Connector first.
	err := tf.read(kindSearchIssues, &out, func() (any, error) {
		if state != IssueOpen && state != IssueClosed {
			return nil, fmt.Errorf("fake tracker: unsupported issue state %q", state)
		}
		return tf.searchIssues(text, state, label, limit), nil
	})
	return out, err
}

func (tf *IssueTrackerFake) searchIssues(text string, state IssueState, label string, limit int) []Issue {
	tf.mu.Lock()
	defer tf.mu.Unlock()
	terms := strings.Fields(strings.ToLower(text))
	var out []Issue
	for _, iss := range tf.issues {
		if (iss.State == IssueClosed) != (state == IssueClosed) {
			continue
		}
		if label != "" && !slices.Contains(iss.Labels, label) {
			continue
		}
		hay := strings.ToLower(iss.Title + "\n" + iss.Body)
		if slices.ContainsFunc(terms, func(t string) bool { return strings.Contains(hay, t) }) {
			iss.Priority = ResolvePriority(iss.Labels)
			out = append(out, iss)
		}
	}
	sortByNumber(out, true)
	if limit = max(limit, 0); len(out) > limit {
		out = out[:limit]
	}
	return out
}

// MatchesRoute implements RouteMatcher. It reads the labels via issueLabelsAt,
// not Issue, so it records no IssueCalls; its read carries a query so CountReads
// tells it from an Issue read.
func (tf *IssueTrackerFake) MatchesRoute(num string) (bool, error) {
	labels, ok, err := tf.issueLabelsAt(kindMatchesRoute, num)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, fmt.Errorf("issue %s not found", num)
	}
	return tf.Route.MatchesLabels(labels), nil
}

var _ ForeignIssueReader = (*IssueTrackerFake)(nil)

// ForeignIssue returns the issue Foreign holds under "owner/repo#N", or
// ForeignErr's error for that key. A key in neither is not found.
func (tf *IssueTrackerFake) ForeignIssue(repo, num string) (Issue, error) {
	var out Issue
	err := tf.read(pathForeignIssue, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		key := QualifiedRef(repo, num)
		if err, ok := tf.ForeignErr[key]; ok {
			return nil, err
		}
		iss, ok := tf.Foreign[key]
		if !ok {
			return nil, fmt.Errorf("issue %s not found", key)
		}
		return iss, nil
	})
	return out, err
}

var _ PullRequestReader = (*IssueTrackerFake)(nil)

// PullRequestState returns the state PullRequests holds for num, or
// PullRequestErr's error for it. A number in neither is not found.
func (tf *IssueTrackerFake) PullRequestState(num string) (PRState, error) {
	var out PRState
	err := tf.read(pathPullRequest, &out, func() (any, error) {
		tf.mu.Lock()
		defer tf.mu.Unlock()
		if err, ok := tf.PullRequestErr[num]; ok {
			return nil, err
		}
		st, ok := tf.PullRequests[num]
		if !ok {
			return nil, fmt.Errorf("pull request %s not found", num)
		}
		return st, nil
	})
	return out, err
}

// sortByNumber orders issues by their numeric Number, descending when newest
// is set; a non-numeric Number counts as 0.
func sortByNumber(issues []Issue, newest bool) {
	sort.Slice(issues, func(i, j int) bool {
		ni, _ := strconv.Atoi(issues[i].Number)
		nj, _ := strconv.Atoi(issues[j].Number)
		if newest {
			return ni > nj
		}
		return ni < nj
	})
}
