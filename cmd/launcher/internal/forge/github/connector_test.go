package github

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/forge/git"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/gitexec/gitexectest"
	"spindrift.dev/launcher/internal/retry"
)

const (
	connectorWasmEnv   = "SPINDRIFT_BACKEND_CONNECTOR_WASM"
	connectorRoutesEnv = "SPINDRIFT_BACKEND_CONNECTOR_ROUTES"
	connectorToken     = "connector-test-token"
	connectorRepo      = "owner/repo"
	forkRepo           = "someone/repo"
	gitSecret          = "git-secret"
)

// restIssue is one issue in the scripted GitHub REST backend.
type restIssue struct {
	num       int
	title     string
	body      string
	labels    []string
	blockedBy []string
	blocks    []string
	// parent is the number of the issue this one is a native sub-issue of.
	parent     string
	failNative bool
	// unlabeled names the labels removed from the issue, oldest first.
	unlabeled []string
	pull      bool
	comments  []string
	// updated is the backend clock's reading at the issue's last mutation; the
	// update sort orders by it.
	updated int
	// closed marks a closed issue; closedAt is its RFC3339 close time and
	// notPlanned its "not_planned" state reason.
	closed, notPlanned bool
	closedAt           string
	// thread is the comment thread the GraphQL comments read serves, oldest first.
	thread []forge.Comment
}

// scriptedContext is one node of a statusCheckRollup contexts union, in the
// GraphQL wire shape.
type scriptedContext struct {
	TypeName    string `json:"__typename"`
	Name        string `json:"name,omitempty"`
	Conclusion  string `json:"conclusion,omitempty"`
	Status      string `json:"status,omitempty"`
	Summary     string `json:"summary,omitempty"`
	DetailsURL  string `json:"detailsUrl,omitempty"`
	Context     string `json:"context,omitempty"`
	State       string `json:"state,omitempty"`
	Description string `json:"description,omitempty"`
	// Steps is the CheckRun step count; nil omits the field, as a rollup that did not select it.
	Steps *scriptedSteps `json:"steps,omitempty"`
}

type scriptedSteps struct {
	TotalCount int `json:"totalCount"`
}

// restPR is one pull request in the scripted backend. rollups is the queue of
// states successive rollup reads return; once it is drained the rollup is null
// (no checks reported) unless contexts are scripted, which are served whatever
// the queue holds.
type restPR struct {
	num    int
	branch string
	// author is the PR author's login, "" for a human-less fixture.
	author   string
	base     string
	title    string
	body     string
	draft    bool
	merged   bool
	closed   bool
	enqueued bool
	mergeSHA string
	// behind is how many commits the base has that the head lacks.
	behind   int
	files    []string
	comments []string
	rollups  []string
	contexts []scriptedContext
	// rebaseableUnknown makes the PR report rebaseable null, as GitHub does
	// while it is still computing.
	rebaseableUnknown bool
	// fork is the full name of the repository the head lives in when it is not
	// the base repository; empty is a same-repository PR.
	fork string
}

// restBackend serves exactly the REST and GraphQL requests the github Connector
// makes and records any other request, so one outside the Route table's
// subtree fails the test instead of passing silently.
// jobLogs is the Actions job logs by job id: a read answers 302 to a blob path
// on the same server, as GitHub redirects to pre-signed storage.
// The server's own host stands in for github.com: the repository's URL and
// every PR's html_url name it, and git is pointed at repo, the real bare
// repository behind branches and merges.
type restBackend struct {
	*httptest.Server
	mu     sync.Mutex
	issues map[int]*restIssue
	// foreign is the issues of other repositories, keyed "owner/repo#N".
	foreign    map[string]*restIssue
	prs        map[int]*restPR
	jobLogs    map[string]string
	unexpected []string
	// listStatus, when set, is the status every issues-list read answers with.
	listStatus int
	// canned, when set, answers every authorised API request in place of the
	// scripted handlers, as a tracker answering a rate limit does.
	canned func(http.ResponseWriter)
	// alerts is the Dependabot alerts GET .../dependabot/alerts serves, as
	// GitHub's wire objects, alertsPerPage at a time behind a Link rel="next"
	// cursor (all at once when 0); alertsRefusal, when set, is the 403 message
	// every read answers instead.
	alerts        []any
	alertsPerPage int
	alertsRefusal string
	// codeAlerts is the code scanning alerts GET .../code-scanning/alerts serves;
	// nil is a repository with no analysis, which GitHub answers with a 404.
	codeAlerts []any
	// host and web are the backend's host and the repository's web URL.
	host string
	web  string
	repo *forgetest.GitRepoFixture
	// autoMerge is the repository's auto-merge setting.
	autoMerge  bool
	protection map[string]branchRules
	// merges counts merge requests; mergeStatuses scripts the status the next
	// merge requests answer, in order, before the real answer resumes.
	merges        int
	mergeStatuses []int
	// deletedRefs is every ref a git/refs DELETE request named, accepted or not.
	deletedRefs []string
	// reruns is the id of every Actions run a rerun-failed-jobs request named.
	reruns []string
	// threadReplies is each review-thread reply request, as "thread: body".
	threadReplies []string
	// draftFlips is each accepted draft-state mutation, "draft" or "ready".
	draftFlips []string
	// labels is the repository's label registry; hits counts every request the
	// server received, accepted or not; tokens are extra Authorization values
	// it accepts beside connectorToken's, and auths the Authorization of each
	// request it accepted, in order.
	labels []string
	hits   int
	tokens map[string]bool
	auths  []string
	// clock stamps restIssue.updated; lists records each issues-list read.
	clock int
	lists []listRead
	// labelLookups is the name each label(name:) lookup asked for, in order.
	labelLookups []string
	// issueReads counts GETs of one issue, the read a label removal makes to
	// learn what the issue carries.
	issueReads int
	// gitHandler, when set, answers the repository's clone URL path ahead of the
	// connector-token gate: git authenticates with core's own credential.
	gitHandler http.Handler
}

// listRead is one issues-list request: its query, the If-None-Match it
// carried ("" when none), and the status it answered.
type listRead struct {
	query, ifNoneMatch string
	status             int
}

// newRESTBackend starts the backend and a real bare repository. Production git
// is https-only, so git reaches the bare repo through the environment: no
// config file, and Credential.Apply extends the count.
func newRESTBackend(t *testing.T) *restBackend {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "Test Bot", "GIT_AUTHOR_EMAIL": "bot@example.com",
		"GIT_COMMITTER_NAME": "Test Bot", "GIT_COMMITTER_EMAIL": "bot@example.com",
	} {
		t.Setenv(k, v)
	}
	b := &restBackend{
		issues: map[int]*restIssue{}, prs: map[int]*restPR{}, jobLogs: map[string]string{},
		protection: map[string]branchRules{}, repo: forgetest.NewGitRepoFixture(t, "main"),
	}
	b.Server = httptest.NewTLSServer(http.HandlerFunc(b.serve))
	t.Cleanup(b.Close)
	b.host = b.Listener.Addr().String()
	b.web = "https://" + b.host + "/" + connectorRepo
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+b.repo.Bare+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", b.web+".git")
	return b
}

