package forge

import "testing"

// isErrorLine's prefilter must never reject a line the regex accepts.
func TestIsErrorLineAgreesWithRegex(t *testing.T) {
	for _, l := range []string{
		"FAIL", "xFAIL", "--- FAIL: T", "panic: x", "nopanic: x",
		"error: x", "ERROR: x", "Error:", "terror: x", "error :x", "errors: x",
		"error", ":error:", "é rror: x", "éerror: x", "", "plain noise",
		"2024-01-01T00:00:00Z error: boom", "pkg> FAIL",
	} {
		if got, want := isErrorLine(l), errorLineRE.MatchString(l); got != want {
			t.Errorf("isErrorLine(%q) = %v, regex says %v", l, got, want)
		}
	}
}
