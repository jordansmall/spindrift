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
