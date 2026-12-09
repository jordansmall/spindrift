//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/seamtest"
	"spindrift.dev/launcher/internal/signalwire"
)

// boxEnvFile is the suffix of the file the podman fake records a Box run's
// named environment keys into, per runtime.
const boxEnvFile = "box-env.jsonl"

// reviewPRFake counts the GraphQL requests that read a PR's review
// threads, so a knob-off run can prove it made none.
type reviewPRFake struct {
	reads atomic.Int32

	mu sync.Mutex
	// replies are the thread-reply mutations' variables, in arrival order;
	// graphql holds every GraphQL document posted, for the no-resolve proof.
	// prComments are the bodies posted to the PR's conversation.
	replies    []threadReplyPost
	graphql    []string
	prComments []string
}

type threadReplyPost struct{ Thread, Body string }

// serveReviewPR makes g answer the agent PR lookup for issue #7's branch with
// an open PR, every GraphQL review-thread read with threads and every review
// read with reviews.
func (g *fakeGithub) serveReviewPR(t *testing.T, branch string, threads, reviews []map[string]any) *reviewPRFake {
	t.Helper()
	fake := &reviewPRFake{}
	pr := map[string]any{
		"number": 9, "html_url": smokePR, "state": "open",
		"head": map[string]any{"ref": branch, "sha": "abc"},
		"base": map[string]any{"ref": "main"},
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.override = func(r *http.Request, body []byte) (any, bool) {
		switch {
		// The head read at dispatch: forge.pr GETs the single PR.
		case r.Method == http.MethodGet && r.URL.Path == "/repos/"+smokeRepo+"/pulls/9":
			return pr, true
		case r.Method == http.MethodGet && r.URL.Path == "/repos/"+smokeRepo+"/pulls":
			return []any{pr}, true
		// Only PR #9's conversation: issue #7's comments keep the default handler.
		case r.Method == http.MethodPost && r.URL.Path == "/repos/"+smokeRepo+"/issues/9/comments":
			var in struct {
				Body string `json:"body"`
			}
			if err := json.Unmarshal(body, &in); err != nil {
				t.Errorf("fake github: PR comment body %q: %v", body, err)
				return nil, false
			}
			fake.mu.Lock()
			fake.prComments = append(fake.prComments, in.Body)
			fake.mu.Unlock()
			return map[string]any{"id": 1, "body": in.Body}, true
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var in struct {
				Query     string `json:"query"`
				Variables struct {
					Thread string `json:"thread"`
					Body   string `json:"body"`
				} `json:"variables"`
			}
			if err := json.Unmarshal(body, &in); err != nil {
				t.Errorf("fake github: graphql body %q: %v", body, err)
				return nil, false
			}
			fake.mu.Lock()
			fake.graphql = append(fake.graphql, in.Query)
			isReply := strings.Contains(in.Query, "addPullRequestReviewThreadReply")
			if isReply {
				fake.replies = append(fake.replies, threadReplyPost{in.Variables.Thread, in.Variables.Body})
			}
			fake.mu.Unlock()
			if isReply {
				return map[string]any{"data": map[string]any{"addPullRequestReviewThreadReply": map[string]any{
					"comment": map[string]string{"id": "C"},
				}}}, true
			}
			// The reviews read rides the same graphql POST as the thread read.
			if strings.Contains(in.Query, "reviews(") {
				return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
					"reviews": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
						"nodes":    reviews,
					},
				}}}}, true
			}
			if !strings.Contains(in.Query, "reviewThreads(") {
				return nil, false
			}
			fake.reads.Add(1)
			return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
				"reviewThreads": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
					"nodes":    threads,
				},
			}}}}, true
		}
		return nil, false
	}
	return fake
}

func reviewThread(id, path string, line, originalLine any, resolved, outdated bool, body, hunk string) map[string]any {
	return map[string]any{
		"id": id, "path": path, "line": line, "originalLine": originalLine,
		"isResolved": resolved, "isOutdated": outdated,
		"comments": map[string]any{"nodes": []map[string]any{{
			"author": map[string]string{"login": "reviewer"}, "createdAt": "2026-01-02T03:04:05Z",
			"body": body, "isMinimized": false, "minimizedReason": nil,
			"authorAssociation": "MEMBER", "diffHunk": hunk,
		}}},
	}
}

