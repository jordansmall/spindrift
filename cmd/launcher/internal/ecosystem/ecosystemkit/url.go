package ecosystemkit

import (
	"net/url"
	"strings"
)

// HTTPAbsoluteURL reports raw's host and trimmed base URL when raw is an
// absolute http(s) URL with no userinfo, which keeps a credential out of the
// routes file. A port-only host ("http://:8080/") is rejected too.
func HTTPAbsoluteURL(raw string) (host, upstreamBaseURL string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", "", false
	}
	return u.Host, strings.TrimSuffix(raw, "/"), true
}
