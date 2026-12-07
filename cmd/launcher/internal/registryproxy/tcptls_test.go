package registryproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/boxca"
)

const tcpTLSSecret = "0123456789abcdef0123456789abcdef"

// shortenPreambleTimeout restores preambleTimeout after the proxy's
// goroutines are gone: t.Cleanup is LIFO, so this runs after p.Close.
func shortenPreambleTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := preambleTimeout
	preambleTimeout = d
	t.Cleanup(func() { preambleTimeout = old })
}

type tcpTLSFixture struct {
	addr     string
	pool     *x509.CertPool
	certHits *atomic.Int32
}

func startTCPTLS(t *testing.T, routes []Route, hosts ...string) tcpTLSFixture {
	t.Helper()
	ca, err := boxca.New(hosts, time.Hour)
	if err != nil {
		t.Fatalf("boxca.New: %v", err)
	}
	h, err := NewIntercept(AssignPrefixes(routes), nil)
	if err != nil {
		t.Fatalf("NewIntercept: %v", err)
	}
	var hits atomic.Int32
	p := &Proxy{Handler: h}
	err = p.ListenAndServeTCPTLS("127.0.0.1:0", tcpTLSSecret, func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
		hits.Add(1)
		return ca.GetCertificate(hi)
	})
	if err != nil {
		t.Fatalf("ListenAndServeTCPTLS: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.RootPEM())
	return tcpTLSFixture{addr: p.Addr().String(), pool: pool, certHits: &hits}
}

func (f tcpTLSFixture) dial(t *testing.T) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", f.addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// assertClosedWithoutCert requires the server to drop c (EOF or reset, not a
// read deadline) and to never have asked for a certificate.
func (f tcpTLSFixture) assertClosedWithoutCert(t *testing.T, c net.Conn) {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(c); err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Fatalf("conn still open after the preamble should have been rejected: %v", err)
		}
	}
	if n := f.certHits.Load(); n != 0 {
		t.Errorf("GetCertificate called %d times, want 0", n)
	}
}

// handshake runs a TLS client handshake over c as the toolchain would.
func (f tcpTLSFixture) handshake(c net.Conn, host string) error {
	tc := tls.Client(c, &tls.Config{RootCAs: f.pool, ServerName: host})
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	return tc.Handshake()
}

func TestListenAndServeTCPTLS_CorrectPreambleThenTLSReachesUpstream(t *testing.T) {
	var gotPath, gotAuth string
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.EscapedPath(), r.Header.Get("Authorization")
		io.WriteString(w, "ok")
	})
	f := startTCPTLS(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL, Credential: "tok"}}, "registry.example.com")

	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				c, err := d.DialContext(ctx, "tcp", f.addr)
				if err != nil {
					return nil, err
				}
				if _, err := io.WriteString(c, tcpTLSSecret); err != nil {
					c.Close()
					return nil, err
				}
				return c, nil
			},
			TLSClientConfig:   &tls.Config{RootCAs: f.pool},
			DisableKeepAlives: true,
		},
	}
	resp, err := client.Get("https://registry.example.com/pkg/-/pkg-1.tgz")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("got %d %q, want 200 ok", resp.StatusCode, body)
	}
	if gotPath != "/pkg/-/pkg-1.tgz" || gotAuth != "Bearer tok" {
		t.Errorf("upstream saw path %q auth %q, want routed path and credential", gotPath, gotAuth)
	}
}

func TestListenAndServeTCPTLS_BadPreambleClosesBeforeHandshake(t *testing.T) {
	for name, preamble := range map[string]string{
		"no preamble, TLS starts directly": "",
		"wrong secret":                     strings.Repeat("x", len(tcpTLSSecret)),
		"secret off by the last byte":      tcpTLSSecret[:len(tcpTLSSecret)-1] + "0",
	} {
		t.Run(name, func(t *testing.T) {
			f := startTCPTLS(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: "http://127.0.0.1:1"}}, "registry.example.com")
			c := f.dial(t)
			if preamble != "" {
				io.WriteString(c, preamble)
			}
			if err := f.handshake(c, "registry.example.com"); err == nil {
				t.Fatal("TLS handshake succeeded without a valid preamble")
			}
			f.assertClosedWithoutCert(t, c)
		})
	}
}

func TestListenAndServeTCPTLS_ShortPreambleThenCloseIsDropped(t *testing.T) {
	f := startTCPTLS(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: "http://127.0.0.1:1"}}, "registry.example.com")
	c := f.dial(t)
	io.WriteString(c, tcpTLSSecret[:5])
	c.(*net.TCPConn).CloseWrite()
	f.assertClosedWithoutCert(t, c)
}

func TestListenAndServeTCPTLS_StalledPreambleIsClosedAtDeadline(t *testing.T) {
	shortenPreambleTimeout(t, 200*time.Millisecond)
	f := startTCPTLS(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: "http://127.0.0.1:1"}}, "registry.example.com")
	c := f.dial(t)
	io.WriteString(c, tcpTLSSecret[:5])
	start := time.Now()
	f.assertClosedWithoutCert(t, c)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("stalled preamble held the conn %v, want about the preamble deadline", d)
	}
}

func TestListenAndServeTCPTLS_StalledPreambleDoesNotBlockOtherClients(t *testing.T) {
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	f := startTCPTLS(t, []Route{{MatchHost: "registry.example.com", EnforcedPaths: []string{"/"}, Upstream: up.URL}}, "registry.example.com")
	stalled := f.dial(t)
	io.WriteString(stalled, tcpTLSSecret[:5])

	c := f.dial(t)
	io.WriteString(c, tcpTLSSecret)
	if err := f.handshake(c, "registry.example.com"); err != nil {
		t.Fatalf("handshake behind a stalled preamble: %v", err)
	}
}

func TestListenAndServeTCPTLS_RejectsEmptySecret_NeverListens(t *testing.T) {
	p := &Proxy{Handler: http.NotFoundHandler()}
	if err := p.ListenAndServeTCPTLS("127.0.0.1:0", "", nil); err == nil {
		t.Fatal("ListenAndServeTCPTLS with empty secret = nil error, want non-nil")
	}
	if p.Addr() != nil {
		t.Errorf("Addr = %v after a refused listen, want nil", p.Addr())
	}
}

// The http.Server arms the handshake deadline on the conn before the first
// Read; the preamble read must hand it back rather than clear it.
func TestPreambleConn_HandshakeDeadlineSurvivesPreamble(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	pc := &preambleConn{Conn: server, secret: tcpTLSSecret}
	if err := pc.SetReadDeadline(time.Now().Add(300 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	go io.WriteString(client, tcpTLSSecret)

	buf := make([]byte, 1)
	start := time.Now()
	_, err := pc.Read(buf)
	if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatalf("Read after a valid preamble and no more bytes = %v, want the caller's deadline timeout", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Read blocked %v, want about the caller's 300ms deadline", d)
	}
}
