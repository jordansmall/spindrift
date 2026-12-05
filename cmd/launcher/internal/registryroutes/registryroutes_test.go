package registryroutes_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/credresolver"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystemtest/synthetic"
	"spindrift.dev/launcher/internal/registryproxy"
	"spindrift.dev/launcher/internal/registryroutes"
	"spindrift.dev/launcher/internal/registryvocab"
)

// parse is Parse over the synthetic Strategy alone: the generic route grammar is
// pinned here without naming a real ecosystem, whose own declarations are
// pinned by the ecosystem corpora.
func parse(data []byte) ([]registryroutes.Route, error) {
	return registryroutes.Parse(data, []ecosystem.Strategy{synthetic.Strategy})
}

// Pins the minimal valid routes file of ADR 0045 and its mapping onto
// credresolver's netrc source.
func TestParse_SingleValidRouteBearerNetrc(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
auth-scheme = "bearer"
credential = { netrc = "~/.netrc" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(routes) != 1 {
		t.Fatalf("got %d routes, want 1", len(routes))
	}
	r := routes[0]
	if r.MatchHost != "artifactory.example.com" {
		t.Errorf("MatchHost = %q, want %q", r.MatchHost, "artifactory.example.com")
	}
	if r.AuthScheme != "bearer" {
		t.Errorf("AuthScheme = %q, want %q", r.AuthScheme, "bearer")
	}
	if r.Credential.FromFile != "~/.netrc" {
		t.Errorf("Credential.FromFile = %q, want %q", r.Credential.FromFile, "~/.netrc")
	}
	if r.Credential.FileFormat != "netrc" {
		t.Errorf("Credential.FileFormat = %q, want %q", r.Credential.FileFormat, "netrc")
	}
}

// ADR 0045 defaults a missing auth-scheme to "bearer", not to an empty string
// that later code would have to special-case.
func TestParse_AuthSchemeAbsentDefaultsToBearer(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if routes[0].AuthScheme != "bearer" {
		t.Errorf("AuthScheme = %q, want %q", routes[0].AuthScheme, "bearer")
	}
}

// The only valid schemes are "bearer", "basic", and "header:<Name>".
func TestParse_AuthSchemeUnknownValueIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
auth-scheme = "digest"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for unknown auth-scheme, got nil")
	}
	if !strings.Contains(err.Error(), "digest") {
		t.Errorf("expected error to name the unrecognized scheme, got: %v", err)
	}
}

func TestParse_AuthSchemeValidValuesAccepted(t *testing.T) {
	for _, scheme := range []string{"basic", "header:X-Api-Key"} {
		t.Run(scheme, func(t *testing.T) {
			doc := `
[[routes]]
match-host = "artifactory.example.com"
auth-scheme = "` + scheme + `"
credential = { netrc = "~/.netrc" }
`
			routes, err := parse([]byte(doc))
			if err != nil {
				t.Fatalf("unexpected error for auth-scheme %q: %v", scheme, err)
			}
			if routes[0].AuthScheme != scheme {
				t.Errorf("AuthScheme = %q, want %q", routes[0].AuthScheme, scheme)
			}
		})
	}
}

func TestParse_AuthSchemeHeaderWithEmptyNameIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
auth-scheme = "header:"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for header: with an empty name, got nil")
	}
}

// A header name that is not valid under RFC 7230 has to fail at Parse:
// accepting it would pass validation only to 502 every proxied request once
// Go's http layer rejects the name at request time.
func TestParse_AuthSchemeHeaderWithInvalidNameIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
auth-scheme = "header:X-Evil\r\nX-Injected: yes"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for a header: auth-scheme with an invalid header name, got nil")
	}
	if !strings.Contains(err.Error(), "artifactory.example.com") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
}

// Omitting allow entirely stays valid for back-compat (ADR 0047).
func TestParse_AllowAbsentIsNil(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if routes[0].Allow != nil {
		t.Errorf("Allow = %v, want nil", routes[0].Allow)
	}
}

// The optional allow array (ADR 0047, issue #3258) decodes unchanged, in file
// order. The fixture is a plain host-rooted route, the only shape a routes
// file has since ADR 0047 (issue #3261).
func TestParse_AllowValidPatternsAreParsed(t *testing.T) {
	for _, tc := range []struct {
		name string
		toml string
		want []string
	}{
		{"single entry", `allow = ["/dl"]`, []string{"/dl"}},
		{"multiple entries", `allow = ["/dl", "/api/v2"]`, []string{"/dl", "/api/v2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := `
[[routes]]
match-host = "artifactory.example.com"
` + tc.toml + `
credential = { netrc = "~/.netrc" }
`
			routes, err := parse([]byte(doc))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(routes[0].Allow, tc.want) {
				t.Errorf("Allow = %v, want %v", routes[0].Allow, tc.want)
			}
		})
	}
}

// An allow pattern must already be in the canonical subtree-root form that
// validateAllowPatterns defines.

func TestParse_AllowInvalidPatternIsError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pattern string
		reason  string
	}{
		{"no leading slash", "dl", ""},
		{"trailing slash", "/dl/", ""},
		{"traversal segment", "/dl/../etc", ""},
		{"doubled slash", "//dl", ""},
		{"root pattern", "/", ""},
		{"query string", "/dl?x", `must not contain "?" or "#"`},
		{"fragment", "/dl#x", `must not contain "?" or "#"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := `
[[routes]]
match-host = "artifactory.example.com"
allow = ["` + tc.pattern + `"]
credential = { netrc = "~/.netrc" }
`
			_, err := parse([]byte(doc))
			if err == nil {
				t.Fatalf("expected error for allow pattern %q, got nil", tc.pattern)
			}
			if !strings.Contains(err.Error(), "artifactory.example.com") {
				t.Errorf("expected error to name the route, got: %v", err)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("%q", tc.pattern)) {
				t.Errorf("expected error to name the offending pattern %q, got: %v", tc.pattern, err)
			}
			if !strings.Contains(err.Error(), tc.reason) {
				t.Errorf("expected error to give the reason %q, got: %v", tc.reason, err)
			}
		})
	}
}

