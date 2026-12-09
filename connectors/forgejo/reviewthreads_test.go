package main

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

func reviewsURL(page int) string {
	return repoAPI + "/pulls/7/reviews?limit=100&page=" + strconv.Itoa(page)
}

func reviewCommentsURL(id int) string {
	return repoAPI + "/pulls/7/reviews/" + strconv.Itoa(id) + "/comments"
}

// rc is one review comment as Forgejo serves it.
func rc(id int, login, created, path string, pos, origPos int, extra string) string {
	return fmt.Sprintf(`{"id":%d,"user":{"login":%q},"body":"b%d","created_at":%q,"path":%q,"position":%d,"original_position":%d,"commit_id":"c%d","diff_hunk":"h%d"%s}`,
		id, login, id, created, path, pos, origPos, id, id, extra)
}

func review(id int, login, state, body string) string {
	return fmt.Sprintf(`{"id":%d,"user":{"login":%q},"state":%q,"body":%q}`, id, login, state, body)
}

// reviewComments holds each review's comments list, keyed by review id.
type reviewComments map[int]string

// serveReviews stubs the reviews list (total is its X-Total-Count, pages are
// its pages) and each review's comments list.
func serveReviews(t *testing.T, total int, comments reviewComments, pages ...string) *[]connector.Request {
	t.Helper()
	withHeaders(t, map[string]string{"X-Total-Count": strconv.Itoa(total)})
	m := map[string]connector.Response{}
	for i, p := range pages {
		m[reviewsURL(i+1)] = ok(p)
	}
	for id, body := range comments {
		m[reviewCommentsURL(id)] = ok(body)
	}
	return stub(t, m)
}

