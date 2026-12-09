package forgejo_test

import (
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/signalwire"
)

// Over the compiled Connector and the Forgejo fake, a re-dispatch renders the
// open PR's review threads into PR_REVIEW_TEXT, and Settle then answers each
// disposition once the branch has been pushed, resolving no thread. Below v18
// the Connector replies through the review's comments instead of the replies
// endpoint; a push that does not land answers nothing.
func TestSeamPRReviewFeedback_OverTheForgejoConnector(t *testing.T) {
	for _, c := range []struct {
		name, version string
		pushLands     bool
	}{
		{"v18 replies endpoint", "", true},
		{"v15 in-review reply", "15.0.0", true},
		{"push does not land", "", false},
		{"v15 push does not land", "15.0.0", false},
	} {
		t.Run(c.name, func(t *testing.T) { seamPRReviewFeedback(t, c.version, c.pushLands) })
	}
}

func seamPRReviewFeedback(t *testing.T, version string, pushLands bool) {
	h := newConnectorHarness(t, false)
	h.version = version
	const branch = "agent/issue-7"
	h.repo.SeedBranch(branch, "7")
	pr := h.SeedOpenPR("7")
	h.SeedReview(pr, fakeReview{
		ID: 11, Login: "reviewer", State: "REQUEST_CHANGES", Body: "fresh-summary-body",
		CommitID: "sha7", SubmittedAt: "2026-01-03T00:00:00Z",
		Comments: []fakeReviewComment{
			{ID: 101, Login: "reviewer", Body: "open-thread-body", CreatedAt: "2026-01-03T00:00:01Z", Path: "open.go", Position: 12, CommitID: "sha7", DiffHunk: "@@ open hunk"},
			{ID: 102, Login: "reviewer", Body: "declined-thread-body", CreatedAt: "2026-01-03T00:00:02Z", Path: "declined.go", Position: 30, CommitID: "sha7", DiffHunk: "@@ declined hunk"},
			{ID: 103, Login: "reviewer", Body: "fyi-thread-body", CreatedAt: "2026-01-03T00:00:03Z", Path: "fyi.go", Position: 3, CommitID: "sha7", DiffHunk: "@@ fyi hunk"},
		},
	})
	h.SeedReview(pr, fakeReview{
		ID: 12, Login: "reviewer", State: "COMMENT", Body: "stale-summary-body",
		CommitID: "oldsha", SubmittedAt: "2026-01-01T00:00:00Z",
	})

	// Re-dispatch: the snapshot the Box is handed.
	snap, err := forge.PRReviewText(h.caps.PRReviewReader, pr, "sha7", false, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"### `open.go:12 @ sha7` (outdated state unknown on this forge, diff hunk below)\nThread id: `11/101`\n```diff\n@@ open hunk\n```",
		"open-thread-body",
		"### `declined.go:30 @ sha7` (outdated state unknown on this forge, diff hunk below)\nThread id: `11/102`\n```diff\n@@ declined hunk\n```",
		"### `fyi.go:3 @ sha7` (outdated state unknown on this forge, diff hunk below)\nThread id: `11/103`\n```diff\n@@ fyi hunk\n```",
		"### Review summary (fresh: left on the PR's current head)\nReview id: `11`\nreviewer (CHANGES_REQUESTED, 2026-01-03T00:00:00Z): fresh-summary-body",
		"### Review summary (stale: left on an earlier head)\nReview id: `12`\nreviewer (COMMENTED, 2026-01-01T00:00:00Z): stale-summary-body",
	} {
		if !strings.Contains(snap.Text, want) {
			t.Errorf("PR_REVIEW_TEXT lacks %q:\n%s", want, snap.Text)
		}
	}
	if n := strings.Count(snap.Text, "### `"); n != 3 {
		t.Errorf("PR_REVIEW_TEXT has %d threads, want 3:\n%s", n, snap.Text)
	}

	// The Box answers every thread and both summaries.
	outbox := t.TempDir()
	tip := forgetest.RevParse(t, h.repo.Bare, "refs/heads/"+branch)
	if pushLands {
		tip = forgetest.SeedRelayBundle(t, h.repo.Bare, "main", outbox, branch)
	}
	labels := forge.DispatchLabels{Dispatchable: "ready-for-agent", InProgress: "agent-in-progress", Complete: "agent-complete", Failed: "agent-failed"}
	fake := forge.NewFake(labels)
	fake.SetIssue(forge.Issue{Number: "7", Labels: []string{"agent-in-progress"}})
	it := fake.AsForgejoShaped()
	h.SeedCheckStates(pr, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	s := settle.New(settle.Config{
		BranchPrefix: "agent/issue-", CompleteLabel: "agent-complete", MergeMode: "manual",
		BaseBranch: "main", OutboxDir: func(string) string { return outbox },
		MergePollInterval: 1, MergePollTimeout: 100,
		Clock:        dispatch.Clock{Now: time.Now, Sleep: func(time.Duration) {}},
		Capabilities: forge.ResolveCapabilities(h.cf, it, backend.Descriptor{}, backend.Descriptor{}),
	}, it, h.cf)
	s.Settle(dispatch.NewFake(), "7", 0, dispatch.Result{
		Resolved: outcome.Resolved{Found: true, Outcome: outcome.Outcome{
			Issue: "7", Landing: branch, Status: "ready", Note: "ok",
		}},
		PRIntent: "feat: add widget\n\nAdds a widget.", PRIntentFound: true,
		FreshReviews: snap.Fresh,
		ThreadDispositions: []signalwire.ThreadReply{
			{TargetID: "11/101", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "renamed the helper"},
			{TargetID: "11/102", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined, Body: "out of scope here"},
			{TargetID: "11/103", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionNoResponseNeeded},
			{TargetID: "11", TargetKind: signalwire.TargetSummary, Disposition: signalwire.DispositionAddressed, Body: "covered"},
		},
	})

	if got := forgetest.RevParse(t, h.repo.Bare, "refs/heads/"+branch); got != tip {
		t.Fatalf("branch tip = %q, want %q (push lands = %v)", got, tip, pushLands)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !pushLands {
		if len(h.threadReplies) != 0 || len(h.comments["7"]) != 0 {
			t.Errorf("a push that did not land posted thread replies %q and PR comments %q", h.threadReplies, h.comments["7"])
		}
		for _, r := range h.requests {
			if strings.Contains(strings.ToLower(r), "resolve") {
				t.Errorf("fake forgejo saw a resolve call: %s", r)
			}
		}
		return
	}
	const marker = "\n\n" + forge.ThreadReplyMarker
	want := []string{
		"7/101: renamed the helper\n\nAddressed in " + tip + "." + marker,
		"7/102: out of scope here" + marker,
	}
	if !slices.Equal(h.threadReplies, want) {
		t.Errorf("thread replies = %q, want %q", h.threadReplies, want)
	}
	if c := h.comments["7"]; len(c) != 1 || !strings.Contains(c[0], "> fresh-summary-body") || !strings.Contains(c[0], "covered\n\nAddressed in "+tip+".") {
		t.Errorf("PR comments = %q, want one answering the fresh summary", c)
	}
	for _, r := range h.requests {
		if strings.Contains(strings.ToLower(r), "resolve") {
			t.Errorf("fake forgejo saw a resolve call: %s", r)
		}
	}
}
