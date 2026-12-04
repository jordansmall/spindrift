package bindregistry

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/registrymanifest"
)

func filterRoutes() []registrymanifest.Route {
	return []registrymanifest.Route{
		{Prefix: "registry-acme-test", UpstreamHost: "registry.acme.test", UpstreamScheme: "https"},
		{Prefix: "plain-test", UpstreamHost: "plain.example.test:8080", UpstreamScheme: "http"},
	}
}

func filterRun(t *testing.T, direction LockfileFilterDirection, mapPath, in string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunLockfileFilter(direction, mapPath, strings.NewReader(in), &out); err != nil {
		t.Fatalf("RunLockfileFilter(%s): %v", direction, err)
	}
	return out.String()
}

func TestLockfileFilter_RoundTrip(t *testing.T) {
	mapPath := filepath.Join(t.TempDir(), LockfileFilterMapName)
	if err := WriteLockfileFilterMap(mapPath, filterRoutes(), 4321); err != nil {
		t.Fatal(err)
	}
	const fwd = "http://127.0.0.1:4321/registry-acme-test/"

	cases := []struct {
		name       string
		in         string
		wantFwd    bool // smudge output names the Forwarder
		smudgeSame bool // smudge must leave the bytes identical
	}{
		{
			name:    "routed private host",
			in:      "left-pad@^1.0.0:\n  resolved \"https://registry.acme.test/left-pad/-/left-pad-1.3.0.tgz#abc\"\n",
			wantFwd: true,
		},
		{
			name:    "routed with port and plain http scheme",
			in:      "a@1:\n  resolved \"http://plain.example.test:8080/a/-/a-1.tgz\"\n",
			wantFwd: true,
		},
		{
			name:    "routed mixed with unrouted",
			in:      "a@1:\n  resolved \"https://registry.acme.test/a/-/a-1.tgz\"\nb@1:\n  resolved \"https://registry.yarnpkg.com/b/-/b-1.tgz\"\n",
			wantFwd: true,
		},
		{name: "unrouted only", in: "b@1:\n  resolved \"https://registry.yarnpkg.com/b/-/b-1.tgz\"\n", smudgeSame: true},
		{name: "no URL", in: "# yarn lockfile v1\n\n\nb@1:\n  version \"1.0.0\"\n", smudgeSame: true},
		{name: "empty", in: "", smudgeSame: true},
		{name: "lookalike host", in: "a@1:\n  resolved \"https://registry.acme.test.evil/a/-/a-1.tgz\"\n", smudgeSame: true},
		{name: "case variant host", in: "a@1:\n  resolved \"https://Registry.Acme.Test/a/-/a-1.tgz\"\n", smudgeSame: true},
		{name: "other scheme", in: "a@1:\n  resolved \"http://registry.acme.test/a/-/a-1.tgz\"\n", smudgeSame: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			smudged := filterRun(t, LockfileFilterSmudge, mapPath, tc.in)
			if tc.smudgeSame && smudged != tc.in {
				t.Errorf("smudge changed bytes:\n got %q\nwant %q", smudged, tc.in)
			}
			if tc.wantFwd {
				if smudged == tc.in || !strings.Contains(smudged, "http://127.0.0.1:4321/") {
					t.Errorf("smudge did not name the Forwarder: %q", smudged)
				}
				if strings.Contains(smudged, "https://registry.acme.test/") {
					t.Errorf("smudge left the routed upstream: %q", smudged)
				}
			}
			if got := filterRun(t, LockfileFilterClean, mapPath, smudged); got != tc.in {
				t.Errorf("clean(smudge(x)) = %q, want %q", got, tc.in)
			}
			if got := filterRun(t, LockfileFilterClean, mapPath, tc.in); got != tc.in {
				t.Errorf("clean(x) = %q, want %q", got, tc.in)
			}
		})
	}

	got := filterRun(t, LockfileFilterSmudge, mapPath, "r \"https://registry.acme.test/x\"")
	if want := "r \"" + fwd + "x\""; got != want {
		t.Errorf("smudge = %q, want %q", got, want)
	}
}

func TestLockfileFilterPairs_SkipsIncompleteRoutes(t *testing.T) {
	pairs := lockfileFilterPairs([]registrymanifest.Route{
		{Prefix: "a", UpstreamHost: "a.test"},
		{Prefix: "", UpstreamHost: "b.test", UpstreamScheme: "https"},
		{Prefix: "c", UpstreamHost: "", UpstreamScheme: "https"},
	}, 1)
	if len(pairs) != 0 {
		t.Errorf("pairs = %+v, want none", pairs)
	}
}

func TestLockfileFilterPairs_DropsCollidedHosts(t *testing.T) {
	pairs := lockfileFilterPairs([]registrymanifest.Route{
		{Prefix: "first", UpstreamHost: "art.test", UpstreamScheme: "https"},
		{Prefix: "second", UpstreamHost: "ART.test", UpstreamScheme: "https"},
		{Prefix: "solo", UpstreamHost: "solo.test", UpstreamScheme: "https"},
	}, 7)
	if len(pairs) != 1 || pairs[0].Upstream != "https://solo.test/" || pairs[0].Forwarder != "http://127.0.0.1:7/solo/" {
		t.Errorf("pairs = %+v, want only solo", pairs)
	}
}

func TestRunLockfileFilter_Errors(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := RunLockfileFilter(LockfileFilterSmudge, filepath.Join(dir, "missing.json"), strings.NewReader("x"), &out); err == nil {
		t.Error("missing map file: want error")
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RunLockfileFilter(LockfileFilterSmudge, bad, strings.NewReader("x"), &out); err == nil {
		t.Error("malformed map file: want error")
	}
	if out.Len() != 0 {
		t.Errorf("failed runs wrote output %q", out.String())
	}
}

func TestParseLockfileFilterDirection(t *testing.T) {
	for in, want := range map[string]LockfileFilterDirection{"clean": LockfileFilterClean, "smudge": LockfileFilterSmudge} {
		if got, err := ParseLockfileFilterDirection(in); err != nil || got != want {
			t.Errorf("ParseLockfileFilterDirection(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"sideways", "", "Clean"} {
		if _, err := ParseLockfileFilterDirection(in); err == nil {
			t.Errorf("ParseLockfileFilterDirection(%q): want error", in)
		}
	}
}
