package gitexec

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var credentialInURL = regexp.MustCompile(`://[^/\s]+@`)

// RedactURLCredentials strips embedded userinfo (user:pass@) from URLs in s.
// Git error text echoes the remote URL, which can carry a token, and those
// errors reach public issue comments. The regex is greedy, so it over-redacts
// rather than leaking.
func RedactURLCredentials(s string) string {
	return credentialInURL.ReplaceAllString(s, "://")
}

// RedactedOutputTail renders the tail of git's output as ": <text>" so a
// clone failure names its cause (auth, not-found, network). It is redacted
// because git echoes the remote URL and the error reaches issue comments.
func RedactedOutputTail(out []byte) string {
	const maxTail = 512
	msg := strings.TrimSpace(RedactURLCredentials(string(out)))
	if msg == "" {
		return ""
	}
	if len(msg) > maxTail {
		cut := len(msg) - maxTail
		for cut < len(msg) && !utf8.RuneStart(msg[cut]) {
			cut++
		}
		msg = "..." + msg[cut:]
	}
	return ": " + msg
}
