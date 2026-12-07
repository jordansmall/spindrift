// Package registryroutes parses and validates a registry proxy routes file
// (ADR 0045): a TOML document declaring one or more Registry routes, each
// binding a match host, an auth scheme, and a credential reference in one
// record, so nothing the Box can reach pairs a credential meant for one host
// with a different one.
package registryroutes

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"github.com/pelletier/go-toml/v2"

	"spindrift.dev/launcher/internal/credresolver"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryvocab"
)

// credentialSourceKeys are the credential inline table keys that name a
// credential source (ADR 0045); a route's credential table, when present,
// must name exactly one. Omitting the credential key is valid and opts the
// route out of authentication. "registry-name" and "key" are excluded: they
// are companion keys, not sources of their own (issue #3407).
var credentialSourceKeys = credresolver.SourceKeys()

func isCredentialSourceKey(key string) bool {
	for _, k := range credentialSourceKeys {
		if k == key {
			return true
		}
	}
	return false
}

// Route is one entry of a routes file (ADR 0045), normalized and validated.
type Route struct {
	MatchHost  string
	AuthScheme string
	// UpstreamOrigin is the operator-declared scheme://host[:port] this route
	// forwards to, overriding the origin the Target repo's committed config
	// implies (ADR 0047, issue #3261). It covers what that config cannot
	// supply: a non-default scheme or port, and a host serving only ecosystems
	// with nothing committed to scan. "" when omitted, and never has a path.
	UpstreamOrigin string
	Credential     credresolver.Config
	// Ecosystems holds every per-ecosystem [routes.ecosystems.<name>]
	// declaration (issue #3403), keyed by Strategy name; downstream hops read
	// them from here, not dedicated fields. Nil, never empty, when none.
	Ecosystems registryvocab.RouteEcosystems
	// Allow extends a derived route's enforced path-set (ADR 0047, issue #3258)
	// for a path the Target repo's manifests don't expose, such as an
	// Artifactory sibling download endpoint. For a Declared-path route
	// (DeclaredPathSet) it is the whole path-set.
	Allow []string
	// DeclaredPathSet marks a Declared-path route (ADR 0079): its Allow prefixes
	// are the whole path-set: for an ecosystem with no Strategy, or pinning a
	// Strategy-derived host, whose derived set it then replaces. Parse accepts
	// it only under Intercept Binding. The marker rides on registryproxy.Route
	// for registrypathset.ApplyToRoute; routing never reads it. json:"-" keeps
	// it out of corpus goldens.
	DeclaredPathSet bool `json:"-"`
}

// rawFile is the strict TOML decode target for a routes file. A route's
// credential decodes as map[string]any, not a struct: the source and
// unknown-key checks name the offending route and key, which
// DisallowUnknownFields alone cannot, and "exec"'s value is a TOML array.
type rawFile struct {
	// Binding is a pointer so an explicit `binding = ""` is rejected rather than
	// read as absent.
	Binding *string    `toml:"binding"`
	Routes  []rawRoute `toml:"routes"`
}

type rawRoute struct {
	MatchHost      string         `toml:"match-host"`
	UpstreamOrigin string         `toml:"upstream-origin"`
	AuthScheme     string         `toml:"auth-scheme"`
	Credential     map[string]any `toml:"credential"`
	Allow          []string       `toml:"allow"`
	// PathSet is "derived" (absent) or "declared"; see Route.DeclaredPathSet.
	PathSet registryvocab.RoutePathSet `toml:"path-set"`
	// Ecosystems decodes [routes.ecosystems.<name>] (issue #3403). Each block
	// stays a bare map so the key checks can name the offending route, name and
	// key, and a Strategy-specific key like cargo's "registries" decodes at all.
	Ecosystems map[string]map[string]any `toml:"ecosystems"`
}

// File is a parsed routes file: the file-wide Binding (ADR 0079) and its
// routes.
type File struct {
	Binding registryvocab.Binding
	Routes  []Route
}

// Parse is ParseFile for callers that need only the routes.
func Parse(data []byte, rows []ecosystem.Strategy) ([]Route, error) {
	f, err := ParseFile(data, rows)
	if err != nil {
		return nil, err
	}
	return f.Routes, nil
}

