// Package boxca owns the Box CA: an in-memory certificate authority that
// signs leaves for the route hosts a Box reaches through the launcher's
// proxy. Its private keys are never written, logged, or handed out.
package boxca

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"
)

// notBeforeMargin backdates every certificate so a Box VM whose clock runs
// behind the host (macOS VMs drift) still sees it as already valid.
const notBeforeMargin = time.Hour

// CA is a root plus one name-constrained intermediate. The JVM ignores a name
// constraint on a trusted root and enforces it only on an intermediate (#8033
// spike), so the constraint lives on the intermediate and the root's key is
// dropped as soon as it has signed that one certificate. The constraint admits
// each route host and its subdomains (RFC 5280), which a leading-dot exclusion
// cannot close portably (JDK 8 inverts it).
type CA struct {
	rootPEM   []byte
	hosts     map[string]bool
	notAfter  time.Time
	notBefore time.Time
	inter     *x509.Certificate

	mu       sync.Mutex
	interKey *ecdsa.PrivateKey // nil once discarded
	leaves   map[string]*tls.Certificate
}

// New creates a CA for hosts, valid until lifetime from now. Hosts are bare
// DNS names, matching what a TLS client sends as SNI: no port, no IP literal
// (never sent as SNI), no wildcard (yields a constraint no leaf can satisfy).
func New(hosts []string, lifetime time.Duration) (*CA, error) {
	if lifetime <= 0 {
		return nil, fmt.Errorf("boxca: lifetime %v must be positive", lifetime)
	}
	names := make([]string, 0, len(hosts))
	set := map[string]bool{}
	for _, h := range hosts {
		n := normalize(h)
		if n == "" || strings.ContainsAny(n, ":*") || net.ParseIP(n) != nil {
			return nil, fmt.Errorf("boxca: route host %q must be a bare DNS name", h)
		}
		if !set[n] {
			set[n] = true
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("boxca: no route hosts")
	}

	now := time.Now()
	ca := &CA{
		hosts:     set,
		notBefore: now.Add(-notBeforeMargin),
		notAfter:  now.Add(lifetime),
		leaves:    map[string]*tls.Certificate{},
	}

	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("boxca: generate root key: %w", err)
	}
	rootTmpl := ca.template("Box CA root")
	rootTmpl.IsCA = true
	rootTmpl.BasicConstraintsValid = true
	rootTmpl.KeyUsage = x509.KeyUsageCertSign
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		return nil, fmt.Errorf("boxca: sign root: %w", err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		return nil, fmt.Errorf("boxca: parse root: %w", err)
	}

	ca.interKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("boxca: generate intermediate key: %w", err)
	}
	interTmpl := ca.template("Box CA intermediate")
	interTmpl.IsCA = true
	interTmpl.BasicConstraintsValid = true
	interTmpl.MaxPathLen = 0
	interTmpl.MaxPathLenZero = true
	interTmpl.KeyUsage = x509.KeyUsageCertSign
	interTmpl.PermittedDNSDomainsCritical = true
	interTmpl.PermittedDNSDomains = names
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, root, &ca.interKey.PublicKey, rootKey)
	if err != nil {
		return nil, fmt.Errorf("boxca: sign intermediate: %w", err)
	}
	if ca.inter, err = x509.ParseCertificate(interDER); err != nil {
		return nil, fmt.Errorf("boxca: parse intermediate: %w", err)
	}
	// rootKey goes out of scope here; nothing in CA retains it.

	ca.rootPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
	return ca, nil
}

// RootPEM is the public root certificate to install in the Box.
func (c *CA) RootPEM() []byte { return bytes.Clone(c.rootPEM) }

// GetCertificate serves leaf plus intermediate for a route host, issuing and
// caching the leaf on first use. It fits tls.Config.GetCertificate.
func (c *CA) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	name := normalize(hello.ServerName)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.interKey == nil {
		return nil, errors.New("boxca: CA discarded")
	}
	if !c.hosts[name] {
		return nil, fmt.Errorf("boxca: %q is not a route host", hello.ServerName)
	}
	if cert, ok := c.leaves[name]; ok {
		return cert, nil
	}

	cert, err := c.issueLeaf(name)
	if err != nil {
		return nil, err
	}
	c.leaves[name] = cert
	return cert, nil
}

// issueLeaf signs a fresh leaf for name with the intermediate. The caller holds
// c.mu and has already vetted name.
func (c *CA) issueLeaf(name string) (*tls.Certificate, error) {
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("boxca: generate leaf key: %w", err)
	}
	der, err := x509.CreateCertificate(rand.Reader, c.leafTemplate(name), c.inter, &leafKey.PublicKey, c.interKey)
	if err != nil {
		return nil, fmt.Errorf("boxca: sign leaf for %q: %w", name, err)
	}
	return &tls.Certificate{Certificate: [][]byte{der, c.inter.Raw}, PrivateKey: leafKey}, nil
}

// Discard drops the signing key and every cached leaf; issuance fails after.
func (c *CA) Discard() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.interKey = nil
	c.leaves = map[string]*tls.Certificate{}
}

func (c *CA) leafTemplate(name string) *x509.Certificate {
	tmpl := c.template(name)
	tmpl.KeyUsage = x509.KeyUsageDigitalSignature
	tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	tmpl.DNSNames = []string{name}
	return tmpl
}

func (c *CA) template(cn string) *x509.Certificate {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		panic("boxca: crypto/rand failed: " + err.Error())
	}
	return &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    c.notBefore,
		NotAfter:     c.notAfter,
	}
}

func normalize(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}
