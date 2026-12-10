package connectorhost_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/registryvocab"
)

func TestRouteTableValidation(t *testing.T) {
	good := connectorhost.Route{Method: "GET", Host: "api.example.com", Path: "/repos"}
	if err := connectorhost.ValidateRoutes([]connectorhost.Route{good, {Method: "POST", Host: "127.0.0.1:8443", Path: "/a/b"}, {Method: "GET", Host: "h.io", Path: "/a/*/c"}}); err != nil {
		t.Fatalf("good table refused: %v", err)
	}
	bad := map[string]struct {
		r    connectorhost.Route
		want error
	}{
		"blanket root":   {connectorhost.Route{Method: "GET", Host: "h.io", Path: "/"}, registryvocab.ErrPatternBlanketRoot},
		"wildcard root":  {connectorhost.Route{Method: "GET", Host: "h.io", Path: "/*"}, connectorhost.ErrRouteWildcardRoot},
		"wildcard first": {connectorhost.Route{Method: "GET", Host: "h.io", Path: "/*/x"}, connectorhost.ErrRouteWildcardRoot},
		"trailing slash": {connectorhost.Route{Method: "GET", Host: "h.io", Path: "/a/"}, registryvocab.ErrPatternNotCanonical},
		"dot-dot":        {connectorhost.Route{Method: "GET", Host: "h.io", Path: "/a/../b"}, registryvocab.ErrPatternNotCanonical},
		"relative":       {connectorhost.Route{Method: "GET", Host: "h.io", Path: "a/b"}, registryvocab.ErrPatternNotCanonical},
		"query":          {connectorhost.Route{Method: "GET", Host: "h.io", Path: "/a?x"}, registryvocab.ErrPatternURLDelimiter},
		"fragment":       {connectorhost.Route{Method: "GET", Host: "h.io", Path: "/a#x"}, registryvocab.ErrPatternURLDelimiter},
		"lowercase verb": {connectorhost.Route{Method: "get", Host: "h.io", Path: "/a"}, nil},
		"empty verb":     {connectorhost.Route{Method: "", Host: "h.io", Path: "/a"}, nil},
		"trace verb":     {connectorhost.Route{Method: "TRACE", Host: "h.io", Path: "/a"}, nil},
		"custom verb":    {connectorhost.Route{Method: "FOO", Host: "h.io", Path: "/a"}, nil},
		"empty host":     {connectorhost.Route{Method: "GET", Host: "", Path: "/a"}, nil},
		"scheme host":    {connectorhost.Route{Method: "GET", Host: "https://h.io", Path: "/a"}, nil},
		"path in host":   {connectorhost.Route{Method: "GET", Host: "h.io/x", Path: "/a"}, nil},
		"userinfo host":  {connectorhost.Route{Method: "GET", Host: "u@h.io", Path: "/a"}, nil},
		"empty port":     {connectorhost.Route{Method: "GET", Host: "h.io:", Path: "/a"}, nil},
	}
	for name, c := range bad {
		err := connectorhost.ValidateRoutes([]connectorhost.Route{good, c.r})
		if !errors.Is(err, connectorhost.ErrRouteTable) {
			t.Errorf("%s: err = %v, want ErrRouteTable", name, err)
			continue
		}
		if c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
		if !strings.Contains(err.Error(), c.r.Host) {
			t.Errorf("%s: error does not name the route: %v", name, err)
		}
	}
}

// backend is a TLS server counting the requests it saw.
type backend struct {
	*httptest.Server
	hits atomic.Int32
	last atomic.Pointer[http.Request]
}

func newBackend(t *testing.T, h http.HandlerFunc) *backend {
	t.Helper()
	b := &backend{}
	b.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.hits.Add(1)
		b.last.Store(r)
		h(w, r)
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *backend) host() string { return b.Listener.Addr().String() }

// redirectingOrigin answers every request with a 302 to location.
func redirectingOrigin(t *testing.T, location string) *backend {
	t.Helper()
	return newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, location, http.StatusFound)
	})
}

func netFor(b *backend, audit *bytes.Buffer, routes ...connectorhost.Route) *connectorhost.Network {
	return &connectorhost.Network{
		Name:   "demo",
		Routes: routes,
		Authorize: func(r *http.Request) error {
			r.Header.Set("Authorization", "Bearer s3cret")
			return nil
		},
		Client: b.Client(),
		// Dials the test server through its literal 127.0.0.1 host.
		PublicForTest: func(netip.Addr) bool { return true },
		Audit:         connectorhost.NewAuditLog(audit),
	}
}

func auditLines(t *testing.T, buf *bytes.Buffer) []connectorhost.AuditEntry {
	t.Helper()
	var out []connectorhost.AuditEntry
	for _, l := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if l == "" {
			continue
		}
		var e connectorhost.AuditEntry
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("audit line %q: %v", l, err)
		}
		out = append(out, e)
	}
	return out
}

