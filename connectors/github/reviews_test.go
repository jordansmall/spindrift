package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

func gqlReviews(hasNext bool, cursor string, nodes ...string) connector.Response {
	return ok(fmt.Sprintf(`{"data":{"repository":{"pullRequest":{"reviews":{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}}}}`,
		hasNext, cursor, strings.Join(nodes, ",")))
}

func TestReviews_MapsEachState(t *testing.T) {
	got := stubPages(t, gqlReviews(false, "",
		`{"id":"R1","author":{"login":"alice"},"state":"APPROVED","body":"lgtm","submittedAt":"2026-01-01T00:00:00Z","commit":{"oid":"abc123"}}`,
		`{"id":"R2","author":{"login":"bob"},"state":"DISMISSED","body":"stale","submittedAt":"2026-01-02T00:00:00Z","commit":{"oid":"def456"}}`,
		`{"id":"R3","author":{"login":"carol"},"state":"COMMENTED","body":"","submittedAt":"2026-01-03T00:00:00Z","commit":null}`,
		`{"id":"R4","author":null,"state":"CHANGES_REQUESTED","body":"fix","submittedAt":"2026-01-04T00:00:00Z","commit":{"oid":"abc123"}}`,
		`{"id":"R5","author":{"login":"me"},"state":"PENDING","body":"draft","submittedAt":null,"commit":{"oid":"abc123"}}`))
	reviews, err := reviews(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Review{
		{ID: "R1", Author: "alice", State: "APPROVED", Body: "lgtm", CommitID: "abc123", SubmittedAt: "2026-01-01T00:00:00Z"},
		{ID: "R2", Author: "bob", State: "DISMISSED", Body: "stale", Dismissed: true, CommitID: "def456", SubmittedAt: "2026-01-02T00:00:00Z"},
		{ID: "R3", Author: "carol", State: "COMMENTED", SubmittedAt: "2026-01-03T00:00:00Z"},
		{ID: "R4", Author: "ghost", State: "CHANGES_REQUESTED", Body: "fix", CommitID: "abc123", SubmittedAt: "2026-01-04T00:00:00Z"},
	}
	if !reflect.DeepEqual(reviews, want) {
		t.Fatalf("reviews = %#v\nwant %#v", reviews, want)
	}
	r := (*got)[0]
	if r.Method != "POST" || r.URL != "https://api.github.com/graphql" ||
		!strings.Contains(r.Body, `"owner":"o"`) || !strings.Contains(r.Body, `"repo":"r"`) || !strings.Contains(r.Body, `"number":7`) {
		t.Fatalf("request = %#v", r)
	}
}

func TestReviews_CarriesMinimizedFlag(t *testing.T) {
	stubPages(t, gqlReviews(false, "",
		`{"id":"R1","author":{"login":"spam"},"state":"COMMENTED","body":"buy","isMinimized":true,"minimizedReason":"SPAM","submittedAt":"t","commit":null}`,
		`{"id":"R2","author":{"login":"ok"},"state":"COMMENTED","body":"hi","isMinimized":false,"minimizedReason":null,"submittedAt":"t","commit":null}`))
	got, err := reviews(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].Minimized || got[0].MinimizedReason != "SPAM" || got[1].Minimized || got[1].MinimizedReason != "" {
		t.Fatalf("reviews = %#v", got)
	}
}

func TestReviews_PagesWithTheCursor(t *testing.T) {
	node := func(id string) string {
		return `{"id":"` + id + `","author":{"login":"a"},"state":"COMMENTED","body":"b","submittedAt":"t","commit":null}`
	}
	got := stubPages(t, gqlReviews(true, "CUR1", node("a"), node("b")), gqlReviews(false, "", node("c")))
	reviews, err := reviews(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range reviews {
		ids = append(ids, r.ID)
	}
	if !reflect.DeepEqual(ids, []string{"a", "b", "c"}) {
		t.Fatalf("ids = %q", ids)
	}
	if len(*got) != 2 || strings.Contains((*got)[0].Body, "CUR1") || !strings.Contains((*got)[1].Body, `"after":"CUR1"`) {
		t.Fatalf("requests = %#v", *got)
	}
}

func TestReviews_EmptyIsNotNil(t *testing.T) {
	stubPages(t, gqlReviews(false, ""))
	reviews, err := reviews(ftgt, "7")
	if err != nil || reviews == nil || len(reviews) != 0 {
		t.Fatalf("reviews = %#v, err = %v", reviews, err)
	}
}

func TestReviews_Failures(t *testing.T) {
	for name, resp := range map[string]connector.Response{
		"no such pull request": ok(`{"data":{"repository":{"pullRequest":null}}}`),
		"no repository":        ok(`{"data":{"repository":null}}`),
		"graphql errors":       ok(`{"data":null,"errors":[{"message":"rate limited"}]}`),
		"http failure":         {Status: 502, Body: []byte("{}")},
	} {
		t.Run(name, func(t *testing.T) {
			stubPages(t, resp)
			if _, err := reviews(ftgt, "7"); err == nil {
				t.Fatal("want an error: a failed read must not look like no reviews")
			}
		})
	}
}

func TestReviews_RefusesAnUnboundedList(t *testing.T) {
	more := make([]connector.Response, maxPages+1)
	for i := range more {
		more[i] = gqlReviews(true, "C")
	}
	stubPages(t, more...)
	if _, err := reviews(ftgt, "7"); err == nil {
		t.Fatal("want an error past maxPages, not a truncated list")
	}
}

func TestReviews_RefusesABadNumberOrRepo(t *testing.T) {
	got := stubPages(t)
	for _, n := range []string{"", "0", "-1", "07", "1/2", "x"} {
		if _, err := reviews(ftgt, n); err == nil {
			t.Errorf("number %q accepted", n)
		}
	}
	if _, err := reviews(forge.Target{API: ftgt.API, Repo: "norepo"}, "7"); err == nil {
		t.Error("bad repo accepted")
	}
	if len(*got) != 0 {
		t.Fatalf("a bad input reached the network: %#v", *got)
	}
}

func TestReviews_FlagsBotAuthors(t *testing.T) {
	calls := stubPages(t, gqlReviews(false, "",
		`{"id":"R1","author":{"__typename":"Bot","login":"copilot-pull-request-reviewer"},"state":"COMMENTED","body":"b","submittedAt":"t","commit":null}`,
		`{"id":"R2","author":{"__typename":"User","login":"alice"},"state":"COMMENTED","body":"b","submittedAt":"t","commit":null}`,
		`{"id":"R3","author":null,"state":"COMMENTED","body":"b","submittedAt":"t","commit":null}`))
	got, err := reviews(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !got[0].Bot || got[1].Bot || got[2].Bot {
		t.Fatalf("reviews = %#v, want only the first a bot", got)
	}
	if len(*calls) == 0 {
		t.Fatal("no request made")
	}
	for i, c := range *calls {
		if !strings.Contains(c.Body, "author{__typename login}") {
			t.Fatalf("request %d did not ask for the author type: %s", i, c.Body)
		}
	}
}
