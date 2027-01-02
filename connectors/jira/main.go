// Command jira is the Jira tracker as a Connector (ADR 0073). Core makes every
// lifecycle decision; the Connector only refuses a status mapping in which two
// states other than failed and ambiguous share a status.
package main

import "spindrift.dev/sdk/tracker"

func init() {
	// Comments is set: Jira has no minimized-comment concept, so Minimized=false
	// is the faithful report, not a gap.
	tracker.Register(tracker.Reader{
		IDs:          tracker.ProjectKeyIDs,
		Routes:       true,
		MatchesRoute: matchesRoute,
		ListIssues:   listIssues,
		Issue:        issue,
		Comments:     comments,
		NativeDeps:   nativeDeps,
		Blocks:       blocks,
		LabeledPage:  labeledPage,

		Probe:         probe,
		Statuses:      statuses,
		CreateMeta:    createMeta,
		Count:         count,
		CountInterval: countInterval,
	})
	// CreateLabel is left unset: Jira labels are free text created on first
	// use, so core's create call is answered as a no-op.
	tracker.RegisterWrites(tracker.Writer{
		Transition: transition,
		EditLabels: editLabels,
		ListLabels: listLabels,
		Comment:    comment,
		FileIssue:  fileIssue,
	})
}

// A reactor's exports are all it does; main is never called.
func main() {}