// ParseFile decodes, validates, and normalizes a routes file (ADR 0045) from
// data, resolving per-ecosystem names against the given Strategies. An absent
// top-level binding is registryvocab.BindingConfig.
// Every returned error names the offending route (by its match-host, or "route
// N" when match-host itself is the problem) and field.
func ParseFile(data []byte, rows []ecosystem.Strategy) (File, error) {
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw rawFile
	if err := dec.Decode(&raw); err != nil {
		return File{}, fmt.Errorf("registryroutes: parsing routes file: %w", err)
	}

	var binding registryvocab.Binding
	if raw.Binding != nil {
		var err error
		if binding, err = registryvocab.ParseBinding(*raw.Binding); err != nil {
			return File{}, fmt.Errorf("registryroutes: %w", err)
		}
	}

	if len(raw.Routes) == 0 {
		return File{}, fmt.Errorf("registryroutes: routes file declares no [[routes]] entries")
	}

	seenHosts := make(map[string]bool, len(raw.Routes))
	routes := make([]Route, 0, len(raw.Routes))
	for i, rr := range raw.Routes {
		label := routeLabel(rr.MatchHost, i)

		if rr.MatchHost == "" {
			return File{}, fmt.Errorf("registryroutes: %s: match-host is empty", label)
		}
		if strings.TrimSpace(rr.MatchHost) != rr.MatchHost {
			return File{}, fmt.Errorf("registryroutes: %s: match-host %q has leading or trailing whitespace, which can never be a real registry hostname and would corrupt the route's derived path prefix (see registryproxy.AssignPrefixes)", label, rr.MatchHost)
		}
		normalizedHost := registryvocab.HostKey(rr.MatchHost)
		if seenHosts[normalizedHost] {
			return File{}, fmt.Errorf("registryroutes: %s: match-host %q is declared by more than one route", label, rr.MatchHost)
		}
		seenHosts[normalizedHost] = true

		// ValidateUpstreamOrigin rejects "", so only a route that declared the
		// optional field is validated; one that omits it stores "" and derives
		// its origin from the Target repo's committed config.
		var upstreamOrigin string
		if rr.UpstreamOrigin != "" {
			if err := ValidateUpstreamOrigin(rr.UpstreamOrigin); err != nil {
				return File{}, fmt.Errorf("registryroutes: %s: %w", label, err)
			}
			upstreamOrigin = strings.TrimSuffix(rr.UpstreamOrigin, "/")
		}

		authScheme := rr.AuthScheme
		if authScheme == "" {
			authScheme = "bearer"
		}
		if err := validateAuthScheme(label, authScheme); err != nil {
			return File{}, err
		}

		// The netrc source parses Credential.UpstreamURL only for its bare host,
		// so "https://" + match-host supplies that host without inventing a
		// path when the route declares no origin.
		credentialUpstreamURL := registryvocab.UpstreamOrDefault(upstreamOrigin, rr.MatchHost)

		cred, err := parseCredential(label, rr.MatchHost, rr.Credential, credentialUpstreamURL)
		if err != nil {
			return File{}, err
		}

		if err := validateAllowPatterns(label, rr.Allow); err != nil {
			return File{}, err
		}

		declared, err := parseDeclaredPathSet(label, rr, binding)
		if err != nil {
			return File{}, err
		}

		ecosystems, err := buildRouteEcosystems(label, rr, rows)
		if err != nil {
			return File{}, err
		}

		routes = append(routes, Route{
			MatchHost:       rr.MatchHost,
			UpstreamOrigin:  upstreamOrigin,
			AuthScheme:      authScheme,
			Credential:      cred,
			Ecosystems:      ecosystems,
			Allow:           rr.Allow,
			DeclaredPathSet: declared,
		})
	}
	return File{Binding: binding.OrDefault(), Routes: routes}, nil
}

