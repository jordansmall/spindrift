package nuget_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/nuget"
)

const nestedNuGetConfig = `<?xml version="1.0" encoding="utf-8"?>
<configuration>
<packageSources>
  <clear />
  <add key="nuget.org" value="https://api.nuget.org/v3/index.json" />
  <add key="Private" value="https://artifactory.example.test/artifactory/api/nuget/v3/nuget/index.json" protocolVersion="3" />
</packageSources>
<packageSourceCredentials>
  <Private>
    <add key="Username" value="synth" />
    <add key="ClearTextPassword" value="not-a-secret" />
  </Private>
</packageSourceCredentials>
</configuration>
`

const solutionConfig = "src/Acme.Widgets/nuget.config"

func emptyRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init")
	gitIn(t, dir, "config", "user.email", "test@example.com")
	gitIn(t, dir, "config", "user.name", "Test")
	return dir
}

func commitFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	writeFile(t, dir, rel, content)
	gitIn(t, dir, "add", rel)
	gitIn(t, dir, "commit", "-m", "add "+rel)
}

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func skipWorktree(t *testing.T, dir, rel string) bool {
	t.Helper()
	return strings.HasPrefix(gitIn(t, dir, "ls-files", "-v", "--", rel), "S ")
}

// bindNuGet applies the in-tree binding to every row BoundInTreeRows yields,
// as the Box's bind step does, and returns the bound paths.
func bindNuGet(t *testing.T, dir string) []string {
	t.Helper()
	rows, err := bindregistry.BoundInTreeRows(dir, nuget.Strategy)
	if err != nil {
		t.Fatalf("BoundInTreeRows: %v", err)
	}
	rewrites := []bindregistry.HostRewrite{{UpstreamHost: "artifactory.example.test", LocalURL: "http://127.0.0.1:27182/r0"}}
	var bound []string
	for _, row := range rows {
		if _, err := bindregistry.ApplyInTreeBinding(dir, row, rewrites); err != nil {
			t.Fatalf("ApplyInTreeBinding %s: %v", row.InTreeConfigPath, err)
		}
		bound = append(bound, row.InTreeConfigPath)
	}
	return bound
}

func revertNuGet(t *testing.T, dir string) string {
	t.Helper()
	var out bytes.Buffer
	rows := bindregistry.InTreeBindings([]ecosystem.Strategy{nuget.Strategy})
	if failed := bindregistry.RevertInTreeBindings(dir, rows, "who", &out); failed {
		t.Fatalf("RevertInTreeBindings failed: %s", out.String())
	}
	return out.String()
}

func assertBound(t *testing.T, dir, rel string) {
	t.Helper()
	got := readFile(t, dir, rel)
	if strings.Contains(got, "artifactory.example.test") || !strings.Contains(got, "127.0.0.1:27182/r0") ||
		!strings.Contains(got, `allowInsecureConnections="true"`) || strings.Contains(got, "ClearTextPassword") {
		t.Errorf("%s not rewritten:\n%s", rel, got)
	}
	if !skipWorktree(t, dir, rel) {
		t.Errorf("%s: skip-worktree bit not set", rel)
	}
}

func assertReverted(t *testing.T, dir, rel string) {
	t.Helper()
	if got := readFile(t, dir, rel); got != nestedNuGetConfig {
		t.Errorf("%s after revert:\n%s\nwant the committed bytes", rel, got)
	}
	if skipWorktree(t, dir, rel) {
		t.Errorf("%s: skip-worktree bit still set after revert", rel)
	}
}

// Issue #7682: the config beside the solution, with none at the repo root,
// is the file NuGet reads, so it is the one bound and restored.
func TestNestedConfig_BoundAndRevertedWithNoRootConfig(t *testing.T) {
	dir := emptyRepo(t)
	commitFile(t, dir, solutionConfig, nestedNuGetConfig)

	if bound := bindNuGet(t, dir); len(bound) != 1 || bound[0] != solutionConfig {
		t.Fatalf("bound = %v, want only %s (no root placeholder)", bound, solutionConfig)
	}
	assertBound(t, dir, solutionConfig)

	revertNuGet(t, dir)
	assertReverted(t, dir, solutionConfig)
}

func TestNestedConfig_RootAndNestedAreBothBoundAndReverted(t *testing.T) {
	dir := emptyRepo(t)
	commitFile(t, dir, "nuget.config", nestedNuGetConfig)
	commitFile(t, dir, solutionConfig, nestedNuGetConfig)

	bindNuGet(t, dir)
	assertBound(t, dir, "nuget.config")
	assertBound(t, dir, solutionConfig)

	out := revertNuGet(t, dir)
	assertReverted(t, dir, "nuget.config")
	assertReverted(t, dir, solutionConfig)
	if got := strings.Count(out, "restored and un-hidden"); got != 2 {
		t.Errorf("restored lines = %d, want 2: %q", got, out)
	}
}

func TestNestedConfig_UntrackedAndSymlinkedAreNeverBound(t *testing.T) {
	dir := emptyRepo(t)
	outside := filepath.Join(t.TempDir(), "outside.config")
	if err := os.WriteFile(outside, []byte(nestedNuGetConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linked", "nuget.config")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "linked/nuget.config")
	gitIn(t, dir, "commit", "-m", "add a symlinked config")
	writeFile(t, dir, solutionConfig, nestedNuGetConfig)

	bound := bindNuGet(t, dir)

	if len(bound) != 1 || bound[0] != "nuget.config" {
		t.Errorf("bound = %v, want only the root placeholder", bound)
	}
	if got := readFile(t, dir, solutionConfig); got != nestedNuGetConfig {
		t.Errorf("untracked nested config changed:\n%s", got)
	}
	if got, _ := os.ReadFile(outside); string(got) != nestedNuGetConfig {
		t.Errorf("file behind the symlink changed:\n%s", got)
	}
}
