package main

import (
	"fmt"

	"spindrift.dev/sdk/forge"
)

// reviewThreadsQuery reads one page of a pull request's review threads. The
// resolved and outdated state exists only in GraphQL. diffHunk lives on a
// comment, not the thread, so the thread's hunk is its first comment's, the
// anchor the thread was opened on.
const reviewThreadsQuery = `query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){reviewThreads(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id path line originalLine isResolved isOutdated comments(first:100){pageInfo{hasNextPage} nodes{author{login} createdAt body isMinimized minimizedReason authorAssociation diffHunk}}}}}}}`

// reviewThreads returns every review thread of pull request number, resolved
// and outdated ones included with their flags set, comments oldest first. A
// thread list longer than maxPages pages, or a thread with more comments than
// the query's one page holds, fails rather than truncates.
func reviewThreads(t forge.Target, number string) ([]forge.ReviewThread, error) {
	n, err := parseNumber(number)
	if err != nil {
		return nil, err
	}
	owner, name, err := splitRepo(t.Repo)
	if err != nil {
		return nil, err
	}
	threads := []forge.ReviewThread{}
	var after *string
	for range maxPages {
		var data struct {
			Repository *struct {
				PullRequest *struct {
					ReviewThreads struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []struct {
							ID           string `json:"id"`
							Path         string `json:"path"`
							Line         *int   `json:"line"`
							OriginalLine *int   `json:"originalLine"`
							IsResolved   bool   `json:"isResolved"`
							IsOutdated   bool   `json:"isOutdated"`
							Comments     struct {
								PageInfo struct {
									HasNextPage bool `json:"hasNextPage"`
								} `json:"pageInfo"`
								Nodes []struct {
									Author *struct {
										Login string `json:"login"`
									} `json:"author"`
									CreatedAt         string  `json:"createdAt"`
									Body              string  `json:"body"`
									IsMinimized       bool    `json:"isMinimized"`
									MinimizedReason   *string `json:"minimizedReason"`
									AuthorAssociation string  `json:"authorAssociation"`
									DiffHunk          string  `json:"diffHunk"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "repo": name, "number": n, "after": after}
		if err := graphql(t.API, reviewThreadsQuery, vars, &data); err != nil {
			return nil, err
		}
		if data.Repository == nil || data.Repository.PullRequest == nil {
			return nil, fmt.Errorf("POST /graphql: no pull request %s#%s", t.Repo, number)
		}
		page := data.Repository.PullRequest.ReviewThreads
		for _, th := range page.Nodes {
			if th.Comments.PageInfo.HasNextPage {
				return nil, fmt.Errorf("POST /graphql: review thread %s on %s#%s has more comments than one page holds", th.ID, t.Repo, number)
			}
			// GitHub always reports the outdated state, so it never sends it as unknown.
			outdated := th.IsOutdated
			out := forge.ReviewThread{
				ID:       th.ID,
				Path:     th.Path,
				Outdated: &outdated,
				Resolved: th.IsResolved,
				Comments: []forge.ReviewComment{},
			}
			// An outdated thread has no current line; 0 is the protocol's "none".
			if th.Line != nil {
				out.Line = *th.Line
			}
			if th.OriginalLine != nil {
				out.OriginalLine = *th.OriginalLine
			}
			for i, c := range th.Comments.Nodes {
				if i == 0 {
					out.DiffHunk = c.DiffHunk
				}
				rc := forge.ReviewComment{
					CreatedAt:       c.CreatedAt,
					Body:            c.Body,
					Minimized:       c.IsMinimized,
					MinimizedReason: deref(c.MinimizedReason),
					Association:     c.AuthorAssociation,
					// A deleted account has a null author; "ghost" is the login
					// GitHub itself shows, and an empty one would render blank.
					Author: "ghost",
				}
				if c.Author != nil {
					rc.Author = c.Author.Login
				}
				out.Comments = append(out.Comments, rc)
			}
			threads = append(threads, out)
		}
		if !page.PageInfo.HasNextPage {
			return threads, nil
		}
		cursor := page.PageInfo.EndCursor
		after = &cursor
	}
	return nil, fmt.Errorf("POST /graphql: more than %d pages of review threads on %s#%s", maxPages, t.Repo, number)
}
