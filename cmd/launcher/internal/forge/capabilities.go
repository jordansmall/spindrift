package forge

import "spindrift.dev/launcher/internal/backend"

// Capabilities holds one typed handle per optional forge/tracker seam
// interface, resolved once. A nil field means the adapter does not implement
// that interface. Consumers read these fields instead of asserting for
// themselves (ADR 0013's second amendment).
type Capabilities struct {
	// One field per optional CodeForge-side interface declared anywhere in
	// this package. capabilities_completeness_test.go scans the whole
	// directory, not a fixed file list.
	BundleRelay             BundleRelay
	LandingRef              LandingRef
	LandingRepair           LandingRepair
	LandingContainmentQuery LandingContainmentQuery
	PRForge                 PRForge
	CIRunReporter           CIRunReporter
	CIRerunner              CIRerunner
	ThreadReplier           ThreadReplier
	PRReviewReader          PRReviewReader
	DraftPRCreator          DraftPRCreator
	BranchPusher            BranchPusher
	BranchDeleter           BranchDeleter
	MirrorSeeder            MirrorSeeder
	BranchProtectionForge   BranchProtectionForge
	BundleCommitSubjects    BundleCommitSubjects
	MergeCommitReader       MergeCommitReader
	PRHeadRebaser           PRHeadRebaser
	SecurityAlertReader     SecurityAlertReader

	// One field per optional IssueTracker-side interface. The same directory
	// scan covers these fields.
	BlockersLister         BlockersLister
	SubIssueReader         SubIssueReader
	HostPostedCommenter    HostPostedCommenter
	HostPostedIssueFiler   HostPostedIssueFiler
	LandingRecorder        LandingRecorder
	LandingPassRecorder    LandingPassRecorder
	IssueCloser            IssueCloser
	MergeCloser            MergeCloser
	AbandonedFlagger       AbandonedFlagger
	SeamLister             SeamLister
	PriorClaimStateReader  PriorClaimStateReader
	LabeledTracker         LabeledTracker
	FullyPaginated         FullyPaginated
	DispatchablePageLister DispatchablePageLister
	CommentLister          CommentLister
	LinkedIssueLister      LinkedIssueLister
	LabeledBacklogLister   LabeledBacklogLister
	IssueSearcher          IssueSearcher
	RouteMatcher           RouteMatcher
	IssueLabeler           IssueLabeler
	IssueUnlabeler         IssueUnlabeler
	DemandCounter          DemandCounter
	IssueTypeChecker       IssueTypeChecker
	StatusMappingChecker   StatusMappingChecker
	StatusCategoryReader   StatusCategoryReader
	// DepsOf and TouchesOf look these up on the bare IssueTracker instead.
	NativeDepsReader   NativeDepsReader
	BodyGrammarer      BodyGrammarer
	TargetRepoNamer    TargetRepoNamer
	TrackerHostNamer   TrackerHostNamer
	ForeignIssueReader ForeignIssueReader
	PullRequestReader  PullRequestReader

	// CODE_FORGE and ISSUE_TRACKER select independently, so each knob keeps
	// its own descriptor row.
	ForgeDescriptor   backend.Descriptor
	TrackerDescriptor backend.Descriptor
}