// syntheticPathDoc is a host-rooted route whose [routes.ecosystems.synthetic]
// block declares pathLine verbatim, so each case chooses its own TOML string
// flavour: a literal (single-quoted) string lets a backslash reach parse
// unescaped rather than being consumed as a TOML basic-string escape.
func syntheticPathDoc(pathLine string) string {
	return `
[[routes]]
match-host = "repo.example.com"
credential = { netrc = "~/.netrc" }

[routes.ecosystems.synthetic]
` + pathLine + `
`
}

// A [routes.ecosystems.<name>] block's path key (ADR 0048, issue #3405) is
// stored with every trailing slash stripped, mirroring upstream-origin's own
// normalization. TrimSuffix would leave "/foo/" from "/foo//", which renders a
// double-slash URL strict registries 404 on.
func TestParse_BlockPathValidIsNormalized(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		want string
	}{
		{"no trailing slash", "/mirror", "/mirror"},
		{"trailing slash", "/mirror/", "/mirror"},
		{"trailing double slash", "/foo//", "/foo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes, err := parse([]byte(syntheticPathDoc(`path = "` + tc.path + `"`)))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := routes[0].Ecosystems.Path("synthetic"); got != tc.want {
				t.Errorf("Ecosystems.Path(synthetic) = %q, want %q (all trailing slashes stripped)", got, tc.want)
			}
		})
	}
}

// The [routes.ecosystems.<name>] block is optional.
func TestParse_BlockPathAbsentIsEmpty(t *testing.T) {
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { netrc = "~/.netrc" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := routes[0].Ecosystems.Path("synthetic"); got != "" {
		t.Errorf("Ecosystems.Path(synthetic) = %q, want empty (omitted)", got)
	}
}

// Every refusal below is the shared validateDeclaredPath ban, so it holds for
// any Strategy's path key. The rejected shapes are:
//   - a leading slash is required;
//   - whitespace (any Unicode space) and control characters, and "$", "`"
//     and "\" which flow into shell-sourced exports and init-script string
//     literals downstream;
//   - any rune unicode.IsPrint refuses (Cf, private use, unassigned), whose Go
//     %q escape can be a \U form that a Groovy literal rejects;
//   - "?" and "#", which would cut a URL short (issue #3321);
//   - "," and "|", which Go reads as GOPROXY list separators (issue #6310);
//   - ".", ".." and an interior doubled slash, which the path.Clean-based
//     consumers downstream can never produce or match;
//   - the whole host ("/" or "//"): path only adds a subtree on top of an
//     already-resolved host-rooted route, and TrimRight strips every trailing
//     slash, so "//" collapses to "" and hits the same check.
func TestParse_BlockPathInvalidIsError(t *testing.T) {
	const host = "repo.example.com"
	const wholeHost = "whole host"
	const urlDelimiter = `must not contain "?" or "#"`
	const whitespace = "must not contain whitespace"
	const control = "must not contain a control character"
	const nonPrintable = "must not contain a non-printable character"
	const listSeparator = `must not contain "," or "|"`
	for _, tc := range []struct {
		name     string
		pathLine string
		want     string
	}{
		{"missing leading slash", `path = "mirror"`, host},
		{"leading whitespace", `path = " /mirror"`, host},
		{"trailing whitespace", `path = "/mirror "`, host},
		{"interior whitespace", `path = "/mir ror"`, host},
		{"interior vertical tab", `path = "/mir\u000bror"`, whitespace},
		{"interior form feed", `path = "/mir\u000cror"`, whitespace},
		{"interior NBSP", `path = "/mir\u00a0ror"`, whitespace},
		{"interior NEL", `path = "/mir\u0085ror"`, whitespace},
		{"interior line separator", `path = "/mir\u2028ror"`, whitespace},
		{"interior SOH", `path = "/mir\u0001ror"`, control},
		{"interior unit separator", `path = "/mir\u001fror"`, control},
		{"interior DEL", `path = "/mir\u007fror"`, control},
		{"interior astral format char", `path = "/mir\U000E0001ror"`, nonPrintable},
		{"interior zero-width space", `path = "/mir\u200bror"`, nonPrintable},
		{"interior astral private use", `path = "/mir\U000F0000ror"`, nonPrintable},
		{"dot-dot segment", `path = "/mirror/../etc"`, host},
		{"dot segment", `path = "/mirror/./release"`, host},
		{"empty segment", `path = "/mirror//release"`, host},
		{"dollar sign", `path = "/mirror/$HOME"`, host},
		{"backtick", "path = \"/mirror/`whoami`\"", host},
		{"backslash", `path = '/mirror/\release'`, host},
		{"bare root", `path = "/"`, wholeHost},
		{"double slash whole host", `path = "//"`, wholeHost},
		{"query", `path = "/mirror/?x"`, urlDelimiter},
		{"fragment", `path = "/mirror/#x"`, urlDelimiter},
		{"comma", `path = "/go,direct"`, listSeparator},
		{"pipe", `path = "/go|direct"`, listSeparator},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse([]byte(syntheticPathDoc(tc.pathLine)))
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.pathLine)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expected error to contain %q, got: %v", tc.want, err)
			}
			if !strings.Contains(err.Error(), "ecosystems.synthetic.path") {
				t.Errorf("expected error to name the offending field, got: %v", err)
			}
		})
	}
}