func TestReviewThreadsReplyUnderAnotherReviewJoinsThread(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0,
			`,"resolver":null`) + "," + rc(11, "bob", "2026-01-02T00:00:00Z", "a.go", 5, 0, "") + "]",
	}
	serveReviews(t, 1, cm, "["+review(1, "alice", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.ReviewThread{{
		ID: "1/10", Path: "a.go", Line: 5, DiffHunk: "h10", CommitID: "c10",
		Comments: []forge.ReviewComment{
			{Author: "alice", CreatedAt: "2026-01-01T00:00:00Z", Body: "b10"},
			{Author: "bob", CreatedAt: "2026-01-02T00:00:00Z", Body: "b11"},
		},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("threads = %#v", got)
	}
	if got[0].Outdated != nil {
		t.Fatalf("Outdated = %v, want nil", *got[0].Outdated)
	}
}

func TestReviewThreadsSamePathAndLineUnderDifferentReviewsAreSeparate(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0, "") + "]",
		2: "[" + rc(20, "bob", "2026-01-02T00:00:00Z", "a.go", 5, 0, "") + "]",
	}
	serveReviews(t, 2, cm, "["+review(1, "alice", "COMMENT", "")+","+review(2, "bob", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "1/10" || got[1].ID != "2/20" {
		t.Fatalf("threads = %#v", got)
	}
}

func TestReviewThreadsBaseSideThreadSetsOnlyOriginalLine(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 0, 9, "") + "]",
	}
	serveReviews(t, 1, cm, "["+review(1, "alice", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Line != 0 || got[0].OriginalLine != 9 {
		t.Fatalf("threads = %#v", got)
	}
}

func TestReviewThreadsBaseAndNewSideAtOneNumberAreSeparate(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 0, 9, "") + "," +
			rc(11, "alice", "2026-01-02T00:00:00Z", "a.go", 9, 0, "") + "]",
	}
	serveReviews(t, 1, cm, "["+review(1, "alice", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].OriginalLine != 9 || got[1].Line != 9 {
		t.Fatalf("threads = %#v", got)
	}
}

func TestReviewThreadsResolvedStaysResolvedAfterLaterReply(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0, `,"resolver":{"login":"alice"}`) + "," +
			rc(11, "bob", "2026-01-02T00:00:00Z", "a.go", 5, 0, `,"resolver":null`) + "]",
	}
	serveReviews(t, 1, cm, "["+review(1, "alice", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Resolved || len(got[0].Comments) != 2 {
		t.Fatalf("threads = %#v", got)
	}
}

func TestReviewThreadsUnresolvedWhenRootHasNoResolver(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0, `,"resolver":null`) + "," +
			rc(11, "bob", "2026-01-02T00:00:00Z", "a.go", 5, 0, `,"resolver":{"login":"bob"}`) + "]",
	}
	serveReviews(t, 1, cm, "["+review(1, "alice", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Resolved {
		t.Fatalf("threads = %#v", got)
	}
}

func TestReviewThreadsDropsPendingReviewWithoutFetchingItsComments(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0, "") + "]",
		2: "[" + rc(20, "carol", "2026-01-01T00:00:00Z", "b.go", 1, 0, "") + "]",
	}
	reqs := serveReviews(t, 2, cm, "["+review(1, "alice", "COMMENT", "")+","+review(2, "carol", "PENDING", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "1/10" {
		t.Fatalf("threads = %#v", got)
	}
	for _, r := range *reqs {
		if r.URL == reviewCommentsURL(2) {
			t.Fatalf("fetched a pending review's comments")
		}
	}
	rs, err := reviews(ftgt, "7")
	if err != nil || len(rs) != 1 || rs[0].ID != "1" {
		t.Fatalf("reviews = %#v, %v", rs, err)
	}
}

func TestReviewThreadsDropsRequestReviewRow(t *testing.T) {
	cm := reviewComments{
		1: "[]",
	}
	reqs := serveReviews(t, 2, cm, "["+review(1, "alice", "COMMENT", "")+","+review(2, "dave", "REQUEST_REVIEW", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil || len(got) != 0 {
		t.Fatalf("threads = %#v, %v", got, err)
	}
	for _, r := range *reqs {
		if r.URL == reviewCommentsURL(2) {
			t.Fatalf("fetched a REQUEST_REVIEW row's comments")
		}
	}
	rs, err := reviews(ftgt, "7")
	if err != nil || len(rs) != 1 || rs[0].ID != "1" {
		t.Fatalf("reviews = %#v, %v", rs, err)
	}
}

func TestEmptyBodyCommentReviewKeepsItsThreadsAndItsSummary(t *testing.T) {
	cm := reviewComments{
		1: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0, "") + "]",
	}
	serveReviews(t, 1, cm, "["+review(1, "alice", "COMMENT", "")+"]")
	ths, err := reviewThreads(ftgt, "7")
	if err != nil || len(ths) != 1 {
		t.Fatalf("threads = %#v, %v", ths, err)
	}
	rs, err := reviews(ftgt, "7")
	if err != nil || len(rs) != 1 || rs[0].State != "COMMENTED" || rs[0].Body != "" {
		t.Fatalf("reviews = %#v, %v", rs, err)
	}
}

func TestReviewThreadsSortsCommentsAndThreadsStably(t *testing.T) {
	// Shuffled, with equal created_at on two comments and two thread roots.
	cm := reviewComments{
		1: "[" +
			rc(13, "bob", "2026-01-03T00:00:00Z", "a.go", 5, 0, "") + "," +
			rc(30, "alice", "2026-01-01T00:00:00Z", "b.go", 2, 0, "") + "," +
			rc(12, "alice", "2026-01-02T00:00:00Z", "a.go", 5, 0, "") + "," +
			rc(11, "alice", "2026-01-02T00:00:00Z", "a.go", 5, 0, "") + "," +
			rc(9, "alice", "2026-01-01T00:00:00Z", "c.go", 3, 0, "") + "]",
	}
	serveReviews(t, 1, cm, "["+review(1, "alice", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, th := range got {
		ids = append(ids, th.ID)
	}
	// Roots: c.go 9 and b.go 30 tie at 01-01 (id breaks it), a.go's root is 11.
	if !reflect.DeepEqual(ids, []string{"1/9", "1/30", "1/11"}) {
		t.Fatalf("thread ids = %v", ids)
	}
	var bodies []string
	for _, c := range got[2].Comments {
		bodies = append(bodies, c.Body)
	}
	if !reflect.DeepEqual(bodies, []string{"b11", "b12", "b13"}) {
		t.Fatalf("comment bodies = %v", bodies)
	}
}

func TestReviewThreadsReadsEveryReviewsPageByTotalCount(t *testing.T) {
	// Page 1 is full of REQUEST_REVIEW rows; the one real review is on page 2.
	var p1 []string
	for i := 1; i <= pageSize; i++ {
		p1 = append(p1, review(i, "u", "REQUEST_REVIEW", ""))
	}
	cm := reviewComments{
		500: "[" + rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0, "") + "]",
	}
	reqs := serveReviews(t, pageSize+1, cm, "["+strings.Join(p1, ",")+"]", "["+review(500, "alice", "COMMENT", "")+"]")
	got, err := reviewThreads(ftgt, "7")
	if err != nil || len(got) != 1 || got[0].ID != "500/10" {
		t.Fatalf("threads = %#v, %v", got, err)
	}
	if n := len(*reqs); n != 3 {
		t.Fatalf("sent %d requests, want 2 pages plus 1 comments read", n)
	}
}

func TestReviewsFailsOnAnEmptyPageBeforeTotal(t *testing.T) {
	serveReviews(t, 5, nil, "[]")
	if _, err := reviews(ftgt, "7"); err == nil {
		t.Fatal("want an error for an empty page short of X-Total-Count")
	}
}

func TestReviewsFailsWithoutTotalCount(t *testing.T) {
	withHeaders(t, nil)
	stub(t, map[string]connector.Response{reviewsURL(1): ok("[]")})
	_, err := reviews(ftgt, "7")
	if err == nil || !strings.Contains(err.Error(), "X-Total-Count") {
		t.Fatalf("err = %v, want a missing X-Total-Count error", err)
	}
}

func TestReviewsMapsStatesAndFields(t *testing.T) {
	serveReviews(t, 5, nil, `[
		{"id":1,"user":{"login":"a"},"state":"APPROVED","body":"lgtm","commit_id":"c1","submitted_at":"2026-01-01T00:00:00Z"},
		{"id":2,"user":{"login":"b"},"state":"REQUEST_CHANGES","body":"no"},
		{"id":3,"user":{"login":"c"},"state":"COMMENT","body":"hm"},
		{"id":4,"user":{"login":"d"},"state":"APPROVED","body":"was ok","dismissed":true},
		{"id":5,"user":null,"state":"SOMETHING_NEW"}]`)
	got, err := reviews(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Review{
		{ID: "1", Author: "a", State: "APPROVED", Body: "lgtm", CommitID: "c1", SubmittedAt: "2026-01-01T00:00:00Z"},
		{ID: "2", Author: "b", State: "CHANGES_REQUESTED", Body: "no"},
		{ID: "3", Author: "c", State: "COMMENTED", Body: "hm"},
		{ID: "4", Author: "d", State: "DISMISSED", Body: "was ok", Dismissed: true},
		{ID: "5", State: "SOMETHING_NEW"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reviews = %#v", got)
	}
}

func TestReviewThreadsFailsPermanentlyPastMaxReviews(t *testing.T) {
	var p1, p2 []string
	for i := 1; i <= maxReviews+1; i++ {
		r := review(i, "u", "COMMENT", "")
		if i <= pageSize {
			p1 = append(p1, r)
		} else {
			p2 = append(p2, r)
		}
	}
	serveReviews(t, maxReviews+1, nil, "["+strings.Join(p1, ",")+"]", "["+strings.Join(p2, ",")+"]")
	_, err := reviewThreads(ftgt, "7")
	var ce *connector.Error
	if err == nil || !strings.Contains(err.Error(), "more than 100 reviews") || !errors.As(err, &ce) || ce.Class != connector.Permanent {
		t.Fatalf("err = %v, want a Permanent over-the-cap error", err)
	}
}