func TestNetworkSendsAdmittedRequestWithHostCredential(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "hello")
	})
	var audit bytes.Buffer
	n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	raw := fmt.Sprintf(`{"method":"GET","url":"%s/repos/x?q=1","headers":{"Accept":"text/plain"}}`, b.URL)
	status, body, err := n.Do(context.Background(), []byte(raw), 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	if status != 200 || string(body) != "hello" {
		t.Fatalf("got %d %q", status, body)
	}
	r := b.last.Load()
	if got := r.Header.Get("Authorization"); got != "Bearer s3cret" {
		t.Errorf("Authorization = %q, want the host credential", got)
	}
	if r.Header.Get("Accept") != "text/plain" || r.URL.RawQuery != "q=1" || r.URL.Path != "/repos/x" {
		t.Errorf("request not forwarded: %v %v", r.Header, r.URL)
	}
	lines := auditLines(t, &audit)
	want := connectorhost.AuditEntry{Connector: "demo", Route: "GET " + b.host() + " /repos", Method: "GET", Host: b.host(), Path: "/repos/x", Query: "q=1", Status: 200, Size: 5, Decision: connectorhost.DecisionSent, Headers: []string{"Accept", "Authorization"}, BodySHA256: sha(""), AddressCheck: connectorhost.AddressCheckPublic}
	if len(lines) != 1 || !reflect.DeepEqual(lines[0], want) {
		t.Fatalf("audit = %+v, want [%+v]", lines, want)
	}
	if strings.Contains(audit.String(), "s3cret") {
		t.Error("credential leaked into the audit log")
	}
}

func TestNetworkRefusesUnroutedRequestsWithoutSending(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {})
	route := connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"}
	cases := map[string]string{
		"undeclared host":   `{"method":"GET","url":"https://other.example.com/repos"}`,
		"undeclared method": fmt.Sprintf(`{"method":"POST","url":"%s/repos"}`, b.URL),
		"undeclared path":   fmt.Sprintf(`{"method":"GET","url":"%s/admin"}`, b.URL),
		"sibling prefix":    fmt.Sprintf(`{"method":"GET","url":"%s/reposx"}`, b.URL),
		"plaintext":         fmt.Sprintf(`{"method":"GET","url":"http://%s/repos"}`, b.host()),
		"userinfo":          fmt.Sprintf(`{"method":"GET","url":"https://u:p@%s/repos"}`, b.host()),
		"fragment":          fmt.Sprintf(`{"method":"GET","url":"%s/repos#x"}`, b.URL),
		"encoded smuggle":   fmt.Sprintf(`{"method":"GET","url":"%s/repos%%2F..%%2Fadmin"}`, b.URL),
		"escaped dot":       fmt.Sprintf(`{"method":"GET","url":"%s/repos/%%2e%%2e/admin"}`, b.URL),
		"dot-dot":           fmt.Sprintf(`{"method":"GET","url":"%s/repos/../admin"}`, b.URL),
		"semicolon":         fmt.Sprintf(`{"method":"GET","url":"%s/repos/..;/admin"}`, b.URL),
		"no path":           fmt.Sprintf(`{"method":"GET","url":"%s"}`, b.URL),
		"unknown field":     fmt.Sprintf(`{"method":"GET","url":"%s/repos","cred":"x"}`, b.URL),
		"malformed":         `{"method":`,
		"trailing data":     fmt.Sprintf(`{"method":"GET","url":"%s/repos"}{}`, b.URL),
	}
	for name, raw := range cases {
		var audit bytes.Buffer
		n := netFor(b, &audit, route)
		status, body, err := n.Do(context.Background(), []byte(raw), 1<<10)
		if !errors.Is(err, connectorhost.ErrRouteRefused) || status != 0 || body != nil {
			t.Errorf("%s: got %d %q %v, want ErrRouteRefused", name, status, body, err)
			continue
		}
		if !strings.Contains(err.Error(), `"demo"`) {
			t.Errorf("%s: error does not name the Connector: %v", name, err)
		}
		lines := auditLines(t, &audit)
		if len(lines) != 1 || lines[0].Decision != connectorhost.DecisionRefused || lines[0].Route != "" || lines[0].Status != 0 || lines[0].Reason == "" {
			t.Errorf("%s: audit = %+v", name, lines)
		}
	}
	if got := b.hits.Load(); got != 0 {
		t.Fatalf("backend saw %d requests, want 0", got)
	}
}

func TestNetworkRefusalNamesMethodHostAndPath(t *testing.T) {
	b := newBackend(t, func(http.ResponseWriter, *http.Request) {})
	var audit bytes.Buffer
	n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	_, _, err := n.Do(context.Background(), []byte(`{"method":"DELETE","url":"https://api.example.com/v1/x"}`), 1<<10)
	for _, want := range []string{`"demo"`, "DELETE", "api.example.com", "/v1/x"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error %v lacks %q", err, want)
		}
	}
	e := auditLines(t, &audit)[0]
	if e.Method != "DELETE" || e.Host != "api.example.com" || e.Path != "/v1/x" {
		t.Errorf("audit = %+v", e)
	}
}

