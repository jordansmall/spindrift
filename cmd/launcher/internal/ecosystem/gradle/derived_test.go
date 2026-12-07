package gradle_test

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/gradle"
	"spindrift.dev/launcher/internal/registrydiscover"
	"spindrift.dev/launcher/internal/registrypathset"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryroutes"
)

func caseDir(name string) string { return filepath.Join("testdata", "corpus", name) }

// A literal URL the build scripts name is derived; the ones discovery cannot
// read are reported on the file's Note instead of being guessed.
func TestUnreadableURLCaseReportsWhatItCannotRead(t *testing.T) {
	_, report, err := registrydiscover.Discover(filepath.Join(caseDir("unreadable-url"), "repo"),
		[]ecosystem.Strategy{gradle.Strategy}, nil,
		func(registrydiscover.Store, ecosystem.Declaration) (bool, error) { return false, nil },
		func(string) registrydiscover.ProbeResult { return registrydiscover.ProbeResult{Scheme: "bearer"} })
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(report.NoRegistry) != 1 {
		t.Fatalf("NoRegistry = %+v, want one note", report.NoRegistry)
	}
	n := report.NoRegistry[0]
	want := []string{"uri(repoUrl)", `"$base/maven"`}
	if n.ConfigPath != "build.gradle" || len(n.Unreadable) != len(want) || n.Unreadable[0] != want[0] || n.Unreadable[1] != want[1] {
		t.Errorf("note = %+v, want build.gradle with Unreadable %q", n, want)
	}
}

// A route with no gradle block and no upstream-origin forwards a request
// inside the subtree derived from the build script and refuses one outside it.
func TestDerivedSubtreeForwardsInsideAndRefusesOutside(t *testing.T) {
	dir := caseDir("intercept-derived")
	rows := []ecosystem.Strategy{gradle.Strategy}
	raw, err := os.ReadFile(filepath.Join(dir, "routes.toml"))
	if err != nil {
		t.Fatal(err)
	}
	file, err := registryroutes.ParseFile(raw, rows)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	sets, err := registrypathset.Derive(filepath.Join(dir, "repo"), rows)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	byHost := map[string]registrypathset.HostPathSet{}
	for _, s := range sets {
		byHost[s.Host] = s
	}
	route, err := registrypathset.ApplyToRoute(file.Routes[0].ProxyRoute(), byHost, rows)
	if err != nil {
		t.Fatalf("ApplyToRoute: %v", err)
	}

	var hits []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
	}))
	defer upstream.Close()
	route.Upstream = upstream.URL
	proxy, err := registryproxy.NewIntercept(registryproxy.AssignPrefixes([]registryproxy.Route{route}), nil)
	if err != nil {
		t.Fatalf("NewIntercept: %v", err)
	}

	send := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = route.MatchHost
		req.TLS = &tls.ConnectionState{ServerName: route.MatchHost}
		rec := httptest.NewRecorder()
		proxy.ServeHTTP(rec, req)
		return rec.Code
	}

	inside := "/artifactory/api/gradle/gradle-remote/org/acme/lib/1.0/lib-1.0.pom"
	if code := send(inside); code != http.StatusOK || len(hits) != 1 || hits[0] != inside {
		t.Errorf("inside the derived subtree: status %d, upstream hits %v, want 200 forwarded", code, hits)
	}
	hits = nil
	if code := send("/artifactory/api/gradle/other-repo/secret.txt"); code == http.StatusOK || len(hits) != 0 {
		t.Errorf("outside the derived subtree: status %d, upstream hits %v, want a refusal that reaches no upstream", code, hits)
	}
}

// Doctor's drift check over the real gradle row: the root settings script and a
// subproject's build script each name a host no route covers.
func TestUncoveredHostsReadsRootSettingsAndSubprojectBuildScripts(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"settings.gradle.kts":  "pluginManagement { repositories { maven { url = uri(\"https://plugins.acme.test/maven\") } } }\n",
		"sub/build.gradle.kts": "repositories { maven { url = uri(\"https://repo.acme.test/maven\") } }\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	got, err := registrydiscover.UncoveredHosts(dir, nil, []ecosystem.Strategy{gradle.Strategy})
	if err != nil {
		t.Fatalf("UncoveredHosts: %v", err)
	}
	if want := []string{"plugins.acme.test", "repo.acme.test"}; !slices.Equal(got, want) {
		t.Errorf("UncoveredHosts() = %v, want %v", got, want)
	}
}