// hitCount is how many requests the server has received so far.
func (b *restBackend) hitCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hits
}

func (b *restBackend) serve(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	git := b.gitHandler
	b.mu.Unlock()
	if git != nil && strings.HasPrefix(r.URL.Path, "/"+connectorRepo+".git/") {
		git.ServeHTTP(w, r)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hits++
	reject := func(why string) {
		b.unexpected = append(b.unexpected, r.Method+" "+r.URL.RequestURI()+": "+why)
		http.NotFound(w, r)
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/blob/"); ok {
		// The redirect hop is uncredentialed, as pre-signed storage URLs are.
		log, found := b.jobLogs[id]
		if r.Header.Get("Authorization") != "" || len(r.Header.Values("Accept")) != 0 || !found {
			reject("blob read with a credential or guest header, or for no such log")
			return
		}
		_, _ = w.Write([]byte(log))
		return
	}
	auth := r.Header.Get("Authorization")
	if auth != "Bearer "+connectorToken && !b.tokens[auth] {
		reject("missing host credential")
		return
	}
	b.auths = append(b.auths, auth)
	if b.canned != nil {
		b.canned(w)
		return
	}
	if r.URL.Path == "/installation/repositories" {
		// Token introspection of an installation token: it may push.
		writeJSON(w, map[string]any{"repositories": []map[string]any{
			{"full_name": connectorRepo, "permissions": map[string]any{"push": true}},
		}})
		return
	}
	if b.serveForeign(w, r) {
		return
	}
	if r.URL.Path == "/graphql" {
		b.graphql(w, r, reject)
		return
	}
	if r.URL.Path == "/search/issues" {
		b.search(w, r, reject)
		return
	}
	if r.URL.Path == "/repos/"+connectorRepo+"/dependabot/alerts" && r.Method == http.MethodGet {
		b.serveAlerts(w, r)
		return
	}
	if r.URL.Path == "/repos/"+connectorRepo+"/code-scanning/alerts" && r.Method == http.MethodGet {
		if b.codeAlerts == nil {
			writeJSONStatus(w, http.StatusNotFound, map[string]string{"message": "no analysis found"})
			return
		}
		writeJSON(w, b.codeAlerts)
		return
	}
	if b.serveWrite(w, r, reject) {
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/repos/"+connectorRepo+"/actions/jobs/"); ok {
		id, ok := strings.CutSuffix(rest, "/logs")
		if _, found := b.jobLogs[id]; r.Method != http.MethodGet || !ok || !found {
			reject("not a read of a scripted job log")
			return
		}
		http.Redirect(w, r, b.URL+"/blob/"+id, http.StatusFound)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/repos/"+connectorRepo+"/pulls"); ok {
		b.pulls(w, r, rest, reject)
		return
	}
	base := "/repos/" + connectorRepo + "/issues"
	rest, ok := strings.CutPrefix(r.URL.Path, base)
	if r.Method != http.MethodGet || !ok {
		reject("not a read of the repo's issues")
		return
	}
	switch parts := strings.Split(strings.TrimPrefix(rest, "/"), "/"); {
	case rest == "" && b.listStatus != 0:
		w.WriteHeader(b.listStatus)
	case rest == "":
		b.list(w, r)
	case len(parts) == 1:
		if i := b.find(parts[0]); i != nil {
			b.issueReads++
			writeJSON(w, wireIssue(i))
			return
		}
		reject("no such issue")
	case len(parts) == 3 && parts[1] == "dependencies" && parts[2] == "blocked_by":
		i := b.find(parts[0])
		if i == nil {
			reject("no such issue")
			return
		}
		if i.failNative {
			i.failNative = false
			// Permanent, not a 5xx: core retries a transient tracker read, and
			// a one-shot 5xx would succeed on that retry.
			http.Error(w, "scripted native failure", http.StatusBadRequest)
			return
		}
		deps := []map[string]any{}
		for _, id := range i.blockedBy {
			n, _ := strconv.Atoi(id)
			deps = append(deps, map[string]any{"number": n})
		}
		writeJSON(w, deps)
	case len(parts) == 3 && parts[1] == "dependencies" && parts[2] == "blocking":
		i := b.find(parts[0])
		if i == nil {
			reject("no such issue")
			return
		}
		deps := []map[string]any{}
		for _, id := range i.blocks {
			n, _ := strconv.Atoi(id)
			deps = append(deps, map[string]any{"number": n})
		}
		writeJSON(w, deps)
	case len(parts) == 2 && parts[1] == "parent":
		i := b.find(parts[0])
		if i == nil {
			reject("no such issue")
			return
		}
		p := b.find(i.parent)
		if p == nil {
			writeJSONStatus(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, wireIssue(p))
	case len(parts) == 2 && parts[1] == "sub_issues":
		if b.find(parts[0]) == nil {
			reject("no such issue")
			return
		}
		var nums []int
		for n, i := range b.issues {
			if i.parent == parts[0] {
				nums = append(nums, n)
			}
		}
		sort.Ints(nums)
		kids := []any{}
		for _, n := range nums {
			kids = append(kids, wireIssue(b.issues[n]))
		}
		writeJSON(w, kids)
	case len(parts) == 2 && parts[1] == "timeline":
		i := b.find(parts[0])
		if i == nil {
			reject("no such issue")
			return
		}
		// A labeled event first, so the read must pick out the unlabeled ones.
		events := []map[string]any{{"event": "labeled", "label": map[string]any{"name": "bug"}}}
		for _, name := range i.unlabeled {
			events = append(events, map[string]any{"event": "unlabeled", "label": map[string]any{"name": name}})
		}
		writeJSON(w, events)
	default:
		reject("unknown endpoint")
	}
}

func (b *restBackend) wirePR(p *restPR) map[string]any {
	state, mergedAt := "open", any(nil)
	if p.merged || p.closed {
		state = "closed"
	}
	if p.merged {
		mergedAt = "2026-01-01T00:00:00Z"
	}
	var mergeable, rebaseable any
	if !p.merged && !p.closed {
		_, mergeable = b.mergeTree(p)
		if !p.rebaseableUnknown {
			rebaseable = b.rebaseable(p)
		}
	}
	// An open PR carries GitHub's test-merge commit, which is not a landing.
	mergeCommit := fakeSHA(p.num)
	if p.merged {
		mergeCommit = p.mergeSHA
	}
	headRepo := connectorRepo
	if p.fork != "" {
		headRepo = p.fork
	}
	return map[string]any{
		"number": p.num, "html_url": b.prURL(p.num), "state": state, "merged_at": mergedAt, "draft": p.draft,
		"node_id": nodeID(p.num), "mergeable": mergeable, "rebaseable": rebaseable, "merge_commit_sha": mergeCommit,
		"user": map[string]string{"login": p.author},
		"head": map[string]any{"ref": p.branch, "sha": b.headSHA(p), "repo": map[string]string{"full_name": headRepo}},
		"base": map[string]any{"ref": p.base, "repo": map[string]string{"full_name": connectorRepo}},
	}
}

// pulls serves GET .../pulls?head=owner:branch (exact head match, newest
// first), POST .../pulls, and one PR's GET, files and PUT merge.
func (b *restBackend) pulls(w http.ResponseWriter, r *http.Request, rest string, reject func(string)) {
	q := r.URL.Query()
	parts := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	p := b.prByNumber(parts[0])
	switch {
	case rest == "" && r.Method == http.MethodPost:
		b.openPR(w, r, reject)
	case rest == "" && r.Method == http.MethodGet:
		if q.Get("state") == "open" {
			var nums []int
			for n, p := range b.prs {
				if !p.merged && !p.closed {
					nums = append(nums, n)
				}
			}
			sort.Ints(nums)
			out := []any{}
			for _, n := range nums {
				out = append(out, b.wirePR(b.prs[n]))
			}
			writeJSON(w, page(q, out))
			return
		}
		if q.Get("state") != "all" || q.Get("sort") != "created" || q.Get("direction") != "desc" {
			reject("unexpected pulls query")
			return
		}
		owner, _, _ := strings.Cut(connectorRepo, "/")
		var nums []int
		for n, p := range b.prs {
			if q.Get("head") == owner+":"+p.branch {
				nums = append(nums, n)
			}
		}
		sort.Sort(sort.Reverse(sort.IntSlice(nums)))
		out := []any{}
		for _, n := range nums {
			out = append(out, b.wirePR(b.prs[n]))
		}
		writeJSON(w, page(q, out))
	case p == nil && len(parts) == 1 && r.Method == http.MethodGet:
		// A plain 404, not reject: the contract's unknown-PR read must fail
		// PRState without failing the run.
		writeJSONStatus(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	case p == nil || !strings.HasPrefix(rest, "/"):
		reject("no such pull request")
	case len(parts) == 1 && r.Method == http.MethodGet:
		writeJSON(w, b.wirePR(p))
	case len(parts) == 2 && parts[1] == "files" && r.Method == http.MethodGet:
		out := []any{}
		for _, f := range p.files {
			out = append(out, map[string]string{"filename": f})
		}
		writeJSON(w, page(q, out))
	case len(parts) == 2 && parts[1] == "merge" && r.Method == http.MethodPut:
		b.mergePR(w, r, p, reject)
	default:
		reject("not a request the Connector makes of a pull request")
	}
}

// graphql serves the repository-identity query, the pull-request mutations, and
// the statusCheckRollup query for one PR, popping its next scripted rollup
// state, and an issue's comment thread (the one read that reports minimized
// state), served commentPageSize at a time.
func (b *restBackend) graphql(w http.ResponseWriter, r *http.Request, reject func(string)) {
	if r.Method != http.MethodPost {
		reject("graphql is POST only")
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		reject("unreadable graphql body: " + err.Error())
		return
	}
	var req struct {
		Query     string `json:"query"`
		Variables struct {
			Owner  string `json:"owner"`
			Repo   string `json:"repo"`
			Number int    `json:"number"`
			Name   string `json:"name"`
			ID     string `json:"id"`
			After  string `json:"after"`
			Thread string `json:"thread"`
			Body   string `json:"body"`
		} `json:"variables"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		reject("undecodable graphql body: " + err.Error())
		return
	}
	switch {
	case strings.Contains(req.Query, "removeLabelsFromLabelable"):
		b.removeLabels(w, raw, reject)
		return
	case strings.Contains(req.Query, "label(name:"):
		b.labelLookups = append(b.labelLookups, req.Variables.Name)
		b.labelIDs(w, raw, req.Variables.Owner+"/"+req.Variables.Repo, req.Variables.Number, reject)
		return
	case strings.Contains(req.Query, "viewer{"):
		// Token introspection of a classic token: its grant rides the header.
		w.Header().Set("X-OAuth-Scopes", "read:org, repo")
		writeJSON(w, map[string]any{"data": map[string]any{"viewer": map[string]any{"login": "bot"}}})
		return
	case strings.Contains(req.Query, "autoMergeAllowed"):
		b.repoQuery(w, req.Variables.Owner, req.Variables.Repo)
		return
	case strings.Contains(req.Query, "comments(first"):
		b.commentsQuery(w, req.Variables.Owner+"/"+req.Variables.Repo, req.Variables.Number, req.Variables.After, reject)
		return
	case strings.Contains(req.Query, "issue(number:$number){id}"):
		b.issueID(w, req.Variables.Owner+"/"+req.Variables.Repo, req.Variables.Number)
		return
	case strings.Contains(req.Query, "closeIssue(input"):
		b.closeIssue(w, req.Query, req.Variables.ID, reject)
		return
	case strings.Contains(req.Query, "addPullRequestReviewThreadReply"):
		b.threadReplies = append(b.threadReplies, req.Variables.Thread+": "+req.Variables.Body)
		writeJSON(w, map[string]any{"data": map[string]any{"addPullRequestReviewThreadReply": map[string]any{"comment": map[string]any{"id": "C_1"}}}})
		return
	case strings.HasPrefix(req.Query, "mutation"):
		b.mutation(w, req.Query, req.Variables.ID, reject)
		return
	}
	if req.Variables.Owner+"/"+req.Variables.Repo != connectorRepo || !strings.Contains(req.Query, "statusCheckRollup") {
		reject("graphql query for another repository or not a rollup read")
		return
	}
	p := b.prs[req.Variables.Number]
	if p == nil {
		reject("no such pull request")
		return
	}
	var rollup any
	if len(p.rollups) > 0 || len(p.contexts) > 0 {
		state := ""
		if len(p.rollups) > 0 {
			state, p.rollups = p.rollups[0], p.rollups[1:]
		}
		nodes := p.contexts
		if nodes == nil {
			nodes = []scriptedContext{}
		}
		if !strings.Contains(req.Query, "detailsUrl") {
			// GitHub returns only the fields the query selects.
			nodes = append([]scriptedContext(nil), nodes...)
			for i := range nodes {
				nodes[i].DetailsURL = ""
			}
		}
		rollup = map[string]any{"state": state, "contexts": map[string]any{"nodes": nodes}}
	}
	writeJSON(w, map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"url":     b.prURL(p.num),
		"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": rollup}}}},
	}}}})
}

func (b *restBackend) find(num string) *restIssue {
	n, err := strconv.Atoi(num)
	if err != nil {
		return nil
	}
	return b.issues[n]
}

// list orders by number unless sort=updated, as GitHub does, answers every 200
// with a strong ETag over the page body, and answers a matching If-None-Match
// with a bare 304.
func (b *restBackend) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var nums []int
	for n := range b.issues {
		nums = append(nums, n)
	}
	sort.Slice(nums, func(a, c int) bool {
		x, y := b.issues[nums[a]], b.issues[nums[c]]
		if q.Get("sort") == "updated" && x.updated != y.updated {
			return x.updated < y.updated
		}
		return x.num < y.num
	})
	if q.Get("direction") == "desc" {
		slices.Reverse(nums)
	}
	state := q.Get("state")
	if state == "" {
		state = "open"
	}
	var out []any
	for _, n := range nums {
		i := b.issues[n]
		if want := q.Get("labels"); want != "" && !hasLabels(i.labels, want) || state != "all" && (state == "closed") != i.closed {
			continue
		}
		out = append(out, wireIssue(i))
	}
	body, err := json.Marshal(page(q, out))
	if err != nil {
		panic(err)
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	rec := listRead{query: r.URL.RawQuery, ifNoneMatch: r.Header.Get("If-None-Match"), status: http.StatusOK}
	if rec.ifNoneMatch == etag {
		rec.status = http.StatusNotModified
	}
	b.lists = append(b.lists, rec)
	if rec.status == http.StatusNotModified {
		w.WriteHeader(rec.status)
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// hasLabels is GitHub's labels filter: a comma list the issue must carry every
// member of.
func hasLabels(labels []string, want string) bool {
	for _, w := range strings.Split(want, ",") {
		if !hasLabel(labels, w) {
			return false
		}
	}
	return true
}

func hasLabel(labels []string, want string) bool {
	for _, l := range labels {
		if l == want {
			return true
		}
	}
	return false
}

// page applies per_page and page the way GitHub does.
func page(q url.Values, all []any) []any {
	per, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || per < 1 {
		per = 30
	}
	pg, err := strconv.Atoi(q.Get("page"))
	if err != nil || pg < 1 {
		pg = 1
	}
	lo := min((pg-1)*per, len(all))
	hi := min(lo+per, len(all))
	return append([]any{}, all[lo:hi]...)
}

func wireIssue(i *restIssue) map[string]any {
	labels := []map[string]string{}
	for _, l := range i.labels {
		labels = append(labels, map[string]string{"name": l})
	}
	m := map[string]any{
		"number": i.num, "title": i.title, "body": i.body, "state": "open", "labels": labels,
	}
	if i.closed {
		m["state"], m["closed_at"] = "closed", i.closedAt
		m["state_reason"] = "completed"
		if i.notPlanned {
			m["state_reason"] = "not_planned"
		}
	}
	if i.pull {
		m["pull_request"] = map[string]any{"url": "https://example.invalid/pull"}
	}
	return m
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// connectorHarness drives the compiled github Connector, through the
// Connector host, against the scripted REST backend.
// cf and caps are the Code Forge composed from the Connector alone, whose
// PRForge is caps.PRForge.
type connectorHarness struct {
	t       *testing.T
	backend *restBackend
	routes  []connectorhost.Route
	audit   *bytes.Buffer
	conn    *connectorhost.Connector
	tr      forge.IssueTracker
	// routedTracker builds a tracker over the same Connector and backend whose
	// lifecycle carries route, leaving tr unrouted.
	routedTracker func(forge.Route) (forge.IssueTracker, error)
	cf            forge.CodeForge
	caps          forge.Capabilities
}

// loadGithubConnector loads the compiled github Connector with its declared
// Route table bound to host and to repo. The table names the real API host; the
// scripted backend stands in for it.
func loadGithubConnector(t *testing.T, host, repo string, client *http.Client, audit io.Writer) (*connectorhost.Connector, []connectorhost.Route) {
	t.Helper()
	return loadGithubConnectorAs(t, host, repo, client, audit, stampConnectorToken)
}

// stampConnectorToken is the static credential the Connector's requests carry
// unless a test supplies its own.
func stampConnectorToken(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+connectorToken)
	return nil
}

// githubConnectorRoutes returns the compiled github Connector's path and its
// declared Route table bound to host and to repo, skipping the test when no
// Connector was built.
func githubConnectorRoutes(t *testing.T, host, repo string) (string, []connectorhost.Route) {
	t.Helper()
	path := os.Getenv(connectorWasmEnv)
	if path == "" {
		t.Skipf("%s unset: no compiled github Connector to test; connectors/github's connector-github-conformance check runs it", connectorWasmEnv)
	}
	var table []connectorhost.Route
	if err := json.Unmarshal([]byte(os.Getenv(connectorRoutesEnv)), &table); err != nil {
		t.Fatalf("%s: %v", connectorRoutesEnv, err)
	}
	var declared []connectorhost.Route
	for _, r := range table {
		if r.Host != "api.github.com" {
			t.Fatalf("route %s %s names host %q, want api.github.com", r.Method, r.Path, r.Host)
		}
		r.Host = host
		declared = append(declared, r)
	}
	return path, connectortracker.Routes(declared, repo)
}

// loadGithubConnectorAs is loadGithubConnector with the credential authorize
// stamps on each request.
func loadGithubConnectorAs(t *testing.T, host, repo string, client *http.Client, audit io.Writer, authorize func(*http.Request) error) (*connectorhost.Connector, []connectorhost.Route) {
	t.Helper()
	path, routes := githubConnectorRoutes(t, host, repo)
	wasm, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := connectorhost.LoadNetwork(context.Background(), wasm, connectorhost.Network{
		Name:          "github",
		Routes:        routes,
		Authorize:     authorize,
		Client:        client,
		PublicForTest: connectorhost.LoopbackForTest,
		Audit:         connectorhost.NewAuditLog(audit),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	// The guest speaks the 0.4 forge write surface; its version
	// comes from the ldflag in connectors/github/package.nix, not the SDK default.
	if !strings.HasPrefix(conn.ProtocolVersion, "0.4.") {
		t.Fatalf("handshake protocol version = %q, want 0.4.x (the protocolVersion ldflag in connectors/github/package.nix)", conn.ProtocolVersion)
	}
	return conn, routes
}

// composeForge composes the Code Forge over conn for the repository target
// names.
func composeForge(conn *connectorhost.Connector, api, targetRepo string) (forge.CodeForge, forge.Capabilities, error) {
	return connectorforge.Compose(conn, connectorforge.Target{API: api, Repo: targetRepo}, connectorforge.Git{
		WebBase:    api,
		Base:       "main",
		Credential: gitexec.Credential{Username: "bot", Password: gitSecret},
		Plumbing: func(u string, cred gitexec.Credential) forge.CodeForge {
			return git.NewGitClient(u, "main", "Test Bot", "bot@example.com", git.WithCredential(cred))
		},
		Clock: retry.Clock{Now: time.Now, Sleep: func(time.Duration) {}},
	})
}

// newComposedHarness loads the Connector and composes the Code Forge over it.
func newComposedHarness(t *testing.T) *connectorHarness {
	return newHarnessFor(t, connectorRepo)
}

// newHarnessFor is newComposedHarness with the composed forge's Target naming
// targetRepo while the Route table stays pinned to connectorRepo: the hostile
// fixture for a Connector that reaches outside its declared repository.
func newHarnessFor(t *testing.T, targetRepo string) *connectorHarness {
	return newHarnessWith(t, targetRepo, connectortracker.Lifecycle{Labels: testLabels}, nil)
}

// newHarnessWith is newHarnessFor with the tracker's lifecycle and the
// credential the Connector's requests carry (nil means stampConnectorToken).
func newHarnessWith(t *testing.T, targetRepo string, lc connectortracker.Lifecycle, authorize func(*http.Request) error) *connectorHarness {
	t.Helper()
	if authorize == nil {
		authorize = stampConnectorToken
	}
	b := newRESTBackend(t)
	h := &connectorHarness{t: t, backend: b, audit: &bytes.Buffer{}}
	conn, routes := loadGithubConnectorAs(t, b.host, connectorRepo, b.Client(), h.audit, authorize)
	h.conn, h.routes = conn, routes
	var err error
	if lc.IssueURL == "" {
		lc.IssueURL = issueURL(b.host)
	}
	h.routedTracker = func(route forge.Route) (forge.IssueTracker, error) {
		lc := lc
		lc.Route = route
		return connectortracker.New(conn, lc, connectortracker.Target{API: b.URL, Repo: connectorRepo}, retry.NoSleepClock())
	}
	h.tr, err = h.routedTracker(lc.Route)
	if err != nil {
		t.Fatal(err)
	}
	h.cf, h.caps, err = composeForge(conn, b.URL, targetRepo)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *connectorHarness) Tracker() forge.IssueTracker { return h.tr }

// RoutedTracker leaves h.tr unrouted for the cases after Route.
func (h *connectorHarness) RoutedTracker(t *testing.T, route forge.Route) forge.IssueTracker {
	t.Helper()
	tr, err := h.routedTracker(route)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func (h *connectorHarness) Forge() forge.PRForge       { return h.caps.PRForge }
func (h *connectorHarness) CodeForge() forge.CodeForge { return h.cf }

func (h *connectorHarness) BranchPrefix() string { return "agent/issue-" }

func (h *connectorHarness) mutatePR(num string, f func(*restPR)) {
	n, _ := strconv.Atoi(num)
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	p := h.backend.prs[n]
	if p == nil {
		p = &restPR{num: n, branch: "agent/issue-" + num, base: "main"}
		h.backend.prs[n] = p
	}
	f(p)
}

func (h *connectorHarness) SeedOpenPR(num string) string {
	h.mutatePR(num, func(*restPR) {})
	return h.backend.prURL(atoi(num))
}

func (h *connectorHarness) SeedDraftPR(num string) string {
	h.mutatePR(num, func(p *restPR) { p.draft = true })
	return h.backend.prURL(atoi(num))
}

func (h *connectorHarness) IsDraft(url string) bool {
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	return h.backend.prs[atoi(prNum(url))].draft
}

func (h *connectorHarness) SeedCheckStates(url string, states []forge.RollupState) {
	h.mutatePR(prNum(url), func(p *restPR) {
		for _, s := range states {
			p.rollups = append(p.rollups, string(s))
		}
	})
}

func (h *connectorHarness) SeedFailingCheck(url, name, conclusion, summary string) {
	h.mutatePR(prNum(url), func(p *restPR) {
		p.contexts = append(p.contexts, scriptedContext{TypeName: "CheckRun", Name: name, Conclusion: conclusion, Summary: summary})
	})
}

func (h *connectorHarness) SeedFailingCheckLog(url, check, log string) {
	h.SeedJobLogFailure(url, check, "7001", log)
}

func (h *connectorHarness) SeedPRFiles(url string, files []string) {
	h.mutatePR(prNum(url), func(p *restPR) { p.files = append([]string(nil), files...) })
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func (h *connectorHarness) mutate(num string, f func(*restIssue)) {
	n, _ := strconv.Atoi(num)
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	i := h.backend.issues[n]
	if i == nil {
		i = &restIssue{num: n}
		h.backend.issues[n] = i
	}
	f(i)
	h.backend.clock++
	i.updated = h.backend.clock
}

func (h *connectorHarness) SeedIssue(iss forge.Issue) {
	h.mutate(iss.Number, func(i *restIssue) {
		i.title, i.body, i.labels = iss.Title, iss.Body, append([]string(nil), iss.Labels...)
		i.closed = iss.State == forge.IssueClosed
	})
}

func (h *connectorHarness) SeedState(num string, state forge.DispatchState) {
	h.mutate(num, func(i *restIssue) { i.labels = append(i.labels, testLabels.Label(state)) })
}

func (h *connectorHarness) SeedNativeDeps(num string, ids []string) {
	h.mutate(num, func(i *restIssue) { i.blockedBy = ids })
}

func (h *connectorHarness) FailNativeDeps(num string) {
	h.mutate(num, func(i *restIssue) { i.failNative = true })
}

func (h *connectorHarness) IsolatesNativeFailure() {}

func (h *connectorHarness) IsPriorityCapable() {}

// IsListedBodyCapable: the Connector listing keeps each issue body.
func (h *connectorHarness) IsListedBodyCapable() {}

func (h *connectorHarness) auditEntries(t *testing.T) []connectorhost.AuditEntry {
	t.Helper()
	var out []connectorhost.AuditEntry
	for _, l := range strings.Split(strings.TrimSpace(h.audit.String()), "\n") {
		if l == "" {
			continue
		}
		var e connectorhost.AuditEntry
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("audit line %q: %v", l, err)
		}
		out = append(out, e)
	}
	return out
}

var (
	_ forgetest.StateSeeder        = (*connectorHarness)(nil)
	_ forgetest.RouteCapable       = (*connectorHarness)(nil)
	_ forgetest.CommentCapable     = (*connectorHarness)(nil)
	_ forgetest.PRForgeReadHarness = (*connectorHarness)(nil)
	_ forgetest.PullRequestCapable = (*connectorHarness)(nil)
)

// TestConnector_Contracts runs the shared contracts against the compiled
// Connector: the tracker and PR reads (through the PRForge), and
// the whole Code Forge composed from the Connector. A route no request in either
// run used is broader than the Connector needs, so coverage is judged over both.
func TestConnector_Contracts(t *testing.T) {
	var cov routeCoverage
	t.Run("Reads", func(t *testing.T) {
		h := newComposedHarness(t)
		t.Run("Tracker", func(t *testing.T) { forgetest.RunTrackerReadContract(t, h) })
		t.Run("PRForge", func(t *testing.T) { forgetest.RunPRForgeReadContract(t, h) })
		t.Run("JobLogExcerpt", func(t *testing.T) { testJobLogExcerpt(t, h) })
		t.Run("BlocksAndSearch", func(t *testing.T) { testBlocksAndSearch(t, h) })
		t.Run("LabeledScan", func(t *testing.T) { testLabeledScan(t, h) })

		// The Connector reads comments over GraphQL, which reports minimized
		// state, so it attests them and the Comments case runs against it.
		if _, ok := forge.As[forge.CommentLister](h.tr); !ok {
			t.Error("Connector tracker does not serve comments: it must advertise tracker.comments")
		}
		cov.record(t, h)
	})
	t.Run("ComposedForge", func(t *testing.T) {
		h := newComposedHarness(t)
		t.Run("Capabilities", func(t *testing.T) { testComposedCapabilities(t, h) })
		t.Run("PRForgeContract", func(t *testing.T) { forgetest.RunPRForgeContract(t, composedPRHarness{h}) })
		for _, c := range []struct {
			name string
			run  func(*testing.T, *connectorHarness)
		}{
			{"MergeLandsHead", testMergeLandsHead},
			{"MergeableTracksReality", testMergeableTracksReality},
			{"MergeRefusesDraft", testMergeRefusesDraft},
			{"HeadCommitSHA", testHeadCommitSHA},
			{"CreateDraftPRAdopts", testCreateDraftPRAdopts},
			{"ListPRFiles", testListPRFiles},
			{"CommentPR", testCommentPR},
			{"BranchLifecycle", testBranchLifecycle},
			{"BranchProtection", testBranchProtection},
			{"Probe", testProbe},
			{"TokenGrant", testTokenGrant},
			{"BaseMovedOn", testBaseMovedOn},
			{"MergeTransientAndPermanent", testMergeTransientAndPermanent},
			{"RerunFailedCI", testRerunFailedCI},
			{"ReplyToThread", testReplyToThread},
			{"SecurityAlerts", testSecurityAlerts},
		} {
			t.Run(c.name, func(t *testing.T) { c.run(t, h) })
		}
		cov.record(t, h)
	})
	t.Run("CodeForgeContract", func(t *testing.T) {
		h := newComposedHarness(t)
		forgetest.RunCodeForgeContract(t, composedCodeForgeHarness{connectorHarness: h})
		cov.record(t, h)
	})
	t.Run("HostMediationContract", func(t *testing.T) {
		h := newComposedHostMediationHarness(t)
		forgetest.RunHostMediationContract(t, h)
		cov.record(t, h.connectorHarness)
	})
	t.Run("TrackerWrites", func(t *testing.T) {
		w := newTrackerWriteHarness(t)
		testTrackerWrites(t, w)
		cov.record(t, w.h)
	})
	// testLabels maps every state, so the cases needing one left unmapped run over other families.
	t.Run("TrackerLabelFamilyContracts", func(t *testing.T) {
		run := func(contract func(*testing.T, forgetest.Harness), lc connectortracker.Lifecycle) func(*testing.T) {
			return func(t *testing.T) {
				w := trackerWriteHarness{newHarnessWith(t, connectorRepo, lc, nil)}
				contract(t, w)
				cov.record(t, w.h)
			}
		}
		t.Run("ResearchFamily", run(forgetest.RunTrackerVerdictContract, connectortracker.Lifecycle{
			Labels: forge.ResearchDispatchLabels(), VerdictLabels: forge.ResearchVerdictLabels()}))
		t.Run("NoInProgressLabel", run(forgetest.RunTrackerUnmappedClaimContract, connectortracker.Lifecycle{
			Labels: forge.DispatchLabels{Dispatchable: testLabels.Dispatchable}}))
	})
	t.Run("HostPostedComment", func(t *testing.T) {
		w := newTrackerWriteHarness(t)
		forgetest.RunHostPostedCommentContract(t, w)
		cov.record(t, w.h)
	})
	t.Run("IssueFiler", func(t *testing.T) {
		w := newTrackerWriteHarness(t)
		forgetest.RunIssueFilerContract(t, w)
		cov.record(t, w.h)
	})
	cov.assertUsed(t)
}

// A limit the tracker answers on the wire reaches the caller as a
// forge.RateLimitError carrying the tracker's reset, whatever class the
// Connector gave the response: the host reads the response itself, and only
// the host knows the reset.
func TestConnector_RateLimitedResponseCarriesTheReset(t *testing.T) {
	epoch := time.Now().Add(600 * time.Second).Unix()
	cases := []struct {
		name      string
		status    int
		headers   map[string]string
		wantLimit bool
		// wantReset is when the limit lifts, within slack of it: Retry-After is
		// relative to the host's clock, not the test's.
		wantReset time.Time
		slack     time.Duration
	}{
		{"403 primary limit names an epoch reset", http.StatusForbidden, map[string]string{
			"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(epoch, 10),
		}, true, time.Unix(epoch, 0), 0},
		{"429 names a Retry-After", http.StatusTooManyRequests, map[string]string{
			"Retry-After": "120",
		}, true, time.Now().Add(120 * time.Second), 10 * time.Second},
		{"plain 403 is not a rate limit", http.StatusForbidden, nil, false, time.Time{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newComposedHarness(t)
			h.backend.mu.Lock()
			h.backend.canned = func(w http.ResponseWriter) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
			}
			h.backend.mu.Unlock()

			_, err := h.tr.ListIssues(forge.Dispatchable)
			if err == nil {
				t.Fatal("ListIssues succeeded against a refused backend")
			}
			if got := errors.Is(err, forge.ErrRateLimit); got != tc.wantLimit {
				t.Fatalf("errors.Is(err, ErrRateLimit) = %v, want %v: %v", got, tc.wantLimit, err)
			}
			if !tc.wantLimit {
				return
			}
			var rl *forge.RateLimitError
			if !errors.As(err, &rl) {
				t.Fatalf("err = %v, want a *forge.RateLimitError", err)
			}
			if d := rl.Reset.Sub(tc.wantReset); d < -tc.slack || d > tc.slack {
				t.Errorf("Reset = %v, want %v within %v", rl.Reset, tc.wantReset, tc.slack)
			}
		})
	}
}

func TestConnector_ListIssuesOmitsPullRequests(t *testing.T) {
	h := newComposedHarness(t)
	h.SeedIssue(forge.Issue{Number: "11", Title: "issue"})
	h.SeedState("11", forge.Dispatchable)
	h.SeedIssue(forge.Issue{Number: "12", Title: "pull request"})
	h.SeedState("12", forge.Dispatchable)
	h.mutate("12", func(i *restIssue) { i.pull = true })

	got, err := h.tr.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Number != "11" {
		t.Errorf("ListIssues = %+v, want only issue 11", got)
	}
}

// SeedJobLogFailure scripts a failing GitHub Actions job on the PR: a CheckRun
// whose detailsUrl names the job, and the job's log.
func (h *connectorHarness) SeedJobLogFailure(url, name, jobID, log string) {
	h.mutatePR(prNum(url), func(p *restPR) {
		p.contexts = append(p.contexts, scriptedContext{
			TypeName: "CheckRun", Name: name, Conclusion: "FAILURE", Summary: "exit status 1",
			DetailsURL: h.backend.web + "/actions/runs/900/job/" + jobID,
		})
	})
	h.backend.mu.Lock()
	defer h.backend.mu.Unlock()
	h.backend.jobLogs[jobID] = log
}

// A failing job's log reaches the fix pass's detail as a capped tail, fetched
// by the Connector through the log Route's one redirect hop.
func testJobLogExcerpt(t *testing.T, h *connectorHarness) {
	url := h.SeedOpenPR("302")
	log := "FIRST-LINE-MARKER\n" + strings.Repeat("padding line of test output\n", 400) + "--- FAIL: TestX\nLAST-LINE-MARKER\n"
	h.SeedJobLogFailure(url, "unit", "12345", log)

	got, err := h.Forge().FailureDetail(url)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"unit: FAILURE\nexit status 1\n", "--- FAIL: TestX\nLAST-LINE-MARKER", `[log excerpt for "unit" trimmed`} {
		if !strings.Contains(got, want) {
			t.Errorf("FailureDetail lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "FIRST-LINE-MARKER") {
		t.Errorf("FailureDetail kept the head of a log over the excerpt cap:\n%s", got)
	}

	var redirected bool
	for _, e := range h.auditEntries(t) {
		if strings.HasSuffix(e.Path, "/actions/jobs/12345/logs") {
			redirected = e.Decision == connectorhost.DecisionSent && e.RedirectHost != ""
		}
	}
	if !redirected {
		t.Errorf("audit lacks a sent log read with a followed redirect:\n%s", h.audit)
	}
}

var (
	searchLabelRE = regexp.MustCompile(`label:"([^"]*)"`)
	searchGroupRE = regexp.MustCompile(`\((".*")\) in:title,body$`)
)

// search answers the Connector's issue search: it checks the repo-scoped query
// shape and matches any quoted term of the OR group against title and body.
func (b *restBackend) search(w http.ResponseWriter, r *http.Request, reject func(string)) {
	q := r.URL.Query()
	text := q.Get("q")
	group := searchGroupRE.FindStringSubmatch(text)
	if r.Method != http.MethodGet || q.Get("advanced_search") != "true" || group == nil ||
		!strings.HasPrefix(text, "repo:"+connectorRepo+" is:issue state:open ") {
		reject("not a repo-scoped open issue search with an advanced-search term group")
		return
	}
	label := ""
	if m := searchLabelRE.FindStringSubmatch(text); m != nil {
		label = m[1]
	}
	var nums []int
	for n := range b.issues {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var out []any
	for _, n := range nums {
		i := b.issues[n]
		hit := !i.pull && (label == "" || hasLabel(i.labels, label))
		matched := false
		for _, term := range strings.Split(group[1], `" OR "`) {
			term = strings.Trim(term, `"`)
			matched = matched || strings.Contains(strings.ToLower(i.title+" "+i.body), strings.ToLower(term))
		}
		if hit && matched {
			out = append(out, wireIssue(i))
		}
	}
	writeJSON(w, map[string]any{"items": page(q, out)})
}

// SeedPullRequest scripts pull request num in state. GitHub numbers issues and
// pull requests together, so the number also reads under /issues, marked as a
// pull request, and the Connector's Issue read refuses it.
func (h *connectorHarness) SeedPullRequest(num string, state forge.PRState) {
	h.mutate(num, func(i *restIssue) { i.title, i.pull = "pull "+num, true })
	h.mutatePR(num, func(p *restPR) {
		p.merged = state == forge.PRMerged
		p.closed = state == forge.PRClosed
	})
}

func (h *connectorHarness) SeedBlocks(num string, ids []string) {
	h.mutate(num, func(i *restIssue) { i.blocks = ids })
}

func (h *connectorHarness) SeedParent(child, parent string) {
	h.mutate(child, func(i *restIssue) { i.parent = parent })
}

// testBlocksAndSearch drives the Connector's blocks and issue-search reads
// through the launcher's tracker view; the search route has no other user.
func testBlocksAndSearch(t *testing.T, h *connectorHarness) {
	h.SeedIssue(forge.Issue{Number: "810", Title: "flaky unit test", Labels: []string{"agent-review-finding"}})
	h.SeedIssue(forge.Issue{Number: "811", Title: "other", Body: "mentions the flaky one"})
	h.SeedBlocks("810", []string{"811"})

	bl, ok := forge.As[forge.BlockersLister](h.tr)
	if !ok {
		t.Fatal("Connector tracker does not serve BlocksOf")
	}
	if got, err := bl.BlocksOf("810"); err != nil || len(got) != 1 || got[0].ID != "811" {
		t.Errorf("BlocksOf = %v, %v; want [811]", got, err)
	}
	s, ok := forge.As[forge.IssueSearcher](h.tr)
	if !ok {
		t.Fatal("Connector tracker does not serve SearchIssues")
	}
	// The scripted backend answers with every issue it holds, the contract's
	// seeds included, so only the two seeded here are asserted present.
	got, err := s.SearchIssues("flaky", forge.IssueOpen, "", 10)
	var seen []string
	for _, iss := range got {
		seen = append(seen, iss.Number)
	}
	if err != nil || !slices.Contains(seen, "810") || !slices.Contains(seen, "811") {
		t.Errorf("SearchIssues(flaky) = %v, %v; want 810 and 811", got, err)
	}
	got, err = s.SearchIssues("flaky", forge.IssueOpen, "agent-review-finding", 10)
	if err != nil || len(got) != 1 || got[0].Number != "810" {
		t.Errorf("SearchIssues(flaky, label) = %v, %v; want 810", got, err)
	}
}

// SeedClosed seeds a closed issue carrying labels, closed at closedAt.
func (h *connectorHarness) SeedClosed(num, title string, labels []string, closedAt string, notPlanned bool) {
	h.SeedIssue(forge.Issue{Number: num, Title: title, Body: "body " + num, Labels: labels})
	h.mutate(num, func(i *restIssue) { i.closed, i.closedAt, i.notPlanned = true, closedAt, notPlanned })
}

// testLabeledScan drives the dedup scan's open-or-closed labeled read through
// the launcher's tracker view.
func testLabeledScan(t *testing.T, h *connectorHarness) {
	const label = "agent-scan-finding"
	h.SeedIssue(forge.Issue{Number: "820", Title: "open one", Body: "body 820", Labels: []string{label}})
	h.SeedClosed("821", "closed old", []string{label}, "2026-01-01T00:00:00Z", false)
	h.SeedClosed("822", "closed np", []string{label, "x"}, "2026-02-03T04:05:06Z", true)
	h.SeedClosed("823", "closed other label", []string{"x"}, "2026-02-03T04:05:06Z", true)

	l, ok := forge.As[forge.LabeledBacklogLister](h.tr)
	if !ok {
		t.Fatal("Connector tracker does not serve ListIssuesWithLabels")
	}
	closed, err := l.ListIssuesWithLabels(forge.IssueClosed, []string{label})
	if err != nil || len(closed) != 2 || closed[0].Number != "822" || closed[1].Number != "821" {
		t.Fatalf("closed = %v, %v; want 822 then 821, newest first", closed, err)
	}
	if !closed[0].ClosedNotPlanned || !closed[0].ClosedAt.Equal(time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)) || closed[0].Body != "body 822" {
		t.Errorf("issue 822 = %+v; want ClosedAt, ClosedNotPlanned and Body", closed[0])
	}
	if closed[1].ClosedNotPlanned {
		t.Errorf("issue 821 = %+v; want a completed close", closed[1])
	}
	open, err := l.ListIssuesWithLabels(forge.IssueOpen, []string{label})
	if err != nil || len(open) != 1 || open[0].Number != "820" {
		t.Errorf("open = %v, %v; want 820", open, err)
	}
}

// commentPageSize is smaller than the 100 the Connector asks for, so the
// contract's thread spans pages and proves the cursor is followed.
const commentPageSize = 2

// commentsQuery serves one page of an issue's thread. The cursor is the index
// of the next comment.
func (b *restBackend) commentsQuery(w http.ResponseWriter, repo string, num int, after string, reject func(string)) {
	i := b.issues[num]
	if repo != connectorRepo || i == nil {
		writeJSON(w, map[string]any{"data": map[string]any{"repository": map[string]any{"issue": nil}}})
		return
	}
	from := 0
	if after != "" {
		n, err := strconv.Atoi(after)
		if err != nil {
			reject("undecodable comments cursor " + after)
			return
		}
		from = n
	}
	to := min(from+commentPageSize, len(i.thread))
	nodes := []any{}
	for _, c := range i.thread[min(from, to):to] {
		var reason any
		if c.MinimizedReason != "" {
			reason = c.MinimizedReason
		}
		nodes = append(nodes, map[string]any{
			"author": map[string]any{"login": c.Author}, "createdAt": c.CreatedAt, "body": c.Body,
			"isMinimized": c.Minimized, "minimizedReason": reason, "authorAssociation": c.Association,
		})
	}
	writeJSON(w, map[string]any{"data": map[string]any{"repository": map[string]any{"issue": map[string]any{
		"comments": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": to < len(i.thread), "endCursor": strconv.Itoa(to)},
			"nodes":    nodes,
		},
	}}}})
}

func (h *connectorHarness) SeedComments(num string, comments []forge.Comment) {
	h.mutate(num, func(i *restIssue) { i.thread = slices.Clone(comments) })
}

// serveGitOverHTTPS serves the bare repo's git from the backend's own TLS server
// at the exact clone URL, gated on core's credential, and drops the insteadOf
// rewrite. Core's git then authenticates the way it does against a real forge,
// so a credential scoped to any URL but the one git uses fails.
func (b *restBackend) serveGitOverHTTPS(t *testing.T) *gitexectest.AuthHandler {
	t.Helper()
	h := gitexectest.ServeTLS(t, b.Server, connectorRepo+".git", b.repo.Bare, "x-access-token", connectorToken)
	b.mu.Lock()
	b.gitHandler = h
	b.mu.Unlock()
	t.Setenv("GIT_CONFIG_COUNT", "0")
	return h
}

// SeedNeverStartedCheck scripts a GitHub Actions job cancelled before it ran a
// step: a CANCELLED CheckRun with zero steps and an Actions job detailsUrl.
func (h *connectorHarness) SeedNeverStartedCheck(url, name, jobID string) {
	h.mutatePR(prNum(url), func(p *restPR) {
		p.contexts = append(p.contexts, scriptedContext{
			TypeName: "CheckRun", Name: name, Conclusion: "CANCELLED", Steps: &scriptedSteps{},
			DetailsURL: h.backend.web + "/actions/runs/900/job/" + jobID,
		})
	})
}

// connectorGaps are the contract cases the scripted backend cannot host. The
// backend records any read or write of an unknown issue as a request outside
// the Connector's declared work, which fails the run though the Connector
// answers correctly; it also serves no removed-label timeline, no reverse links
// and no search filtering. A search limit below 1 is refused by the Connector
// before any request, so it is not a gap.
var connectorGaps = map[string]string{
	"Route/MatchesRouteMissingIssue":               unknownIssueRead,
	"DepsOf/MissingIssue":                          unknownIssueRead,
	"AddLabels/UnknownIssue":                       unknownIssueWrite,
	"TransitionMissingIssue":                       unknownIssueWrite,
	"CompleteVerdictMissingIssue":                  unknownIssueRead,
	"BlocksOf/ReverseOfNativeDeps":                 "the scripted backend holds only forward dependency edges (SeedNativeDeps), so the reverse read finds none; testBlocksAndSearch seeds reverse links",
	"PriorClaimState/ReclaimedComplete":            noRemovedLabels,
	"PriorClaimState/ReclaimedFailed":              noRemovedLabels,
	"SearchIssues/OpenMatchesAnyTermInTitleOrBody": ignoresSearch,
	"SearchIssues/CaseInsensitive":                 ignoresSearch,
	"SearchIssues/Closed":                          ignoresSearch,
	"SearchIssues/Label":                           ignoresSearch,
	"SearchIssues/Limit":                           ignoresSearch,
}

const (
	unknownIssueRead  = "the scripted backend flags a read of an unknown issue as outside the Connector's declared work"
	unknownIssueWrite = "the scripted backend flags a label write to an unknown issue as outside the Connector's declared work"
	noRemovedLabels   = "the scripted backend records no removed labels, so a claim leaves no timeline to read back"
	ignoresSearch     = "the scripted backend filters a search by term and label but serves open-state searches only, and its seeded issues are always open; testBlocksAndSearch covers the route"
)

func (h *connectorHarness) KnownGaps() map[string]string { return connectorGaps }

// serveAlerts serves the scripted Dependabot alerts, cursor-paged as GitHub
// does: the next page's `after` rides the Link header, and `page` is not read.
func (b *restBackend) serveAlerts(w http.ResponseWriter, r *http.Request) {
	if b.alertsRefusal != "" {
		writeJSONStatus(w, http.StatusForbidden, map[string]string{"message": b.alertsRefusal})
		return
	}
	lo := 0
	if after := r.URL.Query().Get("after"); after != "" {
		lo, _ = strconv.Atoi(after)
	}
	hi := len(b.alerts)
	if b.alertsPerPage > 0 {
		hi = min(lo+b.alertsPerPage, hi)
	}
	if hi < len(b.alerts) {
		w.Header().Set("Link", fmt.Sprintf(`<%s%s?state=open&per_page=100&after=%d>; rel="next"`, b.URL, r.URL.Path, hi))
	}
	writeJSON(w, append([]any{}, b.alerts[lo:hi]...))
}
