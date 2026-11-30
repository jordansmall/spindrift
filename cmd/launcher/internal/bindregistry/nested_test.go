package bindregistry

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
)

// boundRow is the first row BoundInTreeRows binds, for tests of a row that
// binds exactly one file.
func boundRow(t *testing.T, repoDir string, row ecosystem.Strategy) ecosystem.Strategy {
	t.Helper()
	rows, err := BoundInTreeRows(repoDir, row)
	if err != nil {
		t.Fatalf("BoundInTreeRows: %v", err)
	}
	return rows[0]
}

func TestBoundInTreeRows_NestedConfigsOnly(t *testing.T) {
	dir := newTestRepo(t)
	writeConfig(t, dir, "sub/first.cfg", "x\n", true)
	writeConfig(t, dir, "sub/second.cfg", "x\n", true)
	writeConfig(t, dir, "second.cfg", "x\n", true)

	t.Run("a row without NestedConfigs binds only the root", func(t *testing.T) {
		rows, err := BoundInTreeRows(dir, synthetic.Spellings("flat", "first.cfg", "second.cfg"))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].InTreeConfigPath != "second.cfg" {
			t.Errorf("rows = %v, want only second.cfg", paths(rows))
		}
	})
	t.Run("a NestedConfigs row binds the first spelling per directory", func(t *testing.T) {
		row := synthetic.Spellings("nested", "first.cfg", "second.cfg")
		row.NestedConfigs = true
		rows, err := BoundInTreeRows(dir, row)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(paths(rows), ","); got != "second.cfg,sub/first.cfg" {
			t.Errorf("bound = %s, want second.cfg,sub/first.cfg", got)
		}
	})
}

func assertReverted(t *testing.T, dir, rel, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != want {
		t.Errorf("%s after revert:\n%s\nwant the committed bytes", rel, b)
	}
	if skipWorktreeSet(t, dir, rel) {
		t.Errorf("%s: skip-worktree bit still set after revert", rel)
	}
}

func TestRevertInTreeBindings_NestedCoversEverySpelling(t *testing.T) {
	dir := newTestRepo(t)
	row := synthetic.Spellings("nested", "first.cfg", "second.cfg")
	row.NestedConfigs = true
	writeConfig(t, dir, "sub/first.cfg", spellingsOriginal, true)
	writeConfig(t, dir, "sub/second.cfg", spellingsOriginal, true)
	// Tag the spelling that is not the per-directory first, as an agent
	// that bound a second spelling mid-run would leave it.
	runGit(t, dir, "update-index", "--skip-worktree", "sub/second.cfg")
	if err := os.WriteFile(filepath.Join(dir, "sub/second.cfg"), []byte("rewritten\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if failed := RevertInTreeBindings(dir, []ecosystem.Strategy{row}, "who", &out); failed {
		t.Fatalf("RevertInTreeBindings failed: %s", out.String())
	}
	assertReverted(t, dir, "sub/second.cfg", spellingsOriginal)
}

func TestRevertInTreeBindings_FlatRowIgnoresATaggedNestedSpelling(t *testing.T) {
	dir := newTestRepo(t)
	row := synthetic.Spellings("flat", "first.cfg")
	writeConfig(t, dir, "sub/first.cfg", spellingsOriginal, true)
	runGit(t, dir, "update-index", "--skip-worktree", "sub/first.cfg")

	var out bytes.Buffer
	if failed := RevertInTreeBindings(dir, []ecosystem.Strategy{row}, "who", &out); failed {
		t.Fatalf("failed: %s", out.String())
	}
	if !skipWorktreeSet(t, dir, "sub/first.cfg") {
		t.Error("a root-only row cleared a nested spelling's bit")
	}
}

func paths(rows []ecosystem.Strategy) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.InTreeConfigPath)
	}
	return out
}

func TestTrackedRegularFiles(t *testing.T) {
	dir := newTestRepo(t)
	writeConfig(t, dir, "a/b.cfg", "x\n", true)
	writeConfig(t, dir, "untracked.cfg", "x\n", false)

	got, err := TrackedRegularFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "a/b.cfg") || slices.Contains(got, "untracked.cfg") {
		t.Errorf("TrackedRegularFiles = %v, want a/b.cfg and not untracked.cfg", got)
	}

	t.Run("a subdirectory lists paths relative to itself", func(t *testing.T) {
		got, err := TrackedRegularFiles(filepath.Join(dir, "a"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, []string{"b.cfg"}) {
			t.Errorf("TrackedRegularFiles(a) = %v, want [b.cfg]", got)
		}
	})
	t.Run("outside a work tree lists nothing", func(t *testing.T) {
		got, err := TrackedRegularFiles(t.TempDir())
		if err != nil || got != nil {
			t.Errorf("TrackedRegularFiles = %v, %v, want nil, nil", got, err)
		}
	})
	t.Run("a corrupt index is an error", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := TrackedRegularFiles(dir); err == nil {
			t.Fatal("want an error for a corrupt index, got nil")
		}
	})
}