// npmrcFileResolver keys its lookup on the route's match host, not
// UpstreamURL, since npmrc has no analogous upstream-URL concept
// (credresolver/resolver.go).
func TestParse_NpmrcSourceMapsToCredresolverConfig(t *testing.T) {
	const doc = `
[[routes]]
match-host = "registry.example.test"
credential = { npmrc = "/run/secrets/registry-npmrc" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cred := routes[0].Credential
	if cred.FromFile != "/run/secrets/registry-npmrc" {
		t.Errorf("Credential.FromFile = %q, want %q", cred.FromFile, "/run/secrets/registry-npmrc")
	}
	if cred.FileFormat != "npmrc" {
		t.Errorf("Credential.FileFormat = %q, want %q", cred.FileFormat, "npmrc")
	}
	if cred.MatchHost != "registry.example.test" {
		t.Errorf("Credential.MatchHost = %q, want %q", cred.MatchHost, "registry.example.test")
	}
}

// ADR 0045 shapes the gradle-properties source as a path plus a required "key"
// companion, which lands in Credential.PropertyKey.
func TestParse_GradlePropertiesWithKeySourceMapsToCredresolverConfig(t *testing.T) {
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { gradle-properties = "/run/secrets/registry.properties", key = "tokenKey" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cred := routes[0].Credential
	if cred.FromFile != "/run/secrets/registry.properties" {
		t.Errorf("Credential.FromFile = %q, want %q", cred.FromFile, "/run/secrets/registry.properties")
	}
	if cred.FileFormat != "gradle-properties" {
		t.Errorf("Credential.FileFormat = %q, want %q", cred.FileFormat, "gradle-properties")
	}
	if cred.PropertyKey != "tokenKey" {
		t.Errorf("Credential.PropertyKey = %q, want %q", cred.PropertyKey, "tokenKey")
	}
}

// Mirrors cargo-credentials' registry-name requirement (ADR 0045).
func TestParse_GradlePropertiesWithoutKeyIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { gradle-properties = "/run/secrets/registry.properties" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for gradle-properties without key, got nil")
	}
	if !strings.Contains(err.Error(), "gradle-properties") || !strings.Contains(err.Error(), "key") {
		t.Errorf("expected error to name both TOML keys, got: %v", err)
	}
}

// "key" is documented as gradle-properties' companion only, mirroring
// registry-name's cargo-credentials-only rule.
func TestParse_KeyWithoutGradlePropertiesIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { env = "SOME_ENV", key = "tokenKey" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for key without gradle-properties, got nil")
	}
	if !strings.Contains(err.Error(), "key") {
		t.Errorf("expected error to name the offending key, got: %v", err)
	}
}

// The match host rides along as Credential.MatchHost because execResolver
// names the route in a failed command's error, not to select behavior.
func TestParse_ExecSourceMapsToCredresolverConfig(t *testing.T) {
	const doc = `
[[routes]]
match-host = "vault.example.com"
credential = { exec = ["op", "read", "op://vault/item"] }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cred := routes[0].Credential
	want := []string{"op", "read", "op://vault/item"}
	if !reflect.DeepEqual(cred.ExecArgv, want) {
		t.Errorf("Credential.ExecArgv = %v, want %v", cred.ExecArgv, want)
	}
	if cred.MatchHost != "vault.example.com" {
		t.Errorf("Credential.MatchHost = %q, want %q", cred.MatchHost, "vault.example.com")
	}
}

// An empty argv would reach exec.Command with no program name at all.
func TestParse_ExecEmptyArrayIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "vault.example.com"
credential = { exec = [] }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for an empty exec argv, got nil")
	}
	if !strings.Contains(err.Error(), "exec") {
		t.Errorf("expected error to name the offending key, got: %v", err)
	}
}

// A non-string element must be rejected, not silently coerced.
func TestParse_ExecArrayWithNonStringElementIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "vault.example.com"
credential = { exec = ["op", 5] }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for an exec argv with a non-string element, got nil")
	}
	if !strings.Contains(err.Error(), "exec") {
		t.Errorf("expected error to name the offending key, got: %v", err)
	}
}

// parseExecArgv's v.([]any) type assertion is what rejects a TOML string here.
func TestParse_ExecValueNotArrayIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "vault.example.com"
credential = { exec = "op read" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for an exec value that is not an array, got nil")
	}
	const want = `credential key "exec" must be an array of strings`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("expected error to contain %q, got: %v", want, err)
	}
}

// An empty argv[0] would reach exec.Command as an empty program name and fail
// with a bare OS error that never names the offending route.
func TestParse_ExecArgv0EmptyIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "vault.example.com"
credential = { exec = ["", "x"] }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for an exec argv with an empty argv[0], got nil")
	}
	if !strings.Contains(err.Error(), "vault.example.com") {
		t.Errorf("expected error to name the route by its match-host, got: %v", err)
	}
	if !strings.Contains(err.Error(), "empty argv[0]") {
		t.Errorf("expected error to mention the empty argv[0], got: %v", err)
	}
}

// Decoding into map[string]any means go-toml no longer rejects this shape at
// decode time, so Parse has to.
func TestParse_NonExecSourceWithNonStringValueIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { env = ["not", "a", "string"] }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for a non-exec credential key with a non-string value, got nil")
	}
	if !strings.Contains(err.Error(), "env") {
		t.Errorf("expected error to name the offending key, got: %v", err)
	}
}

// parseCredential sets MatchHost for every source, not only exec and npmrc:
// harmless for the sources that ignore it, and one unconditional assignment is
// simpler to reason about than one gated per source.
func TestParse_ExistingSourcesAlsoSetMatchHost(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if routes[0].Credential.MatchHost != "artifactory.example.com" {
		t.Errorf("Credential.MatchHost = %q, want %q", routes[0].Credential.MatchHost, "artifactory.example.com")
	}
}

// Silently dropping a typo'd top-level key would mean the operator's intended
// config never took effect.
func TestParse_UnknownTopLevelKeyIsError(t *testing.T) {
	const doc = `
enforce-allowlist-globally = true

[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for unknown top-level key, got nil")
	}
}

func TestParse_UnknownRouteLevelKeyIsError(t *testing.T) {
	const doc = `
[[routes]]
match-hosts = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for unknown route-level key, got nil")
	}
}

// The five keys ADR 0047 and ADR 0048 retired decode as no field at all, so a
// Consumer's stale routes file must still fail as an unknown key, not be
// silently ignored. Expires at 0.43.0, six minors after this deletion ships
// in 0.37.0 (ADR 0077).
func TestParse_RetiredRouteKeyIsUnknownKey(t *testing.T) {
	for _, key := range []string{"upstream-base-url", "enforce-allowlist", "cargo-registries", "gradle-path", "go-path"} {
		t.Run(key, func(t *testing.T) {
			doc := "[[routes]]\nmatch-host = \"host.example.com\"\n" + key + " = \"x\"\n"
			_, err := parse([]byte(doc))
			if err == nil || !strings.Contains(err.Error(), "missing in the target struct") {
				t.Fatalf("expected unknown-key error for retired key %q, got %v", key, err)
			}
		})
	}
}

