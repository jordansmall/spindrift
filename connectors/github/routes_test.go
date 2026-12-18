package main

import (
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/sdk/connector"
)

// TestRoutesDeclareOnlyHeadersSent pins the table to the request helper: no
// Route declares a request header the Connector never sends. The other
// direction, a sent header left undeclared, is the fake host's refusal of the
// request itself.
func TestRoutesDeclareOnlyHeadersSent(t *testing.T) {
	routes, err := connector.LoadRoutes()
	if err != nil {
		t.Fatalf("%v\nthe Connector's checks export the Route table: run `nix run .#connector-dev -- github flake check`", err)
	}
	var sent []string
	host.Serve(t, func(r connector.Request) (connector.Response, error) {
		for k := range r.Headers {
			sent = append(sent, http.CanonicalHeaderKey(k))
		}
		return connector.Response{Status: 200}, nil
	})
	if _, err := sendWith("POST", "https://api.github.com", "/repos/o/r/issues", map[string]string{}, nil, map[string]string{"If-None-Match": `"e"`}); err != nil {
		t.Fatal(err)
	}
	for _, r := range routes {
		for _, h := range canonical(r.RequestHeaders) {
			if !slices.Contains(sent, h) {
				t.Errorf("%s %s declares requestHeader %q, the Connector sends %v", r.Method, r.Path, h, sent)
			}
		}
	}
}

// TestRoutesDeclareTheResponseHeadersRead pins the non-fixed response headers
// the Connector reads: X-RateLimit-Remaining on every Route (a rate-limited 403
// is classed from it) and X-OAuth-Scopes on the GraphQL Route its read rides.
func TestRoutesDeclareTheResponseHeadersRead(t *testing.T) {
	routes, err := connector.LoadRoutes()
	if err != nil {
		t.Fatalf("%v\nthe Connector's checks export the Route table: run `nix run .#connector-dev -- github flake check`", err)
	}
	for _, r := range routes {
		want := []string{"X-RateLimit-Remaining"}
		if r.Method == "POST" && r.Path == "/graphql" {
			want = []string{"X-OAuth-Scopes", "X-RateLimit-Remaining"}
		}
		if !slices.Equal(r.ResponseHeaders, want) {
			t.Errorf("%s %s declares responseHeaders %v, want %v", r.Method, r.Path, r.ResponseHeaders, want)
		}
	}
}

// canonical returns names in the form the stub records, sorted.
func canonical(names []string) []string {
	var out []string
	for _, n := range names {
		out = append(out, http.CanonicalHeaderKey(n))
	}
	slices.Sort(out)
	return out
}

// TestGraphQLRouteDeclaresExactlyTheDocumentsSent pins the table to the Go
// documents map: only POST /graphql carries documents, and they are the texts
// the Connector sends, byte for byte.
func TestGraphQLRouteDeclaresExactlyTheDocumentsSent(t *testing.T) {
	routes, err := connector.LoadRoutes()
	if err != nil {
		t.Fatalf("%v\nthe Connector's checks export the Route table: run `nix run .#connector-dev -- github flake check`", err)
	}
	found := false
	for _, r := range routes {
		if r.Method == "POST" && r.Path == "/graphql" {
			found = true
			if !maps.Equal(r.Documents, documents) {
				t.Errorf("POST /graphql declares documents %v, the Connector sends %v", r.Documents, documents)
			}
		} else if len(r.Documents) != 0 {
			t.Errorf("%s %s declares documents %v, want none", r.Method, r.Path, r.Documents)
		}
	}
	if !found {
		t.Error("the Route table has no POST /graphql route")
	}
}

// TestRerunRouteIsOnlyTheFailedJobsEndpoint pins the one admitted Actions write
// to its endpoint: a whole-run re-run, a cancel, or a bare run path is refused.
func TestRerunRouteIsOnlyTheFailedJobsEndpoint(t *testing.T) {
	req := func(method, path string) connector.Request {
		return connector.Request{Method: method, URL: tgt.API + path, Headers: map[string]string{"X-GitHub-Api-Version": "2022-11-28"}}
	}
	if err := host.Admit(req("POST", "/repos/o/r/actions/runs/1/rerun-failed-jobs")); err != nil {
		t.Fatalf("rerun-failed-jobs refused: %v", err)
	}
	for _, p := range []string{
		"/repos/o/r/actions/runs/1/rerun",
		"/repos/o/r/actions/runs/1/cancel",
		"/repos/o/r/actions/runs/1",
		"/repos/o/other/actions/runs/1/rerun-failed-jobs",
	} {
		if err := host.Admit(req("POST", p)); err == nil {
			t.Errorf("POST %s admitted", p)
		}
	}
	if err := host.Admit(req("GET", "/repos/o/r/actions/runs/1/rerun-failed-jobs")); err == nil {
		t.Error("GET rerun-failed-jobs admitted")
	}
}