// parseDeclaredPathSet reports whether rr is a Declared-path route (ADR 0079).
// Parse cannot tell which Strategy matches a route (that happens at launch,
// against the Target repo), so the route says so with path-set = "declared".
func parseDeclaredPathSet(label string, rr rawRoute, binding registryvocab.Binding) (bool, error) {
	switch rr.PathSet {
	case "", registryvocab.RoutePathSetDerived:
		return false, nil
	case registryvocab.RoutePathSetDeclared:
		if binding.OrDefault() != registryvocab.BindingIntercept {
			return false, fmt.Errorf("registryroutes: %s: a Declared-path route (path-set = %q) needs Intercept Binding; set binding = \"intercept\" in the routes file", label, registryvocab.RoutePathSetDeclared)
		}
		if len(rr.Allow) == 0 {
			return false, fmt.Errorf("registryroutes: %s: a Declared-path route must declare at least one path prefix in allow", label)
		}
		if len(rr.Ecosystems) > 0 {
			return false, fmt.Errorf("registryroutes: %s: a Declared-path route cannot carry a [routes.ecosystems.<name>] block, which names an ecosystem Strategy", label)
		}
		return true, nil
	default:
		return false, fmt.Errorf("registryroutes: %s: path-set %q is not one of %q, %q", label, rr.PathSet, registryvocab.RoutePathSetDerived, registryvocab.RoutePathSetDeclared)
	}
}

// buildRouteEcosystems builds rr's Ecosystems block, validating each declared
// block against the matching Strategy. Unknown names are sorted so the one
// reported is deterministic. The result is nil, not empty, when rr declares
// nothing per-ecosystem.
func buildRouteEcosystems(label string, rr rawRoute, rows []ecosystem.Strategy) (registryvocab.RouteEcosystems, error) {
	blocks := make(registryvocab.RouteEcosystems)

	handled := make(map[string]bool, len(rr.Ecosystems))
	for _, row := range rows {
		raw, ok := rr.Ecosystems[row.Name]
		if !ok {
			continue
		}
		handled[row.Name] = true
		block, err := buildRouteDeclarationBlock(label, row, raw)
		if err != nil {
			return nil, err
		}
		blocks[row.Name] = block
	}

	var unknown []string
	for name := range rr.Ecosystems {
		if !handled[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("registryroutes: %s: [routes.ecosystems.%q] names an ecosystem spindrift doesn't know", label, unknown[0])
	}

	if len(blocks) == 0 {
		return nil, nil
	}
	return blocks, nil
}

// buildRouteDeclarationBlock validates one ecosystem's declaration block
// (issue #3403) against row: "path" via validateDeclaredPath, every other key
// via row's RouteDeclaration hook (a nil hook rejects them all). Keys are
// sorted so a block with two problems always reports the same one first.
func buildRouteDeclarationBlock(label string, row ecosystem.Strategy, raw map[string]any) (registryvocab.RouteDeclaration, error) {
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	block := make(registryvocab.RouteDeclaration, len(raw))
	for _, key := range keys {
		value := raw[key]
		keyLabel := registryvocab.RouteDeclarationKeyLabel(row.Name, key)
		if key == registryvocab.RouteDeclarationPathKey {
			s, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("registryroutes: %s: %s must be a string", label, keyLabel)
			}
			normalized, err := validateDeclaredPath(label, keyLabel, s)
			if err != nil {
				return nil, err
			}
			block[key] = normalized
			continue
		}
		if row.RouteDeclaration == nil {
			return nil, fmt.Errorf("registryroutes: %s: %s is not a key %s's route declaration accepts", label, keyLabel, row.Name)
		}
		if err := row.RouteDeclaration(key, value); err != nil {
			return nil, fmt.Errorf("registryroutes: %s: %s %w", label, keyLabel, err)
		}
		block[key] = value
	}
	return block, nil
}

