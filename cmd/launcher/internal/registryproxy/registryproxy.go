// Package registryproxy is a GET/HEAD-only reverse proxy over a unix domain
// socket, forwarding to one of a table of upstream routes selected by the
// first path segment (New) or by the TLS server name (NewIntercept), and
// optionally attaching a launcher-resolved credential
// (ADR 0044, ADR 0045, issue #3142). httputil.ReverseProxy is single-hop, so
// a 3xx is relayed rather than followed: no credential crosses a redirect.
package registryproxy

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"spindrift.dev/launcher/internal/connlimit"
	"spindrift.dev/launcher/internal/panicguard"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryvocab"
	"spindrift.dev/launcher/internal/unixsocket"
)

// Route is one resolved entry in the proxy's route table. Credential is
// already resolved to its final value, never a reference such as a file path
// or an env var name: the caller builds a Route from a TOML routes file (ADR
// 0045), and this package never resolves a credential or parses that file.
type Route struct {
	// MatchHost is the host[:port] this route was declared against (ADR
	// 0045). New never reads it for routing; NewIntercept selects by its host
	// part, and AssignPrefixes derives Prefix from it.
	MatchHost string
	// Upstream is the absolute origin (scheme://host[:port]) requests are
	// forwarded to. A route serves a whole host, so New rejects an Upstream
	// that carries a path.
	Upstream string
	// AuthScheme is "bearer" (the default when empty), "basic", or
	// "header:<Name>". See authHeader.
	AuthScheme string
	// Credential is the resolved value to attach; empty means this route is
	// an unauthenticated pass-through regardless of AuthScheme.
	Credential string
	// Prefix is the first URL path segment a Forwarder-facing request names
	// to select this route under New. NewIntercept selects by MatchHost but
	// still requires a Prefix: it keys the route's failure logging and
	// learned paths. AssignPrefixes derives it at route-synthesis time, and
	// it is never re-derived mid-run (ADR 0045).
	Prefix string
	// Ecosystems is the route's [routes.ecosystems.<name>] declaration block
	// (issue #3403), carried metadata for the manifest and for
	// registrypathset.ApplyToRoute. This package never reads it: routing is
	// by Prefix or MatchHost.
	Ecosystems registryvocab.RouteEcosystems
	// UpstreamOrigin is the operator-declared origin from the routes file
	// (ADR 0047, issue #3261). Carried metadata here: forwarding reads
	// Upstream, which the launcher's resolveHostRootedUpstreams fills in from
	// this origin, or from the Target repo's committed config when the route
	// declares none.
	UpstreamOrigin string
	// EnforcedPaths is checked against every request on this route,
	// unconditionally (ADR 0047, issue #3261). The caller supplies entries
	// already normalized (leading "/", no trailing "/", "/" meaning the whole
	// host); this package never re-derives or re-normalizes them. An empty
	// set refuses every request rather than falling back to a default.
	EnforcedPaths []string
	// Allow is carried metadata (issue #3258): routes-file path patterns the
	// registrypathset.ApplyToRoute already folded into EnforcedPaths before
	// this Route was built, so enforcement here reads EnforcedPaths alone.
	Allow []string
	// DeclaredPathSet mirrors registryroutes.Route.DeclaredPathSet for
	// registrypathset.ApplyToRoute; this package never reads it.
	DeclaredPathSet bool `json:"-"`
	// EnforcedSubtrees is EnforcedPaths tagged with the ecosystem that
	// declared each subtree (issue #3259). New groups them into
	// routeState.basesByEcosystem so a RewriteRow matches only its own
	// ecosystem's paths (issue #3400). Allow-derived paths never appear here,
	// so an operator's allow entry cannot widen what a rewrite row matches.
	EnforcedSubtrees []registryvocab.Subtree
	// PinnedEcosystems lists the ecosystem of each subtree an Ecosystem
	// Strategy derives on a Declared-path route's pinned host, in subtree order
	// and so possibly repeating one. The pin changes which paths the proxy
	// admits, not which toolchain connects, so those toolchains stay bound to
	// the host though EnforcedSubtrees is empty. The launcher's runtime gate
	// and doctor's registry-route-runtime row read this, through
	// routeEcosystemRuntimes, which de-duplicates it. New never reads it, and it
	// must not feed basesByEcosystem or the manifest.
	PinnedEcosystems []string `json:"-"`
}

// inlineAuthSchemes are the HTTP auth schemes a credential may name inline,
// each with its delimiting space (issue #3124). cargo sends a credentials.toml
// token verbatim as the Authorization value, so a registry bakes the scheme
// into the token (Artifactory emits `token = "Bearer <jwt>"`); prefixing a
// second "Bearer " produced "Bearer Bearer <jwt>" and a 401.
var inlineAuthSchemes = []string{"Bearer ", "Basic ", "token "}

// authorizationHeaderValue renders credential into an Authorization header
// value: verbatim when it already names one of inlineAuthSchemes, otherwise
// prefixed with "Bearer ". Only a genuine prefix followed by a non-empty
// remainder counts, and the scheme word matches case-insensitively, since RFC
// 7235 auth schemes are case-insensitive however a registry spells them.
func authorizationHeaderValue(credential string) string {
	for _, scheme := range inlineAuthSchemes {
		if len(credential) > len(scheme) && strings.EqualFold(credential[:len(scheme)], scheme) {
			return credential
		}
	}
	return "Bearer " + credential
}

// routeState is a Route after newHandler has parsed and pre-rendered it: the
// per-request Rewrite hook only ever reads this, never Route itself.
type routeState struct {
	prefix        string // selects this route by the request's first path segment
	matchHost     string // a RewriteRow compares a rewritten edit's host against this, not against upstreamURL.Host
	upstreamURL   *url.URL
	upstreamQuery string
	headerName    string // "" when the route has no credential to attach
	headerValue   string
	enforcedPaths []string
	// basesByEcosystem is Route.EnforcedSubtrees regrouped by Ecosystem tag,
	// preserving each ecosystem's subtree order, so a RewriteRow matches a
	// request's path against only its own ecosystem's bases (see
	// findResponseRewriteRow).
	basesByEcosystem map[string][]string
}

