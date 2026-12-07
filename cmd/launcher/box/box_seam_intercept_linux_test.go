//go:build integration && linux

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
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
	seamNetnsHelper    = "seam-netns"
	seamGetHelper      = "seam-https-get"
	seamTrustBundleEnv = "TRUST_BUNDLE_PATH"

	// seamBridgeSockEnv names the host unix socket seam-netns bridges the TCP
	// cell's 127.0.0.1:seamBridgePort to. The test process's TCP listener is
	// not reachable from the fresh network namespace; a unix socket path is.
	seamBridgeSockEnv = "SEAM_TCP_BRIDGE_SOCK"
	seamBridgePort    = "8443"
	seamTCPSecret     = "seam-tcp-preamble-secret-0123456789"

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
// namespace's loopback up (it starts down), then execs argv. With
// seamBridgeSockEnv set it first starts a socat relaying the namespace's
// 127.0.0.1:seamBridgePort byte for byte to that unix socket.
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
	if sock := os.Getenv(seamBridgeSockEnv); sock != "" {
		os.Unsetenv(seamBridgeSockEnv) //nolint:errcheck
		if err := seamStartBridge(sock); err != nil {
			fmt.Fprintln(os.Stderr, "seam-netns: bridge:", err)
			return 1
		}
	}
	err := syscall.Exec(args[1], args[1:], os.Environ())
	fmt.Fprintln(os.Stderr, "seam-netns: exec:", err)
	return 1
}

// seamStartBridge starts the socat that outlives the exec that follows and
// waits for it to listen. It gets no stdio, so it never holds box's pipes
// open, and Pdeathsig reaps it with the box: the signal binds to the thread
// that forked, the init goroutine's main thread, which syscall.Exec keeps.
func seamStartBridge(sock string) error {
	bridge := exec.Command("socat", "TCP-LISTEN:"+seamBridgePort+",bind=127.0.0.1,reuseaddr,fork", "UNIX-CONNECT:"+sock)
	bridge.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := bridge.Start(); err != nil {
		return err
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if c, err := net.Dial("tcp", "127.0.0.1:"+seamBridgePort); err == nil {
			c.Close()
			return nil
		}
	}
	return errors.New("socat bridge never listened on " + seamBridgePort)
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
// It sets no RootCAs: trust comes from the SSL_CERT_FILE the Runtime trust
// table exports, which Go reads when it first builds the system pool, so the
// cell proves the Table's SSL_CERT_FILE export (which the OpenSSL and Go rows
// share) rather than a client-side workaround. It prints the
// status line then the body.
func seamGetMain(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "seam-https-get: want host and path")
		return 2
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", "127.0.0.1:443")
		},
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
	return seamInterceptRouteWith(t, workDir, map[string]string{
		".cargo/config.toml": "[registries.othercorp]\nindex = \"https://" + seamInterceptHost + "/other-index/\"\n",
		".npmrc": "registry=https://" + seamInterceptHost + "/\n//" + seamInterceptHost +
			"/:_authToken=${" + seamUnsetNpmrcVar + "}\n",
		"yarn.lock": "# THIS IS AN AUTOGENERATED FILE. DO NOT EDIT THIS FILE DIRECTLY.\n# yarn lockfile v1\n\n\n" +
			"left-pad@^1.3.0:\n  version \"1.3.0\"\n  resolved \"https://" + seamInterceptHost +
			"/left-pad/-/left-pad-1.3.0.tgz#abc\"\n",
	}, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "from upstream") //nolint:errcheck
	})
}

// seamInterceptRouteWith is seamInterceptRoute with the committed files and the
// upstream handler supplied. The enforced path-set stays /allowed, so a cell's
// packages live under it. The upstream records each request before handler runs.
func seamInterceptRouteWith(t *testing.T, workDir string, files map[string]string, handler http.HandlerFunc) (env map[string]string, up *seamUpstream) {
	t.Helper()
	return seamInterceptRouteOver(t, workDir, files, handler, false)
}