// A refusal that cannot name a host and path still names what it can, so an
// operator reading the log or the audit reason can tell which request it was.
func TestNetworkRefusalNamesWhatItCan(t *testing.T) {
	b := newBackend(t, func(http.ResponseWriter, *http.Request) {})
	route := connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"}
	cases := map[string]struct {
		raw  string
		want []string
	}{
		"write to undeclared path": {fmt.Sprintf(`{"method":"POST","url":"%s/admin"}`, b.URL), []string{"POST", b.host(), "/admin"}},
		"write to undeclared host": {`{"method":"PUT","url":"https://api.example.com/v1/x"}`, []string{"PUT", "api.example.com", "/v1/x"}},
		"unparseable url":          {`{"method":"POST","url":"https://exa mple.com/x"}`, []string{"POST", "unparseable"}},
		"plaintext":                {`{"method":"POST","url":"http://api.example.com/x"}`, []string{"POST", "api.example.com", "/x"}},
		"unknown field":            {`{"method":"GET","cred":"x"}`, []string{"cred"}},
		"truncated":                {`{"method":`, []string{"unexpected"}},
		"trailing data":            {`{"method":"GET"}{}`, []string{"trailing"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var audit bytes.Buffer
			n := netFor(b, &audit, route)
			_, _, err := n.Do(context.Background(), []byte(tc.raw), 1<<10)
			if !errors.Is(err, connectorhost.ErrRouteRefused) {
				t.Fatalf("err = %v, want ErrRouteRefused", err)
			}
			lines := auditLines(t, &audit)
			if len(lines) != 1 {
				t.Fatalf("audit = %+v, want one entry", lines)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %v lacks %q", err, want)
				}
				if !strings.Contains(lines[0].Reason, want) {
					t.Errorf("audit reason %q lacks %q", lines[0].Reason, want)
				}
			}
		})
	}
}

func TestNetworkRefusalDoesNotEchoAHostileURL(t *testing.T) {
	b := newBackend(t, func(http.ResponseWriter, *http.Request) {})
	hostile := "https://exa mple.com/x?secret=" + strings.Repeat("A", 4096)
	raw, err := json.Marshal(map[string]string{"method": "POST", "url": hostile})
	if err != nil {
		t.Fatal(err)
	}
	var audit bytes.Buffer
	n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	_, _, derr := n.Do(context.Background(), raw, 1<<20)
	if !errors.Is(derr, connectorhost.ErrRouteRefused) {
		t.Fatalf("err = %v, want ErrRouteRefused", derr)
	}
	lines := auditLines(t, &audit)
	if len(lines) != 1 {
		t.Fatalf("audit = %+v, want one entry", lines)
	}
	for _, got := range []string{derr.Error(), lines[0].Reason} {
		if strings.Contains(got, "secret") || len(got) > connectorhost.MaxEchoLen {
			t.Errorf("refusal echoes the guest url: %.*q (len %d)", connectorhost.MaxEchoLen, got, len(got))
		}
	}
}

func TestNetworkRefusesAnOversizedURLWithoutEchoingIt(t *testing.T) {
	b := newBackend(t, func(http.ResponseWriter, *http.Request) {})
	long := "https://" + b.host() + "/repos?secret=" + strings.Repeat("A", 64<<10)
	raw, err := json.Marshal(map[string]string{"method": "GET", "url": long})
	if err != nil {
		t.Fatal(err)
	}
	var audit bytes.Buffer
	n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	_, _, derr := n.Do(context.Background(), raw, 1<<20)
	if !errors.Is(derr, connectorhost.ErrRouteRefused) {
		t.Fatalf("err = %v, want ErrRouteRefused", derr)
	}
	lines := auditLines(t, &audit)
	if len(lines) != 1 {
		t.Fatalf("audit = %+v, want one entry", lines)
	}
	e := lines[0]
	if e.Decision != connectorhost.DecisionRefused || e.Host != "" || e.Path != "" || e.Query != "" {
		t.Errorf("audit entry records the oversized url: %+v", e)
	}
	for _, got := range []string{derr.Error(), e.Reason} {
		if strings.Contains(got, "secret") || len(got) > connectorhost.MaxEchoLen {
			t.Errorf("refusal echoes the guest url: %.*q (len %d)", connectorhost.MaxEchoLen, got, len(got))
		}
	}
}

func TestNetworkRefusesAMethodOutsideTheFixedSet(t *testing.T) {
	b := newBackend(t, func(http.ResponseWriter, *http.Request) {})
	for _, method := range []string{"get", "TRACE", "FOO", strings.Repeat("X", 64<<10)} {
		raw, err := json.Marshal(map[string]string{"method": method, "url": "https://" + b.host() + "/repos"})
		if err != nil {
			t.Fatal(err)
		}
		var audit bytes.Buffer
		n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
		_, _, derr := n.Do(context.Background(), raw, 1<<20)
		if !errors.Is(derr, connectorhost.ErrRouteRefused) {
			t.Errorf("method %.20q: err = %v, want ErrRouteRefused", method, derr)
			continue
		}
		lines := auditLines(t, &audit)
		if len(lines) != 1 {
			t.Errorf("method %.20q: audit = %+v, want one entry", method, lines)
			continue
		}
		if len(derr.Error()) > connectorhost.MaxEchoLen || len(lines[0].Method) > len("DELETE") || len(lines[0].Reason) > connectorhost.MaxEchoLen {
			t.Errorf("method %.20q: refusal or audit unbounded: err %d, method %d, reason %d",
				method, len(derr.Error()), len(lines[0].Method), len(lines[0].Reason))
		}
	}
}

