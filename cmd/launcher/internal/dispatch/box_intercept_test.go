package dispatch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryvocab"
	"spindrift.dev/launcher/internal/runner"
)

const interceptHost = "registry.example.com"

func interceptConfig(upstreamURL, credential string) Config {
	cfg := retryConfig(3, 0, 0)
	cfg.RegistryProxyBinding = registryvocab.BindingIntercept
	cfg.RegistryProxyRoutes = registryproxy.AssignPrefixes([]registryproxy.Route{{
		MatchHost:     interceptHost + ":443",
		Upstream:      upstreamURL,
		Credential:    credential,
		EnforcedPaths: []string{"/allowed"},
	}})
	return cfg
}

func interceptRunner(run func(box runner.Box)) *runner.Fake {
	fr := runner.NewFake()
	fr.RegistryProxyTransportEndpoint = registrymanifest.NewUnixEndpoint("")
	fr.RunFunc = func(box runner.Box) error {
		run(box)
		box.Output.Write([]byte("SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok nonce=" + box.Env["RUN_NONCE"] + "\n")) //nolint:errcheck
		return nil
	}
	return fr
}

// boxClient is the Box side of Intercept Binding: it reaches the mounted
// socket whatever host the URL names (the Forwarder's job) and trusts only
// the Box CA the Runner was handed.
func boxClient(t *testing.T, box runner.Box) *http.Client {
	t.Helper()
	if len(box.Sockets) != 1 {
		t.Fatalf("box.Sockets = %+v, want exactly the registry proxy mount", box.Sockets)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(box.Intercept.BoxCACert) {
		t.Fatal("box.Intercept.BoxCACert holds no certificate")
	}
	sock := box.Sockets[0].Source
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
		TLSClientConfig:   &tls.Config{RootCAs: roots},
		DisableKeepAlives: true,
	}}
}

func TestRunOnce_InterceptBinding_UnixSocketServesTLSWithRouteCredential(t *testing.T) {
	var gotAuth, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		io.WriteString(w, "from upstream") //nolint:errcheck
	}))
	defer upstream.Close()

	var allowedBody string
	var allowedStatus, deniedStatus int
	var hosts []string
	fr := interceptRunner(func(box runner.Box) {
		hosts = box.Intercept.RouteHosts
		client := boxClient(t, box)
		resp, err := client.Get("https://" + interceptHost + "/allowed/pkg")
		if err != nil {
			t.Errorf("GET inside the path-set: %v", err)
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close() //nolint:errcheck
		allowedStatus, allowedBody = resp.StatusCode, string(b)

		resp, err = client.Get("https://" + interceptHost + "/elsewhere")
		if err != nil {
			t.Errorf("GET outside the path-set: %v", err)
			return
		}
		resp.Body.Close() //nolint:errcheck
		deniedStatus = resp.StatusCode
	})

	d := newTestDispatch(t, interceptConfig(upstream.URL, "s3kr1t"), fr, fakeDriver{}, RealClock())
	if result := d.Run(); !result.ok() {
		t.Fatalf("Run: want succeeded, got %+v", result)
	}
	if len(hosts) != 1 || hosts[0] != interceptHost {
		t.Errorf("box.Intercept.RouteHosts = %v, want [%s] (the match-host without its port)", hosts, interceptHost)
	}
	if allowedStatus != http.StatusOK || allowedBody != "from upstream" {
		t.Errorf("inside the path-set: got %d %q, want 200 \"from upstream\"", allowedStatus, allowedBody)
	}
	if gotPath != "/allowed/pkg" || gotAuth != "Bearer s3kr1t" {
		t.Errorf("upstream saw path %q, Authorization %q; want /allowed/pkg and the route credential", gotPath, gotAuth)
	}
	if deniedStatus != http.StatusForbidden {
		t.Errorf("outside the path-set: got %d, want 403", deniedStatus)
	}
}

func TestRunOnce_InterceptBinding_BoxNeverSeesCAPrivateKey(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()

	// The CA key lives only in the launcher's memory and boxca never
	// PEM-encodes it, so the test cannot name it. This scan catches only a
	// PEM-armored key written to disk, not raw DER or a struct dump.
	const keyMarker = "PRIVATE KEY"
	leaks := func(root string) (found []string) {
		err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !e.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), keyMarker) {
				found = append(found, p)
			}
			return nil
		})
		if err != nil {
			// t.Errorf, not Fatalf: the fake runner calls this off the test goroutine.
			t.Errorf("scanning %s for a private key: %v", root, err)
		}
		return found
	}

	var box runner.Box
	var proxyDirLeaks []string
	fr := interceptRunner(func(b runner.Box) {
		box = b
		// The socket directory is removed when the Dispatch ends, so scan it
		// while the Box runs.
		proxyDirLeaks = leaks(filepath.Dir(b.Sockets[0].Source))
	})
	logDir := tempLogDir(t)
	f, err := NewFactory(interceptConfig(upstream.URL, ""), logDir, fr, fakeDriver{}, RealClock())
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	t.Cleanup(f.Cleanup)
	if result := f.New("1", "t").Run(); !result.ok() {
		t.Fatalf("Run: want succeeded, got %+v", result)
	}
	if got := leaks(logDir); len(got) > 0 {
		t.Errorf("Dispatch log files carry a private key: %v", got)
	}
	if len(proxyDirLeaks) > 0 {
		t.Errorf("proxy socket directory carries a private key: %v", proxyDirLeaks)
	}
	if !box.Intercept.On() {
		t.Fatal("box.Intercept is off under Intercept Binding")
	}
	if err := box.Intercept.Validate(); err != nil {
		t.Errorf("box.Intercept.Validate() = %v", err)
	}
	if strings.Contains(string(box.Intercept.BoxCACert), "PRIVATE KEY") {
		t.Error("box.Intercept.BoxCACert carries a private key")
	}
	for k, v := range box.Env {
		if strings.Contains(v, "PRIVATE KEY") {
			t.Errorf("box.Env[%q] carries a private key", k)
		}
	}
}

func TestRunOnce_InterceptBinding_EachBoxGetsItsOwnCA(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()

	var certs []string
	fr := interceptRunner(func(b runner.Box) { certs = append(certs, string(b.Intercept.BoxCACert)) })
	d := newTestDispatch(t, interceptConfig(upstream.URL, ""), fr, fakeDriver{}, RealClock())
	if result := d.Run(); !result.ok() {
		t.Fatalf("Run: want succeeded, got %+v", result)
	}
	if result := d.Fix(1, "ci failure"); !result.ok() {
		t.Fatalf("Fix: want succeeded, got %+v", result)
	}
	if len(certs) != 2 || certs[0] == "" || certs[0] == certs[1] {
		t.Errorf("Boxes got CA certs %d / equal=%v, want two distinct non-empty certificates", len(certs), len(certs) == 2 && certs[0] == certs[1])
	}
}

func TestRunOnce_InterceptBinding_TCPTransportRefused(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer upstream.Close()

	fr := runner.NewFake()
	fr.RegistryProxyTransportEndpoint = registrymanifest.NewTCPEndpoint("host.docker.internal", "")
	d := newTestDispatch(t, interceptConfig(upstream.URL, ""), fr, fakeDriver{}, RealClock())
	result := d.Run()
	if result.ok() {
		t.Fatal("Run succeeded, want Intercept Binding refused over the TCP transport")
	}
	if len(fr.RunCalls) != 0 {
		t.Errorf("runner ran %d Boxes, want none", len(fr.RunCalls))
	}
}