// selectedRoute is the route and upstream-relative path a routeSelector
// computes once per request, which the Rewrite hook then joins onto the
// upstream URL.
type selectedRoute struct {
	rs      routeState
	path    string // "", together with rawPath == "", means "no remainder: forward the upstream URL verbatim"
	rawPath string
	// forwarder is the scheme+host the inbound request was addressed to, the
	// address a rewritten dl must name so a later crate download routes back
	// through this proxy. ServeHTTP sets it once a route is selected. nil
	// when r.Host was empty (an HTTP/1.0 client
	// sent no Host header), and modifyResponse then skips rewriting.
	forwarder *url.URL
}

// selectRoute picks the routeState whose Prefix equals the first segment of
// escapedPath (an inbound r.URL.EscapedPath()) and returns the remainder after
// it. A path and rawPath both "" mean escapedPath was exactly "/<prefix>", so
// the caller forwards the upstream URL verbatim. ok is false when nothing
// matches, and the caller must refuse before any upstream is dialed.
func selectRoute(states []routeState, escapedPath string) (selectedRoute, bool) {
	if !strings.HasPrefix(escapedPath, "/") {
		return selectedRoute{}, false
	}
	// Split the escaped path, never *url.URL's decoded Path: net/http has
	// already turned a percent-escaped slash there (npm's %2f in a scoped
	// package name) into a literal '/', which would move where the prefix
	// segment ends. "%2F" stays three literal characters in the escaped form.
	rest := escapedPath[1:]
	segment, remainder := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		segment, remainder = rest[:i], rest[i:]
	}
	if segment == "" {
		return selectedRoute{}, false
	}
	for _, s := range states {
		if s.prefix != segment {
			continue
		}
		if remainder == "" {
			return selectedRoute{rs: s}, true
		}
		return routeAt(s, remainder)
	}
	return selectedRoute{}, false
}

// routeAt selects s for a request path remainder that starts with "/".
// ParseRequestURI, not Parse: Parse reads a leading "//" as an authority, so
// "//evil.example/x" (a remainder after "/<prefix>", or a whole intercepted
// path) would be misread as naming that host rather than the literal path it
// is. A remainder it cannot parse is
// treated as no route matching.
func routeAt(s routeState, remainder string) (selectedRoute, bool) {
	u, err := url.ParseRequestURI(remainder)
	if err != nil {
		return selectedRoute{}, false
	}
	return selectedRoute{rs: s, path: u.Path, rawPath: u.RawPath}, true
}

// routeSelector picks the route for an inbound request, or reports ok false
// when none matches (the caller then refuses before dialing any upstream).
type routeSelector func(states []routeState, r *http.Request) (selectedRoute, bool)

// selectByPrefix is New's selector: the route named by the first path segment.
func selectByPrefix(states []routeState, r *http.Request) (selectedRoute, bool) {
	return selectRoute(states, r.URL.EscapedPath())
}

// selectByServerName is NewIntercept's selector: the route whose MatchHost
// names the TLS server name the client asked for, with the whole escaped path
// forwarded.
func selectByServerName(states []routeState, r *http.Request) (selectedRoute, bool) {
	escapedPath := r.URL.EscapedPath()
	if r.TLS == nil || r.TLS.ServerName == "" || !strings.HasPrefix(escapedPath, "/") {
		return selectedRoute{}, false
	}
	name := strings.ToLower(r.TLS.ServerName)
	for _, s := range states {
		if registryvocab.HostKey(s.matchHost) == name {
			return routeAt(s, escapedPath)
		}
	}
	return selectedRoute{}, false
}

// authHeader renders scheme and credential into the header name and value the
// Rewrite hook sets on the outbound request: "" or "bearer" and "basic" both
// attach Authorization, and "header:<Name>" attaches credential verbatim to
// that header instead (the JFrog X-JFrog-Art-Api pattern). An empty credential
// attaches no header at all, whatever the scheme.
func authHeader(scheme, credential string) (headerName, headerValue string, err error) {
	if credential == "" {
		return "", "", nil
	}
	switch {
	case scheme == "" || strings.EqualFold(scheme, "bearer"):
		return "Authorization", authorizationHeaderValue(credential), nil
	case strings.EqualFold(scheme, "basic"):
		v, err := basicHeaderValue(credential)
		if err != nil {
			return "", "", err
		}
		return "Authorization", v, nil
	case strings.HasPrefix(scheme, "header:"):
		name := strings.TrimPrefix(scheme, "header:")
		if name == "" {
			return "", "", fmt.Errorf("registryproxy: auth scheme %q names no header", scheme)
		}
		return name, credential, nil
	default:
		return "", "", fmt.Errorf("registryproxy: unknown auth scheme %q", scheme)
	}
}

// basicHeaderValue renders credential as an HTTP Basic Authorization value:
// verbatim when it already names "Basic ", otherwise base64-encoded per RFC
// 7617, which needs the "user:password" separator. A credential without one
// would encode to a header upstream rejects with a 401, so it errors instead;
// the message never carries the credential itself.
func basicHeaderValue(credential string) (string, error) {
	const prefix = "Basic "
	if len(credential) > len(prefix) && strings.EqualFold(credential[:len(prefix)], prefix) {
		return credential, nil
	}
	if !strings.Contains(credential, ":") {
		return "", errors.New(`registryproxy: basic credential has no "user:" part; give it as user:secret, or use the bearer scheme for a bare token`)
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(credential)), nil
}

// AssignPrefixes sets Prefix on each element of routes in place, mutating the
// caller's backing array even if it ignores the return value. A Prefix is
// registryvocab.HostKey(MatchHost) with every character outside [a-z0-9]
// mapped to '-', plus a "-N" suffix when that collides with an earlier route.
func AssignPrefixes(routes []Route) []Route {
	used := make(map[string]bool, len(routes))  // every Prefix assigned so far, generated "-N" ones included
	counts := make(map[string]int, len(routes)) // base slug to the suffix count tried so far
	for i := range routes {
		base := slugify(registryvocab.HostKey(routes[i].MatchHost))
		if base == "" {
			base = fmt.Sprintf("r%d", i)
		}
		candidate := base
		for used[candidate] {
			counts[base]++
			candidate = fmt.Sprintf("%s-%d", base, counts[base]+1)
		}
		used[candidate] = true
		routes[i].Prefix = candidate
	}
	return routes
}

