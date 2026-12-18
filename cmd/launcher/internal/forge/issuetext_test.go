package forge_test

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// issueOnlyTracker hides every optional interface the wrapped value also
// implements, CommentLister included: Go promotes only the embedded
// interface's own method set, not the dynamic value's extra methods. That
// makes it a real "tracker that is not a CommentLister" built from the
// Fake rather than a second hand-rolled tracker.
type issueOnlyTracker struct {
	forge.IssueTracker
}

// subjectEchoTracker serves a SubIssues whose Siblings wrongly include the
// subject, a contract breach IssueText defends against.
type subjectEchoTracker struct {
	forge.IssueTracker
	subject forge.Issue
}

func (s subjectEchoTracker) SubIssuesOf(num string) (forge.SubIssues, error) {
	si, err := forge.SubIssuesOf(s.IssueTracker, num)
	si.Siblings = append(si.Siblings, s.subject)
	return si, err
}

// linkedTracker adds a one-entry link chain to the wrapped tracker; the Fake
// does not serve linked issues.
type linkedTracker struct {
	*forge.Fake
}

func (linkedTracker) LinkedIssues(string) ([]forge.LinkedIssue, error) {
	return []forge.LinkedIssue{{
		Ref: "a", Relation: forge.LinkBlockedBy, LinkedFrom: "11", Depth: 1,
		Issue: &forge.Issue{Number: "a", Title: "Linked", Body: "linked body"},
	}}, nil
}

