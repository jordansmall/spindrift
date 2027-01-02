package driverkit

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// SanitizeLine drops control characters, escape sequences, newlines, Unicode
// format runes (bidi controls, zero-width chars) and line separators, so an
// agent-controlled heartbeat field cannot break or visually reorder its line.
func SanitizeLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == 0x1b:
			i += size
			if i >= len(s) {
				continue
			}
			switch s[i] {
			case '[':
				i++
				for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
			case ']':
				i++
				for i < len(s) && s[i] != 0x07 {
					if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				if i < len(s) && s[i] == 0x07 {
					i++
				}
			}
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
			unicode.Is(unicode.Cf, r) || unicode.In(r, unicode.Zl, unicode.Zp):
			i += size
		default:
			b.WriteRune(r)
			i += size
		}
	}
	return b.String()
}

// NarrationMaxRunes caps the narration text, ellipsis included.
const NarrationMaxRunes = 120

// sentenceEnd returns the byte index of the first ".", "!" or "?" followed by
// whitespace or end of line, or -1. A terminator inside a token ("a.b",
// "b.py") does not end a sentence.
func sentenceEnd(line string) int {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '.', '!', '?':
			if i+1 == len(line) {
				return i
			}
			if r, _ := utf8.DecodeRuneInString(line[i+1:]); unicode.IsSpace(r) {
				return i
			}
		}
	}
	return -1
}

// TrimNarration returns the whole sentences of text's first visibly non-empty
// line that fit within NarrationMaxRunes; only a first sentence over the cap
// is cut, with an ellipsis. The text is agent-controlled, so it is sanitized
// before sentences are cut (a "." inside an escape sequence cannot end one),
// and tabs map to spaces first, since SanitizeLine would drop them.
func TrimNarration(text string) string {
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\r' || r == '\n' }) {
		line = strings.TrimSpace(SanitizeLine(strings.ReplaceAll(line, "\t", " ")))
		if line == "" {
			continue
		}
		packed := ""
		for end := 0; end < len(line); {
			if i := sentenceEnd(line[end:]); i >= 0 {
				end += i + 1
			} else {
				end = len(line)
			}
			cand := strings.TrimSpace(line[:end])
			if utf8.RuneCountInString(cand) > NarrationMaxRunes {
				break
			}
			packed = cand
		}
		if packed != "" {
			return packed
		}
		r := []rune(line)
		return strings.TrimRightFunc(string(r[:NarrationMaxRunes-3]), unicode.IsSpace) + "..."
	}
	return ""
}
