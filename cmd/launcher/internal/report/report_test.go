package report

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkey"
)

func getenvFor(vals map[string]string) func(string) string {
	return func(k string) string { return vals[k] }
}

func TestFromEnv_RoundTrip(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })

	fd := int(w.Fd())
	var stderr bytes.Buffer
	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(fd)}), &stderr)
	if rep == nil {
		t.Fatalf("FromEnv returned nil, stderr: %s", stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr on success: %s", stderr.String())
	}

	rep.Box(dispatchkey.Issue("3627"), "initial", ".spindrift/logs/issue-3627.log", "work:3627@2026-05-01T08:00:00.000Z")
	rep.Settled(dispatchkey.Issue("3627"), "complete", "merged", "landed clean", "", "")
	w.Close()

	scanner := bufio.NewScanner(r)
	var recs []Record
	for scanner.Scan() {
		var rec Record
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			t.Fatalf("unmarshal %q: %v", scanner.Text(), err)
		}
		recs = append(recs, rec)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
	}
	wantBox := Record{Event: "box", Key: dispatchkey.Issue("3627"), Phase: "initial", PassLog: ".spindrift/logs/issue-3627.log", RecordID: "work:3627@2026-05-01T08:00:00.000Z"}
	if recs[0] != wantBox {
		t.Errorf("box record = %+v, want %+v", recs[0], wantBox)
	}
	wantSettled := Record{Event: "settled", Key: dispatchkey.Issue("3627"), State: "complete", Reason: "merged", Note: "landed clean"}
	if recs[1] != wantSettled {
		t.Errorf("settled record = %+v, want %+v", recs[1], wantSettled)
	}
}

// TestFromEnv_ChoreRoundTrip pins Box/Settled's Chore-keyed wire shape
// (issue #3878, #3988): a Chore-keyed record carries "chore", never
// "issue" — the wire's "issue" omitempty tag must actually elide the field,
// not just leave it "".
func TestFromEnv_ChoreRoundTrip(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })

	fd := int(w.Fd())
	var stderr bytes.Buffer
	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(fd)}), &stderr)
	if rep == nil {
		t.Fatalf("FromEnv returned nil, stderr: %s", stderr.String())
	}

	rep.Box(dispatchkey.Chore("bugs"), "initial", "", "")
	rep.Settled(dispatchkey.Chore("bugs"), "complete", "findings-filed", "2 filed", "", "")
	w.Close()

	scanner := bufio.NewScanner(r)
	var lines []string
	var recs []Record
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		var rec Record
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			t.Fatalf("unmarshal %q: %v", scanner.Text(), err)
		}
		recs = append(recs, rec)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2: %+v", len(recs), recs)
	}
	wantBox := Record{Event: "box", Key: dispatchkey.Chore("bugs"), Phase: "initial"}
	if recs[0] != wantBox {
		t.Errorf("box record = %+v, want %+v", recs[0], wantBox)
	}
	wantSettled := Record{Event: "settled", Key: dispatchkey.Chore("bugs"), State: "complete", Reason: "findings-filed", Note: "2 filed"}
	if recs[1] != wantSettled {
		t.Errorf("settled record = %+v, want %+v", recs[1], wantSettled)
	}
	for _, line := range lines {
		if strings.Contains(line, `"issue"`) {
			t.Errorf("line %q names issue, want it omitted entirely (omitempty)", line)
		}
	}
}

func TestFromEnv_Unset(t *testing.T) {
	var stderr bytes.Buffer
	rep := FromEnv(getenvFor(nil), &stderr)
	if rep != nil {
		t.Fatalf("FromEnv(unset) = %v, want nil", rep)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}
	// Nil-receiver methods must be no-ops, not panics.
	rep.Box(dispatchkey.Issue("1"), "initial", "", "")
	rep.Settled(dispatchkey.Issue("1"), "complete", "merged", "", "", "")
}

func TestFromEnv_RegularFileRefused(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "report-fd")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	defer f.Close()

	fd := int(f.Fd())
	var stderr bytes.Buffer
	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(fd)}), &stderr)
	if rep != nil {
		t.Fatalf("FromEnv(regular file) = %v, want nil", rep)
	}
	if !strings.Contains(stderr.String(), "not a pipe") {
		t.Errorf("stderr = %q, want mention of 'not a pipe'", stderr.String())
	}

	rep.Box(dispatchkey.Issue("1"), "initial", "", "") // no-op on nil, must not touch the file

	got, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("file was written: %q", got)
	}
}

