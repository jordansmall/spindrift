package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/seambundle"
	"spindrift.dev/launcher/internal/seamtest"
)

const nocheckoutPR = "https://github.com/owner/repo/pull/9"

// useFakeForge makes the shipped github, forgejo and git rows build one shared
// Fake in place of their Connector-backed adapters, keeping every other part of
// each row (descriptor, validation, seeding) as shipped. seed fills the Fake
// the first time a row builds it, once the run's dispatch labels are known.
func useFakeForge(t *testing.T, seed func(*forge.Fake, forge.DispatchLabels)) (built func() *forge.Fake) {
	t.Helper()
	var once sync.Once
	var f *forge.Fake
	get := func(sh backendkit.Shared) *forge.Fake {
		once.Do(func() {
			f = forge.NewFake(sh.Labels)
			f.VerdictLabels = sh.VerdictLabels
			seed(f, sh.Labels)
		})
		return f
	}
	ss := backendkit.Strategies()
	for i := range ss {
		if !slices.Contains([]string{"github", "forgejo", "git"}, ss[i].Name) {
			continue
		}
		if ss[i].NewIssueTracker != nil {
			ss[i].NewIssueTracker = func(sh backendkit.Shared, _ backendkit.Lookup) (forge.IssueTracker, error) {
				return get(sh), nil
			}
		}
		if ss[i].NewCodeForge != nil {
			ss[i].NewCodeForge = func(sh backendkit.Shared, _ backendkit.Lookup, _ forge.SanitizedParent, _ forge.IssueTracker) (forge.CodeForge, error) {
				return get(sh).AsGithub(), nil
			}
		}
	}
	t.Cleanup(backendkit.ReplaceRegistryForTest(ss))
	return func() *forge.Fake { return f }
}

// recordingGit puts a git on PATH that appends "<cwd>\t<argv>" to the returned
// log, then runs the real git.
func recordingGit(t *testing.T) (log string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir, log := t.TempDir(), filepath.Join(t.TempDir(), "git.log")
	script := "#!/bin/sh\nprintf '%s\\t%s\\n' \"$PWD\" \"$*\" >>'" + log + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// gitNamingDir returns the recorded git invocations that read dir as a repo:
// run with dir as the effective cwd (-C wins over the real one), or pointed
// at it with --git-dir or --work-tree. The checkout probe itself is the one
// that may, and `init` makes a repo elsewhere rather than reading cwd.
func gitNamingDir(t *testing.T, log, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var bad []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		cwd, args, _ := strings.Cut(line, "\t")
		if args == "-C "+dir+" rev-parse --show-toplevel" || strings.HasPrefix(args, "init ") {
			continue
		}
		target, gitDir := cwd, false
		var named []string
		argv := strings.Fields(args)
		for i, a := range argv {
			var v string
			switch {
			case a == "-C" && i+1 < len(argv):
				target = argv[i+1]
			case (a == "--git-dir" || a == "--work-tree") && i+1 < len(argv):
				v = argv[i+1]
			case strings.HasPrefix(a, "--git-dir=") || strings.HasPrefix(a, "--work-tree="):
				_, v, _ = strings.Cut(a, "=")
			}
			if strings.HasPrefix(a, "--git-dir") {
				gitDir = true
			}
			if v != "" {
				named = append(named, strings.TrimSuffix(v, "/.git"))
			}
		}
		if !gitDir {
			named = append(named, target)
		}
		if slices.Contains(named, dir) {
			bad = append(bad, line)
		}
	}
	return bad
}

