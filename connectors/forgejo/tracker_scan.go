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
// owner, reading the registry once. Forgejo resolves a labels= filter by name
// and silently drops it when none resolve, answering every issue (#3944,
// #3952), so the issue queries below skip an undefined label. When the
// registry cannot rule a label out (an unreadable repo or org lookup, or an
// org-only label the token cannot see) it counts as defined and the
// client-side re-check decides.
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

// count reads the open issues carrying q.Label and every route label from the
// X-Total-Count of one page rather than walking them, clamped to limit when
// limit > 0. The page is one item, or a full page when a route is set: Forgejo
// can drop a single route label from a multi-label filter, so every issue on
// the page is re-checked before the total is trusted.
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

// labeledPage returns one page of the issues in state carrying label and every
// route label, newest first, with the close date of a closed one. Forgejo
// records no close reason, so ClosedNotPlanned stays false. The cursor is the
// page number ("" is page 1); next follows Forgejo's Link header, since an
// instance may cap a page below limit, and falls back to a full page when the
// header is absent.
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

// search returns up to limit issues matching any word of text in state, best
// match first. text travels only as url-encoded q values.
//
// Forgejo parses q as a query string. A bare or quoted term is optional, but
// the keyword parser promotes every term to required when none carries +/-, so
// one joined q would AND the terms (checked against Forgejo
// 17.0.0-178-4e13368+gitea-1.22.0 on Codeberg). Each term is therefore its own
// request (a repeated word is one term), and the ranking counts a match only
// within each term's first limit hits. Quoting makes each term an exact
// literal, not a fuzzy match, so is:all, author:, +x and -x stay inert. A
// quote or backslash would break out of that quoting, so text carrying one, or
// a control character, is refused.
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
