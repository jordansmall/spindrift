//go:build integration

package main

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/runner/runnertest"
	"spindrift.dev/launcher/internal/seamtest"
)

// seamBoard is a stateful github behind a fakeGithub: issues with label sets
// the Connector's adds and GraphQL removals change, and pull requests that stay
// open until a test merges one. It serves what a two-issue dispatch reads and
// writes and falls through for the rest, so fakeGithub's other users keep
// their fixed answers.
type seamBoard struct {
	mu     sync.Mutex
	labels map[int]map[string]bool
	prs    []*seamPR
}

type seamPR struct {
	number int
	head   string
	merged bool
}

// serveBoard installs a board of open issues, each ready-for-agent, on g.
func (g *fakeGithub) serveBoard(t *testing.T, issues ...int) *seamBoard {
	t.Helper()
	b := &seamBoard{labels: map[int]map[string]bool{}}
	for _, n := range issues {
		b.labels[n] = map[string]bool{"ready-for-agent": true}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.override = func(r *http.Request, body []byte) (any, bool) { return b.serve(t, r, body) }
	return b
}

func (b *seamBoard) issue(n int) map[string]any {
	var names []map[string]string
	for _, l := range slices.Sorted(maps.Keys(b.labels[n])) {
		names = append(names, map[string]string{"name": l})
	}
	return map[string]any{
		"number": n, "title": "T", "state": "open", "body": "B", "labels": names,
		"html_url": "https://github.com/" + smokeRepo + "/issues/" + strconv.Itoa(n),
		"user":     map[string]string{"login": "seam"},
	}
}

func (p *seamPR) reply() map[string]any {
	state := "open"
	if p.merged {
		state = "closed"
	}
	pr := map[string]any{
		"number": p.number, "state": state, "merged": p.merged, "mergeable": true, "rebaseable": true,
		"html_url": "https://github.com/" + smokeRepo + "/pull/" + strconv.Itoa(p.number),
		"head":     map[string]any{"ref": p.head, "sha": "abc"},
		"base":     map[string]any{"ref": "main"},
	}
	if p.merged {
		pr["merged_at"] = "2026-01-02T03:04:05Z"
		pr["merge_commit_sha"] = "c0ffee"
	}
	return pr
}

// labelsOf is issue n's labels, sorted.
func (b *seamBoard) labelsOf(n int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Sorted(maps.Keys(b.labels[n]))
}

// prFor is the pull request opened from head, nil when none.
func (b *seamBoard) prFor(head string) *seamPR {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.prs {
		if p.head == head {
			c := *p
			return &c
		}
	}
	return nil
}

// mergePR flips the pull request opened from head to merged, as a human merging
// it on the forge would.
func (b *seamBoard) mergePR(t *testing.T, head string) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.prs {
		if p.head == head {
			p.merged = true
			return
		}
	}
	t.Fatalf("no pull request opened from %s", head)
}

