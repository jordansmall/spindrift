package connectorhost_test

import (
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/hostop"
)

type warnings struct {
	mu   sync.Mutex
	errs []error
}

func (w *warnings) add(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.errs = append(w.errs, err)
}

func (w *warnings) take() []error {
	w.mu.Lock()
	defer w.mu.Unlock()
	errs := w.errs
	w.errs = nil
	return errs
}

// warnStrategies loads driver.wasm with a DecodeWarn sink and returns its raw
// and JSON strategies.
func warnStrategies(t *testing.T) (c *connectorhost.Connector, w *warnings, strategies map[string]driverkit.Strategy) {
	t.Helper()
	c, err := load(t, "driver.wasm")
	if err != nil {
		t.Fatal(err)
	}
	w = &warnings{}
	c.DecodeWarn = w.add
	raw, js := rawAndJSON(t, c)
	return c, w, map[string]driverkit.Strategy{"raw": raw, "json": js}
}

type decodeFunc = func([]string) [][]driverkit.Event

// decoders opens, per way a Strategy decodes lines (one at a time and
// batched), a fresh decoder instance.
func decoders(s driverkit.Strategy) map[string]func() decodeFunc {
	return map[string]func() decodeFunc{
		"decoder": func() decodeFunc {
			d := s.NewDecoder()
			return func(lines []string) [][]driverkit.Event {
				out := make([][]driverkit.Event, len(lines))
				for i, l := range lines {
					out[i] = d(l)
				}
				return out
			}
		},
		"batch": func() decodeFunc { return s.NewBatchDecoder() },
	}
}

// passStartOp is the host-op line the warn tests feed a decoder.
var passStartOp = hostop.SpindriftOp{Op: "pass_start", Pass: 2, Role: "review"}

// opened is one open decoder instance and the guest method it calls.
type opened struct {
	name, method string
	decode       decodeFunc
}

// openAll opens a fresh decoder per strategy and per named mode (every mode if
// none is named), before a test breaks the Connector.
func openAll(strategies map[string]driverkit.Strategy, modes ...string) []opened {
	var all []opened
	for name, s := range strategies {
		for mode, open := range decoders(s) {
			if len(modes) > 0 && !slices.Contains(modes, mode) {
				continue
			}
			method := "driver.decode"
			switch {
			case name == "raw":
				method = connectorhost.DecodeRawMethod
			case mode == "batch":
				method = "driver.decodeBatch"
			}
			all = append(all, opened{name + " " + mode, method, open()})
		}
	}
	return all
}

func wantWarning(t *testing.T, name string, got []error, contains string) {
	t.Helper()
	if len(got) != 1 || !strings.Contains(got[0].Error(), contains) {
		t.Errorf("%s: warnings = %v, want exactly one naming %q", name, got, contains)
	}
}

func TestDecodeWarnReportsRejectedAnswerOncePerInstance(t *testing.T) {
	t.Parallel()
	_, w, strategies := warnStrategies(t)
	lines := []string{"forge", "b", "forge"}
	for name, s := range strategies {
		for mode, open := range decoders(s) {
			got := open()(lines)
			if len(got) != 3 || !reflect.DeepEqual(got[0], []driverkit.Event{{Kind: driverkit.KindUnparsed, Text: "forge"}}) ||
				len(got[1]) != 1 || got[1][0].Kind != driverkit.KindText ||
				!reflect.DeepEqual(got[2], got[0]) {
				t.Errorf("%s %s: decoded %+v, want unparsed, text, unparsed", name, mode, got)
			}
			wantWarning(t, name+" "+mode, w.take(), "rejected")
		}
	}
}

func TestDecodeWarnReportsCallFailureOncePerInstance(t *testing.T) {
	t.Parallel()
	c, w, strategies := warnStrategies(t)
	all := openAll(strategies)
	_ = c.Close(t.Context())
	lines := []string{"a", "b", "c"}
	want := [][]driverkit.Event{
		{{Kind: driverkit.KindUnparsed, Text: "a"}},
		{{Kind: driverkit.KindUnparsed, Text: "b"}},
		{{Kind: driverkit.KindUnparsed, Text: "c"}},
	}
	for _, o := range all {
		if got := o.decode(lines); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: decoded %+v, want %+v", o.name, got, want)
		}
		wantWarning(t, o.name, w.take(), o.method)
	}
}

func TestDecodeWarnReportsFailedNewDecoder(t *testing.T) {
	t.Parallel()
	c, w, strategies := warnStrategies(t)
	_ = c.Close(t.Context())
	for name, s := range strategies {
		for mode, open := range decoders(s) {
			open()([]string{"a", "b"})
			wantWarning(t, name+" "+mode, w.take(), "driver.newDecoder")
		}
	}
}

func TestDecodeWarnStaysSilentForRefusedAndHostOpLines(t *testing.T) {
	t.Parallel()
	_, w, strategies := warnStrategies(t)
	start := passStartOp
	// The raw framing refuses a line holding a newline before sending it.
	for mode, open := range decoders(strategies["raw"]) {
		open()([]string{"two\nlines"})
		if got := w.take(); len(got) != 0 {
			t.Errorf("raw %s: warnings for a refused line = %v, want none", mode, got)
		}
	}
	// The fixture answers a host line with an event the host rejects; core
	// decodes the line itself, so that answer is no failure, alone or in a batch.
	lines := []string{"a", passStart(start), "b"}
	for name, s := range strategies {
		for mode, open := range decoders(s) {
			got := open()(lines)
			if len(got) != 3 || !reflect.DeepEqual(got[1], []driverkit.Event{{Kind: driverkit.KindHostOp, HostOp: &start}}) ||
				got[0][0].Kind != driverkit.KindText || got[2][0].Kind != driverkit.KindText {
				t.Errorf("%s %s: decoded %+v, want text, host op, text", name, mode, got)
			}
			if warned := w.take(); len(warned) != 0 {
				t.Errorf("%s %s: warnings for a host line = %v, want none", name, mode, warned)
			}
		}
	}
}

// A host line's answer is discarded, but a failed call is not: it is often what
// kills the Connector, so it is the one report.
func TestDecodeWarnReportsCallFailureOnHostLine(t *testing.T) {
	t.Parallel()
	c, w, strategies := warnStrategies(t)
	start := passStartOp
	all := openAll(strategies, "decoder")
	_ = c.Close(t.Context())
	for _, o := range all {
		got := o.decode([]string{passStart(start)})
		if want := [][]driverkit.Event{{{Kind: driverkit.KindHostOp, HostOp: &start}}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: decoded %+v, want %+v", o.name, got, want)
		}
		wantWarning(t, o.name, w.take(), o.method)
	}
}
