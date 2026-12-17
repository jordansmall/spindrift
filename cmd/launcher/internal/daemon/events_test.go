package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
)

// failWriter always fails, simulating a closed or full stdout.
type failWriter struct{}

func (failWriter) Write(_ []byte) (int, error) { return 0, errors.New("write failed: broken pipe") }

func TestEmitterEmit(t *testing.T) {
	var buf bytes.Buffer
	fixed := time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC)
	e := NewEmitter(&buf, io.Discard, func() time.Time { return fixed })

	exitCode := 0
	e.Emit(Event{
		Event:    "child_finish",
		Kind:     KindOf(dispatchkind.Work),
		Key:      dispatchkey.Issue("42"),
		Revision: "abc123",
		Exit:     &exitCode,
		Outcome:  "dispatched",
	})

	line := buf.String()
	if !strings.HasSuffix(line, "\n") {
		t.Fatalf("Emit: expected trailing newline, got %q", line)
	}
	if strings.Count(line, "\n") != 1 {
		t.Fatalf("Emit: expected exactly one newline (one record), got %q", line)
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSuffix(line, "\n")), &got); err != nil {
		t.Fatalf("Emit: invalid JSON: %v (%q)", err, line)
	}
	if got["time"] != "2026-09-19T12:00:00Z" {
		t.Errorf("time = %v, want 2026-09-19T12:00:00Z", got["time"])
	}
	if got["event"] != "child_finish" {
		t.Errorf("event = %v, want child_finish", got["event"])
	}
	if got["kind"] != "dispatch" {
		t.Errorf("kind = %v, want dispatch", got["kind"])
	}
	if got["issue"] != "42" {
		t.Errorf("issue = %v, want 42", got["issue"])
	}
	if got["exit"] != float64(0) {
		t.Errorf("exit = %v, want 0", got["exit"])
	}
	// wait and reason were left unset and must be omitted, not emitted as "".
	if _, ok := got["wait"]; ok {
		t.Errorf("wait present in output, want omitted: %v", got)
	}
	if _, ok := got["reason"]; ok {
		t.Errorf("reason present in output, want omitted: %v", got)
	}
}

// TestEventMarshalJSONProjectsKeyOntoIssueOrChore pins the wire shape
// (issue #3988): Key never appears as "key" on the wire, only as the
// "issue"/"chore" pair report.Record's own MarshalJSON already documents,
// and a keyless event (e.g. shutdown) carries neither.
func TestEventMarshalJSONProjectsKeyOntoIssueOrChore(t *testing.T) {
	issueLine, err := json.Marshal(Event{Event: "box", Key: dispatchkey.Issue("42")})
	if err != nil {
		t.Fatalf("marshal issue-keyed event: %v", err)
	}
	if !strings.Contains(string(issueLine), `"issue":"42"`) {
		t.Errorf("issue-keyed event = %s, want it to contain %q", issueLine, `"issue":"42"`)
	}
	if strings.Contains(string(issueLine), `"chore"`) {
		t.Errorf("issue-keyed event = %s, want no \"chore\" field", issueLine)
	}

	choreLine, err := json.Marshal(Event{Event: "box", Key: dispatchkey.Chore("bugs")})
	if err != nil {
		t.Fatalf("marshal chore-keyed event: %v", err)
	}
	if !strings.Contains(string(choreLine), `"chore":"bugs"`) {
		t.Errorf("chore-keyed event = %s, want it to contain %q", choreLine, `"chore":"bugs"`)
	}
	if strings.Contains(string(choreLine), `"issue"`) {
		t.Errorf("chore-keyed event = %s, want no \"issue\" field", choreLine)
	}

	shutdownLine, err := json.Marshal(Event{Event: "shutdown", Reason: ShutdownDrain})
	if err != nil {
		t.Fatalf("marshal keyless event: %v", err)
	}
	if strings.Contains(string(shutdownLine), `"issue"`) || strings.Contains(string(shutdownLine), `"chore"`) {
		t.Errorf("keyless event = %s, want neither \"issue\" nor \"chore\"", shutdownLine)
	}
}

