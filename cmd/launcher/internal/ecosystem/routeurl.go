package ecosystem

import "strconv"

// RouteLocalURL renders a route's local Forwarder URL. The proxy listens on
// one port for every route, but each answers only its own prefix-scoped path,
// so the rewrite target has to carry the prefix too.
func RouteLocalURL(prefix string, port int) string {
	return "http://127.0.0.1:" + strconv.Itoa(port) + "/" + prefix
}
