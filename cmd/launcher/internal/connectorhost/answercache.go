package connectorhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// answerCacheVersion tags the on-disk payload shape. Within one breaking series
// a new field must be optional and additive, so an older or newer build still
// reads the file; bump it only for a breaking shape change, which makes an old
// file load as empty rather than being misread.
const answerCacheVersion = 1

// answerCacheMaxBytes bounds the encoded cache file.
const answerCacheMaxBytes = 8 << 20

// cachedAnswer is one stored answer: the validators a conditional request
// echoes back, and the guest-readable response a 304 replays. Keys are one-way
// digests, so the file never holds a credential.
type cachedAnswer struct {
	ETag         string      `json:"etag,omitempty"`
	LastModified string      `json:"lastModified,omitempty"`
	Header       http.Header `json:"header,omitempty"`
	Body         []byte      `json:"body,omitempty"`
	// NotDueUntil is set instead of the HTTP fields by a Security source's
	// "not due until" answer; nil for an HTTP entry.
	NotDueUntil *time.Time `json:"notDueUntil,omitempty"`
}

// Entries stay raw so one undecodable entry is a miss, not a lost file.
type answerCachePayload struct {
	Version int                        `json:"version"`
	Entries map[string]json.RawMessage `json:"entries"`
}

// AnswerCachePath is the cache file under pwd. The path is fixed so the
// operator's reset gesture is deleting one file.
func AnswerCachePath(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "demand-answer-cache.json")
}

// AnswerCache holds stored answers by opaque key and persists them as one
// file under <pwd>/.spindrift/. It is safe for concurrent use.
type AnswerCache struct {
	path     string // "" when pwd was "": the cache lives in memory only
	maxBytes int

	mu      sync.Mutex
	entries map[string]cachedAnswer
	// lastUse maps each key get() hit or put() wrote this run to a monotonic
	// sequence number; Save persists only those, so an entry nobody asked for
	// this run (an issue that left the queue) ages out.
	lastUse map[string]uint64
	seq     uint64
}

// ReadAnswerCache reads the cache file under pwd. A missing, unreadable,
// corrupt or wrong-version file yields an empty cache, never an error: the
// cost is one full read, not a failed probe. An entry that fails to decode is
// skipped; the rest load. pwd == "" disables persistence.
func ReadAnswerCache(pwd string) *AnswerCache {
	c := &AnswerCache{
		maxBytes: answerCacheMaxBytes,
		entries:  map[string]cachedAnswer{},
		lastUse:  map[string]uint64{},
	}
	if pwd == "" {
		return c
	}
	c.path = AnswerCachePath(pwd)
	b, err := os.ReadFile(c.path)
	if err != nil {
		return c
	}
	var f answerCachePayload
	if err := json.Unmarshal(b, &f); err != nil || f.Version != answerCacheVersion {
		return c
	}
	for k, raw := range f.Entries {
		var a cachedAnswer
		if json.Unmarshal(raw, &a) == nil {
			c.entries[k] = a
		}
	}
	return c
}

func (c *AnswerCache) get(key string) (cachedAnswer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.entries[key]
	if ok {
		c.markUsed(key)
	}
	return a, ok
}

func (c *AnswerCache) put(key string, a cachedAnswer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = a
	c.markUsed(key)
}

// notDueKey namespaces a Security key apart from the HTTP entries' bare-hex
// keys, so the two kinds of entry share one file without colliding.
func notDueKey(key string) string { return "security " + key }

// NotDueUntil reports the instant stored for key when it is still after now.
// An elapsed instant is a miss and is not marked used, so it ages out on Save
// unless re-put. A nil cache always misses, so a caller without --answer-cache
// needs no branch.
func (c *AnswerCache) NotDueUntil(key string, now time.Time) (time.Time, bool) {
	if c == nil {
		return time.Time{}, false
	}
	key = notDueKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.entries[key]
	if !ok || a.NotDueUntil == nil || !a.NotDueUntil.After(now) {
		return time.Time{}, false
	}
	c.markUsed(key)
	return *a.NotDueUntil, true
}

// PutNotDueUntil stores at for key. A nil cache is a no-op.
func (c *AnswerCache) PutNotDueUntil(key string, at time.Time) {
	if c == nil {
		return
	}
	c.put(notDueKey(key), cachedAnswer{NotDueUntil: &at})
}

// markUsed records key as used this run, which is what lets Save keep it.
// It requires c.mu.
func (c *AnswerCache) markUsed(key string) {
	c.seq++
	c.lastUse[key] = c.seq
}

// encode returns the payload holding this run's used entries within maxBytes.
// Entries are taken most recently used first and one that does not fit is
// skipped, so a smaller older entry can still be kept after a larger recent
// one is dropped. Sizes are summed from each entry's own encoding plus the
// fixed envelope, so the bound holds for the bytes actually written.
func (c *AnswerCache) encode() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.lastUse))
	for k := range c.lastUse {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return c.lastUse[keys[i]] > c.lastUse[keys[j]] })
	envelope, err := json.Marshal(answerCachePayload{Version: answerCacheVersion, Entries: map[string]json.RawMessage{}})
	if err != nil {
		return nil, err
	}
	total := len(envelope)
	kept := map[string]json.RawMessage{}
	for _, k := range keys {
		raw, err := json.Marshal(c.entries[k])
		if err != nil {
			return nil, err
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		cost := len(kb) + 1 + len(raw) // key, colon, value
		if len(kept) > 0 {
			cost++ // comma
		}
		if total+cost > c.maxBytes {
			continue
		}
		total += cost
		kept[k] = raw
	}
	b, err := json.Marshal(answerCachePayload{Version: answerCacheVersion, Entries: kept})
	if err != nil {
		return nil, err
	}
	if len(b) > c.maxBytes {
		return nil, fmt.Errorf("encoded cache is %d bytes, over the %d byte bound", len(b), c.maxBytes)
	}
	return b, nil
}

// Save writes the entries this run used, within the size bound, and replaces
// the file atomically. It never re-reads the file: of two overlapping runs the
// last writer wins. It is a no-op when persistence is disabled.
func (c *AnswerCache) Save() error {
	if c.path == "" {
		return nil
	}
	b, err := c.encode()
	if err != nil {
		return fmt.Errorf("answer cache: marshaling cache: %w", err)
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("answer cache: creating cache dir: %w", err)
	}
	// Rename into place so a concurrent reader or a crash never sees a torn
	// file; the temp file shares dir so the rename is an atomic replace.
	// CreateTemp creates it 0600.
	tmp, err := os.CreateTemp(dir, ".demand-answer-cache-*.tmp")
	if err != nil {
		return fmt.Errorf("answer cache: creating temp file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("answer cache: writing temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("answer cache: closing temp file: %w", err)
	}
	if err := os.Rename(tmpPath, c.path); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("answer cache: renaming cache file into place: %w", err)
	}
	return nil
}
