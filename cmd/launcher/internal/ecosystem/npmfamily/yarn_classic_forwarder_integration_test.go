//go:build integration

package npmfamily

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryvocab"
)

// TestMain lets the test binary stand in for driver-exec as the lockfile
// filter: git runs the armed filter as `<bin> lockfile-filter <clean|smudge> <map>`.
func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "lockfile-filter" {
		direction, err := bindregistry.ParseLockfileFilterDirection(os.Args[2])
		if err == nil {
			err = bindregistry.RunLockfileFilter(direction, os.Args[3], os.Stdin, os.Stdout)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// classicRig is a yarn classic Target repo bound to the real Forwarder
// handler. Requests reach three servers: the upstream, which accepts only the
// credential the Forwarder injects, so a request that skipped the Forwarder is
// refused; the storage host an upstream 302 names; and the Forwarder itself.
type classicRig struct {
	Repo          string
	UpstreamHost  string // host:port the committed lockfile and .npmrc name
	Prefix        string // the Forwarder route prefix lockfile URLs carry
	Credential    string // the Forwarder's injected credential
	ForwarderHost string // host:port yarn reaches the Forwarder at
	Exports       []ecosystem.EnvExport

	yarn string
	mu   sync.Mutex
	// versions is each package's published versions, name to version to tarball.
	versions map[string]map[string][]byte
	// latest is each package's most recently published version.
	latest map[string]string
	// upstreamReqs and storageReqs are "<METHOD> <path> auth=<Authorization>".
	upstreamReqs, storageReqs []string
	// upstreamBypass counts upstream requests lacking the injected credential.
	upstreamBypass int
}

// UpstreamRequests and StorageRequests return what each host has seen so far.
func (r *classicRig) UpstreamRequests() []string { return r.snapshot(&r.upstreamReqs) }
func (r *classicRig) StorageRequests() []string  { return r.snapshot(&r.storageReqs) }
func (r *classicRig) UpstreamBypassed() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.upstreamBypass
}

func (r *classicRig) snapshot(log *[]string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), *log...)
}

func (r *classicRig) record(log *[]string, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*log = append(*log, req.Method+" "+req.URL.Path+" auth="+req.Header.Get("Authorization"))
}

// newClassicRig stands up the three servers, commits a yarn v1 repo naming the
// upstream and serving the package name at 1.0.0, and binds
// it as production does: Forwarder env exports, the in-tree rewrite, the
// env-ref placeholder, then the armed lockfile filter. The upstream answers a
// tarball with a 302 to the storage host.
func newClassicRig(t *testing.T, name string) *classicRig {
	t.Helper()
	yarn := os.Getenv(yarnClassicBinEnv)
	if yarn == "" {
		t.Skipf("%s unset", yarnClassicBinEnv)
	}
	yarn, err := filepath.Abs(yarn)
	if err != nil {
		t.Fatal(err)
	}
	r := &classicRig{yarn: yarn, Repo: t.TempDir(), Prefix: "r0", Credential: "forwarder-injected-secret",
		versions: map[string]map[string][]byte{}, latest: map[string]string{}}
	tarball := tarballOf(t, name)
	r.Publish(name, "1.0.0", tarball)

	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.record(&r.storageReqs, req)
		// /signed/<name>/<version>
		pkg, version, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/signed/"), "/")
		if body := r.tarball(pkg, version); body != nil {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, req)
	}))
	t.Cleanup(storage.Close)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.record(&r.upstreamReqs, req)
		if req.Header.Get("Authorization") != "Bearer "+r.Credential {
			r.mu.Lock()
			r.upstreamBypass++
			r.mu.Unlock()
			http.Error(w, "not via the Forwarder", http.StatusUnauthorized)
			return
		}
		path := strings.TrimPrefix(req.URL.Path, "/")
		// /<name>/-/<name>-<version>.tgz
		if pkg, file, ok := strings.Cut(path, "/-/"); ok {
			version := strings.TrimSuffix(strings.TrimPrefix(file, pkg+"-"), ".tgz")
			if r.tarball(pkg, version) != nil {
				http.Redirect(w, req, storage.URL+"/signed/"+pkg+"/"+version, http.StatusFound)
				return
			}
		} else if packument := r.packument(path); packument != nil {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(packument)
			return
		}
		http.NotFound(w, req)
	}))
	t.Cleanup(upstream.Close)
	r.UpstreamHost = upstream.Listener.Addr().String()

	handler, err := registryproxy.New([]registryproxy.Route{{
		MatchHost:        r.UpstreamHost,
		Upstream:         "http://" + r.UpstreamHost,
		Credential:       r.Credential,
		Prefix:           r.Prefix,
		EnforcedPaths:    []string{"/"},
		EnforcedSubtrees: []registryvocab.Subtree{{Ecosystem: "npm", Path: "/"}},
	}}, Npm.RewriteRows)
	if err != nil {
		t.Fatal(err)
	}
	forwarder := httptest.NewServer(handler)
	t.Cleanup(forwarder.Close)
	port := forwarder.Listener.Addr().(*net.TCPAddr).Port
	r.ForwarderHost = forwarder.Listener.Addr().String()

	r.commitRepo(t, name, tarball)

	manifest := registrymanifest.Manifest{
		Endpoint: registrymanifest.NewTCPEndpoint("127.0.0.1", fmt.Sprint(port)),
		Routes: []registrymanifest.Route{{
			Prefix:         r.Prefix,
			UpstreamHost:   r.UpstreamHost,
			UpstreamScheme: "http",
			EnforcedPaths:  []registryvocab.Subtree{{Ecosystem: "npm", Path: "/"}},
		}},
	}
	gate := bindregistry.ReadyGateAt(manifest, port)
	var log bytes.Buffer
	publish := func(e []ecosystem.EnvExport) bool { r.Exports = append(r.Exports, e...); return true }
	if !bindregistry.BindHomes(&log, strategies, gate, publish, func(string) string { return "" }) ||
		!bindregistry.ApplyInTree(&log, r.Repo, strategies, gate, publish) {
		t.Fatalf("bind failed:\n%s", &log)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.Exports, func(e ecosystem.EnvExport) bool { return e.Name == classicTokenVar }) {
		t.Fatalf("%s placeholder not exported: %v", classicTokenVar, r.Exports)
	}
	bindregistry.ArmLockfileFilter(&log, r.Repo, strategies, gate, self)
	if !strings.Contains(log.String(), "armed with the registry proxy lockfile filter") {
		t.Fatalf("lockfile filter not armed:\n%s", &log)
	}
	return r
}