// slugify maps every rune outside [a-z0-9] in s to '-'.
func slugify(s string) string {
	b := []byte(s)
	for i, c := range b {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// isValidPrefix reports whether prefix contains only [a-z0-9-], the character
// set required of the first URL path segment that selects a route.
func isValidPrefix(prefix string) bool {
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// New builds an http.Handler that forwards GET and HEAD to one of routes and
// rejects every other method with 405. Each route's Prefix must be non-empty,
// unique, and only [a-z0-9-] (see AssignPrefixes). The caller must eventually
// Close() the returned handler, directly or via Proxy.Close, or its final
// suppressed-failure summaries are dropped (issue #3125).
func New(routes []Route, rewriteRows []registryvocab.RewriteRow) (http.Handler, error) {
	return newHandler(routes, rewriteRows, false, selectByPrefix, "registry proxy: no route for this path")
}

// NewIntercept builds the handler for the TLS entry point (Intercept Binding,
// ADR 0079): it selects the route by the TLS server name, matched
// case-insensitively against the host part of each route's MatchHost (any port
// ignored), and forwards the request's whole path. Everything else is New's
// policy, including its Prefix requirement (see AssignPrefixes), except that a
// response a rewriteRows row matches is observed, not rewritten: the row runs
// so the same-host subtrees it names are learned (ADR 0047), but the body is
// relayed unchanged, because the client already addressed the real host and
// there is no Forwarder address to repoint it at. Two routes sharing a host
// are ambiguous and rejected.
func NewIntercept(routes []Route, rewriteRows []registryvocab.RewriteRow) (http.Handler, error) {
	seen := make(map[string]bool, len(routes))
	for _, route := range routes {
		host := registryvocab.HostKey(route.MatchHost)
		if seen[host] {
			return nil, fmt.Errorf("registryproxy: route %q: duplicate host %q", route.MatchHost, host)
		}
		seen[host] = true
	}
	return newHandler(routes, rewriteRows, true, selectByServerName, "registry proxy: no route for this server name")
}

// newHandler builds the policy both entry points share; observe makes rewrite
// rows learn without altering the response, and noRoute is the 404 body for a
// request selector matches to no route.
func newHandler(routes []Route, rewriteRows []registryvocab.RewriteRow, observe bool, selector routeSelector, noRoute string) (http.Handler, error) {
	if len(routes) == 0 {
		return nil, errors.New("registryproxy: no routes configured")
	}
	for _, row := range rewriteRows {
		// Checked here, not at request time: a row with neither rewriter would
		// nil-call, and one with both would silently take the stream path.
		if (row.Rewrite == nil) == (row.RewriteStream == nil) {
			return nil, fmt.Errorf("registryproxy: rewrite row %q must set exactly one of Rewrite and RewriteStream", row.Name)
		}
	}

	states := make([]routeState, len(routes))
	seenPrefixes := make(map[string]bool, len(routes))
	for i, route := range routes {
		if route.Prefix == "" {
			return nil, fmt.Errorf("registryproxy: route %q has no Prefix", route.MatchHost)
		}
		// Shape before uniqueness: an invalid Prefix that also duplicates
		// another route's should report the more specific error.
		if !isValidPrefix(route.Prefix) {
			return nil, fmt.Errorf("registryproxy: route %q: Prefix %q must contain only [a-z0-9-]", route.MatchHost, route.Prefix)
		}
		if seenPrefixes[route.Prefix] {
			return nil, fmt.Errorf("registryproxy: route %q: duplicate Prefix %q", route.MatchHost, route.Prefix)
		}
		seenPrefixes[route.Prefix] = true

		u, err := url.Parse(route.Upstream)
		if err != nil {
			return nil, fmt.Errorf("registryproxy: parse upstream URL %q: %w", route.Upstream, err)
		}
		// An upstream query is deliberately not rejected here (unlike
		// registryroutes.ValidateUpstreamOrigin): Rewrite merges it with the
		// inbound query, pinned by TestNew_CombinesUpstreamAndInboundQueryStrings.
		if u.Scheme == "" || u.Hostname() == "" {
			return nil, fmt.Errorf("registryproxy: route %q: Upstream must be an absolute URL with a host", route.MatchHost)
		}
		if u.Path != "" {
			// Checked here rather than left to the Rewrite hook's join to
			// no-op: a non-empty path, even "/", would silently prefix
			// every forwarded request instead of failing loudly.
			return nil, fmt.Errorf("registryproxy: route %q: Upstream %q must be a bare origin with no path", route.MatchHost, route.Upstream)
		}

		// Rendered once, not per request: a route's credential is fixed for
		// the proxy's lifetime.
		headerName, headerValue, err := authHeader(route.AuthScheme, route.Credential)
		if err != nil {
			return nil, fmt.Errorf("registryproxy: route %q: %w", route.MatchHost, err)
		}

		// Grouped by Ecosystem tag so a RewriteRow (findResponseRewriteRow)
		// matches only its own ecosystem's bases, never another's and never
		// an Allow-derived path, which never reaches EnforcedSubtrees.
		var basesByEcosystem map[string][]string
		if len(route.EnforcedSubtrees) > 0 {
			basesByEcosystem = make(map[string][]string, len(route.EnforcedSubtrees))
			for _, sub := range route.EnforcedSubtrees {
				basesByEcosystem[sub.Ecosystem] = append(basesByEcosystem[sub.Ecosystem], sub.Path)
			}
		}

		states[i] = routeState{
			prefix:           route.Prefix,
			matchHost:        route.MatchHost,
			upstreamURL:      u,
			upstreamQuery:    u.RawQuery,
			headerName:       headerName,
			headerValue:      headerValue,
			enforcedPaths:    route.EnforcedPaths,
			basesByEcosystem: basesByEcosystem,
		}
	}

	rp := &httputil.ReverseProxy{
		// Rewrite, not the legacy Director: Director runs before ReverseProxy
		// strips hop-by-hop headers, so a client naming "Authorization" in its
		// own Connection header would have the just-set credential stripped
		// right back out. Rewrite runs after that stripping.
		Rewrite: func(pr *httputil.ProxyRequest) {
			// Deleted first, ahead of any early return, whatever the
			// credential scheme: the inbound client's own Authorization must
			// never reach upstream, an unauthenticated pass-through included
			// (issue #3256 AC 3, ADR 0047), nor the TCP listener's inbound
			// gate secret, since upstream may be a third party (issue #4806).
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del(registrymanifest.TCPSecretHeader)
			// routeLogHandler.ServeHTTP selected the route before calling in,
			// so the enforcement check and this join read the same path.
			sel, ok := pr.In.Context().Value(selectedRouteContextKey{}).(selectedRoute)
			if !ok {
				// Unreachable. Rewrite has no ResponseWriter, so leave
				// pr.Out.URL untouched rather than SetURL a nil upstreamURL
				// and panic; RoundTrip then fails and ErrorHandler 502s.
				log.Printf("registryproxy: Rewrite ran without a selected route in context")
				return
			}
			// Set before SetURL so its join uses the stripped remainder; the
			// origin has no path (New rejects one), so the join is verbatim.
			pr.Out.URL.Path = sel.path
			pr.Out.URL.RawPath = sel.rawPath
			// SetURL also points the outbound Host at the upstream, so a
			// client-controlled Host never rides along with the credential.
			pr.SetURL(sel.rs.upstreamURL)
			pr.SetXForwarded()
			// ReverseProxy.ServeHTTP's cleanQueryParams silently empties a
			// semicolon-separated or malformed-escape query before Rewrite,
			// and SetURL just reset RawQuery from that mangled value, so
			// recompute from the untouched inbound raw query and the route's
			// own.
			inboundQuery := pr.In.URL.RawQuery
			if sel.rs.upstreamQuery == "" || inboundQuery == "" {
				pr.Out.URL.RawQuery = sel.rs.upstreamQuery + inboundQuery
			} else {
				pr.Out.URL.RawQuery = sel.rs.upstreamQuery + "&" + inboundQuery
			}
			if sel.rs.headerValue != "" {
				pr.Out.Header.Set(sel.rs.headerName, sel.rs.headerValue)
			}
			// http.Transport only auto-decompresses gzip it asked for itself;
			// a client-supplied Accept-Encoding (cargo sends one) leaves the
			// bytes encoded and modifyResponse's json.Decode fails silently
			// (issue #3175). Forced only for a shape this proxy rewrites, so
			// every other response is still relayed byte-identical.
			if row, _ := findResponseRewriteRow(pr.In.Method, sel.path, sel.rs, rewriteRows); row != nil {
				pr.Out.Header.Set("Accept-Encoding", "identity")
			}
		},
	}

	h := &routeLogHandler{
		states:        states,
		rewriteRows:   rewriteRows,
		observe:       observe,
		selector:      selector,
		noRoute:       noRoute,
		failureStates: make(map[string]*routeFailureState, len(states)),
		learnedPaths:  make(map[string][]string, len(states)),
	}
	rp.ModifyResponse = func(resp *http.Response) error {
		h.logUpstreamStatus(resp)
		return h.modifyResponse(resp)
	}
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		h.logUpstreamTransportError(r, err)
		// Matches httputil.ReverseProxy's own defaultErrorHandler, so adding
		// route-aware logging leaves the client's response byte-identical.
		w.WriteHeader(http.StatusBadGateway)
	}
	h.rp = rp
	return h, nil
}

// maxRewriteBodyBytes caps how much of a response body modifyResponse buffers
// to run a buffered registryvocab.RewriteRow (Rewrite) against. A cargo
// config.json is a few hundred bytes; a body over the cap is relayed untouched
// rather than rewritten or truncated, so a hostile upstream cannot make this
// proxy hold something enormous in memory. A streaming row (RewriteStream)
// never buffers the body, so it needs no cap.
const maxRewriteBodyBytes = 1 << 20 // 1 MiB

// foreignHostSkipLogFormat is the one summary line for a response's declined
// values; only the first is named, so a packument of many foreign tarballs
// stays one line. Both rewrite paths emit it through logSummary.
const foreignHostSkipLogFormat = "registryproxy: %s: %d value(s) on %s name a host other than the route's match-host, left unchanged (first: %q)"

// rewriteTally counts one response's edits so the log carries a summary per
// response, not a line per edit (an npm packument has one edit per version).
// firstDeclined is an edit's From, a URL, never the credential or the body.
type rewriteTally struct {
	rewrote, declined int
	firstDeclined     string
}

func (t *rewriteTally) empty() bool { return t.rewrote+t.declined == 0 }

func (t *rewriteTally) declinedValue(from string) {
	t.declined++
	if t.declined == 1 {
		t.firstDeclined = from
	}
}

func (t *rewriteTally) logSummary(row *registryvocab.RewriteRow, sel selectedRoute, observe bool) {
	if t.rewrote > 0 {
		verb := "rewrote"
		if observe {
			verb = "learned from"
		}
		log.Printf("registryproxy: %s: %s %d URL(s) on %s", row.Name, verb, t.rewrote, sel.requestPath())
	}
	if t.declined > 0 {
		log.Printf(foreignHostSkipLogFormat, row.Name, t.declined, sel.requestPath(), t.firstDeclined)
	}
}

// nothingRewritableLogFormat is shared by the buffered and streaming paths for
// a matched row whose body held nothing to rewrite, so the two read alike.
const nothingRewritableLogFormat = "registryproxy: %s: matched but body held nothing rewritable on %s, left unchanged"

// requestPath is the client-facing path, route prefix included, for log lines.
func (sel selectedRoute) requestPath() string {
	return "/" + sel.rs.prefix + sel.path
}

// modifyResponse rewrites a response body when a caller-supplied row matches
// the response's method and route-relative path. Under Intercept Binding the
// row only observes: it teaches the proxy from the body and relays it
// unchanged. A matching row's Rewrite (or
// RewriteStream) runs unconditionally, so every row must name a body-bearing
// method: a row naming HEAD would have its return spliced onto an empty HEAD
// body. None does, so a HEAD response relays by the unrewritable-GET path
// (issue #2854).
func (h *routeLogHandler) modifyResponse(resp *http.Response) error {
	sel, ok := resp.Request.Context().Value(selectedRouteContextKey{}).(selectedRoute)
	if !ok || sel.forwarder == nil {
		return nil
	}
	// Only a successful response is a real document; a 404 or 500 body for the
	// same path is an error page.
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	row, _ := findResponseRewriteRow(resp.Request.Method, sel.path, sel.rs, h.rewriteRows)
	if row == nil {
		return nil
	}

	rc := registryvocab.RewriteContext{
		MatchHost: sel.rs.matchHost,
		Forwarder: sel.forwarder,
		Prefix:    sel.rs.prefix,
		Observe:   h.observe,
	}
	if row.RewriteStream != nil {
		h.streamRewrite(resp, row, sel, rc)
		return nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRewriteBodyBytes+1))
	if err != nil {
		resp.Body.Close()
		// Returned, not swallowed: ReverseProxy's ErrorHandler turns this
		// into a 502 rather than the handler crashing or hanging.
		return fmt.Errorf("registryproxy: read response body for rewrite: %w", err)
	}
	if len(body) > maxRewriteBodyBytes {
		// Over cap: relay untouched, splicing the bytes already read in front
		// of the unread remainder rather than buffering the rest. The log
		// line never names the body or credential.
		log.Printf("registryproxy: %s: body over %d bytes on %s, left unchanged", row.Name, maxRewriteBodyBytes, sel.requestPath())
		resp.Body = &bodyWithClose{Reader: io.MultiReader(bytes.NewReader(body), resp.Body), closer: resp.Body}
		return nil
	}
	resp.Body.Close()

	result := row.Rewrite(body, rc)
	// Tested for the one outcome that rewrites, not against the ones that do
	// not, so a rewriter growing another skip outcome later relays untouched
	// instead of silently taking the rewrite path.
	if result.Outcome != registryvocab.RewriteApplied {
		// Keyed on the outcome first, so a deliberate skip is never reported
		// as a no-match just because the row named no value to blame.
		switch result.Outcome {
		case registryvocab.RewriteSkippedForeignHost:
			// Names only the first declined value, never the credential or
			// the rest of the body.
			if len(result.Edits) == 0 {
				log.Printf("registryproxy: %s: skipped without naming a value, left unchanged", row.Name)
			} else {
				var tally rewriteTally
				for _, edit := range result.Edits {
					tally.declinedValue(edit.From)
				}
				tally.logSummary(row, sel, h.observe)
			}
		default:
			// The shape matched a row but the body held nothing rewritable:
			// not JSON, no matching field, or still-compressed bytes (issue
			// #3175). Names the row and path only, never the body or the
			// credential.
			log.Printf(nothingRewritableLogFormat, row.Name, sel.requestPath())
		}
		// Byte-identical restore: every header, Content-Length included, is
		// left exactly as the upstream sent it.
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return nil
	}
	var tally rewriteTally
	for _, edit := range result.Edits {
		h.noteEdit(&tally, sel, edit)
	}
	tally.logSummary(row, sel, h.observe)
	if h.observe {
		// Learned from, not rewritten: the client addressed the real host.
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(result.Body))
	resp.ContentLength = int64(len(result.Body))
	if resp.Header.Get("Content-Length") != "" {
		resp.Header.Set("Content-Length", strconv.Itoa(len(result.Body)))
	}
	return nil
}

// noteEdit tallies one edit and, unless it was declined, learns its target's
// subtree.
func (h *routeLogHandler) noteEdit(tally *rewriteTally, sel selectedRoute, edit registryvocab.RewriteEdit) {
	// An empty To declines this one value (a packument tarball naming a CDN,
	// say) alongside others the row did rewrite. Never learned from, or its
	// unset LearnedPath would normalize to "/" and admit the whole host
	// (issue #3401).
	if edit.To == "" {
		tally.declinedValue(edit.From)
		return
	}
	tally.rewrote++
	h.learnRewriteBase(sel.rs.prefix, edit.LearnedPath)
}

// streamRewrite replaces resp.Body with the row's RewriteStream output, piped
// as the upstream body is read, so a document too large to buffer is still
// rewritten (issue #5003). A rewrite changes the length, so the response goes
// chunked; an observing stream edits nothing and keeps the upstream's length.
// ReverseProxy sends headers before the body is consumed, so a malformed body
// cannot fall back to passthrough once bytes are out: the rewriter relays the
// rest verbatim and the abandonment is logged as the stream ends.
func (h *routeLogHandler) streamRewrite(resp *http.Response, row *registryvocab.RewriteRow, sel selectedRoute, rc registryvocab.RewriteContext) {
	upstream := resp.Body
	pr, pw := io.Pipe()
	var clientGone atomic.Bool
	panicguard.Go(func() {
		var tally rewriteTally
		err := row.RewriteStream(pw, upstream, rc, func(edit registryvocab.RewriteEdit) {
			h.noteEdit(&tally, sel, edit)
		})
		upstream.Close()
		tally.logSummary(row, sel, h.observe)
		// Every log line precedes the pipe close, so a reader that has seen
		// EOF (or the error) can rely on the line already being written.
		switch {
		case err == nil:
			if tally.empty() {
				log.Printf(nothingRewritableLogFormat, row.Name, sel.requestPath())
			}
			pw.Close()
		case errors.Is(err, registryvocab.ErrRewriteAbandoned):
			log.Printf("registryproxy: %s: stopped rewriting %s partway (%v), rest left unchanged", row.Name, sel.requestPath(), err)
			pw.Close()
		default:
			// A hangup surfaces here as a closed-pipe, closed-body, or
			// cancelled-context error depending on which side noticed first,
			// so key on the cause rather than the error text.
			if !clientGone.Load() && resp.Request.Context().Err() == nil {
				// The client sees a truncated body, which ReverseProxy
				// reports as a copy error.
				log.Printf("registryproxy: %s: rewriting %s failed: %v", row.Name, sel.requestPath(), err)
			}
			pw.CloseWithError(err)
		}
	})
	resp.Body = &bodyWithClose{Reader: pr, closer: closerFunc(func() error {
		// Closing upstream too frees a goroutine blocked in an upstream Read
		// when the client hangs up.
		clientGone.Store(true)
		pr.Close()
		return upstream.Close()
	})}
	// Content-Length goes even when nothing is edited: the edit count is not
	// known until the stream ends, after headers are sent. The body of a no-op
	// is still byte-identical, just chunked. An observing stream never changes
	// the length, so it keeps the upstream's.
	if h.observe {
		return
	}
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// bodyWithClose pairs a Reader with the real response body's Close, so
// modifyResponse's over-cap relay and streaming paths still close the
// upstream connection once ReverseProxy has finished relaying it.
type bodyWithClose struct {
	io.Reader
	closer io.Closer
}

func (b *bodyWithClose) Close() error { return b.closer.Close() }

// selectedRouteContextKey keys the selectedRoute ServeHTTP stashes for the
// Rewrite hook. Unexported and empty so no other package can collide with it
// or forge one.
type selectedRouteContextKey struct{}

// routeLogHandler wraps the reverse proxy with the per-route enforcement check
// and with upstream-failure logging that tracks state across requests (issue
// #3087). That state is per route (issue #3176): one route's failures must not
// flush or un-suppress another route's still-suppressing ones.
type routeLogHandler struct {
	rp          *httputil.ReverseProxy
	states      []routeState
	rewriteRows []registryvocab.RewriteRow
	observe     bool // rows learn from a response but leave it unchanged (Intercept Binding)
	selector    routeSelector
	noRoute     string

	mu            sync.Mutex
	failureStates map[string]*routeFailureState // route Prefix to that route's upstream-failure state
	learnedPaths  map[string][]string           // route Prefix to subtrees learned from that route's rewrite edits (ADR 0047)
}

// routeFailureState is one route's upstream-failure suppression state, for an
// error status and a transport failure alike. There is no ever-succeeded gate
// on it: a route alternating 200s and 4xx/5xx (an npm client probing package
// names, most missing) would otherwise re-log in full on every failure after a
// success, which is the flood suppression exists to prevent.
type routeFailureState struct {
	firstFailureLogged bool
	// The first, fully-logged failure's key, so a repeat of it never lands in
	// suppressedFailures (issue #3176). Meaningful only once
	// firstFailureLogged is set; that flag, not the zero key, marks one as
	// recorded.
	firstFailureKey    failureKey
	suppressedFailures map[failureKey]struct{}
}

// failureKey identifies one distinct upstream failure for noteFailureLocked's
// dedup. status is the upstream's error status, or 0 for a transport failure
// that never got one.
type failureKey struct {
	method string
	path   string
	status int
}

// learnRewriteBase records an edit's LearnedPath as a subtree learned for
// prefix's route (ADR 0047), deduping so a repeat fetch of the same shape
// never grows the set unbounded. The path is caller-supplied, so the empty
// spelling of registryvocab.RewriteEdit's "/" sentinel is normalized here
// rather than trusted.
func (h *routeLogHandler) learnRewriteBase(prefix, path string) {
	if path == "" {
		path = "/"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.learnedPaths[prefix] {
		if p == path {
			return
		}
	}
	h.learnedPaths[prefix] = append(h.learnedPaths[prefix], path)
}

// learnedAdmits reports whether path falls inside any subtree learned so far
// for prefix's route, by the same registryvocab.PathSet.Admits rule the
// route's static enforced set uses.
func (h *routeLogHandler) learnedAdmits(prefix, path string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return registryvocab.PathSet(h.learnedPaths[prefix]).Admits(path)
}

func (h *routeLogHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "registry proxy is read-only: publishing is out of scope for the Agent", http.StatusMethodNotAllowed)
		return
	}

	// Selected before h.rp runs, so a path naming no configured route is
	// refused without dialing any upstream; ReverseProxy's own Rewrite hook
	// only runs once it has committed to forwarding.
	sel, ok := h.selector(h.states, r)
	if !ok {
		http.Error(w, h.noRoute, http.StatusNotFound)
		return
	}

	// A New request naming exactly "/<prefix>" maps to the route's own root:
	// registryvocab.PathSet.Admits cannot judge the empty string as a path.
	upstreamPath := sel.path
	if upstreamPath == "" {
		upstreamPath = "/"
	}

	// Checked against upstreamPath: the enforced set is relative to the
	// upstream host's root (issue #3142). The static set goes first, unlocked;
	// h.mu is taken for the learned set (ADR 0047) only on a miss.
	if !registryvocab.PathSet(sel.rs.enforcedPaths).Admits(upstreamPath) && !h.learnedAdmits(sel.rs.prefix, upstreamPath) {
		http.Error(w, fmt.Sprintf(
			"registry proxy: enforcement refused %s %s: not in the route's path-set (%s)",
			r.Method, upstreamPath, strings.Join(sel.rs.enforcedPaths, ", "),
		), http.StatusForbidden)
		return
	}

	// The Forwarder address is the address the client actually used to reach
	// this proxy, never anything derived from the route, whose Upstream names
	// the real registry. Left nil when r.Host is empty (an HTTP/1.0 client
	// sent no Host header), and modifyResponse then skips rewriting.
	if r.Host != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		sel.forwarder = &url.URL{Scheme: scheme, Host: r.Host}
	}

	ctx := context.WithValue(r.Context(), selectedRouteContextKey{}, sel)
	h.rp.ServeHTTP(w, r.WithContext(ctx))
}

