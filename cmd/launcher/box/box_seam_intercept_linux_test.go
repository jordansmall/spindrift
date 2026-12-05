//go:build integration && linux

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"spindrift.dev/launcher/internal/boxca"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/seamtest"
)

// requireNetnsEnv turns the namespace-clone skip below into a failure, so the
// Nix seam check proves the Intercept cells ran rather than skipped.
const requireNetnsEnv = "SPINDRIFT_REQUIRE_NETNS"

// The Forwarder under Intercept Binding listens on port 443, below the
// unprivileged floor of a test runner (this Box and the Nix build sandbox
// alike). The cells therefore run box in its own user and network namespace,
// where the child is granted CAP_NET_BIND_SERVICE: it stands in for the
// Runner's netns, in which the real Box binds 443. The proxy itself stays on
// the host side of a unix socket, which crosses network namespaces.
const (
	seamNetnsHelper = "seam-netns"
	seamGetHelper   = "seam-https-get"
	seamCAFileEnv   = "SEAM_CA_FILE"

	seamInterceptHost = "registry.example.com"
	seamCredential    = "s3kr1t"
)

// The helpers are this test binary re-exec'd under another name, as the
// seamtest fakes are; init runs before TestMain.
func init() {
	switch filepath.Base(os.Args[0]) {
	case seamNetnsHelper:
		os.Exit(seamNetnsMain(os.Args[1:]))
	case seamGetHelper:
		os.Exit(seamGetMain(os.Args[1:]))
	}
}

// seamNetnsMain is `seam-netns lo|- argv...`: with lo it brings the fresh
// namespace's loopback up (it starts down), then execs argv.
func seamNetnsMain(args []string) int {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "seam-netns: want lo|- and a command")
		return 2
	}
	if args[0] == "lo" {
		if err := seamLoopbackUp(); err != nil {
			fmt.Fprintln(os.Stderr, "seam-netns: loopback up:", err)
			return 1
		}
	}
	err := syscall.Exec(args[1], args[1:], os.Environ())
	fmt.Fprintln(os.Stderr, "seam-netns: exec:", err)
	return 1
}

func seamLoopbackUp() error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var req struct {
		name  [syscall.IFNAMSIZ]byte
		flags uint16
		_     [22]byte
	}
	copy(req.name[:], "lo")
	req.flags = syscall.IFF_UP
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCSIFFLAGS, uintptr(unsafe.Pointer(&req))); errno != 0 {
		return errno
	}
	return nil
}

// seamGetMain is the Agent's package client: `seam-https-get host path` GETs
// https://host/path, always dialling 127.0.0.1:443 as the Runner's name
// steering would resolve it, so the request meets the Forwarder on 443. This
// seam does not prove the route host resolves there; the Runner contract does.
// Trust is the Box CA file named by SEAM_CA_FILE; the real bundle is mounted by
// a Runner, which this seam has none of. It prints the status line then the
// body.
func seamGetMain(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "seam-https-get: want host and path")
		return 2
	}
	pem, err := os.ReadFile(os.Getenv(seamCAFileEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, "seam-https-get:", err)
		return 1
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		fmt.Fprintln(os.Stderr, "seam-https-get: no certificate in", seamCAFileEnv)
		return 1
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", "127.0.0.1:443")
		},
		TLSClientConfig:   &tls.Config{RootCAs: roots},
		DisableKeepAlives: true,
	}}
	resp, err := client.Get("https://" + args[0] + args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "seam-https-get:", err)
		return 1
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Printf("%d\n%s", resp.StatusCode, body)
	return 0
}

// seamNetnsAttr clones box into a user and network namespace mapping only the
// current uid and gid to themselves, so the Box sees its usual owner. With
// bind set the child may bind 443; without it the bind is refused, as in a Box
// whose port floor stands.
func seamNetnsAttr(bind bool) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
	}
	if bind {
		attr.AmbientCaps = []uintptr{capNetAdmin, capNetBindService}
	}
	return attr
}

const (
	capNetBindService = 10
	capNetAdmin       = 12
)

// seamNetnsCmd wraps the box command in the namespace and puts the helpers on
// the Agent's PATH. A kernel that refuses the clone skips the test, and only
// that refusal does.
func seamNetnsCmd(t *testing.T, bind bool) func(*seamtest.Cmd) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range []string{seamNetnsHelper, seamGetHelper} {
		if err := os.Symlink(exe, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	mode := "-"
	if bind {
		mode = "lo"
	}
	probe := exec.Command(filepath.Join(dir, seamNetnsHelper), mode, "/bin/sh", "-c", "exit 0")
	probe.SysProcAttr = seamNetnsAttr(bind)
	if out, err := probe.CombinedOutput(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			if os.Getenv(requireNetnsEnv) != "" {
				t.Fatalf("%s is set, so this cannot skip: this kernel refuses a user and network namespace clone: %v", requireNetnsEnv, err)
			}
			t.Skipf("this kernel refuses a user and network namespace clone, which the Intercept Forwarder cells need to bind port 443: %v", err)
		}
		t.Fatalf("namespace probe ran but failed: %v\n%s", err, out)
	}
	return func(c *seamtest.Cmd) {
		c.Args = append([]string{mode, c.Bin}, c.Args...)
		c.Bin = filepath.Join(dir, seamNetnsHelper)
		c.PathDirs = append(c.PathDirs, dir)
		c.SysProcAttr = seamNetnsAttr(bind)
	}
}

