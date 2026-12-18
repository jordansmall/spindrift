package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsandbox/connectorsandboxtest"
	"spindrift.dev/launcher/internal/credsource/credsourcetest"
	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/inputdoc"
)

// writeIssueFileT drops one local-tracker issue file in dir whose
// frontmatter state is state.
func writeIssueFileT(t *testing.T, dir, slug, state string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\ntitle: " + slug + "\nstate: " + state + "\nlabels: []\ncreated: 2024-01-01T00:00:00Z\n---\nbody\n"
	writeFileT(t, filepath.Join(dir, slug+".md"), body)
}

func demandDocT(settings map[string]string) *inputdoc.Document {
	return &inputdoc.Document{Settings: settings}
}

var allDemandKinds = []daemon.Kind{
	daemon.KindOf(dispatchkind.Work),
	daemon.KindOf(dispatchkind.Research),
	daemon.KindOf(dispatchkind.Butler),
}

func TestBuildDemandSources_LocalTrackerPerKindLabel(t *testing.T) {
	clearKnobEnvT(t)
	dir := t.TempDir()
	writeIssueFileT(t, dir, "w1", "ready-for-agent")
	writeIssueFileT(t, dir, "w2", "ready-for-agent")
	writeIssueFileT(t, dir, "busy", "agent-in-progress")
	writeIssueFileT(t, dir, "r1", "agent-research")

	doc := demandDocT(map[string]string{
		"ISSUE_TRACKER":    "local",
		"LOCAL_ISSUES_DIR": dir,
		"LABEL":            "ready-for-agent",
	})
	src, _ := buildDemandSources(nil, doc, allDemandKinds)

	if _, ok := src[daemon.KindOf(dispatchkind.Butler)]; ok {
		t.Error("butler (DemandChildReported) got a tracker demand source")
	}
	for kind, want := range map[daemon.Kind]int{
		daemon.KindOf(dispatchkind.Work):     2,
		daemon.KindOf(dispatchkind.Research): 1,
	} {
		c, ok := src[kind]
		if !ok {
			t.Fatalf("no demand source for %s", kind)
		}
		got, err := c.CountReady(false)
		if err != nil || got != want {
			t.Errorf("%s CountReady() = %d, %v; want %d, nil", kind, got, err, want)
		}
		if c.ProbeInterval() <= 0 {
			t.Errorf("%s ProbeInterval() = %v, want > 0", kind, c.ProbeInterval())
		}
	}
}

func TestBuildDemandSources_ConfiguredWorkLabel(t *testing.T) {
	clearKnobEnvT(t)
	dir := t.TempDir()
	writeIssueFileT(t, dir, "a", "go-agent")
	writeIssueFileT(t, dir, "b", "ready-for-agent")
	src, _ := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER":    "local",
		"LOCAL_ISSUES_DIR": dir,
		"LABEL":            "go-agent",
	}), allDemandKinds)
	got, err := src[daemon.KindOf(dispatchkind.Work)].CountReady(false)
	if err != nil || got != 1 {
		t.Errorf("CountReady() = %d, %v; want 1, nil", got, err)
	}
}

// A relative LOCAL_ISSUES_DIR must resolve against the daemon's cwd, which
// is the cwd every child inherits (StartChild sets no cmd.Dir) and the base the
// launcher's own local.NewLocalTracker resolves it against.
func TestBuildDemandSources_RelativeDirResolvesAgainstCwd(t *testing.T) {
	clearKnobEnvT(t)
	cwd := t.TempDir()
	writeIssueFileT(t, filepath.Join(cwd, ".spindrift", "issues"), "x", "ready-for-agent")
	t.Chdir(cwd)

	for _, dir := range []string{".spindrift/issues", "./.spindrift/issues"} {
		src, _ := buildDemandSources(nil, demandDocT(map[string]string{
			"ISSUE_TRACKER":    "local",
			"LOCAL_ISSUES_DIR": dir,
			"LABEL":            "ready-for-agent",
		}), allDemandKinds)
		got, err := src[daemon.KindOf(dispatchkind.Work)].CountReady(false)
		if err != nil || got != 1 {
			t.Errorf("dir %q: CountReady() = %d, %v; want 1, nil", dir, got, err)
		}
	}
}

// github (the launcher's default tracker, so a blank ISSUE_TRACKER too) builds
// a gh-backed source per probed kind. CountReady is never called: it would
// reach the real GitHub.
func TestBuildDemandSources_GitHubBuildsProbeSource(t *testing.T) {
	clearKnobEnvT(t)
	t.Setenv("GH_TOKEN", "test-token")
	for name, tracker := range map[string]string{"github": "github", "blank": ""} {
		t.Run(name, func(t *testing.T) {
			src, _ := buildDemandSources(demandRuntime(t), demandDocT(map[string]string{
				"ISSUE_TRACKER": tracker, "REPO_SLUG": "o/r", "LABEL": "ready-for-agent",
			}), allDemandKinds)
			if len(src) != 2 {
				t.Fatalf("sources = %v, want work and research", src)
			}
			for kind, c := range src {
				if got := c.ProbeInterval(); got != time.Minute {
					t.Errorf("%s ProbeInterval() = %v, want 1m", kind, got)
				}
			}
		})
	}
}

func TestBuildDemandSources_GitHubReadsAmbientRepoSlug(t *testing.T) {
	clearKnobEnvT(t)
	t.Setenv("GH_TOKEN", "test-token")
	t.Setenv("REPO_SLUG", "o/r")
	src, _ := buildDemandSources(demandRuntime(t), demandDocT(map[string]string{
		"ISSUE_TRACKER": "github", "LABEL": "ready-for-agent",
	}), allDemandKinds)
	if len(src) != 2 {
		t.Errorf("sources = %v, want work and research", src)
	}
}

// jira's tracker is its Connector, so with no jira row loaded (the Consumer
// imported no Connector module, or its JIRA_BASE_URL was unusable) no kind gets
// a source and each is told how to configure one, never a native fallback.
func TestBuildDemandSources_JiraWithoutAConnectorRowHasNoSource(t *testing.T) {
	clearKnobEnvT(t)
	connectors := connectorruntime.New(backendrows.Set{}, nil, connectorsandboxtest.InProcess())
	t.Cleanup(func() { _ = connectors.Close() })
	src, missing := buildDemandSources(connectors, demandDocT(map[string]string{
		"ISSUE_TRACKER":       "jira",
		"JIRA_BASE_URL":       "https://jira.example",
		"JIRA_PROJECT_KEY":    "PROJ",
		"JIRA_TOKEN":          "tok",
		"JIRA_STATUS_MAPPING": `{"dispatchable":"To Do"}`,
		"LABEL":               "ready-for-agent",
	}), allDemandKinds)
	if len(src) != 0 {
		t.Fatalf("sources = %v, want none", src)
	}
	for _, d := range []*dispatchkind.Descriptor{dispatchkind.Work, dispatchkind.Research} {
		if got := missing[daemon.KindOf(d)]; !strings.Contains(got, "spindrift.connectorData") {
			t.Errorf("%s missing reason = %q, want it to name the Connector's spindrift.connectorData", d.Name, got)
		}
	}
}

