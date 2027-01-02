package promptassembly

import "strings"

// SourceKind classifies where a run of bytes in an assembled prompt came from.
type SourceKind string

const (
	SourceTemplate SourceKind = "template"
	SourceFragment SourceKind = "fragment"
	SourceContract SourceKind = "contract"
	SourceVar      SourceKind = "var"     // ${NAME} substitution value from vars
	SourceCarried  SourceKind = "carried" // a --composition-carried or --run-state block, i.e. text Assemble never sees
)

// Source names one origin of prompt bytes.
type Source struct {
	Kind SourceKind `json:"kind"`
	Name string     `json:"name"`
}

// segment is one contiguous run of bytes in an assembled prompt, tagged with its Source.
type segment struct {
	src  Source
	text string
	// into, on a var-value segment, is the Source whose raw text the
	// ${NAME} token sat in. It lets a fragment's own prose be told apart from
	// a nested fragment's, since the var value carries only its own src.
	into Source
	// deprecatedRef, on a zero-byte marker segment, names the deprecated
	// fragment variable the owner's raw text referenced. Substitution replaces
	// the ${NAME} token, so the scan could not otherwise see it.
	deprecatedRef string
}

// body is the attributed form of a rendered string. Its concatenated text()
// must always equal what the equivalent non-attributed substitute() or
// braced RenderText() call would have produced.
type body []segment

func (b body) text() string {
	var sb strings.Builder
	for _, s := range b {
		sb.WriteString(s.text)
	}
	return sb.String()
}

// trimTrailingNewlines mirrors RenderText's strings.TrimRight(..., "\n"). A
// tail segment trimmed to empty is dropped; zero-byte deprecatedRef markers are
// skipped over and kept.
func (b body) trimTrailingNewlines() body {
	out := make(body, len(b))
	copy(out, b)
	for i := len(out) - 1; i >= 0; i-- {
		seg := out[i]
		if seg.deprecatedRef != "" {
			continue
		}
		trimmed := strings.TrimRight(seg.text, "\n")
		if trimmed == seg.text {
			break
		}
		if trimmed == "" {
			out = append(out[:i], out[i+1:]...)
			continue
		}
		seg.text = trimmed
		out[i] = seg
		break
	}
	return out
}

// renderSegments returns the attributed breakdown of raw, in the same single
// non-recursive pass substitute makes. A ${NAME} listed in vars is replaced by
// that var's own segments, keeping their sources; one not listed stays a
// literal owned by owner.
func renderSegments(raw string, owner Source, vars map[string]body) body {
	var out body
	appendLiteral := func(s string) {
		if s == "" {
			return
		}
		out = append(out, segment{src: owner, text: s})
	}

	matches := substTokenRe.FindAllStringIndex(raw, -1)
	pos := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		appendLiteral(raw[pos:start])
		tok := raw[start:end]
		name := tokenName(tok)
		if v, ok := vars[name]; ok {
			if isDeprecatedFragmentVar(name) {
				out = append(out, segment{src: owner, deprecatedRef: name})
			}
			for _, seg := range v {
				// Innermost owner wins: a nested fragment's own splices keep their tag.
				if seg.src.Kind == SourceVar && seg.into == (Source{}) {
					seg.into = owner
				}
				out = append(out, seg)
			}
		} else {
			appendLiteral(tok)
		}
		pos = end
	}
	appendLiteral(raw[pos:])

	return out
}