// seamInterceptRouteOver is seamInterceptRouteWith with the transport chosen:
// over tcp the proxy listens on a loopback TCP port behind seamTCPSecret, the
// manifest names tcp://127.0.0.1:seamBridgePort, and the env carries the secret
// and the bridge socket seam-netns relays that port to (see seamBridgeSockEnv).
func seamInterceptRouteOver(t *testing.T, workDir string, files map[string]string, handler http.HandlerFunc, tcp bool) (env map[string]string, up *seamUpstream) {
	t.Helper()
	up = &seamUpstream{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.record(r)
		handler(w, r)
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
	}}), nil)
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
	endpoint, env := "unix://"+sock, map[string]string{}
	if tcp {
		if err := proxy.ListenAndServeTCPTLS("127.0.0.1:0", seamTCPSecret, ca.GetCertificate); err != nil {
			t.Fatal(err)
		}
		bridge := filepath.Join(sockDir, "bridge.sock")
		seamBridgeUnixToTCP(t, bridge, proxy.Addr().String())
		endpoint = "tcp://127.0.0.1:" + seamBridgePort
		env["REGISTRY_PROXY_TCP_SECRET"] = seamTCPSecret
		env[seamBridgeSockEnv] = bridge
	} else if err := proxy.ListenAndServeTLS(sock, ca.GetCertificate); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { proxy.Close() }) //nolint:errcheck

	caFile := filepath.Join(t.TempDir(), "box-ca.crt")
	if err := os.WriteFile(caFile, ca.RootPEM(), 0o644); err != nil {
		t.Fatal(err)
	}

	seamOriginCommit(t, workDir, "chore: pin private registries", files)

	env[seamTrustBundleEnv] = caFile
	env["REGISTRY_PROXY_MANIFEST"] = `{"endpoint":"` + endpoint + `","binding":"intercept","routes":[{"prefix":"r0","upstreamHost":"` +
		seamInterceptHost + `","upstreamScheme":"https","enforcedPaths":[{"ecosystem":"npm","path":"/allowed"}]}]}`
	return env, up
}

// seamBridgeUnixToTCP accepts on the unix socket path and relays each
// connection byte for byte to the TCP address: the host half of the bridge
// seam-netns starts.
func seamBridgeUnixToTCP(t *testing.T, path, addr string) {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() }) //nolint:errcheck
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				up, err := net.Dial("tcp", addr)
				if err != nil {
					return
				}
				defer up.Close()
				done := make(chan struct{})
				go func() {
					io.Copy(c, up) //nolint:errcheck
					close(done)
				}()
				io.Copy(up, c) //nolint:errcheck
				up.(*net.TCPConn).CloseWrite()
				<-done
			}()
		}
	}()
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
		driverRuns: []seamtest.DriverRun{{Sh: agent, Stdout: seamResult(seamOutcomeLine("blocked", "intercept"))}},
	})
	r.res.WantExit(t, 0)

	env := seamAgentEnv(t, at)
	bundle := routeEnv[seamTrustBundleEnv]
	for _, name := range []string{"SSL_CERT_FILE", "GIT_SSL_CAINFO", "NODE_EXTRA_CA_CERTS"} {
		if env[name] != bundle {
			t.Errorf("Agent env %s = %q; want the trust bundle %q", name, env[name], bundle)
		}
	}
	assertSeamJVMTruststoreHoldsBoxCA(t, env["JAVA_TOOL_OPTIONS"], bundle)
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
		driverRuns: []seamtest.DriverRun{{Stdout: seamResult(seamOutcomeLine("blocked", "never"))}},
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

// seamNpmTarball is a real npm package tarball (one package/package.json) with
// the digests a lockfile pins: the sha1 yarn classic carries as a resolved
// fragment and the sha512 SRI string npm records as integrity.
type seamNpmTarball struct {
	bytes     []byte
	pkgJSON   string
	sha1Hex   string
	integrity string
}