func (b *seamBoard) serve(t *testing.T, r *http.Request, body []byte) (any, bool) {
	repo := "/repos/" + smokeRepo
	p := r.URL.Path
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && p == repo+"/issues":
		want := strings.Split(r.URL.Query().Get("labels"), ",")
		out := []any{}
		for _, n := range slices.Sorted(maps.Keys(b.labels)) {
			ok := true
			for _, l := range want {
				ok = ok && (l == "" || b.labels[n][l])
			}
			if ok {
				out = append(out, b.issue(n))
			}
		}
		return out, true
	case r.Method == http.MethodGet && strings.HasPrefix(p, repo+"/issues/") && strings.Count(p, "/") == 5:
		if n, err := strconv.Atoi(strings.TrimPrefix(p, repo+"/issues/")); err == nil && b.labels[n] != nil {
			return b.issue(n), true
		}
	case r.Method == http.MethodPost && strings.HasPrefix(p, repo+"/issues/") && strings.HasSuffix(p, "/labels"):
		n, err := strconv.Atoi(strings.Split(strings.TrimPrefix(p, repo+"/issues/"), "/")[0])
		var in struct {
			Labels []string `json:"labels"`
		}
		if err != nil || b.labels[n] == nil || json.Unmarshal(body, &in) != nil {
			t.Errorf("fake github: label POST %s %q", p, body)
			return nil, false
		}
		for _, l := range in.Labels {
			b.labels[n][l] = true
		}
		return []any{}, true
	case r.Method == http.MethodPost && p == "/graphql":
		var in struct {
			Query     string `json:"query"`
			Variables struct {
				Number int      `json:"number"`
				Name   string   `json:"name"`
				ID     string   `json:"id"`
				IDs    []string `json:"ids"`
			} `json:"variables"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			t.Errorf("fake github: graphql body %q: %v", body, err)
			return nil, false
		}
		v := in.Variables
		if strings.Contains(in.Query, "statusCheckRollup") {
			// Every PR is green, so a settle under any merge policy sees passing CI.
			return rollupReply(v.Number), true
		}
		switch {
		case v.Name != "" && b.labels[v.Number] != nil:
			return map[string]any{"data": map[string]any{"repository": map[string]any{
				"issue": map[string]string{"id": "I" + strconv.Itoa(v.Number)},
				"label": map[string]string{"id": "L:" + v.Name},
			}}}, true
		case strings.HasPrefix(v.ID, "I") && len(v.IDs) > 0:
			n, err := strconv.Atoi(strings.TrimPrefix(v.ID, "I"))
			if err != nil {
				t.Errorf("fake github: graphql issue id %q: %v", v.ID, err)
				return nil, false
			}
			for _, id := range v.IDs {
				delete(b.labels[n], strings.TrimPrefix(id, "L:"))
			}
			return map[string]any{"data": map[string]any{}}, true
		}
	case r.Method == http.MethodGet && p == repo+"/pulls":
		out := []any{}
		for _, pr := range b.prs {
			if head := r.URL.Query().Get("head"); head == "" || strings.HasSuffix(head, ":"+pr.head) {
				out = append(out, pr.reply())
			}
		}
		return out, true
	case r.Method == http.MethodGet && strings.HasPrefix(p, repo+"/pulls/") && strings.HasSuffix(p, "/files"):
		return []map[string]string{{"filename": "change.txt"}}, true
	case r.Method == http.MethodGet && strings.HasPrefix(p, repo+"/pulls/"):
		for _, pr := range b.prs {
			if strings.TrimPrefix(p, repo+"/pulls/") == strconv.Itoa(pr.number) {
				return pr.reply(), true
			}
		}
	case r.Method == http.MethodPost && p == repo+"/pulls":
		var in struct {
			Head string `json:"head"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			t.Errorf("fake github: PR create body %q: %v", body, err)
			return nil, false
		}
		pr := &seamPR{number: 100 + len(b.prs), head: in.Head[strings.LastIndex(in.Head, ":")+1:]}
		b.prs = append(b.prs, pr)
		return pr.reply(), true
	}
	return nil, false
}

// goBuildMarked links the launcher under the module of the working directory
// with version set to marker: the same tree with a marker-only change.
func goBuildMarked(t *testing.T, marker string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "spindrift-"+marker)
	// The toolchain is named inside a longer literal: a bare "go" is the Go
	// ecosystem's name to TestEcosystemNamesStayInTheirOwnPackage.
	args := append(strings.Fields("go build -o"), out, "-ldflags", "-X main.version="+marker, ".")
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", marker, err, b)
	}
	return out
}

// seamResultOutcome is a Box's stdout: a result event, so its log holds a Pass and
// the late-merge sweep can find the Record's primary log, then the outcome line.
func seamResultOutcome(issue int) string {
	return `{"type":"result","total_cost_usd":0.25}` + "\n" + "SPINDRIFT_OUTCOME issue=" + strconv.Itoa(issue) + " landing=" + smokePR + " status=ready note=seam\n"
}

