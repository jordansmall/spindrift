package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/forge/local"
	"spindrift.dev/launcher/internal/gitexec/gitexectest"
)

const (
	landingToken = "landing-token"
	// declaredRepoPath is the one path core derives from the row's Git remote
	// and the repository slug.
	declaredRepoPath = "/o/r.git/"
)

// landingForge is one TLS host serving both halves of a third-party forge: the
// REST backend its PR Connector talks to, and the bare repository core's git
// pushes to. Git is gated on the same token the Connector's bearer carries.
type landingForge struct {
	*httptest.Server
	bare string
	git  *gitexectest.AuthHandler

	mu     sync.Mutex
	opened int
	merged int
	head   string
	draft  bool
}

func newLandingForge(t *testing.T) *landingForge {
	t.Helper()
	for _, k := range []string{"GIT_AUTHOR", "GIT_COMMITTER"} {
		t.Setenv(k+"_NAME", "Test Bot")
		t.Setenv(k+"_EMAIL", "bot@example.com")
	}
	f := &landingForge{bare: forgetest.NewGitRepoFixture(t, "main").Bare}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	f.git = gitexectest.ServeTLS(t, f.Server, "o/r.git", f.bare, "x-access-token", landingToken)
	return f
}

// useRow installs a forge row named "fixture" over forge-pr.wasm declaring f as
// both its Git remote and its API host.
func (f *landingForge) useRow(t *testing.T) config {
	t.Helper()
	host := strings.TrimPrefix(f.URL, "https://")
	var routes []connectorhost.Route
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete} {
		routes = append(routes, connectorhost.Route{Method: m, Host: host, Path: "/repos/{repo}"})
	}
	c := useForgeRow(t, backendrows.Row{
		Name: "fixture", DisplayName: "Fixture", Module: fixtureModule(t, "forge-pr.wasm"), Axes: []string{"forge"},
		CredentialEnv: "FIXTURE_TOKEN", GitRemote: f.URL, Routes: routes,
	})
	t.Cleanup(backendkit.ConnectorOptionsForTest(backendrows.Options{Client: f.Client(), PublicForTest: connectorhost.LoopbackForTest}))
	t.Setenv("FIXTURE_TOKEN", landingToken)
	t.Chdir(t.TempDir()) // the Connector's audit file lands under the working directory
	return c
}