func TestIssueText(t *testing.T) {
	t.Run("body only when tracker is not a CommentLister", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "the body"})
		tracker := issueOnlyTracker{IssueTracker: f}

		got, err := forge.IssueText(tracker, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		if got != "the body" {
			t.Errorf("IssueText = %q, want %q", got, "the body")
		}
	})

	t.Run("body plus comments", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "the body"})
		f.CommentsFor = map[string][]forge.Comment{
			"1": {
				{Author: "alice", CreatedAt: "2024-01-01T00:00:00Z", Body: "first"},
				{Author: "bob", CreatedAt: "2024-01-02T00:00:00Z", Body: "second"},
			},
		}

		got, err := forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		want := "the body\n\n## Comments\n\n" +
			"alice (2024-01-01T00:00:00Z): first\n" +
			"bob (2024-01-02T00:00:00Z): second\n"
		if got != want {
			t.Errorf("IssueText = %q, want %q", got, want)
		}
	})

	t.Run("more than 10 comments keeps only the last 10, in order", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "body"})
		var comments []forge.Comment
		for i := 0; i < 15; i++ {
			comments = append(comments, forge.Comment{
				Author:    "author",
				CreatedAt: "t",
				Body:      "comment-" + string(rune('a'+i)),
			})
		}
		f.CommentsFor = map[string][]forge.Comment{"1": comments}

		got, err := forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		for i := 0; i < 5; i++ {
			body := "comment-" + string(rune('a'+i))
			if strings.Contains(got, body) {
				t.Errorf("IssueText contains dropped early comment %q", body)
			}
		}
		for i := 5; i < 15; i++ {
			body := "comment-" + string(rune('a'+i))
			if !strings.Contains(got, body) {
				t.Errorf("IssueText missing expected retained comment %q", body)
			}
		}
		// The retained window stays oldest-first: comment-f (index 5)
		// comes before comment-o (index 14).
		if strings.Index(got, "comment-f") > strings.Index(got, "comment-o") {
			t.Errorf("IssueText = %q, comments out of order", got)
		}
	})

	t.Run("minimized comments are dropped, live ones kept", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "body"})
		f.CommentsFor = map[string][]forge.Comment{
			"1": {
				{Author: "alice", CreatedAt: "t1", Body: "live-one"},
				{Author: "mallory", CreatedAt: "t2", Body: "hidden-one", Minimized: true, MinimizedReason: "SPAM"},
				{Author: "bob", CreatedAt: "t3", Body: "live-two"},
			},
		}

		got, err := forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		want := "body\n\n## Comments\n\n" +
			"alice (t1): live-one\n" +
			"bob (t3): live-two\n"
		if got != want {
			t.Errorf("IssueText = %q, want %q", got, want)
		}
	})

	t.Run("minimized comments never evict live ones from the window", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "body"})
		var comments []forge.Comment
		for i := 0; i < 10; i++ {
			comments = append(comments, forge.Comment{Author: "a", CreatedAt: "t", Body: "live-" + string(rune('a'+i))})
		}
		for i := 0; i < 5; i++ {
			comments = append(comments, forge.Comment{Author: "m", CreatedAt: "t", Body: "hidden", Minimized: true})
		}
		f.CommentsFor = map[string][]forge.Comment{"1": comments}

		got, err := forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		for i := 0; i < 10; i++ {
			if body := "live-" + string(rune('a'+i)); !strings.Contains(got, body) {
				t.Errorf("IssueText missing live comment %q", body)
			}
		}
		if strings.Contains(got, "hidden") {
			t.Errorf("IssueText contains minimized comment: %q", got)
		}
	})

	t.Run("all comments minimized renders no Comments heading", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "body"})
		f.CommentsFor = map[string][]forge.Comment{
			"1": {{Author: "m", CreatedAt: "t", Body: "hidden", Minimized: true}},
		}

		got, err := forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		if got != "body" {
			t.Errorf("IssueText = %q, want %q", got, "body")
		}
	})

	t.Run("each dropped comment warns with issue, author, and reason or a placeholder", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "7", Body: "body"})
		f.CommentsFor = map[string][]forge.Comment{
			"7": {
				{Author: "mallory", Body: "x", Minimized: true, MinimizedReason: "SPAM"},
				{Author: "alice", Body: "kept"},
				{Author: "eve", Body: "y", Minimized: true, MinimizedReason: "OFF_TOPIC"},
				{Author: "bob", Body: "z", Minimized: true},
			},
		}

		var warn bytes.Buffer
		if _, err := forge.IssueText(f, "7", &warn); err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		lines := strings.Split(strings.TrimSuffix(warn.String(), "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("warn = %q, want 3 lines", warn.String())
		}
		for i, want := range [][]string{{"#7", "mallory", "SPAM"}, {"#7", "eve", "OFF_TOPIC"}, {"#7", "bob", "(no reason)"}} {
			for _, w := range want {
				if !strings.Contains(lines[i], w) {
					t.Errorf("warn line %d = %q, missing %q", i, lines[i], w)
				}
			}
		}
	})

	t.Run("comments-fetch error degrades to body-only", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "the body"})
		f.CommentsErr = map[string]error{"1": errors.New("comments unavailable")}

		got, err := forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		if got != "the body" {
			t.Errorf("IssueText = %q, want %q", got, "the body")
		}
	})

	t.Run("sub-issues", func(t *testing.T) {
		tree := func() *forge.Fake {
			f := forge.NewFake()
			f.SetIssue(forge.Issue{Number: "11", Title: "Subject", Body: "the body"})
			f.SetIssue(forge.Issue{Number: "10", Title: "Parent title", State: forge.IssueOpen})
			f.SetIssue(forge.Issue{Number: "12", Title: "Open sibling", State: forge.IssueOpen})
			f.SetIssue(forge.Issue{Number: "13", Title: "Done sibling", State: forge.IssueClosed})
			f.SetIssue(forge.Issue{Number: "14", Title: "Unstated sibling"}) // no State: not provably open
			f.SubIssueParents = map[string]string{"11": "10", "12": "10", "13": "10", "14": "10"}
			return f
		}

		t.Run("lists the parent and open siblings, not closed or unstated ones", func(t *testing.T) {
			got, err := forge.IssueText(tree(), "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			want := "the body\n\n## Parent and sibling issues\n\n" +
				"Parent: #10 Parent title\n\n" +
				"- #12 Open sibling"
			if got != want {
				t.Errorf("IssueText = %q, want %q", got, want)
			}
		})

		t.Run("leaves out the subject even if the tracker lists it", func(t *testing.T) {
			f := tree()
			tracker := subjectEchoTracker{
				IssueTracker: f,
				subject:      forge.Issue{Number: "11", Title: "Subject", State: forge.IssueOpen},
			}
			got, err := forge.IssueText(tracker, "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if strings.Contains(got, "#11 Subject") {
				t.Errorf("IssueText lists the subject: %q", got)
			}
			if !strings.Contains(got, "- #12 Open sibling") {
				t.Errorf("IssueText lost the real siblings: %q", got)
			}
		})

		t.Run("parent with no open siblings renders the parent only", func(t *testing.T) {
			f := forge.NewFake()
			f.SetIssue(forge.Issue{Number: "11", Body: "the body"})
			f.SetIssue(forge.Issue{Number: "10", Title: "Parent title"})
			f.SubIssueParents = map[string]string{"11": "10"}
			got, err := forge.IssueText(f, "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			want := "the body\n\n## Parent and sibling issues\n\nParent: #10 Parent title"
			if got != want {
				t.Errorf("IssueText = %q, want %q", got, want)
			}
		})

		t.Run("no parent leaves the text unchanged", func(t *testing.T) {
			f := tree()
			delete(f.SubIssueParents, "11")
			got, err := forge.IssueText(f, "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if got != "the body" {
				t.Errorf("IssueText = %q, want %q", got, "the body")
			}
		})

		t.Run("tracker without SubIssueReader leaves the text unchanged", func(t *testing.T) {
			got, err := forge.IssueText(issueOnlyTracker{IssueTracker: tree()}, "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if got != "the body" {
				t.Errorf("IssueText = %q, want %q", got, "the body")
			}
		})

		t.Run("read error warns and degrades without failing", func(t *testing.T) {
			f := tree()
			f.SubIssuesErr = map[string]error{"11": errors.New("sub-issues unavailable")}
			var warn bytes.Buffer
			got, err := forge.IssueText(f, "11", &warn)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if got != "the body" {
				t.Errorf("IssueText = %q, want %q", got, "the body")
			}
			wantWarn := "    ?? #11: siblings unreadable: sub-issues unavailable\n"
			if warn.String() != wantWarn {
				t.Errorf("warn = %q, want %q", warn.String(), wantWarn)
			}
		})

		// The GitHub tracker has no LinkedIssueLister, so these guards are its
		// only bound on ISSUE_TEXT.
		const issueTextCap = forge.MaxIssueTextBytes
		const parentSection = "\n\n## Parent and sibling issues\n\nParent: #10 Parent title"
		manySiblings := func(body string) *forge.Fake {
			f := forge.NewFake()
			f.SetIssue(forge.Issue{Number: "11", Body: body})
			f.SetIssue(forge.Issue{Number: "10", Title: "Parent title"})
			f.SubIssueParents = map[string]string{"11": "10"}
			for i := 100; i < 400; i++ {
				n := strconv.Itoa(i)
				f.SetIssue(forge.Issue{Number: n, Title: strings.Repeat("t", 100), State: forge.IssueOpen})
				f.SubIssueParents[n] = "10"
			}
			return f
		}

		t.Run("a long sibling list is cut with a count", func(t *testing.T) {
			got, err := forge.IssueText(manySiblings("the body"), "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if !strings.Contains(got, "\n- … and ") || !strings.HasSuffix(got, " more") {
				t.Errorf("IssueText missing the \"and N more\" tail, got tail %q", got[len(got)-60:])
			}
			const parentLine = "Parent: #10 Parent title\n\n"
			list := got[strings.Index(got, parentLine)+len(parentLine):]
			if len(list) > forge.MaxSiblingListBytes || len(list) < forge.MaxSiblingListBytes-200 {
				t.Errorf("sibling list len = %d, want it filled up to the %d-byte cap", len(list), forge.MaxSiblingListBytes)
			}
		})

		t.Run("a body leaving no room for the parent line drops the section", func(t *testing.T) {
			// No open siblings, so only the parent-line guard can drop it.
			body := strings.Repeat("b", issueTextCap-len(parentSection)+1)
			f := forge.NewFake()
			f.SetIssue(forge.Issue{Number: "11", Body: body})
			f.SetIssue(forge.Issue{Number: "10", Title: "Parent title"})
			f.SubIssueParents = map[string]string{"11": "10"}
			got, err := forge.IssueText(f, "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if got != body {
				t.Errorf("IssueText len = %d, want the bare body (len %d)", len(got), len(body))
			}
		})

		t.Run("a nearly full body squeezes the sibling list into what is left", func(t *testing.T) {
			body := strings.Repeat("b", issueTextCap-len(parentSection)-300)
			got, err := forge.IssueText(manySiblings(body), "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if len(got) > issueTextCap {
				t.Errorf("IssueText len = %d, want <= %d", len(got), issueTextCap)
			}
			if !strings.Contains(got, parentSection) {
				t.Errorf("IssueText lost the Parent line")
			}
			if !strings.Contains(got, "\n- … and ") || !strings.HasSuffix(got, " more") {
				t.Errorf("IssueText missing the \"and N more\" tail, got tail %q", got[len(got)-60:])
			}
		})

		t.Run("room for the parent line but no tail drops the section", func(t *testing.T) {
			// 10 spare bytes after the separator: too few for "- … and 300 more".
			body := strings.Repeat("b", issueTextCap-len(parentSection)-len("\n\n")-10)
			got, err := forge.IssueText(manySiblings(body), "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			if got != body {
				t.Errorf("IssueText kept %d bytes of a bare Parent line for a parent with open siblings", len(got)-len(body))
			}
		})

		t.Run("comes before linked issues", func(t *testing.T) {
			got, err := forge.IssueText(linkedTracker{Fake: tree()}, "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			s, l := strings.Index(got, "## Parent and sibling issues"), strings.Index(got, "## Linked issues")
			if s < 0 || l < s {
				t.Errorf("want sibling section (%d) before linked section (%d): %q", s, l, got)
			}
		})

		t.Run("sits after comments", func(t *testing.T) {
			f := tree()
			f.CommentsFor = map[string][]forge.Comment{"11": {{Author: "a", CreatedAt: "t", Body: "c"}}}
			got, err := forge.IssueText(f, "11", io.Discard)
			if err != nil {
				t.Fatalf("IssueText: %v", err)
			}
			c, s := strings.Index(got, "## Comments"), strings.Index(got, "## Parent and sibling issues")
			if c < 0 || s < c {
				t.Errorf("want comments (%d) before sibling section (%d): %q", c, s, got)
			}
		})
	})

	t.Run("issue fetch error is returned", func(t *testing.T) {
		f := forge.NewFake()
		f.IssueErr = errors.New("issue unavailable")

		_, err := forge.IssueText(f, "1", io.Discard)
		if err == nil {
			t.Fatal("IssueText: want error, got nil")
		}
	})

	t.Run("truncation", func(t *testing.T) {
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: strings.Repeat("x", 100*1024)})

		got, err := forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText: %v", err)
		}
		if !strings.Contains(got, "[truncated: issue text exceeded 64KB]") {
			t.Errorf("IssueText missing truncation marker, got tail %q", got[len(got)-80:])
		}
		if len(got) >= 100*1024 {
			t.Errorf("IssueText len = %d, want well under original 100KB", len(got))
		}
	})

	t.Run("byte-identical when tracker is not a LinkedIssueLister", func(t *testing.T) {
		// Only LocalTracker implements LinkedIssueLister; neither
		// issueOnlyTracker nor the Fake does, so both render no linked section.
		f := forge.NewFake()
		f.SetIssue(forge.Issue{Number: "1", Body: "the body"})
		f.CommentsFor = map[string][]forge.Comment{
			"1": {{Author: "alice", CreatedAt: "2024-01-01T00:00:00Z", Body: "first"}},
		}
		tracker := issueOnlyTracker{IssueTracker: f}

		got, err := forge.IssueText(tracker, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText(issueOnlyTracker): %v", err)
		}
		// issueOnlyTracker hides CommentLister too, so its output stays
		// body-only even though the Fake has a comment set.
		if got != "the body" {
			t.Errorf("IssueText(issueOnlyTracker) = %q, want %q", got, "the body")
		}

		want := "the body\n\n## Comments\n\nalice (2024-01-01T00:00:00Z): first\n"
		got, err = forge.IssueText(f, "1", io.Discard)
		if err != nil {
			t.Fatalf("IssueText(Fake): %v", err)
		}
		if got != want {
			t.Errorf("IssueText(Fake) = %q, want %q", got, want)
		}
	})
}

// Unknown means untrusted: only the three GitHub associations that imply
// write-adjacent standing pass, and an empty Association fails closed.
func TestCommentTrusted(t *testing.T) {
	for _, tc := range []struct {
		assoc string
		want  bool
	}{
		{"OWNER", true},
		{"MEMBER", true},
		{"COLLABORATOR", true},
		{"CONTRIBUTOR", false},
		{"FIRST_TIME_CONTRIBUTOR", false},
		{"NONE", false},
		{"", false},
	} {
		if got := forge.CommentTrusted(forge.Comment{Association: tc.assoc}); got != tc.want {
			t.Errorf("CommentTrusted(%q) = %v, want %v", tc.assoc, got, tc.want)
		}
	}
}
