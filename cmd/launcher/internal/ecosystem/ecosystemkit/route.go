package ecosystemkit

import "spindrift.dev/launcher/internal/registrymanifest"

// DeclaredPath returns the path the first route declares for ecosystem, or "".
// A manifest may carry blocks for ecosystems this Box cannot render; those
// read as no declaration rather than as an error.
func DeclaredPath(routes []registrymanifest.Route, ecosystem string) string {
	if len(routes) == 0 {
		return ""
	}
	return routes[0].Ecosystems.Path(ecosystem)
}
