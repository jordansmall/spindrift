package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectorsandbox/connectorsandboxtest"
	"spindrift.dev/launcher/internal/connectorsetup"
	"spindrift.dev/launcher/internal/exitcode"
)

// answerBackend is a REST tracker backend for the fixture tracker Connector
// that answers every GET 200 with a strong ETag over the body (none when
// noValidators), and a bare 304 for a matching If-None-Match. It counts what
// it answered, so a test reads the replay off the wire rather than off
// the cache.
type answerBackend struct {
	*httptest.Server
	mu           sync.Mutex
	issues       []int // open issues, each labelled ready-for-agent
	noValidators bool
	failing      bool // answer every GET 500
	full, notMod int
	conditional  int // requests that carried an If-None-Match
}

func (b *answerBackend) counts() (full, notModified int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.full, b.notMod
}

func (b *answerBackend) setIssues(nums ...int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.issues = nums
}

func (b *answerBackend) setFailing(v bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failing = v
}

func newAnswerBackend(t *testing.T) *answerBackend {
	t.Helper()
	b := &answerBackend{issues: []int{42}}
	b.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.failing {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		body := []byte("[]")
		switch {
		case r.Method != http.MethodGet:
			http.NotFound(w, r)
			return
		case r.URL.Path == "/repos/o/r/issues":
			var out []map[string]any
			if strings.Contains(r.URL.Query().Get("labels"), "ready-for-agent") {
				for _, n := range b.issues {
					out = append(out, map[string]any{"number": n, "title": fmt.Sprint("issue ", n), "state": "open",
						"labels": []map[string]string{{"name": "ready-for-agent"}}})
				}
			}
			body, _ = json.Marshal(append([]map[string]any{}, out...))
		case strings.HasSuffix(r.URL.Path, "/dependencies"):
		case strings.HasPrefix(r.URL.Path, "/repos/o/r/issues/"):
			n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/repos/o/r/issues/"))
			body, _ = json.Marshal(map[string]any{"number": n, "title": fmt.Sprint("issue ", n), "state": "open",
				"labels": []map[string]string{{"name": "ready-for-agent"}}})
		default:
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("If-None-Match") != "" {
			b.conditional++
		}
		etag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
		if !b.noValidators && r.Header.Get("If-None-Match") == etag {
			b.notMod++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		b.full++
		if !b.noValidators {
			w.Header().Set("ETag", etag)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(b.Close)
	return b
}

// answerCacheRun is the demand verb, through mainRun, over the fixture
// tracker Connector reaching b; each call is one process-run's worth in the
// test's working directory.
type answerCacheRun struct {
	t   *testing.T
	b   *answerBackend
	dir string
}

func newAnswerCacheRun(t *testing.T) *answerCacheRun {
	t.Helper()
	b := newAnswerBackend(t)
	setFullyLocalEnv(t)
	setKnob(t, "ISSUE_TRACKER", "fixture")
	setKnob(t, "REPO_SLUG", "o/r")
	setArtifact(t, "RUNTIME", "echo")
	host := strings.TrimPrefix(b.URL, "https://")
	row := backendrows.Row{
		Name: "fixture", DisplayName: "Fixture", Module: fixtureModule(t, "tracker-writes-full.wasm"), Axes: []string{"tracker"},
		CredentialEnv: "FIXTURE_TOKEN",
		Routes:        []connectorhost.Route{{Method: http.MethodGet, Host: host, Path: "/repos/{repo}"}},
	}
	rows, err := json.Marshal([]backendrows.Row{row})
	if err != nil {
		t.Fatal(err)
	}
	doc := *testDoc
	doc.Backends = rows
	useDoc(t, &doc)
	t.Cleanup(backendkit.ConnectorOptionsForTest(backendrows.Options{Client: b.Client(), PublicForTest: connectorhost.LoopbackForTest}))
	prev := newConnectorRuntime
	t.Cleanup(func() { newConnectorRuntime = prev })
	newConnectorRuntime = func(in connectorsetup.Input, opts connectorsetup.Options) (*connectorruntime.Runtime, error) {
		opts.Sandbox = connectorsandboxtest.InProcess()
		return prev(in, opts)
	}
	t.Setenv("FIXTURE_TOKEN", "token-a")
	dir := t.TempDir()
	t.Chdir(dir)
	return &answerCacheRun{t: t, b: b, dir: dir}
}

func (r *answerCacheRun) cachePath() string {
	return connectorhost.AnswerCachePath(r.dir)
}

// demand runs `spindrift demand args...` and returns the one stdout record.
func (r *answerCacheRun) demand(args ...string) string {
	r.t.Helper()
	var stdout, stderr bytes.Buffer
	code := mainRunKnobsAsFlags(r.t, append([]string{"demand"}, args...), &stdout, &stderr)
	if code != int(exitcode.DemandAnswered) {
		r.t.Fatalf("code = %d, want %d; stdout = %q, stderr = %q", code, exitcode.DemandAnswered, stdout.String(), stderr.String())
	}
	return stdout.String()
}

// reads is the full and the 304 answers the backend gave since the last call.
func (r *answerCacheRun) reads() (full, notModified int) {
	r.t.Helper()
	full, notModified = r.b.counts()
	r.b.mu.Lock()
	r.b.full, r.b.notMod = 0, 0
	r.b.mu.Unlock()
	return full, notModified
}

func workReady(t *testing.T, stdout string) int {
	t.Helper()
	rec := decodeOneRecord(t, stdout)
	if rec.Error != nil || rec.Kinds == nil {
		t.Fatalf("record = %+v, want an answer", rec)
	}
	return rec.Kinds.Work.Ready
}

// A second run in the same working directory replays every unchanged read from
// the stored answers: the record is byte-identical and the backend gives no
// full answer, only 304s.
func TestMainRun_Demand_AnswerCacheReplaysUnchangedReadsOverHTTP(t *testing.T) {
	r := newAnswerCacheRun(t)

	first := r.demand("--answer-cache")
	full1, notMod1 := r.reads()
	// A repeat of one read inside the run replays too, so notMod1 may be
	// nonzero; what the empty cache guarantees is that the first read of each
	// request is in full.
	if full1 == 0 {
		t.Fatalf("first run: %d full, %d 304; want full reads from an empty cache", full1, notMod1)
	}
	if got := workReady(t, first); got != 1 {
		t.Fatalf("first record work.ready = %d, want 1", got)
	}

	second := r.demand("--answer-cache")
	full2, notMod2 := r.reads()
	if second != first {
		t.Errorf("second record = %q, want the first's %q", second, first)
	}
	if full2 != 0 || notMod2 != full1+notMod1 {
		t.Errorf("second run: %d full, %d 304; want 0 full and %d 304 (every request revalidated)", full2, notMod2, full1+notMod1)
	}
}

// A queue that changed between the runs fails the validator, so the second
// record is the fresh one.
func TestMainRun_Demand_AnswerCacheChangedQueueGivesTheFreshRecord(t *testing.T) {
	r := newAnswerCacheRun(t)
	r.demand("--answer-cache")
	r.reads()

	r.b.setIssues(42, 43)
	second := r.demand("--answer-cache")
	if got := workReady(t, second); got != 2 {
		t.Errorf("second record work.ready = %d, want the changed queue's 2", got)
	}
	if full, _ := r.reads(); full == 0 {
		t.Error("second run made no full read, want the changed list read in full")
	}
}

// Without --answer-cache demand sends no validator, writes no file, and makes
// the same reads every run, the same count a cached first run makes.
func TestMainRun_Demand_WithoutAnswerCacheReadsInFullEveryRun(t *testing.T) {
	r := newAnswerCacheRun(t)

	first := r.demand()
	full1, notMod1 := r.reads()
	second := r.demand()
	full2, notMod2 := r.reads()
	if second != first {
		t.Errorf("second record = %q, want the first's %q", second, first)
	}
	if full1 == 0 || full2 != full1 || notMod1 != 0 || notMod2 != 0 {
		t.Errorf("reads = %d full/%d 304 then %d full/%d 304, want the same full count each run and no 304", full1, notMod1, full2, notMod2)
	}
	if r.b.conditional != 0 {
		t.Errorf("%d requests carried If-None-Match, want none", r.b.conditional)
	}
	if _, err := os.Stat(r.cachePath()); !os.IsNotExist(err) {
		t.Errorf("stat %s: err = %v, want not exist", r.cachePath(), err)
	}

	// The cached first run makes the same requests; only its repeats replay.
	r.demand("--answer-cache")
	if full, notMod := r.reads(); full+notMod != full1 {
		t.Errorf("a first cached run made %d requests, want the same %d as an uncached one", full+notMod, full1)
	}
}

// A stored answer is keyed by credential: a run under another token reads in
// full and gets the same record, never a replay of the first token's answer.
func TestMainRun_Demand_AnswerCacheIsKeyedByCredential(t *testing.T) {
	r := newAnswerCacheRun(t)
	first := r.demand("--answer-cache")
	full1, notMod1 := r.reads()

	t.Setenv("FIXTURE_TOKEN", "token-b")
	second := r.demand("--answer-cache")
	full2, notMod2 := r.reads()
	if second != first {
		t.Errorf("record under another token = %q, want %q", second, first)
	}
	if full2 != full1 || notMod2 != notMod1 {
		t.Errorf("other token: %d full, %d 304; want a cold run's %d full, %d 304", full2, notMod2, full1, notMod1)
	}
}

// A cache file that does not parse is an empty cache: one full pass, a normal
// record, and a valid file left behind for the next run to replay from.
func TestMainRun_Demand_AnswerCacheCorruptFileIsTreatedAsEmpty(t *testing.T) {
	r := newAnswerCacheRun(t)
	if err := os.MkdirAll(filepath.Dir(r.cachePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cachePath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := r.demand("--answer-cache")
	full1, notMod1 := r.reads()
	if got := workReady(t, rec); got != 1 || full1 == 0 {
		t.Errorf("work.ready = %d with %d full reads, want 1 from full reads", got, full1)
	}

	r.demand("--answer-cache")
	if full, notMod := r.reads(); full != 0 || notMod != full1+notMod1 {
		t.Errorf("run after the corrupt one: %d full, %d 304; want the rewritten cache to replay all %d", full, notMod, full1+notMod1)
	}
}

// A backend that sends no validator is read in full every run and leaves
// nothing in the cache to replay.
func TestMainRun_Demand_AnswerCacheStoresNothingWithoutValidators(t *testing.T) {
	r := newAnswerCacheRun(t)
	r.b.noValidators = true

	first := r.demand("--answer-cache")
	full1, _ := r.reads()
	second := r.demand("--answer-cache")
	full2, notMod2 := r.reads()
	if second != first || workReady(t, second) != 1 {
		t.Errorf("records = %q then %q, want equal with work.ready 1", first, second)
	}
	if full1 == 0 || full2 != full1 || notMod2 != 0 || r.b.conditional != 0 {
		t.Errorf("reads = %d full then %d full/%d 304, %d conditional; want full reads every run", full1, full2, notMod2, r.b.conditional)
	}
	raw, err := os.ReadFile(r.cachePath())
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Entries map[string]json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Entries) != 0 {
		t.Errorf("cache file = %s (err %v), want no entries", raw, err)
	}
}

// cacheEntryKeys is the keys of the entries in the stored file.
func cacheEntryKeys(t *testing.T, path string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Entries map[string]json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("cache file %s: %v", raw, err)
	}
	keys := map[string]bool{}
	for k := range file.Entries {
		keys[k] = true
	}
	return keys
}

// A file of another file version is a miss: the probe reads in full, answers
// correctly, and its save leaves a file the following run replays from.
func TestMainRun_Demand_AnswerCacheOtherFileVersionIsAMiss(t *testing.T) {
	r := newAnswerCacheRun(t)
	r.demand("--answer-cache")
	full0, notMod0 := r.reads()
	stored, err := os.ReadFile(r.cachePath())
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Replace(stored, []byte(`"version":1`), []byte(`"version":99`), 1)
	if bytes.Equal(other, stored) {
		t.Fatalf("cache file %s has no version 1 to replace", stored)
	}
	if err := os.WriteFile(r.cachePath(), other, 0o600); err != nil {
		t.Fatal(err)
	}

	rec := r.demand("--answer-cache")
	full1, notMod1 := r.reads()
	if got := workReady(t, rec); got != 1 {
		t.Errorf("work.ready = %d, want 1", got)
	}
	if full1 != full0 || notMod1 != notMod0 {
		t.Errorf("other version: %d full, %d 304; want a cold run's %d full, %d 304", full1, notMod1, full0, notMod0)
	}

	r.demand("--answer-cache")
	if full, notMod := r.reads(); full != 0 || notMod != full0+notMod0 {
		t.Errorf("run after the overwrite: %d full, %d 304; want all %d replayed", full, notMod, full0+notMod0)
	}
}

// An issue that left the queue drops out of the file on the next save: the run
// looked up nothing for it, so its entry is not kept, while the issue still
// queued keeps its entries.
func TestMainRun_Demand_AnswerCacheDropsEntriesOfIssuesThatLeftTheQueue(t *testing.T) {
	r := newAnswerCacheRun(t)
	r.b.setIssues(42)
	r.demand("--answer-cache")
	stayer := cacheEntryKeys(t, r.cachePath())

	r.b.setIssues(42, 43)
	r.demand("--answer-cache")
	if both := cacheEntryKeys(t, r.cachePath()); len(both) <= len(stayer) {
		t.Fatalf("%d entries for issue 42 alone, %d with 43 queued; want 43 to add entries", len(stayer), len(both))
	}

	r.b.setIssues(42)
	if got := workReady(t, r.demand("--answer-cache")); got != 1 {
		t.Errorf("work.ready = %d, want 1", got)
	}
	if after := cacheEntryKeys(t, r.cachePath()); !maps.Equal(after, stayer) {
		t.Errorf("after 43 left: %d entries, want exactly the %d issue 42 alone leaves", len(after), len(stayer))
	}
}

// A probe that fails leaves the stored file exactly as it was: it saw only
// part of the queue and must not evict the rest.
func TestMainRun_Demand_AnswerCacheFailedProbeLeavesTheFileUntouched(t *testing.T) {
	r := newAnswerCacheRun(t)
	r.demand("--answer-cache")
	stored, err := os.ReadFile(r.cachePath())
	if err != nil {
		t.Fatal(err)
	}

	r.b.setFailing(true)
	var stdout, stderr bytes.Buffer
	if code := mainRunKnobsAsFlags(t, []string{"demand", "--answer-cache"}, &stdout, &stderr); code == int(exitcode.DemandAnswered) {
		t.Fatalf("code = %d with a failing backend, want a failure; stdout = %q", code, stdout.String())
	}
	after, err := os.ReadFile(r.cachePath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, stored) {
		t.Errorf("cache file changed by a failed probe:\nbefore %s\nafter  %s", stored, after)
	}
}
