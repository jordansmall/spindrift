//go:build integration

package promptassembly

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/seamtest"
	"spindrift.dev/launcher/internal/testutil/repopath"
)

// These tests are guards over the production rows and shipped prompts, so
// they read the Nix-rendered registry and prompts tree from the seam fixtures
// rather than a committed copy (a synthetic registry would make them vacuous).

// seamPrompts returns the Nix-rendered prompts dir and fragment registry,
// skipping the test when the seam fixtures are absent.
func seamPrompts(t *testing.T) (string, Registry) {
	t.Helper()
	reg, err := LoadRegistryFile(seamtest.Path(t, "fragments-registry.json"))
	if err != nil {
		t.Fatalf("LoadRegistryFile: %v", err)
	}
	return seamtest.Path(t, "prompts"), reg
}

func seamEnv(prompts string) Env {
	env := coveredEnv()
	env.PromptsDir = prompts
	return env
}

// copyPrompts copies prompts into a temp dir so a test can rewrite one file.
func copyPrompts(t *testing.T, prompts string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(prompts)); err != nil {
		t.Fatalf("CopyFS: %v", err)
	}
	return dir
}

// replaceInTree rewrites every file under dir containing old with old replaced
// by repl, and reports how many files changed.
func replaceInTree(t *testing.T, dir, old, repl string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(b), old) {
			return err
		}
		n++
		return os.WriteFile(path, []byte(strings.ReplaceAll(string(b), old, repl)), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAssembleNoDeprecationWarningFromShippedPrompts(t *testing.T) {
	prompts, reg := seamPrompts(t)
	env := seamEnv(prompts)
	result, err := Assemble(env, reg)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	warnings, err := Validate(env, result, nil)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %q, want none for the shipped prompts", warnings)
	}
}

// deprecatedEnvMatrix spans every axis a collapsed slot forks on: dispatch
// kind, tracker, signal carrier, code forge and the local PR-body opt-in.
func deprecatedEnvMatrix(prompts string) map[string]Env {
	trackers := []struct{ name, tracker, read, write, filer string }{
		{"github", "github", "GITHUB", "GITHUB", "GITHUB"},
		{"forgejo", "forgejo", "FORGEJO", "FORGEJO", "FORGEJO"},
		// A local tracker has no write axis, and its Filer rides github's arm.
		{"local", "local", "LOCAL", "", "GH"},
		{"jira-github-axes", "jira", "GITHUB", "GITHUB", "GITHUB"},
		{"jira", "jira", "JIRA", "GITHUB", "GITHUB"},
	}
	forges := []struct {
		name, backend            string
		outboxCapable, hostMedia bool
	}{
		{"github", "GH", true, false},
		{"forgejo", "FORGEJO", true, false},
		{"git", "GH", false, false},
		{"local", "GH", false, true},
	}
	kinds := []struct {
		name, kind string
		fixPass    int
	}{{"research", "research", 0}, {"work", "work", 0}, {"fix", "work", 1}}
	envs := map[string]Env{}
	for _, k := range kinds {
		for _, tr := range trackers {
			for _, carrier := range []string{"log", "socket"} {
				for _, f := range forges {
					for _, ref := range []bool{true, false} {
						env := seamEnv(prompts)
						env.DispatchKind, env.FixPass = k.kind, k.fixPass
						env.IssueTracker = tr.tracker
						env.TrackerAxisRead, env.TrackerAxisWrite, env.TrackerAxisFiler = tr.read, tr.write, tr.filer
						env.SignalCarrier = carrier
						env.CodeForge, env.ForgeBackend = f.name, f.backend
						env.OutboxRelayCapable, env.HostMediatedRemote = f.outboxCapable, f.hostMedia
						env.LocalIssueReference = ref
						env.FilerEnabled = true
						env.AgentsJSONTemplate = `{"scout":{"model":"x"},"filer":{"model":"x"}}`
						env.AgentsPromptFiles = `{"scout":"scout-prompt.md","filer":"filer-prompt.md"}`
						envs[fmt.Sprintf("%s/%s/%s/%s/ref=%v", k.name, tr.name, carrier, f.name, ref)] = env
					}
				}
			}
		}
	}
	return envs
}

