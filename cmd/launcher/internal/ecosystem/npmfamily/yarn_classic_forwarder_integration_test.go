//go:build integration

package npmfamily

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
// filter: git runs the armed filter as `<bin> lockfile-filter <dir> <map>`.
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
	Repo         string
	UpstreamHost string // host:port the committed lockfile and .npmrc name
	StorageURL   string
	Credential   string // the Forwarder's injected credential
	Exports      []ecosystem.EnvExport

	yarn string
	mu   sync.Mutex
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
// upstream and serving each package in pkgs ("name" to its tarball), and binds
// it as production does: Forwarder env exports, the in-tree rewrite, the
// env-ref placeholder, then the armed lockfile filter. The upstream answers a
// tarball with a 302 to the storage host.
func newClassicRig(t *testing.T, pkgs map[string][]byte) *classicRig {
	t.Helper()
	yarn := os.Getenv(yarnClassicBinEnv)
	if yarn == "" {
		t.Skipf("%s unset", yarnClassicBinEnv)
	}
	yarn, err := filepath.Abs(yarn)
	if err != nil {
		t.Fatal(err)
	}
	r := &classicRig{yarn: yarn, Repo: t.TempDir(), Credential: "forwarder-injected-secret"}

	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.record(&r.storageReqs, req)
		if body, ok := pkgs[strings.TrimPrefix(req.URL.Path, "/signed/")]; ok {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, req)
	}))
	t.Cleanup(storage.Close)
	r.StorageURL = storage.URL

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.record(&r.upstreamReqs, req)
		if req.Header.Get("Authorization") != "Bearer "+r.Credential {
			r.mu.Lock()
			r.upstreamBypass++
			r.mu.Unlock()
			http.Error(w, "not via the Forwarder", http.StatusUnauthorized)
			return
		}
		// /<name>/-/<name>-<version>.tgz
		if name, _, ok := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/-/"); ok && pkgs[name] != nil {
			http.Redirect(w, req, storage.URL+"/signed/"+name, http.StatusFound)
			return
		}
		http.NotFound(w, req)
	}))
	t.Cleanup(upstream.Close)
	r.UpstreamHost = upstream.Listener.Addr().String()

	const prefix = "r0"
	handler, err := registryproxy.New([]registryproxy.Route{{
		MatchHost:        r.UpstreamHost,
		Upstream:         "http://" + r.UpstreamHost,
		Credential:       r.Credential,
		Prefix:           prefix,
		EnforcedPaths:    []string{"/"},
		EnforcedSubtrees: []registryvocab.Subtree{{Ecosystem: "npm", Path: "/"}},
	}}, Npm.RewriteRows)
	if err != nil {
		t.Fatal(err)
	}
	forwarder := httptest.NewServer(handler)
	t.Cleanup(forwarder.Close)
	port := forwarder.Listener.Addr().(*net.TCPAddr).Port

	r.commitRepo(t, pkgs)

	manifest := registrymanifest.Manifest{
		Endpoint: registrymanifest.NewTCPEndpoint("127.0.0.1", fmt.Sprint(port)),
		Routes: []registrymanifest.Route{{
			Prefix:         prefix,
			UpstreamHost:   r.UpstreamHost,
			UpstreamScheme: "http",
			EnforcedPaths:  []registryvocab.Subtree{{Ecosystem: "npm", Path: "/"}},
		}},
	}
	gate := bindregistry.ReadyGateAt(manifest, port)
	var log bytes.Buffer
	publish := func(e []ecosystem.EnvExport) bool { r.Exports = append(r.Exports, e...); return true }
	rows := strategies
	if !bindregistry.BindHomes(&log, rows, gate, publish, func(string) string { return "" }) ||
		!bindregistry.ApplyInTree(&log, r.Repo, rows, gate, publish) {
		t.Fatalf("bind failed:\n%s", &log)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bindregistry.ArmLockfileFilter(&log, r.Repo, rows, gate, self)
	if !strings.Contains(log.String(), "armed with the registry proxy lockfile filter") {
		t.Fatalf("lockfile filter not armed:\n%s", &log)
	}
	return r
}

// classicTokenVar is the unset .npmrc ${VAR} the bind exports an inert placeholder for.
const classicTokenVar = "SPINDRIFT_TEST_FORWARDER_TOKEN"

func (r *classicRig) commitRepo(t *testing.T, pkgs map[string][]byte) {
	t.Helper()
	deps := []string{}
	lock := "# THIS IS AN AUTOGENERATED FILE. DO NOT EDIT THIS FILE DIRECTLY.\n# yarn lockfile v1\n\n\n"
	for name, tarball := range pkgs {
		sum := sha1.Sum(tarball)
		deps = append(deps, `"`+name+`":"1.0.0"`)
		lock += fmt.Sprintf("%s@1.0.0:\n  version \"1.0.0\"\n  resolved \"http://%s/%s/-/%s-1.0.0.tgz#%s\"\n\n",
			name, r.UpstreamHost, name, name, hex.EncodeToString(sum[:]))
	}
	for file, content := range map[string]string{
		"package.json": `{"name":"app","version":"1.0.0","private":true,"dependencies":{` + strings.Join(deps, ",") + `}}`,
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
	home := t.TempDir()
	cmd := exec.Command(r.yarn, append([]string{"--non-interactive", "--no-progress"}, args...)...)
	cmd.Dir = r.Repo
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"YARN_CACHE_FOLDER=" + filepath.Join(home, "cache"),
		"YARN_IGNORE_PATH=1",
	}
	for _, e := range r.Exports {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func TestYarnClassicInstallsThroughForwarderAndFollowsStorageRedirect(t *testing.T) {
	tarball := tarballOf(t, "left-pad")
	r := newClassicRig(t, map[string][]byte{"left-pad": tarball})

	out, err := r.Yarn(t, "install", "--frozen-lockfile")
	if err != nil {
		t.Fatalf("yarn install --frozen-lockfile: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(r.Repo, "node_modules", "left-pad", "package.json"))
	if err != nil || !bytes.Contains(got, []byte(`"left-pad"`)) {
		t.Fatalf("left-pad not installed: %v %s\n%s", err, got, out)
	}

	if n := r.UpstreamBypassed(); n != 0 {
		t.Errorf("%d upstream request(s) skipped the Forwarder: %v", n, r.UpstreamRequests())
	}
	if len(r.UpstreamRequests()) == 0 {
		t.Error("the upstream saw no request: the install did not go through the Forwarder")
	}
	storage := r.StorageRequests()
	if len(storage) != 1 || storage[0] != "GET /signed/left-pad auth=" {
		// yarn follows the relayed 302 itself, with no credential for the storage host.
		t.Fatalf("storage requests = %v, want one credential-less GET /signed/left-pad", storage)
	}
}