func newSeamNpmTarball(t *testing.T, name, version string) seamNpmTarball {
	t.Helper()
	pkgJSON := `{"name":"` + name + `","version":"` + version + `"}`
	var raw strings.Builder
	gz := gzip.NewWriter(&raw)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "package/package.json", Mode: 0o644, Size: int64(len(pkgJSON))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(pkgJSON)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	b := []byte(raw.String())
	s1 := sha1.Sum(b)
	s512 := sha512.Sum512(b)
	return seamNpmTarball{bytes: b, pkgJSON: pkgJSON, sha1Hex: hex.EncodeToString(s1[:]),
		integrity: "sha512-" + base64.StdEncoding.EncodeToString(s512[:])}
}

// seamNodeDNSPreload writes a Node --require preload that resolves
// seamInterceptHost to 127.0.0.1 and passes every other name through. It is
// this seam's stand-in for the Runner's guest /etc/hosts entry (bwrap.go
// interceptHosts), as seamGetMain's fixed dial is for the Go client: a real
// yarn or npm dials by name, and there is no Runner here to steer it. A cell
// passes it on the package manager's own command line, never through box's env.
func seamNodeDNSPreload(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "steer-registry.js")
	js := `const dns = require('dns');
const real = dns.lookup;
dns.lookup = function (host, options, cb) {
  if (typeof options === 'function') { cb = options; options = {}; }
  if (typeof options === 'number') { options = { family: options }; }
  if (host !== '` + seamInterceptHost + `') { return real.call(this, host, options, cb); }
  if (options && options.all) { return process.nextTick(cb, null, [{ address: '127.0.0.1', family: 4 }]); }
  return process.nextTick(cb, null, '127.0.0.1', 4);
};
`
	if err := os.WriteFile(path, []byte(js), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	yarnBerryBinEnv   = "SPINDRIFT_YARN_BIN"
	yarnClassicBinEnv = "SPINDRIFT_YARN_CLASSIC_BIN"
	npmBinEnv         = "SPINDRIFT_NPM_BIN"
)

// seamInterceptPMCmd is seamNetnsCmd with driver-exec on PATH, so a lockfile
// filter that wrongly armed would show in the filter config the cells read.
func seamInterceptPMCmd(t *testing.T) func(*seamtest.Cmd) {
	t.Helper()
	netns := seamNetnsCmd(t, true)
	// git runs the lockfile filter as driver-exec off its PATH.
	execDir := filepath.Dir(seamtest.Build(t, "./driver-exec"))
	return func(c *seamtest.Cmd) {
		netns(c)
		c.PathDirs = append(c.PathDirs, execDir)
	}
}

// seamPMAgentSh is the Agent script of the real-package-manager cells: dump the
// env, probe the git filter config, run pm with the DNS steer, then
// capture its output, exit code and the tree's git status under at().
func seamPMAgentSh(t *testing.T, repo string, at func(string) string, pm string) string {
	t.Helper()
	return "cd '" + repo + "' && env >'" + at("env") + "'" +
		" && { git config --get-regexp '^filter\\.' >'" + at("filter") + "' || true; }" +
		" && NODE_OPTIONS=--require=" + seamNodeDNSPreload(t) +
		" " + pm + " >'" + at("pm.out") + "' 2>&1" +
		" ; echo $? >'" + at("pm.exit") + "'" +
		" ; git status --short >'" + at("status") + "'"
}

// seamAgentEnv is the Agent's recorded environment, keyed by variable name.
func seamAgentEnv(t *testing.T, at func(string) string) map[string]string {
	t.Helper()
	return envMap(strings.Split(strings.TrimSpace(string(readSeamFile(t, at("env")))), "\n"))
}

// seamRequestIndex is the position in seen of the first upstream request for
// path, or -1.
func seamRequestIndex(seen []string, path string) int {
	for i, req := range seen {
		if strings.HasPrefix(req, path+" ") {
			return i
		}
	}
	return -1
}