func TestBuildDemandSources_NoAdapterOrMissingKnobsHasNoSource(t *testing.T) {
	clearKnobEnvT(t)
	for name, settings := range map[string]map[string]string{
		"github without slug":                 {"ISSUE_TRACKER": "github", "LABEL": "ready-for-agent"},
		"jira without base URL/project/token": {"ISSUE_TRACKER": "jira", "REPO_SLUG": "o/r", "LABEL": "ready-for-agent"},
		"jira without token":                  {"ISSUE_TRACKER": "jira", "JIRA_BASE_URL": "http://x", "JIRA_PROJECT_KEY": "P", "LABEL": "ready-for-agent"},
		"jira with malformed status mapping":  {"ISSUE_TRACKER": "jira", "JIRA_BASE_URL": "http://x", "JIRA_PROJECT_KEY": "P", "JIRA_TOKEN": "t", "JIRA_STATUS_MAPPING": "garbage", "LABEL": "ready-for-agent"},
		"forgejo":                             {"ISSUE_TRACKER": "forgejo", "REPO_SLUG": "o/r", "LABEL": "ready-for-agent"},
		"unknown tracker":                     {"ISSUE_TRACKER": "bogus", "REPO_SLUG": "o/r", "LABEL": "ready-for-agent"},
		"absent":                              {},
	} {
		t.Run(name, func(t *testing.T) {
			src, _ := buildDemandSources(nil, demandDocT(settings), allDemandKinds)
			if len(src) != 0 {
				t.Errorf("sources = %v, want none (kind stays exit-driven)", src)
			}
		})
	}
}

// A knob the --input document carries is stripped from every child's env, so
// the child reads the document alone; an ambient override of it must not
// point the daemon's count at a different directory or label.
func TestBuildDemandSources_AmbientOverrideOfDocumentKnobIgnored(t *testing.T) {
	clearKnobEnvT(t)
	docDir, ambientDir := t.TempDir(), t.TempDir()
	writeIssueFileT(t, docDir, "a", "ready-for-agent")
	writeIssueFileT(t, docDir, "z", "ambient-label")
	writeIssueFileT(t, ambientDir, "x", "ready-for-agent")
	writeIssueFileT(t, ambientDir, "y", "ready-for-agent")
	t.Setenv("LOCAL_ISSUES_DIR", ambientDir)
	t.Setenv("LABEL", "ambient-label")
	t.Setenv("ISSUE_TRACKER", "github")

	src, _ := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER":    "local",
		"LOCAL_ISSUES_DIR": docDir,
		"LABEL":            "ready-for-agent",
	}), allDemandKinds)
	got, err := src[daemon.KindOf(dispatchkind.Work)].CountReady(false)
	if err != nil || got != 1 {
		t.Errorf("CountReady() = %d, %v; want 1 (the document's directory and label), nil", got, err)
	}
}

// A knob absent from the document is not stripped, so the child inherits the
// ambient value and the daemon must read it too.
func TestBuildDemandSources_AmbientKnobAbsentFromDocumentHonoured(t *testing.T) {
	clearKnobEnvT(t)
	dir := t.TempDir()
	writeIssueFileT(t, dir, "a", "ready-for-agent")
	t.Setenv("LOCAL_ISSUES_DIR", dir)

	src, _ := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER": "local",
		"LABEL":         "ready-for-agent",
	}), allDemandKinds)
	got, err := src[daemon.KindOf(dispatchkind.Work)].CountReady(false)
	if err != nil || got != 1 {
		t.Errorf("CountReady() = %d, %v; want 1, nil", got, err)
	}
}

func TestBuildDemandSources_OnlyConfiguredKinds(t *testing.T) {
	clearKnobEnvT(t)
	src, _ := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER": "local", "LOCAL_ISSUES_DIR": t.TempDir(), "LABEL": "ready-for-agent",
	}), []daemon.Kind{daemon.KindOf(dispatchkind.Research)})
	if len(src) != 1 {
		t.Fatalf("sources = %v, want only research", src)
	}
	if _, ok := src[daemon.KindOf(dispatchkind.Research)]; !ok {
		t.Error("research source missing")
	}
}

func TestParseProbeInterval(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{name: "blank means per-tracker defaults", raw: "", want: 0},
		{name: "seconds", raw: "30s", want: 30 * time.Second},
		{name: "one second is the floor", raw: "1s", want: time.Second},
		{name: "zero rejected", raw: "0s", wantErr: true},
		{name: "sub-second rejected", raw: "999ms", wantErr: true},
		{name: "nanosecond rejected", raw: "1ns", wantErr: true},
		{name: "negative rejected", raw: "-1s", wantErr: true},
		{name: "garbage rejected", raw: "soon", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseProbeInterval(tt.raw)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "DAEMON_PROBE_INTERVAL") {
					t.Fatalf("parseProbeInterval(%q) = %v, %v; want an error naming DAEMON_PROBE_INTERVAL", tt.raw, got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("parseProbeInterval(%q) = %v, %v; want %v, nil", tt.raw, got, err, tt.want)
			}
		})
	}
}

type fixedInterval time.Duration

func (fixedInterval) CountReady(bool) (int, error)   { return 0, nil }
func (f fixedInterval) ProbeInterval() time.Duration { return time.Duration(f) }

func TestProbeIntervals(t *testing.T) {
	work, research := daemon.KindOf(dispatchkind.Work), daemon.KindOf(dispatchkind.Research)
	src := demandSources{work: fixedInterval(20 * time.Second), research: fixedInterval(time.Minute)}

	got := probeIntervals(src, 0)
	if got[work] != 20*time.Second || got[research] != time.Minute || len(got) != 2 {
		t.Errorf("probeIntervals(no override) = %v", got)
	}
	got = probeIntervals(src, 7*time.Second)
	if got[work] != 7*time.Second || got[research] != 7*time.Second {
		t.Errorf("probeIntervals(override) = %v, want 7s for every kind", got)
	}
	if got := probeIntervals(nil, time.Second); len(got) != 0 {
		t.Errorf("probeIntervals(no sources) = %v, want empty (an override never creates a source)", got)
	}
}

func TestHostRunnerDemand(t *testing.T) {
	clearKnobEnvT(t)
	dir := t.TempDir()
	writeIssueFileT(t, dir, "a", "ready-for-agent")
	src, _ := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER": "local", "LOCAL_ISSUES_DIR": dir, "LABEL": "ready-for-agent",
	}), allDemandKinds)
	r := mustHostRunner(t, hostRunnerConfig{env: []string{}, demand: src})

	d, err := r.Demand(context.Background(), daemon.KindOf(dispatchkind.Work), false, nil)
	if err != nil || d.Ready != 1 {
		t.Errorf("Demand(work) = %+v, %v; want Ready 1, nil", d, err)
	}
	if _, err := r.Demand(context.Background(), daemon.KindOf(dispatchkind.Butler), false, nil); err == nil {
		t.Error("Demand(butler) = nil error, want an error: no demand source")
	}
}

