package alertsdigest

import (
	"strings"
	"testing"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/forge"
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

	out := Render(forge.AlertKindDependency, []Item{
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
	out := Render(forge.AlertKindDependency, []Item{{validAlert(), ReasonPastGrace}, {validAlert(), ReasonFixFailing}})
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
	out := Render(forge.AlertKindDependency, []Item{mk("5", "medium"), mk("2", "low"), mk("9", "critical"), mk("3", "low"), mk("1", "high"), mk("0", "")})
	if got := strings.Join(out.IDs, ","); got != "9,1,5,2,3,0" {
		t.Errorf("IDs = %s, want 9,1,5,2,3,0", got)
	}
}

func TestRenderEmpty(t *testing.T) {
	out := Render(forge.AlertKindDependency, nil)
	if len(out.IDs) != 0 || strings.Count(strings.TrimSpace(out.Text), "\n") != 0 || out.Text == "" {
		t.Errorf("empty render = %+v", out)
	}
}

func TestRenderOmitsURL(t *testing.T) {
	if out := Render(forge.AlertKindDependency, []Item{{validAlert(), ReasonPastGrace}}); strings.Contains(out.Text, "forge.example") {
		t.Errorf("text carries the alert URL:\n%s", out.Text)
	}
}

func TestRenderLinksOnlyUsableURLs(t *testing.T) {
	at := func(id, url string) Item {
		a := validAlert()
		a.ID, a.URL = id, url
		return Item{a, ReasonPastGrace}
	}
	out := Render(forge.AlertKindDependency, []Item{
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
	out := Render(forge.AlertKindDependency, []Item{{a, ReasonPastGrace}, {b, ReasonPastGrace}, {bad, ReasonPastGrace}})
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

func TestRenderDropsAlertsOfAnotherKind(t *testing.T) {
	dep, code := validAlert(), validCodeAlert()
	out := Render(forge.AlertKindCode, []Item{{dep, ReasonPastGrace}, {code, ReasonPastGrace}})
	if got := strings.Join(out.IDs, ","); got != "40" {
		t.Errorf("code IDs = %q, want only the code alert", got)
	}
	if len(out.Dropped) != 1 || out.Dropped[0].ID != `"12"` {
		t.Errorf("Dropped = %+v, want the dependency alert", out.Dropped)
	}
	if strings.Contains(out.Text, "left-pad") {
		t.Errorf("code digest renders a dependency alert:\n%s", out.Text)
	}
	out = Render(forge.AlertKindDependency, []Item{{dep, ReasonPastGrace}, {code, ReasonPastGrace}})
	if got := strings.Join(out.IDs, ","); got != "12" || len(out.Dropped) != 1 {
		t.Errorf("dependency IDs = %q, Dropped = %+v", got, out.Dropped)
	}
}

func TestRenderHeadingsFollowTheKind(t *testing.T) {
	for kind, want := range map[string][2]string{
		forge.AlertKindDependency: {"No dependency alert needs a decision.\n", "# Dependency alerts needing a decision\n"},
		forge.AlertKindCode:       {"No code scanning alert needs a decision.\n", "# Code scanning alerts needing a decision\n"},
	} {
		if got := Render(kind, nil).Text; got != want[0] {
			t.Errorf("%s empty digest = %q, want %q", kind, got, want[0])
		}
		a := validAlert()
		if kind == forge.AlertKindCode {
			a = validCodeAlert()
		}
		if got := Render(kind, []Item{{a, ReasonPastGrace}}).Text; !strings.HasPrefix(got, want[1]) {
			t.Errorf("%s digest = %q, want prefix %q", kind, got, want[1])
		}
	}
}

func TestRenderCodeMessageIsOneCappedLine(t *testing.T) {
	a := validCodeAlert()
	a.Code.Message = "first\n## Alert 99\r\n\tsecond \x1b[31mred‮ " + strings.Repeat("é", 2000)
	out := Render(forge.AlertKindCode, []Item{{a, ReasonPastGrace}})
	var line string
	for _, l := range strings.Split(out.Text, "\n") {
		if strings.HasPrefix(l, "- message: ") {
			line = l
		}
		if strings.HasPrefix(l, "## Alert 99") || strings.ContainsAny(l, "\x1b\r\t‮") {
			t.Errorf("line %q escapes message sanitising", l)
		}
	}
	if line == "" {
		t.Fatalf("no message line in:\n%s", out.Text)
	}
	if !strings.HasSuffix(line, " [truncated]") || len(line) > len("- message: ")+maxMessageBytes+len(" [truncated]") {
		t.Errorf("message line is %d bytes, want it capped and marked", len(line))
	}
	if !utf8.ValidString(out.Text) {
		t.Error("cap cut a rune in two")
	}
}

func TestRenderCodeEmptyMessageIsNone(t *testing.T) {
	a := validCodeAlert()
	a.Code.Message = " \n\t "
	if out := Render(forge.AlertKindCode, []Item{{a, ReasonPastGrace}}); !strings.Contains(out.Text, "- message: none\n") {
		t.Errorf("digest:\n%s", out.Text)
	}
}
