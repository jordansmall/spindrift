package forge

import (
	"errors"
	"fmt"
	"strings"
)

// CodeForge is the seam every adapter implements: rebase, merge/landing under
// MERGE_MODE, and connectivity probe.
type CodeForge interface {
	// BranchExists reports whether branch exists on the remote, independent of
	// any PR, so a bare push with no PR yet still shows. Reconcile's gated
	// orphan reset (#1432, #600) needs it.
	BranchExists(branch string) (bool, error)
	// Merge lands ref onto the target branch: a rebase merge of the PR (github)
	// or a plain merge-and-push of the branch name (git, MERGE_MODE=immediate).
	Merge(ref string) error
	// Rebase rebases ref onto its base and force-pushes: the PR's head branch
	// (github) or the branch name itself (git).
	Rebase(ref string) error
	// Probe checks code forge connectivity and returns the resolved repo slug.
	Probe() (string, error)
}

// BundleRelay is CODE_FORGE=local's optional pre-merge landing hook (ADR 0033):
// the Box cannot push to its read-only Accumulation-repo mount, so it leaves
// its branch as a git bundle in the writable outbox, which must be relayed in
// before Merge(ref) can find that branch. Only the local adapter implements it.
type BundleRelay interface {
	// RelayBundle imports ref from the bundle file the Box left in outboxDir
	// into the Code Forge's backing repo. An error leaves the seam unlanded.
	RelayBundle(outboxDir, ref string) error
}

// LandingRef is CODE_FORGE=local's optional post-merge landing-reference
// resolver (ADR 0029, ADR 0033): it resolves the immutable Integration ref and
// commit sha the landing: field records. It takes no ref argument because that
// value belongs to the adapter's own fixed Integration branch, baked in at
// construction, not to whichever branch was merged.
type LandingRef interface {
	// LandingRef resolves the landing reference, once a merge has landed.
	LandingRef() (string, error)
}

// LandingRepair is CODE_FORGE=local's optional bookkeeping-repair interface (ADR
// 0029, ADR 0033, issue #1809): it heals a seam whose merge landed but whose
// post-merge LandingRef call never ran, leaving a stale LandingBranchRef
// recorded. Reconcile's sweep holds one Code Forge instance, constructed with
// an empty parent, across a mixed-parent batch, so IntegrationTip takes one.
type LandingRepair interface {
	// IntegrationTip resolves parent's own Integration branch to its current
	// landing-ready "<branch>@<sha>" reference, the same grammar LandingRef
	// produces for the fresh-merge path.
	IntegrationTip(parent string) (string, error)
}

// LandingContainmentQuery is CODE_FORGE=local's single no-network
// merge-observation seam (issues #2129, #1734, #2151, ADR 0033), used by both
// reconcile's closing authority and the wave engine's dependent blocker gate.
// scope's parent is an explicit argument, not the adapter's construction-time
// one, so one shared instance answers for any parent in a mixed pass.
type LandingContainmentQuery interface {
	// LandingContained reports whether landing's commit already sits in scope's
	// own Integration branch, by git ancestry or by patch-equivalence, since a
	// rebase-based land (issue #1889) replays commits under new shas. A commit
	// this cannot resolve, or that has not reached scope, reports (false, nil);
	// an error is reserved for a genuine local-git failure.
	LandingContained(landing Landing, scope SeedScope) (contained bool, err error)
}

// ErrRunLinkUnread marks a CheckRun whose rollup read succeeded but whose
// run-link lookup failed, whatever the failure's class.
var ErrRunLinkUnread = errors.New("CI run link unread")

// RunLinkUnread wraps err as a run-link lookup failure, matching ErrRunLinkUnread.
func RunLinkUnread(err error) error { return fmt.Errorf("%w: %w", ErrRunLinkUnread, err) }

