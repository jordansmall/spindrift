package registrydiscover

import (
	"os"
	"path/filepath"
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
	dir := t.TempDir()
	testutil.WriteFixture(t, dir, nestedConfig, declFor(nestedHost))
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
	dir := t.TempDir()
	testutil.WriteFixture(t, dir, nestedName, declFor("root.example.test"))
	testutil.WriteFixture(t, dir, "src/b/"+nestedName, declFor("b.example.test"))
	testutil.WriteFixture(t, dir, "src/a/"+nestedName, declFor("a.example.test"))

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

	dir := t.TempDir()
	testutil.WriteFixture(t, dir, ".git/hooks/"+nestedName, declFor("git.example.test"))
	testutil.WriteFixture(t, dir, "src/real/"+nestedName, declFor("real.example.test"))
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
	if len(report.NoRegistry) != 0 {
		t.Errorf("report.NoRegistry = %+v, want none", report.NoRegistry)
	}
}

// A nested config naming nothing usable surfaces in the report under its real
// path, which is the only place the CLI prints a config path.
func TestDiscover_NestedConfigNoteNamesNestedPath(t *testing.T) {
	dir := t.TempDir()
	testutil.WriteFixture(t, dir, nestedConfig, "a = ftp://unusable.example.test/repo\n")
	routes, report, err := Discover(dir, nestedRows, nil, noMatch, probeAs("bearer"))
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(routes) != 0 || len(report.NoRegistry) != 1 || report.NoRegistry[0].ConfigPath != nestedConfig {
		t.Errorf("routes = %+v, NoRegistry = %+v, want a note for %s", routes, report.NoRegistry, nestedConfig)
	}
}
