package connector

import (
	"fmt"
	"net/url"
	"strings"
)

// PathSegment escapes s as one URL path segment, refusing "", "." and ".." and
// any s holding "/" or ";". Unlike url.PathEscape it leaves "," literal, so
// url.Parse of the result keeps no RawPath, which the host requires.
func PathSegment(s string) (string, error) {
	switch {
	case s == "" || s == "." || s == "..":
		return "", fmt.Errorf("connector: %q is not a usable path segment", s)
	case strings.ContainsAny(s, "/;"):
		return "", fmt.Errorf("connector: path segment %q holds a \"/\" or \";\"", s)
	}
	return (&url.URL{Path: s}).EscapedPath(), nil
}
