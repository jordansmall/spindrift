package main

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"time"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

// maxReviews bounds the kept reviews reviewThreads reads comments for: a call
// walks the reviews list, then makes one request per review, and the host
// refuses a call past 128 requests and closes the Connector.
const maxReviews = 100

type rawReview struct {
	ID          int     `json:"id"`
	User        rawUser `json:"user"`
	State       string  `json:"state"`
	Body        string  `json:"body"`
	Dismissed   bool    `json:"dismissed"`
	CommitID    string  `json:"commit_id"`
	SubmittedAt string  `json:"submitted_at"`
}

type rawUser struct {
	Login string `json:"login"`
}

type rawReviewComment struct {
	ID               int      `json:"id"`
	User             rawUser  `json:"user"`
	Body             string   `json:"body"`
	CreatedAt        string   `json:"created_at"`
	Path             string   `json:"path"`
	Position         int      `json:"position"`
	OriginalPosition int      `json:"original_position"`
	CommitID         string   `json:"commit_id"`
	DiffHunk         string   `json:"diff_hunk"`
	Resolver         *rawUser `json:"resolver"`
}

// signedLine is the new-side line when positive and minus the base-side line
// when negative: a comment left on a deleted line has position 0.
func (c rawReviewComment) signedLine() int {
	if c.Position != 0 {
		return c.Position
	}
	return -c.OriginalPosition
}

// at is the zero time when created_at does not parse, which sorts first; the
// id breaks the tie.
func (c rawReviewComment) at() time.Time {
	t, _ := time.Parse(time.RFC3339, c.CreatedAt)
	return t
}

// compareComments orders by creation time, then id: the endpoint's order is
// not stable.
func compareComments(a, b rawReviewComment) int {
	return cmp.Or(a.at().Compare(b.at()), cmp.Compare(a.ID, b.ID))
}

// keptReviews lists the PR's reviews by X-Total-Count and drops PENDING (a
// site-admin token sees other users' drafts) and REQUEST_REVIEW rows, so their
// comments are never fetched.
func keptReviews(t forge.Target, number string) ([]rawReview, error) {
	if _, err := parseNumber(number); err != nil {
		return nil, err
	}
	var kept []rawReview
	seen := 0
	err := connector.Pages(maxPages, 1, func(page int) (int, bool, error) {
		var raw []rawReview
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := send("GET", t.API, forgePath(t, "/pulls/"+number+"/reviews")+"?"+q.Encode(), nil, &raw); err != nil {
			return 0, false, err
		}
		total, err := totalCount("list reviews")
		if err != nil {
			return 0, false, err
		}
		seen += len(raw)
		if len(raw) == 0 && seen < total {
			return 0, false, fmt.Errorf("list reviews: page %d is empty with %d of %d reviews read", page, seen, total)
		}
		for _, r := range raw {
			if r.State != "PENDING" && r.State != "REQUEST_REVIEW" {
				kept = append(kept, r)
			}
		}
		return page + 1, seen < total, nil
	})
	return kept, err
}

// reviewThreads groups every kept review's comments into threads. Forgejo
// stores a reply under the thread root's review, so a thread is keyed by the
// review id, path and signed line; the same path and line under another review
// is a separate thread. The thread id "<review id>/<root comment id>" lets a
// reader fetch one review's comments.
func reviewThreads(t forge.Target, number string) ([]forge.ReviewThread, error) {
	rs, err := keptReviews(t, number)
	if err != nil {
		return nil, err
	}
	if len(rs) > maxReviews {
		return nil, connector.Errorf(connector.Permanent, "PR has more than %d reviews", maxReviews)
	}
	type key struct {
		review int
		path   string
		line   int
	}
	groups := map[key][]rawReviewComment{}
	for _, r := range rs {
		var cs []rawReviewComment
		if err := send("GET", t.API, forgePath(t, "/pulls/"+number+"/reviews/"+strconv.Itoa(r.ID)+"/comments"), nil, &cs); err != nil {
			return nil, err
		}
		for _, c := range cs {
			k := key{r.ID, c.Path, c.signedLine()}
			groups[k] = append(groups[k], c)
		}
	}
	for _, cs := range groups {
		slices.SortFunc(cs, compareComments)
	}
	keys := slices.Collect(maps.Keys(groups))
	slices.SortFunc(keys, func(a, b key) int { return compareComments(groups[a][0], groups[b][0]) })
	out := []forge.ReviewThread{}
	for _, k := range keys {
		cs := groups[k]
		root := cs[0]
		th := forge.ReviewThread{
			ID:       strconv.Itoa(k.review) + "/" + strconv.Itoa(root.ID),
			Path:     root.Path,
			DiffHunk: root.DiffHunk,
			CommitID: root.CommitID,
			Resolved: root.Resolver != nil,
			// Outdated stays nil: Forgejo's API does not say whether a comment is
			// outdated.
		}
		if l := root.signedLine(); l > 0 {
			th.Line = l
		} else {
			th.OriginalLine = -l
		}
		for _, c := range cs {
			th.Comments = append(th.Comments, forge.ReviewComment{Author: c.User.Login, CreatedAt: c.CreatedAt, Body: c.Body})
		}
		out = append(out, th)
	}
	return out, nil
}

// reviewState maps Forgejo's review state to GitHub's vocabulary; an unknown
// state passes through.
func reviewState(r rawReview) string {
	switch {
	case r.Dismissed:
		return "DISMISSED"
	case r.State == "REQUEST_CHANGES":
		return "CHANGES_REQUESTED"
	case r.State == "COMMENT":
		return "COMMENTED"
	}
	return r.State
}

// reviews reports every kept review as a summary, an empty-body one too: core
// skips those as summaries, and their comments are still threads.
func reviews(t forge.Target, number string) ([]forge.Review, error) {
	rs, err := keptReviews(t, number)
	if err != nil {
		return nil, err
	}
	out := []forge.Review{}
	for _, r := range rs {
		out = append(out, forge.Review{
			ID: strconv.Itoa(r.ID), Author: r.User.Login, State: reviewState(r), Body: r.Body,
			Dismissed: r.Dismissed, CommitID: r.CommitID, SubmittedAt: r.SubmittedAt,
		})
	}
	return out, nil
}