// parseCredential validates a route's credential inline table and maps it onto
// credresolver.Config: exactly one of credentialSourceKeys must be present, and
// each companion key is valid only alongside its own source. upstreamURL and
// matchHost are carried through whichever source the route names, since netrc
// keys its host match on the first, and exec and npmrc both need the second.
func parseCredential(label, matchHost string, m map[string]any, upstreamURL string) (credresolver.Config, error) {
	// go-toml distinguishes an omitted credential key (nil) from an empty
	// credential = {}: the first is ADR 0045's unauthenticated pass-through,
	// the second falls through to the "names no source" error below.
	if m == nil {
		return credresolver.Config{}, nil
	}

	for key := range m {
		if credresolver.IsCompanionKey(key) {
			continue
		}
		if !isCredentialSourceKey(key) {
			return credresolver.Config{}, fmt.Errorf("registryroutes: %s: credential has unknown key %q", label, key)
		}
	}

	for _, kind := range credresolver.Kinds() {
		if kind.CompanionKey == "" {
			continue
		}
		if _, ok := m[kind.CompanionKey]; ok {
			if _, ok := m[kind.SourceKey]; !ok {
				return credresolver.Config{}, fmt.Errorf("registryroutes: %s: credential key %q is only valid alongside %q", label, kind.CompanionKey, kind.SourceKey)
			}
		}
	}

	// Every value must be a string except "exec"'s, a TOML array.
	var execArgv []string
	strs := make(map[string]string, len(m))
	seenSource := make(map[string]bool, len(m))
	for key, v := range m {
		if kind, ok := credresolver.KindBySourceKey(key); ok && kind.ArgvValue {
			argv, err := parseExecArgv(label, v)
			if err != nil {
				return credresolver.Config{}, err
			}
			execArgv = argv
			seenSource[key] = true
			continue
		}
		s, ok := v.(string)
		if !ok {
			return credresolver.Config{}, fmt.Errorf("registryroutes: %s: credential key %q must be a string", label, key)
		}
		if s == "" {
			return credresolver.Config{}, fmt.Errorf("registryroutes: %s: credential key %q is empty", label, key)
		}
		strs[key] = s
		if isCredentialSourceKey(key) {
			seenSource[key] = true
		}
	}

	// Kinds() order, not m's, keeps the "more than one source" error deterministic.
	var present []credresolver.Kind
	for _, kind := range credresolver.Kinds() {
		if seenSource[kind.SourceKey] {
			present = append(present, kind)
		}
	}
	switch len(present) {
	case 0:
		return credresolver.Config{}, fmt.Errorf("registryroutes: %s: credential names no source; exactly one of %s is required", label, strings.Join(credentialSourceKeys, ", "))
	case 1:
	default:
		keys := make([]string, len(present))
		for i, k := range present {
			keys[i] = k.SourceKey
		}
		return credresolver.Config{}, fmt.Errorf("registryroutes: %s: credential names more than one source: %s", label, strings.Join(keys, ", "))
	}

	kind := present[0]

	cfg := credresolver.Config{UpstreamURL: upstreamURL, MatchHost: matchHost}
	if kind.CompanionKey != "" {
		// A present-but-empty companion value was already rejected above, so
		// this "" only ever means the companion key is missing.
		if strs[kind.CompanionKey] == "" {
			return credresolver.Config{}, fmt.Errorf("registryroutes: %s: credential key %q requires companion key %q", label, kind.SourceKey, kind.CompanionKey)
		}
	}
	if kind.ArgvValue {
		cfg.ExecArgv = execArgv
	} else {
		*kind.ValueField(&cfg) = strs[kind.SourceKey]
		cfg.FileFormat = kind.FileFormat
	}
	if kind.CompanionKey != "" {
		*kind.CompanionField(&cfg) = strs[kind.CompanionKey]
	}
	return cfg, nil
}

// parseExecArgv validates the "exec" credential value: a non-empty TOML array
// of strings whose argv[0] is itself non-empty. An empty argv[0] would reach
// exec.Command as an empty program name and fail with an OS error that never
// names the offending route.
func parseExecArgv(label string, v any) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("registryroutes: %s: credential key %q must be an array of strings", label, "exec")
	}
	if len(arr) == 0 {
		return nil, fmt.Errorf("registryroutes: %s: credential key %q is empty", label, "exec")
	}
	argv := make([]string, len(arr))
	for i, e := range arr {
		s, ok := e.(string)
		if !ok {
			return nil, fmt.Errorf("registryroutes: %s: credential key %q must be an array of strings", label, "exec")
		}
		argv[i] = s
	}
	if argv[0] == "" {
		return nil, fmt.Errorf("registryroutes: %s: credential key %q has an empty argv[0]", label, "exec")
	}
	return argv, nil
}