func TestMainRun_BadDaemonProbeIntervalFailsStartup(t *testing.T) {
	clearKnobEnvT(t)
	docPath := writeInputDocT(t, map[string]string{
		"DAEMON_APP":            ".#dogfood",
		"BASE_BRANCH":           "main",
		"MAX_PARALLEL":          "1",
		"DAEMON_PROBE_INTERVAL": "soon",
	})
	var stdout, stderr bytes.Buffer
	if got := mainRun([]string{"--input", docPath, "dispatch"}, &stdout, &stderr); got != 1 {
		t.Fatalf("mainRun() = %d, want 1", got)
	}
	if !strings.Contains(stderr.String(), "DAEMON_PROBE_INTERVAL") {
		t.Errorf("stderr = %q, want it to name DAEMON_PROBE_INTERVAL", stderr.String())
	}
}

var _ forge.DemandCounter = fixedInterval(0)

// A knob unset in both the document and the environment resolves to its
// schema default, as in a child: LABEL probes work for ready-for-agent,
// LOCAL_ISSUES_DIR is .spindrift/issues under the cwd, and ISSUE_TRACKER is
// github.
func TestBuildDemandSources_UnsetKnobsResolveToSchemaDefaults(t *testing.T) {
	t.Run("LABEL", func(t *testing.T) {
		clearKnobEnvT(t)
		dir := t.TempDir()
		writeIssueFileT(t, dir, "w", "ready-for-agent")
		src, _ := buildDemandSources(nil, demandDocT(map[string]string{
			"ISSUE_TRACKER": "local", "LOCAL_ISSUES_DIR": dir,
		}), allDemandKinds)
		c, ok := src[daemon.KindOf(dispatchkind.Work)]
		if !ok {
			t.Fatal("work has no source though LABEL defaults to ready-for-agent")
		}
		if _, ok := src[daemon.KindOf(dispatchkind.Research)]; !ok {
			t.Error("research has no source")
		}
		if got, err := c.CountReady(false); err != nil || got != 1 {
			t.Errorf("CountReady() = %d, %v; want 1, nil", got, err)
		}
	})
	t.Run("LOCAL_ISSUES_DIR", func(t *testing.T) {
		clearKnobEnvT(t)
		cwd := t.TempDir()
		writeIssueFileT(t, filepath.Join(cwd, ".spindrift", "issues"), "x", "ready-for-agent")
		t.Chdir(cwd)
		src, _ := buildDemandSources(nil, demandDocT(map[string]string{"ISSUE_TRACKER": "local"}), allDemandKinds)
		c, ok := src[daemon.KindOf(dispatchkind.Work)]
		if !ok {
			t.Fatal("work has no source though LOCAL_ISSUES_DIR defaults to .spindrift/issues")
		}
		if got, err := c.CountReady(false); err != nil || got != 1 {
			t.Errorf("CountReady() = %d, %v; want 1, nil", got, err)
		}
	})
	t.Run("ISSUE_TRACKER", func(t *testing.T) {
		clearKnobEnvT(t)
		t.Setenv("GH_TOKEN", "test-token")
		doc := demandDocT(map[string]string{"REPO_SLUG": "o/r"})
		if got := issueTrackerName(doc); got != "github" {
			t.Fatalf("issueTrackerName() = %q, want github", got)
		}
		src, _ := buildDemandSources(demandRuntime(t), doc, allDemandKinds)
		if len(src) != 2 {
			t.Fatalf("sources = %v, want work and research over the default github tracker", src)
		}
	})
}

// forgejo's tracker is its Connector, so with no forgejo row loaded no kind
// gets a source and each is told why, never a native fallback.
func TestBuildDemandSources_ForgejoWithoutAConnectorRowHasNoSource(t *testing.T) {
	clearKnobEnvT(t)
	src, missing := buildDemandSources(connectorruntime.New(backendrows.Set{}, nil, connectorsandboxtest.InProcess()), demandDocT(map[string]string{
		"ISSUE_TRACKER": "forgejo",
		"REPO_SLUG":     "owner/repo",
		"FORGEJO_TOKEN": "tok",
		"LABEL":         "ready-for-agent",
	}), allDemandKinds)

	if len(src) != 0 {
		t.Fatalf("sources = %v, want none", src)
	}
	for _, d := range []*dispatchkind.Descriptor{dispatchkind.Work, dispatchkind.Research} {
		if got := missing[daemon.KindOf(d)]; !strings.Contains(got, "forgejo runs only through its Connector") {
			t.Errorf("%s missing reason = %q, want it to name the Connector", d.Name, got)
		}
	}
}

func TestBuildDemandSources_ForgejoMissingKnobHasNoSource(t *testing.T) {
	clearKnobEnvT(t)
	for name, settings := range map[string]map[string]string{
		"no token":     {"REPO_SLUG": "owner/repo"},
		"no repo slug": {"FORGEJO_TOKEN": "tok"},
	} {
		t.Run(name, func(t *testing.T) {
			settings["ISSUE_TRACKER"] = "forgejo"
			settings["LABEL"] = "ready-for-agent"
			if src, _ := buildDemandSources(nil, demandDocT(settings), allDemandKinds); len(src) != 0 {
				t.Errorf("sources = %v, want none (kind stays exit-driven)", src)
			}
		})
	}
}

// A token supplied through its _CMD form is invisible to the daemon, so the
// reason must say which knob it reads instead; the command itself stays out.
func TestBuildDemandSources_TokenCmdFormHintNamesKnobNotValue(t *testing.T) {
	work := daemon.KindOf(dispatchkind.Work)
	for _, tc := range []struct {
		name     string
		settings map[string]string
		cmdKnob  string
		want     string
	}{
		{"forgejo", map[string]string{"ISSUE_TRACKER": "forgejo", "REPO_SLUG": "o/r", "FORGEJO_BASE_URL": "http://x"}, "FORGEJO_TOKEN_CMD", "FORGEJO_TOKEN only, not FORGEJO_TOKEN_CMD"},
		{"jira", map[string]string{"ISSUE_TRACKER": "jira", "JIRA_BASE_URL": "http://x", "JIRA_PROJECT_KEY": "P", "JIRA_EMAIL": "a@b"}, "JIRA_TOKEN_CMD", "JIRA_TOKEN only, not JIRA_TOKEN_CMD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearKnobEnvT(t)
			const cmd = "rbw get hush-hush-entry"
			t.Setenv(tc.cmdKnob, cmd)
			tc.settings["LABEL"] = "ready-for-agent"
			_, missing := buildDemandSources(nil, demandDocT(tc.settings), allDemandKinds)
			got := missing[work]
			if !strings.Contains(got, tc.want) {
				t.Errorf("reason = %q, want it to contain %q", got, tc.want)
			}
			if strings.Contains(got, cmd) {
				t.Errorf("reason = %q leaks the command value", got)
			}
		})
	}
}

// The hint explains a blank token; a different validation failure (here the
// missing repo slug) must not claim the _CMD form is the problem.
func TestBuildDemandSources_TokenCmdHintOnlyForTokenErrors(t *testing.T) {
	clearKnobEnvT(t)
	t.Setenv("GH_TOKEN_CMD", "rbw get hush-hush-entry")
	_, missing := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER": "github", "LABEL": "ready-for-agent",
	}), allDemandKinds)
	got := missing[daemon.KindOf(dispatchkind.Work)]
	if !strings.Contains(got, "forge.repoSlug") || strings.Contains(got, "REPO_SLUG") {
		t.Fatalf("reason = %q, want the repo-slug error naming forge.repoSlug, not REPO_SLUG", got)
	}
	if strings.Contains(got, "_CMD") {
		t.Errorf("reason = %q, want no _CMD hint on a slug error", got)
	}
}

