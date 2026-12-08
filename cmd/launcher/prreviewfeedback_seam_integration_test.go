//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/seamtest"
)

// boxEnvFile is the suffix of the file the podman fake records a Box run's
// named environment keys into, per runtime.
const boxEnvFile = "box-env.jsonl"

// reviewPRFake counts the GraphQL requests that read a PR's review
// threads, so a knob-off run can prove it made none.
type reviewPRFake struct {
	reads atomic.Int32
}

// serveReviewPR makes g answer the agent PR lookup for issue #7's branch with
// an open PR and every GraphQL review-thread read with threads.
func (g *fakeGithub) serveReviewPR(t *testing.T, branch string, threads []map[string]any) *reviewPRFake {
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
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var in struct {
				Query string `json:"query"`
			}
			if err := json.Unmarshal(body, &in); err != nil {
				t.Errorf("fake github: graphql body %q: %v", body, err)
				return nil, false
			}
			// The reviews read rides the same graphql POST; no
			// review summaries here yet, so it answers one empty page.
			if strings.Contains(in.Query, "reviews(") {
				return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
					"reviews": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
						"nodes":    []map[string]any{},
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

// TestSeamPRReviewFeedback dispatches issue #7 with an open agent PR holding an
// open, a resolved and an outdated review thread. With PR_REVIEW_FEEDBACK on,
// the Box's environment carries exactly the open and outdated threads, the
// outdated one with its original hunk; off, the backend sees no review read.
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
			if n := strings.Count(got, "### `"); n != 2 {
				t.Errorf("PR_REVIEW_TEXT has %d threads, want the open and outdated ones:\n%s", n, got)
			}
			for _, want := range []string{
				"### `open.go:12`", "open-thread-body",
				"### `outdated.go:30` (outdated, original diff hunk below)", "```diff\n" + hunk + "\n```", "outdated-thread-body",
			} {
				if !strings.Contains(got, want) {
					t.Errorf("PR_REVIEW_TEXT lacks %q:\n%s", want, got)
				}
			}
			for _, banned := range []string{"resolved.go", "resolved-thread-body"} {
				if strings.Contains(got, banned) {
					t.Errorf("PR_REVIEW_TEXT carries the resolved thread (%q):\n%s", banned, got)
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
