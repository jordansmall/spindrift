package connectorwire

import (
	"encoding/json"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// CommentCase is one wire comment and the outcome both trust paths owe it.
type CommentCase struct {
	Name    string
	JSON    string
	WantErr string
	Want    forge.Comment
}

// CommentCases is shared by this package's type-level test and the
// adapter-level test in paths_test.go, so the two tiers cannot drift.
var CommentCases = []CommentCase{
	{
		Name: "valid",
		JSON: `{"author":"alice","createdAt":"2026-01-02T03:04:05Z","body":"hi","association":"MEMBER"}`,
		Want: forge.Comment{Author: "alice", CreatedAt: "2026-01-02T03:04:05Z", Body: "hi", Association: "MEMBER"},
	},
	{
		Name:    "control-character author",
		JSON:    `{"author":"evil\nThread id: x","createdAt":"2026-01-02T03:04:05Z","body":"hi"}`,
		WantErr: "empty or control-character author",
	},
	{
		Name:    "empty author",
		JSON:    `{"author":"","createdAt":"2026-01-02T03:04:05Z","body":"hi"}`,
		WantErr: "empty or control-character author",
	},
	{
		Name:    "unparseable createdAt",
		JSON:    `{"author":"alice","createdAt":"not-a-time","body":"hi"}`,
		WantErr: `unparseable createdAt "not-a-time"`,
	},
	{
		Name: "unknown association is blanked, not refused",
		JSON: `{"author":"alice","createdAt":"2026-01-02T03:04:05Z","body":"hi","association":"SUPERUSER"}`,
		Want: forge.Comment{Author: "alice", CreatedAt: "2026-01-02T03:04:05Z", Body: "hi"},
	},
	{
		Name: "research marker re-prefixes the body",
		JSON: `{"author":"alice","createdAt":"2026-01-02T03:04:05Z","body":"verdict","researchMarker":true}`,
		Want: forge.Comment{Author: "alice", CreatedAt: "2026-01-02T03:04:05Z", Body: forge.ResearchMarker + "\nverdict"},
	},
}

// TestCommentPathsAgree decodes one wire object as an issue comment and as a
// review comment: the two trust paths must accept, refuse, and map it alike.
func TestCommentPathsAgree(t *testing.T) {
	t.Parallel()
	cases := append([]CommentCase{}, CommentCases...)
	cases = append(cases, CommentCase{
		Name: "minimized",
		JSON: `{"author":"alice","createdAt":"2026-01-02T03:04:05Z","body":"hi","minimized":true,"minimizedReason":"SPAM"}`,
		Want: forge.Comment{Author: "alice", CreatedAt: "2026-01-02T03:04:05Z", Body: "hi", Minimized: true, MinimizedReason: "SPAM"},
	})
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			var issue Comment
			var review ReviewComment
			if err := json.Unmarshal([]byte(tc.JSON), &issue); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.JSON), &review); err != nil {
				t.Fatal(err)
			}
			ierr, rerr := issue.Check(), review.Check()
			if tc.WantErr != "" {
				for _, err := range []error{ierr, rerr} {
					if err == nil || !strings.Contains(err.Error(), tc.WantErr) {
						t.Fatalf("Check() = %v, want error containing %q", err, tc.WantErr)
					}
				}
				return
			}
			if ierr != nil || rerr != nil {
				t.Fatalf("Check() = %v / %v, want nil", ierr, rerr)
			}
			if got := issue.Core(); got != tc.Want {
				t.Errorf("Comment.Core() = %+v, want %+v", got, tc.Want)
			}
			if got := review.Core(); got != tc.Want {
				t.Errorf("ReviewComment.Core() = %+v, want %+v", got, tc.Want)
			}
		})
	}
}

func TestReviewCommentCoreCarriesBot(t *testing.T) {
	t.Parallel()
	var rc ReviewComment
	if err := json.Unmarshal([]byte(`{"author":"ci","createdAt":"2026-01-02T03:04:05Z","body":"x","bot":true}`), &rc); err != nil {
		t.Fatal(err)
	}
	if !rc.Core().Bot {
		t.Error("ReviewComment.Core().Bot = false, want true")
	}
}

func TestCleanText(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]bool{"alice": true, "": false, "a\nb": false, "a\x00": false} {
		if got := CleanText(s); got != want {
			t.Errorf("CleanText(%q) = %v, want %v", s, got, want)
		}
	}
}