// assembleAll assembles every env against the tree at dir.
func assembleAll(reg Registry, envs map[string]Env, dir string) (map[string]Result, error) {
	out := make(map[string]Result, len(envs))
	for name, env := range envs {
		env.PromptsDir = dir
		r, err := Assemble(env, reg)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = r
	}
	return out, nil
}

func sameRender(a, b Result) bool { return a.Prompt == b.Prompt && a.AgentsJSON == b.AgentsJSON }

// An override naming all of a slot's deprecated vars together renders, in
// every environment, as the shipped slot or as empty, so a legacy override
// never fills the slot twice, and as the shipped slot wherever any one of them
// stands in alone. Each such var on its own renders as the slot or as empty in
// every environment, and stands in for the slot in at least one. A deprecated
// row's replacement is its slot, so rows are grouped by it. Only the merged
// tree carries the Connector-owned jira folder.
func TestAssembleDeprecatedVarsRenderAsTheirSlot(t *testing.T) {
	_, reg := seamPrompts(t)
	prompts := repopath.MergedPromptsDir(t)
	envs := deprecatedEnvMatrix(prompts)
	shipped, err := assembleAll(reg, envs, prompts)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	var slots []string
	bySlot := map[string][]string{}
	for _, row := range removedFragmentVars {
		if row.severity != severityDeprecated {
			continue
		}
		if _, ok := bySlot[row.replacement]; !ok {
			slots = append(slots, row.replacement)
		}
		bySlot[row.replacement] = append(bySlot[row.replacement], row.name)
	}
	for _, replacement := range slots {
		t.Run(replacement, func(t *testing.T) {
			t.Parallel()
			slot := "${" + replacement + "}"
			dir := copyPrompts(t, prompts)
			if replaceInTree(t, dir, slot, "") == 0 {
				t.Fatalf("no shipped prompt file uses %s", slot)
			}
			emptied, err := assembleAll(reg, envs, dir)
			if err != nil {
				t.Fatalf("Assemble (emptied): %v", err)
			}

			// The per-var subtests run serially (not t.Parallel) so standsIn is
			// complete before the group check reads it.
			standsIn := map[string]bool{}
			for _, varName := range bySlot[replacement] {
				t.Run(varName, func(t *testing.T) {
					old := "${" + varName + "}"
					dir := copyPrompts(t, prompts)
					replaceInTree(t, dir, slot, old)
					got, err := assembleAll(reg, envs, dir)
					if err != nil {
						t.Fatalf("Assemble (override): %v", err)
					}
					rendered := false
					for name, r := range got {
						switch {
						case sameRender(r, shipped[name]):
							if !sameRender(shipped[name], emptied[name]) {
								rendered = true
								standsIn[name] = true
							}
						case !sameRender(r, emptied[name]):
							t.Errorf("%s: %s renders neither as %s nor as empty", name, old, slot)
						}
					}
					if !rendered {
						t.Errorf("%s never stands in for %s in any environment", old, slot)
					}
				})
			}
			// A failed subtest leaves standsIn incomplete and weakens the group check.
			if t.Failed() {
				return
			}

			var all strings.Builder
			for _, name := range bySlot[replacement] {
				all.WriteString("${" + name + "}")
			}
			dir = copyPrompts(t, prompts)
			replaceInTree(t, dir, slot, all.String())
			got, err := assembleAll(reg, envs, dir)
			if err != nil {
				t.Fatalf("Assemble (group): %v", err)
			}
			for name, r := range got {
				switch {
				case standsIn[name] && !sameRender(r, shipped[name]):
					t.Errorf("%s: %s renders differently from %s where a var stands in", name, all.String(), slot)
				case !sameRender(r, shipped[name]) && !sameRender(r, emptied[name]):
					t.Errorf("%s: %s renders neither as %s nor as empty", name, all.String(), slot)
				}
			}
		})
	}
}
