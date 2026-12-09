package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

func gqlThreads(hasNext bool, cursor string, nodes ...string) connector.Response {
	return ok(fmt.Sprintf(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}}}}`,
		hasNext, cursor, strings.Join(nodes, ",")))
}

func TestReviewThreads_MapsResolvedOutdatedAndOpen(t *testing.T) {
	got := stubPages(t, gqlThreads(false, "",
		`{"id":"T1","path":"a.go","line":10,"originalLine":10,"isResolved":true,"isOutdated":false,"comments":{"nodes":[`+
			`{"author":{"login":"rev"},"createdAt":"2026-01-01T00:00:00Z","body":"nit","isMinimized":false,"minimizedReason":null,"authorAssociation":"MEMBER","diffHunk":"@@ -1 +1 @@\n-a\n+b"}]}}`,
		`{"id":"T2","path":"b.go","line":null,"originalLine":4,"isResolved":false,"isOutdated":true,"comments":{"nodes":[`+
			`{"author":{"login":"rev"},"createdAt":"2026-01-02T00:00:00Z","body":"old","isMinimized":true,"minimizedReason":"OUTDATED","authorAssociation":"NONE","diffHunk":"@@ -4 +4 @@\n-x\n+y"},`+
			`{"author":null,"createdAt":"2026-01-03T00:00:00Z","body":"reply","isMinimized":false,"minimizedReason":null,"authorAssociation":"OWNER","diffHunk":"@@ later"}]}}`,
		`{"id":"T3","path":"c.go","line":7,"originalLine":7,"isResolved":false,"isOutdated":false,"comments":{"nodes":[]}}`))
	threads, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.ReviewThread{
		{ID: "T1", Path: "a.go", Line: 10, OriginalLine: 10, DiffHunk: "@@ -1 +1 @@\n-a\n+b", Outdated: ptr(false), Resolved: true, Comments: []forge.ReviewComment{
			{Author: "rev", CreatedAt: "2026-01-01T00:00:00Z", Body: "nit", Association: "MEMBER"}}},
		{ID: "T2", Path: "b.go", Line: 0, OriginalLine: 4, DiffHunk: "@@ -4 +4 @@\n-x\n+y", Outdated: ptr(true), Comments: []forge.ReviewComment{
			{Author: "rev", CreatedAt: "2026-01-02T00:00:00Z", Body: "old", Minimized: true, MinimizedReason: "OUTDATED", Association: "NONE"},
			{Author: "ghost", CreatedAt: "2026-01-03T00:00:00Z", Body: "reply", Association: "OWNER"}}},
		{ID: "T3", Path: "c.go", Line: 7, OriginalLine: 7, Outdated: ptr(false), Comments: []forge.ReviewComment{}},
	}
	if !reflect.DeepEqual(threads, want) {
		t.Fatalf("threads = %#v\nwant %#v", threads, want)
	}
	r := (*got)[0]
	if r.Method != "POST" || r.URL != "https://api.github.com/graphql" ||
		!strings.Contains(r.Body, `"owner":"o"`) || !strings.Contains(r.Body, `"repo":"r"`) || !strings.Contains(r.Body, `"number":7`) {
		t.Fatalf("request = %#v", r)
	}
}

func TestReviewThreads_PagesWithTheCursor(t *testing.T) {
	node := func(id string) string {
		return `{"id":"` + id + `","path":"p","line":1,"originalLine":1,"isResolved":false,"isOutdated":false,"comments":{"nodes":[]}}`
	}
	got := stubPages(t, gqlThreads(true, "CUR1", node("a"), node("b")), gqlThreads(false, "", node("c")))
	threads, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, th := range threads {
		ids = append(ids, th.ID)
	}
	if !reflect.DeepEqual(ids, []string{"a", "b", "c"}) {
		t.Fatalf("ids = %q", ids)
	}
	if len(*got) != 2 || strings.Contains((*got)[0].Body, "CUR1") || !strings.Contains((*got)[1].Body, `"after":"CUR1"`) {
		t.Fatalf("requests = %#v", *got)
	}
}

func TestReviewThreads_EmptyIsNotNil(t *testing.T) {
	stubPages(t, gqlThreads(false, ""))
	threads, err := reviewThreads(ftgt, "7")
	if err != nil || threads == nil || len(threads) != 0 {
		t.Fatalf("threads = %#v, err = %v", threads, err)
	}
}

func TestReviewThreads_Failures(t *testing.T) {
	for name, resp := range map[string]connector.Response{
		"no such pull request": ok(`{"data":{"repository":{"pullRequest":null}}}`),
		"no repository":        ok(`{"data":{"repository":null}}`),
		"graphql errors":       ok(`{"data":null,"errors":[{"message":"rate limited"}]}`),
		"http failure":         {Status: 502, Body: []byte("{}")},
	} {
		t.Run(name, func(t *testing.T) {
			stubPages(t, resp)
			if _, err := reviewThreads(ftgt, "7"); err == nil {
				t.Fatal("want an error: a failed read must not look like no threads")
			}
		})
	}
}

func TestReviewThreads_RefusesAnUnboundedList(t *testing.T) {
	more := make([]connector.Response, maxPages+1)
	for i := range more {
		more[i] = gqlThreads(true, "C")
	}
	stubPages(t, more...)
	if _, err := reviewThreads(ftgt, "7"); err == nil {
		t.Fatal("want an error past maxPages, not a truncated list")
	}
}

func gqlThreadComments(hasNext bool, cursor string, nodes ...string) connector.Response {
	return ok(fmt.Sprintf(`{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}}}`,
		hasNext, cursor, strings.Join(nodes, ",")))
}

func commentNode(body, hunk string) string {
	return `{"author":{"login":"rev"},"createdAt":"2026-01-01T00:00:00Z","body":"` + body + `","isMinimized":false,"minimizedReason":null,"authorAssociation":"MEMBER","diffHunk":"` + hunk + `"}`
}

// longThread is a thread whose first page of comments leaves a next page.
func longThread(first string) string {
	return `{"id":"T1","path":"a.go","line":1,"originalLine":1,"isResolved":false,"isOutdated":false,"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"CC1"},"nodes":[` + first + `]}}`
}

