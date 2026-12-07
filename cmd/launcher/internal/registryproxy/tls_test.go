package registryproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/boxca"
	"spindrift.dev/launcher/internal/registryvocab"
)

// tlsHarness serves NewIntercept over a unix-socket TLS listener behind a Box
// CA for hosts, and returns a client that trusts that CA and reaches the
// socket whatever host the URL names, as the Box's /etc/hosts-style redirect
// will.
func tlsHarness(t *testing.T, routes []Route, hosts ...string) *http.Client {
	t.Helper()
	return tlsHarnessRows(t, nil, routes, hosts...)
}

// tlsHarnessRows is tlsHarness with rewrite rows, which Intercept Binding runs
// in observe mode.
func tlsHarnessRows(t *testing.T, rows []registryvocab.RewriteRow, routes []Route, hosts ...string) *http.Client {
	t.Helper()
	ca, err := boxca.New(hosts, time.Hour)
	if err != nil {
		t.Fatalf("boxca.New: %v", err)
	}
	h, err := NewIntercept(AssignPrefixes(routes), rows)
	if err != nil {
		t.Fatalf("NewIntercept: %v", err)
	}
	// Not t.TempDir(): its path can overflow AF_UNIX sun_path on macOS.
	dir, err := os.MkdirTemp("", "rp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	p := &Proxy{Handler: h}
	if err := p.ListenAndServeTLS(sock, ca.GetCertificate); err != nil {
		t.Fatalf("ListenAndServeTLS: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.RootPEM())
	return tlsClient(sock, pool)
}

func tlsClient(sock string, roots *x509.CertPool) *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
		TLSClientConfig:   &tls.Config{RootCAs: roots},
		DisableKeepAlives: true,
	}
	return &http.Client{
		Transport:     tr,
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func TestNewIntercept_TrustingClientReachesUpstreamWithRealHostAndPath(t *testing.T) {
	var gotPath, gotAuth string
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.EscapedPath(), r.Header.Get("Authorization")
		io.WriteString(w, "ok")
	})
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL, Credential: "tok"}}, "registry.example.com")

	req, _ := http.NewRequest(http.MethodGet, "https://registry.example.com/@scope%2fpkg/-/pkg-1.tgz", nil)
	req.Header.Set("Authorization", "Bearer client-supplied")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("got %d %q, want 200 ok", resp.StatusCode, body)
	}
	if gotPath != "/@scope%2fpkg/-/pkg-1.tgz" {
		t.Errorf("upstream path = %q, want the request's exact escaped path", gotPath)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("upstream Authorization = %q, want %q", gotAuth, "Bearer tok")
	}
}

func TestNewIntercept_ServerNameAloneSelectsTheRoute(t *testing.T) {
	var hitsA, hitsB atomic.Int32
	upA := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		io.WriteString(w, "a:"+r.Header.Get("Authorization"))
	})
	upB := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		io.WriteString(w, "b:"+r.Header.Get("Authorization"))
	})
	client := tlsHarness(t, []Route{
		{MatchHost: "registry-a.example", EnforcedPaths: []string{"/"}, Upstream: upA.URL, Credential: "ta"},
		{MatchHost: "registry-b.example:8443", EnforcedPaths: []string{"/"}, Upstream: upB.URL, Credential: "tb"},
	}, "registry-a.example", "registry-b.example")

	// Host names the other route, so only the server name can pick the route.
	for _, c := range []struct{ host, hostHeader, want string }{
		{"registry-a.example", "registry-b.example", "a:Bearer ta"},
		{"registry-b.example", "registry-a.example", "b:Bearer tb"},
	} {
		req, err := http.NewRequest(http.MethodGet, "https://"+c.host+"/same/path", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = c.hostHeader
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", c.host, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != c.want {
			t.Errorf("%s: body = %q, want %q", c.host, body, c.want)
		}
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Errorf("upstream hits = %d/%d, want 1/1", hitsA.Load(), hitsB.Load())
	}
}