// ValidateUpstreamOrigin reports an error unless raw is an absolute http(s)
// URL with no userinfo, path, query, or fragment (ADR 0047, issue #3261): a
// host-rooted route has no way to join a base path. A single trailing "/" is
// tolerated and stripped by the caller. Exported so cmd/launcher's per-route
// doctor row reuses this instead of drifting from what Parse accepts.
func ValidateUpstreamOrigin(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		// *url.Error echoes the full raw URL, which may embed userinfo; unwrap
		// to the inner error so a malformed URL never echoes a credential back.
		if uerr, ok := err.(*url.Error); ok {
			err = uerr.Err
		}
		return fmt.Errorf("upstream-origin is malformed: %w", err)
	}
	// Userinfo runs first and the next error omits raw: a value like
	// "user:s3cr3t@host" (opaque, scheme-less) or "http://u:p@:8080" (no
	// hostname) can carry a credential past the later checks, and no error
	// may echo one back.
	if u.User != nil {
		return errors.New("upstream-origin must not contain userinfo")
	}
	if u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("upstream-origin must be an absolute http(s) URL with a host")
	}
	// Checks raw, not u.RawQuery/u.Fragment: url.Parse records a bare
	// trailing "?" only as ForceQuery and a bare "#" in no field at all.
	if (u.Path != "" && u.Path != "/") || strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("upstream-origin %q must be a bare origin (scheme://host[:port]) with no path, query, or fragment", raw)
	}
	return nil
}