// An empty routes file is indistinguishable from a typo, such as a stray
// top-level table name, and silently disabling the registry proxy that way
// would surprise the operator.
func TestParse_ZeroRoutesIsError(t *testing.T) {
	_, err := parse([]byte(""))
	if err == nil {
		t.Fatal("expected error for a routes file with no routes, got nil")
	}
}

// The error names the route by its 1-based position because match-host, the
// field routes are otherwise identified by, is what is missing.
func TestParse_EmptyMatchHostIsErrorNamingRouteByIndex(t *testing.T) {
	const doc = `
[[routes]]
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for a route with no match-host, got nil")
	}
	if !strings.Contains(err.Error(), "route 1") {
		t.Errorf("expected error to name the route by 1-based index (\"route 1\"), got: %v", err)
	}
}

// A padded match-host parses clean but can never be a real registry hostname,
// so accepting it would corrupt the route's derived path prefix.
func TestParse_MatchHostWithWhitespaceIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = " h.example "
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for a match-host with leading/trailing whitespace, got nil")
	}
	if !strings.Contains(err.Error(), "h.example") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
}

// registrypathset.ApplyToRoute looks up each route's path set by its
// match-host, so a second route for that host enforces the same path set under
// another prefix with a competing credential. Both routes would stay live, so
// the parser refuses to pick one and leaves the file's author to resolve which
// credential serves that host.
func TestParse_DuplicateMatchHostIsErrorNamingHost(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }

[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for duplicate match-host, got nil")
	}
	if !strings.Contains(err.Error(), "artifactory.example.com") {
		t.Errorf("expected error to name the duplicated host, got: %v", err)
	}
}

// registryvocab.HostKey lowercases and strips the port, so "H.Example",
// "h.example:443" and "h.example" all fold to the one key ApplyToRoute looks up
// a path set by: the same credential ambiguity as an exact duplicate, which a
// raw-string check here would miss.
func TestParse_DuplicateMatchHostAfterNormalizationIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "H.Example"
credential = { netrc = "~/.netrc" }

[[routes]]
match-host = "h.example:443"
credential = { netrc = "~/.netrc" }

[[routes]]
match-host = "h.example"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for match-hosts that collapse to the same host after normalization, got nil")
	}
	if !strings.Contains(err.Error(), "h.example") {
		t.Errorf("expected error to name the duplicated host, got: %v", err)
	}
}

// HostKey strips the brackets and port, so "[::1]" and "[::1]:443" are one
// host to route-to-registry matching and must collide here too.
func TestParse_DuplicateMatchHostBracketedIPv6WithAndWithoutPortIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "[::1]"
credential = { netrc = "~/.netrc" }

[[routes]]
match-host = "[::1]:443"
credential = { netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for match-hosts that collapse to the same bracketed IPv6 host, got nil")
	}
}

// An operator who wrote credential = {} meant to configure something, unlike
// TestParse_CredentialKeyAbsentIsUnauthenticated below, where the key is
// missing altogether.
func TestParse_CredentialWithNoSourceIsErrorNamingRoute(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = {}
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for a credential with no source, got nil")
	}
	if !strings.Contains(err.Error(), "artifactory.example.com") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
}

// Omitting the credential key is an unauthenticated pass-through route (ADR
// 0045), distinct from the present-but-empty credential = {} case above, which
// still errors.
func TestParse_CredentialKeyAbsentIsUnauthenticated(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(routes) != 1 {
		t.Fatalf("got %d routes, want 1", len(routes))
	}
	if got := routes[0].Credential; !reflect.DeepEqual(got, credresolver.Config{}) {
		t.Errorf("Credential = %+v, want zero value", got)
	}
}

func TestParse_CredentialWithMultipleSourcesIsErrorNamingThem(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { env = "SOME_ENV", netrc = "~/.netrc" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for a credential naming two sources, got nil")
	}
	if !strings.Contains(err.Error(), "env") || !strings.Contains(err.Error(), "netrc") {
		t.Errorf("expected error to name both offending keys (env, netrc), got: %v", err)
	}
}

// Present-but-empty must not count as "exactly one source": credresolver.Resolve
// on an empty source returns no credential and registryproxy.go then sends the
// request with no auth header at all, turning an operator's typo'd or
// unsubstituted TOML value into a silent unauthenticated pass-through.
func TestParse_CredentialSourceWithEmptyValueIsErrorNamingKey(t *testing.T) {
	for _, doc := range []string{
		`
[[routes]]
match-host = "artifactory.example.com"
credential = { env = "" }
`,
		`
[[routes]]
match-host = "artifactory.example.com"
credential = { file = "" }
`,
		`
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "" }
`,
		`
