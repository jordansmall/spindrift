package promptassembly

import "testing"

// The version-skew fallbacks derive from the backend rows; this pins the
// values the hard-coded switches produced, for every shipped backend.
func TestSkewFallbacksMatchShippedBackends(t *testing.T) {
	trackers := []struct {
		name        string
		read, filer string
	}{
		{"", "GITHUB", "GH"},
		{"github", "GITHUB", "GH"},
		{"jira", "JIRA", "GH"},
		{"local", "LOCAL", "GH"},
		{"forgejo", "FORGEJO", "FORGEJO"},
		{"unknown", "UNKNOWN", "UNKNOWN"},
		{"my-thing", "MY_THING", "MY_THING"},
	}
	for _, c := range trackers {
		r, f := issueTrackerAxisFallback(c.name)
		if r != c.read || f != c.filer {
			t.Errorf("issueTrackerAxisFallback(%q) = %q,%q; want %q,%q", c.name, r, f, c.read, c.filer)
		}
	}
	forges := map[string]string{"": "GH", "github": "GH", "git": "GH", "local": "GH", "forgejo": "FORGEJO", "unknown": "UNKNOWN", "my-thing": "MY_THING"}
	for forge, want := range forges {
		if got := forgeSignal(Env{CodeForge: forge}); got != want {
			t.Errorf("forgeSignal(CodeForge=%q) = %q; want %q", forge, got, want)
		}
	}
	if got := forgeSignal(Env{CodeForge: "forgejo", ForgeBackend: "GH"}); got != "GH" {
		t.Errorf("pre-resolved ForgeBackend must win; got %q", got)
	}
}
