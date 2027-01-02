// Package registryvocab holds the vocabulary shared by every hop of the
// registry pipeline, held once so the hops cannot drift (ADR 0045, ADR 0048).
// It stays stdlib-only so registryproxy, which must never import
// registrypathset, can still import it.
package registryvocab

import (
	"errors"
	"net"
	"path"
	"strings"
)

// HostKey lowercases hostport and strips any ":port" suffix so a route's
// match-host and a path-set's host compare equal. Brackets are stripped on the
// no-port path too, or "[::1]" and "[::1]:443" would key differently.
func HostKey(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		}
	}
	return strings.ToLower(host)
}

// Subtree is one ecosystem-tagged URL subtree a host serves. The JSON tags are
// the manifest's wire shape (ADR 0045). RegistryName tells two sub-registries
// on one host apart: cargo's [registries.<name>] key, else "".
type Subtree struct {
	Ecosystem    string `json:"ecosystem"` // a registered Strategy's Name: "cargo" | "npm" | "yarn" | "pnpm" | "go" | "gradle"
	Path         string `json:"path"`      // leading "/", no trailing "/"; "/" is the whole host
	RegistryName string `json:"-"`
	// Scoped marks a path only an npm-family scoped declaration (`@acme:registry=`)
	// names; only the npm-family binding reads it.
	Scoped bool `json:"scoped,omitempty"`
}

// PathSet is a set of subtree roots, in the membership sense Admits defines.
type PathSet []string

// Admits reports whether requestPath is a root in s or under root+"/"; "/"
// admits every path. A path containing ";" is always refused: servlet
// containers strip ";" path parameters before normalizing, so "/index/..;/x"
// would escape the root. requestPath must be the decoded URL.Path.
func (s PathSet) Admits(requestPath string) bool {
	if strings.Contains(requestPath, ";") {
		return false
	}
	cleaned := path.Clean(requestPath)
	if !strings.HasPrefix(cleaned, "/") {
		return false
	}
	for _, sub := range s {
		if sub == "/" {
			return true
		}
		if cleaned == sub || strings.HasPrefix(cleaned, sub+"/") {
			return true
		}
	}
	return false
}

// Reasons CheckPathPattern refuses a pattern; callers wrap them with their own
// context and test with errors.Is.
var (
	ErrPatternURLDelimiter = errors.New(`contains "?" or "#"`)
	ErrPatternNotCanonical = errors.New(`not an absolute path already in canonical form (leading "/", no trailing "/", no "." or ".." segment)`)
	ErrPatternBlanketRoot  = errors.New(`"/" would blanket-authorize the whole host`)
)

// HasURLDelimiter reports whether s contains "?" or "#": they
// open a URL's query and fragment, so no request path carries them, and a
// declared path spliced into a GOPROXY or Gradle URL would be cut short at them.
func HasURLDelimiter(s string) bool {
	return strings.ContainsAny(s, "?#")
}

// CheckPathPattern rejects a path pattern not already in the canonical
// subtree-root form PathSet.Admits matches (ADR 0047), rather than normalizing
// it. "/" is rejected too: Admits reads it as "admit every path".
func CheckPathPattern(p string) error {
	if HasURLDelimiter(p) {
		return ErrPatternURLDelimiter
	}
	if p == "" || path.Clean(p) != p || !strings.HasPrefix(p, "/") {
		return ErrPatternNotCanonical
	}
	if p == "/" {
		return ErrPatternBlanketRoot
	}
	return nil
}

// IsValidHeaderFieldName reports whether name is a valid RFC 7230 token.
// Hand-rolled so a crafted Name cannot smuggle a CRLF header injection past
// validation into a 502 that Go's http layer raises at request time.
func IsValidHeaderFieldName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range []byte(name) {
		if !isTokenChar(c) {
			return false
		}
	}
	return true
}

func isTokenChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		return true
	default:
		return false
	}
}

// UpstreamOrDefault is a route's declared upstream-origin, else the default
// "https://" + matchHost: the host a route selected by SNI or Host reaches.
func UpstreamOrDefault(upstreamOrigin, matchHost string) string {
	if upstreamOrigin != "" {
		return upstreamOrigin
	}
	return "https://" + matchHost
}