func (f *landingForge) branchSHA(branch string) string {
	out, err := exec.Command("git", "-C", f.bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Output()
	if err != nil {
		return strings.Repeat("0", 40)
	}
	return strings.TrimSpace(string(out))
}

func (f *landingForge) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/o/") {
		f.git.ServeHTTP(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+landingToken {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	const repo = "/repos/o/r"
	pull := func(code int) {
		state := "open"
		if f.merged > 0 {
			state = "closed"
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"number": 1, "html_url": f.URL + "/o/r/pull/1", "state": state, "merged": f.merged > 0,
			"draft": f.draft, "mergeable": f.merged == 0, "rebaseable": f.merged == 0,
			"head": map[string]string{"ref": f.head, "sha": f.branchSHA(f.head)}, "base": map[string]string{"ref": "main"},
		})
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == repo+"/pulls":
		_, _ = w.Write([]byte("[]"))
	case r.Method == http.MethodPost && r.URL.Path == repo+"/pulls":
		var in struct {
			Head  string
			Draft bool
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.opened++
		f.head, f.draft = in.Head, in.Draft
		pull(http.StatusCreated)
	case r.Method == http.MethodGet && r.URL.Path == repo+"/pulls/1":
		pull(http.StatusOK)
	case r.Method == http.MethodPatch && r.URL.Path == repo+"/pulls/1":
		var in struct{ Draft bool }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.draft = in.Draft
		pull(http.StatusOK)
	case r.Method == http.MethodPost && r.URL.Path == repo+"/pulls/1/merge":
		f.merged++
		if out, err := exec.Command("git", "-C", f.bare, "update-ref", "refs/heads/main", "refs/heads/"+f.head).CombinedOutput(); err != nil {
			http.Error(w, string(out), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

// commitOnWork clones f's repository into a fresh dir and commits one file on
// branch "work", returning the dir.
func (f *landingForge) commitOnWork(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	forgetest.Run(t, "", "clone", f.bare, src)
	forgetest.Run(t, src, "checkout", "-b", "work")
	forgetest.WriteFile(t, filepath.Join(src, "feature.txt"), "feature\n")
	forgetest.Run(t, src, "add", "feature.txt")
	forgetest.Run(t, src, "commit", "-m", "feature")
	return src
}

// A change lands through a third-party forge row: core's git pushes the branch
// to the repository core derived from the row's Git remote, and the PR is opened
// and merged through the row's Connector.
// Serial: ServeTLS t.Setenv GIT_SSL_CAINFO.
func TestNewCodeForge_ThirdPartyRowLandsAChange(t *testing.T) {
	f := newLandingForge(t)
	c := f.useRow(t)
	cf, err := newCodeForge(c, local.SanitizedParent{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pusher, ok := forge.AsCodeForge[forge.BranchPusher](cf)
	creator, ok2 := forge.AsCodeForge[forge.DraftPRCreator](cf)
	prs, ok3 := forge.AsCodeForge[forge.PRForge](cf)
	if !ok || !ok2 || !ok3 {
		t.Fatalf("composed forge %T lacks a pusher (%v), draft-PR creator (%v) or PR forge (%v)", cf, ok, ok2, ok3)
	}

	src := f.commitOnWork(t)
	const branch = "agent/issue-7650"
	if err := pusher.PushBranch(src, "work", branch, "main"); err != nil {
		t.Fatalf("PushBranch: %v", err)
	}
	want := forgetest.RevParse(t, src, "work")
	if got := forgetest.RevParse(t, f.bare, "refs/heads/"+branch); got != want {
		t.Fatalf("refs/heads/%s = %s, want core's push of %s", branch, got, want)
	}

	url, created, err := creator.CreateDraftPR("feature", "body", "main", branch)
	if err != nil || !created {
		t.Fatalf("CreateDraftPR = %q, %v, %v; want a new PR", url, created, err)
	}
	if err := prs.MarkReady(url); err != nil {
		t.Fatalf("MarkReady: %v", err)
	}
	if err := cf.Merge(url); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if st, err := prs.PRState(url); err != nil || st != forge.PRMerged {
		t.Errorf("PRState = %q, %v; want %q", st, err, forge.PRMerged)
	}
	f.mu.Lock()
	opened, merged := f.opened, f.merged
	f.mu.Unlock()
	if opened != 1 || merged != 1 {
		t.Errorf("Connector opened %d PRs and merged %d, want 1 and 1", opened, merged)
	}
	if got := forgetest.RevParse(t, f.bare, "refs/heads/main"); got != want {
		t.Errorf("main = %s, want the merged head %s", got, want)
	}
	gitexectest.RequireAuthOnlyUnder(t, f.git.Requests(), declaredRepoPath)
}

// Core's git credential is presented for the declared repository alone: a
// forge that redirects that repository to another path on the same host, to a
// prefix look-alike of its path, or to a foreign host is not followed, so the
// token reaches no other URL and the git operation fails.
// Serial: ServeTLS t.Setenv GIT_SSL_CAINFO.
func TestNewCodeForge_ThirdPartyRowCredentialNotPresentedElsewhere(t *testing.T) {
	for _, tc := range []struct {
		name    string
		foreign bool
		to      string // redirect target path; a foreign case prefixes the foreign host
	}{
		{name: "sibling path", to: "/o/other.git"},
		{name: "prefix look-alike", to: "/o/r.git-evil"},
		{name: "foreign host", foreign: true, to: "/o/r.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLandingForge(t)
			to := tc.to
			var foreignAuthed func() bool
			if tc.foreign {
				var mu sync.Mutex
				authed := false
				other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					authed = authed || r.Header.Get("Authorization") != ""
					mu.Unlock()
					http.Error(w, "unauthorized", http.StatusUnauthorized)
				}))
				t.Cleanup(other.Close)
				to = other.URL + tc.to
				foreignAuthed = func() bool { mu.Lock(); defer mu.Unlock(); return authed }
			}
			f.git.AuthedRedirects = map[string]string{"/o/r.git": to}
			c := f.useRow(t)
			cf, err := newCodeForge(c, local.SanitizedParent{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			pusher, ok := forge.AsCodeForge[forge.BranchPusher](cf)
			if !ok {
				t.Fatalf("composed forge %T offers no BranchPusher", cf)
			}

			if err := pusher.PushBranch(f.commitOnWork(t), "work", "agent/issue-7651", "main"); err == nil {
				t.Fatal("PushBranch succeeded through a redirect off the declared repository")
			}
			if foreignAuthed != nil && foreignAuthed() {
				t.Error("credential presented to the foreign host")
			}
			gitexectest.RequireAuthOnlyUnder(t, f.git.Requests(), declaredRepoPath)
		})
	}
}
