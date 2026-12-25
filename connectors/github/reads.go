package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
	"spindrift.dev/sdk/tracker"
)

const (
	pageSize = 100
	// maxPages bounds every paging loop; a longer list fails rather than truncates.
	maxPages = 50
)

// send sends one request to api+path and decodes a 2xx JSON answer into out. The
// host attaches the credential, so none is set here. A non-2xx answer comes
// back as an error beside its Response, for a caller that judges the status.
func send(method, api, path string, in, out any) (connector.Response, error) {
	return sendWith(method, api, path, in, out, nil)
}

// sendWith is send plus extra headers, such as If-None-Match.
func sendWith(method, api, path string, in, out any, extra map[string]string) (connector.Response, error) {
	headers := map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
	for k, v := range extra {
		headers[k] = v
	}
	resp, err := connector.SendJSON(connector.Request{Method: method, URL: api + path, Headers: headers}, in, out)
	// GitHub answers a renamed repo's old slug with a 301 (a 307 for non-GET)
	// to /repositories/<id>, which names no slug. Following it would let routes
	// still bound to the old slug act on a repo they no longer name.
	if err != nil && (resp.Status == 301 || resp.Status == 307) && strings.HasPrefix(path, "/repos/") {
		return resp, connector.Errorf(connector.Permanent,
			"%v: the repository answered a redirect, so it was likely renamed or transferred: update REPO_SLUG / --repo-slug / forge.repoSlug to its new name", err)
	}
	// GitHub answers a primary or secondary rate limit as a 403; the rules match
	// the host's own rateLimit read, so a limit is never mistaken for bad auth.
	if err != nil && resp.Status == 403 {
		remaining, _ := connector.ResponseHeader("X-RateLimit-Remaining")
		retryAfter, _ := connector.ResponseHeader("Retry-After")
		if remaining == "0" || retryAfter != "" || strings.Contains(strings.ToLower(string(resp.Body)), "secondary rate limit") {
			return resp, &connector.Error{Class: connector.RateLimited, Err: err}
		}
	}
	return resp, err
}

// rateLimited reports whether err is a rate-limit refusal: GitHub's 429 or the
// 403 sendWith reclassed.
func rateLimited(err error) bool {
	var ce *connector.Error
	return errors.As(err, &ce) && ce.Class == connector.RateLimited
}