// UpstreamOriginFor renders an upstream URL as the upstream-origin a route
// should declare, or "" when none is needed: plain https on the default port
// is what a host-rooted route derives from match-host (ADR 0047, issue #3261).
// It rebuilds from u.Host, so an embedded credential is stripped rather than
// echoed. Exported for registrydiscover.Render.
func UpstreamOriginFor(upstreamURL string) string {
	u, err := url.Parse(upstreamURL)
	// A scheme-less "user:s3cr3t@host" parses into an opaque body with an empty
	// Host, so this returns "" rather than falling back to the raw value, which
	// would echo the credential into an error, a log, or a generated file.
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Scheme == "https" && u.Port() == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// validateAuthScheme reports an error unless scheme is "bearer", "basic", or
// "header:<Name>" with Name a valid RFC 7230 header field name (ADR 0045).
func validateAuthScheme(label, scheme string) error {
	if scheme == "bearer" || scheme == "basic" {
		return nil
	}
	if name, ok := strings.CutPrefix(scheme, "header:"); ok && name != "" {
		if registryvocab.IsValidHeaderFieldName(name) {
			return nil
		}
		return fmt.Errorf("registryroutes: %s: auth-scheme %q names an invalid header field name", label, scheme)
	}
	return fmt.Errorf("registryroutes: %s: auth-scheme %q is not one of \"bearer\", \"basic\", or \"header:<Name>\"", label, scheme)
}

// validateAllowPatterns applies registryvocab.CheckPathPattern to each pattern,
// phrasing a failure as a parse-time error naming the route.
func validateAllowPatterns(label string, patterns []string) error {
	for _, p := range patterns {
		switch err := registryvocab.CheckPathPattern(p); {
		case errors.Is(err, registryvocab.ErrPatternURLDelimiter):
			return urlDelimiterError(label, "allow pattern", p)
		case errors.Is(err, registryvocab.ErrPatternNotCanonical):
			return fmt.Errorf("registryroutes: %s: allow pattern %q must be an absolute path already in canonical form (leading \"/\", no trailing \"/\", no \".\" or \"..\" segment)", label, p)
		case errors.Is(err, registryvocab.ErrPatternBlanketRoot):
			return fmt.Errorf("registryroutes: %s: allow pattern %q would blanket-authorize the whole host, which is an off switch for host-rooted enforcement -- not permitted", label, p)
		case err != nil:
			// A reason added to CheckPathPattern must fail closed here, not pass.
			return fmt.Errorf("registryroutes: %s: allow pattern %q is not permitted: %w", label, p, err)
		}
	}
	return nil
}

// urlDelimiterError is the one message for a "?" or "#" in a declared path or
// allow pattern, so the two cannot drift.
func urlDelimiterError(label, field, value string) error {
	return fmt.Errorf("registryroutes: %s: %s %q must not contain %q or %q", label, field, value, "?", "#")
}

// validateDeclaredPath validates the path key of one [routes.ecosystems.<name>]
// block. "$", "`" and "\" are banned because the path can land in a Groovy
// double-quoted literal ("$" interpolates) or a shell-sourced export line.
// Non-printable runes are banned because %q writes an astral one as
// \UXXXXXXXX, which Groovy rejects; with every rune printable and "\" banned,
// %q emits no escape Groovy rejects. "," and "|" are banned for every
// ecosystem because GOPROXY splits on them, adding a fallback past the
// Forwarder; no registry path needs either, and the RouteDeclaration hook
// never sees this key to ban them for go alone.
// Stripping every trailing "/" keeps "//" from passing the bare-root check.
func validateDeclaredPath(label, field, value string) (string, error) {
	if registryvocab.HasURLDelimiter(value) {
		return "", urlDelimiterError(label, field, value)
	}
	if strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return "", fmt.Errorf("registryroutes: %s: %s %q must not contain whitespace", label, field, value)
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("registryroutes: %s: %s %q must not contain a control character", label, field, value)
	}
	// Subsumes the two checks above; it runs after them so they keep their messages.
	if strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return "", fmt.Errorf("registryroutes: %s: %s %q must not contain a non-printable character", label, field, value)
	}
	if strings.ContainsAny(value, "$`\\") {
		return "", fmt.Errorf("registryroutes: %s: %s %q must not contain %q, %q, or %q", label, field, value, "$", "`", "\\")
	}
	if strings.ContainsAny(value, ",|") {
		return "", fmt.Errorf("registryroutes: %s: %s %q must not contain %q or %q", label, field, value, ",", "|")
	}
	if !strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("registryroutes: %s: %s %q must start with \"/\"", label, field, value)
	}
	normalized := strings.TrimRight(value, "/")
	if normalized == "" {
		return "", fmt.Errorf("registryroutes: %s: %s %q must name a specific path, not the whole host", label, field, value)
	}
	for i, seg := range strings.Split(normalized, "/") {
		if i == 0 {
			// The leading "/" splits off a "" that is not a doubled slash.
			continue
		}
		switch seg {
		case "":
			return "", fmt.Errorf("registryroutes: %s: %s %q must not contain an empty segment (doubled slash)", label, field, value)
		case ".":
			return "", fmt.Errorf("registryroutes: %s: %s %q must not contain a %q segment", label, field, value, ".")
		case "..":
			return "", fmt.Errorf("registryroutes: %s: %s %q must not contain a %q segment", label, field, value, "..")
		}
	}
	return normalized, nil
}

// routeLabel names a route for an error message: by its match-host when it has
// one, or by its 1-based position when match-host itself is unusable as a label.
func routeLabel(matchHost string, index int) string {
	if matchHost != "" {
		return fmt.Sprintf("route %q", matchHost)
	}
	return fmt.Sprintf("route %d", index+1)
}

// ProxyRoute carries r's routes-file fields into the registryproxy.Route
// production and the ecosystemtest kit both build from. The caller resolves
// Credential, registrypathset.ApplyToRoute fills Upstream and the enforced
// paths, and registryproxy.AssignPrefixes sets Prefix.
func (r Route) ProxyRoute() registryproxy.Route {
	return registryproxy.Route{
		MatchHost:       r.MatchHost,
		AuthScheme:      r.AuthScheme,
		Ecosystems:      r.Ecosystems,
		UpstreamOrigin:  r.UpstreamOrigin,
		Allow:           r.Allow,
		DeclaredPathSet: r.DeclaredPathSet,
	}
}

// ProxyRoutes is ProxyRoute over every route in f.
func (f File) ProxyRoutes() []registryproxy.Route {
	routes := make([]registryproxy.Route, len(f.Routes))
	for i, r := range f.Routes {
		routes[i] = r.ProxyRoute()
	}
	return routes
}