[[routes]]
match-host = "artifactory.example.com"
credential = { cargo-credentials = "" }
`,
	} {
		t.Run("", func(t *testing.T) {
			_, err := parse([]byte(doc))
			if err == nil {
				t.Fatal("expected error for a credential source with an empty value, got nil")
			}
			if !strings.Contains(err.Error(), "artifactory.example.com") {
				t.Errorf("expected error to name the route, got: %v", err)
			}
		})
	}
}

// Two messages can fire for a wrong registry-name. When it is present but "",
// the generic empty-value check every credential key goes through fires first,
// not the companion-required message that fires only when registry-name is
// absent entirely (TestParse_CargoCredentialsWithoutRegistryNameIsError).
func TestParse_CargoCredentialsRegistryNameEmptyIsGenericEmptyValueError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "registry.example.test"
credential = { cargo-credentials = "/run/secrets/registry-credentials", registry-name = "" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for an empty registry-name, got nil")
	}
	const want = `credential key "registry-name" is empty`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("expected error to contain %q, got: %v", want, err)
	}
}

// Pins the companion-required message's exact text, which fires only when
// registry-name is absent from the table rather than merely empty.
func TestParse_CargoCredentialsWithoutRegistryNameIsCompanionRequiredError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "registry.example.test"
credential = { cargo-credentials = "/run/secrets/registry-credentials" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for cargo-credentials without registry-name, got nil")
	}
	const want = `credential key "cargo-credentials" requires companion key "registry-name"`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("expected error to contain %q, got: %v", want, err)
	}
}

// The accepted set is credentialSourceKeys plus the registry-name and key
// companions.
func TestParse_CredentialUnknownKeyIsErrorNamingRouteAndKey(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { tokenfile = "/run/secrets/tokenfile" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for an unknown credential key, got nil")
	}
	if !strings.Contains(err.Error(), "artifactory.example.com") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
	if !strings.Contains(err.Error(), "tokenfile") {
		t.Errorf("expected error to name the unknown key %q, got: %v", "tokenfile", err)
	}
}

// registry-name is documented as cargo-credentials' companion key only, and
// silently dropping it for other sources would contradict that without telling
// the operator.
func TestParse_RegistryNameWithoutCargoCredentialsIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { env = "SOME_ENV", registry-name = "example-remote" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for registry-name without cargo-credentials, got nil")
	}
	if !strings.Contains(err.Error(), "artifactory.example.com") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
	if !strings.Contains(err.Error(), "registry-name") {
		t.Errorf("expected error to name the offending key, got: %v", err)
	}
}

// Parse phrases this in TOML-key vocabulary rather than credresolver's own
// scalar-env-knob error, since a routes-file operator never sees the scalar
// knobs.
func TestParse_CargoCredentialsWithoutRegistryNameIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "registry.example.test"
credential = { cargo-credentials = "/run/secrets/registry-credentials" }
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for cargo-credentials without registry-name, got nil")
	}
	if !strings.Contains(err.Error(), "registry.example.test") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
	if !strings.Contains(err.Error(), "registry-name") || !strings.Contains(err.Error(), "cargo-credentials") {
		t.Errorf("expected error to name both TOML keys, got: %v", err)
	}
}

// The registry-name companion rides along as Credential.RegistryName rather
// than being rejected as a second source.
func TestParse_CargoCredentialsSourceMapsRegistryNameCompanion(t *testing.T) {
	const doc = `
[[routes]]
match-host = "registry.example.test"
credential = { cargo-credentials = "/run/secrets/registry-credentials", registry-name = "example-remote" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cred := routes[0].Credential
	if cred.FromFile != "/run/secrets/registry-credentials" {
		t.Errorf("Credential.FromFile = %q, want %q", cred.FromFile, "/run/secrets/registry-credentials")
	}
	if cred.FileFormat != "cargo-credentials" {
		t.Errorf("Credential.FileFormat = %q, want %q", cred.FileFormat, "cargo-credentials")
	}
	if cred.RegistryName != "example-remote" {
		t.Errorf("Credential.RegistryName = %q, want %q", cred.RegistryName, "example-remote")
	}
}

// env's value becomes FromEnv with no FileFormat; file's becomes FromFile with
// FileFormat "raw".
func TestParse_EnvAndFileSourcesMapToCredresolverConfig(t *testing.T) {
	for name, doc := range map[string]string{
		"env": `
[[routes]]
match-host = "artifactory.example.com"
credential = { env = "REGISTRY_TOKEN" }
`,
		"file": `
[[routes]]
match-host = "artifactory.example.com"
credential = { file = "/run/secrets/registry-token" }
`,
	} {
		t.Run(name, func(t *testing.T) {
			routes, err := parse([]byte(doc))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			cred := routes[0].Credential
			switch name {
			case "env":
				if cred.FromEnv != "REGISTRY_TOKEN" {
					t.Errorf("Credential.FromEnv = %q, want %q", cred.FromEnv, "REGISTRY_TOKEN")
				}
			case "file":
				if cred.FromFile != "/run/secrets/registry-token" {
					t.Errorf("Credential.FromFile = %q, want %q", cred.FromFile, "/run/secrets/registry-token")
				}
				if cred.FileFormat != "raw" {
					t.Errorf("Credential.FileFormat = %q, want %q", cred.FileFormat, "raw")
				}
			}
		})
	}
}

