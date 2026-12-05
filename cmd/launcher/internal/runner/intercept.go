package runner

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

// Intercept is what a Runner renders for Intercept Binding (ADR 0079); the
// zero value is Config Binding and renders nothing.
type Intercept struct {
	// RouteHosts each resolve to loopback inside the Box, where the Forwarder
	// listens. No other name is redirected.
	RouteHosts []string
	// BoxCACert is the one extra public certificate (PEM) the Box trusts on
	// top of the image's roots; it is composed into the per-Box trust bundle
	// at TrustBundleTarget. Never a private key.
	BoxCACert []byte
}

// On reports whether the Box runs under Intercept Binding.
func (i Intercept) On() bool { return len(i.RouteHosts) > 0 }

// Validate rejects a route host that is not a plain DNS hostname: each lands
// in adapter argv or a synthesised /etc/hosts, where whitespace, a newline or
// a ':' would inject a second mapping or a different flag value.
func (i Intercept) Validate() error {
	for _, h := range i.RouteHosts {
		if !plainHostname(h) {
			return fmt.Errorf("intercept: route host %q is not a plain DNS hostname", h)
		}
	}
	return i.validateBoxCACert()
}

func plainHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range []byte(label) {
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
			default:
				return false
			}
		}
	}
	return true
}

// PortFloorSysctl is the setting an Intercept Binding Box lowers to
// InterceptPortFloor inside its own network namespace, so an unprivileged
// process there can bind 443 with no capability added back. Every Runner
// renders this one pair, so they cannot drift.
const (
	PortFloorSysctl    = "net.ipv4.ip_unprivileged_port_start"
	InterceptPortFloor = 443
)

// PortFloorProcPath is PortFloorSysctl's file under /proc/sys.
func PortFloorProcPath() string {
	return "/proc/sys/" + strings.ReplaceAll(PortFloorSysctl, ".", "/")
}

// validateBoxCACert holds BoxCACert to certificate blocks and nothing else: the
// bytes are written into a bundle every TLS client in the Box trusts, so a
// stray key block or junk must fail the launch rather than ride along.
func (i Intercept) validateBoxCACert() error {
	if !i.On() {
		if len(i.BoxCACert) > 0 {
			return errors.New("intercept: a Box CA certificate is set without route hosts")
		}
		return nil
	}
	rest := bytes.TrimSpace(i.BoxCACert)
	if len(rest) == 0 {
		return errors.New("intercept: route hosts are set but there is no Box CA certificate to trust")
	}
	for len(rest) > 0 {
		var block *pem.Block
		if !bytes.HasPrefix(rest, []byte("-----BEGIN ")) {
			return errors.New("intercept: Box CA certificate is not a PEM certificate: unexpected bytes outside a PEM block")
		}
		block, rest = pem.Decode(rest)
		if block == nil {
			return errors.New("intercept: Box CA certificate is not a PEM certificate: malformed PEM block")
		}
		if block.Type != "CERTIFICATE" {
			return fmt.Errorf("intercept: Box CA certificate holds a %s block, want only CERTIFICATE blocks", block.Type)
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return fmt.Errorf("intercept: Box CA certificate block is not an X.509 certificate: %w", err)
		}
		rest = bytes.TrimSpace(rest)
	}
	return nil
}

// ImageRootsPath is where the image's public roots live: at the image root in
// the OCI image, and under the agentEnv store path on bwrap.
const ImageRootsPath = "/etc/ssl/certs/ca-bundle.crt"

// TrustBundle is the per-Box bundle both Runners mount at TrustBundleTarget:
// the image's public roots followed by cert. One composer, so the two cannot
// drift.
func TrustBundle(roots, cert []byte) []byte {
	out := make([]byte, 0, len(roots)+len(cert)+1)
	out = append(out, roots...)
	if len(roots) > 0 && roots[len(roots)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, cert...)
}