func TestNetworkDoesNotFollowRedirects(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin", http.StatusFound)
	})
	var audit bytes.Buffer
	n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	status, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos"}`, b.URL)), 1<<10)
	if err != nil || status != http.StatusFound {
		t.Fatalf("got %d %v, want 302", status, err)
	}
	if got := b.hits.Load(); got != 1 {
		t.Fatalf("backend hit %d times, want 1", got)
	}
	if n.Client.CheckRedirect != nil {
		t.Error("caller's client was mutated")
	}
}

func TestNetworkOversizedResponseFails(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 11))
	})
	var audit bytes.Buffer
	n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	_, body, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos"}`, b.URL)), 10)
	if !errors.Is(err, connectorhost.ErrResponseTooLarge) || body != nil {
		t.Fatalf("got %q %v, want ErrResponseTooLarge", body, err)
	}
	if l := auditLines(t, &audit); len(l) != 1 || l[0].Decision != connectorhost.DecisionFailed || l[0].Size != 11 {
		t.Errorf("audit = %+v", l)
	}
}

func TestNetworkTransportFailureAndAuthorizeFailure(t *testing.T) {
	b := newBackend(t, func(http.ResponseWriter, *http.Request) {})
	route := connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"}
	raw := []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos"}`, b.URL))

	var audit bytes.Buffer
	n := netFor(b, &audit, route)
	n.Client = &http.Client{} // does not trust the test certificate
	if _, _, err := n.Do(context.Background(), raw, 10); !errors.Is(err, connectorhost.ErrHTTPSend) {
		t.Errorf("transport: err = %v, want ErrHTTPSend", err)
	}
	if l := auditLines(t, &audit); len(l) != 1 || l[0].Decision != connectorhost.DecisionFailed || l[0].Route == "" {
		t.Errorf("audit = %+v", l)
	}

	audit.Reset()
	n = netFor(b, &audit, route)
	n.Authorize = func(*http.Request) error { return errors.New("no token") }
	if _, _, err := n.Do(context.Background(), raw, 10); !errors.Is(err, connectorhost.ErrHTTPSend) {
		t.Errorf("authorize: err = %v, want ErrHTTPSend", err)
	}
	if b.hits.Load() != 0 {
		t.Error("request sent despite failed authorization")
	}
}

func TestAuditLogConcurrentRecordsAreWholeLines(t *testing.T) {
	var buf bytes.Buffer
	log := connectorhost.NewAuditLog(&buf)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Record(connectorhost.AuditEntry{Connector: "c", Path: strings.Repeat("p", 100+i), Decision: connectorhost.DecisionSent})
		}()
	}
	wg.Wait()
	if l := auditLines(t, &buf); len(l) != 50 {
		t.Fatalf("decoded %d lines, want 50", len(l))
	}
}

func TestNetworkAuditClassifiesRateLimits(t *testing.T) {
	cases := map[string]struct {
		status         int
		headers        map[string]string
		body           string
		wantRateLimit  string
		wantRetryAfter string
	}{
		"primary":              {403, map[string]string{"X-RateLimit-Remaining": "0"}, "", "primary", ""},
		"primary beats retry":  {403, map[string]string{"X-RateLimit-Remaining": "0", "Retry-After": "30"}, "", "primary", "30"},
		"secondary header":     {403, map[string]string{"Retry-After": "60"}, "", "secondary", "60"},
		"secondary 429 header": {429, map[string]string{"Retry-After": "5"}, "", "secondary", "5"},
		"secondary body 403":   {403, nil, `{"message":"You have exceeded a Secondary Rate Limit"}`, "secondary", ""},
		"secondary body 429":   {429, nil, "You have exceeded a secondary rate limit", "secondary", ""},
		"plain 403":            {403, map[string]string{"X-RateLimit-Remaining": "4999"}, `{"message":"Forbidden"}`, "", ""},
		"plain 429":            {429, nil, "", "secondary", ""},
		"ok ignores headers":   {200, map[string]string{"X-RateLimit-Remaining": "0", "Retry-After": "9"}, "", "", ""},
		"404 ignores headers":  {404, map[string]string{"Retry-After": "9"}, "secondary rate limit", "", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range c.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			})
			var audit bytes.Buffer
			n := netFor(b, &audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
			status, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos"}`, b.URL)), 1<<10)
			if err != nil || status != c.status {
				t.Fatalf("got %d %v", status, err)
			}
			l := auditLines(t, &audit)
			if len(l) != 1 || l[0].RateLimit != c.wantRateLimit || l[0].RetryAfter != c.wantRetryAfter {
				t.Errorf("audit = %+v, want rate_limit %q retry_after %q", l, c.wantRateLimit, c.wantRetryAfter)
			}
		})
	}
}