// assertSeamPMInstall holds the checks both real-package-manager cells share:
// box and the install exited 0, every upstream request carried the injected
// credential and none leaked into the Agent, no lockfile filter ran, and the
// install left every committed file in lockfiles (and the tree) unchanged. It
// returns the package manager's output and what the upstream saw.
func assertSeamPMInstall(t *testing.T, r seamRun, repo string, at func(string) string, up *seamUpstream, lockfiles ...string) (out string, seen []string) {
	t.Helper()
	r.res.WantExit(t, 0)
	out = string(readSeamFile(t, at("pm.out")))
	if got := strings.TrimSpace(string(readSeamFile(t, at("pm.exit")))); got != "0" {
		t.Fatalf("install exited %s:\n%s", got, out)
	}
	seen = up.seen()
	if len(seen) == 0 {
		t.Fatal("upstream saw no request")
	}
	for _, req := range seen {
		if !strings.Contains(req, " auth=Bearer "+seamCredential+" ") {
			t.Errorf("upstream request %q lacks the injected credential", req)
		}
	}
	for _, leak := range []string{"env", "pm.out"} {
		if strings.Contains(string(readSeamFile(t, at(leak))), seamCredential) {
			t.Errorf("the route credential leaked into the Agent's %s", leak)
		}
	}
	if got := string(readSeamFile(t, at("filter"))); got != "" {
		t.Errorf("filter config is set during the run:\n%s", got)
	}
	if got := string(readSeamFile(t, at("status"))); got != "" {
		t.Errorf("tracked files changed by the install; git status --short:\n%s", got)
	}
	for _, path := range lockfiles {
		if got, want := string(readSeamFile(t, filepath.Join(repo, path))), seamHeadBlob(t, repo, path); got != want {
			t.Errorf("%s = %q; want the committed %q", path, got, want)
		}
	}
	return out, seen
}

// TestBoxSeamInterceptRealYarnClassicInstallsThroughTheForwarder runs a real
// yarn 1.x as the Agent: `yarn install --frozen-lockfile` from a committed
// yarn.lock whose resolved URLs are the registry's real absolute URLs. Nothing
// is re-pointed and no lockfile filter exists, and no response body is ever
// repointed (Intercept rows only observe), so the install must succeed on the Forwarder alone.
// (seamInterceptRouteWith gives registryproxy.NewIntercept no rows, so nothing observes either.)
func TestBoxSeamInterceptRealYarnClassicInstallsThroughTheForwarder(t *testing.T) {
	t.Parallel()
	yarn := os.Getenv(yarnClassicBinEnv)
	if yarn == "" {
		t.Skip(yarnClassicBinEnv + " unset")
	}
	yarn, err := filepath.Abs(yarn)
	if err != nil {
		t.Fatal(err)
	}
	const name = "seam-yarn-pkg"
	tgz := newSeamNpmTarball(t, name, "1.0.0")
	tarballPath := "/allowed/" + name + "/-/" + name + "-1.0.0.tgz"

	repo := seamRepo(t)
	routeEnv, up := seamInterceptRouteWith(t, repo, map[string]string{
		".gitignore":   "node_modules/\n",
		"package.json": `{"name":"app","version":"1.0.0","private":true,"dependencies":{"` + name + `":"^1.0.0"}}` + "\n",
		".npmrc": "registry=https://" + seamInterceptHost + "/allowed/\n//" + seamInterceptHost +
			"/allowed/:_authToken=${" + seamUnsetNpmrcVar + "}\n",
		"yarn.lock": "# THIS IS AN AUTOGENERATED FILE. DO NOT EDIT THIS FILE DIRECTLY.\n# yarn lockfile v1\n\n\n" +
			name + "@^1.0.0:\n  version \"1.0.0\"\n  resolved \"https://" + seamInterceptHost + tarballPath +
			"#" + tgz.sha1Hex + "\"\n  integrity " + tgz.integrity + "\n",
	}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tarballPath {
			http.NotFound(w, r)
			return
		}
		w.Write(tgz.bytes) //nolint:errcheck
	})

	art := t.TempDir()
	at := func(name string) string { return filepath.Join(art, name) }
	agent := seamPMAgentSh(t, repo, at, "'"+yarn+"' install --frozen-lockfile --non-interactive --no-progress --cache-folder '"+at("yarn-cache")+"'")

	r := runBoxSeam(t, seamCase{
		repo:       repo,
		env:        routeEnv,
		cmd:        seamInterceptPMCmd(t),
		driverRuns: []seamtest.DriverRun{{Sh: agent, Stdout: seamResult(seamOutcomeLine("blocked", "yarn-classic-install"))}},
	})
	_, seen := assertSeamPMInstall(t, r, repo, at, up, ".npmrc", "yarn.lock", "package.json")

	if got := string(readSeamFile(t, filepath.Join(repo, "node_modules", name, "package.json"))); got != tgz.pkgJSON {
		t.Errorf("installed package.json = %q; want the upstream tarball's %q", got, tgz.pkgJSON)
	}
	if !strings.HasPrefix(seen[0], tarballPath+" ") {
		t.Errorf("upstream saw %q; want the lockfile's tarball path first", seen)
	}
	env := seamAgentEnv(t, at)
	if env[seamUnsetNpmrcVar] == "" {
		t.Errorf("Agent env lacks the inert placeholder for %s, so yarn classic would not start", seamUnsetNpmrcVar)
	}
}

