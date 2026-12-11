package driverkit

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// SanitizeLine drops Unicode bidi controls and line/paragraph separators so
// agent text cannot reorder or visually break a heartbeat line (issue #4396),
// while ordinary non-ASCII text survives.
func TestSanitizeLineDropsBidiAndSeparators(t *testing.T) {
	for _, r := range []rune{
		0x202A, 0x202B, 0x202C, 0x202D, 0x202E, // embeddings/overrides
		0x2066, 0x2067, 0x2068, 0x2069, // isolates
		0x200E, 0x200F, 0x061C, // LRM/RLM/ALM
		0x2028, 0x2029, // separators
		0x200B, 0xFEFF, // zero-width/BOM
	} {
		t.Run(fmt.Sprintf("%U", r), func(t *testing.T) {
			if got := SanitizeLine("a" + string(r) + "b"); got != "ab" {
				t.Errorf("SanitizeLine(a%Ub) = %q, want %q", r, got, "ab")
			}
		})
	}
	t.Run("ordinary non-ASCII survives", func(t *testing.T) {
		const in = "café ✓"
		if got := SanitizeLine(in); got != in {
			t.Errorf("SanitizeLine(%q) = %q, want unchanged", in, got)
		}
	})
}

// filler returns one n-rune token, so a sentence built from it has no inner split.
func filler(n int) string { return strings.Repeat("x", n) }

func TestTrimNarration(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"sentences packed", "Reading the file. Then more.", "Reading the file. Then more."},
		{"issue example packs in full", "Output truncated. Grep narrower — exit-code docs.", "Output truncated. Grep narrower — exit-code docs."},
		{"sentence that does not fit dropped whole", "Short one. " + filler(110) + ".", "Short one."},
		{"stops at first sentence that does not fit", "Short one. " + filler(110) + ". Tiny.", "Short one."},
		{"terminators inside tokens do not split", "Edit b.py. Run a.b now.", "Edit b.py. Run a.b now."},
		{"CSI between sentences leaves no residue", "One.\x1b[31m Two.", "One. Two."},
		{"OSC with dot-space between sentences", "One. \x1b]0;x. y\x07Two.", "One. Two."},
		{"total of exactly the cap is kept", "A. " + filler(NarrationMaxRunes-4) + ".", "A. " + filler(NarrationMaxRunes-4) + "."},
		{"total one over the cap drops the second", "A. " + filler(NarrationMaxRunes-3) + ".", "A."},
		{"oversized first sentence ellipsized", filler(200) + ". Next.", filler(NarrationMaxRunes-3) + "..."},
		{"unterminated tail kept when it fits", "Done. and then", "Done. and then"},
		{"dot in identifier", "Counts.longest plus more.", "Counts.longest plus more."},
		{"dot inside code span", "in `a/b.py` now.", "in `a/b.py` now."},
		{"leading dot path", ".github/workflows now pins the action", ".github/workflows now pins the action"},
		{"bang then space", "Done! Next", "Done! Next"},
		{"dot then tab", "Done.\tNext step.", "Done. Next step."},
		{"abbreviation does not stop packing", "e.g. foo", "e.g. foo"},
		{"dot before closing paren", "Done.) next", "Done.) next"},
		{"question at end of line", "Why?\nmore", "Why?"},
		{"skips blank lines", "\n  \nhello", "hello"},
		{"lone CR is a line break", "ok\r#99 · x", "ok"},
		{"CSI stripped", "\x1b[2K\x1b[1Ago on", "go on"},
		{"BEL-terminated OSC stripped", "\x1b]0;a.b\x07go on", "go on"},
		{"ST-terminated OSC stripped", "\x1b]0;a.b\x1b\\go on", "go on"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := TrimNarration(tc.in); got != tc.want {
				t.Errorf("TrimNarration(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTrimNarrationCapIsRuneSafe(t *testing.T) {
	got := TrimNarration(strings.Repeat("é", 200))
	if !utf8.ValidString(got) {
		t.Errorf("TrimNarration produced invalid UTF-8: %q", got)
	}
	if n := utf8.RuneCountInString(got); n != NarrationMaxRunes {
		t.Errorf("rune count = %d, want %d", n, NarrationMaxRunes)
	}
	if !strings.HasSuffix(got, "...") {
		t.Errorf("TrimNarration(%q) lacks ellipsis suffix", got)
	}
}
