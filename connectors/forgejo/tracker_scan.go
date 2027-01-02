package main

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/tracker"
)

// responseHeader reads a header of the latest response; tests swap it because
// connector.ResponseHeader has no host outside wasip1.
var responseHeader = connector.ResponseHeader

// countInterval is how often core re-asks count. A count is one small request,
// but Forgejo sends no ETag or Last-Modified, so no conditional request makes
// it free.
const countInterval = 3 * time.Minute

// trackerProbe is one authenticated read of the repository. A non-2xx is
// reported as its status, not an error, so core decides what an auth failure
// means.
func trackerProbe(t tracker.Target) (int, error) {
	resp, err := connector.SendJSON(connector.Request{Method: "GET", URL: t.API + issuePath(t, "")}, nil, nil)
	if resp.Status != 0 {
		return resp.Status, nil
	}
	return 0, err
}

// allDefined reports whether every label exists on the repository or its
// owner: Forgejo silently drops a labels= filter that resolves no name and
// answers every issue. A label the registry cannot rule out counts as defined,
// and the client-side re-check decides.
func allDefined(t tracker.Target, labels []string) bool {
	registry, orgUnreadable, err := labelUnion(t)
	if err != nil || orgUnreadable {
		return true
	}
	return !slices.ContainsFunc(labels, func(want string) bool {
		return !slices.ContainsFunc(registry, func(l rawLabel) bool { return l.Name == want })
	})
}

func hasLabel(i tracker.Issue, label string) bool { return slices.Contains(i.Labels, label) }

// hasAll re-checks every required label: Forgejo silently drops an unresolved
// labels= filter, so a listed issue may not carry them.
func hasAll(i tracker.Issue, labels []string) bool {
	return !slices.ContainsFunc(labels, func(l string) bool { return !hasLabel(i, l) })
}

// count reads the total from the X-Total-Count of one page. With a route the
// page is a full one: Forgejo can drop a single route label from a multi-label
// filter, so every issue on it is re-checked before the total is trusted.
func count(t tracker.Target, q tracker.Query, limit int, _ bool) (int, error) {
	required, err := tracker.RouteLabels(q.Label, q.Route)
	if err != nil {
		return 0, err
	}
	perPage := 1
	if len(q.Route) > 0 {
		perPage = pageSize
	}
	v := url.Values{"state": {"open"}, "type": {"issues"}, "limit": {strconv.Itoa(perPage)}, "page": {"1"}}
	if len(required) > 0 {
		if !allDefined(t, required) {
			return 0, nil
		}
		v.Set("labels", strings.Join(required, ","))
	}
	path := issuePath(t, "/issues") + "?" + v.Encode()
	// The page is read only to re-check the filter below.
	var page []rawIssue
	var out any
	if len(required) > 0 {
		out = &page
	}
	if _, err := connector.SendJSON(connector.Request{Method: "GET", URL: t.API + path}, nil, out); err != nil {
		return 0, err
	}
	total, err := totalCount("count issues")
	if err != nil {
		return 0, err
	}
	if len(required) > 0 {
		// Forgejo dropped a label from the filter, so total counts unrelated
		// issues; usually allDefined answered true for a label it could not
		// rule out.
		for _, r := range page {
			if !hasAll(r.issue(), required) {
				return 0, nil
			}
		}
	}
	if limit > 0 {
		total = min(total, limit)
	}
	return total, nil
}

// labeledPage returns one page, newest first. Forgejo records no close reason,
// so ClosedNotPlanned stays false. next follows the Link header, since an
// instance may cap a page below limit.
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
	required, err := tracker.RouteLabels(label, route)
	if err != nil {
		return nil, "", err
	}
	if len(required) == 0 || !allDefined(t, required) {
		return []tracker.Issue{}, "", nil
	}
	perPage := min(limit, pageSize)
	v := url.Values{
		"state": {state}, "type": {"issues"}, "labels": {strings.Join(required, ",")},
		"limit": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)},
	}
	path := issuePath(t, "/issues") + "?" + v.Encode()
	var raw []rawIssue
	if _, err := connector.SendJSON(connector.Request{Method: "GET", URL: t.API + path}, nil, &raw); err != nil {
		return nil, "", err
	}
	link, hasLink := responseHeader("Link")
	out := []tracker.Issue{}
	for _, r := range raw {
		i := r.issue()
		// An unresolved labels= filter is dropped by Forgejo, so re-check.
		if !hasAll(i, required) {
			continue
		}
		if r.State == "closed" {
			i.ClosedAt = r.ClosedAt
		}
		out = append(out, i)
	}
	more := len(raw) >= perPage
	if hasLink {
		more = strings.Contains(link, `rel="next"`)
	}
	next := ""
	if more && len(raw) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// maxSearchTerms bounds the request count (one per distinct term) and matches
// the Filer's "up to six terms" guidance.
const maxSearchTerms = 6

// search ranks issues matching any word of text. Forgejo's keyword parser ANDs
// the terms of one q, so each term is its own request. Quoting keeps is:all,
// author:, +x and -x inert; text that could break out of it is refused.
func search(t tracker.Target, text, state, label string, limit int) ([]tracker.Issue, error) {
	if limit < 1 {
		return nil, fmt.Errorf("search issues: limit %d < 1", limit)
	}
	if state != "open" && state != "closed" {
		return nil, fmt.Errorf("search issues: unsupported issue state %q", state)
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r == '"' || r == '\\' || unicode.IsControl(r) }) {
		return nil, fmt.Errorf("search issues: text must not contain a double quote, backslash or control character")
	}
	terms := []string{}
	for _, w := range strings.Fields(text) {
		if !slices.Contains(terms, w) {
			terms = append(terms, w)
		}
	}
	if len(terms) == 0 {
		return nil, fmt.Errorf("search issues: search text is empty")
	}
	if len(terms) > maxSearchTerms {
		return nil, fmt.Errorf("search issues: at most %d distinct search terms, got %d", maxSearchTerms, len(terms))
	}
	if label != "" && !allDefined(t, []string{label}) {
		return []tracker.Issue{}, nil
	}
	merged := []tracker.Issue{}
	hits := map[string]int{}
	for _, term := range terms {
		v := url.Values{"q": {`"` + term + `"`}, "type": {"issues"}, "state": {state}, "limit": {strconv.Itoa(limit)}}
		if label != "" {
			v.Set("labels", label)
		}
		var raw []rawIssue
		if err := send("GET", t.API, issuePath(t, "/issues")+"?"+v.Encode(), nil, &raw); err != nil {
			return nil, err
		}
		for _, r := range raw {
			i := r.issue()
			if label != "" && !hasLabel(i, label) {
				continue
			}
			hits[i.Number]++
			if hits[i.Number] == 1 {
				merged = append(merged, i)
			}
		}
	}
	slices.SortStableFunc(merged, func(a, b tracker.Issue) int { return hits[b.Number] - hits[a.Number] })
	return merged[:min(limit, len(merged))], nil
}
