package runner

import (
	"fmt"
	"strings"
)

// Intercept is what a Runner renders for Intercept Binding (ADR 0079); the
// zero value is Config Binding and renders nothing.
type Intercept struct {
	// RouteHosts each resolve to loopback inside the Box, where the Forwarder
	// listens. No other name is redirected.
	RouteHosts []string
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
	return nil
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