func TestEmitterOmitsEmptyExit(t *testing.T) {
	var buf bytes.Buffer
	e := newTestEmitter(&buf)
	e.Emit(Event{Event: "idle", Wait: "30s"})

	var got map[string]any
	if err := json.Unmarshal(bytes.TrimSuffix(buf.Bytes(), []byte("\n")), &got); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, ok := got["exit"]; ok {
		t.Errorf("exit present in output when nil, want omitted: %v", got)
	}
	if got["wait"] != "30s" {
		t.Errorf("wait = %v, want 30s", got["wait"])
	}
}

func TestEmitterKeepsPresetTime(t *testing.T) {
	var buf bytes.Buffer
	e := newTestEmitter(&buf)
	e.Emit(Event{Event: "child_start", Time: "2026-03-04T05:06:07Z"})
	e.Emit(Event{Event: "idle"})

	var got []Event
	dec := json.NewDecoder(&buf)
	for dec.More() {
		var ev Event
		if err := dec.Decode(&ev); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		got = append(got, ev)
	}
	if len(got) != 2 {
		t.Fatalf("events = %d, want 2", len(got))
	}
	if got[0].Time != "2026-03-04T05:06:07Z" {
		t.Errorf("preset time = %q, want it kept", got[0].Time)
	}
	if want := time.Unix(0, 0).UTC().Format(time.RFC3339); got[1].Time != want {
		t.Errorf("unset time = %q, want emitter clock %q", got[1].Time, want)
	}
}

func TestEmitterEncodeFailureReportsDiagnosticAndDoesNotPanic(t *testing.T) {
	var errBuf bytes.Buffer
	e := newTestEmitterErr(failWriter{}, &errBuf)
	e.Emit(Event{Event: "child_start"}) // must not panic despite the write failure

	if got := errBuf.String(); !strings.Contains(got, "daemon: event stream write failed") {
		t.Fatalf("errW = %q, want it to contain %q", got, "daemon: event stream write failed")
	}
}

func TestNewEmitterNilErrWDoesNotPanicOnWriteFailure(t *testing.T) {
	e := NewEmitter(failWriter{}, nil, time.Now)
	e.Emit(Event{Event: "child_start"}) // must not panic: nil errW defaults to io.Discard
}

// eventDiff renders wantEvents' mismatch report as its own function so a
// self-test can inspect it without failing the suite. It reports the first diverging index ("<missing>" past
// got's end, "<none>" past want's end), both full sequences, then msg.
// Returns "" when the sequences match exactly.
func eventDiff(got, want []string, msg string) string {
	longest := len(got)
	if len(want) > longest {
		longest = len(want)
	}
	for i := 0; i < longest; i++ {
		g := "<missing>"
		if i < len(got) {
			g = got[i]
		}
		w := "<none>"
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			return fmt.Sprintf("event sequence mismatch at index %d: got %q, want %q\n got:  %v\n want: %v\n%s",
				i, g, w, got, want, msg)
		}
	}
	return ""
}

// wantEvents decodes buf's JSON-lines event stream and asserts its event
// names are exactly want, in order. It returns the decoded events so a
// caller can go on to assert on their fields.
func wantEvents(t *testing.T, buf *bytes.Buffer, want []string, msg string) []Event {
	t.Helper()
	events := decodeEvents(t, buf)
	if diff := eventDiff(eventNames(events), want, msg); diff != "" {
		t.Fatalf("%s", diff)
	}
	return events
}

// wantEventPrefix is wantEvents for a test that pins only how the stream
// opens and leaves whatever follows it unconstrained. It renders a
// mismatch through the same eventDiff, so a prefix assertion reads the
// same as a whole-sequence one.
func wantEventPrefix(t *testing.T, buf *bytes.Buffer, want []string, msg string) []Event {
	t.Helper()
	events := decodeEvents(t, buf)
	names := eventNames(events)
	if len(names) > len(want) {
		names = names[:len(want)]
	}
	if diff := eventDiff(names, want, msg); diff != "" {
		t.Fatalf("%s", diff)
	}
	return events
}