// logUpstreamStatus logs a >=400 upstream response, with a
// first-log-then-suppress dedup per route. It never mutates resp.
func (h *routeLogHandler) logUpstreamStatus(resp *http.Response) {
	if resp.StatusCode < 400 {
		return
	}
	prefix, method, path, ok := failureLogFields(resp.Request)
	if !ok {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.noteFailureLocked(prefix, failureKey{method: method, path: path, status: resp.StatusCode}, func() {
		log.Printf("registryproxy: %s: upstream error status: %s %s %d", prefix, method, path, resp.StatusCode)
	})
}

// logUpstreamTransportError is the ReverseProxy ErrorHandler hook: no response
// arrived, or modifyResponse failed reading one. r is the outbound clone,
// which carries the inbound request's context, so the selectedRoute ServeHTTP
// stashed is still readable. err comes from RoundTrip or modifyResponse,
// neither of which echoes request headers, so no credential appears via %v.
func (h *routeLogHandler) logUpstreamTransportError(r *http.Request, err error) {
	// This proxy sets no per-request deadline, so context.Canceled means the
	// Box client hung up, not that anything upstream failed. Dropping it keeps
	// the route's single full-detail failure slot free for a genuine failure,
	// which a client abort would otherwise demote to a suppressed count.
	if errors.Is(err, context.Canceled) {
		return
	}
	prefix, method, path, ok := failureLogFields(r)
	if !ok {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.noteFailureLocked(prefix, failureKey{method: method, path: path}, func() {
		log.Printf("registryproxy: %s: upstream request failed: %s %s: %v", prefix, method, path, err)
	})
}

// failureLogFields reads the route prefix, method, and route-relative path out
// of the selectedRoute ServeHTTP stashed in r's context. ok is false when none
// is there, and the caller then logs nothing, having no route to blame.
func failureLogFields(r *http.Request) (prefix, method, path string, ok bool) {
	sel, ok := r.Context().Value(selectedRouteContextKey{}).(selectedRoute)
	if !ok {
		return "", "", "", false
	}
	path = sel.path
	// Matches ServeHTTP's upstreamPath.
	if path == "" {
		path = "/"
	}
	return sel.rs.prefix, r.Method, path, true
}

// noteFailureLocked is the first-log-then-suppress dedup: the first distinct
// key for prefix's route is logged in full via logLine, a later distinct key
// accumulates into the suppressed set, and a repeat of the first is dropped.
// h.mu must be held.
func (h *routeLogHandler) noteFailureLocked(prefix string, key failureKey, logLine func()) {
	fs := h.failureStates[prefix]
	if fs == nil {
		fs = &routeFailureState{}
		h.failureStates[prefix] = fs
	}
	if !fs.firstFailureLogged {
		fs.firstFailureLogged = true
		fs.firstFailureKey = key
		logLine()
	} else if key != fs.firstFailureKey {
		if fs.suppressedFailures == nil {
			fs.suppressedFailures = make(map[failureKey]struct{})
		}
		fs.suppressedFailures[key] = struct{}{}
	}
}

// logSuppressedFailuresLocked flushes fs's suppressed-failure keys, naming
// prefix in the log line. h.mu must be held. The flush is best-effort at
// teardown: a SIGTERM or SIGKILL of the launcher before Proxy.Close's defer
// runs loses whatever had not flushed.
func (h *routeLogHandler) logSuppressedFailuresLocked(prefix string, fs *routeFailureState) {
	if n := len(fs.suppressedFailures); n > 0 {
		fs.suppressedFailures = nil
		noun := "failures"
		if n == 1 {
			noun = "failure"
		}
		log.Printf("registryproxy: %s: suppressed %d further distinct upstream %s", prefix, n, noun)
	}
}

// Close flushes every route's suppressed upstream failures. It iterates
// h.states, not the state map, so a multi-route teardown emits summaries in
// route-table order rather than Go's randomized map order.
func (h *routeLogHandler) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rs := range h.states {
		if fs := h.failureStates[rs.prefix]; fs != nil {
			h.logSuppressedFailuresLocked(rs.prefix, fs)
		}
	}
}

// closer is implemented by a Handler that must flush state at proxy teardown.
type closer interface {
	Close()
}

const (
	// readHeaderTimeout bounds the header phase alone, so a slowloris drip
	// that never finishes its headers cannot park a connection (and one of
	// maxConns' slots) indefinitely.
	readHeaderTimeout = 5 * time.Second

	// readTimeout bounds reading one whole request. The handler is GET/HEAD
	// only (405 otherwise), so a request has no meaningful body and this is
	// generous.
	readTimeout = 30 * time.Second

	// idleTimeout bounds a keep-alive connection waiting for its next
	// request. Set explicitly: a zero IdleTimeout would silently fall back
	// to readTimeout. 90s matches net/http's DefaultTransport.IdleConnTimeout,
	// the keep-alive window a Go-style client already expects.
	idleTimeout = 90 * time.Second

	// maxConns caps concurrent connections. It is a file-descriptor guard,
	// not a rate limit, sized well above the parallel fetches a package
	// manager opens per host. An undersized cap does not fail loudly:
	// over-cap connections wait in the kernel backlog and look like a hang.
	maxConns = 64
)

// Proxy serves an http.Handler over a unix domain socket, over a
// TLS-terminating one via ListenAndServeTLS, or, via ListenAndServeTCP, a
// secret-gated TCP port bound on every interface, plain HTTP or, via
// ListenAndServeTCPTLS, TLS behind a secret preamble.
type Proxy struct {
	// Handler is the http.Handler to serve, typically built with New, or with
	// NewIntercept for ListenAndServeTLS.
	Handler http.Handler

	listener net.Listener
	server   *http.Server
}

// ListenAndServe removes any stale file at socketPath, listens on a unix
// domain socket there, and serves Handler in the background. It returns once
// the listener is established.
func (p *Proxy) ListenAndServe(socketPath string) error {
	return p.listenAndServeUnix(socketPath, nil)
}

// ListenAndServeTLS is ListenAndServe with TLS terminated on the socket, each
// handshake's certificate coming from getCertificate (the Box CA's
// GetCertificate). Only HTTP/1.1 is offered: HTTP/2 on this leg is out of
// scope.
func (p *Proxy) ListenAndServeTLS(socketPath string, getCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)) error {
	return p.listenAndServeUnix(socketPath, &tls.Config{GetCertificate: getCertificate, MinVersion: tls.VersionTLS12})
}