// The optional upstream-origin key (ADR 0047, issue #3261) is stored with any
// trailing "/" stripped, and a route omitting it stores "".
func TestParse_UpstreamOriginAccepted(t *testing.T) {
	for _, tc := range []struct {
		name string
		toml string
		want string
	}{
		{"absent", "", ""},
		{"explicit port", `upstream-origin = "https://artifactory.example.com:8443"`, "https://artifactory.example.com:8443"},
		{"http scheme", `upstream-origin = "http://artifactory.example.com"`, "http://artifactory.example.com"},
		{"trailing slash", `upstream-origin = "https://artifactory.example.com/"`, "https://artifactory.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := `
[[routes]]
match-host = "artifactory.example.com"
` + tc.toml + `
credential = { netrc = "~/.netrc" }
`
			routes, err := parse([]byte(doc))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if routes[0].UpstreamOrigin != tc.want {
				t.Errorf("UpstreamOrigin = %q, want %q", routes[0].UpstreamOrigin, tc.want)
			}
		})
	}
}

// upstream-origin is an origin, not a URL: a path, query, fragment, userinfo,
// a relative or non-http(s) URL, and an empty host are all rejected.
func TestParse_UpstreamOriginInvalidIsError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
	}{
		{"path", "https://artifactory.example.com/artifactory"},
		{"root path", "https://artifactory.example.com//"},
		{"query", "https://artifactory.example.com?a=b"},
		{"fragment", "https://artifactory.example.com#frag"},
		{"userinfo", "https://user:pw@artifactory.example.com"},
		{"relative", "artifactory.example.com"},
		{"non-http scheme", "ftp://artifactory.example.com"},
		{"empty host", "https://"},
		{"port-only host", "http://:8080"},
		{"empty query", "https://artifactory.example.com?"},
		{"empty fragment", "https://artifactory.example.com#"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := `
[[routes]]
match-host = "artifactory.example.com"
upstream-origin = "` + tc.origin + `"
credential = { netrc = "~/.netrc" }
`
			_, err := parse([]byte(doc))
			if err == nil {
				t.Fatalf("expected error for upstream-origin %q, got nil", tc.origin)
			}
			if !strings.Contains(err.Error(), "artifactory.example.com") {
				t.Errorf("expected error to name the route, got: %v", err)
			}
			if !strings.Contains(err.Error(), "upstream-origin") {
				t.Errorf("expected error to name the key, got: %v", err)
			}
		})
	}
}

func TestParse_UpstreamOriginWithUserinfoDoesNotEcho(t *testing.T) {
	for _, origin := range []string{
		"https://user:s3cr3t@artifactory.example.com",
		"http://user:s3cr3t@:8080",
		"https://user:s3cr3t@",
		"user:s3cr3t@artifactory.example.com",
	} {
		t.Run(origin, func(t *testing.T) {
			doc := `
[[routes]]
match-host = "artifactory.example.com"
upstream-origin = "` + origin + `"
credential = { netrc = "~/.netrc" }
`
			_, err := parse([]byte(doc))
			if err == nil {
				t.Fatal("expected error for upstream-origin with userinfo, got nil")
			}
			if strings.Contains(err.Error(), "s3cr3t") {
				t.Errorf("error must not echo userinfo, got: %v", err)
			}
		})
	}
}

// Every route is host-rooted (ADR 0047, issue #3261), so allow and a
// [routes.ecosystems.<name>] block coexist freely with a minimal route of
// match-host plus a credential.
func TestParse_MinimalHostRootedRouteParses(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
allow = ["/dl"]

[routes.ecosystems.synthetic]
path = "/mirror"
mirror-path = "/other"
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(routes) != 1 {
		t.Fatalf("got %d routes, want 1", len(routes))
	}
	r := routes[0]
	if !reflect.DeepEqual(r.Allow, []string{"/dl"}) {
		t.Errorf("Allow = %v, want [/dl]", r.Allow)
	}
	if got := r.Ecosystems.Path("synthetic"); got != "/mirror" {
		t.Errorf("Ecosystems.Path(synthetic) = %q, want /mirror", got)
	}
	if want := "https://artifactory.example.com"; r.Credential.UpstreamURL != want {
		t.Errorf("Credential.UpstreamURL = %q, want %q", r.Credential.UpstreamURL, want)
	}
}

// A declared upstream-origin, not the "https://" + match-host stand-in, is
// what the credential carries as UpstreamURL: the netrc source keys its
// machine-name match on that value.
func TestParse_UpstreamOriginFeedsCredentialUpstreamURL(t *testing.T) {
	const doc = `
[[routes]]
match-host = "artifactory.example.com"
upstream-origin = "http://artifactory.example.com:8081"
credential = { netrc = "~/.netrc" }
`
	routes, err := parse([]byte(doc))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := "http://artifactory.example.com:8081"; routes[0].Credential.UpstreamURL != want {
		t.Errorf("Credential.UpstreamURL = %q, want %q", routes[0].Credential.UpstreamURL, want)
	}
}

// Two call sites share this rule: the retired-scalar-knob stanza the launch
// gate prints, and what "spindrift registry discover" writes. A remedy telling
// an operator what to write can never disagree with the generator that writes
// it for them.
func TestUpstreamOriginFor(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"plain https on the default port", "https://artifactory.example.com", ""},
		{"plain https with a path", "https://artifactory.example.com/artifactory/api/registry/remote", ""},
		{"https on an explicit 443", "https://artifactory.example.com:443", "https://artifactory.example.com:443"},
		{"http scheme", "http://registry.internal", "http://registry.internal"},
		{"http on an explicit 80", "http://registry.internal:80", "http://registry.internal:80"},
		{"explicit non-default port", "https://artifactory.example.com:8443", "https://artifactory.example.com:8443"},
		{"port and path", "https://artifactory.example.com:8443/artifactory", "https://artifactory.example.com:8443"},
		{"http scheme and path", "http://registry.internal/repo", "http://registry.internal"},
		{"userinfo on a non-default port", "https://user:s3cr3t@artifactory.example.com:8443/repo", "https://artifactory.example.com:8443"},
		{"userinfo on plain https", "https://user:s3cr3t@artifactory.example.com", ""},
		{"empty", "", ""},
		{"unparseable", "https://exa mple.com:8443", ""},
		{"hostless scheme-less userinfo", "user:s3cr3t@artifactory.example.com", ""},
		{"relative path only", "/artifactory", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := registryroutes.UpstreamOriginFor(tc.raw)
			if got != tc.want {
				t.Fatalf("UpstreamOriginFor(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			if strings.Contains(got, "s3cr3t") || strings.Contains(got, "@") {
				t.Errorf("UpstreamOriginFor(%q) = %q, must never echo userinfo", tc.raw, got)
			}
			if got != "" {
				if err := registryroutes.ValidateUpstreamOrigin(got); err != nil {
					t.Errorf("UpstreamOriginFor(%q) = %q, which the key's own validator rejects: %v", tc.raw, got, err)
				}
			}
		})
	}
}

// The synthetic Strategy's RouteDeclaration hook accepts only mirror-path, so any
// other key in its block is refused, naming the route and the key.
func TestParse_EcosystemsKeyTheHookRejectsIsError(t *testing.T) {
	_, err := parse([]byte(syntheticPathDoc(`widget = ["gizmo"]`)))
	if err == nil {
		t.Fatal("expected error for a key the row's hook rejects, got nil")
	}
	if !strings.Contains(err.Error(), "repo.example.com") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
	if !strings.Contains(err.Error(), "ecosystems.synthetic.widget") {
		t.Errorf("expected error to name the offending key, got: %v", err)
	}
}

// An ecosystem is unknown when it has no Strategy among those Parse was given.
func TestParse_EcosystemsUnknownEcosystemNameIsError(t *testing.T) {
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { netrc = "~/.netrc" }

[routes.ecosystems.unlisted]
path = "/mirror"
`
	_, err := parse([]byte(doc))
	if err == nil {
		t.Fatal("expected error for an unknown ecosystem name, got nil")
	}
	if !strings.Contains(err.Error(), "repo.example.com") {
		t.Errorf("expected error to name the route, got: %v", err)
	}
	if !strings.Contains(err.Error(), `[routes.ecosystems."unlisted"]`) {
		t.Errorf("expected error to name the unknown ecosystem, got: %v", err)
	}
}

func TestParse_EcosystemsPathNotStringIsError(t *testing.T) {
	_, err := parse([]byte(syntheticPathDoc(`path = 5`)))
	if err == nil {
		t.Fatal("expected error for a non-string path, got nil")
	}
	if !strings.Contains(err.Error(), "ecosystems.synthetic.path") {
		t.Errorf("expected error to name the block spelling, got: %v", err)
	}
}

// A fake Strategy tests the hook contract without depending on any shipped
// ecosystem's rules.
func TestParseRoutes_FakeRowRouteDeclarationHookSeesBlockKey(t *testing.T) {
	var gotKey string
	var gotValue any
	row := ecosystem.Strategy{
		Name: "fake",
		RouteDeclaration: func(key string, value any) error {
			gotKey, gotValue = key, value
			return nil
		},
	}
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { netrc = "~/.netrc" }

[routes.ecosystems.fake]
widget = "gizmo"
`
	routes, err := registryroutes.Parse([]byte(doc), []ecosystem.Strategy{row})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotKey != "widget" || gotValue != "gizmo" {
		t.Errorf("hook received (%q, %v), want (\"widget\", \"gizmo\")", gotKey, gotValue)
	}
	want := registryvocab.RouteEcosystems{"fake": registryvocab.RouteDeclaration{"widget": "gizmo"}}
	if !reflect.DeepEqual(routes[0].Ecosystems, want) {
		t.Errorf("Ecosystems = %#v, want %#v", routes[0].Ecosystems, want)
	}
}

// A nil RouteDeclaration hook means "this Strategy's block accepts no key beyond
// path".
func TestParseRoutes_FakeRowNilHookRejectsNonPathKey(t *testing.T) {
	row := ecosystem.Strategy{Name: "fake"}
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { netrc = "~/.netrc" }

[routes.ecosystems.fake]
widget = "gizmo"
`
	_, err := registryroutes.Parse([]byte(doc), []ecosystem.Strategy{row})
	if err == nil {
		t.Fatal("expected error for a key a nil-hook row doesn't accept, got nil")
	}
	if !strings.Contains(err.Error(), "widget") {
		t.Errorf("expected error to name the offending key, got: %v", err)
	}
}

// A hook error is a predicate per RouteDeclarationValidator's contract, so
// the caller must prefix it with "<route>: ecosystems.<name>.<key> ", the
// block's own spelling followed by a single space.
func TestParseRoutes_FakeRowHookErrorIsSpaceJoinedToBlockSpelling(t *testing.T) {
	row := ecosystem.Strategy{
		Name: "fake",
		RouteDeclaration: func(key string, value any) error {
			return errors.New("boom")
		},
	}
	const doc = `
[[routes]]
match-host = "repo.example.com"
credential = { netrc = "~/.netrc" }

[routes.ecosystems.fake]
widget = "gizmo"
`
	_, err := registryroutes.Parse([]byte(doc), []ecosystem.Strategy{row})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "ecosystems.fake.widget boom") {
		t.Errorf("expected the block spelling, a space, then the hook's predicate, got: %v", err)
	}
}

// An empty block, and an empty list under a block, are both blocks the
// operator wrote, so each is preserved exactly as declared rather than
// collapsing to "declared nothing". A Strategy accepting every key stands in for a
// real one so the list shape is not at the mercy of any Strategy's own rules.
func TestParse_EcosystemsEmptyDeclarationShapes(t *testing.T) {
	row := ecosystem.Strategy{
		Name:             "fake",
		RouteDeclaration: func(string, any) error { return nil },
	}
	for _, tc := range []struct {
		name  string
		block string
		want  registryvocab.RouteDeclaration
	}{
		{"block with an empty list keeps the key", "widgets = []", registryvocab.RouteDeclaration{"widgets": []any{}}},
		{"empty block keeps the ecosystem", "", registryvocab.RouteDeclaration{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := `
[[routes]]
match-host = "repo.example.com"
credential = { netrc = "~/.netrc" }

[routes.ecosystems.fake]
` + tc.block + "\n"
			routes, err := registryroutes.Parse([]byte(doc), []ecosystem.Strategy{row})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			want := registryvocab.RouteEcosystems{"fake": tc.want}
			if !reflect.DeepEqual(routes[0].Ecosystems, want) {
				t.Errorf("Ecosystems = %#v, want %#v", routes[0].Ecosystems, want)
			}
		})
	}
}

// kindMissingCompanionFixtures supplies, for each kind with a CompanionKey,
// a credential inline table naming the source but omitting its companion.
var kindMissingCompanionFixtures = map[string]string{
	"cargo-credentials": `cargo-credentials = "~/creds/registry.toml"`,
	"gradle-properties": `gradle-properties = "/home/build/creds.properties"`,
}

// Issue #3407's acceptance criterion 2, second half: generalizes
// TestParse_GradlePropertiesWithoutKeyIsError across credresolver.Kinds(), so
// a future companion-bearing kind is covered without a new hand-written test.
func TestParse_MissingCompanionKeyIsErrorForEveryKind(t *testing.T) {
	for _, kind := range credresolver.Kinds() {
		if kind.CompanionKey == "" {
			continue
		}
		kind := kind
		t.Run(kind.SourceKey, func(t *testing.T) {
			credTOML, ok := kindMissingCompanionFixtures[kind.SourceKey]
			if !ok {
				t.Fatalf("no missing-companion fixture for kind %q -- add one alongside the new kind", kind.SourceKey)
			}
			doc := fmt.Sprintf(`
[[routes]]
match-host = "repo.example.com"
credential = { %s }
`, credTOML)
			_, err := parse([]byte(doc))
			if err == nil {
				t.Fatalf("expected error for %s without %s, got nil", kind.SourceKey, kind.CompanionKey)
			}
			msg := err.Error()
			if !strings.Contains(msg, `route "repo.example.com"`) {
				t.Errorf("expected error to name the route, got: %v", err)
			}
			if !strings.Contains(msg, kind.CompanionKey) {
				t.Errorf("expected error to name companion key %q, got: %v", kind.CompanionKey, err)
			}
		})
	}
}

// ProxyRoute must never carry the credential: a routes-file credential is a
// resolver config, and only the caller's resolved secret reaches the proxy.
func TestRoute_ProxyRoute_CarriesRoutesFileFieldsOnly(t *testing.T) {
	r := registryroutes.Route{
		MatchHost:      "host.example.com",
		AuthScheme:     "Bearer",
		UpstreamOrigin: "https://origin.example.com",
		Credential:     credresolver.Config{FromEnv: "REGISTRY_TOKEN"},
		Ecosystems:     registryvocab.RouteEcosystems{"synthetic": registryvocab.RouteDeclaration{"path": "/x"}},
		Allow:          []string{"/extra"},
	}
	want := registryproxy.Route{
		MatchHost:      "host.example.com",
		AuthScheme:     "Bearer",
		UpstreamOrigin: "https://origin.example.com",
		Ecosystems:     r.Ecosystems,
		Allow:          []string{"/extra"},
	}
	if got := r.ProxyRoute(); !reflect.DeepEqual(got, want) {
		t.Errorf("ProxyRoute() = %+v, want %+v (Upstream, Prefix, EnforcedPaths, EnforcedSubtrees and Credential left for later)", got, want)
	}
}

func parseFile(data string) (registryroutes.File, error) {
	return registryroutes.ParseFile([]byte(data), []ecosystem.Strategy{synthetic.Strategy})
}

const bindingRoute = `
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
`

func TestParseFile_Binding(t *testing.T) {
	for name, tc := range map[string]struct {
		prefix string
		want   registryvocab.Binding
	}{
		"absent is config": {"", registryvocab.BindingConfig},
		"config":           {"binding = \"config\"\n", registryvocab.BindingConfig},
		"intercept":        {"binding = \"intercept\"\n", registryvocab.BindingIntercept},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := parseFile(tc.prefix + bindingRoute)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if f.Binding != tc.want {
				t.Errorf("Binding = %q, want %q", f.Binding, tc.want)
			}
			if len(f.Routes) != 1 {
				t.Errorf("len(Routes) = %d, want 1", len(f.Routes))
			}
		})
	}
}

