package boxca

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"
)

var routeHosts = []string{"registry.example.com", "cache.example.com"}

func newCA(t *testing.T, lifetime time.Duration) *CA {
	t.Helper()
	ca, err := New(routeHosts, lifetime)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return ca
}

func parseRoot(t *testing.T, ca *CA) *x509.Certificate {
	t.Helper()
	blk, _ := pem.Decode(ca.RootPEM())
	if blk == nil {
		t.Fatal("RootPEM holds no PEM block")
	}
	root, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func rootPool(t *testing.T, ca *CA) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca.RootPEM()) {
		t.Fatal("RootPEM holds no certificate")
	}
	return pool
}

func serve(t *testing.T, ca *CA, host string) *tls.Certificate {
	t.Helper()
	cert, err := ca.GetCertificate(&tls.ClientHelloInfo{ServerName: host})
	if err != nil {
		t.Fatalf("GetCertificate(%q): %v", host, err)
	}
	return cert
}

func parseChain(t *testing.T, cert *tls.Certificate) []*x509.Certificate {
	t.Helper()
	var out []*x509.Certificate
	for _, der := range cert.Certificate {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("parse chain: %v", err)
		}
		out = append(out, c)
	}
	return out
}

func TestLeafVerifiesInTLSHandshake(t *testing.T) {
	ca := newCA(t, 24*time.Hour)
	srvConn, cliConn := net.Pipe()
	defer srvConn.Close()
	defer cliConn.Close()

	srv := tls.Server(srvConn, &tls.Config{GetCertificate: ca.GetCertificate})
	srvErr := make(chan error, 1)
	go func() { srvErr <- srv.Handshake() }()

	cli := tls.Client(cliConn, &tls.Config{RootCAs: rootPool(t, ca), ServerName: routeHosts[0]})
	if err := cli.Handshake(); err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	if err := <-srvErr; err != nil {
		t.Fatalf("server handshake: %v", err)
	}
}

func TestNonRouteHostRefused(t *testing.T) {
	ca := newCA(t, time.Hour)
	for _, host := range []string{"evil.example.org", "sub.registry.example.com", ""} {
		_, err := ca.GetCertificate(&tls.ClientHelloInfo{ServerName: host})
		if err == nil {
			t.Fatalf("host %q: want refusal, got certificate", host)
		}
		if !strings.Contains(err.Error(), strconv.Quote(host)) {
			t.Errorf("host %q: error %q does not name the host", host, err)
		}
	}
}

func TestHostNormalization(t *testing.T) {
	ca := newCA(t, time.Hour)
	leaf := parseChain(t, serve(t, ca, "Registry.Example.COM."))[0]
	if !slices.Equal(leaf.DNSNames, []string{"registry.example.com"}) {
		t.Errorf("DNSNames = %v, want [registry.example.com]", leaf.DNSNames)
	}
}

func TestNewRejectsBadHosts(t *testing.T) {
	for _, hosts := range [][]string{nil, {""}, {"registry.example.com:443"}, {"10.0.0.1"}, {"*.example.com"}, {"reg*.example.com"}} {
		if _, err := New(hosts, time.Hour); err == nil {
			t.Errorf("New(%q): want error", hosts)
		}
	}
}

func TestValidityWindow(t *testing.T) {
	const lifetime = 48 * time.Hour
	before := time.Now()
	ca := newCA(t, lifetime)
	after := time.Now()

	certs := append(parseChain(t, serve(t, ca, routeHosts[0])), parseRoot(t, ca))
	if len(certs) != 3 {
		t.Fatalf("chain+root = %d certs, want leaf, intermediate, root", len(certs))
	}
	for i, c := range certs {
		if c.NotBefore.After(after.Add(-time.Hour)) {
			t.Errorf("cert %d NotBefore %v is not an hour before creation", i, c.NotBefore)
		}
		lo, hi := before.Add(lifetime).Add(-time.Second), after.Add(lifetime)
		if c.NotAfter.Before(lo) || c.NotAfter.After(hi) {
			t.Errorf("cert %d NotAfter %v outside [%v, %v]", i, c.NotAfter, lo, hi)
		}
	}
}