func (p *Proxy) listenAndServeUnix(socketPath string, tlsConfig *tls.Config) error {
	l, err := listenUnix(socketPath)
	if err != nil {
		return err
	}
	p.serve(l, p.Handler, tlsConfig, "")

	return nil
}

// listenUnix removes any stale file at socketPath and listens on it.
func listenUnix(socketPath string) (net.Listener, error) {
	// Checked before touching the filesystem: net.Listen would fail on a
	// too-long path anyway, but with a bare EINVAL naming neither the
	// platform cap nor the path length (issue #3077).
	if unixsocket.TooLong(socketPath) {
		return nil, fmt.Errorf("registryproxy: socket path is %d bytes, at or over the %d-byte AF_UNIX sun_path limit on %s: %s", len(socketPath), unixsocket.Cap(), runtime.GOOS, socketPath)
	}

	if err := os.Remove(socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("registryproxy: remove stale socket %q: %w", socketPath, err)
	}

	l, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("registryproxy: listen on %q: %w", socketPath, err)
	}
	return l, nil
}

// ListenAndServeTCP serves Handler on addr in the background; Addr reports an
// ephemeral port. Nothing here narrows addr: the launcher binds every
// interface ("0.0.0.0:0") because a Box on a docker bridge reaches the host at
// the bridge IP, not loopback. A TCP port has no filesystem permissions, so
// every request must present secret via registrymanifest.TCPSecretHeader
// (which New's Rewrite strips); an empty secret would match an absent header,
// so it fails closed.
func (p *Proxy) ListenAndServeTCP(addr, secret string) error {
	if secret == "" {
		return errors.New("registryproxy: refusing to listen on TCP with an empty secret")
	}

	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("registryproxy: listen on %q: %w", addr, err)
	}

	gated := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// subtle.ConstantTimeCompare, not ==: this header is the sole gate on
		// a port anything that can route to the host can reach, so a
		// short-circuiting == would leak secret a byte at a time. The early
		// return on differing lengths leaks only len(secret), which is not a
		// comparable oracle.
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(registrymanifest.TCPSecretHeader)), []byte(secret)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		p.Handler.ServeHTTP(w, r)
	})

	p.serve(l, gated, nil, "")

	return nil
}