// classicTokenVar is the unset .npmrc ${VAR} the bind exports an inert placeholder for.
const classicTokenVar = "SPINDRIFT_TEST_FORWARDER_TOKEN"

func (r *classicRig) commitRepo(t *testing.T, name string, tarball []byte) {
	t.Helper()
	sum := sha1.Sum(tarball)
	lock := "# THIS IS AN AUTOGENERATED FILE. DO NOT EDIT THIS FILE DIRECTLY.\n# yarn lockfile v1\n\n\n" +
		fmt.Sprintf("%s@^1.0.0:\n  version \"1.0.0\"\n  resolved \"http://%s/%s/-/%s-1.0.0.tgz#%s\"\n\n",
			name, r.UpstreamHost, name, name, hex.EncodeToString(sum[:]))
	for file, content := range map[string]string{
		"package.json": `{"name":"app","version":"1.0.0","private":true,"dependencies":{"` + name + `":"^1.0.0"}}`,
		"yarn.lock":    lock,
		".npmrc":       "registry=http://" + r.UpstreamHost + "/\n//" + r.UpstreamHost + "/:_authToken=${" + classicTokenVar + "}\n",
	} {
		if err := os.WriteFile(filepath.Join(r.Repo, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r.git(t, "init", "-q")
	r.git(t, "add", "package.json", "yarn.lock", ".npmrc")
	r.git(t, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "init")
}

// Publish makes version of name available upstream, in its packument and as a
// tarball.
func (r *classicRig) Publish(name, version string, tarball []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.versions[name] == nil {
		r.versions[name] = map[string][]byte{}
	}
	r.versions[name][version] = tarball
	r.latest[name] = version
}

func (r *classicRig) tarball(name, version string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.versions[name][version]
}

// packument is the npm document for name, its dist.tarball naming the upstream
// (the Forwarder's packument rewrite repoints it), or nil for an unknown name.
func (r *classicRig) packument(name string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	published := r.versions[name]
	if published == nil {
		return nil
	}
	versions := map[string]any{}
	for version, tarball := range published {
		sum := sha1.Sum(tarball)
		versions[version] = map[string]any{
			"name": name, "version": version,
			"dist": map[string]any{
				"tarball": fmt.Sprintf("http://%s/%s/-/%s-%s.tgz", r.UpstreamHost, name, name, version),
				"shasum":  hex.EncodeToString(sum[:]),
			},
		}
	}
	body, _ := json.Marshal(map[string]any{"name": name, "dist-tags": map[string]string{"latest": r.latest[name]}, "versions": versions})
	return body
}

// git runs git in the repo and returns its stdout.
func (r *classicRig) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Repo
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, &stderr)
	}
	return string(out)
}