// CIRunReporter is the optional interface for a PRForge that can name the CI
// run behind a PR's head commit (github only, issue #4962). Forgejo has no
// equivalent and does not implement it.
type CIRunReporter interface {
	// CheckRun returns CheckState's rollup state together with the URL of the CI
	// run for the PR's head commit, or "" when none is registered yet. One call
	// returns both so a poll loop spends one forge call per tick. When the
	// rollup read succeeds but the run-link lookup fails, it returns the rollup
	// state, "" and an error wrapping ErrRunLinkUnread, so a caller can treat
	// the link as unknown for that read rather than as "no run registered".
	CheckRun(url string) (RollupState, string, error)
}

// CIRerunner is the optional interface for a PRForge that can re-run the
// failed CI jobs behind a PR's head commit (the optional `forge.ciRerun` capability, issue #6730).
type CIRerunner interface {
	// RerunFailedCI re-runs the failed jobs of the PR's head-commit CI runs.
	RerunFailedCI(url string) error

	// NeverStartedChecks names the failing checks on the PR's head commit that
	// were cancelled before any runner ran a step (empty when none). Such a
	// check failed for want of a runner, not for the change, so a re-run is the
	// remedy rather than a fix pass.
	NeverStartedChecks(url string) ([]string, error)
}

// ThreadReplier is the optional interface for a PRForge that can reply in one
// of a PR's review threads (the optional `forge.threadReply` capability). It
// never resolves the thread.
type ThreadReplier interface {
	// ReplyToThread posts body as a reply in the review thread whose id is
	// thread, on the PR at url.
	ReplyToThread(url, thread, body string) error
}

// PRForge is the optional PR, CI-rollup, and auto-merge interface. Only adapters
// that open pull requests and watch CI implement it (github, forgejo); the
// push-only git adapter does not. Callers discover it with a type assertion.
type PRForge interface {
	// OpenPRForBranch returns the open PR for branch, if any, draft or not
	// (issue #2408): a stranded draft is exactly as adoptable as a ready PR.
	OpenPRForBranch(branch string) (PR, bool, error)
	// PRForBranch returns the URL of any PR (any state) for branch, if any.
	PRForBranch(branch string) (string, bool, error)
	// PRState returns the canonical state of the given PR URL.
	PRState(url string) (PRState, error)
	// Mergeable reports whether the PR's changes conflict with its base branch,
	// as distinct from CI checks or branch-protection gating.
	Mergeable(url string) (MergeableState, error)
	// CheckState returns the aggregate CI rollup state for the PR's head commit.
	CheckState(url string) (RollupState, error)
	// HeadCommitSHA returns the PR's current head commit SHA. selfHealGate
	// compares it across a fix pass to tell a genuine push, which restarts CI,
	// from a no-op pass whose stale terminal rollup would read as a fresh red
	// (issue #1980).
	HeadCommitSHA(url string) (string, error)
	// NeedsUpdate reports whether the PR's base branch has commits its head
	// lacks. A PR can need updating and still be MERGEABLE: that gap let #670
	// and #672, each green alone, land a combined compile break (issue #936).
	NeedsUpdate(url string) (bool, error)
	// FailureDetail returns each failing check's name, state, and summary for
	// the PR's head commit, plus a capped log excerpt when the adapter can read
	// one, or "" when nothing is failing. Best-effort: on error callers proceed
	// without it rather than failing their own operation.
	FailureDetail(url string) (string, error)
	// ListPRFiles returns every path changed by the PR (added, modified, deleted).
	ListPRFiles(url string) ([]string, error)
	// CanAutoMerge reports whether the repository allows the forge's native
	// auto-merge.
	CanAutoMerge() (bool, error)
	// EnqueueAutoMerge enqueues native auto-merge for the PR.
	EnqueueAutoMerge(prURL string) error
	// MarkReady flips the PR out of draft. Marking an already-ready PR succeeds
	// rather than reporting a failure.
	MarkReady(prURL string) error
	// CommentPR posts a comment on the PR itself, not on its closing issue.
	CommentPR(prURL, body string) error
	// MarkDraft flips the PR back to draft. Marking an already-draft PR
	// succeeds rather than reporting a failure.
	MarkDraft(prURL string) error
}