func review(id, state, body, submittedAt, commit string) map[string]any {
	return map[string]any{
		"id": id, "author": map[string]string{"login": "reviewer"}, "state": state,
		"body": body, "submittedAt": submittedAt, "commit": map[string]string{"oid": commit},
	}
}

// TestSeamPRReviewFeedback dispatches issue #7 with an open agent PR holding an
// open, a resolved, an outdated and an awaiting-reviewer review thread, plus a
// fresh, a stale, a dismissed and an empty-bodied review. With
// PR_REVIEW_FEEDBACK on, the Box's environment carries the unresolved threads
// (the outdated one with its original hunk, the awaiting one labelled) and the
// fresh and stale summaries, tagged by the PR head; off, the backend sees no
// review read.
func TestSeamPRReviewFeedback(t *testing.T) {
	t.Parallel()
	const hunk = "@@ -1,2 +1,2 @@\n-old line\n+new line"
	for _, tc := range []struct {
		name string
		on   bool
	}{{"knob-on", true}, {"knob-off", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			settings := map[string]string{}
			if tc.on {
				settings["PR_REVIEW_FEEDBACK"] = "true"
			}
			rig := newSandboxRig(t, "podman", sandboxRigOpts{
				mode: sandboxTracker, githubForge: true, issues: []int{7}, settings: settings,
				runs:       []seamtest.PodmanRun{{Outcome: seamOutcome("ready")}},
				boxEnvKeys: []string{"PR_REVIEW_TEXT"},
			})
			reads := rig.backend.serveReviewPR(t, forge.AgentBranchName("agent", "7"), []map[string]any{
				reviewThread("T1", "open.go", 12, 12, false, false, "open-thread-body", "@@ open hunk"),
				reviewThread("T2", "resolved.go", 5, 5, true, false, "resolved-thread-body", "@@ resolved hunk"),
				reviewThread("T3", "outdated.go", nil, 30, false, true, "outdated-thread-body", hunk),
				reviewThread("T4", "awaiting.go", 8, 8, false, false, "we replied last\n\n"+forge.ThreadReplyMarker, "@@ awaiting hunk"),
			}, []map[string]any{
				review("R1", "CHANGES_REQUESTED", "fresh-summary-body", "2026-01-03T00:00:00Z", "abc"),
				review("R2", "COMMENTED", "stale-summary-body", "2026-01-01T00:00:00Z", "oldsha"),
				review("R3", "DISMISSED", "dismissed-summary-body", "2026-01-01T12:00:00Z", "abc"),
				review("R4", "APPROVED", "", "2026-01-04T00:00:00Z", "abc"),
			})
			p := seamtest.Start(t, rig.cmd)
			res := p.Wait(t)
			out := res.Stdout + res.Stderr
			recs := seamtest.ReadRecord(t, filepath.Join(rig.recDir, "podman.jsonl"))
			if _, boxes := countRuns("podman", recs); boxes != 1 {
				t.Fatalf("%d Box runs, want 1\noutput:\n%s\nbackend requests:\n%s", boxes, out, rig.backend.requests())
			}
			got := boxEnvText(t, filepath.Join(rig.recDir, "podman-"+boxEnvFile))
			if !tc.on {
				if got != "" {
					t.Errorf("knob off: Box env carries PR_REVIEW_TEXT %q", got)
				}
				if n := reads.reads.Load(); n != 0 {
					t.Errorf("knob off: %d review-thread reads, want 0\nbackend requests:\n%s", n, rig.backend.requests())
				}
				return
			}
			if n := reads.reads.Load(); n == 0 {
				t.Errorf("knob on: no review-thread read\nbackend requests:\n%s\noutput:\n%s", rig.backend.requests(), out)
			}
			if n := strings.Count(got, "### `"); n != 3 {
				t.Errorf("PR_REVIEW_TEXT has %d threads, want the open, outdated and awaiting ones:\n%s", n, got)
			}
			if n := strings.Count(got, "### Review summary"); n != 2 {
				t.Errorf("PR_REVIEW_TEXT has %d review summaries, want the fresh and stale ones:\n%s", n, got)
			}
			for _, want := range []string{
				"### `open.go:12`\nThread id: `T1`\n", "open-thread-body",
				"### `outdated.go:30` (outdated, original diff hunk below)\nThread id: `T3`\n```diff\n" + hunk + "\n```", "outdated-thread-body",
				"### `awaiting.go:8` (awaiting reviewer: spindrift replied last; context only, no action needed)\nThread id: `T4`\n", "we replied last",
				"### Review summary (fresh: left on the PR's current head)\nReview id: `R1`\nreviewer (CHANGES_REQUESTED, 2026-01-03T00:00:00Z): fresh-summary-body",
				"### Review summary (stale: left on an earlier head)\nReview id: `R2`\nreviewer (COMMENTED, 2026-01-01T00:00:00Z): stale-summary-body",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("PR_REVIEW_TEXT lacks %q:\n%s", want, got)
				}
			}
			for _, banned := range []string{
				"resolved.go", "resolved-thread-body", "dismissed-summary-body", "DISMISSED", "APPROVED",
			} {
				if strings.Contains(got, banned) {
					t.Errorf("PR_REVIEW_TEXT carries a resolved thread, dismissed or empty review (%q):\n%s", banned, got)
				}
			}
		})
	}
}