func TestNetworkFollowRedirectRouteFollowsOneUncredentialedHop(t *testing.T) {
	target := newBackend(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "log body") })
	origin := redirectingOrigin(t, target.URL+"/blob?sig=abc")
	var audit bytes.Buffer
	n := netFor(origin, &audit, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true, RequestHeaders: []string{"X-Guest"}})
	raw := fmt.Sprintf(`{"method":"GET","url":"%s/logs/1","headers":{"X-Guest":"1","Accept":"text/plain"}}`, origin.URL)
	status, body, err := n.Do(context.Background(), []byte(raw), 1<<10)
	if err != nil || status != 200 || string(body) != "log body" {
		t.Fatalf("got %d %q %v", status, body, err)
	}
	if target.hits.Load() != 1 || origin.hits.Load() != 1 {
		t.Fatalf("hits origin=%d target=%d, want 1 each", origin.hits.Load(), target.hits.Load())
	}
	r := target.last.Load()
	if r.Method != "GET" || r.URL.Path != "/blob" || r.URL.RawQuery != "sig=abc" {
		t.Errorf("second hop = %s %v", r.Method, r.URL)
	}
	for _, h := range []string{"Authorization", "X-Guest", "Accept"} {
		if v := r.Header.Get(h); v != "" {
			t.Errorf("second hop carried %s = %q", h, v)
		}
	}
	lines := auditLines(t, &audit)
	if len(lines) != 1 || lines[0].RedirectHost != target.host() || lines[0].Decision != connectorhost.DecisionSent ||
		lines[0].Status != 200 || lines[0].RedirectStatus != http.StatusFound || lines[0].Size != int64(len("log body")) {
		t.Fatalf("audit = %+v, want one sent entry with redirect_host %s", lines, target.host())
	}
}

func TestNetworkFollowRedirectDoesNotChainAndKeeps3xx(t *testing.T) {
	target := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	origin := redirectingOrigin(t, target.URL+"/blob")
	n := netFor(origin, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
	status, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), 1<<10)
	if err != nil || status != http.StatusFound {
		t.Fatalf("got %d %v, want the second hop's 302 returned", status, err)
	}
	if target.hits.Load() != 1 {
		t.Fatalf("target hit %d times, want 1", target.hits.Load())
	}
}

func TestNetworkFollowRedirectRefusesPlaintextAndUserinfoTargets(t *testing.T) {
	for name, loc := range map[string]string{
		"plaintext": "http://127.0.0.1:1/blob",
		"userinfo":  "https://u:p@127.0.0.1:1/blob",
	} {
		t.Run(name, func(t *testing.T) {
			origin := redirectingOrigin(t, loc)
			var audit bytes.Buffer
			n := netFor(origin, &audit, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
			_, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), 1<<10)
			if !errors.Is(err, connectorhost.ErrRouteRefused) {
				t.Fatalf("err = %v, want ErrRouteRefused", err)
			}
			lines := auditLines(t, &audit)
			if len(lines) != 1 || lines[0].Decision != connectorhost.DecisionRefused {
				t.Fatalf("audit = %+v, want one refused entry", lines)
			}
			if lines[0].RedirectHost != "127.0.0.1:1" || lines[0].RedirectStatus != http.StatusFound {
				t.Errorf("audit = %+v, want the refused hop's host and status", lines[0])
			}
		})
	}
}

func TestNetworkFollowRedirectKeepsTheTailOfAnOversizedBody(t *testing.T) {
	// Several chunks long, so the tail window slides more than once.
	big := strings.Repeat("a", 100<<10) + strings.Repeat("b", 70<<10) + "tail"
	target := newBackend(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, big) })
	origin := redirectingOrigin(t, target.URL)
	var audit bytes.Buffer
	n := netFor(origin, &audit, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
	const limit = 50 << 10
	status, body, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), limit)
	if err != nil || status != 200 {
		t.Fatalf("got %d %v, want 200 and no error", status, err)
	}
	if string(body) != big[len(big)-limit:] {
		t.Errorf("body = %d bytes, want the last %d", len(body), limit)
	}
	lines := auditLines(t, &audit)
	if len(lines) != 1 || lines[0].Decision != connectorhost.DecisionSent || lines[0].Size != int64(len(big)) || lines[0].Reason == "" {
		t.Fatalf("audit = %+v, want one sent entry of size %d with a reason", lines, len(big))
	}
}

func TestNetworkFollowRedirectAsksTheHopForTheTail(t *testing.T) {
	const limit = 1 << 10
	target := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "the tail")
	})
	origin := redirectingOrigin(t, target.URL)
	n := netFor(origin, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
	status, body, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), limit)
	if err != nil || status != http.StatusPartialContent || string(body) != "the tail" {
		t.Fatalf("got %d %q %v", status, body, err)
	}
	if got, want := target.last.Load().Header.Get("Range"), fmt.Sprintf("bytes=-%d", limit); got != want {
		t.Errorf("hop Range = %q, want %q", got, want)
	}
}

func TestNetworkFollowRedirectAuditsTheWholeBodyWhenTheHopSendsOnlyTheTail(t *testing.T) {
	const limit = 1 << 10
	const total = 5 << 20
	tail := strings.Repeat("t", limit)
	target := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", total-limit, total-1, total))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, tail)
	})
	origin := redirectingOrigin(t, target.URL)
	var audit bytes.Buffer
	n := netFor(origin, &audit, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
	status, body, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), limit)
	if err != nil || status != http.StatusPartialContent || string(body) != tail {
		t.Fatalf("got %d %d bytes %v", status, len(body), err)
	}
	lines := auditLines(t, &audit)
	if len(lines) != 1 || lines[0].Size != total || lines[0].Reason == "" {
		t.Fatalf("audit = %+v, want one entry of size %d with a reason", lines, total)
	}
}

