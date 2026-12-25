package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

var ftgt = forge.Target{API: "https://api.github.com", Repo: "o/r"}

const prsURL = "https://api.github.com/repos/o/r/pulls?head=o%3Afeat%2Fx+y&state=all&sort=created&direction=desc&per_page=100"

func TestPRsForBranch(t *testing.T) {
	got := stub(t, map[string]connector.Response{
		prsURL: ok(`[
			{"number":12,"html_url":"https://github.com/o/r/pull/12","state":"closed","merged_at":"2026-01-01T00:00:00Z"},
			{"number":11,"html_url":"https://github.com/o/r/pull/11","state":"closed","merged_at":null},
			{"number":10,"html_url":"https://github.com/o/r/pull/10","state":"open","merged_at":null}]`),
	})
	prs, err := prsForBranch(ftgt, "feat/x y")
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.PR{
		{Number: "12", URL: "https://github.com/o/r/pull/12", State: "closed", Merged: true, Mergeable: "UNKNOWN"},
		{Number: "11", URL: "https://github.com/o/r/pull/11", State: "closed", Mergeable: "UNKNOWN"},
		{Number: "10", URL: "https://github.com/o/r/pull/10", State: "open", Mergeable: "UNKNOWN"},
	}
	if !reflect.DeepEqual(prs, want) {
		t.Fatalf("prs = %#v", prs)
	}
	r := (*got)[0]
	if r.Method != "GET" || r.Headers["Accept"] != "application/vnd.github+json" ||
		r.Headers["X-GitHub-Api-Version"] != "2022-11-28" {
		t.Fatalf("request = %#v", r)
	}
}

func TestPRsForBranchEmpty(t *testing.T) {
	stub(t, map[string]connector.Response{
		"https://api.github.com/repos/o/r/pulls?head=o%3Ab&state=all&sort=created&direction=desc&per_page=100": ok(`[]`),
	})
	prs, err := prsForBranch(ftgt, "b")
	if err != nil || len(prs) != 0 {
		t.Fatalf("prs = %#v, err = %v", prs, err)
	}
}

func TestPR(t *testing.T) {
	got := stub(t, map[string]connector.Response{
		"https://api.github.com/repos/o/r/pulls/5": ok(
			`{"number":5,"html_url":"https://github.com/o/r/pull/5","state":"closed","merged":true,"merged_at":"2026-01-01T00:00:00Z"}`),
	})
	p, err := pr(ftgt, "5")
	if err != nil {
		t.Fatal(err)
	}
	want := forge.PR{Number: "5", URL: "https://github.com/o/r/pull/5", State: "closed", Merged: true, Mergeable: "UNKNOWN"}
	if p != want {
		t.Fatalf("pr = %#v", p)
	}
	if r := (*got)[0]; r.Method != "GET" {
		t.Fatalf("request = %#v", r)
	}
}

const graphqlURL = "https://api.github.com/graphql"

