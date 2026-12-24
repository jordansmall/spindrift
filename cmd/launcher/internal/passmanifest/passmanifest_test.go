package passmanifest

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/landdelta"
	"spindrift.dev/launcher/internal/usage"
)

// Issue #2983: a path that never existed (no outbox mounted, or a
// non-orchestrator box) degrades to (nil, nil), like an empty manifest.
func TestReadMissingFileReturnsNilNil(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")

	entries, err := Read(path)
	if err != nil {
		t.Fatalf("Read: got err %v, want nil", err)
	}
	if entries != nil {
		t.Errorf("Read: got %+v, want nil", entries)
	}
}

func TestReadEmptyArrayReturnsEmptySlice(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(path, []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := Read(path)
	if err != nil {
		t.Fatalf("Read: got err %v, want nil", err)
	}
	if len(entries) != 0 {
		t.Errorf("Read: got %+v, want empty", entries)
	}
}

func TestWriteThenReadRoundTrips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	want := []Entry{
		{Pass: 1, Kind: "implement", Verdict: "", OutcomeFound: false, Usage: usage.Usage{InputTokens: 10}},
		{Pass: 2, Kind: "review", Verdict: "BLOCK", OutcomeFound: false, Usage: usage.Usage{InputTokens: 20}},
		{Pass: 3, Kind: "land", Verdict: "", OutcomeFound: true, Usage: usage.Usage{InputTokens: 30}},
	}

	Write(path, want)

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Read: got %+v, want %+v", got, want)
	}
}