// ResolveCodeForge resolves only the CodeForge-side fields, for callers that
// hold just a CodeForge and no run-wide Capabilities. Tracker fields and
// descriptors stay zero.
func ResolveCodeForge(cf CodeForge) Capabilities {
	var c Capabilities

	c.BundleRelay, _ = AsCodeForge[BundleRelay](cf)
	c.LandingRef, _ = AsCodeForge[LandingRef](cf)
	c.LandingRepair, _ = AsCodeForge[LandingRepair](cf)
	c.LandingContainmentQuery, _ = AsCodeForge[LandingContainmentQuery](cf)
	c.PRForge, _ = AsCodeForge[PRForge](cf)
	c.CIRunReporter, _ = AsCodeForge[CIRunReporter](cf)
	c.CIRerunner, _ = AsCodeForge[CIRerunner](cf)
	c.ThreadReplier, _ = AsCodeForge[ThreadReplier](cf)
	c.PRReviewReader, _ = AsCodeForge[PRReviewReader](cf)
	c.DraftPRCreator, _ = AsCodeForge[DraftPRCreator](cf)
	c.BranchPusher, _ = AsCodeForge[BranchPusher](cf)
	c.BranchDeleter, _ = AsCodeForge[BranchDeleter](cf)
	c.MirrorSeeder, _ = AsCodeForge[MirrorSeeder](cf)
	c.BranchProtectionForge, _ = AsCodeForge[BranchProtectionForge](cf)
	c.BundleCommitSubjects, _ = AsCodeForge[BundleCommitSubjects](cf)
	c.MergeCommitReader, _ = AsCodeForge[MergeCommitReader](cf)
	c.PRHeadRebaser, _ = AsCodeForge[PRHeadRebaser](cf)
	c.SecurityAlertReader, _ = AsCodeForge[SecurityAlertReader](cf)

	return c
}

// ResolveCapabilities resolves cf (ResolveCodeForge) and it (As) against every
// optional interface once and folds in the two descriptor rows.
func ResolveCapabilities(cf CodeForge, it IssueTracker, forgeDesc, trackerDesc backend.Descriptor) Capabilities {
	c := ResolveCodeForge(cf)

	c.BlockersLister, _ = As[BlockersLister](it)
	c.SubIssueReader, _ = As[SubIssueReader](it)
	c.HostPostedCommenter, _ = As[HostPostedCommenter](it)
	c.HostPostedIssueFiler, _ = As[HostPostedIssueFiler](it)
	c.LandingRecorder, _ = As[LandingRecorder](it)
	c.LandingPassRecorder, _ = As[LandingPassRecorder](it)
	c.IssueCloser, _ = As[IssueCloser](it)
	c.MergeCloser, _ = As[MergeCloser](it)
	c.AbandonedFlagger, _ = As[AbandonedFlagger](it)
	c.SeamLister, _ = As[SeamLister](it)
	c.PriorClaimStateReader, _ = As[PriorClaimStateReader](it)
	c.LabeledTracker, _ = As[LabeledTracker](it)
	c.FullyPaginated, _ = As[FullyPaginated](it)
	c.DispatchablePageLister, _ = As[DispatchablePageLister](it)
	c.CommentLister, _ = As[CommentLister](it)
	c.LinkedIssueLister, _ = As[LinkedIssueLister](it)
	c.LabeledBacklogLister, _ = As[LabeledBacklogLister](it)
	c.IssueSearcher, _ = As[IssueSearcher](it)
	c.RouteMatcher, _ = As[RouteMatcher](it)
	c.IssueLabeler, _ = As[IssueLabeler](it)
	c.IssueUnlabeler, _ = As[IssueUnlabeler](it)
	c.DemandCounter, _ = As[DemandCounter](it)
	c.IssueTypeChecker, _ = As[IssueTypeChecker](it)
	c.StatusMappingChecker, _ = As[StatusMappingChecker](it)
	c.StatusCategoryReader, _ = As[StatusCategoryReader](it)
	c.NativeDepsReader, _ = As[NativeDepsReader](it)
	c.BodyGrammarer, _ = As[BodyGrammarer](it)
	c.TargetRepoNamer, _ = As[TargetRepoNamer](it)
	c.TrackerHostNamer, _ = As[TrackerHostNamer](it)
	c.ForeignIssueReader, _ = As[ForeignIssueReader](it)
	c.PullRequestReader, _ = As[PullRequestReader](it)

	c.ForgeDescriptor = forgeDesc
	c.TrackerDescriptor = trackerDesc

	return c
}

// HostCanOpenPR reports whether the host can push a branch it built itself
// and open a draft PR on it, whatever the Box access mode (issue #4071).
func (c Capabilities) HostCanOpenPR() bool { return c.BranchPusher != nil && c.DraftPRCreator != nil }