func TestFromEnv_Malformed(t *testing.T) {
	cases := []struct {
		name string
		val  string
	}{
		{"non-numeric", "abc"},
		{"negative", "-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": tc.val}), &stderr)
			if rep != nil {
				t.Fatalf("FromEnv(%q) = %v, want nil", tc.val, rep)
			}
			if stderr.Len() == 0 {
				t.Errorf("FromEnv(%q): expected a stderr refusal line", tc.val)
			}
		})
	}
}

// clearCloseOnExec clears FD_CLOEXEC on fd. os.Pipe fds are already
// close-on-exec, so a test on a bare pipe would pass without FromEnv's own
// CloseOnExec; the production fd arrives via exec.Cmd.ExtraFiles, which
// clears the flag, and this reproduces that state (issue #3627).
func clearCloseOnExec(t *testing.T, fd int) {
	t.Helper()
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), uintptr(syscall.F_SETFD), 0); errno != 0 {
		t.Fatalf("fcntl F_SETFD clear on fd %d: %v", fd, errno)
	}
}

// TestFromEnv_CloseOnExec proves FromEnv itself re-establishes close-on-exec
// on a descriptor that starts without it — the ExtraFiles case above — so a
// subprocess spawned afterward cannot write to the same descriptor number.
func TestFromEnv_CloseOnExec(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	fd := int(w.Fd())
	clearCloseOnExec(t, fd)

	var stderr bytes.Buffer
	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(fd)}), &stderr)
	if rep == nil {
		t.Fatalf("FromEnv returned nil, stderr: %s", stderr.String())
	}

	script := fmt.Sprintf("echo hi >&%d", fd)
	cmd := exec.Command("/bin/sh", "-c", script)
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		t.Fatalf("subprocess write to fd %d succeeded, want failure (fd should be closed); output: %s", fd, out)
	}
}

// TestFromEnv_CloseOnExec_ControlFdStaysOpenWithoutFromEnv is the mutation
// control for the test above: without FromEnv the same spawn must succeed,
// so a no-op clearCloseOnExec cannot make that test pass for the wrong reason.
func TestFromEnv_CloseOnExec_ControlFdStaysOpenWithoutFromEnv(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	fd := int(w.Fd())
	clearCloseOnExec(t, fd)

	script := fmt.Sprintf("echo hi >&%d", fd)
	cmd := exec.Command("/bin/sh", "-c", script)
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("subprocess write to fd %d failed even without FromEnv, want success (control is broken): %v, output: %s", fd, runErr, out)
	}
}

// TestFromEnv_DoesNotOwnDescriptor pins the bug the Reporter.fd comment
// describes: FromEnv once wrapped fd in an *os.File, whose finalizer closed
// the parent's descriptor once the Reporter was unreachable.
func TestFromEnv_DoesNotOwnDescriptor(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	fd := int(w.Fd())
	var stderr bytes.Buffer
	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(fd)}), &stderr)
	if rep == nil {
		t.Fatalf("FromEnv returned nil, stderr: %s", stderr.String())
	}

	// Drop the only reference to rep and force finalizers to run.
	rep = nil
	runtime.GC()
	runtime.GC()

	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		t.Fatalf("fd %d was closed out from under us: Fstat: %v", fd, err)
	}

	if _, err := syscall.Write(fd, []byte("still writable\n")); err != nil {
		t.Fatalf("fd %d not writable after Reporter went out of scope: %v", fd, err)
	}
}

