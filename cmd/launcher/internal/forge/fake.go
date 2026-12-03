package forge

// Fake is an in-memory IssueTracker, CodeForge, and PRForge for unit tests,
// safe for concurrent use; the optional host-mediation interfaces are reachable
// only through its As* wrappers (see HostMediationFake). CheckState pops a
// scripted RollupState queue, so polling tests need no real sleeps.
//
// No two of *core and the four capability slices may declare a name in common:
// Probe overrides the one collision; a new one breaks the build or silently
// shadows the promoted field. Every read and write but RelayBundle crosses a
// network Connector (see fake_connector.go).
type Fake struct {
	// Every capability slice below embeds core too, so Fake embeds it directly
	// to keep the shallowest unambiguous path to core's fields.
	*core

	*IssueTrackerFake

	*CodeForgeFake

	*PRForgeFake

	// HostMediationFake's backing methods are unexported; its type doc names
	// the wrappers that reach them.
	*HostMediationFake
}

// NewFake returns an empty Fake. labels configures the
// DispatchState-to-label mapping; omit it for tests that never exercise
// ListIssues(state) or TransitionState.
func NewFake(labels ...DispatchLabels) *Fake {
	var l DispatchLabels
	if len(labels) > 0 {
		l = labels[0]
	}
	c := &core{prStates: map[string]PRState{}}
	return &Fake{
		core: c,
		IssueTrackerFake: &IssueTrackerFake{
			core:   c,
			labels: l,
			issues: map[string]Issue{},
		},
		CodeForgeFake: &CodeForgeFake{
			core:               c,
			branchExists:       map[string]bool{},
			branchProtected:    map[string]bool{},
			branchProtectedErr: map[string]error{},
		},
		PRForgeFake: &PRForgeFake{
			core:            c,
			prs:             map[string]PR{},
			branchPRs:       map[string]string{},
			mergeableStates: map[string]MergeableState{},
			mergeableQ:      map[string][]MergeableState{},
			needsUpdate:     map[string]bool{},
			drafts:          map[string]bool{},
			checkQ:          map[string][]RollupState{},
			checkErrQ:       map[string][]error{},
			neverStarted:    map[string][]string{},
			prFiles:         map[string][]string{},
			mergeCommits:    map[string]string{},
			headSHAQ:        map[string][]string{},
			failureDetail:   map[string]string{},
		},
		HostMediationFake: &HostMediationFake{core: c},
	}
}

// Probe resolves through Fake's own direct *core embed to break the ambiguous
// selector between the embedded *IssueTrackerFake and *CodeForgeFake, which
// both define Probe at equal depth.
func (f *Fake) Probe() (string, error) { return f.probe(pathTrackerProbe) }

var _ LandingRecorder = (*Fake)(nil)

var _ IssueCloser = (*Fake)(nil)

var _ MergeCloser = (*Fake)(nil)

var _ AbandonedFlagger = (*Fake)(nil)