func TestChecks(t *testing.T) {
	got := stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"FAILURE","contexts":{"nodes":[
				{"__typename":"CheckRun","name":"build","conclusion":"FAILURE","summary":"boom"},
				{"__typename":"CheckRun","name":"lint","conclusion":null,"summary":null},
				{"__typename":"StatusContext","context":"ci/legacy","state":"ERROR","description":"timed out"},
				{"__typename":"StatusContext","context":"ci/none","state":"PENDING","description":null},
				{"__typename":"Other"}]}}}}]}}}}}`),
	})
	ro, err := checks(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	noRun := ""
	want := forge.Rollup{State: "FAILURE", CIRun: &noRun, Checks: []forge.Check{
		{Kind: "CheckRun", Name: "build", Conclusion: "FAILURE", Summary: "boom"},
		{Kind: "CheckRun", Name: "lint"},
		{Kind: "StatusContext", Name: "ci/legacy", Conclusion: "ERROR", Summary: "timed out"},
		{Kind: "StatusContext", Name: "ci/none", Conclusion: "PENDING"},
		{Kind: "Other"},
	}}
	if !reflect.DeepEqual(ro, want) {
		t.Fatalf("rollup = %#v", ro)
	}

	r := (*got)[0]
	if r.Method != "POST" || r.URL != graphqlURL ||
		r.Headers["Content-Type"] != "application/json" ||
		r.Headers["Accept"] != "application/vnd.github+json" {
		t.Fatalf("request = %#v", r)
	}
	var body struct {
		Query     string
		Variables map[string]any
	}
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatal(err)
	}
	wantVars := map[string]any{"owner": "o", "repo": "r", "number": float64(7)}
	if !reflect.DeepEqual(body.Variables, wantVars) {
		t.Fatalf("variables = %#v", body.Variables)
	}
	if strings.Contains(body.Query, "mutation") || !strings.Contains(body.Query, "statusCheckRollup") {
		t.Fatalf("query = %q", body.Query)
	}
}

// An empty 200 is a GitHub GraphQL blip, not a verdict: the Launcher maps the
// Transient class to forge.ErrCheckStateTransient and retries the read.
func TestChecksEmpty2xxIsTransient(t *testing.T) {
	stub(t, map[string]connector.Response{graphqlURL: ok("")})
	_, err := checks(ftgt, "7")
	var ce *connector.Error
	if !errors.As(err, &ce) || ce.Class != connector.Transient {
		t.Fatalf("err = %v; want a Transient *connector.Error", err)
	}
}

func TestChecksNoRollup(t *testing.T) {
	for name, body := range map[string]string{
		"null rollup": `{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}}}}`,
		"no commits":  `{"data":{"repository":{"pullRequest":{"commits":{"nodes":[]}}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			stub(t, map[string]connector.Response{graphqlURL: ok(body)})
			ro, err := checks(ftgt, "7")
			if err != nil {
				t.Fatal(err)
			}
			if ro.State != "" || ro.Checks == nil || len(ro.Checks) != 0 {
				t.Fatalf("rollup = %#v", ro)
			}
			if ro.CIRun == nil || *ro.CIRun != "" {
				t.Fatalf("CIRun = %v, want a reported empty string", ro.CIRun)
			}
		})
	}
}

