package registrydiscover

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/testutil"
)

const (
	nestedName   = "nested.cfg"
	nestedConfig = "src/app/" + nestedName
	nestedHost   = "nested.example.test"
)

func declFor(host string) string { return "a = https://" + host + "/repo\n" }

var nestedRows = []ecosystem.Strategy{synthetic.Nested("nested", nestedName, "nested.ini")}

// A config in a subdirectory, nothing at the repo root.
func nestedConfigRepo(t *testing.T) string {
	t.Helper()
	return gitRepo(t, map[string]string{nestedConfig: declFor(nestedHost)})
}

// gitRepo is a fresh work tree with every file added to the index: a nested
// config only counts once git tracks it.
func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	testutil.GitRun(t, dir, "init", "-q")
	for rel, body := range files {
		testutil.WriteFixture(t, dir, rel, body)
	}
	testutil.GitRun(t, dir, "add", "-A")
	return dir
}

func TestExtract_NestedConfigsReadsSubdirectoryConfig(t *testing.T) {
	decls, notes, err := Extract(nestedConfigRepo(t), nestedRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(notes) != 0 || len(decls) != 1 {
		t.Fatalf("Extract = %+v, %+v, want one declaration and no notes", decls, notes)
	}
	d := decls[0]
	if d.Host != nestedHost || d.ConfigPath != nestedConfig || d.Ecosystem != nestedRows[0].Name {
		t.Errorf("declaration = %+v, want host %s from %s", d, nestedHost, nestedConfig)
	}
	if want := "https://" + nestedHost + "/repo"; d.UpstreamBaseURL != want {
		t.Errorf("UpstreamBaseURL = %q, want %q", d.UpstreamBaseURL, want)
	}
}

func TestExtract_NestedConfigsUnionsRootFirstThenNestedSorted(t *testing.T) {
	dir := gitRepo(t, map[string]string{
		nestedName:            declFor("root.example.test"),
		"src/b/" + nestedName: declFor("b.example.test"),
		"src/a/" + nestedName: declFor("a.example.test"),
	})

	decls, _, err := Extract(dir, nestedRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	want := []struct{ host, path string }{
		{"root.example.test", nestedName},
		{"a.example.test", "src/a/" + nestedName},
		{"b.example.test", "src/b/" + nestedName},
	}
	if len(decls) != len(want) {
		t.Fatalf("declarations = %+v, want %d", decls, len(want))
	}
	for i, w := range want {
		if decls[i].Host != w.host || decls[i].ConfigPath != w.path {
			t.Errorf("decls[%d] = %s from %s, want %s from %s", i, decls[i].Host, decls[i].ConfigPath, w.host, w.path)
		}
	}
}

func TestExtract_NestedConfigsIgnoresSymlinksAndGitDir(t *testing.T) {
	outside := t.TempDir()
	testutil.WriteFixture(t, outside, nestedName, declFor("outside.example.test"))

	dir := gitRepo(t, map[string]string{"src/real/" + nestedName: declFor("real.example.test")})
	testutil.WriteFixture(t, dir, ".git/hooks/"+nestedName, declFor("git.example.test"))
	for _, d := range []string{"linked", "alias"} {
		if err := os.MkdirAll(filepath.Join(dir, "src", d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, nestedName), filepath.Join(dir, "src", "linked", nestedName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "src", "real", nestedName), filepath.Join(dir, "src", "alias", nestedName)); err != nil {
		t.Fatal(err)
	}
	testutil.GitRun(t, dir, "add", "-A")

	decls, _, err := Extract(dir, nestedRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(decls) != 1 || decls[0].Host != "real.example.test" {
		t.Errorf("declarations = %+v, want only real.example.test", decls)
	}
}

func TestExtract_NestedConfigsOffFindsNoSubdirectoryConfig(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteFixture(t, dir, "sub/"+spellingFirst, firstDecl)

	decls, notes, err := Extract(dir, spellingRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(decls) != 0 || len(notes) != 0 {
		t.Errorf("Extract = %+v, %+v, want nothing", decls, notes)
	}
}

func TestDiscover_NestedConfigProposesRoute(t *testing.T) {
	routes, report, err := Discover(nestedConfigRepo(t), nestedRows, nil, noMatch, probeAs("bearer"))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(routes) != 1 || routes[0].MatchHost != nestedHost {
		t.Fatalf("routes = %+v, want one route for %s", routes, nestedHost)
	}
	if !slices.Equal(routes[0].ConfigPaths, []string{nestedConfig}) {
		t.Errorf("ConfigPaths = %v, want [%s]", routes[0].ConfigPaths, nestedConfig)
	}
	if len(report.NoRegistry) != 0 {
		t.Errorf("report.NoRegistry = %+v, want none", report.NoRegistry)
	}
}

// A host declared in two configs lists both, and a config declaring it twice
// lists once.
func TestDiscover_RouteConfigPathsListsEveryDeclaringConfig(t *testing.T) {
	const other = "src/other/" + nestedName
	dir := gitRepo(t, map[string]string{
		nestedConfig: declFor(nestedHost) + declFor(nestedHost),
		other:        declFor(nestedHost),
	})
	routes, _, err := Discover(dir, nestedRows, nil, noMatch, probeAs("bearer"))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(routes) != 1 || !slices.Equal(routes[0].ConfigPaths, []string{nestedConfig, other}) {
		t.Errorf("routes = %+v, want one route with ConfigPaths [%s %s]", routes, nestedConfig, other)
	}
}

// A nested config naming nothing usable surfaces in the report under its real
// path.
func TestDiscover_NestedConfigNoteNamesNestedPath(t *testing.T) {
	dir := gitRepo(t, map[string]string{nestedConfig: "a = ftp://unusable.example.test/repo\n"})
	routes, report, err := Discover(dir, nestedRows, nil, noMatch, probeAs("bearer"))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(routes) != 0 || len(report.NoRegistry) != 1 || report.NoRegistry[0].ConfigPath != nestedConfig {
		t.Errorf("routes = %+v, NoRegistry = %+v, want a note for %s", routes, report.NoRegistry, nestedConfig)
	}
}

func assertNoDecls(t *testing.T, dir string) {
	t.Helper()
	decls, notes, err := Extract(dir, nestedRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(decls) != 0 || len(notes) != 0 {
		t.Errorf("Extract = %+v, %+v, want nothing", decls, notes)
	}
}

func TestExtract_NestedConfigsIgnoresUntrackedAndIgnored(t *testing.T) {
	dir := gitRepo(t, map[string]string{".gitignore": "ignored/\n"})
	testutil.WriteFixture(t, dir, "untracked/"+nestedName, declFor("untracked.example.test"))
	testutil.WriteFixture(t, dir, "ignored/"+nestedName, declFor("ignored.example.test"))
	assertNoDecls(t, dir)

	routes, report, err := Discover(dir, nestedRows, nil, noMatch, probeAs("bearer"))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(routes) != 0 || len(report.NoRegistry) != 0 {
		t.Errorf("Discover = %+v, %+v, want nothing", routes, report.NoRegistry)
	}
}

func TestExtract_NestedConfigsIgnoresSubmoduleContents(t *testing.T) {
	sub := gitRepo(t, map[string]string{"src/" + nestedName: declFor("submodule.example.test")})
	testutil.GitRun(t, sub, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "init")
	dir := gitRepo(t, map[string]string{"README": "x\n"})
	testutil.GitRun(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "mod")
	if _, err := os.Stat(filepath.Join(dir, "mod/src", nestedName)); err != nil {
		t.Fatalf("submodule not checked out: %v", err)
	}
	assertNoDecls(t, dir)
}

func TestExtract_NestedConfigsUnreadableDirectoryDoesNotFail(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	dir := gitRepo(t, map[string]string{nestedConfig: declFor(nestedHost), ".gitignore": "pgdata/\n"})
	locked := filepath.Join(dir, "pgdata")
	testutil.WriteFixture(t, dir, "pgdata/PG_VERSION", "16\n")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	decls, _, err := Extract(dir, nestedRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(decls) != 1 || decls[0].Host != nestedHost {
		t.Errorf("declarations = %+v, want only %s", decls, nestedHost)
	}
}

func TestExtract_NestedConfigsTrackedButDeletedIsSkipped(t *testing.T) {
	dir := gitRepo(t, map[string]string{
		nestedConfig:         declFor(nestedHost),
		"gone/" + nestedName: declFor("gone.example.test"),
		"dir/" + nestedName:  declFor("dir.example.test"),
	})
	if err := os.RemoveAll(filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	// Tracked as a file, now a directory in the work tree.
	if err := os.Remove(filepath.Join(dir, "dir", nestedName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir", nestedName), 0o755); err != nil {
		t.Fatal(err)
	}

	decls, _, err := Extract(dir, nestedRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(decls) != 1 || decls[0].Host != nestedHost {
		t.Errorf("declarations = %+v, want only %s", decls, nestedHost)
	}
}

func TestExtract_NestedConfigsOutsideGitStillReadsRoot(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteFixture(t, dir, nestedName, declFor("root.example.test"))
	testutil.WriteFixture(t, dir, nestedConfig, declFor(nestedHost))

	decls, _, err := Extract(dir, nestedRows)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(decls) != 1 || decls[0].Host != "root.example.test" {
		t.Errorf("declarations = %+v, want only the root config", decls)
	}
}

func TestExtract_NestedConfigsCorruptIndexFails(t *testing.T) {
	dir := nestedConfigRepo(t)
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Extract(dir, nestedRows); err == nil {
		t.Fatal("Extract: want an error for a corrupt index, got nil")
	}
}

func TestExtractFromGitRef_NestedConfigFromCommit(t *testing.T) {
	bare, _ := testutil.BareRepoWithConfigs(t, "main", map[string]string{nestedConfig: declFor(nestedHost)}, nil)
	decls, _, err := ExtractFromGitRef(bare, "main", nestedRows)
	if err != nil {
		t.Fatalf("ExtractFromGitRef: %v", err)
	}
	if len(decls) != 1 || decls[0].Host != nestedHost || decls[0].ConfigPath != nestedConfig {
		t.Errorf("declarations = %+v, want %s from %s", decls, nestedHost, nestedConfig)
	}
}