type rawIssue struct {
	Number int     `json:"number"`
	Title  string  `json:"title"`
	Body   *string `json:"body"`
	State  string  `json:"state"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	PullRequest json.RawMessage `json:"pull_request"`
	// StateReason and ClosedAt are null on an open issue, and ClosedAt may be
	// null on a closed one; only labeled reads them.
	StateReason *string `json:"state_reason"`
	ClosedAt    *string `json:"closed_at"`
}

func (r rawIssue) issue() tracker.Issue {
	i := tracker.Issue{
		Number: strconv.Itoa(r.Number),
		Title:  r.Title,
		Body:   deref(r.Body),
		State:  r.State,
		Labels: []string{},
	}
	for _, l := range r.Labels {
		i.Labels = append(i.Labels, l.Name)
	}
	return i
}

// deref reads a nullable JSON string; GitHub sends null for an empty body.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func repoPath(t tracker.Target) string { return "/repos/" + t.Repo + "/issues" }

// numberPath is the request path of one issue. The number goes into the path
// raw, so anything but a positive decimal integer is refused.
func numberPath(t tracker.Target, number string) (string, error) {
	if n, err := strconv.Atoi(number); err != nil || n < 1 || strconv.Itoa(n) != number {
		return "", fmt.Errorf("issue number %q is not a positive integer", number)
	}
	return repoPath(t) + "/" + number, nil
}

// pages walks a paginated list: path must already carry a query string. visit
// returns true to stop early; a short page ends the walk. Exceeding maxPages
// is an error so a runaway list never truncates silently.
func pages[T any](api, path string, visit func([]T) bool) error {
	return pagesOf(api, path, func(raw []T) int { return len(raw) }, visit)
}

// pagesOf is pages for a response that wraps its list: size counts the items
// of one decoded page, and a page shorter than pageSize ends the walk.
func pagesOf[B any](api, path string, size func(B) int, visit func(B) bool) error {
	// more is whether the last fetch asked for another page: an error with it
	// set can only be Pages' limit error, since a fetch error returns before.
	var more bool
	err := connector.Pages(maxPages, 1, func(page int) (int, bool, error) {
		more = false
		var raw B
		if _, err := send("GET", api, path+"&page="+strconv.Itoa(page), nil, &raw); err != nil {
			return 0, false, err
		}
		more = !visit(raw) && size(raw) >= pageSize
		return page + 1, more, nil
	})
	if err != nil && more {
		return connector.Errorf(connector.Permanent, "GET %s: more than %d pages", path, maxPages)
	}
	return err
}

// pageInfo is the GraphQL cursor block of a connection.
type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

// graphqlPages walks a GraphQL connection: fetch runs the query for cursor
// after (nil on the first page), appends that page's items itself and returns
// its pageInfo. The +1 lets the walk ask for one page past maxPages, so this
// error fires instead of connector.Pages' generic one; what names the
// connection in it. A fetch error passes through unprefixed.
func graphqlPages(what string, fetch func(after *string) (pageInfo, error)) error {
	n := 0
	return connector.Pages(maxPages+1, (*string)(nil), func(after *string) (*string, bool, error) {
		if n++; n > maxPages {
			return nil, false, fmt.Errorf("POST /graphql: more than %d pages of %s", maxPages, what)
		}
		pi, err := fetch(after)
		if err != nil {
			return nil, false, err
		}
		return &pi.EndCursor, pi.HasNextPage, nil
	})
}

// author is a GraphQL actor. A deleted account has a null author, so its
// methods are nil-safe: "ghost" is the login GitHub itself shows, core refuses
// an empty one, and an empty one would render blank.
type author struct {
	Typename string `json:"__typename"` // only the review queries select it; empty on the commentsOf path
	Login    string `json:"login"`
}

func (a *author) loginOrGhost() string {
	if a == nil {
		return "ghost"
	}
	return a.Login
}

func (a *author) bot() bool { return a != nil && a.Typename == botTypename }

// labelsFilter is the labels= query value (with its leading "&") for label
// ANDed with every route label, or "" for neither. See tracker.RouteLabels for
// what a route refuses.
func labelsFilter(label string, route []tracker.Selector) (string, error) {
	all, err := tracker.RouteLabels(label, route)
	if err != nil {
		return "", err
	}
	if len(all) == 0 {
		return "", nil
	}
	for i, l := range all {
		all[i] = url.QueryEscape(l)
	}
	return "&labels=" + strings.Join(all, ","), nil
}

// listQuery selects the open issues q names, oldest first; count sizes the
// same set through its own update-ordered countQuery.
func listQuery(q tracker.Query) (string, error) {
	s := "?state=open&sort=created&direction=asc&per_page=" + strconv.Itoa(pageSize)
	f, err := labelsFilter(q.Label, q.Route)
	if err != nil {
		return "", err
	}
	return s + f, nil
}

func listIssues(t tracker.Target, query tracker.Query, limit int) ([]tracker.Issue, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list issues: limit %d < 1", limit)
	}
	q, err := listQuery(query)
	if err != nil {
		return nil, err
	}
	var out []tracker.Issue
	err = pages(t.API, repoPath(t)+q, func(raw []rawIssue) bool {
		for _, r := range raw {
			// The REST issues list includes pull requests; `gh issue list` does not.
			if r.PullRequest != nil {
				continue
			}
			// Body is kept: the REST list already returns it, and a caller may need it
			// without a per-issue re-read.
			i := r.issue()
			i.State = ""
			out = append(out, i)
		}
		return len(out) >= limit
	})
	if err != nil {
		return nil, err
	}
	return out[:min(limit, len(out))], nil
}

func issue(t tracker.Target, number string) (tracker.Issue, error) {
	path, err := numberPath(t, number)
	if err != nil {
		return tracker.Issue{}, err
	}
	var raw rawIssue
	if resp, err := send("GET", t.API, path, nil, &raw); err != nil {
		if resp.Status == 410 {
			// GitHub answers a deleted issue with 410 Gone, not 404.
			return tracker.Issue{}, connector.Errorf(connector.NotFound, "GET %s: %w", path, err)
		}
		return tracker.Issue{}, err
	}
	// REST serves pull requests under /issues/{n}; `gh issue view` does not.
	if raw.PullRequest != nil {
		return tracker.Issue{}, fmt.Errorf("#%s is a pull request, not an issue", number)
	}
	return raw.issue(), nil
}

// pullRequest is the state of pull request number: "merged" when it landed,
// else GitHub's "open" or "closed". A number that is no pull request is a 404.
func pullRequest(t tracker.Target, number string) (string, error) {
	raw, err := readPR(forge.Target{API: t.API, Repo: t.Repo}, number)
	if err != nil {
		return "", err
	}
	if raw.MergedAt != nil {
		return "merged", nil
	}
	return raw.State, nil
}

// matchesRoute reports whether issue number carries every route label. The
// route is validated before the read, so an unhonourable one costs no request.
func matchesRoute(t tracker.Target, number string, route []tracker.Selector) (bool, error) {
	required, err := tracker.RouteLabels("", route)
	if err != nil {
		return false, err
	}
	i, err := issue(t, number)
	if err != nil {
		return false, err
	}
	return hasAll(i.Labels, required), nil
}

func nativeDeps(t tracker.Target, number string) ([]string, error) {
	return dependencies(t, number, "blocked_by")
}

// blocks lists the issues number blocks, the reverse of nativeDeps.
func blocks(t tracker.Target, number string) ([]string, error) {
	return dependencies(t, number, "blocking")
}

// dependencies reads number's issue-dependency relationships in one direction,
// "blocked_by" or "blocking", in the API's order.
func dependencies(t tracker.Target, number, direction string) ([]string, error) {
	base, err := numberPath(t, number)
	if err != nil {
		return nil, err
	}
	type rawDep struct {
		Number        int    `json:"number"`
		RepositoryURL string `json:"repository_url"`
	}
	ids := []string{}
	path := fmt.Sprintf("%s/dependencies/%s?per_page=%d", base, direction, pageSize)
	err = pages(t.API, path, func(raw []rawDep) bool {
		for _, r := range raw {
			id, _ := qualified(t, r.Number, r.RepositoryURL)
			ids = append(ids, id)
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// qualified is issue n's id relative to Target t: bare in t's repo, owner/repo#N
// in another, which the host reads and resolves, since a foreign number bare
// would name an unrelated local issue. An entry without repository info, or a
// repository_url with no repo to read, cannot be told from a local one, so it
// stays bare (fails open toward the Target repo). foreign reports the
// qualified case.
func qualified(t tracker.Target, n int, repositoryURL string) (id string, foreign bool) {
	id = strconv.Itoa(n)
	repo := ""
	if i := strings.Index(repositoryURL, "/repos/"); i >= 0 {
		repo = repositoryURL[i+len("/repos/"):]
	}
	if repo != "" && !strings.EqualFold(repo, t.Repo) {
		return repo + "#" + id, true
	}
	return id, false
}

// subIssues reads number's native parent and the parent's other sub-issues
// from the sub-issue API, never the body.
func subIssues(t tracker.Target, number string) (tracker.SubIssues, error) {
	base, err := numberPath(t, number)
	if err != nil {
		return tracker.SubIssues{}, err
	}
	type rawSub struct {
		rawIssue
		RepositoryURL string `json:"repository_url"`
	}
	var p rawSub
	if resp, err := send("GET", t.API, base+"/parent", nil, &p); err != nil {
		if resp.Status != 404 {
			return tracker.SubIssues{}, err
		}
		// A 404 here is no parent, but a missing issue answers it too, so
		// the issue read decides; it costs a request only on this path.
		if _, err := issue(t, number); err != nil {
			return tracker.SubIssues{}, err
		}
		return tracker.SubIssues{}, nil
	}
	parent := p.issue()
	var foreign bool
	parent.Number, foreign = qualified(t, p.Number, p.RepositoryURL)
	out := tracker.SubIssues{Parent: &parent}
	// The Route table admits only the Target repo, so a foreign parent's
	// sub-issues are unreadable and its siblings are left empty.
	if foreign {
		return out, nil
	}
	path := fmt.Sprintf("%s/%d/sub_issues?per_page=%d", repoPath(t), p.Number, pageSize)
	err = pages(t.API, path, func(raw []rawSub) bool {
		for _, r := range raw {
			sib := r.issue()
			var sibForeign bool
			sib.Number, sibForeign = qualified(t, r.Number, r.RepositoryURL)
			if !sibForeign && sib.Number == number {
				continue
			}
			out.Siblings = append(out.Siblings, sib)
		}
		return false
	})
	if err != nil {
		return tracker.SubIssues{}, err
	}
	return out, nil
}

// removedLabels lists the labels removed from issue number, oldest removal
// first, from its timeline. Events with no label (a label deleted from the
// repository leaves a null) name nothing and are skipped.
func removedLabels(t tracker.Target, number string) ([]string, error) {
	base, err := numberPath(t, number)
	if err != nil {
		return nil, err
	}
	type event struct {
		Event string `json:"event"`
		Label *struct {
			Name string `json:"name"`
		} `json:"label"`
	}
	names := []string{}
	err = pages(t.API, fmt.Sprintf("%s/timeline?per_page=%d", base, pageSize), func(raw []event) bool {
		for _, e := range raw {
			if e.Event == "unlabeled" && e.Label != nil {
				names = append(names, e.Label.Name)
			}
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	return names, nil
}

type searchPage struct {
	Items []rawIssue `json:"items"`
}

// maxSearchTerms: GitHub allows five AND/OR/NOT operators per query, so at
// most six OR-joined terms; a longer query fails "Validation failed".
const maxSearchTerms = 6

// search returns up to limit issues whose title or body matches any term of
// text; GitHub's default best-match order puts issues sharing more terms
// first. text comes from an untrusted Box and lands in a GitHub search string,
// where a bare qualifier such as "repo:other/x" or "is:pr" would widen the
// scope, so each term is double-quoted into a literal phrase; text or a label
// that could break out of the quoting is rejected rather than escaped, a
// backslash included, since the search parser may read `\"` as an escaped
// quote. The terms are OR-joined inside parentheses so the OR cannot bind past
// the repo: qualifier, which needs advanced_search=true; more than
// maxSearchTerms are refused rather than truncated.
func search(t tracker.Target, text, state, label string, limit int) ([]tracker.Issue, error) {
	if limit < 1 {
		return nil, fmt.Errorf("search issues: limit %d < 1", limit)
	}
	if state != "open" && state != "closed" {
		return nil, fmt.Errorf("search issues: unsupported issue state %q", state)
	}
	unsafe := func(r rune) bool { return r == '"' || r == '\\' || unicode.IsControl(r) }
	if strings.ContainsFunc(text, unsafe) || strings.ContainsFunc(label, unsafe) {
		return nil, fmt.Errorf("search issues: text and label must not contain a double quote, backslash or control character")
	}
	terms := strings.Fields(text)
	if len(terms) == 0 {
		return nil, fmt.Errorf("search issues: search text is empty")
	}
	if len(terms) > maxSearchTerms {
		return nil, fmt.Errorf("search issues: at most %d search terms, got %d", maxSearchTerms, len(terms))
	}
	for i, term := range terms {
		terms[i] = `"` + term + `"`
	}
	q := "repo:" + t.Repo + " is:issue state:" + state
	if label != "" {
		q += ` label:"` + label + `"`
	}
	q += " (" + strings.Join(terms, " OR ") + ") in:title,body"
	path := fmt.Sprintf("/search/issues?q=%s&advanced_search=true&per_page=%d", url.QueryEscape(q), pageSize)
	var out []tracker.Issue
	err := pagesOf(t.API, path, func(p searchPage) int { return len(p.Items) }, func(p searchPage) bool {
		for _, r := range p.Items {
			if r.PullRequest != nil {
				continue
			}
			// Matches `gh issue list --json number,title,state,labels`: no body.
			i := r.issue()
			i.Body = ""
			out = append(out, i)
		}
		return len(out) >= limit
	})
	if err != nil {
		return nil, err
	}
	return out[:min(limit, len(out))], nil
}

// commentsQuery reads one page of an issue's comments, oldest first. GraphQL
// is the only API that reports isMinimized and minimizedReason, which core
// drops comments on.
const commentsQuery = `query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){issue(number:$number){comments(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{author{login} createdAt body isMinimized minimizedReason authorAssociation}}}}}`

// commentsOf returns every comment of issue number, oldest first, as `gh issue
// view --json comments` does: the body is untouched, the research marker stays
// in it, and a deleted author is "ghost". A thread longer than maxPages
// pages fails rather than truncates.
func commentsOf(t tracker.Target, number string) ([]tracker.Comment, error) {
	n, err := parseNumber(number)
	if err != nil {
		return nil, err
	}
	owner, name, err := splitRepo(t.Repo)
	if err != nil {
		return nil, err
	}
	comments := []tracker.Comment{}
	err = graphqlPages(fmt.Sprintf("comments on %s#%s", t.Repo, number), func(after *string) (pageInfo, error) {
		var data struct {
			Repository *struct {
				Issue *struct {
					Comments struct {
						PageInfo pageInfo `json:"pageInfo"`
						Nodes    []struct {
							Author            *author `json:"author"`
							CreatedAt         string  `json:"createdAt"`
							Body              string  `json:"body"`
							IsMinimized       bool    `json:"isMinimized"`
							MinimizedReason   *string `json:"minimizedReason"`
							AuthorAssociation string  `json:"authorAssociation"`
						} `json:"nodes"`
					} `json:"comments"`
				} `json:"issue"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "repo": name, "number": n, "after": after}
		if err := graphql(t.API, commentsQuery, vars, &data); err != nil {
			return pageInfo{}, err
		}
		if data.Repository == nil || data.Repository.Issue == nil {
			return pageInfo{}, fmt.Errorf("POST /graphql: no issue %s#%s", t.Repo, number)
		}
		page := data.Repository.Issue.Comments
		for _, c := range page.Nodes {
			out := tracker.Comment{
				CreatedAt:       c.CreatedAt,
				Body:            c.Body,
				Minimized:       c.IsMinimized,
				MinimizedReason: deref(c.MinimizedReason),
				Association:     c.AuthorAssociation,
				Author:          c.Author.loginOrGhost(),
			}
			comments = append(comments, out)
		}
		return page.PageInfo, nil
	})
	if err != nil {
		return nil, err
	}
	return comments, nil
}

// labeledPage returns one REST page of the issues in state carrying label and
// every route label, newest first, with the close date and not-planned reason
// core's dedup scan reads. The cursor is GitHub's page number at
// per_page=min(limit, pageSize) ("" is page 1), so a walk must keep limit
// constant. next is set while the raw page was full, so one call is one
// request; a page may hold fewer issues because pull requests are skipped.
// Unlike the list reads, the body stays.
func labeledPage(t tracker.Target, label string, route []tracker.Selector, state, cursor string, limit int) ([]tracker.Issue, string, error) {
	if limit < 1 {
		return nil, "", fmt.Errorf("list labeled issues: limit %d < 1", limit)
	}
	if state != "open" && state != "closed" {
		return nil, "", fmt.Errorf("list labeled issues: unsupported issue state %q", state)
	}
	page := 1
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 1 {
			return nil, "", fmt.Errorf("list labeled issues: malformed cursor %q", cursor)
		}
		page = n
	}
	perPage := min(limit, pageSize)
	filter, err := labelsFilter(label, route)
	if err != nil {
		return nil, "", err
	}
	if filter == "" {
		filter = "&labels=" // unrouted and unlabelled: the request as it always was
	}
	path := fmt.Sprintf("%s?state=%s%s&sort=created&direction=desc&per_page=%d&page=%d", repoPath(t), state, filter, perPage, page)
	var raw []rawIssue
	if _, err := send("GET", t.API, path, nil, &raw); err != nil {
		return nil, "", err
	}
	var out []tracker.Issue
	for _, r := range raw {
		if r.PullRequest != nil {
			continue
		}
		i := r.issue()
		if r.State == "closed" {
			i.ClosedAt = deref(r.ClosedAt)
			i.ClosedNotPlanned = deref(r.StateReason) == "not_planned"
		}
		out = append(out, i)
	}
	next := ""
	if len(raw) >= perPage {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// carries reports whether have holds the named label. GitHub treats label names
// case-insensitively, as its routed labels= list query does.
func carries(have []string, name string) bool {
	return slices.ContainsFunc(have, func(l string) bool { return strings.EqualFold(l, name) })
}

// hasAll reports whether have carries every required label.
func hasAll(have, required []string) bool {
	for _, r := range required {
		if !carries(have, r) {
			return false
		}
	}
	return true
}