// TestSettled_LongNoteIsClippedToFitMaxLine drives Settled with a ~5000-byte
// note over a real pipe: the reader caps lines at MaxLine including the
// newline, so a long reason must be clipped rather than cost the whole record
// (#3627).
func TestSettled_LongNoteIsClippedToFitMaxLine(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })

	rep := &Reporter{fd: int(w.Fd())}
	note := strings.Repeat("a", 5000)
	rep.Settled(dispatchkey.Issue("123"), "blocked", "ci-red", note, "", "")
	w.Close()

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, MaxLine), MaxLine)
	if !scanner.Scan() {
		t.Fatalf("scan: no line produced, err: %v", scanner.Err())
	}
	line := scanner.Bytes()
	// +1 for the newline the reader also counts against MaxLine.
	if got := len(line) + 1; got > MaxLine {
		t.Fatalf("line length %d (incl. newline) exceeds MaxLine %d", got, MaxLine)
	}
	var rec Record
	if err := json.Unmarshal(line, &rec); err != nil {
		t.Fatalf("unmarshal %q: %v", line, err)
	}
	if rec.Event != "settled" || rec.Key != dispatchkey.Issue("123") || rec.State != "blocked" {
		t.Errorf("rec = %+v, want event=settled issue=123 state=blocked", rec)
	}
	if !strings.HasSuffix(rec.Note, "…") {
		t.Errorf("note = %q, want a trailing clip mark", rec.Note)
	}
	trimmed := strings.TrimSuffix(rec.Note, "…")
	if !strings.HasPrefix(note, trimmed) {
		t.Errorf("note %q is not a prefix of the original", trimmed)
	}
	if len(trimmed) >= len(note) {
		t.Errorf("note was not actually shortened: len(trimmed)=%d, len(original)=%d", len(trimmed), len(note))
	}
	if scanner.Scan() {
		t.Errorf("unexpected second line: %q", scanner.Bytes())
	}
}

// assertMaximalClip asserts the clipping contract for a too-long Note: the
// line fits MaxLine, the note keeps the clip mark, and the clip is maximal
// (one more rune would overflow).
func assertMaximalClip(t *testing.T, rec Record) {
	t.Helper()

	orig := []rune(rec.Note)
	line, ok := clippedLine(rec)
	if !ok {
		t.Fatalf("clippedLine reported ok=false for a %d-rune note; want a clipped record", len(orig))
	}
	if len(line) > MaxLine {
		t.Fatalf("line length %d (incl. newline) exceeds MaxLine %d", len(line), MaxLine)
	}
	var got Record
	if err := json.Unmarshal(bytes.TrimSuffix(line, []byte("\n")), &got); err != nil {
		t.Fatalf("unmarshal %q: %v", line, err)
	}
	if got.Event != rec.Event || got.Key != rec.Key || got.State != rec.State {
		t.Errorf("rec = %+v, want event/issue/state of %+v", got, rec)
	}
	if got.Note == "" {
		t.Fatalf("note field absent from a %d-byte line; a dropped reason is indistinguishable from no reason", len(line))
	}
	if !strings.HasSuffix(got.Note, clipMark) {
		t.Fatalf("note (%d runes) has no trailing clip mark %q", len([]rune(got.Note)), clipMark)
	}
	kept := []rune(strings.TrimSuffix(got.Note, clipMark))
	if len(kept) >= len(orig) {
		t.Fatalf("note was not shortened: kept %d runes of %d", len(kept), len(orig))
	}
	if string(orig[:len(kept)]) != string(kept) {
		t.Fatalf("surviving note is not a prefix of the original")
	}
	next := rec
	next.Note = string(orig[:len(kept)+1]) + clipMark
	longer, err := json.Marshal(next)
	if err != nil {
		t.Fatalf("marshal one-rune-longer candidate: %v", err)
	}
	if len(longer)+1 <= MaxLine {
		t.Fatalf("clip is not maximal: kept %d of %d runes for a %d-byte line, but %d runes encode to %d bytes, still within MaxLine %d",
			len(kept), len(orig), len(line), len(kept)+1, len(longer)+1, MaxLine)
	}
}

// TestSettled_NoteAllEscapedCharsStillFits covers the case a raw-byte bound
// gets wrong: a note made entirely of characters JSON escapes (each raw byte
// costs several bytes on the wire) must still yield a line within MaxLine —
// and must still carry as much of the note as fits, rather than clipping by a
// byte delta until nothing is left.
func TestSettled_NoteAllEscapedCharsStillFits(t *testing.T) {
	assertMaximalClip(t, Record{
		Event: EventSettled,
		Key:   dispatchkey.Issue("123"),
		State: "blocked",
		Note:  strings.Repeat(`"`, 5000),
	})
}

