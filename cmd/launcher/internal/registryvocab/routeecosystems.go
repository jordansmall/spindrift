package registryvocab

// RouteEcosystems is a route's per-ecosystem declaration block, keyed by an
// ecosystem Strategy's Name. The routes-file table and the manifest share this
// wire shape, so a block decoded from TOML and one round-tripped through JSON
// must read back identically.
type RouteEcosystems map[string]RouteDeclaration

// RouteDeclaration is one ecosystem's block, an open map from key to value.
// Only "path" is a typed, package-wide key; every other key is
// ecosystem-specific and is read with Strings.
type RouteDeclaration map[string]any

// RouteDeclarationPathKey is the one RouteDeclaration key every ecosystem
// shares: the URL subtree the ecosystem is served from, in the same sense
// as Subtree.Path.
const RouteDeclarationPathKey = "path"

// RouteDeclarationKeyLabel spells one ecosystem's declaration key the way an
// operator wrote it in the routes file, so the message that rejects a key and
// the message that asks for one cannot drift apart.
func RouteDeclarationKeyLabel(ecosystem, key string) string {
	return "ecosystems." + ecosystem + "." + key
}

// Path returns ecosystem's "path" value, or "" when absent. A wrong-typed
// value reads as absent rather than an error because the routes-file parser
// has already validated the block's shape.
func (r RouteEcosystems) Path(ecosystem string) string {
	v, ok := r.value(ecosystem, RouteDeclarationPathKey)
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

// Strings returns ecosystem's key value as a []string, or nil if the value
// is missing or is not a []any of strings, the shape both go-toml and a JSON
// round trip through the manifest produce.
func (r RouteEcosystems) Strings(ecosystem, key string) []string {
	v, ok := r.value(ecosystem, key)
	if !ok {
		return nil
	}
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, len(raw))
	for i, elem := range raw {
		s, ok := elem.(string)
		if !ok {
			return nil
		}
		out[i] = s
	}
	return out
}

func (r RouteEcosystems) value(ecosystem, key string) (any, bool) {
	if r == nil {
		return nil, false
	}
	block, ok := r[ecosystem]
	if !ok {
		return nil, false
	}
	v, ok := block[key]
	return v, ok
}

// StringsValue converts values into the canonical []any block value Strings
// reads back. An empty slice returns nil, so a caller with nothing declared
// omits the key instead of writing an empty array.
func StringsValue(values []string) []any {
	if len(values) == 0 {
		return nil
	}
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}