// boxEnvText is the PR_REVIEW_TEXT of the single Box run recorded in path, ""
// when the run's environment had none.
func boxEnvText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no Box env record: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 {
		t.Fatalf("%d Box env records, want 1:\n%s", len(lines), b)
	}
	var env map[string]string
	if err := json.Unmarshal([]byte(lines[0]), &env); err != nil {
		t.Fatal(err)
	}
	return env["PR_REVIEW_TEXT"]
}

// TestSeamThreadReplies dispatches issue #7 with PR_REVIEW_FEEDBACK on and a
// scripted Box that dispositions an open, an outdated and a no-action thread
// plus a fresh and a stale review summary. Once the branch lands the fake
// github holds exactly one marked reply for the addressed thread (citing the
// pushed branch tip) and one for the declined one, none for the no-action
// thread, and one PR conversation comment answering the fresh summary alone
// (none when its disposition is no-response-needed). When the bundle relay
// fails it holds no reply and no comment. No run resolves a thread.
func TestSeamThreadReplies(t *testing.T) {
	t.Parallel()
	const marker = "<!-- spindrift-thread-reply -->"
	for _, tc := range []struct {
		name     string
		noBundle bool
		// fresh is the Agent's disposition for the fresh summary R1.
		fresh signalwire.ThreadReply
		// want builds the replies from the pushed branch tip, "" when none was pushed.
		want func(tip string) []threadReplyPost
		// wantComment is the PR comment the fresh summary earns from the pushed
		// tip, "" when none.
		wantComment func(tip string) string
	}{
		{"pushed", false,
			signalwire.ThreadReply{Disposition: signalwire.DispositionAddressed, Body: "covered"},
			func(tip string) []threadReplyPost {
				return []threadReplyPost{
					{"T1", "renamed the helper\n\nAddressed in " + tip + ".\n\n" + marker},
					{"T3", "out of scope here\n\n" + marker},
				}
			},
			func(tip string) string {
				return "@reviewer's review summary:\n\n> fresh-summary-body\n\ncovered\n\nAddressed in " + tip + ".\n\n" +
					"---\nspindrift does not read replies to this comment: answer inline on the code, or on issue #7.\n\n" + marker
			}},
		{"summary-no-response", false,
			signalwire.ThreadReply{Disposition: signalwire.DispositionNoResponseNeeded},
			func(tip string) []threadReplyPost {
				return []threadReplyPost{
					{"T1", "renamed the helper\n\nAddressed in " + tip + ".\n\n" + marker},
					{"T3", "out of scope here\n\n" + marker},
				}
			},
			func(string) string { return "" }},
		// A remote-rejected push is covered by the Settle unit test using
		// RelayBundleErr: a real rejection retries for ~35s here.
		{"failed-push", true,
			signalwire.ThreadReply{Disposition: signalwire.DispositionAddressed, Body: "covered"},
			func(string) []threadReplyPost { return nil },
			func(string) string { return "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run := seamtest.PodmanRun{
				Outcome: seamOutcome("ready"),
				ThreadDispositions: []signalwire.ThreadReply{
					{TargetID: "T1", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "renamed the helper"},
					{TargetID: "T3", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined, Body: "out of scope here"},
					{TargetID: "T5", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionNoResponseNeeded},
					{TargetID: "R1", TargetKind: signalwire.TargetSummary, Disposition: tc.fresh.Disposition, Body: tc.fresh.Body},
					// R2 is stale, so Settle never answers it on the PR.
					{TargetID: "R2", TargetKind: signalwire.TargetSummary, Disposition: signalwire.DispositionAddressed, Body: "stale-answer"},
				},
			}
			rig := newSandboxRig(t, "podman", sandboxRigOpts{
				mode: sandboxTracker, githubForge: true, issues: []int{7},
				settings: map[string]string{"PR_REVIEW_FEEDBACK": "true"},
				runs:     []seamtest.PodmanRun{run}, noBundle: tc.noBundle,
			})
			fake := rig.backend.serveReviewPR(t, forge.AgentBranchName("agent", "7"), []map[string]any{
				reviewThread("T1", "open.go", 12, 12, false, false, "open-thread-body", "@@ open hunk"),
				reviewThread("T3", "outdated.go", nil, 30, false, true, "outdated-thread-body", "@@ outdated hunk"),
				reviewThread("T5", "fyi.go", 3, 3, false, false, "fyi-thread-body", "@@ fyi hunk"),
			}, []map[string]any{
				review("R1", "CHANGES_REQUESTED", "fresh-summary-body", "2026-01-03T00:00:00Z", "abc"),
				review("R2", "COMMENTED", "stale-summary-body", "2026-01-02T00:00:00Z", "old"),
			})
			p := seamtest.Start(t, rig.cmd)
			res := p.Wait(t)
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("launcher output:\n%s\nbackend requests:\n%s", res.Stdout+res.Stderr, rig.backend.requests())
				}
			})
			fake.mu.Lock()
			defer fake.mu.Unlock()
			// Only an addressed reply cites a head, so the declined reply is checked
			// for the marker alone. The head must be the tip the relay pushed, which
			// differs from the PR head the forge fixture reports ("abc").
			tip := ""
			if !tc.noBundle {
				tip = forgetest.RevParse(t, rig.bare, "refs/heads/agent/issue-7")
				if tip == "abc" {
					t.Fatalf("pushed tip %q is the fixture PR head, so the check proves nothing", tip)
				}
			}
			if want := tc.want(tip); !slices.Equal(fake.replies, want) {
				t.Errorf("thread replies = %q, want %q", fake.replies, want)
			}
			var wantComments []string
			if c := tc.wantComment(tip); c != "" {
				wantComments = []string{c}
			}
			if !slices.Equal(fake.prComments, wantComments) {
				t.Errorf("PR comments = %q, want %q", fake.prComments, wantComments)
			}
			for _, c := range fake.prComments {
				if strings.Contains(c, "stale-summary-body") || strings.Contains(c, "stale-answer") {
					t.Errorf("PR comment answers the stale summary: %q", c)
				}
			}
			// Core never resolves a Thread: not by mutation, not by any route.
			// Only mutations count, as the thread read itself selects isResolved.
			calls := strings.Split(rig.backend.requests(), "\n")
			for _, doc := range fake.graphql {
				if strings.HasPrefix(doc, "mutation") {
					calls = append(calls, doc)
				}
			}
			for _, call := range calls {
				if strings.Contains(strings.ToLower(call), "resolve") {
					t.Errorf("fake github saw a resolve call: %s", call)
				}
			}
		})
	}
}