func TestForgeErrors(t *testing.T) {
	cases := map[string]struct {
		resp connector.Response
		call func() error
	}{
		"prs status": {connector.Response{Status: 500, Body: []byte("{}")}, func() error { _, err := prsForBranch(ftgt, "b"); return err }},
		"prs decode": {ok(`{"not":"a list"}`), func() error { _, err := prsForBranch(ftgt, "b"); return err }},
		"pr status":  {connector.Response{Status: 404, Body: []byte("{}")}, func() error { _, err := pr(ftgt, "5"); return err }},
		"checks status": {connector.Response{Status: 403, Body: []byte("{}")}, func() error {
			_, err := checks(ftgt, "5")
			return err
		}},
		"graphql errors": {ok(`{"data":null,"errors":[{"message":"rate limited"}]}`), func() error {
			_, err := checks(ftgt, "5")
			return err
		}},
		"null pull request": {ok(`{"data":{"repository":{"pullRequest":null}}}`), func() error {
			_, err := checks(ftgt, "5")
			return err
		}},
		"null repository": {ok(`{"data":{"repository":null}}`), func() error {
			_, err := checks(ftgt, "5")
			return err
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			host.Serve(t, func(connector.Request) (connector.Response, error) { return c.resp, nil })
			if c.call() == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestForgeBadNumberRefusedWithoutRequest(t *testing.T) {
	got := stub(t, nil)
	for _, n := range []string{"", "0", "-1", "1/../x", "01", "abc"} {
		if _, err := pr(ftgt, n); err == nil {
			t.Errorf("pr(%q): want error", n)
		}
		if _, err := checks(ftgt, n); err == nil {
			t.Errorf("checks(%q): want error", n)
		}
	}
	if len(*got) != 0 {
		t.Fatalf("requests sent: %#v", *got)
	}
}

func TestForgeBadRepoRefusedWithoutRequest(t *testing.T) {
	got := stub(t, nil)
	if _, err := checks(forge.Target{API: ftgt.API, Repo: "norepo"}, "5"); err == nil {
		t.Error("want error")
	}
	if len(*got) != 0 {
		t.Fatalf("requests sent: %#v", *got)
	}
}

func TestChecksFillsJobIDFromDetailsURL(t *testing.T) {
	stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"FAILURE","contexts":{"nodes":[
				{"__typename":"CheckRun","name":"unit","conclusion":"FAILURE","summary":null,"detailsUrl":"https://github.com/o/r/actions/runs/900/job/12345"},
				{"__typename":"CheckRun","name":"app","conclusion":"FAILURE","summary":null,"detailsUrl":"https://app.example/checks/1"},
				{"__typename":"CheckRun","name":"run","conclusion":"FAILURE","summary":null,"detailsUrl":"https://github.com/o/r/actions/runs/900"},
				{"__typename":"CheckRun","name":"odd","conclusion":"FAILURE","summary":null,"detailsUrl":"https://github.com/o/r/actions/runs/9/job/1/../2"},
				{"__typename":"CheckRun","name":"slash","conclusion":"FAILURE","summary":null,"detailsUrl":"https://github.com/o/r/actions/runs/900/job/678/"},
				{"__typename":"CheckRun","name":"none","conclusion":"FAILURE","summary":null,"detailsUrl":null},
				{"__typename":"StatusContext","context":"ci","state":"ERROR","description":null}]}}}}]}}}}}`),
	})
	ro, err := checks(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range ro.Checks {
		got = append(got, c.Name+"="+c.JobID)
	}
	want := []string{"unit=12345", "app=", "run=", "odd=", "slash=678", "none=", "ci="}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("job ids = %v, want %v", got, want)
	}
}

func TestRollupQueryAsksForDetailsURL(t *testing.T) {
	if !strings.Contains(rollupQuery, "detailsUrl") {
		t.Fatal("rollup query does not select detailsUrl")
	}
}

const jobLogURL = "https://api.github.com/repos/o/r/actions/jobs/12345/logs"

func TestJobLog(t *testing.T) {
	got := stub(t, map[string]connector.Response{
		jobLogURL: {Status: 200, Body: []byte("2026-01-01T00:00:00Z --- FAIL: TestX\n")},
	})
	log, err := jobLog(ftgt, "12345")
	if err != nil {
		t.Fatal(err)
	}
	if log != "2026-01-01T00:00:00Z --- FAIL: TestX\n" {
		t.Fatalf("log = %q", log)
	}
	if r := (*got)[0]; r.Method != "GET" || r.Body != "" {
		t.Fatalf("request = %#v", r)
	}
}

func TestJobLogErrors(t *testing.T) {
	stub(t, map[string]connector.Response{jobLogURL: {Status: 410, Body: []byte("{}")}})
	if _, err := jobLog(ftgt, "12345"); err == nil {
		t.Fatal("a non-2xx log read: want error")
	}
}

func TestJobLogBadIDRefusedWithoutRequest(t *testing.T) {
	got := stub(t, nil)
	for _, id := range []string{"", "0x1", "-1", "1/../x", "1?x=y", " 1", "1\n"} {
		if _, err := jobLog(ftgt, id); err == nil {
			t.Errorf("jobLog(%q): want error", id)
		}
	}
	if _, err := jobLog(forge.Target{API: ftgt.API, Repo: "norepo"}, "1"); err == nil {
		t.Error("bad repo: want error")
	}
	if len(*got) != 0 {
		t.Fatalf("requests sent: %#v", *got)
	}
}

func TestChecksIgnoresJobURLOfAnotherRepo(t *testing.T) {
	stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"FAILURE","contexts":{"nodes":[
				{"__typename":"CheckRun","name":"other","conclusion":"FAILURE","summary":null,"detailsUrl":"https://github.com/evil/repo/actions/runs/900/job/12345"},
				{"__typename":"CheckRun","name":"case","conclusion":"FAILURE","summary":null,"detailsUrl":"https://github.com/O/R/actions/runs/900/job/678"}]}}}}]}}}}}`),
	})
	ro, err := checks(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range ro.Checks {
		got = append(got, c.Name+"="+c.JobID)
	}
	want := []string{"other=", "case=678"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("job ids = %v, want %v", got, want)
	}
}

func ciRunFor(t *testing.T, nodes string) string {
	t.Helper()
	stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"url":"https://github.com/o/r/pull/7","commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"PENDING","contexts":{"nodes":[` + nodes + `]}}}}]}}}}}`),
	})
	got, err := ciRun(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	assertChecksReportsCIRun(t, got)
	return got
}