func TestBuildDemandSources_NoTokenCmdNoHint(t *testing.T) {
	clearKnobEnvT(t)
	_, missing := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER": "forgejo", "REPO_SLUG": "o/r", "FORGEJO_BASE_URL": "http://x", "LABEL": "ready-for-agent",
	}), allDemandKinds)
	if got := missing[daemon.KindOf(dispatchkind.Work)]; strings.Contains(got, "_CMD") {
		t.Errorf("reason = %q, want no _CMD hint when the knob is unset", got)
	}
}

func TestTrackers_KindsShareTheIssueTrackerName(t *testing.T) {
	work, research := daemon.KindOf(dispatchkind.Work), daemon.KindOf(dispatchkind.Research)
	src := demandSources{work: fixedInterval(time.Second), research: fixedInterval(time.Second)}

	for _, tc := range []struct{ tracker, want string }{
		{"local", "local"},
		{"forgejo", "forgejo"},
		{"github", "github"},
		{"", "github"},
	} {
		clearKnobEnvT(t)
		got := trackers(src, demandDocT(map[string]string{"ISSUE_TRACKER": tc.tracker}))
		if len(got) != 2 || got[work] != tc.want || got[research] != tc.want {
			t.Errorf("ISSUE_TRACKER=%q: trackers = %v, want work and research -> %q", tc.tracker, got, tc.want)
		}
	}
	if got := trackers(nil, demandDocT(nil)); len(got) != 0 {
		t.Errorf("trackers(no sources) = %v, want empty", got)
	}
}

// A document value that is empty does not count as a setting the child reads:
// the child resolves the ambient value, so the daemon's count must too.
func TestBuildDemandSources_EmptyDocumentValueFallsBackToAmbient(t *testing.T) {
	localDir := t.TempDir()

	tests := []struct {
		name    string
		doc     map[string]string
		ambient map[string]string
		check   func(t *testing.T, c forge.DemandCounter)
	}{
		{
			name:    "github REPO_SLUG",
			doc:     map[string]string{"REPO_SLUG": ""},
			ambient: map[string]string{"REPO_SLUG": "o/r"},
			check: func(t *testing.T, c forge.DemandCounter) {
				// execClient is unexported; its dump names the type and repo.
				if got := fmt.Sprintf("%T %+v", c, c); !strings.Contains(got, "github.execClient") || !strings.Contains(got, "repo:o/r") {
					t.Errorf("source = %s, want a github client for o/r", got)
				}
			},
		},
		{
			name:    "local LOCAL_ISSUES_DIR",
			doc:     map[string]string{"ISSUE_TRACKER": "local", "LOCAL_ISSUES_DIR": ""},
			ambient: map[string]string{"LOCAL_ISSUES_DIR": localDir},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearKnobEnvT(t)
			t.Setenv("GH_TOKEN", "test-token")
			for k, v := range tt.ambient {
				t.Setenv(k, v)
			}
			tt.doc["LABEL"] = "ready-for-agent"
			src, _ := buildDemandSources(demandRuntime(t), demandDocT(tt.doc), allDemandKinds)
			if len(src) != 2 {
				t.Errorf("sources = %v, want work and research", src)
			}
			if tt.check != nil {
				for _, c := range src {
					tt.check(t, c)
				}
			}
		})
	}
}

// risingDemand counts zero for its first two probes and one after.
type risingDemand struct{ probes atomic.Int32 }

func (d *risingDemand) CountReady(bool) (int, error) {
	if d.probes.Add(1) > 2 {
		return 1, nil
	}
	return 0, nil
}

func (*risingDemand) ProbeInterval() time.Duration { return time.Millisecond }

// A probed work kind is drawn by the loop: a child starts once Demand rises
// from 0 mid-run.
func TestLoop_ProbedWorkKindStartsWhenDemandRises(t *testing.T) {
	clearKnobEnvT(t)
	probed := &risingDemand{}
	probes := &probed.probes
	work := daemon.KindOf(dispatchkind.Work)
	src := demandSources{work: probed}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := &demandLoopRunner{hostRunner: mustHostRunner(t, hostRunnerConfig{env: os.Environ(), demand: src}), cancel: cancel}
	cfg := daemon.Config{
		Kinds:            []daemon.Kind{work},
		ProbeIntervals:   probeIntervals(src, time.Millisecond),
		IdleFloor:        time.Millisecond,
		IdleCap:          time.Hour,
		FailureBackoff:   time.Millisecond,
		BreakerThreshold: 1000,
		BreakerWindow:    time.Minute,
		Slots:            1,
	}
	var out bytes.Buffer
	em := daemon.NewEmitter(&out, &out, time.Now)
	daemon.Loop(ctx, cfg, r, em, hostClock{})

	if r.started.Load() != 1 {
		t.Fatalf("children started = %d, want 1 (after %d probes)", r.started.Load(), probes.Load())
	}
	if probes.Load() < 3 {
		t.Errorf("probes = %d, want the child to start only once demand rose", probes.Load())
	}
}

// demandLoopRunner answers Demand from the real host runner's sources and
// stands in for git and nix: a fixed tip, and a child that stops the loop.
type demandLoopRunner struct {
	*hostRunner
	cancel  context.CancelFunc
	started atomic.Int32
}

func (r *demandLoopRunner) ResolveTip(context.Context) (daemon.Tip, error) {
	return daemon.Tip{Revision: "rev1"}, nil
}

func (r *demandLoopRunner) StartChild(context.Context, daemon.ChildRequest) (daemon.ChildHandle, error) {
	r.started.Add(1)
	r.cancel()
	return doneHandle{}, nil
}

func TestBuildDemandSources_MissingReasonPerProbedKind(t *testing.T) {
	work, research, butler := daemon.KindOf(dispatchkind.Work), daemon.KindOf(dispatchkind.Research), daemon.KindOf(dispatchkind.Butler)
	for _, tc := range []struct {
		name     string
		settings map[string]string
		// wantWork/wantResearch are substrings of the reason; "" means the kind
		// builds a source and has no entry.
		wantWork, wantResearch string
	}{
		{"github without slug", map[string]string{"ISSUE_TRACKER": "github", "LABEL": "ready-for-agent"}, "forge.repoSlug", "forge.repoSlug"},
		{"forgejo without token", map[string]string{"ISSUE_TRACKER": "forgejo", "REPO_SLUG": "o/r", "FORGEJO_BASE_URL": "http://x", "LABEL": "ready-for-agent"}, "FORGEJO_TOKEN", "FORGEJO_TOKEN"},
		{"unknown tracker", map[string]string{"ISSUE_TRACKER": "bogus", "LABEL": "ready-for-agent"}, `unknown ISSUE_TRACKER "bogus"`, `unknown ISSUE_TRACKER "bogus"`},
		{"fully configured", map[string]string{"ISSUE_TRACKER": "local", "LOCAL_ISSUES_DIR": t.TempDir(), "LABEL": "ready-for-agent"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearKnobEnvT(t)
			_, missing := buildDemandSources(nil, demandDocT(tc.settings), allDemandKinds)
			if _, ok := missing[butler]; ok {
				t.Errorf("butler (never probed) has a missing entry: %v", missing)
			}
			for kind, want := range map[daemon.Kind]string{work: tc.wantWork, research: tc.wantResearch} {
				got, ok := missing[kind]
				if want == "" {
					if ok {
						t.Errorf("%s has missing entry %q, want none", kind, got)
					}
					continue
				}
				if !ok || !strings.Contains(got, want) {
					t.Errorf("%s reason = %q (present %v), want it to contain %q", kind, got, ok, want)
				}
			}
		})
	}
}

