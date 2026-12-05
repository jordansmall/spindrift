package runner

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInterceptOn(t *testing.T) {
	if (Intercept{}).On() {
		t.Error("zero Intercept is Config Binding, want Off")
	}
	if !(Intercept{RouteHosts: []string{"api.example.com"}}).On() {
		t.Error("Intercept with a route host want On")
	}
}

func TestInterceptValidate(t *testing.T) {
	for _, h := range []string{"api.example.com", "localhost", "a-b.c1.example", "x"} {
		if err := (Intercept{RouteHosts: []string{h}, BoxCACert: testCertPEM(t)}).Validate(); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", h, err)
		}
	}
	if err := (Intercept{}).Validate(); err != nil {
		t.Errorf("zero Intercept Validate = %v, want nil", err)
	}
	for _, h := range []string{"", " ", "a b", "a:443", "a/b", "-a.com", "a-.com", "a..com", "a.com.", "a\n127.0.0.1 evil", "*.example.com", "ü.example.com", strings.Repeat("a", 64) + ".com"} {
		err := (Intercept{RouteHosts: []string{"ok.example.com", h}, BoxCACert: testCertPEM(t)}).Validate()
		if err == nil {
			t.Errorf("Validate(%q) = nil, want error", h)
			continue
		}
		if !strings.Contains(err.Error(), "route host") {
			t.Errorf("Validate(%q) = %q, want it to name the route host", h, err)
		}
	}
}

func testCertPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestInterceptValidateBoxCACert(t *testing.T) {
	cert := testCertPEM(t)
	hosts := []string{"api.example.com"}
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("secret")})
	notCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not a der certificate")})

	for _, tc := range []struct {
		name string
		i    Intercept
		want string // empty: valid
	}{
		{"on with cert", Intercept{RouteHosts: hosts, BoxCACert: cert}, ""},
		{"on with cert and surrounding whitespace", Intercept{RouteHosts: hosts, BoxCACert: append([]byte("\n  "), append(slices.Clone(cert), '\n', '\n')...)}, ""},
		{"off without cert", Intercept{}, ""},
		{"on without cert", Intercept{RouteHosts: hosts}, "no Box CA certificate"},
		{"off with cert", Intercept{BoxCACert: cert}, "without route hosts"},
		{"on with garbage", Intercept{RouteHosts: hosts, BoxCACert: []byte("hello")}, "not a PEM"},
		{"on with a private key", Intercept{RouteHosts: hosts, BoxCACert: key}, "PRIVATE KEY"},
		{"on with a block that is no certificate", Intercept{RouteHosts: hosts, BoxCACert: notCert}, "certificate"},
		{"on with trailing junk", Intercept{RouteHosts: hosts, BoxCACert: append(slices.Clone(cert), "junk"...)}, "not a PEM"},
		{"on with leading junk", Intercept{RouteHosts: hosts, BoxCACert: append([]byte("junk\n"), cert...)}, "not a PEM"},
		{"on with a key after the cert", Intercept{RouteHosts: hosts, BoxCACert: append(slices.Clone(cert), key...)}, "PRIVATE KEY"},
	} {
		err := tc.i.Validate()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: Validate = %v, want nil", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: Validate = %v, want error containing %q", tc.name, err, tc.want)
		}
	}
}

func TestTrustBundle(t *testing.T) {
	for _, tc := range []struct{ name, roots, cert, want string }{
		{"roots end in newline", "roots\n", "cert\n", "roots\ncert\n"},
		{"roots lack trailing newline", "roots", "cert\n", "roots\ncert\n"},
		{"no roots", "", "cert\n", "cert\n"},
	} {
		if got := TrustBundle([]byte(tc.roots), []byte(tc.cert)); string(got) != tc.want {
			t.Errorf("%s: TrustBundle = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTrustBundleDoesNotAliasRoots(t *testing.T) {
	roots := make([]byte, 5, 64)
	copy(roots, "roots")
	a := TrustBundle(roots, []byte("a\n"))
	b := TrustBundle(roots, []byte("b\n"))
	if string(a) != "roots\na\n" || string(b) != "roots\nb\n" {
		t.Errorf("bundles %q, %q share a backing array", a, b)
	}
}
