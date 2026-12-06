package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsandbox/connectorsandboxtest"
	"spindrift.dev/launcher/internal/credsource/credsourcetest"
	"spindrift.dev/launcher/internal/fixturebuild"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
)

// fixtureTrackerBackend is the REST backend the fixture tracker Connector
// speaks (GET /repos/o/r/issues/1, label writes under it), recording the
// bearer token each request carried.
type fixtureTrackerBackend struct {
	*httptest.Server
	mu     sync.Mutex
	labels []string
	tokens []string
	writes []string
}

func newFixtureTrackerBackend(t *testing.T) *fixtureTrackerBackend {
	t.Helper()
	b := &fixtureTrackerBackend{labels: []string{"ready-for-agent"}}
	b.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.tokens = append(b.tokens, r.Header.Get("Authorization"))
		const issue = "/repos/o/r/issues/1"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == issue:
			var labels []map[string]string
			for _, l := range b.labels {
				labels = append(labels, map[string]string{"name": l})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 1, "title": "fixture issue", "state": "open", "labels": labels})
		case r.Method == http.MethodPost && r.URL.Path == issue+"/labels":
			var body struct {
				Labels []string `json:"labels"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			b.labels = append(b.labels, body.Labels...)
			b.writes = append(b.writes, "POST "+r.URL.Path)
			_, _ = w.Write([]byte("[]"))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, issue+"/labels/"):
			name := strings.TrimPrefix(r.URL.Path, issue+"/labels/")
			b.labels = slices.DeleteFunc(b.labels, func(l string) bool { return l == name })
			b.writes = append(b.writes, "DELETE "+r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(b.Close)
	return b
}

// useThirdPartyTrackerRow applies a document-style tracker row named
// "fixture" over module and returns the config selecting it, with a Connector
// runtime that reads the row's derived credential FIXTURE_TOKEN at use.
func useThirdPartyTrackerRow(t *testing.T, module string, b *fixtureTrackerBackend) config {
	return useFixtureRowAxes(t, module, b, "tracker")
}

// useFixtureRowAxes is useThirdPartyTrackerRow with the row declaring axes; a
// "forge" axis also gives the row a GitRemote.
func useFixtureRowAxes(t *testing.T, module string, b *fixtureTrackerBackend, axes ...string) config {
	t.Helper()
	host := strings.TrimPrefix(b.URL, "https://")
	row := backendrows.Row{
		Name: "fixture", DisplayName: "Fixture", Module: module, Axes: axes,
		CredentialEnv: "FIXTURE_TOKEN",
		Routes: []connectorhost.Route{
			{Method: http.MethodGet, Host: host, Path: "/repos/{repo}"},
			{Method: http.MethodPost, Host: host, Path: "/repos/{repo}"},
			{Method: http.MethodDelete, Host: host, Path: "/repos/{repo}"},
		},
	}
	if slices.Contains(axes, "forge") {
		row.GitRemote = "https://git.example"
	}
	restoreLauncherInput(t)
	launcherBackendRows = backendrows.NewSet(row)
	t.Cleanup(backendkit.ConnectorOptionsForTest(backendrows.Options{Client: b.Client(), PublicForTest: connectorhost.LoopbackForTest}))

	rt := connectorruntime.New(launcherBackendRows, credsourcetest.EnvRows(row), connectorsandboxtest.InProcess())
	t.Cleanup(func() { _ = rt.Close() })
	c := minimalValidConfig()
	c.IssueTracker, c.RepoSlug, c.connectors = "fixture", "o/r", rt
	c.Label, c.InProgressLabel, c.CompleteLabel, c.FailedLabel = "ready-for-agent", "agent-in-progress", "agent-complete", "agent-failed"
	return c
}

// An ISSUE_TRACKER naming a registered tracker row builds through the generic
// Connector backend: reads and lifecycle writes reach the row's module, and
// the derived credential is read when each request is sent.
func TestNewIssueTracker_ThirdPartyRowThroughGenericConnector(t *testing.T) {
	b := newFixtureTrackerBackend(t)
	c := useThirdPartyTrackerRow(t, fixtureModule(t, "tracker-writes-full.wasm"), b)
	t.Setenv("FIXTURE_TOKEN", "first")

	it := mustBuild(newIssueTracker(c))
	iss, err := it.Issue("1")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if iss.Title != "fixture issue" {
		t.Errorf("Issue title = %q, want the backend's", iss.Title)
	}

	t.Setenv("FIXTURE_TOKEN", "rotated")
	if err := it.TransitionState("1", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("TransitionState: %v", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if want := []string{"agent-in-progress"}; !slices.Equal(b.labels, want) {
		t.Errorf("labels after the claim = %v, want %v", b.labels, want)
	}
	if got := b.tokens; len(got) == 0 || got[0] != "Bearer first" || got[len(got)-1] != "Bearer rotated" {
		t.Errorf("credentials sent = %q, want the first read on FIXTURE_TOKEN's value then the rotated one on the write", got)
	}
}

// A third-party tracker row claims host posting, which the read-only gate
// trusts, so a module missing any lifecycle write (transition, editLabels) or
// posting write (comment, fileIssue) cannot serve the tracker axis, and the
// build fails at load naming the row and the missing capabilities.
func TestNewIssueTracker_ThirdPartyRowMissingCapabilityFailsAtLoad(t *testing.T) {
	for _, tc := range []struct {
		name   string
		module string
		want   []string
	}{
		{"no writes", "tracker.wasm", []string{`"fixture"`, "tracker.transition", "tracker.editLabels", "tracker.comment", "tracker.fileIssue"}},
		{"lifecycle writes without posting writes", "tracker-writes.wasm", []string{`"fixture"`, "tracker.comment", "tracker.fileIssue"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newFixtureTrackerBackend(t)
			c := useThirdPartyTrackerRow(t, fixtureModule(t, tc.module), b)
			t.Setenv("FIXTURE_TOKEN", "tok")

			_, err := newIssueTracker(c)
			if !errors.Is(err, backendkit.ErrTrackerAxisUncovered) || !errors.Is(err, connectorruntime.ErrMissingCapabilities) {
				t.Fatalf("newIssueTracker err = %v, want ErrTrackerAxisUncovered wrapping ErrMissingCapabilities", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %q, want it to name %s", err, want)
				}
			}
		})
	}
}

// A row declaring both axes over a module covering only the tracker axis
// serves the tracker, but the forge build still fails at load, though the
// tracker already opened the row's shared session.
func TestNewCodeForge_BothAxesRowMissingForgeCapabilityFailsAfterTracker(t *testing.T) {
	b := newFixtureTrackerBackend(t)
	c := useFixtureRowAxes(t, fixtureModule(t, "tracker-writes-full.wasm"), b, "tracker", "forge")
	c.CodeForge = c.IssueTracker
	t.Setenv("FIXTURE_TOKEN", "tok")

	if _, err := newIssueTracker(c); err != nil {
		t.Fatalf("newIssueTracker: %v", err)
	}
	_, err := newCodeForge(c, local.SanitizedParent{}, nil)
	if !errors.Is(err, backendkit.ErrForgeAxisUncovered) || !errors.Is(err, connectorruntime.ErrMissingCapabilities) {
		t.Fatalf("newCodeForge err = %v, want ErrForgeAxisUncovered wrapping ErrMissingCapabilities", err)
	}
}

// fixtureModule is the path of a fixture Connector wasm, which a row names by path.
func fixtureModule(t *testing.T, file string) string {
	t.Helper()
	dir, err := fixturebuild.ConnectorDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, file)
}

// thirdPartyForgeRow is a document-style forge row named "fixture" over module.
func thirdPartyForgeRow(module string) backendrows.Row {
	return backendrows.Row{
		Name: "fixture", DisplayName: "Fixture", Module: module, Axes: []string{"forge"},
		CredentialEnv: "FIXTURE_TOKEN", GitRemote: "https://git.example",
	}
}

// useThirdPartyForgeRow applies thirdPartyForgeRow over module and returns the
// config selecting it as CODE_FORGE.
func useThirdPartyForgeRow(t *testing.T, module string) config {
	t.Helper()
	return useForgeRow(t, thirdPartyForgeRow(module))
}

// useForgeRow installs row as the only backend row, with a Connector runtime
// reading its credential at use, and returns the config selecting it as
// CODE_FORGE.
func useForgeRow(t *testing.T, row backendrows.Row) config {
	t.Helper()
	restoreLauncherInput(t)
	launcherBackendRows = backendrows.NewSet(row)
	rt := connectorruntime.New(launcherBackendRows, credsourcetest.EnvRows(row), connectorsandboxtest.InProcess())
	t.Cleanup(func() { _ = rt.Close() })
	c := minimalValidConfig()
	c.CodeForge, c.RepoSlug, c.connectors = row.Name, "o/r", rt
	return c
}

// A CODE_FORGE naming a registered forge row builds through the generic
// Connector backend, composing the PR forge over core's own git.
func TestNewCodeForge_ThirdPartyRowThroughGenericConnector(t *testing.T) {
	c := useThirdPartyForgeRow(t, fixtureModule(t, "forge-pr.wasm"))
	t.Setenv("FIXTURE_TOKEN", "tok")

	cf, err := newCodeForge(c, local.SanitizedParent{}, nil)
	if err != nil || cf == nil {
		t.Fatalf("newCodeForge = %v, %v; want a Code Forge", cf, err)
	}
	if _, ok := forge.AsCodeForge[forge.BundleRelay](cf); !ok {
		t.Errorf("composed forge %T offers no BundleRelay", cf)
	}
}

// A module whose handshake lacks the PR surface cannot serve the forge axis
// its row declares, and the build fails at load naming the row.
func TestNewCodeForge_ThirdPartyRowMissingCapabilityFailsAtLoad(t *testing.T) {
	c := useThirdPartyForgeRow(t, fixtureModule(t, "forge.wasm"))
	t.Setenv("FIXTURE_TOKEN", "tok")

	_, err := newCodeForge(c, local.SanitizedParent{}, nil)
	if !errors.Is(err, backendkit.ErrForgeAxisUncovered) || !errors.Is(err, connectorruntime.ErrMissingCapabilities) {
		t.Fatalf("newCodeForge err = %v, want ErrForgeAxisUncovered wrapping ErrMissingCapabilities", err)
	}
	for _, want := range []string{`"fixture"`, "forge.prs", "forge.draftPRs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to name %s", err, want)
		}
	}
}