func TestVerifierWithSkewedClockAcceptsLeaf(t *testing.T) {
	ca := newCA(t, 24*time.Hour)
	chain := parseChain(t, serve(t, ca, routeHosts[1]))
	inter := x509.NewCertPool()
	inter.AddCert(chain[1])
	_, err := chain[0].Verify(x509.VerifyOptions{
		CurrentTime:   time.Now().Add(-30 * time.Minute),
		Roots:         rootPool(t, ca),
		Intermediates: inter,
		DNSName:       routeHosts[1],
	})
	if err != nil {
		t.Fatalf("verify with clock 30m behind: %v", err)
	}
}

func TestIntermediateConstrainedToRouteHosts(t *testing.T) {
	ca := newCA(t, time.Hour)
	inter := parseChain(t, serve(t, ca, routeHosts[0]))[1]
	if !inter.PermittedDNSDomainsCritical {
		t.Error("intermediate name constraints are not critical")
	}
	if strings.Join(inter.PermittedDNSDomains, ",") != strings.Join(routeHosts, ",") {
		t.Errorf("permitted domains = %v, want %v", inter.PermittedDNSDomains, routeHosts)
	}
}

// forge signs a leaf for name with the intermediate's real key, as an attacker
// who had stolen it would.
func forge(t *testing.T, ca *CA, name string) ([]byte, tls.Certificate) {
	t.Helper()
	ca.mu.Lock()
	defer ca.mu.Unlock()
	cert, err := ca.issueLeaf(name)
	if err != nil {
		t.Fatal(err)
	}
	return cert.Certificate[0], *cert
}

func verifyForged(t *testing.T, ca *CA, der []byte, dnsName string) error {
	t.Helper()
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	inters := x509.NewCertPool()
	inters.AddCert(ca.inter)
	_, err = leaf.Verify(x509.VerifyOptions{Roots: rootPool(t, ca), Intermediates: inters, DNSName: dnsName})
	return err
}

// A leaf signed with the intermediate's real key for a name outside every
// route host's subtree must still fail verification: the constraint, not the
// launcher's host check, is what protects the Box.
func TestForgedLeafForOtherNameRejected(t *testing.T) {
	ca := newCA(t, time.Hour)
	for _, name := range []string{"evil.example", "example.com", "notregistry.example.com"} {
		t.Run(name, func(t *testing.T) {
			der, forged := forge(t, ca, name)

			err := verifyForged(t, ca, der, name)
			var invalid x509.CertificateInvalidError
			if !errors.As(err, &invalid) || invalid.Reason != x509.CANotAuthorizedForThisName {
				t.Fatalf("verify forged leaf: got %v, want CANotAuthorizedForThisName", err)
			}

			srvConn, cliConn := net.Pipe()
			defer srvConn.Close()
			defer cliConn.Close()
			srv := tls.Server(srvConn, &tls.Config{Certificates: []tls.Certificate{forged}})
			go func() { _ = srv.Handshake() }()
			cli := tls.Client(cliConn, &tls.Config{RootCAs: rootPool(t, ca), ServerName: name})
			if err := cli.Handshake(); err == nil {
				t.Fatal("client accepted a forged leaf for a non-route name")
			}
		})
	}
}

// Known limitation: RFC 5280 dNSName constraints admit a host's subdomains. A
// ".host" exclusion would close that on Go, OpenSSL and JDK 21+, but JDK 8
// inverts it and rejects the route host itself. GetCertificate still refuses
// such names, so only a stolen intermediate key can forge them.
func TestForgedLeafForRouteHostSubdomainVerifies(t *testing.T) {
	ca := newCA(t, time.Hour)
	for _, name := range []string{"x.registry.example.com", "*.cache.example.com"} {
		t.Run(name, func(t *testing.T) {
			der, _ := forge(t, ca, name)
			dnsName := strings.Replace(name, "*", "x", 1)
			if err := verifyForged(t, ca, der, dnsName); err != nil {
				t.Fatalf("verify forged leaf for %q: %v", name, err)
			}
		})
	}
}