func TestNewIntercept_NonRouteServerNameFailsHandshake(t *testing.T) {
	var hits atomic.Int32
	up := newUpstream(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL}}, "registry.example.com")

	resp, err := client.Get("https://elsewhere.example.org/x")
	if err == nil {
		resp.Body.Close()
		t.Fatal("handshake for a non-route server name succeeded")
	}
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "remote error" {
		t.Errorf("error %v is not a TLS alert from the server", err)
	}
	var verify *tls.CertificateVerificationError
	if errors.As(err, &verify) {
		t.Errorf("client rejected an issued certificate: %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("upstream saw %d requests, want 0", hits.Load())
	}
}

func TestNewIntercept_ClientNotTrustingBoxCAFailsHandshake(t *testing.T) {
	var hits atomic.Int32
	up := newUpstream(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	routes := []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL}}
	trusting := tlsHarness(t, routes, "registry.example.com")
	// Same socket, but a pool that lacks the Box CA.
	dial := trusting.Transport.(*http.Transport).DialContext
	untrusting := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext:     dial,
			TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()},
		},
	}
	resp, err := untrusting.Get("https://registry.example.com/x")
	if err == nil {
		resp.Body.Close()
		t.Fatal("client without the Box CA completed a handshake")
	}
	var verify *tls.CertificateVerificationError
	if !errors.As(err, &verify) {
		t.Errorf("error %v is not the client rejecting the certificate", err)
	}
	if hits.Load() != 0 {
		t.Errorf("upstream saw %d requests, want 0", hits.Load())
	}
}

func TestNewIntercept_CAHostWithoutRouteIs404NamingTheServerName(t *testing.T) {
	var hits atomic.Int32
	up := newUpstream(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL}}, "registry.example.com", "orphan.example.com")

	resp, err := client.Get("https://orphan.example.com/x")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "no route for this server name") {
		t.Errorf("got %d %q, want 404 naming the server name", resp.StatusCode, body)
	}
	if hits.Load() != 0 {
		t.Errorf("upstream saw %d requests, want 0", hits.Load())
	}
}

func TestNewIntercept_RejectsDuplicateRouteHosts(t *testing.T) {
	routes := AssignPrefixes([]Route{
		{MatchHost: "Registry.Example:443", EnforcedPaths: []string{"/"}, Upstream: "http://a.invalid"},
		{MatchHost: "registry.example", EnforcedPaths: []string{"/"}, Upstream: "http://b.invalid"},
	})
	if _, err := NewIntercept(routes, nil); err == nil {
		t.Fatal("NewIntercept accepted two routes with the same host")
	}
}

func TestNewIntercept_PathOutsideThePathSetIs403NamingTheSet(t *testing.T) {
	var hits atomic.Int32
	up := newUpstream(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/index"}, Upstream: up.URL}}, "registry.example.com")

	resp, err := client.Get("https://registry.example.com/elsewhere/x")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	for _, want := range []string{"not in the route's path-set", "/index"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("body %q lacks %q", body, want)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("upstream saw %d requests, want 0", hits.Load())
	}
}

func TestNewIntercept_OnlyGetAndHeadAreAllowed(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
	})
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL}}, "registry.example.com")

	for _, m := range []string{http.MethodGet, http.MethodHead} {
		req, _ := http.NewRequest(m, "https://registry.example.com/x", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s status = %d, want 200", m, resp.StatusCode)
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req, _ := http.NewRequest(m, "https://registry.example.com/x", strings.NewReader("body"))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s status = %d, want 405", m, resp.StatusCode)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodHead {
		t.Errorf("upstream saw methods %v, want [GET HEAD]", methods)
	}
}