// DraftPRCreator is the optional host-side draft-PR creation interface (issue
// #1914): under BOX_FORGE_AND_ISSUE_ACCESS=read-only the Box holds no write
// token, so the Launcher opens the draft PR from a title, body, base, and head
// the Box supplies. Only meaningful alongside PRForge; implemented regardless
// of the Box's access mode (issue #4071).
type DraftPRCreator interface {
	// CreateDraftPR opens a draft PR from head onto base and returns its URL.
	// created is false when the adapter adopted a pre-existing open PR for
	// head after a duplicate refusal (issue #2407); settle's reconstructed-PR
	// path (issue #2447) must not overwrite an adopted PR's title and body.
	CreateDraftPR(title, body, base, head string) (url string, created bool, err error)
}

// BranchPusher is the optional host-credentialed push interface (issue #4071,
// ADR 0057): github and forgejo base adapters implement it regardless of the
// Box's access mode, backed by the same relay clone the bundle relay uses.
type BranchPusher interface {
	// PushBranch pushes localRef from the git repo at srcDir onto branch on
	// the target repo, creating it. It refuses when branch already exists on
	// the target, and when branch is base, before any clone or network work
	// (issue #4104).
	PushBranch(srcDir, localRef, branch, base string) error
}

// MirrorSeeder is the optional host-credentialed repo-fetch interface: the
// github adapter and the Connector forge (forgejo only through it) implement
// it, backed by the host's own git credential. It is how a read-only Box gets the target repo with no
// forge credential: the host seeds a mirror, the Box clones that.
type MirrorSeeder interface {
	// SeedMirror makes dir a bare mirror of the target repo's branches, with
	// the host's own credential and HEAD at the base branch, so every remote
	// branch (a fix pass's own agent branch included) is a local head a clone
	// of dir sees as origin/<branch>. It fails when the base is not on the
	// remote, naming the remote's default branch.
	SeedMirror(dir string) error
}

// BranchDeleter is the optional host-credentialed branch-delete interface
// (issue #4112, ADR 0057). The butler patch rung uses it to remove a branch
// it just pushed when the draft PR create then fails, so a failed patch
// leaves no orphan branch.
type BranchDeleter interface {
	// DeleteBranch deletes branch from the target repo, refusing what
	// ValidateBranchDelete rejects before any network call. A missing branch
	// is an error, not a no-op: the one caller only names a branch it just
	// pushed.
	DeleteBranch(branch, base string) error
}

// ValidateBranchDelete is the guard every BranchDeleter runs before any
// network call, the delete-side twin of bundlerelay.PushBranch's own (issue
// #4104): a leading "-" would parse as an option, and branch == base would
// delete the branch patches land onto.
func ValidateBranchDelete(backend, branch, base string) error {
	if branch == "" || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("%s: delete branch: invalid branch %q", backend, branch)
	}
	if strings.TrimPrefix(branch, "refs/heads/") == strings.TrimPrefix(base, "refs/heads/") {
		return fmt.Errorf("%s: delete branch: branch %q is the base branch", backend, branch)
	}
	return nil
}

// BranchProtectionForge is the optional branch-protection-query interface (issue
// #2570): only a forge with a protection API (github, forgejo) implements it.
// Callers discover it with a type assertion, as with PRForge.
type BranchProtectionForge interface {
	// BranchProtected reports whether branch has protection configured. A
	// non-nil error means the probe could not determine the answer, a
	// permission error for instance; a definitive "not protected" is
	// (false, nil).
	BranchProtected(branch string) (bool, error)
}