// TestBoxSeamInterceptRealYarnBerryInstallsThroughTheForwarder runs a real
// yarn berry as the Agent: `yarn install` with the registry's real https URL in
// the committed .yarnrc.yml. Config Binding must re-point berry at a loopback
// http Forwarder and whitelist it (YN0081 otherwise); under Intercept Binding
// the URL is https on the route host, so nothing is re-pointed or whitelisted
// and the install must succeed on the Forwarder alone. The install is not
// immutable, so yarn.lock is git-ignored: the committed .yarnrc.yml and
// package.json are what the cell holds unchanged.
func TestBoxSeamInterceptRealYarnBerryInstallsThroughTheForwarder(t *testing.T) {
	t.Parallel()
	yarn := os.Getenv(yarnBerryBinEnv)
	if yarn == "" {
		t.Skip(yarnBerryBinEnv + " unset")
	}
	yarn, err := filepath.Abs(yarn)
	if err != nil {
		t.Fatal(err)
	}
	const name = "seam-berry-pkg"
	tgz := newSeamNpmTarball(t, name, "1.0.0")
	tarballPath := "/allowed/" + name + "/-/" + name + "-1.0.0.tgz"
	packument := `{"name":"` + name + `","dist-tags":{"latest":"1.0.0"},` +
		// Berry 4.x quarantines versions younger than its minimal age gate.
		`"time":{"1.0.0":"2020-01-01T00:00:00.000Z"},"versions":{"1.0.0":{"name":"` + name +
		`","version":"1.0.0","dist":{"tarball":"https://` + seamInterceptHost + tarballPath +
		`","shasum":"` + tgz.sha1Hex + `","integrity":"` + tgz.integrity + `"}}}}`

	repo := seamRepo(t)
	routeEnv, up := seamInterceptRouteWith(t, repo, map[string]string{
		".gitignore": "node_modules/\n.yarn/\n.pnp.*\nyarn.lock\n",
		// Berry rewrites package.json in its own layout, so commit that layout.
		"package.json": "{\n  \"name\": \"app\",\n  \"version\": \"1.0.0\",\n  \"private\": true,\n  \"dependencies\": {\n    \"" + name + "\": \"^1.0.0\"\n  }\n}\n",
		".yarnrc.yml":  "nodeLinker: node-modules\nnpmRegistryServer: \"https://" + seamInterceptHost + "/allowed/\"\n",
	}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/allowed/" + name:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, packument) //nolint:errcheck
		case tarballPath:
			w.Write(tgz.bytes) //nolint:errcheck
		default:
			http.NotFound(w, r)
		}
	})

	art := t.TempDir()
	at := func(name string) string { return filepath.Join(art, name) }
	// Hermetic like the Config harness; none of these re-points the registry.
	agent := seamPMAgentSh(t, repo, at, "YARN_ENABLE_TELEMETRY=0 YARN_ENABLE_GLOBAL_CACHE=0 YARN_ENABLE_IMMUTABLE_INSTALLS=0"+
		" YARN_CACHE_FOLDER='"+at("yarn-cache")+"' '"+yarn+"' install")

	r := runBoxSeam(t, seamCase{
		repo:       repo,
		env:        routeEnv,
		cmd:        seamInterceptPMCmd(t),
		driverRuns: []seamtest.DriverRun{{Sh: agent, Stdout: seamResult(seamOutcomeLine("blocked", "yarn-berry-install"))}},
	})
	out, seen := assertSeamPMInstall(t, r, repo, at, up, ".yarnrc.yml", "package.json")

	if got := string(readSeamFile(t, filepath.Join(repo, "node_modules", name, "package.json"))); got != tgz.pkgJSON {
		t.Errorf("installed package.json = %q; want the upstream tarball's %q", got, tgz.pkgJSON)
	}
	if strings.Contains(out, "YN0081") {
		t.Errorf("something re-pointed yarn at an http registry, which it refuses (YN0081):\n%s", out)
	}
	index := func(path string) int { return seamRequestIndex(seen, path) }
	pi, ti := index("/allowed/"+name), index(tarballPath)
	if pi < 0 || ti < pi {
		t.Errorf("upstream saw %q; want the packument request, then the tarball", seen)
	}
	env := seamAgentEnv(t, at)
	for _, v := range []string{"YARN_NPM_REGISTRY_SERVER", "YARN_UNSAFE_HTTP_WHITELIST"} {
		if val, ok := env[v]; ok {
			t.Errorf("Agent env sets %s=%q; Intercept Binding re-points nothing", v, val)
		}
	}
}