func TestReviewThreads_PagesAThreadsComments(t *testing.T) {
	got := stubPages(t,
		gqlThreads(false, "", longThread(commentNode("one", "H1"))),
		gqlThreadComments(true, "CC2", commentNode("two", "H2")),
		gqlThreadComments(false, "", commentNode("three", "H3")))
	threads, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].DiffHunk != "H1" {
		t.Fatalf("threads = %#v: the hunk is the first comment's", threads)
	}
	var bodies []string
	for _, c := range threads[0].Comments {
		bodies = append(bodies, c.Body)
	}
	if !reflect.DeepEqual(bodies, []string{"one", "two", "three"}) {
		t.Fatalf("bodies = %q, want oldest first across pages", bodies)
	}
	if len(*got) != 3 ||
		!strings.Contains((*got)[1].Body, `"id":"T1"`) || !strings.Contains((*got)[1].Body, `"after":"CC1"`) ||
		!strings.Contains((*got)[2].Body, `"after":"CC2"`) {
		t.Fatalf("requests = %#v", *got)
	}
}

func TestReviewThreads_CommentPageBudgetCountsTheInlinePage(t *testing.T) {
	first := gqlThreads(false, "", longThread(commentNode("one", "H1")))
	t.Run("refuses past the budget without fetching beyond it", func(t *testing.T) {
		resp := []connector.Response{first}
		for range maxPages + 1 {
			resp = append(resp, gqlThreadComments(true, "C", commentNode("x", "H")))
		}
		got := stubPages(t, resp...)
		if _, err := reviewThreads(ftgt, "7"); err == nil {
			t.Fatal("want an error past maxPages, not a truncated comment list")
		}
		if len(*got) != maxPages {
			t.Fatalf("requests = %d, want %d: one thread page and maxPages-1 comment pages", len(*got), maxPages)
		}
	})
	t.Run("accepts a thread of exactly maxPages pages, the inline one included", func(t *testing.T) {
		resp := []connector.Response{first}
		for range maxPages - 2 {
			resp = append(resp, gqlThreadComments(true, "C", commentNode("x", "H")))
		}
		resp = append(resp, gqlThreadComments(false, "", commentNode("last", "H")))
		got := stubPages(t, resp...)
		threads, err := reviewThreads(ftgt, "7")
		if err != nil {
			t.Fatal(err)
		}
		if n := len(threads[0].Comments); n != maxPages {
			t.Fatalf("comments = %d, want %d", n, maxPages)
		}
		if len(*got) != maxPages {
			t.Fatalf("requests = %d, want %d", len(*got), maxPages)
		}
	})
}