// TestSettled_LongNoteWithEscapedPunctuationKeepsMostOfIt pins maximality on
// prose where only some characters escape: a byte-delta clip keeps less the
// longer the reason gets.
func TestSettled_LongNoteWithEscapedPunctuationKeepsMostOfIt(t *testing.T) {
	assertMaximalClip(t, Record{
		Event: EventSettled,
		Key:   dispatchkey.Issue("123"),
		State: "blocked",
		Note:  strings.Repeat("checks failed: expected <div> & got <span>; retry aborted. ", 135),
	})
}

// TestEmit_ShortRecordUnchanged proves a record that already fits is written
// as plain json.Marshal output, with no clip mark.
func TestEmit_ShortRecordUnchanged(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })

	rep := &Reporter{fd: int(w.Fd())}
	rep.Settled(dispatchkey.Issue("123"), "complete", "manual", "landed clean", "", "")
	w.Close()

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	want := `{"v":1,"event":"settled","issue":"123","state":"complete","reason":"manual","note":"landed clean"}` + "\n"
	if string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestRecoverSettled_CarriesOutcome pins that only a recover run's settled
// record carries an outcome on the wire, and that it decodes back.
func TestRecoverSettled_CarriesOutcome(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	rep := &Reporter{fd: int(w.Fd())}
	rep.RecoverSettled(dispatchkey.Issue("123"), OutcomeLanded, "complete", "merged", "landed clean", "", "")
	rep.Settled(dispatchkey.Issue("124"), "complete", "merged", "landed clean", "", "")
	w.Close()

	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), got)
	}
	wantRecover := `{"v":1,"event":"settled","issue":"123","state":"complete","reason":"merged","outcome":"landed","note":"landed clean"}`
	if lines[0] != wantRecover {
		t.Errorf("recover line = %q, want %q", lines[0], wantRecover)
	}
	if strings.Contains(lines[1], `"outcome"`) {
		t.Errorf("dispatch settled line carries outcome: %q", lines[1])
	}
	var rec Record
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rec.Reason != "merged" {
		t.Errorf("decoded Reason = %q, want merged", rec.Reason)
	}
	if rec.Outcome != OutcomeLanded {
		t.Errorf("decoded Outcome = %q, want %q", rec.Outcome, OutcomeLanded)
	}
}

// TestClip_LastRuneOverflowKeepsAllButOne probes the top of the search range,
// the one input where the maximal prefix is every rune but the last: the note
// ends in a `<`, which escapes to six bytes, so dropping just that rune buys
// more room than the three-byte clip mark costs. An upper bound one rune too
// low silently clips further than needed on exactly this shape.
func TestClip_LastRuneOverflowKeepsAllButOne(t *testing.T) {
	rec := Record{Event: EventSettled, Key: dispatchkey.Issue("123"), State: "blocked", Note: "<"}
	for {
		l, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if len(l)+1 > MaxLine {
			break
		}
		rec.Note = "a" + rec.Note
	}
	assertMaximalClip(t, rec)
	kept := len([]rune(rec.Note)) - 1
	line, _ := clippedLine(rec)
	var got Record
	if err := json.Unmarshal(bytes.TrimSuffix(line, []byte("\n")), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if n := len([]rune(strings.TrimSuffix(got.Note, clipMark))); n != kept {
		t.Errorf("kept %d runes, want %d (all but the final escaped one)", n, kept)
	}
}

// A settled record names the PR the Dispatch opened or adopted as pr_url, and
// omits the key entirely when there is none.
func TestSettled_PRURLRoundTrip(t *testing.T) {
	with, err := json.Marshal(Record{Event: EventSettled, Key: dispatchkey.Issue("1"), State: "complete", PRURL: "https://example.test/pr/9"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with), `"pr_url":"https://example.test/pr/9"`) {
		t.Errorf("record = %s, want pr_url on the wire", with)
	}
	var got Record
	if err := json.Unmarshal(with, &got); err != nil {
		t.Fatal(err)
	}
	if got.PRURL != "https://example.test/pr/9" {
		t.Errorf("PRURL = %q after round trip", got.PRURL)
	}

	without, err := json.Marshal(Record{Event: EventSettled, Key: dispatchkey.Issue("1"), State: "complete"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), "pr_url") {
		t.Errorf("record = %s, want no pr_url when empty", without)
	}
}

// A model record round-trips through the Reporter's pipe with and without a
// role, and omits both keys from the wire when empty.
func TestModel_RoundTrip(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })

	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(int(w.Fd()))}), io.Discard)
	if rep == nil {
		t.Fatal("FromEnv returned nil")
	}
	rep.Model(dispatchkey.Issue("4744"), "claude-sonnet-5-5", "coordinator")
	rep.Model(dispatchkey.Chore("bugs"), "claude-haiku-4-5", "")
	w.Close()

	scanner := bufio.NewScanner(r)
	var lines []string
	var recs []Record
	for scanner.Scan() {
		var rec Record
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			t.Fatalf("unmarshal %q: %v", scanner.Text(), err)
		}
		lines = append(lines, scanner.Text())
		recs = append(recs, rec)
	}
	want := []Record{
		{Event: EventModel, Key: dispatchkey.Issue("4744"), Model: "claude-sonnet-5-5", ModelRole: "coordinator"},
		{Event: EventModel, Key: dispatchkey.Chore("bugs"), Model: "claude-haiku-4-5"},
	}
	if len(recs) != len(want) {
		t.Fatalf("got %d records, want %d: %+v", len(recs), len(want), recs)
	}
	for i := range want {
		if recs[i] != want[i] {
			t.Errorf("record %d = %+v, want %+v", i, recs[i], want[i])
		}
	}
	if !strings.Contains(lines[0], `"model":"claude-sonnet-5-5"`) || !strings.Contains(lines[0], `"model_role":"coordinator"`) {
		t.Errorf("line = %s, want model and model_role on the wire", lines[0])
	}
	if strings.Contains(lines[1], "model_role") {
		t.Errorf("line = %s, want no model_role when empty", lines[1])
	}
}