// TestBoxSeamInterceptRealNpmCiInstallsThroughTheForwarder runs a real npm as
// the Agent: `npm ci` from a committed package-lock.json whose resolved URLs
// are the registry's real absolute URLs. One dependency is pinned by a resolved
// URL; the other has no resolved, so npm fetches its packument and follows the
// absolute dist.tarball the upstream serves. Nothing is re-pointed and no
// lockfile filter exists, and no response body is ever repointed (Intercept rows
// only observe; seamInterceptRouteWith gives registryproxy.NewIntercept none).
func TestBoxSeamInterceptRealNpmCiInstallsThroughTheForwarder(t *testing.T) {
	t.Parallel()
	npm := os.Getenv(npmBinEnv)
	if npm == "" {
		t.Skip(npmBinEnv + " unset")
	}
	npm, err := filepath.Abs(npm)
	if err != nil {
		t.Fatal(err)
	}
	const pinned, viaPackument = "seam-npm-pinned", "seam-npm-packument"
	pinnedTgz := newSeamNpmTarball(t, pinned, "1.0.0")
	packTgz := newSeamNpmTarball(t, viaPackument, "1.0.0")
	base := "https://" + seamInterceptHost + "/allowed/"
	tarballPath := func(name string) string { return "/allowed/" + name + "/-/" + name + "-1.0.0.tgz" }
	tarballURL := func(name string) string { return "https://" + seamInterceptHost + tarballPath(name) }
	packument := `{"name":"` + viaPackument + `","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":"` +
		viaPackument + `","version":"1.0.0","dist":{"tarball":"` + tarballURL(viaPackument) +
		`","integrity":"` + packTgz.integrity + `"}}}}`

	repo := seamRepo(t)
	routeEnv, up := seamInterceptRouteWith(t, repo, map[string]string{
		".gitignore": "node_modules/\n",
		"package.json": `{"name":"app","version":"1.0.0","private":true,"dependencies":{"` +
			pinned + `":"1.0.0","` + viaPackument + `":"1.0.0"}}` + "\n",
		".npmrc": "registry=" + base + "\n//" + seamInterceptHost + "/allowed/:_authToken=${" + seamUnsetNpmrcVar + "}\n",
		"package-lock.json": `{"name":"app","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{` +
			`"":{"name":"app","version":"1.0.0","dependencies":{"` + pinned + `":"1.0.0","` + viaPackument + `":"1.0.0"}},` +
			`"node_modules/` + pinned + `":{"version":"1.0.0","resolved":"` + tarballURL(pinned) +
			`","integrity":"` + pinnedTgz.integrity + `"},` +
			`"node_modules/` + viaPackument + `":{"version":"1.0.0","integrity":"` + packTgz.integrity + `"}}}` + "\n",
	}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tarballPath(pinned):
			w.Write(pinnedTgz.bytes) //nolint:errcheck
		case tarballPath(viaPackument):
			w.Write(packTgz.bytes) //nolint:errcheck
		case "/allowed/" + viaPackument:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, packument) //nolint:errcheck
		default:
			http.NotFound(w, r)
		}
	})

	art := t.TempDir()
	at := func(name string) string { return filepath.Join(art, name) }
	agent := seamPMAgentSh(t, repo, at, "'"+npm+"' ci --no-audit --no-fund --no-update-notifier --cache '"+at("npm-cache")+"'")

	r := runBoxSeam(t, seamCase{
		repo:       repo,
		env:        routeEnv,
		cmd:        seamInterceptPMCmd(t),
		driverRuns: []seamtest.DriverRun{{Sh: agent, Stdout: seamResult(seamOutcomeLine("blocked", "npm-ci"))}},
	})
	out, seen := assertSeamPMInstall(t, r, repo, at, up, ".npmrc", "package-lock.json", "package.json")

	for name, tgz := range map[string]seamNpmTarball{pinned: pinnedTgz, viaPackument: packTgz} {
		if got := string(readSeamFile(t, filepath.Join(repo, "node_modules", name, "package.json"))); got != tgz.pkgJSON {
			t.Errorf("installed %s package.json = %q; want the upstream tarball's %q", name, got, tgz.pkgJSON)
		}
	}
	index := func(path string) int { return seamRequestIndex(seen, path) }
	if index(tarballPath(pinned)) < 0 {
		t.Errorf("upstream saw %q; want the lockfile's resolved tarball path", seen)
	}
	pi, ti := index("/allowed/"+viaPackument), index(tarballPath(viaPackument))
	if pi < 0 || ti < pi {
		t.Errorf("upstream saw %q; want the packument request, then the tarball its dist.tarball names", seen)
	}
	// Unlike yarn classic, npm starts past an unset ${VAR} in .npmrc, so the Box
	// exports no placeholder for it.
	if strings.Contains(out, "Failed to replace env") {
		t.Errorf("npm choked on the unset %s reference:\n%s", seamUnsetNpmrcVar, out)
	}
}