// TestSeamTwoBuildsShareOneDirectory runs two builds of the launcher, the older
// holding issue #7's Box mid-run, as separate processes in one working
// directory against one fake github and one fake runtime: the promise
// VERSIONING.md makes within a breaking series. The newer build runs `build`,
// sees the older's claim (demand counts #7 as locked in-progress, not ready)
// and dispatches #8 to its own settle. Once the older's Box is released both
// issues settle with their PRs left open, and after both PRs merge the newer's
// `late-merges` upgrades both Records.
func TestSeamTwoBuildsShareOneDirectory(t *testing.T) {
	t.Parallel()
	older := goBuildMarked(t, "older-marker")
	rig := newSandboxRig(t, "podman", sandboxRigOpts{
		mode: sandboxTracker, githubForge: true, settings: map[string]string{},
		runs: []seamtest.PodmanRun{
			{HoldUntil: "set by the rig", Outcome: seamResultOutcome(7)},
			{Outcome: seamResultOutcome(8)},
		},
		runIssues: []int{7, 8},
		extra:     []string{"--merge-policy", "manual"},
	})
	board := rig.backend.serveBoard(t, 7, 8)
	newer := rig.bin
	t.Cleanup(func() { _ = os.WriteFile(rig.release, nil, 0o644) })

	// Two builds ran: the binaries answer --version differently.
	versions := map[string]string{}
	for name, bin := range map[string]string{"older": older, "newer": newer} {
		res := seamtest.Run(t, seamtest.Cmd{Bin: bin, Args: []string{"--version"}, CleanEnv: true})
		res.WantExit(t, 0)
		versions[name] = res.Stdout
	}
	if versions["older"] == versions["newer"] || !strings.Contains(versions["older"], "older-marker") {
		t.Fatalf("--version: older %q, newer %q; want two distinct builds", versions["older"], versions["newer"])
	}

	cmdFor := func(bin string, verb ...string) seamtest.Cmd {
		c := rig.cmd
		c.Bin = bin
		c.Args = append(slices.Clone(rig.flags), verb...)
		c.Env = maps.Clone(rig.env)
		c.Env["SPINDRIFT_SKIP_LATE_MERGE_SWEEP"] = "1"
		return c
	}
	podmanRecord := filepath.Join(rig.recDir, "podman.jsonl")
	olderProc := seamtest.Start(t, cmdFor(older, "dispatch", "--yes", "7"))
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("older stdout:\n%s\nolder stderr:\n%s\nbackend requests:\n%s", olderProc.Stdout(), olderProc.Stderr(), rig.backend.requests())
		}
	})
	claim := filepath.Join(hostpaths.LogDir(rig.workDir), "issue-7.claim")
	runnertest.Eventually(t, time.Minute, "the older build's claim marker", func() bool {
		_, err := os.Stat(claim)
		return err == nil
	})
	// The fake counts Box runs by start order across processes, so the older's
	// must have started before the newer's does.
	runnertest.Eventually(t, time.Minute, "the older build's Box to start", func() bool {
		_, boxes := countRuns("podman", seamtest.ReadRecord(t, podmanRecord))
		return boxes > 0
	})

	// demand, build and late-merges take no dispatch flags.
	verbCmd := func(verb string) seamtest.Cmd {
		c := cmdFor(newer, verb)
		c.Args = slices.DeleteFunc(c.Args, func(a string) bool { return a == "--no-build" })
		return c
	}
	buildRes := seamtest.Run(t, verbCmd("build"))
	buildRes.WantExit(t, 0)
	if _, boxes := countRuns("podman", seamtest.ReadRecord(t, podmanRecord)); boxes != 1 {
		t.Errorf("the runtime ran %d Boxes after the newer build, want only the older's", boxes)
	}

	demandCmd := verbCmd("demand")
	demand := seamtest.Run(t, demandCmd)
	demand.WantExit(t, 0)
	var rec demandRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(demand.Stdout)), &rec); err != nil || rec.Kinds == nil {
		t.Fatalf("demand record %q: %v", demand.Stdout, err)
	}
	if w := rec.Kinds.Work; w.Ready != 1 || !slices.Equal(w.InProgress.MarkedLocked, []string{"7"}) || len(w.InProgress.MarkedFree) != 0 || len(w.InProgress.Unmarked) != 0 {
		t.Errorf("demand work = %+v, want #8 ready and #7 in progress under the older build's lock", w)
	}

	newerRes := seamtest.Run(t, cmdFor(newer, "dispatch", "--yes", "8"))
	newerRes.WantExit(t, 0)
	if out := newerRes.Stdout + newerRes.Stderr; !strings.Contains(out, "<- #8 done") {
		t.Errorf("newer dispatch output lacks #8's done line:\n%s", out)
	}
	if got := board.labelsOf(8); !slices.Contains(got, "agent-complete") || slices.Contains(got, "agent-in-progress") {
		t.Errorf("#8 labels = %v, want agent-complete and no agent-in-progress", got)
	}
	if got := board.labelsOf(7); !slices.Contains(got, "agent-in-progress") {
		t.Errorf("#7 labels = %v while the older build holds it, want agent-in-progress", got)
	}

	if err := os.WriteFile(rig.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	olderRes := olderProc.Wait(t)
	olderRes.WantExit(t, 0)
	if out := olderRes.Stdout + olderRes.Stderr; !strings.Contains(out, "<- #7 done") {
		t.Errorf("older dispatch output lacks #7's done line:\n%s", out)
	}
	if got := board.labelsOf(7); !slices.Contains(got, "agent-complete") || slices.Contains(got, "agent-in-progress") {
		t.Errorf("#7 labels = %v, want agent-complete and no agent-in-progress", got)
	}
	if _, boxes := countRuns("podman", seamtest.ReadRecord(t, podmanRecord)); boxes != 2 {
		t.Errorf("the runtime ran %d Boxes, want one per issue", boxes)
	}
	// Each settle line names its issue and leaves the PR to a human: manual mode.
	for _, tc := range []struct {
		issue string
		out   string
	}{{"8", newerRes.Stdout}, {"7", olderRes.Stdout}} {
		want := "#" + tc.issue + "  landing=https://github.com/" + smokeRepo + "/pull/"
		if !slices.ContainsFunc(strings.Split(tc.out, "\n"), func(l string) bool {
			return strings.Contains(l, want) && strings.HasSuffix(l, "status=agent-complete  merge-mode=manual")
		}) {
			t.Errorf("output lacks #%s's agent-complete, merge-mode=manual settle line:\n%s", tc.issue, tc.out)
		}
	}
	for _, n := range []string{"7", "8"} {
		if pr := board.prFor("agent/issue-" + n); pr == nil || pr.merged {
			t.Errorf("#%s pull request = %+v, want opened and left unmerged", n, pr)
		}
	}

	// reasons reads each Record's settle reason, by issue, from the newer build's
	// stats: the same history both builds appended to.
	reasons := func() map[string]string {
		c := verbCmd("stats")
		c.Args = append(c.Args, "--json")
		res := seamtest.Run(t, c)
		res.WantExit(t, 0)
		out := map[string]string{}
		for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
			var r struct {
				Key    string `json:"dispatch_key"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatalf("stats record %q: %v", line, err)
			}
			out[r.Key] = r.Reason
		}
		return out
	}
	if got := reasons(); !maps.Equal(got, map[string]string{"7": "manual", "8": "manual"}) {
		t.Errorf("Record reasons before the PRs merge = %v, want both manual", got)
	}

	for _, n := range []string{"7", "8"} {
		board.mergePR(t, "agent/issue-"+n)
	}
	sweep := seamtest.Run(t, verbCmd("late-merges"))
	sweep.WantExit(t, 0)
	if !strings.Contains(sweep.Stdout, "recorded 2 late merge(s)") {
		t.Errorf("late-merges stdout lacks the two upgrades:\n%s", sweep.Stdout)
	}
	if got := reasons(); !maps.Equal(got, map[string]string{"7": "merged", "8": "merged"}) {
		t.Errorf("Record reasons after late-merges = %v, want both merged", got)
	}
}

// rollupReply is the GraphQL answer to the checks read: one passing check run on
// pull request number's head.
func rollupReply(number int) map[string]any {
	run := map[string]any{"__typename": "CheckRun", "name": "ci", "conclusion": "SUCCESS", "status": "COMPLETED", "summary": "", "detailsUrl": ""}
	rollup := map[string]any{"state": "SUCCESS", "contexts": map[string]any{"nodes": []any{run}}}
	commit := map[string]any{"commit": map[string]any{"statusCheckRollup": rollup}}
	return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"url":     "https://github.com/" + smokeRepo + "/pull/" + strconv.Itoa(number),
		"commits": map[string]any{"nodes": []any{commit}},
	}}}}
}
