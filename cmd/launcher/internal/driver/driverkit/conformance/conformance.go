// Package conformance is the kit a Driver's package calls from its own tests:
// Run replays a corpus of recorded Pass logs against a driverkit.Strategy and
// checks every observable output against the goldens beside each log. It never
// takes the Driver registry or another Driver's package, so a Driver proves
// itself over its own corpus alone (issue #5506). RunConnector runs the same
// corpus against the Driver's compiled Connector (.wasm) form.
//
// A corpus directory holds one subdirectory per case: a pass.jsonl, an
// optional render.json ({"topLevelRole": "..."}), an optional stdout.raw (the
// CLI's unfiltered stdout; pass.jsonl stands in when absent), and the
// *.golden.* files (rewritten under UPDATE_GOLDENS). It imports testing, so
// only _test.go files should import it.
package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/driver/corpus"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/golden"
	"spindrift.dev/launcher/internal/logscan"
	"spindrift.dev/launcher/internal/passmachine"
)

const (
	// heartbeatIssue is the issue number baked into every heartbeat golden.
	heartbeatIssue = "42"
	// maxChunk caps random chunk sizes above the shortest corpus line, so
	// splits land both mid-line and across line ends.
	maxChunk = 97
)

// RunConnector loads the Driver Connector compiled at wasmPath, builds its
// Strategy, and runs the same suite as Run over corpusDir. A load failure
// fails t.
func RunConnector(t *testing.T, wasmPath string, corpusDir string) {
	t.Helper()
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	c, err := connectorhost.Load(context.Background(), wasm)
	if err != nil {
		t.Fatalf("load %s: %v", wasmPath, err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	s, err := c.DriverStrategy()
	if err != nil {
		t.Fatalf("%s: %v", wasmPath, err)
	}
	Run(t, s, corpusDir)
	if slices.Contains(c.Capabilities, connectorhost.DecodeRawMethod) {
		t.Run("decodeRaw", func(t *testing.T) { CheckDecodeRaw(t, c, corpusDir) })
	}
}

type modelCall struct {
	Model string `json:"model"`
	Role  string `json:"role"`
}

// Run replays every case under corpusDir against s: one subtest per case for
// the goldens, the chunked heartbeat replay and the stream filter, plus a
// "credentials" subtest scanning every corpus file. A corpusDir with no case
// fails.
func Run(t *testing.T, s driverkit.Strategy, corpusDir string) {
	t.Helper()
	replayCorpus(t, s, corpusDir, allChecks)
}

// RunStreamFilter replays only the stream-filter check over every case under
// corpusDir, with the credential guard, for a Driver whose corpus carries no
// Pass-log goldens. A corpusDir with no case fails.
func RunStreamFilter(t *testing.T, s driverkit.Strategy, corpusDir string) {
	t.Helper()
	replayCorpus(t, s, corpusDir, streamFilterOnly)
}

// RunPassLog replays only the Pass-log goldens over every case under
// corpusDir, with the credential guard: what a reader of a finished log
// consumes, without the chunked heartbeat, stream-filter or batch-decode
// replays that dominate the cost on the wasm interpreter. A corpusDir with no
// case fails.
func RunPassLog(t *testing.T, s driverkit.Strategy, corpusDir string) {
	t.Helper()
	replayCorpus(t, s, corpusDir, passLogOnly)
}

// replay is what a case check needs beyond its directory. filtered is whether
// the Strategy declares a stream filter; update rewrites goldens.
type replay struct {
	s        driverkit.Strategy
	d        driverkit.Driver
	filtered bool
	update   bool
}

// scope is which checks replayCorpus runs on each case.
type scope int

const (
	allChecks scope = iota
	streamFilterOnly
	passLogOnly
)

func replayCorpus(t *testing.T, s driverkit.Strategy, corpusDir string, sc scope) {
	t.Helper()
	r := replay{
		s:        s,
		d:        driverkit.New(s),
		filtered: s.NewStreamFilter != nil,
		update:   golden.Update(),
	}
	for _, c := range caseDirs(t, corpusDir) {
		t.Run(c, func(t *testing.T) {
			if sc == streamFilterOnly {
				checkStream(t, r, filepath.Join(corpusDir, c))
				return
			}
			runCase(t, r, filepath.Join(corpusDir, c), sc)
		})
	}
	t.Run("credentials", func(t *testing.T) {
		checkNoCredentials(t, corpusDir)
	})
}

// caseDirs lists the case subdirectories of corpusDir, failing t when there
// are none so an unpopulated or misspelled directory cannot pass vacuously.
func caseDirs(t testing.TB, corpusDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(corpusDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read %s: %v", corpusDir, err)
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		t.Errorf("corpus %s has no case; add one at %s/<case>/pass.jsonl", corpusDir, corpusDir)
	}
	return names
}

// checkNoCredentials rejects any corpus file, log or golden, holding a
// credential-shaped string, an email or a host home path.
func checkNoCredentials(t testing.TB, corpusDir string) {
	t.Helper()
	violations, err := corpus.Scan(corpusDir)
	if err != nil {
		t.Errorf("scan %s: %v", corpusDir, err)
		return
	}
	for _, v := range violations {
		t.Errorf("%s; scrub it with go run ./internal/driver/corpus/scrub", v)
	}
}

// heartbeat feeds log through the Driver's heartbeat writer in the given
// chunk sizes (cycled), returning the raw bytes forwarded, the lines written,
// and the OnModel calls. Slices are never nil so they marshal as [].
func heartbeat(t *testing.T, d driverkit.Driver, log []byte, role string, chunks func() int) (raw []byte, lines []string, models []modelCall) {
	t.Helper()
	var rawBuf, out bytes.Buffer
	models = []modelCall{}
	w := d.NewHeartbeatWriter(&rawBuf, heartbeatIssue, &out, driverkit.RenderOptions{
		TopLevelRole: role,
		OnModel:      func(model, role string) { models = append(models, modelCall{model, role}) },
	})
	for rest := log; len(rest) > 0; {
		n := min(chunks(), len(rest))
		if _, err := w.Write(rest[:n]); err != nil {
			t.Fatalf("heartbeat Write: %v", err)
		}
		rest = rest[n:]
	}
	lines = []string{}
	if out.Len() > 0 {
		lines = strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	}
	return rawBuf.Bytes(), lines, models
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// runCase drives d over the case in dir through the Driver interface alone and
// compares each observable output against the golden beside the log.
func runCase(t *testing.T, r replay, dir string, sc scope) {
	t.Helper()
	d, update := r.d, r.update
	logPath := filepath.Join(dir, "pass.jsonl")
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	check := func(file string, produced []byte) {
		t.Helper()
		compare := golden.CompareOrUpdateText
		if strings.HasSuffix(file, ".json") {
			compare = func(p string, b []byte, u bool) error { return golden.CompareOrUpdateJSON(p, b, u) }
		}
		if err := compare(filepath.Join(dir, file), produced, update); err != nil {
			t.Error(err)
		}
	}

	class, err := d.ClassifyTransient(logPath)
	if err != nil {
		t.Fatalf("ClassifyTransient: %v", err)
	}
	check("classification.golden.json", marshal(t, class))

	report, _, err := d.ExtractUsageAfter(logPath, nil)
	if err != nil {
		t.Fatalf("ExtractUsageAfter: %v", err)
	}
	check("usage.golden.json", marshal(t, report))

	// An absent render.json renders under the Driver's default role.
	var opts driverkit.RenderOptions
	if b, err := os.ReadFile(filepath.Join(dir, "render.json")); err == nil {
		var cfg struct {
			TopLevelRole string `json:"topLevelRole"`
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			t.Fatalf("render.json: %v", err)
		}
		if cfg.TopLevelRole == "" {
			t.Fatal("render.json: topLevelRole is empty")
		}
		opts.TopLevelRole = cfg.TopLevelRole
	} else if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	transcript, err := d.RenderTranscript(logPath, opts)
	if err != nil {
		t.Fatalf("RenderTranscript: %v", err)
	}
	check("transcript.golden.txt", []byte(transcript))

	if opts.TopLevelRole == driverkit.ReviewerRole {
		check("verdict.golden.json", marshal(t, passmachine.Scan(transcript, passmachine.KindReview)))
	} else if err := golden.RemoveIfUpdate(filepath.Join(dir, "verdict.golden.json"), update); err != nil {
		t.Error(err)
	}

	result, err := d.ResultText(logPath)
	if err != nil {
		t.Fatalf("ResultText: %v", err)
	}
	check("result.golden.txt", []byte(result))

	exits := map[string]int{}
	for _, code := range []int{0, 1} {
		got, err := d.ResolveExit(logPath, code)
		if err != nil {
			t.Fatalf("ResolveExit(%d): %v", code, err)
		}
		exits[strconv.Itoa(code)] = got
	}
	check("resolve-exit.golden.json", marshal(t, exits))
	if sc == passLogOnly {
		return
	}

	raw, lines, models := heartbeat(t, d, log, opts.TopLevelRole, func() int { return len(log) })
	if !bytes.Equal(raw, log) {
		t.Errorf("single-write heartbeat forwarded %d bytes, want the %d-byte log unchanged", len(raw), len(log))
	}
	check("heartbeat.golden.json", marshal(t, map[string]any{"lines": lines, "onModel": models}))

	// Chunk stability is compare-only: the golden above is the single-write
	// result, never rewritten from a split run.
	for label, chunks := range chunkings() {
		gotRaw, gotLines, gotModels := heartbeat(t, d, log, opts.TopLevelRole, chunks)
		if !bytes.Equal(gotRaw, log) {
			t.Errorf("%s: forwarded bytes differ from the input", label)
		}
		if !reflect.DeepEqual(gotLines, lines) {
			t.Errorf("%s: heartbeat lines differ from the single-write run", label)
		}
		if !reflect.DeepEqual(gotModels, models) {
			t.Errorf("%s: OnModel calls differ from the single-write run", label)
		}
	}

	checkStream(t, r, dir)
	checkBatchDecode(t, r.s, dir)
}

// chunkings returns the chunk-size sources every chunked replay runs under:
// one byte at a time and three seeded random splits. Each call builds fresh
// generators, so no replay inherits another's position.
func chunkings() map[string]func() int {
	splits := map[string]func() int{"1-byte": func() int { return 1 }}
	for _, seed := range []int64{1, 2, 3} {
		rng := rand.New(rand.NewSource(seed))
		name := "random-seed-" + strconv.FormatInt(seed, 10)
		splits[name] = func() int { return 1 + rng.Intn(maxChunk) }
	}
	return splits
}

// filterRun feeds in through a fresh stream filter in the given chunk sizes
// (cycled) and returns what it wrote after Flush. A second Flush must add
// nothing.
func filterRun(
	t testing.TB, d driverkit.Driver, in []byte, chunks func() int,
) []byte {
	t.Helper()
	var out bytes.Buffer
	f := d.NewStreamFilter(&out)
	for rest := in; len(rest) > 0; {
		n := min(chunks(), len(rest))
		if _, err := f.Write(rest[:n]); err != nil {
			t.Fatalf("stream filter Write: %v", err)
		}
		rest = rest[n:]
	}
	if err := f.Flush(); err != nil {
		t.Fatalf("stream filter Flush: %v", err)
	}
	flushed := out.Len()
	if err := f.Flush(); err != nil {
		t.Fatalf("stream filter second Flush: %v", err)
	}
	if out.Len() != flushed {
		t.Errorf("a second Flush wrote %d more bytes", out.Len()-flushed)
	}
	return out.Bytes()
}

// checkStream replays the case's raw stdout through the Driver's stream
// filter. A Driver that declares a filter compares the whole-input output with
// stream.golden.txt; one that does not must forward the input unchanged, and
// UPDATE_GOLDENS deletes any stale stream.golden.txt (a normal run never fails
// on one). Every chunking must reproduce the whole-input output; that
// comparison never rewrites a golden.
func checkStream(t testing.TB, r replay, dir string) {
	t.Helper()
	d, filtered, update := r.d, r.filtered, r.update
	in, err := os.ReadFile(filepath.Join(dir, "stdout.raw"))
	if errors.Is(err, fs.ErrNotExist) {
		in, err = os.ReadFile(filepath.Join(dir, "pass.jsonl"))
	}
	if err != nil {
		t.Fatal(err)
	}
	whole := filterRun(t, d, in, func() int { return len(in) })
	goldenPath := filepath.Join(dir, "stream.golden.txt")
	if filtered {
		if err := golden.CompareOrUpdateText(goldenPath, whole, update); err != nil {
			t.Errorf("%v", err)
		}
	} else {
		if !bytes.Equal(whole, in) {
			t.Errorf("a Driver without a stream filter must forward its stdout "+
				"unchanged; got %d bytes for %d in", len(whole), len(in))
		}
		if err := golden.RemoveIfUpdate(goldenPath, update); err != nil {
			t.Errorf("%v", err)
		}
	}
	for label, chunks := range chunkings() {
		if got := filterRun(t, d, in, chunks); !bytes.Equal(got, whole) {
			t.Errorf("%s: stream filter output differs from the single-write run", label)
		}
	}
}

// checkBatchDecode decodes the case's Pass-log lines with the Strategy's batch
// decoder and with one fresh per-line decoder, and requires the same events for
// every line. The lines come from the scan the Pass-log readers use. The batch
// decoder runs once per batch size, so batches split mid-log cover state that
// carries across calls.
func checkBatchDecode(t testing.TB, s driverkit.Strategy, dir string) {
	t.Helper()
	if s.NewDecoder == nil {
		return
	}
	perLine, batched, ok := decodeAnswers(t, s, passLines(t, dir))
	if !ok {
		return
	}
	sameBatched(t, batched, func(_, i int) string { return perLine[i] }, "batch", "per-line")
}

// sameBatched requires every batch size's answers to equal want's, and
// logs the first difference as "<gotWho> decoded X, <wantWho> decoded Y".
func sameBatched(t testing.TB, got map[int][]string, want func(size, i int) string, gotWho, wantWho string) {
	t.Helper()
	for size, keys := range got {
		for i, key := range keys {
			if w := want(size, i); key != w {
				t.Errorf("batch size %d, line %d: %s decoded %s, %s decoded %s", size, i+1, gotWho, key, wantWho, w)
				return
			}
		}
	}
}

// CheckDecodeRaw requires, for every Pass-log line of every case under
// corpusDir, that c's raw decoding answers as its JSON decoding does: the
// per-line decoder against driver.decode, and the batch decoder at each size
// checkBatchDecode uses against driver.decodeBatch. It fails when c does not
// advertise driver.decodeRaw, so the comparison cannot pass vacuously.
func CheckDecodeRaw(t *testing.T, c *connectorhost.Connector, corpusDir string) {
	t.Helper()
	if !slices.Contains(c.Capabilities, connectorhost.DecodeRawMethod) {
		t.Fatalf("connector does not advertise %s (capabilities %v)", connectorhost.DecodeRawMethod, c.Capabilities)
	}
	raw, err := c.DriverStrategy()
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := c.DriverStrategyWithout(connectorhost.DecodeRawMethod)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range caseDirs(t, corpusDir) {
		t.Run(name, func(t *testing.T) {
			lines := passLines(t, filepath.Join(corpusDir, name))
			rawLine, rawBatched, ok := decodeAnswers(t, raw, lines)
			if !ok {
				return
			}
			fallbackLine, fallbackBatched, ok := decodeAnswers(t, fallback, lines)
			if !ok {
				return
			}
			for i := range lines {
				if rawLine[i] != fallbackLine[i] {
					t.Errorf("line %d: raw per-line decoded %s, driver.decode decoded %s", i+1, rawLine[i], fallbackLine[i])
					return
				}
			}
			sameBatched(t, rawBatched, func(size, i int) string { return fallbackBatched[size][i] }, "raw", "driver.decodeBatch")
		})
	}
}

// passLines returns the case's Pass-log lines from the scan the Pass-log
// readers use.
func passLines(t testing.TB, dir string) []string {
	t.Helper()
	var lines []string
	err := driverkit.ScanLog(filepath.Join(dir, "pass.jsonl"), logscan.SkipOversized, func(line string) {
		lines = append(lines, line)
	})
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// decodeAnswers decodes lines with one fresh per-line decoder, and with a fresh
// batch decoder per batch size, returning eventsKey for every line from each.
// ok is false once a batch decoder returned the wrong number of results.
func decodeAnswers(t testing.TB, s driverkit.Strategy, lines []string) (perLine []string, batched map[int][]string, ok bool) {
	t.Helper()
	perLine = make([]string, len(lines))
	decode := s.NewDecoder()
	for i, l := range lines {
		perLine[i] = eventsKey(t, decode(l))
	}
	batched = map[int][]string{}
	for _, size := range []int{len(lines), (len(lines) + 1) / 2, 3} {
		if _, done := batched[size]; size < 1 || done {
			continue
		}
		batch := s.BatchDecoder()
		for start := 0; start < len(lines); start += size {
			end := min(start+size, len(lines))
			got := batch(lines[start:end])
			if len(got) != end-start {
				t.Errorf("batch size %d, from line %d: decoder returned %d results for %d lines",
					size, start+1, len(got), end-start)
				return nil, nil, false
			}
			for _, evs := range got {
				batched[size] = append(batched[size], eventsKey(t, evs))
			}
		}
	}
	return perLine, batched, true
}

// eventsKey encodes a line's events for comparison; nil and empty agree.
func eventsKey(t testing.TB, evs []driverkit.Event) string {
	t.Helper()
	if len(evs) == 0 {
		return "[]"
	}
	b, err := json.Marshal(evs)
	if err != nil {
		t.Fatalf("marshal events: %v", err)
	}
	return string(b)
}