// assertChecksReportsCIRun pins forge.checks' ciRun to what forge.ciRun answered
// for the same stubbed rollup, so core can drop its second request.
func assertChecksReportsCIRun(t *testing.T, want string) {
	t.Helper()
	ro, err := checks(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if ro.CIRun == nil || *ro.CIRun != want {
		t.Fatalf("checks CIRun = %v, want %q", ro.CIRun, want)
	}
}

// A checks answer costs one rollup query, ciRun included: core reads the run
// URL from it instead of asking forge.ciRun.
func TestChecksSendsOneRollupQuery(t *testing.T) {
	got := stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"url":"https://github.com/o/r/pull/7","commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"PENDING","contexts":{"nodes":[
			{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"}]}}}}]}}}}}`),
	})
	ro, err := checks(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || (*got)[0].Method != "POST" || (*got)[0].URL != graphqlURL {
		t.Fatalf("requests = %#v, want exactly one POST %s", *got, graphqlURL)
	}
	if want := "https://github.com/o/r/actions/runs/1"; ro.CIRun == nil || *ro.CIRun != want {
		t.Fatalf("CIRun = %v, want %q", ro.CIRun, want)
	}
}

func TestCIRunPrefersTheRunStillInFlight(t *testing.T) {
	got := ciRunFor(t, `
		{"__typename":"CheckRun","status":"COMPLETED","detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/o/r/actions/runs/2/job/20"}`)
	if want := "https://github.com/o/r/actions/runs/2"; got != want {
		t.Fatalf("ciRun = %q, want %q", got, want)
	}
}

func TestCIRunFallsBackToTheFirstRunWhenAllComplete(t *testing.T) {
	got := ciRunFor(t, `
		{"__typename":"StatusContext","context":"ci","state":"SUCCESS"},
		{"__typename":"CheckRun","status":"COMPLETED","detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"},
		{"__typename":"CheckRun","status":"COMPLETED","detailsUrl":"https://github.com/o/r/actions/runs/2/job/20"}`)
	if want := "https://github.com/o/r/actions/runs/1"; got != want {
		t.Fatalf("ciRun = %q, want %q", got, want)
	}
}

func TestCIRunIgnoresRunsOutsideTheTargetRepo(t *testing.T) {
	got := ciRunFor(t, `
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"http://github.com/o/r/actions/runs/1"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/other/r/actions/runs/2"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/o/other/actions/runs/3"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://app.example/checks/4"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://evil.example/o/r/actions/runs/9"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/o/r/actions/runs/5?x=1"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/o/r/actions/runs/6#frag"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://user@github.com/o/r/actions/runs/7"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"HTTPS://github.com/o/r/actions/runs/8"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":null}`)
	if got != "" {
		t.Fatalf("ciRun = %q, want \"\"", got)
	}
}

func TestCIRunSkipsAnOffHostRunAheadOfTheTargetHostsRun(t *testing.T) {
	got := ciRunFor(t, `
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://evil.example/o/r/actions/runs/9"},
		{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/o/r/actions/runs/2/job/20"}`)
	if want := "https://github.com/o/r/actions/runs/2"; got != want {
		t.Fatalf("ciRun = %q, want %q", got, want)
	}
}

func TestCIRunWithoutRollupIsEmpty(t *testing.T) {
	stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}}}}`),
	})
	got, err := ciRun(ftgt, "7")
	if err != nil || got != "" {
		t.Fatalf("ciRun = %q, %v; want \"\", nil", got, err)
	}
	assertChecksReportsCIRun(t, "")
}

func TestCIRunIsEmptyWhenThePRReportsNoURL(t *testing.T) {
	stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"url":"","commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"PENDING","contexts":{"nodes":[
			{"__typename":"CheckRun","status":"IN_PROGRESS","detailsUrl":"https://github.com/o/r/actions/runs/1"}]}}}}]}}}}}`),
	})
	got, err := ciRun(ftgt, "7")
	if err != nil || got != "" {
		t.Fatalf("ciRun = %q, %v; want \"\", nil", got, err)
	}
	assertChecksReportsCIRun(t, "")
}

func TestRollupQueryAsksForCheckRunStatus(t *testing.T) {
	if !strings.Contains(rollupQuery, "status") {
		t.Fatal("rollup query does not select the CheckRun status")
	}
}

func TestRollupQueryAsksForCheckRunStepCount(t *testing.T) {
	if !strings.Contains(rollupQuery, "steps(first:1){totalCount}") {
		t.Fatal("rollup query does not select the CheckRun step count")
	}
}

