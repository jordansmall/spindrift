package main

import (
	"fmt"

	"spindrift.dev/sdk/forge"
)

// reviewsQuery reads one page of a pull request's reviews: the summary text,
// verdict and the commit each was left on.
const reviewsQuery = `query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){reviews(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id author{__typename login} state body isMinimized minimizedReason submittedAt commit{oid}}}}}}`

// reviews returns every submitted review of pull request number, oldest first,
// dismissed ones included with Dismissed set. A review list longer than
// maxPages pages fails rather than truncates.
func reviews(t forge.Target, number string) ([]forge.Review, error) {
	n, err := parseNumber(number)
	if err != nil {
		return nil, err
	}
	owner, name, err := splitRepo(t.Repo)
	if err != nil {
		return nil, err
	}
	out := []forge.Review{}
	err = graphqlPages(fmt.Sprintf("reviews on %s#%s", t.Repo, number), func(after *string) (pageInfo, error) {
		var data struct {
			Repository *struct {
				PullRequest *struct {
					Reviews struct {
						PageInfo pageInfo `json:"pageInfo"`
						Nodes    []struct {
							ID              string  `json:"id"`
							Author          *author `json:"author"`
							State           string  `json:"state"`
							Body            string  `json:"body"`
							IsMinimized     bool    `json:"isMinimized"`
							MinimizedReason *string `json:"minimizedReason"`
							SubmittedAt     *string `json:"submittedAt"`
							Commit          *struct {
								Oid string `json:"oid"`
							} `json:"commit"`
						} `json:"nodes"`
					} `json:"reviews"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "repo": name, "number": n, "after": after}
		if err := graphql(t.API, reviewsQuery, vars, &data); err != nil {
			return pageInfo{}, err
		}
		if data.Repository == nil || data.Repository.PullRequest == nil {
			return pageInfo{}, fmt.Errorf("POST /graphql: no pull request %s#%s", t.Repo, number)
		}
		page := data.Repository.PullRequest.Reviews
		for _, r := range page.Nodes {
			// The token's own unsubmitted draft: nobody else can see it, so it
			// is no part of what the PR has been told.
			if r.State == "PENDING" {
				continue
			}
			rv := forge.Review{
				ID:              r.ID,
				State:           r.State,
				Body:            r.Body,
				Dismissed:       r.State == "DISMISSED",
				Minimized:       r.IsMinimized,
				MinimizedReason: deref(r.MinimizedReason),
				SubmittedAt:     deref(r.SubmittedAt),
				Author:          r.Author.loginOrGhost(),
				Bot:             r.Author.bot(),
			}
			if r.Commit != nil {
				rv.CommitID = r.Commit.Oid
			}
			out = append(out, rv)
		}
		return page.PageInfo, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
