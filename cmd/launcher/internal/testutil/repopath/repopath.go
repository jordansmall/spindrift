// Package repopath names, by absolute path, the on-disk test fixtures more
// than one package reads. It must stay stdlib-only (pinned by its test):
// packages testutil cannot serve without an import cycle import it.
package repopath

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// findModuleDir returns the nearest ancestor of start (inclusive) holding a go.mod.
func findModuleDir(start string) (string, error) {
	for dir := start; ; {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod found above %s", start)
		}
		dir = parent
	}
}

// moduleDir walks up from the working directory rather than using
// runtime.Caller, whose paths are module-relative under -trimpath. The first
// call's cwd is cached, so call repopath before any chdir.
var moduleDir = sync.OnceValue(func() string {
	wd, err := os.Getwd()
	if err != nil {
		panic(fmt.Sprintf("repopath: getwd: %v", err))
	}
	dir, err := findModuleDir(wd)
	if err != nil {
		panic("repopath: " + err.Error())
	}
	return dir
})

// PromptsDir is the repo-root templates/default/prompts directory.
func PromptsDir() string {
	return filepath.Join(moduleDir(), "..", "..", "templates", "default", "prompts")
}

func promptassemblyTestdata(name string) string {
	return filepath.Join(moduleDir(), "internal", "promptassembly", "testdata", name)
}

// ForbiddenMarkersJSON is internal/promptassembly/testdata/forbidden-markers.json.
func ForbiddenMarkersJSON() string { return promptassemblyTestdata("forbidden-markers.json") }

// ValidateMarkersJSON is internal/promptassembly/testdata/validate-markers.json.
func ValidateMarkersJSON() string { return promptassemblyTestdata("validate-markers.json") }

// PromptAssemblyGoldenDir is internal/promptassembly/testdata/prompt-assembly-golden:
// the committed prompt bytes the promptassembly golden test pins.
func PromptAssemblyGoldenDir() string {
	return promptassemblyTestdata("prompt-assembly-golden")
}

// MergedPromptsDir is PromptsDir with every connectors/<name>/fragments tree
// overlaid onto its fragments/ in a fresh temp dir, the layout the Box image
// bakes. A prompt rendering a Connector-shipped fragment needs it.
func MergedPromptsDir(tb testing.TB) string {
	tb.Helper()
	dst := tb.TempDir()
	if err := copyTree(PromptsDir(), dst); err != nil {
		tb.Fatalf("repopath: copy prompts: %v", err)
	}
	dirs, err := filepath.Glob(filepath.Join(moduleDir(), "..", "..", "connectors", "*", "fragments"))
	if err != nil {
		tb.Fatalf("repopath: glob connector fragments: %v", err)
	}
	for _, dir := range dirs {
		if err := copyTree(dir, filepath.Join(dst, "fragments")); err != nil {
			tb.Fatalf("repopath: overlay %s: %v", dir, err)
		}
	}
	return dst
}

// copyTree copies the regular files under src into dst, creating directories.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0o644)
	})
}