// ListenAndServeTCPTLS is ListenAndServeTLS over TCP, bound like
// ListenAndServeTCP. A TCP port has no filesystem permissions and the TLS
// bytes carry no header to gate on, so each connection must first send secret
// as a raw preamble of exactly len(secret) bytes; anything else closes it
// before the handshake, so no certificate is ever minted for an
// unauthenticated peer. An empty secret fails closed.
func (p *Proxy) ListenAndServeTCPTLS(addr, secret string, getCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)) error {
	if secret == "" {
		return errors.New("registryproxy: refusing to listen on TCP with an empty secret")
	}

	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("registryproxy: listen on %q: %w", addr, err)
	}

	p.serve(l, p.Handler, &tls.Config{GetCertificate: getCertificate, MinVersion: tls.VersionTLS12}, secret)

	return nil
}

// preambleTimeout bounds the wait for a connection's secret preamble. It is a
// var only so tests can shorten it.
var preambleTimeout = 2 * time.Second

// preambleListener wraps each accepted conn in a preambleConn. The check runs
// on the conn's first Read, in the http.Server's per-conn goroutine, never in
// Accept, so one stalled client cannot block the others.
type preambleListener struct {
	net.Listener
	secret string
}

func (l preambleListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &preambleConn{Conn: c, secret: l.secret}, nil
}

