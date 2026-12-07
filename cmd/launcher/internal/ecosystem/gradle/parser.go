package gradle

import (
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/ecosystemkit"
	"spindrift.dev/launcher/internal/registryvocab"
)

// publicMavenHosts are the public repositories a build names by URL; a
// declaration for one is Public and not counted as a named registry. They
// duplicate hostprofile rows, which this package may not import (ADR 0071); a
// test keeps the two in step.
var publicMavenHosts = []string{
	"repo.maven.apache.org",
	"repo1.maven.org",
	"plugins.gradle.org",
	"maven.google.com",
	"dl.google.com",
}

const (
	kwPublishing = "publishing"
	kwMaven      = "maven"
	kwURL        = "url"
	kwSetURL     = "setUrl"
)

// parseBuildScript is Gradle's ConfigParser for settings.gradle(.kts) and
// build.gradle(.kts). It is a small scanner, not a Groovy or Kotlin grammar:
// inside every `maven { ... }` block it reads the `url`/`setUrl` statements, and
// for Kotlin's `maven("...")` / `maven(url = ...)` shorthand the argument,
// accepting a string literal, optionally wrapped in `uri(...)` or parentheses. A
// `publishing { ... }` block is skipped whole: its repositories are upload
// targets that resolution never fetches and the read-only proxy cannot serve.
// Any other expression (a variable, a property, interpolation, concatenation)
// becomes an Unreadable Declaration rather than a guessed URL, as does a
// literal that is not a routable http(s) URL. It never errors:
// a malformed script must not abort the whole discovery scan.
func parseBuildScript(content string) ([]ecosystem.Declaration, bool, error) {
	src := stripComments(content)
	var out []ecosystem.Declaration
	namedAny := false
	record := func(expr string) {
		decl := declarationFor(expr)
		namedAny = namedAny || !decl.Public
		out = append(out, decl)
	}
	for i := 0; i < len(src); {
		switch c := src[i]; {
		case isQuote(c):
			i = skipString(src, i)
		case isWordStart(src, i, kwPublishing):
			j := skipSpace(src, i+len(kwPublishing))
			if j >= len(src) || src[j] != '{' {
				i += len(kwPublishing)
				continue
			}
			i = blockEnd(src, j)
		case isWordStart(src, i, kwMaven):
			j := skipSpace(src, i+len(kwMaven))
			switch {
			case j < len(src) && src[j] == '{':
				end := blockEnd(src, j)
				for _, expr := range urlExpressions(src[j+1 : end]) {
					record(expr)
				}
				i = end
			case j < len(src) && src[j] == '(':
				arg, next := delimited(src, j)
				if expr := shorthandArg(arg); expr != "" {
					record(expr)
				}
				i = next
			default:
				i += len(kwMaven)
			}
		default:
			i++
		}
	}
	return out, namedAny, nil
}

// declarationFor turns one url expression into a Declaration: routable, Public,
// or Unreadable when it is not a routable http(s) URL. Callers count a
// non-Public result as a named registry.
func declarationFor(expr string) ecosystem.Declaration {
	lit, isLit := literalURL(expr)
	if !isLit {
		return ecosystem.Declaration{Unreadable: expr}
	}
	u, err := url.Parse(lit)
	if err != nil {
		return unroutable("<unparseable URL>")
	}
	u.RawQuery, u.Fragment = "", ""
	if u.User != nil {
		u.User = url.User("REDACTED")
	}
	masked := u.String()
	host, base, valid := ecosystemkit.HTTPAbsoluteURL(u.String())
	if !valid {
		return unroutable(masked)
	}
	if isLoopback(u.Hostname()) {
		return unroutable(masked)
	}
	return ecosystem.Declaration{Host: host, UpstreamBaseURL: base, Public: slices.Contains(publicMavenHosts, registryvocab.HostKey(host))}
}

// isLoopback reports a host that can only be this machine. A committed build
// script naming one is a leaked Forwarder address; a route back to the proxy
// is never a useful proposal.
func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// unroutable reports a literal that names no routable registry (non-http(s),
// relative, userinfo, unparseable) the way an unreadable expression is. The
// discovery report prints it, so callers pass a URL with credentials and query
// masked.
func unroutable(lit string) ecosystem.Declaration {
	return ecosystem.Declaration{Unreadable: strconv.Quote(lit)}
}

// shorthandArg returns the URL expression of a `maven(...)` argument: the
// argument itself, or the value of a leading `url =` named argument.
func shorthandArg(arg string) string {
	arg = strings.TrimSpace(arg)
	if isWordStart(arg, 0, kwURL) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(arg[len(kwURL):]), "="); ok && !strings.HasPrefix(rest, "=") {
			return strings.TrimSpace(rest)
		}
	}
	return arg
}