// BundleCommitSubjects is settle's read-only PR-intent fallback (issue #2447):
// when a read-only Box's status=ready outcome carries no usable
// SPINDRIFT_PR_INTENT line, settle builds the draft PR's title and body from
// the relayed branch's commits rather than blocking a finished hand-off. Only
// meaningful alongside BundleRelay and DraftPRCreator.
type BundleCommitSubjects interface {
	// CommitSubjects returns the one-line commit subjects the bundle at
	// outboxDir/seambundle.FileName carries for ref, relative to base, oldest first.
	CommitSubjects(outboxDir, base, ref string) ([]string, error)
}

// MergeCommitReader reads the commit a merged PR landed as on the base branch,
// for the Dispatch Record's revert judgement (issue #4950). Only a forge whose
// API reports it (github, forgejo) implements it.
type MergeCommitReader interface {
	// MergeCommit returns the commit the forge reports for the merged PR at
	// url: for a rebase merge, the last rebased commit. "" means the forge
	// reports none, for instance because the PR is not merged.
	MergeCommit(url string) (string, error)
}

// PRHeadRebaser is a PR forge that rebases a PR's head branch. The caller names
// the head it expects, the agent branch core derives. An implementation that
// reads the PR's head from a source core does not trust (a guest Connector)
// refuses a differing head before any git runs and refuses a plain Rebase
// outright; one reading the head from core's own API may ignore it (issue
// #6961).
type PRHeadRebaser interface {
	RebasePRHead(prURL, head string) error
}

// RebasePinned rebases ref through cf, pinned to head whenever cf resolves
// PRHeadRebaser: the policy that keeps a rebase off any branch but the agent's.
func RebasePinned(cf CodeForge, ref, head string) error {
	if r := ResolveCodeForge(cf).PRHeadRebaser; r != nil {
		return r.RebasePRHead(ref, head)
	}
	return cf.Rebase(ref)
}

// AgentBranchName is the one place the agent branch name is built from its
// prefix (issue #444). It is core policy, not a forge method: every caller,
// host-side and in-Box, passes the configured BRANCH_PREFIX.
func AgentBranchName(prefix, num string) string {
	return prefix + num
}

// ReviewThread is one PR review thread: a conversation a reviewer started on a
// line of the diff. Line is 0 when the forge has none (an outdated thread keeps
// OriginalLine). Outdated reports that the diff the thread was left on has
// since changed; Resolved that a reviewer marked it done.
type ReviewThread struct {
	ID           string
	Path         string
	Line         int
	OriginalLine int
	DiffHunk     string
	Outdated     *bool  // nil: the forge does not report it, which is not false
	CommitID     string // the commit the line counts lines in (old side when base-side), when not the PR head
	Resolved     bool
	// Comments are the thread's comments, oldest first, in the issue-comment
	// shape so they pass the same trust filtering.
	Comments []Comment
}

// Review is one PR review summary. State is as the forge reports it (for
// example APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED); Dismissed is true
// for a dismissed review; CommitID is the head the review was left on.
type Review struct {
	ID              string
	Author          string
	State           string
	Body            string
	Dismissed       bool
	Minimized       bool
	MinimizedReason string
	CommitID        string
	SubmittedAt     string
	// Bot is true when the forge reports the author as an automated account.
	// Adapters that cannot tell leave it false.
	Bot bool
}

// PRReview is what a PR's reviewers have said: its review threads and its
// review summaries.
type PRReview struct {
	Threads []ReviewThread
	Reviews []Review
}

// PRReviewReader is the optional interface for a PRForge that can read a
// PR's review feedback (the optional `forge.reviewThreads` capability).
type PRReviewReader interface {
	// PRReview returns every review thread and every review summary of the PR,
	// each oldest first (PRReviewText sorts by time itself, so this order only
	// breaks ties), resolved, outdated and dismissed ones included: filtering
	// is the caller's job.
	PRReview(url string) (PRReview, error)
}