func TestParseFile_BindingUnknownValueListsValid(t *testing.T) {
	for _, v := range []string{"foo", ""} {
		_, err := parseFile(fmt.Sprintf("binding = %q\n", v) + bindingRoute)
		if err == nil {
			t.Fatalf("binding %q: expected error, got nil", v)
		}
		want := fmt.Sprintf(`registryroutes: binding %q is not one of "config", "intercept"`, v)
		if err.Error() != want {
			t.Errorf("binding %q: error = %q, want %q", v, err.Error(), want)
		}
	}
}

// binding is file-wide only: written inside a [[routes]] table (or after the
// first one, where a top-level key scopes to that route) it is an unknown route
// key, not the file's Binding.
func TestParseFile_BindingInsideRouteIsUnknownKey(t *testing.T) {
	for name, doc := range map[string]string{
		"after routes": bindingRoute + "binding = \"intercept\"\n",
		"in route":     "[[routes]]\nmatch-host = \"artifactory.example.com\"\nbinding = \"intercept\"\ncredential = { netrc = \"~/.netrc\" }\n",
	} {
		t.Run(name, func(t *testing.T) {
			f, err := parseFile(doc)
			if err == nil || !strings.Contains(err.Error(), "registryroutes: parsing routes file") {
				t.Fatalf("error = %v, want unknown-key rejection", err)
			}
			if f.Binding != "" {
				t.Errorf("Binding = %q, want unset on error", f.Binding)
			}
		})
	}
}