func TestBuildDemandSources_NonTrackerNameFailsWithValidList(t *testing.T) {
	for _, name := range []string{"bogus", "git"} {
		t.Run(name, func(t *testing.T) {
			clearKnobEnvT(t)
			src, missing := buildDemandSources(nil, demandDocT(map[string]string{"ISSUE_TRACKER": name, "LABEL": "ready-for-agent"}), allDemandKinds)
			for _, kind := range []daemon.Kind{daemon.KindOf(dispatchkind.Work), daemon.KindOf(dispatchkind.Research)} {
				if _, ok := src[kind]; ok {
					t.Errorf("%s has a source for ISSUE_TRACKER=%s", kind, name)
				}
				want := fmt.Sprintf("unknown ISSUE_TRACKER %q (valid: github, forgejo, jira, local)", name)
				if name == "git" {
					want = fmt.Sprintf("%q is not a valid ISSUE_TRACKER (valid: github, forgejo, jira, local)", name)
				}
				if got := missing[kind]; !strings.Contains(got, want) {
					t.Errorf("%s reason = %q, want it to contain %q", kind, got, want)
				}
			}
		})
	}
}

func TestBuildDemandSources_NoProbedKindHasNoMissingEntry(t *testing.T) {
	clearKnobEnvT(t)
	_, missing := buildDemandSources(nil, demandDocT(map[string]string{"ISSUE_TRACKER": "bogus"}), []daemon.Kind{daemon.KindOf(dispatchkind.Butler)})
	if len(missing) != 0 {
		t.Errorf("missing = %v, want none for a butler-only daemon", missing)
	}
}

func TestWarnUnprobedKinds_OneStderrLineAndEventPerKindNoSecret(t *testing.T) {
	clearKnobEnvT(t)
	const secret = "s3cr3t-token-value"
	_, missing := buildDemandSources(nil, demandDocT(map[string]string{
		"ISSUE_TRACKER": "jira", "JIRA_PROJECT_KEY": "P", "JIRA_TOKEN": secret, "LABEL": "ready-for-agent",
	}), allDemandKinds)

	var stdout, stderr bytes.Buffer
	em := daemon.NewEmitter(&stdout, &stderr, time.Now)
	warnUnprobedKinds(missing, &stderr, em)

	lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stderr lines = %d, want 2 (dispatch, research):\n%s", len(lines), stderr.String())
	}
	work, research := daemon.KindOf(dispatchkind.Work), daemon.KindOf(dispatchkind.Research)
	for i, kind := range []daemon.Kind{work, research} {
		for _, want := range []string{"kind " + string(kind) + " has no Demand source: ", "--jira-base-url", "child exits"} {
			if !strings.Contains(lines[i], want) {
				t.Errorf("line %d = %q, want it to contain %q", i, lines[i], want)
			}
		}
	}
	events := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2:\n%s", len(events), stdout.String())
	}
	for i, kind := range []daemon.Kind{work, research} {
		var ev daemon.Event
		if err := json.Unmarshal([]byte(events[i]), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Event != "demand_source_missing" || ev.Kind != kind || !strings.Contains(ev.Reason, "--jira-base-url") {
			t.Errorf("event %d = %+v, want demand_source_missing for %s naming --jira-base-url", i, ev, kind)
		}
	}
	if strings.Contains(stdout.String()+stderr.String(), secret) {
		t.Error("token value leaked into the startup output")
	}
}

func TestWarnUnprobedKinds_NothingMissingEmitsNothing(t *testing.T) {
	var stdout, stderr bytes.Buffer
	warnUnprobedKinds(nil, &stderr, daemon.NewEmitter(&stdout, &stderr, time.Now))
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Errorf("output = %q / %q, want none", stdout.String(), stderr.String())
	}
}

// defaultChores reads the Chore knobs resolved for the default Ledger row.
func defaultChores(k childSharedKnobs) chore.Knobs {
	return k.chores(dispatchkind.DefaultLedger.Knobs)
}

// sharedKnobAccessors maps each knob the daemon resolves as a child does to
// its field, so TestResolveChildSharedKnobs can read the value the daemon
// resolved for exactly that key.
var sharedKnobAccessors = map[string]func(childSharedKnobs) string{
	"BASE_BRANCH":                func(k childSharedKnobs) string { return k.baseBranch },
	"MAX_PARALLEL":               func(k childSharedKnobs) string { return k.maxParallel },
	"DAEMON_AWAKE_WINDOW":        func(k childSharedKnobs) string { return k.awakeWindow },
	"BUTLER_CHORES":              func(k childSharedKnobs) string { return defaultChores(k).Chores },
	"BUTLER_EVERY":               func(k childSharedKnobs) string { return defaultChores(k).Every },
	"BUTLER_CHORE_CLASSES":       func(k childSharedKnobs) string { return defaultChores(k).Classes },
	"CODE_FORGE":                 func(k childSharedKnobs) string { return k.codeForge },
	"BOX_FORGE_AND_ISSUE_ACCESS": func(k childSharedKnobs) string { return k.boxAccess },
}

// daemonOnlyKnobAccessors maps each daemon-only knob to its field, so
// TestResolveDaemonOnlyKnobs_AmbientWins can read the value the daemon
// resolved for exactly that key.
var daemonOnlyKnobAccessors = map[string]func(daemonOnlyRaw) string{
	"DAEMON_APP":               func(k daemonOnlyRaw) string { return k.app },
	"DAEMON_SELF_APP":          func(k daemonOnlyRaw) string { return k.selfApp },
	"DAEMON_IDLE_FLOOR":        func(k daemonOnlyRaw) string { return k.idleFloor },
	"DAEMON_IDLE_CAP":          func(k daemonOnlyRaw) string { return k.idleCap },
	"DAEMON_PROBE_INTERVAL":    func(k daemonOnlyRaw) string { return k.probeInterval },
	"DAEMON_FAILURE_BACKOFF":   func(k daemonOnlyRaw) string { return k.failureBackoff },
	"DAEMON_BREAKER_THRESHOLD": func(k daemonOnlyRaw) string { return k.breakerThreshold },
	"DAEMON_BREAKER_WINDOW":    func(k daemonOnlyRaw) string { return k.breakerWindow },
	"RESEARCH_RESERVATION":     func(k daemonOnlyRaw) string { return k.researchReservation },
}