// preambleConn reads and verifies the secret preamble before its first byte
// reaches the reader, closing the conn on any failure.
type preambleConn struct {
	net.Conn
	secret string

	once sync.Once
	err  error

	// mu guards readDeadline, the caller's most recent read deadline. The
	// http.Server arms the handshake deadline before the first Read, and the
	// preamble read's own deadline would otherwise replace it, leaving a
	// stalled handshake unbounded.
	mu           sync.Mutex
	readDeadline time.Time
}

func (c *preambleConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *preambleConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	return c.Conn.SetDeadline(t)
}

func (c *preambleConn) Read(b []byte) (int, error) {
	c.once.Do(func() {
		if c.err = c.verifyPreamble(); c.err != nil {
			_ = c.Conn.Close()
		}
	})
	if c.err != nil {
		return 0, c.err
	}
	return c.Conn.Read(b)
}

func (c *preambleConn) verifyPreamble() error {
	c.mu.Lock()
	caller := c.readDeadline
	c.mu.Unlock()

	deadline := time.Now().Add(preambleTimeout)
	if !caller.IsZero() && caller.Before(deadline) {
		deadline = caller
	}
	if err := c.Conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	got := make([]byte, len(c.secret))
	if _, err := io.ReadFull(c.Conn, got); err != nil {
		return fmt.Errorf("registryproxy: read preamble: %w", err)
	}
	// Constant time for the same reason as the header gate in ListenAndServeTCP.
	if subtle.ConstantTimeCompare(got, []byte(c.secret)) != 1 {
		return errors.New("registryproxy: bad preamble")
	}
	return c.Conn.SetReadDeadline(caller)
}