// seamInterceptRoute arms an Intercept route for seamInterceptHost over
// workDir. It serves the real registryproxy TLS entry, behind a real Box CA, on
// the unix socket the manifest names, forwarding to the returned upstream. The
// committed package manager configs name the route host, as they would in a
// Target repo.
func seamInterceptRoute(t *testing.T, workDir string) (env map[string]string, up *seamUpstream) {
	t.Helper()
	up = &seamUpstream{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.record(r)
		io.WriteString(w, "from upstream") //nolint:errcheck
	}))
	t.Cleanup(srv.Close)

	ca, err := boxca.New([]string{seamInterceptHost}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ca.Discard)
	h, err := registryproxy.NewIntercept(registryproxy.AssignPrefixes([]registryproxy.Route{{
		MatchHost:     seamInterceptHost + ":443",
		Upstream:      srv.URL,
		Credential:    seamCredential,
		EnforcedPaths: []string{"/allowed"},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	// Not under t.TempDir: its long path overruns the 108-byte unix socket
	// limit in the Nix build sandbox.
	sockDir, err := os.MkdirTemp("", "rp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "proxy.sock")
	proxy := &registryproxy.Proxy{Handler: h}
	if err := proxy.ListenAndServeTLS(sock, ca.GetCertificate); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { proxy.Close() }) //nolint:errcheck

	caFile := filepath.Join(t.TempDir(), "box-ca.crt")
	if err := os.WriteFile(caFile, ca.RootPEM(), 0o644); err != nil {
		t.Fatal(err)
	}

	seamOriginCommit(t, workDir, "chore: pin private registries", map[string]string{
		".cargo/config.toml": "[registries.othercorp]\nindex = \"https://" + seamInterceptHost + "/other-index/\"\n",
		".npmrc": "registry=https://" + seamInterceptHost + "/\n//" + seamInterceptHost +
			"/:_authToken=${" + seamUnsetNpmrcVar + "}\n",
		"yarn.lock": "# THIS IS AN AUTOGENERATED FILE. DO NOT EDIT THIS FILE DIRECTLY.\n# yarn lockfile v1\n\n\n" +
			"left-pad@^1.3.0:\n  version \"1.3.0\"\n  resolved \"https://" + seamInterceptHost +
			"/left-pad/-/left-pad-1.3.0.tgz#abc\"\n",
	})

	return map[string]string{
		seamCAFileEnv: caFile,
		"REGISTRY_PROXY_MANIFEST": `{"endpoint":"unix://` + sock + `","binding":"intercept","routes":[{"prefix":"r0","upstreamHost":"` +
			seamInterceptHost + `","upstreamScheme":"https","enforcedPaths":[{"ecosystem":"npm","path":"/allowed"}]}]}`,
	}, up
}

// seamUpstream records what the proxy forwarded.
type seamUpstream struct {
	mu   sync.Mutex
	reqs []string
}

func (u *seamUpstream) record(r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reqs = append(u.reqs, r.URL.Path+" auth="+r.Header.Get("Authorization")+" host="+r.Host)
}

func (u *seamUpstream) seen() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.reqs...)
}

// TestBoxSeamInterceptBindingServesTheAgentThroughTheForwarder runs box under
// Intercept Binding with its Forwarder bound to 443, and has the Agent reach
// the route host through it.
func TestBoxSeamInterceptBindingServesTheAgentThroughTheForwarder(t *testing.T) {
	t.Parallel()
	repo := seamRepo(t)
	routeEnv, up := seamInterceptRoute(t, repo)
	art := t.TempDir()
	at := func(name string) string { return filepath.Join(art, name) }
	agent := "cd '" + repo + "' && env >'" + at("env") + "'" +
		" && git status --short >'" + at("status") + "'" +
		" && git ls-files -v >'" + at("lsfiles") + "'" +
		" && { git config --get-regexp '^filter\\.' >'" + at("filter") + "' || true; }" +
		" && " + seamGetHelper + " " + seamInterceptHost + " /allowed/pkg >'" + at("allowed") + "'" +
		" && " + seamGetHelper + " " + seamInterceptHost + " /elsewhere >'" + at("denied") + "'"

	r := runBoxSeam(t, seamCase{
		repo:       repo,
		env:        routeEnv,
		cmd:        seamNetnsCmd(t, true),
		driverRuns: []seamtest.DriverRun{{Sh: agent, Stdout: seamResult(seamOutcomeLine("done", "intercept"))}},
	})
	r.res.WantExit(t, 0)

	env := envMap(strings.Split(strings.TrimSpace(string(readSeamFile(t, at("env")))), "\n"))
	for _, name := range []string{"SSL_CERT_FILE", "GIT_SSL_CAINFO", "NODE_EXTRA_CA_CERTS"} {
		if env[name] != "/trust-bundle.crt" {
			t.Errorf("Agent env %s = %q; want /trust-bundle.crt", name, env[name])
		}
	}
	if env[seamUnsetNpmrcVar] == "" {
		t.Errorf("Agent env lacks the inert placeholder for %s", seamUnsetNpmrcVar)
	}
	if strings.Contains(string(readSeamFile(t, at("env"))), seamCredential) {
		t.Errorf("Agent env holds the route credential %q", seamCredential)
	}
	// Config Binding's re-pointing would name the Forwarder or set one of these.
	for name, v := range env {
		if strings.Contains(v, "127.0.0.1:") || name == "npm_config_registry" ||
			strings.HasPrefix(name, "CARGO_REGISTRIES_") && !strings.HasSuffix(name, "_TOKEN") {
			t.Errorf("Agent env carries a Config Binding re-pointing, %s=%q", name, v)
		}
	}

	if got := string(readSeamFile(t, at("status"))); got != "" {
		t.Errorf("tracked config was touched while the Agent ran; git status --short:\n%s", got)
	}
	for _, line := range strings.Split(string(readSeamFile(t, at("lsfiles"))), "\n") {
		if strings.HasPrefix(line, "S ") || strings.HasPrefix(line, "s ") {
			t.Errorf("a skip-worktree bit is set: %s", line)
		}
	}
	if got := string(readSeamFile(t, at("filter"))); got != "" {
		t.Errorf("filter config is set during the run:\n%s", got)
	}
	for _, path := range []string{".cargo/config.toml", ".npmrc", "yarn.lock"} {
		if got, want := string(readSeamFile(t, filepath.Join(repo, path))), seamHeadBlob(t, repo, path); got != want {
			t.Errorf("%s = %q; want the committed %q", path, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(r.home, ".cargo", "config.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("$HOME/.cargo/config.toml was written under Intercept Binding (stat err %v)", err)
	}

	if got := string(readSeamFile(t, at("allowed"))); got != "200\nfrom upstream" {
		t.Errorf("GET inside the path-set through the Forwarder = %q; want 200 and the upstream body", got)
	}
	if got := string(readSeamFile(t, at("denied"))); !strings.HasPrefix(got, "403\n") {
		t.Errorf("GET outside the path-set through the Forwarder = %q; want 403", got)
	}
	want := "/allowed/pkg auth=Bearer " + seamCredential + " host=" + seamInterceptHost
	if got := up.seen(); len(got) != 1 || !strings.HasPrefix(got[0], "/allowed/pkg auth=Bearer "+seamCredential+" host=") {
		t.Errorf("upstream saw %q; want exactly one request like %q (the 403 never reaches it)", got, want)
	}
}

// TestBoxSeamInterceptForwarderNeverReadyFailsTheDispatch runs box where the
// bind of 443 is refused: the Box has no other path to the registry, so the
// Dispatch fails before the Driver starts.
func TestBoxSeamInterceptForwarderNeverReadyFailsTheDispatch(t *testing.T) {
	t.Parallel()
	repo := seamRepo(t)
	routeEnv, up := seamInterceptRoute(t, repo)

	r := runBoxSeam(t, seamCase{
		repo:       repo,
		env:        routeEnv,
		cmd:        seamNetnsCmd(t, false),
		driverRuns: []seamtest.DriverRun{{Stdout: seamResult(seamOutcomeLine("done", "never"))}},
	})
	if r.res.ExitCode == 0 {
		t.Fatalf("box exited 0 with no Forwarder on 443\nstdout:\n%s\nstderr:\n%s", r.res.Stdout, r.res.Stderr)
	}
	out := r.res.Stdout + r.res.Stderr
	if want := "box: registry-proxy: the Intercept Binding Forwarder is not ready: "; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	if len(r.driverRec) != 0 {
		t.Errorf("the Driver ran %d times; want none", len(r.driverRec))
	}
	if got := up.seen(); len(got) != 0 {
		t.Errorf("upstream saw %q; want nothing", got)
	}
}
