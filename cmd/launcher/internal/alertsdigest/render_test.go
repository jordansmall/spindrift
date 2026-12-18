package alertsdigest

import (
	"strings"
	"testing"
)

func TestRenderDropsInvalidAndNeverRendersThem(t *testing.T) {
	bad := validAlert()
	bad.ID = "666"
	bad.Severity = "moderate"
	escape := validAlert()
	escape.ID = "667"
	escape.Dependency.ManifestPath = "../../etc/shadow"
	unknownReason := validAlert()
	unknownReason.ID = "668"
	hostile := validAlert()
	hostile.ID = "9\n## injected"
	hostile.Severity = "bogus"

	out := Render([]Item{
		{validAlert(), ReasonPastGrace},
		{bad, ReasonPastGrace},
		{escape, ReasonPastGrace},
		{unknownReason, "because I said so"},
		{hostile, ReasonPastGrace},
	})
	if got := strings.Join(out.IDs, ","); got != "12" {
		t.Errorf("IDs = %q, want only the valid alert", got)
	}
	if len(out.Dropped) != 4 {
		t.Fatalf("Dropped = %+v, want 4", out.Dropped)
	}
	for _, leak := range []string{"666", "667", "668", "moderate", "shadow", "injected"} {
		if strings.Contains(out.Text, leak) {
			t.Errorf("text renders dropped content %q", leak)
		}
	}
	for _, d := range out.Dropped {
		if strings.Contains(d.ID, "\n") {
			t.Errorf("drop id %q is not sanitised for the log", d.ID)
		}
	}
}

func TestRenderDropsDuplicateID(t *testing.T) {
	out := Render([]Item{{validAlert(), ReasonPastGrace}, {validAlert(), ReasonFixFailing}})
	if len(out.IDs) != 1 || len(out.Dropped) != 1 {
		t.Fatalf("IDs = %v, Dropped = %v", out.IDs, out.Dropped)
	}
}

func TestRenderOrdersBySeverityThenID(t *testing.T) {
	mk := func(id, sev string) Item {
		a := validAlert()
		a.ID, a.Severity = id, sev
		return Item{a, ReasonPastGrace}
	}
	out := Render([]Item{mk("5", "medium"), mk("2", "low"), mk("9", "critical"), mk("3", "low"), mk("1", "high"), mk("0", "")})
	if got := strings.Join(out.IDs, ","); got != "9,1,5,2,3,0" {
		t.Errorf("IDs = %s, want 9,1,5,2,3,0", got)
	}
}

func TestRenderEmpty(t *testing.T) {
	out := Render(nil)
	if len(out.IDs) != 0 || strings.Count(strings.TrimSpace(out.Text), "\n") != 0 || out.Text == "" {
		t.Errorf("empty render = %+v", out)
	}
}

func TestRenderOmitsURL(t *testing.T) {
	if out := Render([]Item{{validAlert(), ReasonPastGrace}}); strings.Contains(out.Text, "forge.example") {
		t.Errorf("text carries the alert URL:\n%s", out.Text)
	}
}

func TestRenderLinksOnlyUsableURLs(t *testing.T) {
	at := func(id, url string) Item {
		a := validAlert()
		a.ID, a.URL = id, url
		return Item{a, ReasonPastGrace}
	}
	out := Render([]Item{
		at("1", "https://forge.example/o/r/security/dependabot/1"),
		at("2", ""),
		at("3", "http://forge.example/plain"),
		at("4", "https://forge.example/a b"),
		at("5", "https://forge.example/<x>"),
		at("6", "javascript:alert(1)"),
		at("7", "https://user:pw@forge.example/x"),
	})
	want := map[string]string{"1": "https://forge.example/o/r/security/dependabot/1"}
	if len(out.Links) != len(want) || out.Links["1"] != want["1"] {
		t.Errorf("Links = %v, want %v", out.Links, want)
	}
	// An empty URL is merely absent; each rejected one is recorded, though the
	// alert itself still renders.
	if len(out.Dropped) != 5 {
		t.Fatalf("Dropped = %+v, want the 5 non-empty unusable URLs", out.Dropped)
	}
	if d := out.Dropped[0]; d.ID != `"3"` || !d.Rendered || strings.Contains(d.Reason, "plain") {
		t.Errorf("Dropped[0] = %+v, want alert \"3\" recorded as still rendered, without echoing the URL", d)
	}
}

func TestRenderMapsEachRenderedIDToItsSeverity(t *testing.T) {
	a, b, bad := validAlert(), validAlert(), validAlert()
	a.ID, a.Severity = "1", "critical"
	b.ID, b.Severity = "2", ""
	bad.ID, bad.Severity = "3", "moderate"
	out := Render([]Item{{a, ReasonPastGrace}, {b, ReasonPastGrace}, {bad, ReasonPastGrace}})
	if want := map[string]string{"1": "critical", "2": ""}; len(out.Severities) != 2 || out.Severities["1"] != want["1"] || out.Severities["2"] != want["2"] {
		t.Errorf("Severities = %v, want %v with no entry for the dropped alert", out.Severities, want)
	}
}

func TestAtOrAboveFloor(t *testing.T) {
	cases := []struct {
		severity, floor string
		want            bool
	}{
		{"low", "", true}, {"", "", true},
		{"critical", "high", true}, {"high", "high", true}, {"medium", "high", false},
		{"low", "low", true}, {"", "low", false}, {"moderate", "low", false},
		{"critical", "critical", true}, {"high", "critical", false},
	}
	for _, tc := range cases {
		if got := AtOrAboveFloor(tc.severity, tc.floor); got != tc.want {
			t.Errorf("AtOrAboveFloor(%q, %q) = %v, want %v", tc.severity, tc.floor, got, tc.want)
		}
	}
}