// seamTCPRoute is seamInterceptRoute over the secret-gated TCP transport.
func seamTCPRoute(t *testing.T, workDir string) (env map[string]string, up *seamUpstream) {
	t.Helper()
	return seamInterceptRouteOver(t, workDir, map[string]string{
		".npmrc": "registry=https://" + seamInterceptHost + "/\n",
	}, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "from upstream") //nolint:errcheck
	}, true)
}

// TestBoxSeamInterceptBindingServesTheAgentOverTCP is the Forwarder cell over
// the TCP transport: the real raw-relay Forwarder (driver-exec) writes the
// secret preamble to a real ListenAndServeTCPTLS proxy and relays the Agent's
// TLS untouched, so the path-set, credential injection and 403 hold as over a
// unix socket, and the secret rides the Forwarder's env, never its argv.
func TestBoxSeamInterceptBindingServesTheAgentOverTCP(t *testing.T) {
	t.Parallel()
	repo := seamRepo(t)
	routeEnv, up := seamTCPRoute(t, repo)
	art := t.TempDir()
	at := func(name string) string { return filepath.Join(art, name) }
	agent := "for f in /proc/[0-9]*/cmdline; do tr '\\0' ' ' <\"$f\"; echo; done >'" + at("argv") + "' 2>/dev/null" +
		" && " + seamGetHelper + " " + seamInterceptHost + " /allowed/pkg >'" + at("allowed") + "'" +
		" && " + seamGetHelper + " " + seamInterceptHost + " /elsewhere >'" + at("denied") + "'"

	r := runBoxSeam(t, seamCase{
		repo:       repo,
		env:        routeEnv,
		cmd:        seamInterceptPMCmd(t),
		driverRuns: []seamtest.DriverRun{{Sh: agent, Stdout: seamResult(seamOutcomeLine("blocked", "intercept-tcp"))}},
	})
	r.res.WantExit(t, 0)

	if got := string(readSeamFile(t, at("allowed"))); got != "200\nfrom upstream" {
		t.Errorf("GET inside the path-set over TCP = %q; want 200 and the upstream body", got)
	}
	if got := string(readSeamFile(t, at("denied"))); !strings.HasPrefix(got, "403\n") {
		t.Errorf("GET outside the path-set over TCP = %q; want 403", got)
	}
	if got := up.seen(); len(got) != 1 || !strings.HasPrefix(got[0], "/allowed/pkg auth=Bearer "+seamCredential+" ") {
		t.Errorf("upstream saw %q; want exactly the one credentialed /allowed/pkg request", got)
	}
	if argv := string(readSeamFile(t, at("argv"))); !strings.Contains(argv, "forward-registry-tcp") {
		t.Errorf("the scan of /proc/*/cmdline did not see the Forwarder, so it proves nothing:\n%s", argv)
	} else if strings.Contains(argv, seamTCPSecret) {
		t.Errorf("the TCP secret is on a process argv:\n%s", argv)
	}
}