// The REST write Routes are exact, except DELETE git/refs/heads: each admits the
// path the Connector sends and nothing a subtree root would.
func TestWriteRoutesAdmitOnlyWhatTheConnectorSends(t *testing.T) {
	repoAPI := tgt.API + "/repos/" + tgt.Repo
	admit := func(method, path string) error {
		return host.Admit(connector.Request{Method: method, URL: repoAPI + path, Headers: map[string]string{"X-GitHub-Api-Version": "2022-11-28"}})
	}
	admitted := []struct{ method, path string }{
		{"POST", "/actions/runs/7/rerun-failed-jobs"},
		{"POST", "/pulls"},
		{"PUT", "/pulls/7/merge"},
		{"POST", "/issues"},
		{"POST", "/issues/7/comments"},
		{"POST", "/issues/7/labels"},
		{"DELETE", "/git/refs/heads/agent/issue-7"},
		{"POST", "/labels"},
	}
	for _, c := range admitted {
		if err := admit(c.method, c.path); err != nil {
			t.Errorf("%s %s: %v, want admitted", c.method, c.path, err)
		}
	}
	refused := []struct{ method, path string }{
		{"POST", "/pulls/7/reviews"},
		{"POST", "/pulls/7/reviews/3/events"},
		{"POST", "/pulls/7/comments"},
		{"POST", "/pulls/7/requested_reviewers"},
		{"PUT", "/pulls/7/update-branch"},
		{"PUT", "/pulls/7/merge/x"},
		{"PUT", "/pulls"},
		{"POST", "/issues/7"},
		{"POST", "/issues/7/comments/9"},
		{"POST", "/issues/7/labels/x"},
		{"POST", "/issues/7/assignees"},
		{"POST", "/issues/comments/9/reactions"},
		{"POST", "/labels/x"},
		{"POST", "/actions/runs/7/rerun-failed-jobs/x"},
		{"POST", "/actions/runs/7/rerun"},
	}
	for _, c := range refused {
		if err := admit(c.method, c.path); !errors.Is(err, connector.ErrRouteRefused) {
			t.Errorf("%s %s: %v, want ErrRouteRefused", c.method, c.path, err)
		}
	}
}

// TestSecurityAlertRoutesAreOnlyTheTwoListReads pins the alert Routes to the
// Dependabot and code-scanning lists: a secret-scanning read, a single-alert
// read, or a write, is refused.
func TestSecurityAlertRoutesAreOnlyTheTwoListReads(t *testing.T) {
	admit := func(method, path string) error {
		return host.Admit(connector.Request{Method: method, URL: tgt.API + "/repos/" + tgt.Repo + path, Headers: map[string]string{"X-GitHub-Api-Version": "2022-11-28"}})
	}
	if err := admit("GET", "/dependabot/alerts"); err != nil {
		t.Fatalf("GET dependabot/alerts refused: %v", err)
	}
	if err := admit("GET", "/code-scanning/alerts"); err != nil {
		t.Fatalf("GET code-scanning/alerts refused: %v", err)
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/secret-scanning/alerts"},
		{"GET", "/secret-scanning/alerts/1/locations"},
		{"GET", "/code-scanning/alerts/1"},
		{"GET", "/code-scanning/analyses"},
		{"PATCH", "/code-scanning/alerts/1"},
		{"GET", "/dependabot/alerts/1"},
		{"GET", "/dependabot/secrets"},
		{"PATCH", "/dependabot/alerts/1"},
		{"POST", "/dependabot/alerts"},
	} {
		if err := admit(c.method, c.path); !errors.Is(err, connector.ErrRouteRefused) {
			t.Errorf("%s %s: %v, want ErrRouteRefused", c.method, c.path, err)
		}
	}
	routes, err := connector.LoadRoutes()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range routes {
		if strings.Contains(r.Path, "secret-scanning") {
			t.Errorf("%s %s: no Route may reach secret scanning", r.Method, r.Path)
		}
	}
}
