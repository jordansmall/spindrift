package connectorhost

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/hostop"
)

// Every request batchEnd packs must fit under maxRequest, or the host would
// refuse the very batches it builds; a line over the cap alone goes alone.
func TestBatchEndPacksRequestsUnderMaxRequest(t *testing.T) {
	t.Parallel()
	empty, err := encodeRequest(decodeBatchMethod, map[string]any{"decoder": uint32(math.MaxUint32), "lines": []string{}})
	if err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("<&>\"", maxRequest/12) // 2.7 MiB raw; each quote escapes to two bytes
	lines := []string{big, big, "small", big, strings.Repeat("x", maxRequest+1), "tail"}
	var runs [][2]int
	for from := 0; from < len(lines); {
		end := batchEnd(lines, from, maxRequest-len(empty), (*Connector)(nil).jsonCodec())
		if end <= from {
			t.Fatalf("batchEnd(%d) = %d, made no progress", from, end)
		}
		req, err := encodeRequest(decodeBatchMethod, map[string]any{"decoder": uint32(math.MaxUint32), "lines": lines[from:end]})
		if err != nil {
			t.Fatal(err)
		}
		if len(req) > maxRequest && end-from > 1 {
			t.Errorf("lines %d..%d encode to %d bytes, over maxRequest %d", from, end, len(req), maxRequest)
		}
		runs = append(runs, [2]int{from, end})
		from = end
	}
	if len(runs) < 4 {
		t.Errorf("runs = %v, want the large lines split across several requests", runs)
	}
	if last := runs[len(runs)-1]; last != [2]int{5, 6} {
		t.Errorf("last run = %v, want the lone tail line", last)
	}
}

func TestBatchEvents(t *testing.T) {
	two := []string{"l0", "l1"}
	for name, tc := range map[string]struct {
		raw   string
		lines []string
		ok    bool
	}{
		"matching":  {`[[{"Kind":"text","Text":"a"}],[]]`, two, true},
		"short":     {`[[]]`, two, false},
		"long":      {`[[],[]]`, two[:1], false},
		"not array": {`{"a":1}`, two[:1], false},
		"null":      {`null`, two[:1], false},
	} {
		evs, rejected, err := batchEvents(json.RawMessage(tc.raw), tc.lines)
		if (err == nil) != tc.ok || (!tc.ok && !errors.Is(err, errRejected)) || (tc.ok && len(evs) != len(tc.lines)) || (!tc.ok && evs != nil) || rejected != nil {
			t.Errorf("%s: batchEvents = %v, %v, %v; want an error only if ok=%v", name, evs, rejected, err, tc.ok)
		}
	}
}

// One rejected element fails only its own line, as a rejected per-line
// driver.decode does; its siblings keep their events.
func TestBatchEventsRejectsOnlyTheBadElement(t *testing.T) {
	for name, raw := range map[string]string{
		"forged host_op": `[[{"Kind":"text","Text":"a"}],[{"Kind":"host_op"}]]`,
		"unknown field":  `[[{"Kind":"text","Text":"a"}],[{"nope":1}]]`,
		"not an events":  `[[{"Kind":"text","Text":"a"}],"x"]`,
	} {
		evs, rejected, err := batchEvents(json.RawMessage(raw), []string{"l0", " l1 "})
		if err != nil || len(evs) != 2 || len(rejected) != 2 || rejected[0] != nil || !errors.Is(rejected[1], errRejected) {
			t.Fatalf("%s: batchEvents = %v, %v, %v; want 2 lines and element 1 rejected", name, evs, rejected, err)
		}
		if len(evs[0]) != 1 || evs[0][0].Kind != "text" || evs[0][0].Text != "a" {
			t.Errorf("%s: good sibling = %v, want its text event", name, evs[0])
		}
		if len(evs[1]) != 1 || evs[1][0].Kind != driverkit.KindUnparsed || evs[1][0].Text != "l1" {
			t.Errorf("%s: bad element = %v, want one unparsed event carrying the line", name, evs[1])
		}
	}
}

// A guest answering a batch with the wrong shape fails every line it was sent,
// but a host-op line is decoded by core, so an answer about only those lines is
// no failure and a mixed batch reports the one failure.
func TestBatchDecoderWarnsOnWrongShapeAnswerOnlyForGuestLines(t *testing.T) {
	dir := os.Getenv("SPINDRIFT_CONNECTOR_FIXTURES_DIR")
	if dir == "" {
		t.Skip("SPINDRIFT_CONNECTOR_FIXTURES_DIR is unset; it names the dir holding the fixture Connector .wasm files")
	}
	wasm, err := os.ReadFile(filepath.Join(dir, "driver.wasm"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := Load(t.Context(), wasm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	var warned []error
	c.DecodeWarn = func(err error) { warned = append(warned, err) }
	cd := c.jsonCodec()
	cd.batch = func(_ context.Context, _ uint32, _ []string, result *json.RawMessage) error {
		*result = json.RawMessage(`[]`) // one element short of any non-empty batch
		return nil
	}
	start := hostop.SpindriftOp{Op: "pass_start", Pass: 2, Role: "review"}
	startLine := strings.TrimSuffix(hostop.EncodeSpindriftOp(start), "\n")

	got := c.newBatchDecoder(cd)([]string{"a", startLine, "b"})
	if len(warned) != 1 || !strings.Contains(warned[0].Error(), decodeBatchMethod) || !errors.Is(warned[0], errRejected) {
		t.Errorf("mixed batch: warnings = %v, want one rejection naming %s", warned, decodeBatchMethod)
	}
	if len(got) != 3 || got[0][0].Kind != driverkit.KindUnparsed || got[2][0].Kind != driverkit.KindUnparsed || len(got[1]) != 1 || *got[1][0].HostOp != start {
		t.Errorf("mixed batch: decoded %+v, want unparsed, host op, unparsed", got)
	}

	warned = nil
	got = c.newBatchDecoder(cd)([]string{startLine, startLine})
	if len(warned) != 0 {
		t.Errorf("host-only batch: warnings = %v, want none", warned)
	}
	if len(got) != 2 || len(got[0]) != 1 || len(got[1]) != 1 || *got[0][0].HostOp != start || *got[1][0].HostOp != start {
		t.Errorf("host-only batch: decoded %+v, want the host op twice", got)
	}
}

// The guest routes any request whose first byte is not '{' as raw, so a JSON
// request must never open with whitespace.
func TestEncodeRequestStartsWithBrace(t *testing.T) {
	for _, params := range []any{nil, map[string]any{}, "x", []string{" a"}} {
		req, err := encodeRequest("m", params)
		if err != nil {
			t.Fatal(err)
		}
		if len(req) == 0 || req[0] != '{' {
			t.Errorf("encodeRequest(%v) = %q, want a leading '{'", params, req)
		}
	}
}