func TestWantEventsMatchingSequenceReturnsDecodedEvents(t *testing.T) {
	var buf bytes.Buffer
	e := newTestEmitter(&buf)
	e.Emit(Event{Event: "child_start"})
	e.Emit(Event{Event: "child_finish"})

	events := wantEvents(t, &buf, []string{"child_start", "child_finish"}, "both events must appear in emission order")
	if len(events) != 2 {
		t.Fatalf("wantEvents returned %d events, want 2", len(events))
	}
}

func TestEventDiffNameMismatchReportsFirstDivergingIndex(t *testing.T) {
	diff := eventDiff([]string{"a", "b", "c"}, []string{"a", "x", "c"}, "why clause")
	if diff == "" {
		t.Fatalf("eventDiff = \"\", want a non-empty mismatch report")
	}
	if !strings.Contains(diff, "index 1") || !strings.Contains(diff, `"b"`) || !strings.Contains(diff, `"x"`) {
		t.Fatalf("eventDiff = %q, want it to name index 1, got \"b\", want \"x\"", diff)
	}
	if !strings.Contains(diff, "why clause") {
		t.Fatalf("eventDiff = %q, want it to include the msg", diff)
	}
}

func TestEventDiffLengthMismatchReportsMissingOrNone(t *testing.T) {
	shortGot := eventDiff([]string{"a"}, []string{"a", "b"}, "")
	if !strings.Contains(shortGot, "<missing>") {
		t.Fatalf("eventDiff (got shorter) = %q, want it to mark the missing tail with <missing>", shortGot)
	}
	longGot := eventDiff([]string{"a", "b"}, []string{"a"}, "")
	if !strings.Contains(longGot, "<none>") {
		t.Fatalf("eventDiff (got longer) = %q, want it to mark want's exhausted tail with <none>", longGot)
	}
}

func TestEventDiffMatchReturnsEmpty(t *testing.T) {
	if diff := eventDiff([]string{"a", "b"}, []string{"a", "b"}, "msg"); diff != "" {
		t.Fatalf("eventDiff on matching sequences = %q, want \"\"", diff)
	}
}

func TestEmitterMultipleEmitsOneLineEach(t *testing.T) {
	var buf bytes.Buffer
	e := newTestEmitter(&buf)
	e.Emit(Event{Event: "child_start"})
	e.Emit(Event{Event: "halt", Reason: "host-tainted"})

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d: %q", len(lines), buf.String())
	}
	for _, l := range lines {
		var got map[string]any
		if err := json.Unmarshal([]byte(l), &got); err != nil {
			t.Fatalf("invalid JSON line %q: %v", l, err)
		}
	}
}

