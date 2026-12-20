package daemon

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/report"
)

// reportPipeFixture is the report pipe's producer-written fixture (ADR 0084),
// rewritten by `nix run .#regen-goldens` through the report package's test.
const reportPipeFixture = "../../../../dashboard/testdata/report-pipe/records.jsonl"

func reportPipeLines(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(reportPipeFixture)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(string(data)) {
		lines = append(lines, strings.TrimSuffix(line, "\n"))
	}
	return lines
}

// reportPipeKind is the Kind of the child that would send key. The Daemon is
// handed its children's Kind rather than deriving it from a record, so the
// fixture reads it off the key: a Ledger-keyed key names its kind by KeyPrefix,
// anything else is the default (work) kind.
func reportPipeKind(key dispatchkey.Key) Kind {
	if d, ok := dispatchkey.KindOf(key.String()); ok {
		return KindOf(d)
	}
	return KindOf(dispatchkind.Default)
}

// TestParseRecord_ReportPipeFixture holds the Daemon's one decoder to the
// committed producer-written report-pipe fixture: re-encoding what ParseRecord
// returns reproduces every field the producer wrote, so a decoder that drops
// one fails here.
func TestParseRecord_ReportPipeFixture(t *testing.T) {
	for i, line := range reportPipeLines(t) {
		var wire report.Record
		if err := json.Unmarshal([]byte(line), &wire); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		rec, ok, err := ParseRecord(line, reportPipeKind(wire.Key))
		if err != nil || !ok {
			t.Errorf("line %d: ParseRecord(%s) = ok %v, err %v", i+1, line, ok, err)
			continue
		}
		reencoded, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		var got, want map[string]any
		if err := json.Unmarshal(reencoded, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(line), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("line %d: ParseRecord re-encodes to %s, producer wrote %s", i+1, reencoded, line)
		}
	}
}

// TestParseRecord_ReportPipeTolerance pins the forward-compatibility the
// versioned wire relies on: a later writer may add fields or record types.
func TestParseRecord_ReportPipeTolerance(t *testing.T) {
	work := KindOf(dispatchkind.Work)
	if rec, ok, err := ParseRecord(`{"v":1,"event":"box","issue":"42","phase":"initial","added_later":{"x":1}}`, work); err != nil || !ok || rec.Event != report.EventBox {
		t.Errorf("unknown field: rec %+v, ok %v, err %v; want a parsed box", rec, ok, err)
	}
	if _, ok, err := ParseRecord(`{"v":1,"event":"added_later","issue":"42"}`, work); ok || err != nil {
		t.Errorf("unknown event: ok %v, err %v; want dropped without error", ok, err)
	}
	// The Daemon's children run its own build, so its reader ignores "v" (ADR 0084).
	if rec, ok, err := ParseRecord(`{"v":2,"event":"box","issue":"42","phase":"initial"}`, work); err != nil || !ok || rec.Event != report.EventBox {
		t.Errorf("Daemon ignores v: rec %+v, ok %v, err %v; want a parsed box", rec, ok, err)
	}
}
