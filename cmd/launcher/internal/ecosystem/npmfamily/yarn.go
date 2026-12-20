package npmfamily

import (
	"encoding/json"
	"regexp"
	"strings"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/ecosystemkit"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/runtimetrust"
)

// nameYarn and yarnBindingEnvVar are consts because Yarn's EnvExports cannot
// read Yarn.Name or Yarn.BindingEnvVar without a package initialization
// cycle. Sharing the const keeps BindingEnvVar and the exported var one name.
const (
	nameYarn                   = "yarn"
	yarnBindingEnvVar          = "YARN_NPM_REGISTRY_SERVER"
	yarnUnsafeHTTPWhitelistVar = "YARN_UNSAFE_HTTP_WHITELIST"
	yarnLoopbackHost           = "127.0.0.1"
)

// Yarn is the yarn Strategy, which the Bundle registers.
var Yarn = ecosystem.Strategy{
	Name:               nameYarn,
	Runtime:            runtimetrust.Node,
	CredentialStores:   []string{"netrc", "npmrc", "gradle-properties"},
	LockfileNames:      []string{"yarn.lock"},
	IdentityLockfile:   isYarnV1Lockfile,
	Classification:     "npm/pnpm/yarn",
	InTreeConfigPath:   ".yarnrc.yml",
	EnvExports:         yarnEnvExports,
	BindingEnvVar:      yarnBindingEnvVar,
	ConfigParser:       parseYarnRegistryConfig,
	EnvRefPlaceholders: &ecosystem.EnvRefPlaceholders{ConfigPath: ".npmrc", Refs: npmrcEnvRefs},
}

// yarnEnvExports adds the loopback whitelist to the shared binding. Yarn berry
// refuses every http: request whose hostname is not in unsafeHttpWhitelist
// (default empty, no loopback exemption), and the in-tree rewrite points even
// scoped-only registries at the Forwarder, so any yarn-tagged path needs it.
func yarnEnvExports(port int, _ string, getenv func(string) string, routes []registrymanifest.Route) ([]ecosystem.EnvExport, []string) {
	exports, warnings := npmFamilyBinding(port, routes, yarnBindingEnvVar, nameYarn)
	if len(boundTaggedPaths(routes, nameYarn)) == 0 {
		return exports, warnings
	}
	return append(exports, ecosystem.EnvExport{
		Name:  yarnUnsafeHTTPWhitelistVar,
		Value: withLoopbackHost(getenv(yarnUnsafeHTTPWhitelistVar)),
	}), warnings
}

// withLoopbackHost appends 127.0.0.1 to any existing comma-separated
// whitelist, returning it unchanged when 127.0.0.1 is already an exact entry.
func withLoopbackHost(existing string) string {
	if existing == "" {
		return yarnLoopbackHost
	}
	for _, entry := range strings.Split(existing, ",") {
		if strings.TrimSpace(entry) == yarnLoopbackHost {
			return existing
		}
	}
	return existing + "," + yarnLoopbackHost
}

// parseYarnRegistryConfig takes every "npmRegistryServer: <url>" line,
// top-level default or under npmScopes, marking the latter Scoped. The only
// indentation it tracks is whether a column-0 key opened the npmScopes block.
// That covers the shapes yarn berry emits without a YAML library for one key;
// adding one is an ADR 0048 promotion trigger, not a prohibition.
func parseYarnRegistryConfig(content string) ([]ecosystem.Declaration, bool, error) {
	indexByURL := make(map[string]int)
	var out []ecosystem.Declaration
	sawDeclaration := false
	inScopes := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, ok := splitYAMLKeyValue(trimmed)
		if line[0] != ' ' && line[0] != '\t' {
			// A column-0 key opens or closes the npmScopes block; any other
			// column-0 line (e.g. a "---" document marker) closes it too.
			inScopes = ok && key == "npmScopes"
		}
		if !ok || key != "npmRegistryServer" {
			continue
		}
		sawDeclaration = true
		value = unquoteYAMLScalar(stripYAMLTrailingComment(value))
		host, upstreamBaseURL, ok := ecosystemkit.HTTPAbsoluteURL(value)
		if !ok {
			continue
		}
		out = addNpmFamilyDeclaration(out, indexByURL, ecosystem.Declaration{
			Host:            host,
			UpstreamBaseURL: upstreamBaseURL,
			Scoped:          inScopes,
		})
	}

	// sawDeclaration means npmRegistryServer was set but every value was
	// unusable, distinct from a file that never sets the key at all.
	return out, sawDeclaration, nil
}

