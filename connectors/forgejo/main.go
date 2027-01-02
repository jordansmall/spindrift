// Command forgejo is the Forgejo Code Forge and issue tracker as a Connector
// (ADR 0073). Forgejo has no statuses, so a transition always answers unmapped
// and core swaps labels.
package main

import (
	"spindrift.dev/sdk/forge"
	"spindrift.dev/sdk/tracker"
)

func init() {
	forge.Register(forge.Reader{
		PRsForBranch: prsForBranch,
		PR:           pr,
		Checks:       checks,
		JobLog:       jobLog,
	})
	forge.RegisterBranches(forge.Branches{
		BranchExists: branchExists,
		DeleteBranch: deleteBranch,
		Probe:        probe,
	})
	// CIRun, RerunFailedCI and TokenGrant are left unset: the Connector declares
	// only what it implements.
	forge.RegisterPRs(forge.PRs{
		Open:             open,
		Behind:           behind,
		Files:            prFiles,
		SetDraft:         setDraft,
		Comment:          comment,
		Merge:            merge,
		AutoMergeAllowed: autoMergeAllowed,
		EnqueueAutoMerge: enqueueAutoMerge,
		BranchProtected:  branchProtected,
		ReviewThreads:    reviewThreads,
		Reviews:          reviews,
		ThreadReply:      threadReply,
		ServerVersion:    serverVersion,
		SecurityAlerts:   securityAlerts,
	})
	tracker.Register(tracker.Reader{
		ListIssues:    listIssues,
		Issue:         issue,
		Comments:      comments,
		NativeDeps:    nativeDeps,
		PullRequest:   pullRequest,
		Blocks:        blocks,
		Probe:         trackerProbe,
		Count:         count,
		CountInterval: countInterval,
		LabeledPage:   labeledPage,
		Search:        search,
		// Routes: a label route joins the labels filter and fileIssue stamps it.
		Routes:       true,
		MatchesRoute: matchesRoute,
	})
	tracker.RegisterWrites(tracker.Writer{
		Transition:  transition,
		EditLabels:  editLabels,
		Comment:     issueComment,
		FileIssue:   fileIssue,
		CloseIssue:  closeIssue,
		ListLabels:  listLabels,
		CreateLabel: createLabel,
	})
}

// A reactor's exports are all it does; main is never called.
func main() {}