// The legs below seed the one fake forge and say what the Box does, per verb.
// A plain directory holds no checkout, so a run that reached for one would fail
// or name the directory to git or nix.
func TestVerbsRunInANonCheckoutDirectory(t *testing.T) {
	forges := []struct{ name, tracker string }{
		{"github", "github"},
		{"forgejo", "forgejo"},
		// The git forge is no tracker, so a github one pairs with it.
		{"git", "github"},
	}
	type leg struct {
		argv []string
		// seed fills the fake forge; runs scripts the Box, given the directory.
		seed func(t *testing.T, f *forge.Fake, l forge.DispatchLabels, dir string)
		runs func(dir string) []seamtest.PodmanRun
		// settled is the one label issue 7 ends with, for a verb that works it.
		settled string
	}
	protect := func(f *forge.Fake, l forge.DispatchLabels) {
		f.SetBranchProtected("main", true)
		for _, name := range l.AllLabels() {
			_ = f.CreateLabel(name, "", "")
		}
	}
	work := func(t *testing.T, f *forge.Fake, l forge.DispatchLabels, dir string) {
		f.SetIssue(forge.Issue{Number: "7", Title: "T", Body: "B", Labels: []string{l.Dispatchable}})
		f.CreateDraftPRURL = nocheckoutPR
		f.CommitSubjectsResult = []string{"change"}
		f.SetCheckStates(nocheckoutPR, []forge.RollupState{forge.StatePending, forge.StateSuccess, forge.StateSuccess})
	}
	bundle := filepath.Join(t.TempDir(), "bundle")
	if err := os.WriteFile(bundle, []byte("bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
	workRuns := func(dir string) []seamtest.PodmanRun {
		return []seamtest.PodmanRun{{
			Outcome: "SPINDRIFT_OUTCOME issue=7 landing=" + nocheckoutPR + " status=ready note=x\n",
			Files:   map[string]string{filepath.Join(hostpaths.OutboxDir(dir, "7"), seambundle.FileName): bundle},
		}}
	}
	legs := []leg{
		{argv: []string{"dispatch"}, seed: work, runs: workRuns, settled: "agent-complete"},
		{argv: []string{"dispatch", "--no-build"}, seed: work, runs: workRuns, settled: "agent-complete"},
		{argv: []string{"research"}, seed: func(t *testing.T, f *forge.Fake, l forge.DispatchLabels, dir string) {
			f.SetIssue(forge.Issue{Number: "7", Title: "T", Body: "B", Labels: []string{forge.ResearchDispatchLabels().Dispatchable}})
		}, runs: func(string) []seamtest.PodmanRun {
			return []seamtest.PodmanRun{{
				Outcome: "SPINDRIFT_OUTCOME issue=7 landing=none status=recommend note=x\n",
				Comment: "verdict: recommend\n",
			}}
		}, settled: forge.ResearchVerdictLabels().Label(forge.Recommend)},
		{argv: []string{"recover"}, seed: func(t *testing.T, f *forge.Fake, l forge.DispatchLabels, dir string) {
			work(t, f, l, dir)
			f.SetIssue(forge.Issue{Number: "7", Labels: []string{l.Failed}})
			outbox := hostpaths.OutboxDir(dir, "7")
			if err := os.MkdirAll(outbox, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(outbox, seambundle.FileName), []byte("bundle"), 0o644); err != nil {
				t.Fatal(err)
			}
			logDir := dispatch.HostLogDirFor(dir)
			if err := os.MkdirAll(logDir, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string]string{
				"issue-7.run-lineage": "",
				"issue-7.log":         "SPINDRIFT_OUTCOME: issue=7 landing=agent/issue-7 status=ready\n",
			} {
				if err := os.WriteFile(filepath.Join(logDir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}, settled: "agent-complete"},
		{argv: []string{"build"}},
		{argv: []string{"doctor"}},
		{argv: []string{"demand"}},
		{argv: []string{"late-merges"}},
	}
	for _, f := range forges {
		for _, l := range legs {
			t.Run(f.name+"/"+strings.Join(l.argv, " "), func(t *testing.T) {
				plain, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				built := useFakeForge(t, func(ff *forge.Fake, labels forge.DispatchLabels) {
					protect(ff, labels)
					if l.seed != nil {
						l.seed(t, ff, labels, plain)
					}
				})
				gitLog := recordingGit(t)
				fakes := seamtest.InstallFakes(t, "podman", "nix")
				nixLog := filepath.Join(t.TempDir(), "nix.jsonl")
				var runs []seamtest.PodmanRun
				if l.runs != nil {
					runs = l.runs(plain)
				}
				for tool, cfg := range map[string]any{
					"nix":    seamtest.NixConfig{Record: nixLog},
					"podman": seamtest.PodmanConfig{Record: filepath.Join(t.TempDir(), "podman.jsonl"), ImagePresent: true, Runs: runs},
				} {
					for k, v := range seamtest.WriteFakeConfig(t, tool, cfg) {
						t.Setenv(k, v)
					}
				}
				t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))

				setKnob(t, "REPO_SLUG", "owner/repo")
				setKnob(t, "GIT_USER_NAME", "Test")
				setKnob(t, "GIT_USER_EMAIL", "test@example.com")
				setKnob(t, "BASE_BRANCH", "main")
				setKnob(t, "MERGE_MODE", "immediate")
				setKnob(t, "MERGE_POLL_INTERVAL", "1")
				setKnob(t, "BOX_SIGNAL_CARRIER", "log")
				setKnob(t, "ISSUE_TRACKER", f.tracker)
				setKnob(t, "CODE_FORGE", f.name)
				if f.name == "git" {
					setKnob(t, "CODE_FORGE_REMOTE_URL", mustSeedableCheckout(t))
				}
				t.Setenv("GH_TOKEN", "test-token")
				t.Setenv("FORGEJO_TOKEN", "test-token")
				t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "test-oauth-token")
				setRunner(t, "podman", "oci")
				setArtifact(t, "CONNECTOR_SANDBOX_IMAGE_TAG", "spindrift-connector-sandbox:test")
				t.Chdir(plain)

				var stdout, stderr bytes.Buffer
				code := mainRunKnobsAsFlags(t, l.argv, &stdout, &stderr)
				if code != 0 {
					t.Fatalf("exit = %d, want 0; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
				}
				if l.settled != "" {
					iss, err := built().Issue("7")
					if err != nil {
						t.Fatal(err)
					}
					if want := l.settled; !slices.Equal(iss.Labels, []string{want}) {
						t.Errorf("issue 7 labels = %q, want only %q: the run did not settle it", iss.Labels, want)
					}
				}
				if bad := gitNamingDir(t, gitLog, plain); len(bad) > 0 {
					t.Errorf("git read the working directory as a repo: %q", bad)
				}
				if calls := seamtest.ReadRecord(t, nixLog); len(calls) > 0 {
					t.Errorf("nix was invoked; no verb should need it here: %q", calls)
				}
			})
		}
	}
}