// slowCloseConn delays the TCP close, widening the window between the TLS
// close_notify the client sends on cancel and the connection actually dropping.
type slowCloseConn struct{ net.Conn }

func (c slowCloseConn) Close() error {
	time.Sleep(200 * time.Millisecond)
	return c.Conn.Close()
}

// slowCloseClient is b's client with every TLS connection wrapped in slowCloseConn.
func slowCloseClient(t *testing.T, b *backend) *http.Client {
	t.Helper()
	tr := b.Client().Transport.(*http.Transport).Clone()
	// httptest.Server.Close only closes idle conns on the server's own client.
	t.Cleanup(tr.CloseIdleConnections)
	tr.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		cfg := tr.TLSClientConfig.Clone()
		cfg.ServerName, _, _ = net.SplitHostPort(addr)
		c := tls.Client(slowCloseConn{raw}, cfg)
		if err := c.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, err
		}
		return c, nil
	}
	return &http.Client{Transport: tr}
}

func TestNetworkFollowRedirectHopIsCutBeforeTheCallersDeadline(t *testing.T) {
	t.Parallel()
	// The hop's body never ends on its own; the handler holds it open until the
	// hop's context is cut, so the test waits no longer than the cut itself.
	target := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "x")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		// Abort rather than return: a normal return writes the terminating chunk,
		// which would beat the client's delayed socket close and read as a complete body.
		panic(http.ErrAbortHandler)
	})
	origin := redirectingOrigin(t, target.URL)
	n := netFor(origin, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
	n.Client = slowCloseClient(t, origin)
	// The hop is cut at half of this, leaving ~2s of slack before the outer expiry.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_, _, err := n.Do(ctx, []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), 1<<10)
	if !errors.Is(err, connectorhost.ErrHTTPSend) {
		t.Fatalf("err = %v, want ErrHTTPSend", err)
	}
	if ctx.Err() != nil {
		t.Errorf("the caller's context expired (%v): the hop was not cut inside the budget", ctx.Err())
	}
}

func TestNetworkFollowRedirectReturnsNon3xxUnchanged(t *testing.T) {
	origin := newBackend(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "direct") })
	n := netFor(origin, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
	status, body, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), 1<<10)
	if err != nil || status != 200 || string(body) != "direct" {
		t.Fatalf("got %d %q %v", status, body, err)
	}
}

func TestRouteFollowRedirectIsGetOnlyAndShownInTheString(t *testing.T) {
	post := connectorhost.Route{Method: "POST", Host: "h.io", Path: "/a", FollowRedirect: true}
	if err := connectorhost.ValidateRoutes([]connectorhost.Route{post}); !errors.Is(err, connectorhost.ErrRouteTable) {
		t.Fatalf("POST followRedirect: err = %v, want ErrRouteTable", err)
	}
	get := connectorhost.Route{Method: "GET", Host: "h.io", Path: "/a", FollowRedirect: true}
	if err := connectorhost.ValidateRoutes([]connectorhost.Route{get}); err != nil {
		t.Fatalf("GET followRedirect refused: %v", err)
	}
	if got, want := get.String(), "GET h.io /a (follows redirect)"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	get.FollowRedirect = false
	if got, want := get.String(), "GET h.io /a"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestNetworkFollowRedirectAuditsA3xxWithoutAUsableLocation(t *testing.T) {
	origin := newBackend(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusFound) })
	var audit bytes.Buffer
	n := netFor(origin, &audit, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
	status, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), 1<<10)
	if err != nil || status != http.StatusFound {
		t.Fatalf("got %d %v, want the 302 returned as is", status, err)
	}
	lines := auditLines(t, &audit)
	if len(lines) != 1 || lines[0].Decision != connectorhost.DecisionSent || !strings.Contains(lines[0].Reason, "redirect not followed") {
		t.Fatalf("audit = %+v, want one sent entry whose reason says the hop was skipped", lines)
	}
}

func TestNetworkDoReturnsTheResponseHeaders(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-OAuth-Scopes", "repo")
		fmt.Fprint(w, "hello")
	})
	n := netFor(b, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos", ResponseHeaders: []string{"X-OAuth-Scopes"}})
	raw := fmt.Sprintf(`{"method":"GET","url":"%s/repos/x"}`, b.URL)
	_, _, h, err := n.DoHeader(context.Background(), []byte(raw), 1<<10)
	if err != nil || h.Get("x-oauth-scopes") != "repo" {
		t.Fatalf("headers = %v, err %v, want X-OAuth-Scopes: repo", h, err)
	}
}

func TestNetworkDoHoldsNoHeadersForAFailedRequest(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Leak", "1")
		fmt.Fprint(w, strings.Repeat("x", 64))
	})
	n := netFor(b, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	raw := fmt.Sprintf(`{"method":"GET","url":"%s/repos/x"}`, b.URL)
	if _, _, h, err := n.DoHeader(context.Background(), []byte(raw), 8); err == nil || h != nil {
		t.Fatalf("headers = %v, err %v, want an oversize failure with no headers", h, err)
	}
}

