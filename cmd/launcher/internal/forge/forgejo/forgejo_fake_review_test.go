package forgejo_test

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
)

// fakeReview is one review of a pull, with the inline comments it carries.
type fakeReview struct {
	ID          int
	Login       string
	State       string
	Body        string
	CommitID    string
	SubmittedAt string
	Comments    []fakeReviewComment
}

type fakeReviewComment struct {
	ID        int
	Login     string
	Body      string
	CreatedAt string
	Path      string
	Position  int
	CommitID  string
	DiffHunk  string
}

var (
	fakeForgejoReviewsRe        = regexp.MustCompile(`^/api/v1/repos/owner/repo/pulls/([0-9]+)/reviews$`)
	fakeForgejoReviewCommentsRe = regexp.MustCompile(`^/api/v1/repos/owner/repo/pulls/([0-9]+)/reviews/([0-9]+)/comments$`)
)

// SeedReview adds a review to the pull url names.
func (f *fakeForgejo) SeedReview(url string, r fakeReview) {
	f.mu.Lock()
	defer f.mu.Unlock()
	num := prNumFromURL(url)
	if f.reviews == nil {
		f.reviews = map[string][]fakeReview{}
	}
	f.reviews[num] = append(f.reviews[num], r)
}

// requestLog is every request the fake received, as "METHOD /path".
func (f *fakeForgejo) requestLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

// serveReviews answers the review list and one review's comments, reporting
// whether the request was one of them. A review's comments on a pull with no
// seeded reviews fall through to handle's fixed review 7 / root 42.
func (f *fakeForgejo) serveReviews(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost {
		return f.serveReviewReply(w, r)
	}
	if r.Method != http.MethodGet {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := fakeForgejoReviewsRe.FindStringSubmatch(r.URL.Path); m != nil {
		type review struct {
			ID          int     `json:"id"`
			User        rawUser `json:"user"`
			State       string  `json:"state"`
			Body        string  `json:"body"`
			CommitID    string  `json:"commit_id"`
			SubmittedAt string  `json:"submitted_at"`
		}
		all := []review{}
		for _, rv := range f.reviews[m[1]] {
			all = append(all, review{rv.ID, rawUser{rv.Login}, rv.State, rv.Body, rv.CommitID, rv.SubmittedAt})
		}
		w.Header().Set("X-Total-Count", strconv.Itoa(len(all)))
		json.NewEncoder(w).Encode(windowPage(r, all))
		return true
	}
	if m := fakeForgejoReviewCommentsRe.FindStringSubmatch(r.URL.Path); m != nil && f.reviews[m[1]] != nil {
		type comment struct {
			ID        int     `json:"id"`
			User      rawUser `json:"user"`
			Body      string  `json:"body"`
			CreatedAt string  `json:"created_at"`
			Path      string  `json:"path"`
			Position  int     `json:"position"`
			CommitID  string  `json:"commit_id"`
			DiffHunk  string  `json:"diff_hunk"`
		}
		out := []comment{}
		for _, rv := range f.reviews[m[1]] {
			if strconv.Itoa(rv.ID) != m[2] {
				continue
			}
			for _, c := range rv.Comments {
				out = append(out, comment{c.ID, rawUser{c.Login}, c.Body, c.CreatedAt, c.Path, c.Position, c.CommitID, c.DiffHunk})
			}
		}
		json.NewEncoder(w).Encode(out)
		return true
	}
	return false
}

// serveReviewReply is the pre-v18 thread reply: a new comment in the root's
// review at the root's path and line. It records the reply as the replies
// endpoint does, "pull/root: body", finding the root by path and line.
func (f *fakeForgejo) serveReviewReply(w http.ResponseWriter, r *http.Request) bool {
	m := fakeForgejoReviewCommentsRe.FindStringSubmatch(r.URL.Path)
	if m == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reviews[m[1]] == nil {
		return false
	}
	var in struct {
		Body        string `json:"body"`
		Path        string `json:"path"`
		NewPosition int    `json:"new_position"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	for _, rv := range f.reviews[m[1]] {
		if strconv.Itoa(rv.ID) != m[2] {
			continue
		}
		for _, c := range rv.Comments {
			if c.Path == in.Path && c.Position == in.NewPosition {
				f.threadReplies = append(f.threadReplies, m[1]+"/"+strconv.Itoa(c.ID)+": "+in.Body)
				w.WriteHeader(http.StatusCreated)
				return true
			}
		}
	}
	http.NotFound(w, r)
	return true
}

type rawUser struct {
	Login string `json:"login"`
}