// Pins snake_case on-disk keys for a land entry's LandDelta (issue #3244):
// landdelta.Delta once serialized as bare Go field names ("Known"). The
// three cases are the three shapes Delta takes on a land entry.
func TestWriteLandEntryUsesSnakeCaseDeltaKeys(t *testing.T) {
	cases := []struct {
		name       string
		delta      landdelta.Delta
		wantSubstr string
	}{
		{
			name:       "known counted",
			delta:      landdelta.Delta{Known: true, Files: 2, Insertions: 41, Deletions: 3},
			wantSubstr: `"land_delta":{"known":true,"files":2,"insertions":41,"deletions":3}`,
		},
		{
			name:       "known zero",
			delta:      landdelta.Delta{Known: true},
			wantSubstr: `"land_delta":{"known":true}`,
		},
		{
			name:       "unknown with reason",
			delta:      landdelta.Delta{Known: false, Reason: "no reviewed-commit anchor"},
			wantSubstr: `"land_delta":{"known":false,"reason":"no reviewed-commit anchor"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "manifest.json")
			entries := []Entry{
				{Pass: 1, Kind: "land", OutcomeFound: true, LandDelta: &tc.delta},
			}

			Write(path, entries)

			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			got := string(b)
			if !strings.Contains(got, tc.wantSubstr) {
				t.Errorf("manifest JSON = %s, want it to contain %s (snake_case land_delta keys)", got, tc.wantSubstr)
			}
			for _, pascal := range []string{`"Known"`, `"Files"`, `"Insertions"`, `"Deletions"`, `"Reason"`} {
				if strings.Contains(got, pascal) {
					t.Errorf("manifest JSON = %s, want no bare Go field name %s", got, pascal)
				}
			}

			readBack, err := Read(path)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if !reflect.DeepEqual(readBack, entries) {
				t.Errorf("Read: got %+v, want %+v", readBack, entries)
			}
		})
	}
}

// A corrupt manifest is a real error the caller logs, unlike the
// missing-file case above, which returns (nil, nil).
func TestReadMalformedJSONReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := Read(path)
	if err == nil {
		t.Fatal("Read: got nil err, want non-nil for malformed JSON")
	}
	if entries != nil {
		t.Errorf("Read: got %+v, want nil entries alongside the error", entries)
	}
}

// Read bounds how much of the Box-authored manifest it buffers (issue #2983
// DoS finding). Past maxManifestBytes it errors, never the (nil, nil) that
// means "no manifest was ever written".
func TestReadOversizedFileReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	oversized := make([]byte, maxManifestBytes+100)
	for i := range oversized {
		oversized[i] = 'a'
	}
	if err := os.WriteFile(path, oversized, 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := Read(path)
	if err == nil {
		t.Fatal("Read: got nil err, want non-nil for oversized file")
	}
	if entries != nil {
		t.Errorf("Read: got %+v, want nil entries alongside the error", entries)
	}
}

// A Box can mkfifo the manifest path (issue #2983), and a read-only open of a
// writerless FIFO blocks forever. The 2s deadline keeps a regression from
// hanging the whole test binary.
func TestReadFIFODoesNotHang(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}

	type result struct {
		entries []Entry
		err     error
	}
	done := make(chan result, 1)
	go func() {
		entries, err := Read(path)
		done <- result{entries, err}
	}()

	select {
	case r := <-done:
		if r.err == nil {
			t.Fatal("Read: got nil err, want non-nil for a FIFO manifest path")
		}
		if r.entries != nil {
			t.Errorf("Read: got %+v, want nil entries alongside the error", r.entries)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read: did not return within 2s -- blocked opening the FIFO")
	}
}

// Pins the TOCTOU fix (issue #2983): with Lstat-then-Open, a Box renaming a
// FIFO over the regular file in between blocks Open forever. The swap
// goroutine and the repeated Read loop exist to hit that window.
func TestReadConcurrentFIFOSwapDoesNotHang(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	regular := []byte("[]")

	stop := make(chan struct{})
	swapErrs := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				swapErrs <- nil
				return
			default:
			}
			// Both swaps go through os.Rename rather than opening path
			// directly: an O_WRONLY open would block on whatever FIFO is
			// there, and racing Read's own O_NONBLOCK open of it would
			// report a broken pipe unrelated to the race under test.
			regularPath := path + ".reg"
			if err := os.WriteFile(regularPath, regular, 0o644); err != nil {
				swapErrs <- err
				return
			}
			if err := os.Rename(regularPath, path); err != nil {
				swapErrs <- err
				return
			}
			fifoPath := path + ".fifo"
			if err := syscall.Mkfifo(fifoPath, 0o644); err != nil {
				swapErrs <- err
				return
			}
			if err := os.Rename(fifoPath, path); err != nil {
				swapErrs <- err
				return
			}
		}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		type result struct {
			entries []Entry
			err     error
		}
		done := make(chan result, 1)
		go func() {
			entries, err := Read(path)
			done <- result{entries, err}
		}()

		select {
		case <-done:
			// Either outcome is fine; only prompt return is under test.
		// The regression blocks forever, so this bound only separates
		// "returned" from "never returns". At 500ms it tripped on loaded
		// aarch64-darwin CI builders, where the swap goroutine starves this
		// Read of a scheduler slot.
		case <-time.After(5 * time.Second):
			close(stop)
			t.Fatal("Read: did not return within 5s during a concurrent FIFO swap -- blocked opening a stale regular-file verdict")
		}
	}
	close(stop)
	if err := <-swapErrs; err != nil {
		t.Fatalf("swap goroutine: %v", err)
	}
}

// Pins the torn-read fix (issue #2983): a Write that truncates path in place
// lets a concurrent Read parse a partial file. A JSON error here is the bug.
func TestWriteIsAtomicUnderConcurrentRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		i := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			// Cycling the entry count varies the marshaled byte size every
			// iteration. A fixed-shape manifest could get lucky and never
			// expose an overwrite that shrinks the file mid-read.
			n := i%20 + 1
			entries := make([]Entry, n)
			for j := range entries {
				entries[j] = Entry{Pass: j + 1, Kind: "implement", Usage: usage.Usage{InputTokens: j}}
			}
			Write(path, entries)
			i++
		}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, err := Read(path)
		if err == nil {
			continue
		}
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) || errors.Is(err, io.ErrUnexpectedEOF) {
			close(stop)
			t.Fatalf("Read: got a JSON parse error during concurrent Write: %v (torn read of a non-atomic write)", err)
		}
		t.Fatalf("Read: got unexpected non-JSON error during concurrent Write: %v", err)
	}
	close(stop)
	<-done
}

// A Box can symlink the manifest path at an arbitrary host file (issue
// #2983); O_NOFOLLOW must fail the open.
func TestReadSymlinkReturnsError(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, []byte(`[{"pass":1,"kind":"implement","outcome_found":false,"usage":{}}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "manifest.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}

	entries, err := Read(path)
	if err == nil {
		t.Fatal("Read: got nil err, want non-nil for a symlinked manifest path")
	}
	if entries != nil {
		t.Errorf("Read: got %+v, want nil entries alongside the error (not the symlink target's contents)", entries)
	}
}

// StoppedBeforeLand keys only on where the loop stopped (issue #5984): a
// crashed land pass already cleared review, so it is not stopped before land.
func TestStoppedBeforeLand(t *testing.T) {
	e := func(kind string, found bool) Entry { return Entry{Kind: kind, OutcomeFound: found} }
	tests := []struct {
		name    string
		entries []Entry
		want    bool
	}{
		{"nil", nil, false},
		{"empty", []Entry{}, false},
		{"legacy only", []Entry{e("legacy", true), e("legacy", false)}, false},
		{"unknown kinds only", []Entry{e("", true), e("mystery", true)}, false},
		{"implement last", []Entry{e("implement", false)}, true},
		{"fix last", []Entry{e("implement", true), e("review", false), e("fix", false)}, true},
		{"implement then review", []Entry{e("implement", true), e("review", false)}, true},
		{"land with outcome", []Entry{e("implement", true), e("review", false), e("land", true)}, false},
		{"land crashed after approved review", []Entry{e("implement", true), e("review", false), e("land", false)}, false},
		{"land then fix", []Entry{e("implement", true), e("review", false), e("land", true), e("fix", false)}, true},
		{"land then delta-review", []Entry{e("implement", true), e("review", false), e("land", false), e("delta-review", false)}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := StoppedBeforeLand(tc.entries); got != tc.want {
				t.Errorf("StoppedBeforeLand(%+v) = %v, want %v", tc.entries, got, tc.want)
			}
		})
	}
}

// UnreviewedReady keys on the last review-loop work pass (issue #5973): only
// a land pass's own outcome, or a legacy resume after it, makes ready reviewed.
func TestUnreviewedReady(t *testing.T) {
	e := func(kind string, found bool) Entry { return Entry{Kind: kind, OutcomeFound: found} }
	tests := []struct {
		name    string
		entries []Entry
		want    bool
	}{
		{"implement ready, no later pass", []Entry{e("implement", true)}, true},
		{"implement ready then crashed review", []Entry{e("implement", true), e("review", false)}, true},
		{"implement, review approve, land ready", []Entry{e("implement", true), e("review", false), e("land", true)}, false},
		{"cap-committed land after blocked reviews", []Entry{e("implement", true), e("review", false), e("fix", true), e("review", false), e("land", true)}, false},
		{"fix ready, no land", []Entry{e("implement", true), e("review", false), e("fix", true)}, true},
		{"legacy loop", []Entry{e("legacy", true), e("legacy", true)}, false},
		{"legacy entry without outcome", []Entry{e("legacy", false)}, false},
		{"empty", []Entry{}, false},
		{"nil", nil, false},
		{"empty and unknown kinds only", []Entry{e("", true), e("mystery", true)}, false},
		{"delta-review after land", []Entry{e("implement", true), e("review", false), e("land", true), e("delta-review", false)}, false},
		{"land crashed after approved review", []Entry{e("implement", true), e("review", false), e("land", false)}, true},
		{"implement without outcome", []Entry{e("implement", false)}, true},
		{"nudge resume after unreviewed implement ready", []Entry{e("implement", true), e("legacy", true)}, true},
		{"land without outcome then legacy resume", []Entry{e("implement", true), e("review", false), e("land", false), e("legacy", true)}, false},
		{"land outcome of any status counts as reported", []Entry{e("implement", true), e("review", false), e("land", true)}, false},
		{"delta-review block that landed the approved commit", []Entry{e("implement", true), e("review", false), e("land", true), {Kind: "delta-review", Verdict: "BLOCK", ApprovedCommitLanded: true}}, false},
		{"land ready then legacy host fix passes", []Entry{e("implement", true), e("review", false), e("land", true), e("legacy", true), e("legacy", true)}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := UnreviewedReady(tc.entries); got != tc.want {
				t.Errorf("UnreviewedReady(%+v) = %v, want %v", tc.entries, got, tc.want)
			}
		})
	}
}

// RejectedLastAttempt names the rejected outcome line of a run whose land
// pass, and every pass after it, printed no accepted one.
func TestRejectedLastAttempt(t *testing.T) {
	e := func(kind string, found bool) Entry { return Entry{Kind: kind, OutcomeFound: found} }
	rej := func(kind, line string) Entry {
		return Entry{Kind: kind, RejectedOutcomeLine: line, RejectedOutcomeReason: "why " + line}
	}
	tests := []struct {
		name     string
		entries  []Entry
		wantLine string
	}{
		{"land rejected", []Entry{e("implement", true), e("review", false), rej("land", "L1")}, "L1"},
		{"land and resume rejected: last attempt", []Entry{e("review", false), rej("land", "L1"), rej("legacy", "L2")}, "L2"},
		{"land rejected, resume accepted", []Entry{e("review", false), rej("land", "L1"), e("legacy", true)}, ""},
		{"land rejected, resume printed nothing", []Entry{e("review", false), rej("land", "L1"), e("legacy", false)}, "L1"},
		{"land and resume rejected, last resume printed nothing", []Entry{e("review", false), rej("land", "L1"), rej("legacy", "L2"), e("legacy", false)}, "L2"},
		{"land accepted", []Entry{e("review", false), e("land", true)}, ""},
		{"stopped before land", []Entry{e("implement", true), rej("legacy", "L1")}, ""},
		{"legacy loop", []Entry{rej("legacy", "L1")}, ""},
		{"nil", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			line, reason, ok := RejectedLastAttempt(tc.entries)
			if ok != (tc.wantLine != "") || line != tc.wantLine {
				t.Fatalf("RejectedLastAttempt = (%q, %q, %v), want line %q", line, reason, ok, tc.wantLine)
			}
			if ok && reason != "why "+tc.wantLine {
				t.Errorf("reason = %q", reason)
			}
		})
	}
}

func TestApprovedCommitLanded(t *testing.T) {
	if ApprovedCommitLanded(nil) {
		t.Error("ApprovedCommitLanded(nil) = true, want false")
	}
	plain := []Entry{{Kind: "land", OutcomeFound: true}, {Kind: "delta-review", Verdict: "BLOCK"}}
	if ApprovedCommitLanded(plain) {
		t.Error("ApprovedCommitLanded(plain block) = true, want false")
	}
	landed := []Entry{plain[0], {Kind: "delta-review", Verdict: "BLOCK", ApprovedCommitLanded: true}}
	if !ApprovedCommitLanded(landed) {
		t.Error("ApprovedCommitLanded(fallback entry) = false, want true")
	}
}
