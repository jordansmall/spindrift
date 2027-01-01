package github

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/seambundle"
	"spindrift.dev/launcher/internal/settle"
)

// A green PR GitHub reports mergeable but not rebaseable (katabatic#722) gets
// the conflict response over the compiled Connector: the 405 "can't be
// rebased" is a conflict, so the PR is demoted to draft, core's rebase stops on
// the branch's first commit, a conflict-resolve Box lands a resolved head, and
// the re-greened PR is restored to ready and merged, never settled
// merge-blocked.
func TestSeamSettle_NonRebaseablePRRespondsToConflictOverTheGithubConnector(t *testing.T) {
	h := newComposedHarness(t)
	const num = "722"
	branch := forge.AgentBranchName(h.BranchPrefix(), num)
	url := h.SeedRebaseOnlyConflictPR(num)
	bare := h.backend.repo.Bare
	outbox := t.TempDir()
	forgetest.Run(t, bare, "bundle", "create", filepath.Join(outbox, seambundle.FileName), "main.."+branch)
	staleTip := forgetest.RevParse(t, bare, "refs/heads/"+branch)
	// Every gate poll, before the conflict and after the force-push and the
	// resolve alike, reads green.
	h.SeedCheckStates(url, slices.Repeat([]forge.RollupState{forge.StateSuccess}, 20))

	d := dispatch.NewFake()
	var resolvedTip string
	d.On("ResolveConflict", func(int) {
		// The Box's resolution: one commit on the moved base, bundled out.
		work := t.TempDir()
		forgetest.Run(t, "", "clone", bare, work)
		forgetest.Run(t, work, "checkout", "-B", branch, "origin/main")
		forgetest.WriteFile(t, filepath.Join(work, "resolved.txt"), "resolved\n")
		forgetest.Run(t, work, "add", "resolved.txt")
		forgetest.Run(t, work, "commit", "-m", "resolved")
		forgetest.Run(t, work, "bundle", "create", filepath.Join(outbox, seambundle.FileName), "origin/main.."+branch)
		resolvedTip = forgetest.RevParse(t, work, branch)
	})

	fc := forge.NewFake(forge.DispatchLabels{Dispatchable: "ready-for-agent", InProgress: "agent-in-progress", Complete: "agent-complete", Failed: "agent-failed"})
	fc.SetIssue(forge.Issue{Number: num, Labels: []string{"agent-in-progress"}})
	rec := &settle.ProgressRecorder{}
	s := settle.New(settle.Config{
		BranchPrefix: h.BranchPrefix(), CompleteLabel: "agent-complete", MergeMode: "immediate",
		BaseBranch: "main", OutboxDir: func(string) string { return outbox },
		MergePollInterval: 1, MergePollTimeout: 100, MaxRebaseAttempts: 1,
		Clock:        dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) {}},
		Progress:     rec,
		Capabilities: forge.ResolveCapabilities(h.cf, fc, backend.Descriptor{}, backend.Descriptor{}),
	}, fc, h.cf)

	got := s.Settle(d, num, 0, dispatch.Result{
		Resolved: outcome.Resolved{Found: true, Outcome: outcome.Outcome{Issue: num, Landing: branch, Status: "ready", Note: "ok"}},
		PRIntent: "feat: add widget\n\nAdds a widget.", PRIntentFound: true,
	})

	var statuses []settle.Status
	for _, st := range rec.Steps() {
		switch st.Status {
		case settle.StatusRebaseRetry, settle.StatusConflictResolve, settle.StatusPostForcePushWait, settle.StatusMergeBlocked, settle.StatusVerifiedMerged:
			statuses = append(statuses, st.Status)
		}
	}
	if want := []settle.Status{settle.StatusRebaseRetry, settle.StatusConflictResolve, settle.StatusPostForcePushWait, settle.StatusVerifiedMerged}; !slices.Equal(statuses, want) {
		t.Errorf("conflict-response statuses = %v, want %v, never merge-blocked; steps = %+v", statuses, want, rec.Steps())
	}
	if want := (settle.Settlement{Verdict: settle.ForReason(dispatchrecord.ReasonMerged), PRURL: url}); got != want {
		t.Errorf("Settle = %+v, want %+v", got, want)
	}
	if len(d.ResolveConflictCalls) != 1 {
		t.Errorf("conflict-resolve dispatched %d times, want once", len(d.ResolveConflictCalls))
	}
	h.backend.mu.Lock()
	flips := slices.Clone(h.backend.draftFlips)
	h.backend.mu.Unlock()
	if want := []string{"draft", "ready"}; !slices.Equal(flips, want) {
		t.Errorf("draft flips = %v, want demoted then restored %v", flips, want)
	}
	if !h.Merged(url) {
		t.Fatal("PR not merged after the conflict response")
	}
	if tip := forgetest.RevParse(t, bare, "refs/heads/"+branch); tip != resolvedTip || tip == staleTip {
		t.Errorf("branch tip = %s, want the resolved %s (was %s)", tip, resolvedTip, staleTip)
	}
	if main := forgetest.RevParse(t, bare, "refs/heads/main"); main != resolvedTip {
		t.Errorf("main = %s, want the merged head %s", main, resolvedTip)
	}
}