// TestResolveChildSharedKnobs pins issue #4623 for every knob a child also
// reads: the daemon resolves the value the child gets (document first, then
// ambient, then the schema default). Every key carries a distinct value, so a
// key resolved from another key's slot fails the case.
func TestResolveChildSharedKnobs(t *testing.T) {
	const wantErr = "no value for %s (not in environment or --input document settings)"
	required := map[string]bool{"BASE_BRANCH": true, "MAX_PARALLEL": true}
	type knobCase struct {
		name         string
		doc, ambient string
		docSet       bool
		want         string
		wantErr      string
	}
	for key, get := range sharedKnobAccessors {
		cases := []knobCase{
			{name: "document wins over a differing ambient", docSet: true, doc: "doc-" + key, ambient: "amb-" + key, want: "doc-" + key},
			{name: "empty document value falls to ambient", docSet: true, ambient: "amb-" + key, want: "amb-" + key},
			{name: "absent from document falls to ambient", ambient: "amb-" + key, want: "amb-" + key},
			{name: "document and ambient agree", docSet: true, doc: "same-" + key, ambient: "same-" + key, want: "same-" + key},
		}
		if required[key] {
			cases = append(cases, knobCase{name: "neither is a config error", wantErr: fmt.Sprintf(wantErr, key)})
		} else {
			cases = append(cases, knobCase{name: "neither is the schema default", want: inputdoc.SchemaDefault(key)})
		}
		for _, tt := range cases {
			t.Run(key+"/"+tt.name, func(t *testing.T) {
				clearKnobEnvT(t)
				settings := map[string]string{}
				for other := range sharedKnobAccessors {
					t.Setenv(other, "other-"+other)
				}
				t.Setenv(key, tt.ambient)
				if tt.docSet {
					settings[key] = tt.doc
				}
				got, err := resolveChildSharedKnobs(&inputdoc.Document{Settings: settings})
				if tt.wantErr != "" {
					if err == nil || err.Error() != tt.wantErr {
						t.Fatalf("err = %v, want %q", err, tt.wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("resolveChildSharedKnobs() err = %v", err)
				}
				if v := get(got); v != tt.want {
					t.Errorf("%s = %q, want %q", key, v, tt.want)
				}
			})
		}
	}
}

// TestResolveChildSharedKnobs_ButlerEveryDefault pins the one default value
// the table above only checks against SchemaDefault itself.
func TestResolveChildSharedKnobs_ButlerEveryDefault(t *testing.T) {
	clearKnobEnvT(t)
	got, err := resolveChildSharedKnobs(&inputdoc.Document{Settings: map[string]string{"BASE_BRANCH": "main", "MAX_PARALLEL": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if every := got.chores(dispatchkind.DefaultLedger.Knobs).Every; every != "6h" {
		t.Errorf("Butler row Every = %q, want the schema default 6h", every)
	}
}

// TestResolveDaemonOnlyKnobs_AmbientWins pins ADR 0020 for the knobs no child
// reads: a non-empty ambient value beats a differing document value. It walks
// inputdoc.DaemonOnlyKnobs, so a key moved off Lookup (and out of the
// daemon-only set) or added to it must change this test too.
func TestResolveDaemonOnlyKnobs_AmbientWins(t *testing.T) {
	for _, key := range inputdoc.DaemonOnlyKnobs() {
		if daemonOnlyKnobAccessors[key] == nil {
			t.Errorf("the daemon-only set (inputdoc.IsDaemonOnly) lists %s but this test has no accessor for it", key)
		}
	}
	for key := range daemonOnlyKnobAccessors {
		if !inputdoc.IsDaemonOnly(key) {
			t.Errorf("test reads %s, which is not in the daemon-only set (inputdoc.IsDaemonOnly)", key)
		}
	}
	clearKnobEnvT(t)
	settings := map[string]string{}
	for _, key := range inputdoc.DaemonOnlyKnobs() {
		settings[key] = "doc-" + key
		t.Setenv(key, "amb-"+key)
	}
	const withSelf, multiKind = true, true
	got, err := resolveDaemonOnlyKnobs(&inputdoc.Document{Settings: settings}, io.Discard, withSelf, multiKind)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range inputdoc.DaemonOnlyKnobs() {
		if want, v := "amb-"+key, daemonOnlyKnobAccessors[key](got); v != want {
			t.Errorf("%s = %q, want ambient %q over the document value", key, v, want)
		}
	}
}

func TestRepoURL(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings map[string]string
		want     string
	}{
		{"github", map[string]string{"ISSUE_TRACKER": "github", "REPO_SLUG": "o/r"}, "https://github.com/o/r"},
		{"forgejo trailing slash", map[string]string{"ISSUE_TRACKER": "forgejo", "REPO_SLUG": "o/r", "FORGEJO_BASE_URL": "https://git.example.com/"}, "https://git.example.com/o/r"},
		{"local", map[string]string{"ISSUE_TRACKER": "local", "REPO_SLUG": "o/r"}, ""},
		{"jira", map[string]string{"ISSUE_TRACKER": "jira", "REPO_SLUG": "o/r"}, ""},
		{"empty slug", map[string]string{"ISSUE_TRACKER": "github"}, ""},
		{"forgejo default base url", map[string]string{"ISSUE_TRACKER": "forgejo", "REPO_SLUG": "o/r"}, "https://codeberg.org/o/r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{"ISSUE_TRACKER", "REPO_SLUG", "FORGEJO_BASE_URL", "GH_HOST"} {
				t.Setenv(k, "")
			}
			if got := repoURL(demandDocT(tc.settings)); got != tc.want {
				t.Errorf("repoURL = %q, want %q", got, tc.want)
			}
		})
	}
}

// GH_HOST is ambient only, so a GitHub Enterprise tracker links to its own host.
func TestRepoURL_GitHubEnterpriseHost(t *testing.T) {
	for _, k := range []string{"ISSUE_TRACKER", "REPO_SLUG"} {
		t.Setenv(k, "")
	}
	t.Setenv("GH_HOST", "ghe.corp.example")
	doc := demandDocT(map[string]string{"ISSUE_TRACKER": "github", "REPO_SLUG": "o/r"})
	if got, want := repoURL(doc), "https://ghe.corp.example/o/r"; got != want {
		t.Errorf("repoURL = %q, want %q", got, want)
	}
}

// With a forgejo Connector row loaded, the tracker is the Connector and each
// probed kind gets a source at the Connector probe cadence. CountReady is never
// called: it would reach the network.
func TestBuildDemandSources_ForgejoConnectorRowBuildsProbeSource(t *testing.T) {
	clearKnobEnvT(t)
	module := os.Getenv("SPINDRIFT_FORGEJO_CONNECTOR_WASM")
	if module == "" {
		t.Skip("SPINDRIFT_FORGEJO_CONNECTOR_WASM unset: no compiled forgejo Connector to test")
	}
	raw := `[{"name":"forgejo","module":"` + module + `","credentialEnv":"FORGEJO_TOKEN",
"baseEnv":"FORGEJO_BASE_URL","routes":[{"method":"GET","host":"{base}","path":"/api/v1/repos/{repo}/issues"}]}]`
	rows := useRows(t, []byte(raw), func(k string) string {
		if k == "FORGEJO_BASE_URL" {
			return "https://forgejo.example"
		}
		return ""
	})
	connectors := connectorruntime.New(rows, credsourcetest.EnvRows(rows.All()...), connectorsandboxtest.InProcess())
	t.Cleanup(func() { _ = connectors.Close() })
	src, missing := buildDemandSources(connectors, demandDocT(map[string]string{
		"ISSUE_TRACKER": "forgejo", "REPO_SLUG": "owner/repo", "FORGEJO_TOKEN": "tok", "LABEL": "ready-for-agent",
	}), allDemandKinds)
	if len(src) != 2 {
		t.Fatalf("sources = %v (missing %v), want work and research", src, missing)
	}
	for kind, c := range src {
		if got := c.ProbeInterval(); got != 3*time.Minute {
			t.Errorf("%s ProbeInterval() = %v, want 3m", kind, got)
		}
	}
}

// ADR 0075 decision 4: the route narrows the Daemon's demand count, so the
// daemon does not spawn a child for issues that child's route would not queue.
func TestBuildDemandSources_IssueRouteNarrowsCount(t *testing.T) {
	clearKnobEnvT(t)
	dir := t.TempDir()
	writeIssueFileT(t, dir, "plain", "ready-for-agent")
	routed := "---\ntitle: routed\nstate: ready-for-agent\nlabels: [orders-api]\ncreated: 2024-01-01T00:00:00Z\n---\nbody\n"
	writeFileT(t, filepath.Join(dir, "routed.md"), routed)

	count := func(route string) int {
		t.Helper()
		settings := map[string]string{"ISSUE_TRACKER": "local", "LOCAL_ISSUES_DIR": dir, "LABEL": "ready-for-agent"}
		if route != "" {
			settings["ISSUE_ROUTE"] = route
		}
		src, _ := buildDemandSources(nil, demandDocT(settings), allDemandKinds)
		n, err := src[daemon.KindOf(dispatchkind.Work)].CountReady(false)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := count("label=orders-api"); got != 1 {
		t.Errorf("routed CountReady = %d, want 1", got)
	}
	if got := count(""); got != 2 {
		t.Errorf("unset-route CountReady = %d, want 2", got)
	}
}

// A route the child's launcher would refuse leaves the kind without a demand
// source, with the reason, as every other bad tracker knob does.
func TestBuildDemandSources_BadIssueRouteHasNoSource(t *testing.T) {
	cases := map[string]map[string]string{
		"malformed":       {"ISSUE_TRACKER": "local", "LOCAL_ISSUES_DIR": "", "ISSUE_ROUTE": "orders-api"},
		"undeclared kind": {"ISSUE_TRACKER": "github", "REPO_SLUG": "o/r", "ISSUE_ROUTE": "component=x"},
	}
	for name, settings := range cases {
		t.Run(name, func(t *testing.T) {
			clearKnobEnvT(t)
			settings["LABEL"] = "ready-for-agent"
			if settings["LOCAL_ISSUES_DIR"] == "" && settings["ISSUE_TRACKER"] == "local" {
				settings["LOCAL_ISSUES_DIR"] = t.TempDir()
			}
			src, missing := buildDemandSources(nil, demandDocT(settings), allDemandKinds)
			work := daemon.KindOf(dispatchkind.Work)
			if _, ok := src[work]; ok {
				t.Error("work has a demand source despite a bad ISSUE_ROUTE")
			}
			if !strings.Contains(missing[work], "ISSUE_ROUTE") {
				t.Errorf("missing[work] = %q, want it to name ISSUE_ROUTE", missing[work])
			}
		})
	}
}

// ADR 0075: a routed daemon runs the composed ready query once before its pool
// exists, so a tracker that rejects it halts startup naming the route.
func TestProbeRoute_TrackerRejectionNamesRoute(t *testing.T) {
	tf := forge.NewFake().IssueTrackerFake
	tf.ListIssuesErr = errors.New("HTTP 422: bad search query")
	work := daemon.KindOf(dispatchkind.Work)
	var stderr strings.Builder

	err := probeRoute(demandSources{work: tf}, []daemon.Kind{work}, "label=orders-api", &stderr)

	if err == nil {
		t.Fatal("probeRoute = nil, want the tracker's rejection")
	}
	for _, want := range []string{"ISSUE_ROUTE", `"label=orders-api"`, "bad search query"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if !errors.Is(err, tf.ListIssuesErr) {
		t.Errorf("error %v does not wrap the tracker error", err)
	}
}

func TestProbeRoute_LogsMatchCountIncludingZero(t *testing.T) {
	labels := forge.DispatchLabels{Dispatchable: "ready-for-agent"}
	tf := forge.NewFake(labels).IssueTrackerFake
	work := daemon.KindOf(dispatchkind.Work)
	probe := func() string {
		t.Helper()
		var stderr strings.Builder
		if err := probeRoute(demandSources{work: tf}, []daemon.Kind{work}, "label=orders-api", &stderr); err != nil {
			t.Fatal(err)
		}
		return stderr.String()
	}

	const prefix = `daemon: dispatch: ISSUE_ROUTE "label=orders-api" matches `
	if got, want := probe(), prefix+"0 ready issue(s)\n"; got != want {
		t.Errorf("empty route log = %q, want %q", got, want)
	}
	tf.SetIssue(forge.Issue{Number: "1", State: forge.IssueOpen, Labels: []string{"ready-for-agent"}})
	if got, want := probe(), prefix+"1 ready issue(s)\n"; got != want {
		t.Errorf("one-match log = %q, want %q", got, want)
	}
}

// Unrouted, and the outbox-backed butler under a route, run no probe.
func TestProbeRoute_SilentWithoutRouteOrTrackerProbe(t *testing.T) {
	tf := forge.NewFake().IssueTrackerFake
	tf.ListIssuesErr = errors.New("must not be called")
	work := daemon.KindOf(dispatchkind.Work)
	butler := daemon.KindOf(dispatchkind.Butler)
	var stderr strings.Builder

	if err := probeRoute(demandSources{work: tf}, []daemon.Kind{work}, "  ", &stderr); err != nil {
		t.Errorf("unrouted probeRoute = %v, want nil", err)
	}
	if err := probeRoute(demandSources{butler: tf}, []daemon.Kind{butler}, "label=x", &stderr); err != nil {
		t.Errorf("butler probeRoute = %v, want nil", err)
	}
	if err := probeRoute(demandSources{}, []daemon.Kind{work}, "label=x", &stderr); err != nil {
		t.Errorf("sourceless probeRoute = %v, want nil", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

// categoryCounter is a tracker-backed counter whose Connector-backed layer
// answers a fixed status category for the Complete state.
type categoryCounter struct {
	forge.IssueTracker
	category string
	err      error
}

func (categoryCounter) CountReady(bool) (int, error) { return 0, nil }

func (categoryCounter) ProbeInterval() time.Duration { return time.Second }

func (c categoryCounter) MappedStatusCategory(state forge.DispatchState) (string, error) {
	if state != forge.Complete {
		return "", errors.New("probed a state other than Complete")
	}
	return c.category, c.err
}

// Issue #7337: with a route set, a Complete status in the Done category closes
// the issue on a green PR and releases cross-route dependents before it merges.
// The probe warns, never halts.
func TestProbeRoute_WarnsWhenCompleteIsDoneCategory(t *testing.T) {
	work := daemon.KindOf(dispatchkind.Work)
	cases := []struct {
		name     string
		counter  categoryCounter
		route    string
		wantWarn []string
	}{
		{"routed done", categoryCounter{category: forge.StatusCategoryDone}, "label=x",
			[]string{"daemon: dispatch: warning", "Done category", "cross-route dependents", "before it merges"}},
		{"routed in progress", categoryCounter{category: "indeterminate"}, "label=x", nil},
		{"routed unmapped", categoryCounter{}, "label=x", nil},
		{"unrouted done", categoryCounter{category: forge.StatusCategoryDone}, "", nil},
		{"read error", categoryCounter{err: errors.New("jira down")}, "label=x",
			[]string{"daemon: dispatch: could not check the complete status's category: jira down"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr strings.Builder
			if err := probeRoute(demandSources{work: tc.counter}, []daemon.Kind{work}, tc.route, &stderr); err != nil {
				t.Fatalf("probeRoute = %v, want nil (a warning never halts)", err)
			}
			got := stderr.String()
			if len(tc.wantWarn) == 0 {
				if strings.Contains(got, "warning") || strings.Contains(got, "could not check") {
					t.Errorf("stderr = %q, want no warning", got)
				}
				return
			}
			for _, want := range tc.wantWarn {
				if !strings.Contains(got, want) {
					t.Errorf("stderr %q missing %q", got, want)
				}
			}
		})
	}
}

// A counter whose tracker has no category capability stays silent.
func TestProbeRoute_NoCategoryCapabilityIsSilent(t *testing.T) {
	tf := forge.NewFake().IssueTrackerFake
	work := daemon.KindOf(dispatchkind.Work)
	var stderr strings.Builder
	if err := probeRoute(demandSources{work: tf}, []daemon.Kind{work}, "label=x", &stderr); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr.String(), "warning") || strings.Contains(stderr.String(), "could not check") {
		t.Errorf("stderr = %q, want no warning", stderr.String())
	}
}

// demandRuntime is a Connector runtime with no backend rows, closed with the
// test.
func demandRuntime(t *testing.T) *connectorruntime.Runtime {
	t.Helper()
	rt := connectorruntime.New(backendrows.Set{}, nil, connectorsandboxtest.InProcess())
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

// A tracker-axis Connector row's name is a valid ISSUE_TRACKER: the scan gets
// past name resolution to building the tracker, which loads the row's module
// (here not a wasm, so the build fails there and not on the name). An
// unregistered name is still refused, and the refusal lists the row beside the
// built-in trackers.
func TestBuildDemandSources_ThirdPartyTrackerRow(t *testing.T) {
	clearKnobEnvT(t)
	module := filepath.Join(t.TempDir(), "x.wasm")
	if err := os.WriteFile(module, []byte("not wasm"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := connectorruntime.New(backendrows.NewSet(
		backendrows.Row{Name: "fixture", Module: module, Axes: []string{"tracker"}},
		backendrows.Row{Name: "forgeonly", Module: "m", Axes: []string{"forge"}},
	), nil, connectorsandboxtest.InProcess())
	settings := func(name string) map[string]string {
		return map[string]string{"ISSUE_TRACKER": name, "REPO_SLUG": "o/r", "LABEL": "ready-for-agent"}
	}

	_, missing := buildDemandSources(rt, demandDocT(settings("fixture")), workKinds)
	for _, k := range workKinds {
		got := missing[k]
		if !strings.Contains(got, "handshake") || strings.Contains(got, "ISSUE_TRACKER") {
			t.Errorf("%s reason = %q, want the Connector load failure, not a refusal of the name", k, got)
		}
	}

	for _, name := range []string{"bogus", "forgeonly"} {
		src, missing := buildDemandSources(rt, demandDocT(settings(name)), workKinds)
		if len(src) != 0 {
			t.Errorf("ISSUE_TRACKER=%s got sources %v", name, src)
		}
		want := fmt.Sprintf("unknown ISSUE_TRACKER %q (valid: github, forgejo, jira, local, fixture)", name)
		if name == "forgeonly" {
			want = fmt.Sprintf("%q is not a valid ISSUE_TRACKER (valid: github, forgejo, jira, local, fixture)", name)
		}
		for _, k := range workKinds {
			if got := missing[k]; !strings.Contains(got, want) {
				t.Errorf("ISSUE_TRACKER=%s %s reason = %q, want it to contain %q", name, k, got, want)
			}
		}
	}
}

// TestResolveChildSharedKnobs_ChoresReadTheRowsOwnNames pins that the Chore
// resolver reads the names of the row it is handed, document first and then
// the ambient env, rather than a fixed row's.
func TestResolveChildSharedKnobs_ChoresReadTheRowsOwnNames(t *testing.T) {
	clearKnobEnvT(t)
	t.Setenv("SYNTHETIC_EVERY", "2h")
	t.Setenv("SYNTHETIC_UNITS", "ambient")
	doc := &inputdoc.Document{Settings: map[string]string{"BASE_BRANCH": "main", "MAX_PARALLEL": "1", "SYNTHETIC_UNITS": "bugs"}}
	got, err := resolveChildSharedKnobs(doc)
	if err != nil {
		t.Fatal(err)
	}
	c := got.chores(dispatchkind.LedgerKnobs{Units: "SYNTHETIC_UNITS", Every: "SYNTHETIC_EVERY", Classes: "SYNTHETIC_CLASSES"})
	if c.Chores != "bugs" || c.Every != "2h" || c.Classes != "" {
		t.Errorf("chores(synthetic row) = %+v, want Chores=bugs (document), Every=2h (ambient), Classes empty", c)
	}
}

// TestResolveChildSharedKnobs_SecurityRowReadsItsOwnSources pins that the one
// per-row resolver serves the Security row (ADR 0083): its units knob carries
// the sources list, its classes knob the schema default, and its unnamed every knob "" rather
// than a stray ambient or schema value.
func TestResolveChildSharedKnobs_SecurityRowReadsItsOwnSources(t *testing.T) {
	got, err := resolveChildSharedKnobs(&inputdoc.Document{Settings: map[string]string{
		"BASE_BRANCH": "main", "MAX_PARALLEL": "1", "SECURITY_SOURCES": "dependency",
	}})
	if err != nil {
		t.Fatalf("resolveChildSharedKnobs() err = %v", err)
	}
	k := got.chores(dispatchkind.Security.Knobs)
	if k.Chores != "dependency" || k.Every != "" || k.Classes != "dependency=dependency-bump" {
		t.Errorf("security knobs = %+v, want Chores %q, no every, and the default allow-list", k, "dependency")
	}
	if k.SeverityFloor != "" || k.SeverityPriorities != "critical=agent-priority-critical high=agent-priority-high" {
		t.Errorf("security severity knobs = %q, %q, want every severity and the default priority map", k.SeverityFloor, k.SeverityPriorities)
	}
	if b := got.chores(dispatchkind.Butler.Knobs); b.Chores != "" {
		t.Errorf("butler chores = %q, want the Butler's own (empty) list", b.Chores)
	}
}
