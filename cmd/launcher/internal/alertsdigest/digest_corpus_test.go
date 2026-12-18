package alertsdigest

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/digestkit"
)

// TestDigestCorpus replays the corpus under testdata/digest through Render,
// pinning the digest text and, as the latest golden, the rendered alert ids
// joined by "," (ADR 0070, ADR 0083). A dropped item is absent from both.
func TestDigestCorpus(t *testing.T) {
	digestkit.Run(t, renderCorpus, "testdata/digest")
}

func renderCorpus(t testing.TB, c digestkit.Case) (text, latest string) {
	var items []Item
	if err := digestkit.DecodeStrict(c.Alerts, &items); err != nil {
		t.Fatalf("alerts corpus: alerts: %v", err)
	}
	out := Render(items)
	return out.Text, strings.Join(out.IDs, ",")
}
