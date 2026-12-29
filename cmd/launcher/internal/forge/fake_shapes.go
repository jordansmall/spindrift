package forge

import "fmt"

// wrappedFake is embedded by every IssueTracker shape wrapper below (issue
// #6831). Embedding the IssueTracker interface value hides the Fake's
// capabilities, NativeDepsOf among them; promoting it back here keeps
// forge.DepsOf reading native dependencies through any shape.
type wrappedFake struct{ f *Fake }

func (w wrappedFake) NativeDepsOf(num string) ([]string, error) { return w.f.NativeDepsOf(num) }

var (
	_ NativeDepsReader = issueFilerTracker{}
	_ NativeDepsReader = noLandingIssueTracker{}
	_ NativeDepsReader = localShapedIssueTracker{}
	_ NativeDepsReader = localIssueFilerTracker{}
	_ NativeDepsReader = forgejoShapedIssueTracker{}
	_ NativeDepsReader = seamListedIssueTracker{}
	_ NativeDepsReader = fullyPaginatedIssueTracker{}
	_ NativeDepsReader = labeledBacklogIssueTracker{}
)

// issueFilerTracker adds HostPostedIssueFiler to a Fake (issue #2028, issue
// #1964). It stays gated behind AsIssueFiler so a bare *Fake used as an
// IssueTracker elsewhere never silently satisfies HostPostedIssueFiler too.
type issueFilerTracker struct {
	IssueTracker
	wrappedFake
}