func TestEventHandoffFieldsRoundTrip(t *testing.T) {
	in := Event{Event: "self_update", Phase: "handoff", Revision: "rev1", FromPath: "/nix/store/a", ToPath: "/nix/store/b", Slots: []int{0, 2}}
	line, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"from_path":"/nix/store/a"`, `"to_path":"/nix/store/b"`, `"slots":[0,2]`} {
		if !strings.Contains(string(line), want) {
			t.Errorf("line = %s, want %s", line, want)
		}
	}
	var out Event
	if err := json.Unmarshal(line, &out); err != nil {
		t.Fatal(err)
	}
	if out.FromPath != in.FromPath || out.ToPath != in.ToPath || len(out.Slots) != 2 || out.Slots[1] != 2 {
		t.Errorf("round trip = %+v, want %+v", out, in)
	}
}

// TestEmitterPublishHalted pins the shared pre-pool halt publisher: it lands a
// StateHalted status naming the caller's reason and kinds, warns on errW when
// the write fails, and is a silent no-op for a nil writer (the instance-lock
// refusal must never touch the live holder's file).
func TestEmitterPublishHalted(t *testing.T) {
	clock := func() time.Time { return time.Unix(0, 0).UTC() }
	kinds := []Kind{KindOf(dispatchkind.Work)}

	t.Run("written", func(t *testing.T) {
		dir := t.TempDir()
		var errW bytes.Buffer
		em := NewEmitter(&bytes.Buffer{}, &errW, clock)

		em.PublishHalted(NewStatusWriter(dir, clock), kinds, "preflight: doctor-config-invalid")

		if errW.Len() != 0 {
			t.Fatalf("errW = %q, want empty on a successful write", errW.String())
		}
		report, err := ReadStatus(dir)
		if err != nil {
			t.Fatalf("ReadStatus: %v", err)
		}
		if report.Status == nil {
			t.Fatal("status file missing after PublishHalted")
		}
		if report.Status.State != StateHalted {
			t.Errorf("state = %q, want %q", report.Status.State, StateHalted)
		}
		if report.Status.Reason != "preflight: doctor-config-invalid" {
			t.Errorf("reason = %q, want %q", report.Status.Reason, "preflight: doctor-config-invalid")
		}
		if len(report.Status.Kinds) != 1 || report.Status.Kinds[0] != kinds[0] {
			t.Errorf("kinds = %v, want %v", report.Status.Kinds, kinds)
		}
	})

	t.Run("write failure warns", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var errW bytes.Buffer
		em := NewEmitter(&bytes.Buffer{}, &errW, clock)

		em.PublishHalted(NewStatusWriter(filepath.Join(file, "dir"), clock), kinds, "x")

		if !strings.HasPrefix(errW.String(), "daemon: status file write failed: ") {
			t.Errorf("errW = %q, want the status-write warning", errW.String())
		}
	})

	t.Run("nil writer is silent", func(t *testing.T) {
		var errW bytes.Buffer
		em := NewEmitter(&bytes.Buffer{}, &errW, clock)

		em.PublishHalted(nil, kinds, "x")

		if errW.Len() != 0 {
			t.Errorf("errW = %q, want empty", errW.String())
		}
	})
}

// The default Ledger kind's key stays on the wire's unchanged "chore" field
// with no key_kind, which reads back as that kind; an explicit key_kind is
// honoured and an unknown one refused rather than mapped onto the default.
// Only the real kind table is reachable here, so the synthetic-kind round trip
// lives in the dispatchkey tests.
func TestEventKeyKindWire(t *testing.T) {
	key := dispatchkey.Chore("bugs")
	line, err := json.Marshal(Event{Event: "box", Key: key})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(line), "key_kind") {
		t.Errorf("default-kind event = %s, want no key_kind", line)
	}
	var got Event
	if err := json.Unmarshal(line, &got); err != nil || got.Key != key {
		t.Errorf("round trip: key = %+v, err = %v; want %+v", got.Key, err, key)
	}
	explicit := `{"event":"box","chore":"bugs","key_kind":"` + dispatchkind.DefaultLedger.Name + `"}`
	if err := json.Unmarshal([]byte(explicit), &got); err != nil || got.Key != key {
		t.Errorf("explicit key_kind: key = %+v, err = %v; want %+v", got.Key, err, key)
	}
	if err := json.Unmarshal([]byte(`{"event":"box","chore":"bugs","key_kind":"nope"}`), &got); err == nil {
		t.Error("unknown key_kind parsed without error")
	}
	slotLine, err := json.Marshal(HandoffSlot{Kind: "work", Key: key})
	if err != nil {
		t.Fatalf("marshal slot: %v", err)
	}
	var slot HandoffSlot
	if err := json.Unmarshal(slotLine, &slot); err != nil || slot.Key != key {
		t.Errorf("slot round trip: key = %+v, err = %v; want %+v", slot.Key, err, key)
	}
}
