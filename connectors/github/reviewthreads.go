package main

import (
	"fmt"

	"spindrift.dev/sdk/forge"
)

// botTypename is the GraphQL __typename GitHub reports for a bot author.
const botTypename = "Bot"

// reviewThreadsQuery reads one page of a pull request's review threads. The
// resolved and outdated state exists only in GraphQL. diffHunk lives on a
// comment, not the thread, so the thread's hunk is its first comment's, the
// anchor the thread was opened on.
const reviewThreadsQuery = `query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){reviewThreads(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id path line originalLine isResolved isOutdated comments(first:100){pageInfo{hasNextPage endCursor} nodes{author{__typename login} createdAt body isMinimized minimizedReason authorAssociation diffHunk}}}}}}}`

// reviewThreadCommentsQuery reads a further page of one thread's comments, for
// a thread whose first page reviewThreadsQuery left a next page.
const reviewThreadCommentsQuery = `query($id:ID!,$after:String){node(id:$id){... on PullRequestReviewThread{comments(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{author{__typename login} createdAt body isMinimized minimizedReason authorAssociation diffHunk}}}}}`

// reviewThreads returns every review thread of pull request number, resolved
// and outdated ones included with their flags set, comments oldest first. A
// thread list, or one thread's comment list, longer than maxPages pages fails
// rather than truncates.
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
	err = graphqlPages(fmt.Sprintf("review threads on %s#%s", t.Repo, number), func(after *string) (pageInfo, error) {
		var data struct {
			Repository *struct {
				PullRequest *struct {
					ReviewThreads struct {
						PageInfo pageInfo `json:"pageInfo"`
						Nodes    []struct {
							ID           string         `json:"id"`
							Path         string         `json:"path"`
							Line         *int           `json:"line"`
							OriginalLine *int           `json:"originalLine"`
							IsResolved   bool           `json:"isResolved"`
							IsOutdated   bool           `json:"isOutdated"`
							Comments     threadComments `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "repo": name, "number": n, "after": after}
		if err := graphql(t.API, reviewThreadsQuery, vars, &data); err != nil {
			return pageInfo{}, err
		}
		if data.Repository == nil || data.Repository.PullRequest == nil {
			return pageInfo{}, fmt.Errorf("POST /graphql: no pull request %s#%s", t.Repo, number)
		}
		page := data.Repository.PullRequest.ReviewThreads
		for _, th := range page.Nodes {
			comments, err := allThreadComments(t, number, th.ID, th.Comments)
			if err != nil {
				return pageInfo{}, err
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
			for i, c := range comments {
				if i == 0 {
					out.DiffHunk = c.DiffHunk
				}
				rc := forge.ReviewComment{
					CreatedAt:       c.CreatedAt,
					Body:            c.Body,
					Minimized:       c.IsMinimized,
					MinimizedReason: deref(c.MinimizedReason),
					Association:     c.AuthorAssociation,
					Author:          c.Author.loginOrGhost(),
					Bot:             c.Author.bot(),
				}
				out.Comments = append(out.Comments, rc)
			}
			threads = append(threads, out)
		}
		return page.PageInfo, nil
	})
	if err != nil {
		return nil, err
	}
	return threads, nil
}

// threadComments is one page of a thread's comments.
type threadComments struct {
	PageInfo pageInfo        `json:"pageInfo"`
	Nodes    []threadComment `json:"nodes"`
}

// threadComment is one comment of a review thread, as both documents select it.
type threadComment struct {
	Author            *author `json:"author"`
	CreatedAt         string  `json:"createdAt"`
	Body              string  `json:"body"`
	IsMinimized       bool    `json:"isMinimized"`
	MinimizedReason   *string `json:"minimizedReason"`
	AuthorAssociation string  `json:"authorAssociation"`
	DiffHunk          string  `json:"diffHunk"`
}

// allThreadComments returns every comment of thread id, paging on past
// firstPage, the page the thread query carried, which counts toward maxPages.
func allThreadComments(t forge.Target, number, id string, firstPage threadComments) ([]threadComment, error) {
	var comments []threadComment
	err := graphqlPages(fmt.Sprintf("comments on review thread %s of %s#%s", id, t.Repo, number), func(after *string) (pageInfo, error) {
		page := firstPage
		if after != nil { // nil: the first page, already fetched as firstPage
			var data struct {
				Node *struct {
					Comments *threadComments `json:"comments"`
				} `json:"node"`
			}
			vars := map[string]any{"id": id, "after": *after}
			if err := graphql(t.API, reviewThreadCommentsQuery, vars, &data); err != nil {
				return pageInfo{}, err
			}
			// A non-thread id answers {"node":{}}, which must not read as a short thread.
			if data.Node == nil || data.Node.Comments == nil {
				return pageInfo{}, fmt.Errorf("POST /graphql: no review thread %s on %s#%s", id, t.Repo, number)
			}
			page = *data.Node.Comments
		}
		comments = append(comments, page.Nodes...)
		return page.PageInfo, nil
	})
	if err != nil {
		return nil, err
	}
	return comments, nil
}
