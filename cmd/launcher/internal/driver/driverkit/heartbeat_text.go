package driverkit

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// SanitizeLine drops control characters, ANSI escape sequences, newlines,
// Unicode format (Cf) runes such as bidi controls and zero-width chars, and
// line/paragraph separators (Zl/Zp) from s, so an agent-controlled heartbeat
// field cannot break or visually reorder its line. Dropping ZWJ splits joined
// emoji; harmless for a status line.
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

// TrimNarration returns the whole sentences of the first line of text with
// visible content that fit within NarrationMaxRunes, with control and escape
// sequences stripped (the text is agent-controlled). A sentence that does not
// fit is dropped whole, and so is everything after it; an unterminated tail
// counts as a sentence. Only a first sentence over the cap is cut, with an
// ellipsis. It sanitizes before cutting sentences
// so a "." inside a CSI or OSC sequence cannot end one, and maps tabs to
// spaces first since SanitizeLine drops them, which would glue a "." to the
// next word. It does not filter by source; the caller decides which text to
// pass.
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