func TestNetworkFollowRedirectHeadersAreTheHopsNotTheOrigins(t *testing.T) {
	target := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Source", "target")
		fmt.Fprint(w, "log body")
	})
	origin := redirectingOrigin(t, target.URL+"/blob")
	n := netFor(origin, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true, ResponseHeaders: []string{"X-Source"}})
	raw := fmt.Sprintf(`{"method":"GET","url":"%s/logs/1"}`, origin.URL)
	_, _, h, err := n.DoHeader(context.Background(), []byte(raw), 1<<10)
	if err != nil || h.Get("X-Source") != "target" || h.Get("Location") != "" {
		t.Fatalf("headers = %v, err %v, want the hop's", h, err)
	}
}

func TestNetworkRequestTimeoutFailsAStalledSendNamingTheTimeout(t *testing.T) {
	release := make(chan struct{})
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	audit := &bytes.Buffer{}
	n := netFor(b, audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	n.SetRequestTimeout(200 * time.Millisecond)
	_, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos/x"}`, b.URL)), 1<<10)
	if !errors.Is(err, connectorhost.ErrHTTPSend) || errors.Is(err, connectorhost.ErrBudget) {
		t.Fatalf("err = %v, want ErrHTTPSend and not ErrBudget", err)
	}
	if !strings.Contains(err.Error(), "no response within 200ms") {
		t.Errorf("err = %v, want it to name the timeout", err)
	}
	if lines := auditLines(t, audit); len(lines) != 1 || !strings.Contains(lines[0].Reason, "no response within 200ms") {
		t.Errorf("audit = %+v, want the timeout in the audit reason", lines)
	}
}

// The budget's time cap cancels the caller's context, not the request's own
// timeout; the audit reason must still say which clock ran out.
func TestNetworkAuditNamesTheHTTPTimeCapThatCutARequestOff(t *testing.T) {
	release := make(chan struct{})
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	audit := &bytes.Buffer{}
	n := netFor(b, audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	ctx, cancel := context.WithTimeoutCause(context.Background(), 100*time.Millisecond, connectorhost.HTTPTimeCapCause(time.Minute))
	defer cancel()
	_, _, err := n.Do(ctx, []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos/x"}`, b.URL)), 1<<10)
	if !errors.Is(err, connectorhost.ErrHTTPSend) {
		t.Errorf("err = %v, want ErrHTTPSend", err)
	}
	if lines := auditLines(t, audit); len(lines) != 1 || !strings.Contains(lines[0].Reason, "http_requests took more than 1m0s") {
		t.Errorf("audit = %+v, want the cap in the audit reason", lines)
	}
}

func TestNetworkRequestTimeoutCutsABodyThatTrickles(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "x")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		panic(http.ErrAbortHandler)
	})
	n := netFor(b, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	n.SetRequestTimeout(200 * time.Millisecond)
	_, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos/x"}`, b.URL)), 1<<10)
	if !errors.Is(err, connectorhost.ErrHTTPSend) || !strings.Contains(err.Error(), "no response within 200ms") {
		t.Fatalf("err = %v, want an ErrHTTPSend naming the timeout", err)
	}
}

func TestNetworkRequestTimeoutLeavesACallersCancellationAlone(t *testing.T) {
	release := make(chan struct{})
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) { <-release })
	t.Cleanup(func() { close(release) })
	n := netFor(b, &bytes.Buffer{}, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, _, err := n.Do(ctx, []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos/x"}`, b.URL)), 1<<10)
	if err == nil || strings.Contains(err.Error(), "no response within") {
		t.Fatalf("err = %v, want a failure that does not blame the request timeout", err)
	}
}

// A failed or timed-out hop must name only the hop's host: Go's client error
// quotes the whole hop URL, and a signed redirect target carries its secret in
// the query.
func TestNetworkFollowRedirectHopFailureNamesOnlyTheHopHost(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		handler func(w http.ResponseWriter, r *http.Request)
		timeout time.Duration
	}{
		"send failure": {handler: func(w http.ResponseWriter, r *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}},
		"hop timeout": {handler: func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}, timeout: time.Second},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			target := newBackend(t, tc.handler)
			origin := redirectingOrigin(t, target.URL+"/hop/path?sig=SECRETSIG")
			var audit bytes.Buffer
			n := netFor(origin, &audit, connectorhost.Route{Method: "GET", Host: origin.host(), Path: "/logs", FollowRedirect: true})
			if tc.timeout > 0 {
				n.SetRequestTimeout(tc.timeout)
			}
			_, _, err := n.Do(context.Background(), []byte(fmt.Sprintf(`{"method":"GET","url":"%s/logs"}`, origin.URL)), 1<<10)
			if !errors.Is(err, connectorhost.ErrHTTPSend) {
				t.Fatalf("err = %v, want ErrHTTPSend", err)
			}
			lines := auditLines(t, &audit)
			if len(lines) != 1 {
				t.Fatalf("audit = %+v, want one entry", lines)
			}
			for what, got := range map[string]string{"error": err.Error(), "audit": audit.String()} {
				for _, leak := range []string{"SECRETSIG", "sig=", "/hop/path"} {
					if strings.Contains(got, leak) {
						t.Errorf("%s leaks %q: %s", what, leak, got)
					}
				}
			}
			if !strings.Contains(err.Error(), target.host()) {
				t.Errorf("err = %v, want it to name the hop host %s", err, target.host())
			}
			if !strings.Contains(lines[0].Reason, target.host()) {
				t.Errorf("audit reason = %q, want it to name the hop host %s", lines[0].Reason, target.host())
			}
		})
	}
}