func TestNewIntercept_UnauthenticatedRouteForwardsNoAuthorization(t *testing.T) {
	var present bool
	var got string
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		_, present = r.Header["Authorization"]
		got = r.Header.Get("Authorization")
	})
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL}}, "registry.example.com")

	req, _ := http.NewRequest(http.MethodGet, "https://registry.example.com/x", nil)
	req.Header.Set("Authorization", "Bearer client-supplied")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()
	if present {
		t.Errorf("upstream saw Authorization %q, want none", got)
	}
}

func TestNewIntercept_WithNoRowsResponseBodyIsReturnedUnmodified(t *testing.T) {
	bodies := map[string]string{}
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, bodies[r.URL.Path])
	})
	host := strings.TrimPrefix(up.URL, "http://")
	bodies["/config.json"] = `{"dl":"https://registry.example.com/api/v1/crates","api":"http://` + host + `"}`
	bodies["/left-pad"] = `{"name":"left-pad","versions":{"1.0.0":{"dist":{"tarball":"https://registry.example.com/left-pad/-/left-pad-1.0.0.tgz"}},"1.0.1":{"dist":{"tarball":"http://` + host + `/left-pad/-/left-pad-1.0.1.tgz"}}}}`
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL}}, "registry.example.com")

	for path, want := range bodies {
		resp, err := client.Get("https://registry.example.com" + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(got) != want {
			t.Errorf("%s: body = %q, want it byte-identical to %q", path, got, want)
		}
	}
}

func TestNewIntercept_RedirectIsRelayedNotFollowedAndCarriesNoCredential(t *testing.T) {
	var elsewhereHits atomic.Int32
	elsewhere := newUpstream(t, func(http.ResponseWriter, *http.Request) { elsewhereHits.Add(1) })
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/blob", http.StatusFound)
	})
	const cred = "s3kr1t-token"
	client := tlsHarness(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL, Credential: cred}}, "registry.example.com")

	resp, err := client.Get("https://registry.example.com/x")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != elsewhere.URL+"/blob" {
		t.Errorf("Location = %q, want %q", loc, elsewhere.URL+"/blob")
	}
	if elsewhereHits.Load() != 0 {
		t.Errorf("redirect target saw %d requests, want 0", elsewhereHits.Load())
	}
	if resp.Header.Get("Authorization") != "" {
		t.Error("relayed response carries an Authorization header")
	}
	var headers strings.Builder
	resp.Header.Write(&headers)
	if strings.Contains(headers.String(), cred) || strings.Contains(string(body), cred) {
		t.Error("relayed response leaks the route credential")
	}
}

// A Declared-path route (ADR 0079) reaches NewIntercept with EnforcedPaths set
// to its declared prefixes and no Ecosystems; it is enforced like a derived one.
func TestNewIntercept_DeclaredPathRoute_AdmitsInsideAndRefusesOutside(t *testing.T) {
	var hits atomic.Int32
	var gotPath, gotAuth string
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		io.WriteString(w, "ok")
	})
	client := tlsHarness(t, []Route{{
		MatchHost: "registry.example.com", DeclaredPathSet: true,
		Allow:         []string{"/api/pkgs", "/v2"},
		EnforcedPaths: []string{"/api/pkgs", "/v2"}, Upstream: up.URL, Credential: "tok",
	}}, "registry.example.com")

	resp, err := client.Get("https://registry.example.com/api/pkgs/left-pad/1.0.0")
	if err != nil {
		t.Fatalf("GET inside: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || gotPath != "/api/pkgs/left-pad/1.0.0" || gotAuth != "Bearer tok" {
		t.Errorf("inside: status %d path %q auth %q, want 200 with the credential", resp.StatusCode, gotPath, gotAuth)
	}

	before := hits.Load()
	resp, err = client.Get("https://registry.example.com/other/x")
	if err != nil {
		t.Fatalf("GET outside: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "/api/pkgs") {
		t.Errorf("outside: got %d %q, want 403 naming the prefixes", resp.StatusCode, body)
	}
	if hits.Load() != before {
		t.Errorf("upstream saw %d requests for the outside path, want 0", hits.Load()-before)
	}
}