// AsIssueFiler returns f wrapped so it satisfies IssueTracker and HostPostedIssueFiler.
func (f *Fake) AsIssueFiler() IssueTracker {
	return issueFilerTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

func (i issueFilerTracker) PostIssue(title, body string, labels []string) (IssueRef, error) {
	labels = i.f.Route.StampLabels(labels)
	return i.f.postIssue(title, body, labels, func() error {
		if missing := i.f.missingLabels(labels); len(missing) > 0 {
			return fmt.Errorf("could not add label: %q not found", missing)
		}
		return nil
	})
}

// AddLabels promotes IssueTrackerFake's AddLabels (issue #4074): the butler's
// patch rung files with AsIssueFiler() and, on a failed patch push or PR
// create, must add a work dispatch label to the issue it just filed.
func (i issueFilerTracker) AddLabels(num string, labels []string) error {
	return i.f.AddLabels(num, labels)
}

var _ HostPostedIssueFiler = issueFilerTracker{}
var _ IssueLabeler = issueFilerTracker{}

// noLandingIssueTracker hides a Fake's RecordLanding and CloseIssue so a
// type assertion against either reports absence, matching connectortracker,
// which implements neither (ADR 0029).
type noLandingIssueTracker struct {
	IssueTracker
	wrappedFake
}

// AsNoLandingRecorder returns f in the github adapter's shape: no LandingRecorder or IssueCloser.
func (f *Fake) AsNoLandingRecorder() IssueTracker {
	return noLandingIssueTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

// localShapedIssueTracker matches the real local adapter (issue #1892):
// IssueCloser but never MergeCloser, even when paired with a PRForge Code
// Forge, since ISSUE_TRACKER=local + CODE_FORGE=github is a valid pairing.
type localShapedIssueTracker struct {
	IssueTracker
	wrappedFake
}

func (l localShapedIssueTracker) RecordLanding(num, landing string) error {
	return l.f.RecordLanding(num, landing)
}

// RecordLandingPass promotes the same optional method RecordLanding does
// (issue #2983): the real local adapter implements both on one *LocalTracker.
func (l localShapedIssueTracker) RecordLandingPass(num string, pass int, kind string) error {
	return l.f.RecordLandingPass(num, pass, kind)
}

func (l localShapedIssueTracker) CloseIssue(num string) error {
	return l.f.CloseIssue(num)
}

// AsLocalShaped returns f in the local adapter's shape: LandingRecorder, LandingPassRecorder, and IssueCloser, but no MergeCloser.
func (f *Fake) AsLocalShaped() IssueTracker {
	return localShapedIssueTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

// localIssueFilerTracker is the real local adapter's combined shape (issue
// #2592): AsLocalShaped lacks PostIssue, and AsIssueFiler embeds the
// IssueTracker interface value, so it promotes neither RecordLanding nor
// CloseIssue.
type localIssueFilerTracker struct {
	IssueTracker
	wrappedFake
}

func (l localIssueFilerTracker) RecordLanding(num, landing string) error {
	return l.f.RecordLanding(num, landing)
}

// RecordLandingPass promotes the same optional method RecordLanding does
// (issue #2983): the real local adapter implements both on one *LocalTracker.
func (l localIssueFilerTracker) RecordLandingPass(num string, pass int, kind string) error {
	return l.f.RecordLandingPass(num, pass, kind)
}

func (l localIssueFilerTracker) CloseIssue(num string) error {
	return l.f.CloseIssue(num)
}

func (l localIssueFilerTracker) PostIssue(title, body string, labels []string) (IssueRef, error) {
	ref, err := l.f.postIssue(title, body, l.f.Route.StampLabels(labels), nil)
	ref.ID = "" // the local tracker's ref carries no ID
	return ref, err
}

// AsLocalIssueFiler returns f in the local adapter's combined shape, AsLocalShaped plus HostPostedIssueFiler (issue #2592).
func (f *Fake) AsLocalIssueFiler() IssueTracker {
	return localIssueFilerTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

var _ HostPostedIssueFiler = localIssueFilerTracker{}
var _ LandingRecorder = localIssueFilerTracker{}
var _ LandingPassRecorder = localIssueFilerTracker{}
var _ IssueCloser = localIssueFilerTracker{}

// forgejoShapedIssueTracker adds MergeCloser while hiding RecordLanding and
// CloseIssue by embedding the IssueTracker interface value rather than
// *Fake.
type forgejoShapedIssueTracker struct {
	IssueTracker
	wrappedFake
}

func (fs forgejoShapedIssueTracker) CloseMergedIssue(num string) error {
	return fs.f.CloseMergedIssue(num)
}

// AddLabels promotes IssueTrackerFake's AddLabels (issue #4074), which
// embedding the IssueTracker interface value would otherwise hide, as for
// issueFilerTracker.
func (fs forgejoShapedIssueTracker) AddLabels(num string, labels []string) error {
	return fs.f.AddLabels(num, labels)
}

// AsForgejoShaped returns f in the forgejo adapter's shape: MergeCloser and IssueLabeler, but no LandingRecorder or IssueCloser.
func (f *Fake) AsForgejoShaped() IssueTracker {
	return forgejoShapedIssueTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

var _ IssueLabeler = forgejoShapedIssueTracker{}

// seamListedIssueTracker adds the local adapter's SeamLister (ADR 0033),
// kept separate so localShapedIssueTracker's callers do not gain it too.
type seamListedIssueTracker struct {
	IssueTracker
	wrappedFake
}

func (s seamListedIssueTracker) AllIssues() ([]Issue, error) { return s.f.allIssues() }

// AsSeamListed returns f in the local adapter's grouping shape: IssueTracker plus SeamLister.
func (f *Fake) AsSeamListed() IssueTracker {
	return seamListedIssueTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

var _ SeamLister = seamListedIssueTracker{}

// fullyPaginatedIssueTracker models a tracker that walks every list page. A
// bare *Fake stays single-page.
type fullyPaginatedIssueTracker struct {
	IssueTracker
	wrappedFake
}

func (fullyPaginatedIssueTracker) WalksAllPages() bool { return true }

// AsFullyPaginated returns f wrapped so it satisfies IssueTracker plus FullyPaginated.
func (f *Fake) AsFullyPaginated() IssueTracker {
	return fullyPaginatedIssueTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

var _ FullyPaginated = fullyPaginatedIssueTracker{}

// labeledBacklogIssueTracker adds LabeledBacklogLister to a Fake. It unwraps to
// the Fake so As still finds the Fake's other capabilities (IssueUnlabeler
// among them) behind it.
type labeledBacklogIssueTracker struct {
	IssueTracker
	wrappedFake
}

func (l labeledBacklogIssueTracker) ListIssuesWithLabels(state IssueState, labels []string) ([]Issue, error) {
	return l.f.listIssuesWithLabels(state, labels)
}

func (l labeledBacklogIssueTracker) Unwrap() IssueTracker { return l.f }

// AsLabeledBacklogListed returns f wrapped so it satisfies IssueTracker plus
// LabeledBacklogLister, whose reads cross their own Route.
func (f *Fake) AsLabeledBacklogListed() IssueTracker {
	return labeledBacklogIssueTracker{IssueTracker: f, wrappedFake: wrappedFake{f}}
}

var _ LabeledBacklogLister = labeledBacklogIssueTracker{}
var _ Unwrapper = labeledBacklogIssueTracker{}

// pushOnlyForge hides a Fake's PRForge methods so a type assertion against
// PRForge reports absence. It is the bare push-only shape; AsGit adds the
// BundleRelay the real git adapter implements.
type pushOnlyForge struct{ f *Fake }

// AsPushOnly returns f wrapped so it satisfies CodeForge but not PRForge.
func (f *Fake) AsPushOnly() CodeForge { return pushOnlyForge{f} }

func (p pushOnlyForge) Merge(url string) error                   { return p.f.Merge(url) }
func (p pushOnlyForge) Rebase(url string) error                  { return p.f.Rebase(url) }
func (p pushOnlyForge) Probe() (string, error)                   { return p.f.Probe() }
func (p pushOnlyForge) BranchExists(branch string) (bool, error) { return p.f.BranchExists(branch) }

var _ CodeForge = pushOnlyForge{}

// gitForge adds BundleRelay (but not LandingRef) to the push-only shape,
// matching the git adapter.
type gitForge struct{ pushOnlyForge }

// AsGit returns f in the git adapter's shape: CodeForge and BundleRelay, but
// not PRForge or LandingRef.
func (f *Fake) AsGit() CodeForge { return gitForge{pushOnlyForge{f}} }

func (g gitForge) RelayBundle(outboxDir, ref string) error { return g.f.relayBundle(outboxDir, ref) }

var _ BundleRelay = gitForge{}

// localForge adds the BundleRelay and LandingRef methods CODE_FORGE=local's
// adapter implements (ADR 0033) to the push-only shape.
type localForge struct{ pushOnlyForge }

// AsLocal returns f in the local adapter's shape: CodeForge, BundleRelay, and LandingRef, but not PRForge.
func (f *Fake) AsLocal() CodeForge { return localForge{pushOnlyForge{f}} }

func (l localForge) RelayBundle(outboxDir, ref string) error { return l.f.relayBundle(outboxDir, ref) }
func (l localForge) LandingRef() (string, error)             { return l.f.landingRef() }
func (l localForge) IntegrationTip(parent string) (string, error) {
	return l.f.integrationTip(parent)
}
func (l localForge) LandingContained(landing Landing, scope SeedScope) (bool, error) {
	return l.f.landingContained(landing, scope)
}

var _ CodeForge = localForge{}
var _ BundleRelay = localForge{}

// githubForge matches github.execClient (issue #1919): the
// CodeForge and PRForge methods *Fake already exposes, plus BundleRelay and
// DraftPRCreator. Unlike localForge and pushOnlyForge, nothing needs hiding.
type githubForge struct{ *Fake }

// AsGithub returns f in the github adapter's shape: CodeForge, PRForge,
// BundleRelay, and DraftPRCreator.
func (f *Fake) AsGithub() CodeForge { return githubForge{f} }

func (g githubForge) RelayBundle(outboxDir, ref string) error {
	return g.Fake.relayBundle(outboxDir, ref)
}

func (g githubForge) CreateDraftPR(title, body, base, head string) (string, bool, error) {
	return g.Fake.createDraftPR(title, body, base, head)
}

func (g githubForge) ReplyToThread(prURL, thread, body string) error {
	return g.Fake.replyToThread(prURL, thread, body)
}

func (g githubForge) PRReview(url string) (PRReview, error) { return g.Fake.prReview(url) }

func (g githubForge) CommitSubjects(outboxDir, base, ref string) ([]string, error) {
	return g.Fake.commitSubjects(outboxDir, base, ref)
}

var _ CodeForge = githubForge{}
var _ PRForge = githubForge{}
var _ BundleRelay = githubForge{}
var _ DraftPRCreator = githubForge{}
var _ ThreadReplier = githubForge{}
var _ PRReviewReader = githubForge{}
var _ BundleCommitSubjects = githubForge{}
var _ BranchProtectionForge = githubForge{}
var _ LandingRef = localForge{}
var _ LandingRepair = localForge{}
var _ LandingContainmentQuery = localForge{}