func TestRouteExactIsShownInTheString(t *testing.T) {
	r := connectorhost.Route{Method: "POST", Host: "h.io", Path: "/a/*/merge", Exact: true}
	if err := connectorhost.ValidateRoutes([]connectorhost.Route{r}); err != nil {
		t.Fatalf("exact route refused: %v", err)
	}
	if got, want := r.String(), "POST h.io /a/*/merge (exact)"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestNetworkExactRouteAdmitsItsPathOnly(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {})
	routes := []connectorhost.Route{
		{Method: "POST", Host: b.host(), Path: "/pulls", Exact: true},
		{Method: "POST", Host: b.host(), Path: "/pulls/*/merge", Exact: true},
		{Method: "POST", Host: b.host(), Path: "/pulls/*/reviews/*/comments", Exact: true},
		{Method: "POST", Host: b.host(), Path: "/issues/*/comments", Exact: true},
	}
	// Subpaths and siblings of the exact paths, which each route must refuse.
	refused := []string{"/pulls/7", "/pulls/7/merge/x", "/pulls/7/8/merge", "/pulls//merge", "/pulls/x",
		"/pulls/comments/42/resolve", "/pulls/7/reviews", "/issues/7/labels"}
	sent := b.hits.Load()
	for _, p := range refused {
		var audit bytes.Buffer
		n := netFor(b, &audit, routes...)
		raw := fmt.Sprintf(`{"method":"POST","url":"%s%s"}`, b.URL, p)
		if _, _, err := n.Do(context.Background(), []byte(raw), 1<<10); !errors.Is(err, connectorhost.ErrRouteRefused) {
			t.Errorf("%s: err = %v, want ErrRouteRefused", p, err)
			continue
		}
		lines := auditLines(t, &audit)
		if len(lines) != 1 || lines[0].Decision != connectorhost.DecisionRefused || lines[0].Reason == "" {
			t.Errorf("%s: audit = %+v", p, lines)
		}
	}
	if got := b.hits.Load(); got != sent {
		t.Errorf("backend saw %d requests after the refusals, want %d", got, sent)
	}
}

// The route set is a hand copy of connectors/github/routes.nix, which a Go test
// cannot import; the SDK FakeHost test beside that table has no audit trail.
func TestNetworkGithubExactWriteRoutesRefuseSurplusAudited(t *testing.T) {
	b := newBackend(t, func(w http.ResponseWriter, r *http.Request) {})
	const repo = "/repos/o/r"
	var routes []connectorhost.Route
	for _, w := range []struct{ method, path string }{
		{"POST", "/actions/runs/*/rerun-failed-jobs"},
		{"POST", "/pulls"},
		{"PUT", "/pulls/*/merge"},
		{"POST", "/issues"},
		{"POST", "/issues/*/comments"},
		{"POST", "/issues/*/labels"},
		{"POST", "/labels"},
	} {
		routes = append(routes, connectorhost.Route{Method: w.method, Host: b.host(), Path: repo + w.path, Exact: true})
	}
	routes = append(routes, connectorhost.Route{Method: "DELETE", Host: b.host(), Path: repo + "/git/refs/heads"})

	cases := []struct {
		method, path string
		admit        bool
	}{
		{"PUT", "/pulls/7/merge", true},
		{"POST", "/issues/7/comments", true},
		{"DELETE", "/git/refs/heads/agent/x", true},
		{"POST", "/pulls/7/reviews", false},
		{"PUT", "/pulls/7/update-branch", false},
		{"PUT", "/pulls/7/merge/x", false},
		{"POST", "/pulls/7/comments", false},
		{"POST", "/issues/7", false},
		{"POST", "/issues/7/comments/9", false},
		{"POST", "/issues/7/labels/x", false},
		{"POST", "/labels/x", false},
		{"POST", "/actions/runs/7/rerun-failed-jobs/x", false},
	}
	for _, c := range cases {
		var audit bytes.Buffer
		n := netFor(b, &audit, routes...)
		before := b.hits.Load()
		raw := fmt.Sprintf(`{"method":%q,"url":"%s%s%s"}`, c.method, b.URL, repo, c.path)
		_, _, err := n.Do(context.Background(), []byte(raw), 1<<10)
		lines := auditLines(t, &audit)
		if len(lines) != 1 || lines[0].Method != c.method || lines[0].Path != repo+c.path {
			t.Errorf("%s %s: audit = %+v, want one entry for the request", c.method, c.path, lines)
			continue
		}
		if c.admit {
			if err != nil || lines[0].Decision != connectorhost.DecisionSent || b.hits.Load() != before+1 {
				t.Errorf("%s %s: err = %v, audit = %+v, want it admitted and sent", c.method, c.path, err, lines)
			}
			continue
		}
		if !errors.Is(err, connectorhost.ErrRouteRefused) || lines[0].Decision != connectorhost.DecisionRefused || lines[0].Reason == "" {
			t.Errorf("%s %s: err = %v, audit = %+v, want it refused and audited", c.method, c.path, err, lines)
		}
		if got := b.hits.Load(); got != before {
			t.Errorf("%s %s: backend saw %d requests, want 0", c.method, c.path, got-before)
		}
	}
}
