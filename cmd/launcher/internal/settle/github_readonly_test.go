package settle

import (
	"testing"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
)

// Mirrors TestSettle_LocalForge_BlockedPostsNoteAsComment for a github-shaped
// tracker (AsNoLandingRecorder) under BOX_FORGE_AND_ISSUE_ACCESS=read-only: the
// Box holds no write token, so its blocked note arrives in the outcome note=
// field and is posted host-side.
func TestSettle_GithubReadOnly_BlockedPostsNoteAsComment(t *testing.T) {
	const issNum = "42"
	fc := forge.NewFake(testDispatchLabels)
	fc.SetIssue(forge.Issue{Number: issNum, Labels: []string{"agent-in-progress"}})

	d := dispatch.NewFake()
	result := dispatch.Result{
		Resolved: outcome.Resolved{
			Found:   true,
			Outcome: outcome.Outcome{Issue: issNum, Landing: "https://github.com/owner/repo/pull/99", Status: "blocked", Note: "push rejected; PR opened as draft"},
		},
	}

	c := baseConfig()
	s := newTestSettle(c, fc.AsNoLandingRecorder(), fc)
	s.Settle(d, issNum, result)

	var noteCalls []forge.CommentCall
	for _, call := range fc.CommentCalls {
		if call.Body == result.Resolved.Outcome.Note {
			noteCalls = append(noteCalls, call)
		}
	}
	if len(noteCalls) != 1 {
		t.Fatalf("want 1 comment posting the blocked note, got %d (all calls: %+v)", len(noteCalls), fc.CommentCalls)
	}
	if noteCalls[0].Num != issNum {
		t.Errorf("comment Num: got %q, want %q", noteCalls[0].Num, issNum)
	}
}