// literalURL returns the string literal an expression denotes, looking through
// one `uri(...)` or bare `(...)` wrapper. A Groovy single-quoted string never interpolates, so
// it is a literal even containing `$`; a double-quoted one is a literal only
// without `$`. Backslash escapes and triple quotes are left unread rather than
// decoded.
func literalURL(expr string) (string, bool) {
	expr = strings.TrimSpace(expr)
	inner, ok := strings.CutPrefix(expr, "uri(")
	if !ok {
		// Groovy's `url("...")` call leaves the argument parenthesised.
		inner, ok = strings.CutPrefix(expr, "(")
	}
	if ok {
		inner, ok = strings.CutSuffix(inner, ")")
		if !ok {
			return "", false
		}
		expr = strings.TrimSpace(inner)
	}
	if len(expr) < 2 || !isQuote(expr[0]) || strings.HasPrefix(expr, expr[:1]+expr[:1]+expr[:1]) {
		return "", false
	}
	if skipString(expr, 0) != len(expr) || expr[len(expr)-1] != expr[0] {
		return "", false
	}
	body := expr[1 : len(expr)-1]
	if strings.Contains(body, `\`) || (expr[0] == '"' && strings.Contains(body, "$")) {
		return "", false
	}
	return body, true
}

// urlExpressions returns the right-hand side of each `url ...` and
// `setUrl(...)` statement in a maven block body, in source order. A name only
// counts at statement start, so a `def url = ...` or `ivy.url` is not one.
func urlExpressions(body string) []string {
	var out []string
	for i := 0; i < len(body); {
		if isQuote(body[i]) {
			i = skipString(body, i)
			continue
		}
		var name string
		for _, n := range []string{kwSetURL, kwURL} {
			if isWordStart(body, i, n) && atStatementStart(body, i) {
				name = n
				break
			}
		}
		if name == "" {
			i++
			continue
		}
		j := skipSpace(body, i+len(name))
		var expr string
		var next int
		switch {
		case name == kwSetURL:
			if j >= len(body) || body[j] != '(' {
				i += len(name)
				continue
			}
			expr, next = delimited(body, j)
		case j < len(body) && body[j] == '.':
			i += len(name)
			continue
		default:
			if j < len(body) && body[j] == '=' {
				j = skipSpace(body, j+1)
			}
			expr, next = statementExpr(body, j)
		}
		if expr = strings.TrimSpace(expr); expr != "" {
			out = append(out, expr)
		}
		i = max(next, i+len(name))
	}
	return out
}

// delimited returns the text inside the parenthesis at s[open], string-aware,
// and the index after the closing one.
func delimited(s string, open int) (string, int) {
	end := matching(s, open, '(', ')')
	if end == len(s) {
		return s[open+1:], end
	}
	return s[open+1 : end], end + 1
}

// statementExpr reads from s[start] to the end of the statement: a newline,
// `;` or `}` outside any bracket, except that a trailing `+` continues the
// expression onto the next line.
func statementExpr(s string, start int) (string, int) {
	depth := 0
	for i := start; i < len(s); {
		switch c := s[i]; {
		case isQuote(c):
			i = skipString(s, i)
			continue
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']':
			depth--
		case c == '}':
			if depth--; depth < 0 {
				return s[start:i], i
			}
		case c == ';' && depth <= 0:
			return s[start:i], i
		case c == '\n' && depth <= 0:
			if !strings.HasSuffix(strings.TrimRight(s[start:i], " \t\r"), "+") {
				return s[start:i], i
			}
		}
		i++
	}
	return s[start:], len(s)
}

// blockEnd returns the index of the `}` matching the `{` at s[open], or
// len(s) when the script ends first.
func blockEnd(s string, open int) int { return matching(s, open, '{', '}') }

// matching returns the index of the closer matching the opener at s[open],
// string-aware, or len(s) when the script ends first.
func matching(s string, open int, opener, closer byte) int {
	depth := 0
	for i := open; i < len(s); {
		switch c := s[i]; {
		case isQuote(c):
			i = skipString(s, i)
			continue
		case c == opener:
			depth++
		case c == closer:
			if depth--; depth == 0 {
				return i
			}
		}
		i++
	}
	return len(s)
}

// stripComments blanks `//` and `/* */` comments. It skips strings whole, since
// a URL literal contains `//`.
func stripComments(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		switch {
		case isQuote(s[i]):
			end := skipString(s, i)
			b.WriteString(s[i:end])
			i = end
		case strings.HasPrefix(s[i:], "//"):
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case strings.HasPrefix(s[i:], "/*"):
			end := strings.Index(s[i+len("/*"):], "*/")
			if end < 0 {
				return b.String()
			}
			i += len("/*") + end + len("*/")
			b.WriteByte(' ')
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

func isQuote(c byte) bool { return c == '"' || c == '\'' }

// skipString returns the index just past the string literal opening at s[i],
// or len(s) when it is unterminated. A `${...}` inside a double-quoted string
// may itself hold quotes, so its braces are matched rather than scanned as text.
func skipString(s string, i int) int {
	q := s[i]
	delim := string(q)
	if strings.HasPrefix(s[i:], delim+delim+delim) {
		delim += delim + delim
	}
	for j := i + len(delim); j < len(s); {
		switch {
		case s[j] == '\\':
			j += 2
		case strings.HasPrefix(s[j:], delim):
			return j + len(delim)
		case q == '"' && strings.HasPrefix(s[j:], "${"):
			j = blockEnd(s, j+1) + 1
		default:
			j++
		}
	}
	return len(s)
}

func skipSpace(s string, i int) int {
	for i < len(s) && strings.ContainsRune(" \t\r\n", rune(s[i])) {
		i++
	}
	return i
}

func isIdent(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// isWordStart reports whether the identifier word begins at s[i].
func isWordStart(s string, i int, word string) bool {
	return strings.HasPrefix(s[i:], word) &&
		(i == 0 || !isIdent(s[i-1])) &&
		(i+len(word) == len(s) || !isIdent(s[i+len(word)]))
}

// atStatementStart reports whether only whitespace separates s[i] from the
// previous statement boundary.
func atStatementStart(s string, i int) bool {
	for i--; i >= 0; i-- {
		switch s[i] {
		case ' ', '\t', '\r':
		case '\n', ';', '{', '}':
			return true
		default:
			return false
		}
	}
	return true
}
