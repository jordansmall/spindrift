package connectorhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

// answerCacheVersion tags the on-disk payload shape. Bumping it on a field
// change makes an old file load as empty rather than being misread.
const answerCacheVersion = 1

// cachedAnswer is one stored answer: the validators a conditional request
// echoes back, and the guest-readable response a 304 replays. Keys are one-way
// digests, so the file never holds a credential.
type cachedAnswer struct {
	ETag         string      `json:"etag,omitempty"`
	LastModified string      `json:"lastModified,omitempty"`
	Header       http.Header `json:"header,omitempty"`
	Body         []byte      `json:"body,omitempty"`
}

type answerCachePayload struct {
	Version int                     `json:"version"`
	Entries map[string]cachedAnswer `json:"entries"`
}

// AnswerCachePath is the cache file under pwd. The path is fixed so the
// operator's reset gesture is deleting one file.
func AnswerCachePath(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "demand-answer-cache.json")
}

// AnswerCache holds stored answers by opaque key and persists them as one
// file under <pwd>/.spindrift/. It is safe for concurrent use.
type AnswerCache struct {
	path string // "" when pwd was "": the cache lives in memory only

	mu      sync.Mutex
	entries map[string]cachedAnswer
}

// ReadAnswerCache reads the cache file under pwd. A missing, unreadable,
// corrupt or wrong-version file yields an empty cache, never an error: the
// cost is one full read, not a failed probe. pwd == "" disables persistence.
func ReadAnswerCache(pwd string) *AnswerCache {
	c := &AnswerCache{entries: map[string]cachedAnswer{}}
	if pwd == "" {
		return c
	}
	c.path = AnswerCachePath(pwd)
	b, err := os.ReadFile(c.path)
	if err != nil {
		return c
	}
	var f answerCachePayload
	if err := json.Unmarshal(b, &f); err != nil || f.Version != answerCacheVersion || f.Entries == nil {
		return c
	}
	c.entries = f.Entries
	return c
}

func (c *AnswerCache) get(key string) (cachedAnswer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.entries[key]
	return a, ok
}

func (c *AnswerCache) put(key string, a cachedAnswer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = a
}

// Save writes the whole cache and replaces the file atomically. It is a no-op
// when persistence is disabled.
func (c *AnswerCache) Save() error {
	if c.path == "" {
		return nil
	}
	c.mu.Lock()
	b, err := json.Marshal(answerCachePayload{Version: answerCacheVersion, Entries: c.entries})
	c.mu.Unlock()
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