// yarnV1Header is the line yarn v1 writes into every lockfile; berry's carries
// a __metadata block instead.
const yarnV1Header = "# yarn lockfile v1"

// isYarnV1Lockfile reports whether content's leading comment block carries
// yarn v1's header.
func isYarnV1Lockfile(content []byte) bool {
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == yarnV1Header {
			return true
		}
		if line != "" && !strings.HasPrefix(line, "#") {
			return false
		}
	}
	return false
}

// npmrcEnvRefs mirrors what yarn 1.x does to .npmrc: npm `ini` 1.3.x parses it,
// then envReplace runs on each top-level string value only. A ref in a section,
// an array, a key, or text `ini` drops as an inline comment is never
// substituted, so exporting it would be noise. Only credential keys (see
// yarnAuthKeys) count: the placeholder only stands in for a credential the
// Registry proxy replaces, and one for e.g. `cache=${XDG_CACHE_HOME}/npm` would
// corrupt that variable Box-wide (issue #7971). Names that aren't shell
// identifiers (`${A?}`, npm's optional form, which yarn classic lacks) can't be
// exported and are skipped.
// Returns names deduped in first-seen order.
func npmrcEnvRefs(content string) []string {
	var names []string
	seen := map[string]bool{}
	inSection := false
	for _, line := range iniLineSplit.Split(content, -1) {
		if line == "" || iniComment.MatchString(line) {
			continue
		}
		if iniSection.MatchString(line) {
			inSection = true
			continue
		}
		key, rawValue, hasValue := strings.Cut(line, "=")
		if inSection || !hasValue || key == "" {
			continue
		}
		decodedKey, ok := iniDecode(key)
		if !ok || !yarnAuthKeys[unscopedKey(decodedKey)] {
			continue
		}
		value, ok := iniDecode(rawValue)
		if !ok {
			continue
		}
		for _, m := range yarnEnvExpr.FindAllStringSubmatch(value, -1) {
			name := m[2]
			// An odd backslash run escapes the reference, so envReplace keeps it literal.
			if len(m[1])%2 == 1 || !posixEnvName.MatchString(name) || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

var (
	yarnEnvExpr  = regexp.MustCompile(`(\\*)\$\{([^}]+)\}`)
	posixEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	iniLineSplit = regexp.MustCompile(`[\r\n]+`)
	iniComment   = regexp.MustCompile(`^\s*[;#]`)
	iniSection   = regexp.MustCompile(`^\[[^\]]*\]$`)

	// yarnAuthKeys are the .npmrc keys yarn 1.x reads as registry credentials.
	yarnAuthKeys = map[string]bool{"_authToken": true, "_auth": true, "_password": true, "username": true}
)

// iniDecode is ini's unsafe() on a key or value: quoted text goes through
// iniQuotedString, anything else through iniUnsafe. ok is false when a quoted
// string is JSON but not a string.
func iniDecode(raw string) (string, bool) {
	if quoted := strings.TrimSpace(raw); isIniQuoted(quoted) {
		return iniQuotedString(quoted)
	}
	return iniUnsafe(raw), true
}

func isIniQuoted(v string) bool {
	return len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0]
}

// iniQuotedString is ini's unsafe() on a quoted value: strip single quotes,
// then JSON-parse, keeping the text when it isn't JSON. ok is false when the
// JSON is not a string, since envReplace skips those.
func iniQuotedString(v string) (string, bool) {
	if v[0] == '\'' {
		v = v[1 : len(v)-1]
	}
	var decoded any
	if json.Unmarshal([]byte(v), &decoded) != nil {
		return v, true
	}
	s, ok := decoded.(string)
	return s, ok
}

// iniUnsafe is ini's unsafe() on an unquoted value: `\\`, `\;` and `\#`
// unescape, any other escape is kept verbatim, and an unescaped `;` or `#`
// ends the value.
func iniUnsafe(v string) string {
	v = strings.TrimSpace(v)
	var b strings.Builder
	esc := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case esc:
			if c != '\\' && c != ';' && c != '#' {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
			esc = false
		case c == ';' || c == '#':
			return strings.TrimSpace(b.String())
		case c == '\\':
			esc = true
		default:
			b.WriteByte(c)
		}
	}
	if esc {
		b.WriteByte('\\')
	}
	return strings.TrimSpace(b.String())
}

// unscopedKey returns key with its registry-scope prefix (everything up to
// the last `:`) dropped. yarn looks keys up exactly, so it does no trimming.
func unscopedKey(key string) string {
	return key[strings.LastIndex(key, ":")+1:]
}