func TestRawPRCrossRepo(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"same repo":      {`{"head":{"repo":{"full_name":"o/r"}},"base":{"repo":{"full_name":"o/r"}}}`, false},
		"case differs":   {`{"head":{"repo":{"full_name":"O/R"}},"base":{"repo":{"full_name":"o/r"}}}`, false},
		"fork":           {`{"head":{"repo":{"full_name":"fork/r"}},"base":{"repo":{"full_name":"o/r"}}}`, true},
		"deleted fork":   {`{"head":{"repo":null},"base":{"repo":{"full_name":"o/r"}}}`, true},
		"base unknown":   {`{"head":{"repo":null},"base":{"repo":null}}`, false},
		"no repo fields": {`{"head":{"ref":"b"},"base":{"ref":"main"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			var r rawPR
			if err := json.Unmarshal([]byte(tc.body), &r); err != nil {
				t.Fatal(err)
			}
			if got := r.pr().CrossRepo; got != tc.want {
				t.Fatalf("CrossRepo = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRawPRBase(t *testing.T) {
	var r rawPR
	if err := json.Unmarshal([]byte(`{"head":{"ref":"b"},"base":{"ref":"release/1"}}`), &r); err != nil {
		t.Fatal(err)
	}
	if got := r.pr().Base; got != "release/1" {
		t.Fatalf("Base = %q, want release/1", got)
	}
}

func rerunStub(t *testing.T, nodes string, post connector.Response) *[]connector.Request {
	t.Helper()
	resp := map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"url":"https://github.com/o/r/pull/7","commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"FAILURE","contexts":{"nodes":[` + nodes + `]}}}}]}}}}}`),
	}
	for _, id := range []string{"1", "2", "3"} {
		resp["https://api.github.com/repos/o/r/actions/runs/"+id+"/rerun-failed-jobs"] = post
	}
	return stub(t, resp)
}

func rerunPosts(reqs *[]connector.Request) []string {
	var got []string
	for _, r := range *reqs {
		if r.Method == "POST" && strings.Contains(r.URL, "/rerun-failed-jobs") {
			got = append(got, r.URL)
		}
	}
	return got
}

func TestRerunFailedCIPostsEachFailedRunOnce(t *testing.T) {
	reqs := rerunStub(t, `
		{"__typename":"CheckRun","conclusion":"FAILURE","detailsUrl":"https://github.com/o/r/actions/runs/2/job/20"},
		{"__typename":"CheckRun","conclusion":"SUCCESS","detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"},
		{"__typename":"CheckRun","conclusion":"TIMED_OUT","detailsUrl":"https://github.com/o/r/actions/runs/2/job/21"},
		{"__typename":"CheckRun","conclusion":"CANCELLED","detailsUrl":"https://github.com/o/r/actions/runs/3/job/30"},
		{"__typename":"CheckRun","conclusion":"FAILURE","detailsUrl":"https://github.com/other/r/actions/runs/9/job/90"},
		{"__typename":"CheckRun","conclusion":"FAILURE","detailsUrl":"https://evil.example/o/r/actions/runs/8"},
		{"__typename":"StatusContext","context":"ci","state":"FAILURE"}`,
		connector.Response{Status: 201})
	if err := rerunFailedCI(ftgt, "7"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"https://api.github.com/repos/o/r/actions/runs/2/rerun-failed-jobs",
		"https://api.github.com/repos/o/r/actions/runs/3/rerun-failed-jobs",
	}
	if got := rerunPosts(reqs); !reflect.DeepEqual(got, want) {
		t.Fatalf("POSTs = %v, want %v", got, want)
	}
}

func TestRerunFailedCIErrorsWhenNothingFailed(t *testing.T) {
	reqs := rerunStub(t, `
		{"__typename":"CheckRun","conclusion":"SUCCESS","detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"},
		{"__typename":"CheckRun","conclusion":"FAILURE","detailsUrl":"https://github.com/other/r/actions/runs/2/job/20"}`,
		connector.Response{Status: 201})
	err := rerunFailedCI(ftgt, "7")
	if err == nil || !strings.Contains(err.Error(), "no failed Actions run") {
		t.Fatalf("err = %v", err)
	}
	if got := rerunPosts(reqs); len(got) != 0 {
		t.Fatalf("POSTs = %v, want none", got)
	}
}