// serve runs h on sock in the background, behind the connection cap and the
// server timeouts every transport shares. A non-nil tlsConfig terminates TLS
// on the capped listener, so a handshake holds a slot and the http.Server sees
// *tls.Conn (r.TLS, handshake deadline). A non-empty preamble secret gates each
// connection beneath the TLS layer, so a pending preamble also holds a slot.
// Addr keeps reading the raw sock so an ephemeral port is still discoverable.
func (p *Proxy) serve(sock net.Listener, h http.Handler, tlsConfig *tls.Config, preamble string) {
	p.listener = sock
	p.server = &http.Server{
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		// WriteTimeout is deliberately unset: ReadTimeout bounds only reading
		// the request, whereas a write deadline would cut off a long streamed
		// package download mid-response.
	}
	capped := connlimit.Listener(sock, maxConns)
	if preamble != "" {
		capped = preambleListener{Listener: capped, secret: preamble}
	}
	if tlsConfig != nil {
		capped = tls.NewListener(capped, tlsConfig)
	}
	panicguard.Go(func() {
		_ = p.server.Serve(capped)
	})
}

// Addr returns the address the proxy's listener is bound to, or nil when
// none of the ListenAndServe variants has been called.
func (p *Proxy) Addr() net.Addr {
	if p.listener == nil {
		return nil
	}
	return p.listener.Addr()
}

// Close stops the proxy from accepting connections and drops every
// in-flight one, then flushes the handler's suppressed-failure summaries.
// The returned error is the server's; the raw listener's close error is not.
func (p *Proxy) Close() error {
	var err error
	if p.server != nil {
		err = p.server.Close()
	}
	if p.listener != nil {
		// server.Close only closes the listener once Serve has tracked it; if
		// Close wins the race against the serve goroutine, this releases the
		// socket (and unix socket file) now. A second-close error is expected.
		_ = p.listener.Close()
	}
	if c, ok := p.Handler.(closer); ok {
		c.Close()
	}
	return err
}

// ManifestRoutes projects a resolved route table into the ADR-0045 manifest's
// Route shape. It carries Prefix verbatim: AssignPrefixes already ran over the
// table. An Upstream that fails to parse keeps its route with an empty
// UpstreamHost. EnforcedPaths clones EnforcedSubtrees so it cannot alias
// route's array (issue #3259); Ecosystems aliases, a map-of-maps clone being shallow.
func ManifestRoutes(routes []Route) []registrymanifest.Route {
	out := make([]registrymanifest.Route, len(routes))
	for i, route := range routes {
		var upstreamHost, upstreamScheme string
		if u, err := url.Parse(route.Upstream); err == nil {
			upstreamHost = u.Host
			upstreamScheme = u.Scheme
		}
		out[i] = registrymanifest.Route{
			Prefix:         route.Prefix,
			UpstreamHost:   upstreamHost,
			UpstreamScheme: upstreamScheme,
			EnforcedPaths:  slices.Clone(route.EnforcedSubtrees),
			Ecosystems:     route.Ecosystems,
		}
	}
	return out
}