func TestReviewThreads_FailsOnAVanishedCommentThread(t *testing.T) {
	for name, body := range map[string]string{
		"null node":     `{"data":{"node":null}}`,
		"non-thread id": `{"data":{"node":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			stubPages(t,
				gqlThreads(false, "", longThread(commentNode("one", "H1"))),
				ok(body))
			if _, err := reviewThreads(ftgt, "7"); err == nil {
				t.Fatal("want an error: a thread that vanished mid-read must not look like a short one")
			}
		})
	}
}

func TestReviewThreads_RefusesABadNumberOrRepo(t *testing.T) {
	got := stubPages(t)
	for _, n := range []string{"", "0", "-1", "07", "1/2", "x"} {
		if _, err := reviewThreads(ftgt, n); err == nil {
			t.Errorf("number %q accepted", n)
		}
	}
	if _, err := reviewThreads(forge.Target{API: ftgt.API, Repo: "norepo"}, "7"); err == nil {
		t.Error("bad repo accepted")
	}
	if len(*got) != 0 {
		t.Fatalf("a bad input reached the network: %#v", *got)
	}
}

func ptr[T any](v T) *T { return &v }

func TestReviewThreads_FlagsBotAuthors(t *testing.T) {
	botNode := `{"author":{"__typename":"Bot","login":"copilot-pull-request-reviewer"},"createdAt":"t","body":"b","isMinimized":false,"minimizedReason":null,"authorAssociation":"NONE","diffHunk":"h"}`
	userNode := `{"author":{"__typename":"User","login":"alice"},"createdAt":"t","body":"b","isMinimized":false,"minimizedReason":null,"authorAssociation":"MEMBER","diffHunk":"h"}`
	nullNode := `{"author":null,"createdAt":"t","body":"b","isMinimized":false,"minimizedReason":null,"authorAssociation":"NONE","diffHunk":"h"}`
	thread := `{"id":"T1","path":"a.go","line":1,"originalLine":1,"isResolved":false,"isOutdated":false,"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"CC1"},"nodes":[` +
		botNode + `,` + userNode + `,` + nullNode + `]}}`
	calls := stubPages(t,
		gqlThreads(false, "", thread),
		gqlThreadComments(false, "", botNode))
	threads, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	var bots []bool
	for _, c := range threads[0].Comments {
		bots = append(bots, c.Bot)
	}
	if !reflect.DeepEqual(bots, []bool{true, false, false, true}) {
		t.Fatalf("bot flags = %v, want [true false false true]", bots)
	}
	if len(*calls) != 2 {
		t.Fatalf("requests = %d, want 2: the threads page and one comments page", len(*calls))
	}
	for i, c := range *calls {
		if !strings.Contains(c.Body, "author{__typename login}") {
			t.Fatalf("request %d did not ask for the author type: %s", i, c.Body)
		}
	}
}
