package inputdoc

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestLoad_ParsesSettingsAndArtifacts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input.json")
	body := `{"settings":{"BASE_BRANCH":"develop"},"artifacts":{"RUNNER_KIND":"oci","IMAGE_TAG":"spindrift:abc"}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if doc.Settings["BASE_BRANCH"] != "develop" {
		t.Errorf("Settings[BASE_BRANCH] = %q, want develop", doc.Settings["BASE_BRANCH"])
	}
	if doc.Artifacts.OCI == nil || doc.Artifacts.OCI.ImageTag.String() != "spindrift:abc" {
		t.Errorf("Artifacts.OCI = %+v, want ImageTag spindrift:abc", doc.Artifacts.OCI)
	}
	if doc.Artifacts.Bwrap != nil {
		t.Errorf("Artifacts.Bwrap = %+v, want nil for an oci document", doc.Artifacts.Bwrap)
	}
}

func TestLoad_MissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.json")
	_, err := Load(path)
	if err == nil {
		t.Fatal("want error for missing input document, got nil")
	}
	want := "read input document " + path + ": "
	if !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %q, want prefix %q", err.Error(), want)
	}
}

func TestLoad_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "input.json")
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("want error for invalid JSON, got nil")
	}
	want := "parse input document " + path + ": "
	if !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %q, want prefix %q", err.Error(), want)
	}
}

// The Lookup/Resolve tests below key on SPINDRIFT_TEST_KNOB rather than a
// real schema knob, and blank it with t.Setenv even where they want no
// ambient value: these helpers read the process environment, so a knob name
// the surrounding harness might also export would make the result depend on
// who ran the test.
func TestLookup_AmbientEnvWinsWithWarningWhenDocumentAlsoHasValue(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "from-env")
	doc := &Document{Settings: map[string]string{"SPINDRIFT_TEST_KNOB": "from-doc"}}

	var buf bytes.Buffer
	v, ok := doc.Lookup("SPINDRIFT_TEST_KNOB", &buf)
	if !ok || v != "from-env" {
		t.Errorf("Lookup = (%q, %v), want (from-env, true)", v, ok)
	}
	want := "SPINDRIFT_TEST_KNOB=from-env set in environment — knob env overrides are deprecated; use the --input document's settings.SPINDRIFT_TEST_KNOB\n"
	if buf.String() != want {
		t.Errorf("warning = %q, want %q", buf.String(), want)
	}
}

func TestLookup_AmbientEnvWinsNoWarningWhenDocumentHasNoValue(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "from-env")
	doc := &Document{Settings: map[string]string{}}

	var buf bytes.Buffer
	v, ok := doc.Lookup("SPINDRIFT_TEST_KNOB", &buf)
	if !ok || v != "from-env" {
		t.Errorf("Lookup = (%q, %v), want (from-env, true)", v, ok)
	}
	if buf.String() != "" {
		t.Errorf("warning = %q, want empty when document carries no value", buf.String())
	}
}

func TestLookup_DocumentWinsWhenEnvUnset(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "")
	doc := &Document{Settings: map[string]string{"SPINDRIFT_TEST_KNOB": "from-doc"}}

	var buf bytes.Buffer
	v, ok := doc.Lookup("SPINDRIFT_TEST_KNOB", &buf)
	if !ok || v != "from-doc" {
		t.Errorf("Lookup = (%q, %v), want (from-doc, true)", v, ok)
	}
	if buf.String() != "" {
		t.Errorf("warning = %q, want empty", buf.String())
	}
}

func TestLookup_NilReceiver(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "")
	var doc *Document

	var buf bytes.Buffer
	v, ok := doc.Lookup("SPINDRIFT_TEST_KNOB", &buf)
	if ok || v != "" {
		t.Errorf("Lookup = (%q, %v), want (\"\", false) for nil receiver with no env", v, ok)
	}

	t.Setenv("SPINDRIFT_TEST_KNOB", "from-env")
	v, ok = doc.Lookup("SPINDRIFT_TEST_KNOB", &buf)
	if !ok || v != "from-env" {
		t.Errorf("Lookup = (%q, %v), want (from-env, true) for nil receiver with env set", v, ok)
	}
}

func TestResolve_AbsentFromBoth(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "")
	doc := &Document{}
	var buf bytes.Buffer
	_, err := doc.Resolve("SPINDRIFT_TEST_KNOB", &buf)
	if err == nil {
		t.Fatal("want error when absent from both, got nil")
	}
	want := "no value for SPINDRIFT_TEST_KNOB (not in environment or --input document settings)"
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

func TestResolve_Found(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "")
	doc := &Document{Settings: map[string]string{"SPINDRIFT_TEST_KNOB": "from-doc"}}
	var buf bytes.Buffer
	v, err := doc.Resolve("SPINDRIFT_TEST_KNOB", &buf)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if v != "from-doc" {
		t.Errorf("Resolve = %q, want from-doc", v)
	}
}

func TestResolveOptional_AbsentFromBoth(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "")
	doc := &Document{}
	var buf bytes.Buffer
	v := doc.ResolveOptional("SPINDRIFT_TEST_KNOB", &buf)
	if v != "" {
		t.Errorf("ResolveOptional = %q, want empty", v)
	}
}

func TestResolveOptional_Found(t *testing.T) {
	t.Setenv("SPINDRIFT_TEST_KNOB", "")
	doc := &Document{Settings: map[string]string{"SPINDRIFT_TEST_KNOB": "from-doc"}}
	var buf bytes.Buffer
	v := doc.ResolveOptional("SPINDRIFT_TEST_KNOB", &buf)
	if v != "from-doc" {
		t.Errorf("ResolveOptional = %q, want from-doc", v)
	}
}

func TestParseInt(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		min     int
		want    int
		wantErr string
	}{
		{name: "happy path", raw: "5", min: 1, want: 5},
		{name: "unparsable", raw: "abc", min: 1, wantErr: `KNOB must be a positive integer, got "abc"`},
		{name: "below min", raw: "0", min: 1, wantErr: `KNOB must be a positive integer, got 0`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseInt("KNOB", "positive integer", tt.raw, tt.min)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Errorf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseInt: %v", err)
			}
			if got != tt.want {
				t.Errorf("ParseInt = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestParseDuration(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		min     time.Duration
		want    time.Duration
		wantErr string
	}{
		{name: "happy path", raw: "5s", min: time.Second, want: 5 * time.Second},
		{name: "unparsable", raw: "abc", min: time.Second, wantErr: `KNOB must be a positive duration, got "abc"`},
		{name: "below min", raw: "500ms", min: time.Second, wantErr: `KNOB must be a positive duration, got 500ms`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseDuration("KNOB", "positive duration", tt.raw, tt.min)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Errorf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDuration: %v", err)
			}
			if got != tt.want {
				t.Errorf("ParseDuration = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDocumentSetting(t *testing.T) {
	doc := &Document{Settings: map[string]string{
		"BASE_BRANCH":           "develop",
		"REPO_SLUG":             "",
		"LOCAL_ISSUE_REFERENCE": "",
		"MEMORY_LIMIT":          "",
	}}
	tests := []struct {
		name    string
		doc     *Document
		key     string
		want    string
		wantSet bool
	}{
		{"nil document", nil, "BASE_BRANCH", "", false},
		{"absent key", doc, "NOT_THERE", "", false},
		{"absent bool key", doc, "AUTO_FORMAT", "", false},
		{"non-empty value", doc, "BASE_BRANCH", "develop", true},
		{"empty plain string knob is unset", doc, "REPO_SLUG", "", false},
		{"empty bool knob is a setting", doc, "LOCAL_ISSUE_REFERENCE", "", true},
		{"empty emptyDisables knob is a setting", doc, "MEMORY_LIMIT", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.doc.Setting(tc.key)
			if got != tc.want || ok != tc.wantSet {
				t.Errorf("Setting(%q) = (%q, %v), want (%q, %v)", tc.key, got, ok, tc.want, tc.wantSet)
			}
		})
	}
}

func TestIsDaemonOnly(t *testing.T) {
	for key, want := range map[string]bool{
		"DAEMON_IDLE_FLOOR":    true,
		"RESEARCH_RESERVATION": true,
		"MAX_PARALLEL":         false,
		"NO_SUCH_KNOB":         false,
	} {
		if got := IsDaemonOnly(key); got != want {
			t.Errorf("IsDaemonOnly(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestDaemonOnlyKnobs(t *testing.T) {
	got := DaemonOnlyKnobs()
	if len(got) == 0 {
		t.Fatal("DaemonOnlyKnobs() is empty")
	}
	if !sort.StringsAreSorted(got) {
		t.Errorf("DaemonOnlyKnobs() = %v, want sorted", got)
	}
	for _, k := range got {
		if !IsDaemonOnly(k) {
			t.Errorf("%s listed by DaemonOnlyKnobs but IsDaemonOnly is false", k)
		}
	}
}

func TestSchemaDefault(t *testing.T) {
	for key, want := range map[string]string{
		"ISSUE_TRACKER":    "github",
		"LABEL":            "ready-for-agent",
		"LOCAL_ISSUES_DIR": ".spindrift/issues",
		"JIRA_BASE_URL":    "", // a knob with no schema default
		"GH_TOKEN":         "", // secret knobs are never tabulated
		"NO_SUCH_KNOB":     "",
	} {
		if got := SchemaDefault(key); got != want {
			t.Errorf("SchemaDefault(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestResolveDriver(t *testing.T) {
	cases := []struct {
		name        string
		baked       string
		ambient     string
		warned      string
		wantDriver  string
		wantWarning []string
	}{
		{"mismatch baked wins and warns", "claude", "opencode", "", "claude", []string{"DRIVER=opencode set in environment — ", "baked Driver claude", "using the baked Driver"}},
		{"marker naming the pair is silent", "claude", "opencode", "opencode/claude", "claude", nil},
		{"marker for a different ambient still warns", "claude", "opencode", "other/claude", "claude", []string{"DRIVER=opencode"}},
		{"marker for a different baked still warns", "claude", "opencode", "opencode/other", "claude", []string{"DRIVER=opencode"}},
		{"match is silent", "claude", "claude", "", "claude", nil},
		{"unset is silent", "claude", "", "", "claude", nil},
		{"no baked falls back to ambient", "", "opencode", "", "opencode", nil},
		{"nothing set", "", "", "", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotDriver, gotWarning := ResolveDriver(tc.baked, tc.ambient, tc.warned)
			if gotDriver != tc.wantDriver {
				t.Errorf("driver = %q, want %q", gotDriver, tc.wantDriver)
			}
			if tc.wantWarning == nil && gotWarning != "" {
				t.Errorf("warning = %q, want none", gotWarning)
			}
			for _, s := range tc.wantWarning {
				if !strings.Contains(gotWarning, s) {
					t.Errorf("warning = %q, want it to contain %q", gotWarning, s)
				}
			}
		})
	}
}

func TestRemovedChoice(t *testing.T) {
	withSchemaFlags(t, FlagEntry{
		Env:            "FIXTURE_KNOB",
		Choices:        []string{"kept"},
		RemovedChoices: map[string]string{"gone": "FIXTURE_KNOB=gone was removed"},
	})
	if msg, ok := RemovedChoice("FIXTURE_KNOB", "gone"); !ok || msg != "FIXTURE_KNOB=gone was removed" {
		t.Errorf("removed value: got (%q, %v), want its message", msg, ok)
	}
	for _, c := range []struct{ env, value string }{
		{"FIXTURE_KNOB", "kept"},
		{"NO_SUCH_KNOB", "gone"},
	} {
		if msg, ok := RemovedChoice(c.env, c.value); ok {
			t.Errorf("RemovedChoice(%q, %q) = (%q, true), want not removed", c.env, c.value, msg)
		}
	}
}