func TestRerunFailedCIPassesAForbiddenThrough(t *testing.T) {
	rerunStub(t, `
		{"__typename":"CheckRun","conclusion":"FAILURE","detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"}`,
		connector.Response{Status: 403, Body: []byte(`{"message":"Resource not accessible"}`)})
	if err := rerunFailedCI(ftgt, "7"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want a 403", err)
	}
}

func TestRerunFailedCICountsAPartialSuccess(t *testing.T) {
	reqs := stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"url":"https://github.com/o/r/pull/7","commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"FAILURE","contexts":{"nodes":[
		{"__typename":"CheckRun","conclusion":"FAILURE","detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"},
		{"__typename":"CheckRun","conclusion":"FAILURE","detailsUrl":"https://github.com/o/r/actions/runs/2/job/20"}]}}}}]}}}}}`),
		"https://api.github.com/repos/o/r/actions/runs/1/rerun-failed-jobs": {Status: 403, Body: []byte(`{"message":"Resource not accessible"}`)},
		"https://api.github.com/repos/o/r/actions/runs/2/rerun-failed-jobs": {Status: 201},
	})
	if err := rerunFailedCI(ftgt, "7"); err != nil {
		t.Fatalf("err = %v, want nil: run 2 was re-run", err)
	}
	if got := rerunPosts(reqs); len(got) != 2 {
		t.Fatalf("POSTs = %v, want both runs attempted", got)
	}
}

func assertNeverStarted(t *testing.T, nodes string, want map[string]bool) {
	t.Helper()
	stub(t, map[string]connector.Response{
		graphqlURL: ok(`{"data":{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":{
			"state":"FAILURE","contexts":{"nodes":[` + nodes + `]}}}}]}}}}}`),
	})
	ro, err := checks(ftgt, "7")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range ro.Checks {
		got[c.Name] = c.NeverStarted
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("neverStarted = %v, want %v", got, want)
	}
}

func TestChecksFlagsCancelledCheckRunWithNoSteps(t *testing.T) {
	assertNeverStarted(t, `
		{"__typename":"CheckRun","name":"queued","conclusion":"CANCELLED","steps":{"totalCount":0},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/10"},
		{"__typename":"CheckRun","name":"thirdparty","conclusion":"CANCELLED","steps":{"totalCount":0},"detailsUrl":"https://ci.example.com/builds/3"},
		{"__typename":"CheckRun","name":"midrun","conclusion":"CANCELLED","steps":{"totalCount":3},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/14"},
		{"__typename":"CheckRun","name":"failed","conclusion":"FAILURE","steps":{"totalCount":0},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/11"},
		{"__typename":"CheckRun","name":"timedout","conclusion":"TIMED_OUT","steps":{"totalCount":0},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/12"},
		{"__typename":"CheckRun","name":"startup","conclusion":"STARTUP_FAILURE","steps":{"totalCount":0},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/13"},
		{"__typename":"CheckRun","name":"nosteps","conclusion":"CANCELLED","detailsUrl":"https://github.com/o/r/actions/runs/1/job/15"},
		{"__typename":"StatusContext","context":"ci","state":"ERROR","description":null}`,
		map[string]bool{"queued": true, "midrun": false, "failed": false, "timedout": false, "startup": false, "nosteps": false, "thirdparty": false, "ci": false})
}

// Shaped like PR #7925's first head: the darwin job was cancelled before any
// step ran, while ci-ok ran steps and failed.
func TestChecksFlagsOnlyZeroStepCancelledAmongSkippedAndFailed(t *testing.T) {
	assertNeverStarted(t, `
		{"__typename":"CheckRun","name":"nix (aarch64-darwin)","status":"COMPLETED","conclusion":"CANCELLED","steps":{"totalCount":0},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/11"},
		{"__typename":"CheckRun","name":"ci-ok","status":"COMPLETED","conclusion":"FAILURE","steps":{"totalCount":3},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/12"},
		{"__typename":"CheckRun","name":"connector","status":"COMPLETED","conclusion":"SKIPPED","steps":{"totalCount":0},"detailsUrl":"https://github.com/o/r/actions/runs/1/job/13"}`,
		map[string]bool{"nix (aarch64-darwin)": true, "ci-ok": false, "connector": false})
}