// signers collects every crypto.Signer reachable from v. Unexported fields are
// read through unsafe so a key hidden in private state is still found.
func signers(v reflect.Value, seen map[uintptr]bool, out *[]crypto.Signer) {
	if v.CanAddr() && !v.CanInterface() {
		v = reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem()
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || seen[v.Pointer()] {
			return
		}
		seen[v.Pointer()] = true
		if s, ok := v.Interface().(crypto.Signer); ok {
			*out = append(*out, s)
		}
		signers(v.Elem(), seen, out)
	case reflect.Interface:
		signers(v.Elem(), seen, out)
	case reflect.Struct:
		for i := range v.NumField() {
			signers(v.Field(i), seen, out)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			signers(v.Index(i), seen, out)
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			signers(it.Value(), seen, out)
		}
	}
}

func TestRootKeyNotRetained(t *testing.T) {
	ca := newCA(t, time.Hour)
	serve(t, ca, routeHosts[0])
	root := parseRoot(t, ca)

	var found []crypto.Signer
	signers(reflect.ValueOf(ca).Elem(), map[uintptr]bool{}, &found)

	var sawInter bool
	for _, s := range found {
		if s.Public().(*ecdsa.PublicKey).Equal(root.PublicKey) {
			t.Fatal("CA retains a signer for the root's public key")
		}
		sawInter = sawInter || s.Public().(*ecdsa.PublicKey).Equal(&ca.interKey.PublicKey)
	}
	if !sawInter {
		t.Fatal("walker did not reach the intermediate key; it proves nothing")
	}
}

func TestTwoCAsShareNoKeyMaterial(t *testing.T) {
	a, b := newCA(t, time.Hour), newCA(t, time.Hour)
	la, lb := parseChain(t, serve(t, a, routeHosts[0])), parseChain(t, serve(t, b, routeHosts[0]))

	pairs := []struct {
		name string
		x, y *x509.Certificate
	}{
		{"root", parseRoot(t, a), parseRoot(t, b)},
		{"intermediate", la[1], lb[1]},
		{"leaf", la[0], lb[0]},
	}
	for _, p := range pairs {
		if p.x.PublicKey.(*ecdsa.PublicKey).Equal(p.y.PublicKey) {
			t.Errorf("%s public keys are equal across CAs", p.name)
		}
		if p.x.SerialNumber.Cmp(p.y.SerialNumber) == 0 {
			t.Errorf("%s serials are equal across CAs", p.name)
		}
	}
}

func TestNewRejectsNonPositiveLifetime(t *testing.T) {
	for _, lifetime := range []time.Duration{0, -time.Hour} {
		_, err := New(routeHosts, lifetime)
		if err == nil || !strings.Contains(err.Error(), "lifetime") {
			t.Errorf("New(lifetime=%v): got %v, want a lifetime error", lifetime, err)
		}
	}
}

func TestDiscardStopsIssuance(t *testing.T) {
	ca := newCA(t, time.Hour)
	serve(t, ca, routeHosts[0]) // cached before discard
	ca.Discard()
	for _, host := range routeHosts {
		if _, err := ca.GetCertificate(&tls.ClientHelloInfo{ServerName: host}); err == nil {
			t.Errorf("host %q: issuance succeeded after Discard", host)
		}
	}
}

func TestLeafIsCached(t *testing.T) {
	ca := newCA(t, time.Hour)
	a, b := serve(t, ca, routeHosts[0]), serve(t, ca, routeHosts[0])
	if string(a.Certificate[0]) != string(b.Certificate[0]) {
		t.Error("second request issued a new leaf")
	}
}