func TestParse_AcceptsBindingKey(t *testing.T) {
	routes, err := parse([]byte("binding = \"intercept\"\n" + bindingRoute))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(routes) != 1 {
		t.Errorf("len(routes) = %d, want 1", len(routes))
	}
}

const declaredRoute = `
[[routes]]
match-host = "artifactory.example.com"
credential = { netrc = "~/.netrc" }
path-set = "declared"
allow = ["/artifactory/api/foo"]
`

func TestParseFile_PathSetDeclared(t *testing.T) {
	f, err := parseFile("binding = \"intercept\"\n" + declaredRoute)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r := f.Routes[0]
	if !r.DeclaredPathSet {
		t.Error("Route.DeclaredPathSet = false, want true")
	}
	if !r.ProxyRoute().DeclaredPathSet {
		t.Error("ProxyRoute().DeclaredPathSet = false, want true")
	}
}

func TestParseFile_PathSetDerivedIsNotDeclared(t *testing.T) {
	for name, line := range map[string]string{"absent": "", "derived": "path-set = \"derived\"\n"} {
		t.Run(name, func(t *testing.T) {
			f, err := parseFile("binding = \"intercept\"\n[[routes]]\nmatch-host = \"h.example.com\"\n" + line)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if f.Routes[0].DeclaredPathSet || f.Routes[0].ProxyRoute().DeclaredPathSet {
				t.Error("route marked declared, want not")
			}
		})
	}
}

func TestParseFile_PathSetDeclaredRejections(t *testing.T) {
	for name, tc := range map[string]struct {
		data string
		want []string
	}{
		"absent binding": {declaredRoute, []string{`route "artifactory.example.com"`, "Intercept Binding", `binding = "intercept"`}},
		"config binding": {"binding = \"config\"\n" + declaredRoute, []string{`route "artifactory.example.com"`, "Intercept Binding", `binding = "intercept"`}},
		"no allow": {"binding = \"intercept\"\n[[routes]]\nmatch-host = \"h.example.com\"\npath-set = \"declared\"\n",
			[]string{`route "h.example.com"`, "at least one path prefix in allow"}},
		"empty allow": {"binding = \"intercept\"\n[[routes]]\nmatch-host = \"h.example.com\"\npath-set = \"declared\"\nallow = []\n",
			[]string{"at least one path prefix in allow"}},
		"ecosystem block": {"binding = \"intercept\"\n" + declaredRoute + "[routes.ecosystems.synthetic]\npath = \"/mirror\"\n",
			[]string{`route "artifactory.example.com"`, `[routes.ecosystems.`, "Declared-path"}},
		"unknown value": {"binding = \"intercept\"\n[[routes]]\nmatch-host = \"h.example.com\"\npath-set = \"bogus\"\n",
			[]string{`route "h.example.com"`, `"bogus"`, `"derived"`, `"declared"`}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseFile(tc.data)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}