// Yarn runs yarn classic in the repo under the bound environment, hermetic
// otherwise: no ambient YARN_*, npm_config_* or user .npmrc reaches it.
func (r *classicRig) Yarn(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := hermeticYarn(t, r.yarn, r.Repo, r.Exports, append([]string{"--non-interactive", "--no-progress"}, args...)...).CombinedOutput()
	return string(out), err
}

func TestYarnClassicInstallsThroughForwarderAndFollowsStorageRedirect(t *testing.T) {
	r := newClassicRig(t, "left-pad")

	out, err := r.Yarn(t, "install", "--frozen-lockfile")
	if err != nil {
		t.Fatalf("yarn install --frozen-lockfile: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(r.Repo, "node_modules", "left-pad", "package.json"))
	if err != nil || !bytes.Contains(got, []byte(`"left-pad"`)) {
		t.Fatalf("left-pad not installed: %v %s\n%s", err, got, out)
	}

	assertThroughForwarder(t, r)
	if len(r.UpstreamRequests()) == 0 {
		t.Error("the upstream saw no request: the install did not go through the Forwarder")
	}
	storage := r.StorageRequests()
	if len(storage) != 1 || storage[0] != "GET /signed/left-pad/1.0.0 auth=" {
		// yarn follows the relayed 302 itself, with no credential for the storage host.
		t.Fatalf("storage requests = %v, want one credential-less GET /signed/left-pad/1.0.0", storage)
	}
}

// assertStagedLockfileNamesOnlyUpstream stages yarn.lock as a commit would and
// checks the blob carries the real upstream URL for entry, never the
// Forwarder's.
func assertStagedLockfileNamesOnlyUpstream(t *testing.T, r *classicRig, entry string) {
	t.Helper()
	r.git(t, "add", "yarn.lock")
	staged := r.git(t, "show", ":yarn.lock")
	if strings.Contains(staged, r.ForwarderHost) {
		t.Errorf("staged yarn.lock names the Forwarder %s:\n%s", r.ForwarderHost, staged)
	}
	if want := "http://" + r.UpstreamHost + "/" + entry; !strings.Contains(staged, want) {
		t.Errorf("staged yarn.lock lacks %s:\n%s", want, staged)
	}
}

// assertWorkingLockfileNamesForwarder checks the working-tree yarn.lock records
// the Forwarder's URL for entry, as yarn wrote it.
func assertWorkingLockfileNamesForwarder(t *testing.T, r *classicRig, entry string) {
	t.Helper()
	work, err := os.ReadFile(filepath.Join(r.Repo, "yarn.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "http://" + r.ForwarderHost + "/" + r.Prefix + "/" + entry; !strings.Contains(string(work), want) {
		t.Errorf("working-tree yarn.lock lacks the Forwarder URL %s:\n%s", want, work)
	}
}

func assertThroughForwarder(t *testing.T, r *classicRig) {
	t.Helper()
	if n := r.UpstreamBypassed(); n != 0 {
		t.Errorf("%d upstream request(s) skipped the Forwarder: %v", n, r.UpstreamRequests())
	}
}

func TestYarnClassicAddRecordsForwarderURLAndStagesUpstreamURL(t *testing.T) {
	r := newClassicRig(t, "left-pad")
	r.Publish("is-odd", "1.0.0", tarballOf(t, "is-odd"))

	if out, err := r.Yarn(t, "add", "is-odd"); err != nil {
		t.Fatalf("yarn add is-odd: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(r.Repo, "node_modules", "is-odd", "package.json")); err != nil {
		t.Fatalf("is-odd not installed: %v", err)
	}
	entry := "is-odd/-/is-odd-1.0.0.tgz"
	assertWorkingLockfileNamesForwarder(t, r, entry)
	assertStagedLockfileNamesOnlyUpstream(t, r, entry)
	assertThroughForwarder(t, r)
}

func TestYarnClassicUpgradeRecordsForwarderURLAndStagesUpstreamURL(t *testing.T) {
	r := newClassicRig(t, "left-pad")
	r.Publish("left-pad", "1.1.0", tarballOfVersion(t, "left-pad", "1.1.0"))

	if out, err := r.Yarn(t, "upgrade", "left-pad"); err != nil {
		t.Fatalf("yarn upgrade left-pad: %v\n%s", err, out)
	}
	entry := "left-pad/-/left-pad-1.1.0.tgz"
	assertWorkingLockfileNamesForwarder(t, r, entry)
	assertStagedLockfileNamesOnlyUpstream(t, r, entry)
	assertThroughForwarder(t, r)
}