// TestCIWait_RoundTrip pins that a ci_wait record carries the key, PR URL and
// run URL over the wire and nothing else.
func TestCIWait_RoundTrip(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })

	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(int(w.Fd()))}), io.Discard)
	if rep == nil {
		t.Fatal("FromEnv returned nil")
	}
	rep.CIWait(dispatchkey.Issue("4961"), "https://github.com/o/r/pull/7", "https://github.com/o/r/actions/runs/9")
	w.Close()

	line, err := bufio.NewReader(r).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var got Record
	if err := json.Unmarshal(line, &got); err != nil {
		t.Fatalf("unmarshal %q: %v", line, err)
	}
	want := Record{Event: EventCIWait, Key: dispatchkey.Issue("4961"), PRURL: "https://github.com/o/r/pull/7", RunURL: "https://github.com/o/r/actions/runs/9"}
	if got != want {
		t.Errorf("record = %+v, want %+v", got, want)
	}
	if !strings.Contains(string(line), `"event":"ci_wait"`) {
		t.Errorf("line %q lacks event ci_wait", line)
	}
}

// TestImageBuild_RoundTrip pins that an image_build record is keyless on the
// wire: bootstrap sends it before any dispatch key exists.
func TestImageBuild_RoundTrip(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })

	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(int(w.Fd()))}), io.Discard)
	if rep == nil {
		t.Fatal("FromEnv returned nil")
	}
	rep.ImageBuild(ImageBuildStarted)
	rep.ImageBuild(ImageBuildFinished)
	w.Close()

	br := bufio.NewReader(r)
	for _, state := range []ImageBuildState{ImageBuildStarted, ImageBuildFinished} {
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var got Record
		if err := json.Unmarshal(line, &got); err != nil {
			t.Fatalf("unmarshal %q: %v", line, err)
		}
		if want := (Record{Event: EventImageBuild, State: string(state)}); got != want {
			t.Errorf("record = %+v, want %+v", got, want)
		}
		if want := `{"v":1,"event":"image_build","state":"` + string(state) + `"}` + "\n"; string(line) != want {
			t.Errorf("line = %q, want %q", line, want)
		}
	}
}

func TestImageBuild_NilReporterIsNoOp(t *testing.T) {
	var rep *Reporter
	rep.ImageBuild(ImageBuildStarted)
	rep.ImageBuild(ImageBuildFinished)
}

func TestEvents_UniqueAndWellFormed(t *testing.T) {
	wellFormed := regexp.MustCompile(`^[a-z_]+$`)
	seen := map[string]bool{}
	for _, e := range Events() {
		if !wellFormed.MatchString(e) {
			t.Errorf("event %q is not lower_snake", e)
		}
		if seen[e] {
			t.Errorf("event %q listed twice", e)
		}
		seen[e] = true
	}
}