// TestBoxSeamInterceptBindingTCPWrongSecretReachesNothing gives the Box a
// secret the proxy does not hold: the proxy closes each connection before the
// handshake, so the Agent's GET fails and the upstream sees nothing.
func TestBoxSeamInterceptBindingTCPWrongSecretReachesNothing(t *testing.T) {
	t.Parallel()
	repo := seamRepo(t)
	routeEnv, up := seamTCPRoute(t, repo)
	routeEnv["REGISTRY_PROXY_TCP_SECRET"] = strings.ToUpper(seamTCPSecret)
	art := t.TempDir()
	at := func(name string) string { return filepath.Join(art, name) }
	agent := seamGetHelper + " " + seamInterceptHost + " /allowed/pkg >'" + at("out") + "' 2>&1; echo $? >'" + at("exit") + "'"

	r := runBoxSeam(t, seamCase{
		repo:       repo,
		env:        routeEnv,
		cmd:        seamInterceptPMCmd(t),
		driverRuns: []seamtest.DriverRun{{Sh: agent, Stdout: seamResult(seamOutcomeLine("blocked", "intercept-tcp-bad"))}},
	})
	r.res.WantExit(t, 0)
	if got := strings.TrimSpace(string(readSeamFile(t, at("exit")))); got == "0" {
		t.Errorf("the Agent's GET succeeded with a wrong preamble secret:\n%s", readSeamFile(t, at("out")))
	}
	if got := up.seen(); len(got) != 0 {
		t.Errorf("upstream saw %q; want nothing", got)
	}
}

// assertSeamJVMTruststoreHoldsBoxCA checks the JVM row of the Runtime trust
// table: the Agent's JAVA_TOOL_OPTIONS names a truststore file generated from
// the bundle, which holds the Box CA root. No JDK is in the closure, so this
// reads the file rather than completing a handshake; runtimetrust's unit tests
// pin the JKS format.
func assertSeamJVMTruststoreHoldsBoxCA(t *testing.T, opts, bundle string) {
	t.Helper()
	const flag = "-Djavax.net.ssl.trustStore="
	var store string
	for _, f := range strings.Fields(opts) {
		if p, ok := strings.CutPrefix(f, flag); ok {
			store = p
		}
	}
	if store == "" {
		t.Fatalf("Agent JAVA_TOOL_OPTIONS = %q; want %s<file>", opts, flag)
	}
	block, _ := pem.Decode(readSeamFile(t, bundle))
	if block == nil {
		t.Fatalf("no certificate in the trust bundle %s", bundle)
	}
	if !bytes.Contains(readSeamFile(t, store), block.Bytes) {
		t.Errorf("truststore %s does not hold the Box CA root", store)
	}
}
