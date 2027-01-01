package connectorhost

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestAnswerCacheRoundTrip(t *testing.T) {
	pwd := t.TempDir()
	c := ReadAnswerCache(pwd)
	want := cachedAnswer{
		ETag:         `"abc"`,
		LastModified: "Wed, 21 Oct 2015 07:28:00 GMT",
		Header:       http.Header{"Content-Type": {"application/json"}, "Link": {"a", "b"}},
		Body:         []byte("{\"k\":\"\x00v\"}"),
	}
	c.put("key1", want)
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, ok := ReadAnswerCache(pwd).get("key1")
	if !ok {
		t.Fatal("stored key missed after reload")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
	if _, ok := ReadAnswerCache(pwd).get("other"); ok {
		t.Fatal("unknown key hit")
	}
}

func TestAnswerCacheBadFileIsEmpty(t *testing.T) {
	for name, content := range map[string]string{
		"wrong version":   `{"version":99,"entries":{"k":{"etag":"x"}}}`,
		"no version":      `{"entries":{"k":{"etag":"x"}}}`,
		"entries not map": `{"version":1,"entries":[1]}`,
	} {
		t.Run(name, func(t *testing.T) {
			pwd := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(AnswerCachePath(pwd)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(AnswerCachePath(pwd), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			c := ReadAnswerCache(pwd)
			if c == nil {
				t.Fatal("nil cache")
			}
			if _, ok := c.get("k"); ok {
				t.Fatal("bad file produced a hit")
			}
			c.put("k", cachedAnswer{ETag: "y"})
			if err := c.Save(); err != nil {
				t.Fatalf("Save over bad file: %v", err)
			}
		})
	}
}

func TestAnswerCacheMissingFileIsEmpty(t *testing.T) {
	c := ReadAnswerCache(t.TempDir())
	if _, ok := c.get("k"); ok {
		t.Fatal("missing file produced a hit")
	}
}

func TestAnswerCacheUnreadableFileIsEmpty(t *testing.T) {
	pwd := t.TempDir()
	// A directory at the file path makes the read fail with a non-ENOENT error.
	if err := os.MkdirAll(AnswerCachePath(pwd), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadAnswerCache(pwd).get("k"); ok {
		t.Fatal("unreadable file produced a hit")
	}
}

func TestAnswerCacheSaveModesAndNoTempLeft(t *testing.T) {
	pwd := t.TempDir()
	c := ReadAnswerCache(pwd)
	c.put("k", cachedAnswer{ETag: "x"})
	for i := 0; i < 2; i++ {
		if err := c.Save(); err != nil {
			t.Fatalf("Save #%d: %v", i, err)
		}
	}
	dir := filepath.Dir(AnswerCachePath(pwd))
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v, %v; want 0700", fi, err)
	}
	if fi, err := os.Stat(AnswerCachePath(pwd)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, %v; want 0600", fi, err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != filepath.Base(AnswerCachePath(pwd)) {
		t.Fatalf("cache dir holds %v, want only the cache file", ents)
	}
}

func TestAnswerCacheEmptyPwdDisablesPersistence(t *testing.T) {
	c := ReadAnswerCache("")
	c.put("k", cachedAnswer{ETag: "x"})
	if got, ok := c.get("k"); !ok || got.ETag != "x" {
		t.Fatal("in-memory put/get failed")
	}
	if err := c.Save(); err != nil {
		t.Fatalf("Save with empty pwd: %v", err)
	}
}

func writeCacheFile(t *testing.T, pwd, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(AnswerCachePath(pwd)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AnswerCachePath(pwd), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func cacheKeys(c *AnswerCache) map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	ks := map[string]bool{}
	for k := range c.entries {
		ks[k] = true
	}
	return ks
}

func TestAnswerCacheSaveStaysWithinMaxBytesDroppingLeastRecentlyUsed(t *testing.T) {
	pwd := t.TempDir()
	c := ReadAnswerCache(pwd)
	c.maxBytes = 600
	body := make([]byte, 100)
	for i := 0; i < 10; i++ {
		c.put(fmt.Sprintf("k%d", i), cachedAnswer{ETag: "e", Body: body})
	}
	// k0 becomes the most recently used, so it must outlive k1.
	if _, ok := c.get("k0"); !ok {
		t.Fatal("k0 missed")
	}
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	fi, err := os.Stat(AnswerCachePath(pwd))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > int64(c.maxBytes) {
		t.Fatalf("file is %d bytes, over the %d bound", fi.Size(), c.maxBytes)
	}
	got := cacheKeys(ReadAnswerCache(pwd))
	if len(got) == 0 || len(got) == 10 {
		t.Fatalf("saved %d entries, want some but not all", len(got))
	}
	if !got["k0"] || !got["k9"] || got["k1"] {
		t.Fatalf("saved keys = %v, want k0 and k9 kept, k1 dropped", got)
	}
}

func TestAnswerCacheSaveDropsAnEntryAloneOverTheBound(t *testing.T) {
	pwd := t.TempDir()
	c := ReadAnswerCache(pwd)
	c.maxBytes = 300
	c.put("small", cachedAnswer{ETag: "s"})
	c.put("huge", cachedAnswer{Body: make([]byte, 1000)})
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got := cacheKeys(ReadAnswerCache(pwd))
	if want := map[string]bool{"small": true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saved keys = %v, want %v", got, want)
	}
}

func TestAnswerCacheDefaultBoundKeepsTheFileWithin8MiB(t *testing.T) {
	pwd := t.TempDir()
	c := ReadAnswerCache(pwd)
	body := make([]byte, 1<<20) // base64 on disk, so each entry is over 1 MiB
	for i := 0; i < 10; i++ {
		c.put(fmt.Sprintf("k%d", i), cachedAnswer{ETag: "e", Body: body})
	}
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	fi, err := os.Stat(AnswerCachePath(pwd))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > 8<<20 {
		t.Fatalf("file is %d bytes, over 8 MiB", fi.Size())
	}
	if got := cacheKeys(ReadAnswerCache(pwd)); len(got) == 0 || len(got) == 10 {
		t.Fatalf("saved %d of 10 entries, want some but not all", len(got))
	}
}

func TestAnswerCacheMalformedEntryIsAMissOthersLoad(t *testing.T) {
	pwd := t.TempDir()
	writeCacheFile(t, pwd, `{"version":1,"entries":{"bad":{"etag":"x","body":123},"good":{"etag":"g"}}}`)
	c := ReadAnswerCache(pwd)
	if _, ok := c.get("bad"); ok {
		t.Fatal("malformed entry hit")
	}
	if a, ok := c.get("good"); !ok || a.ETag != "g" {
		t.Fatalf("good entry = %+v, %v", a, ok)
	}
}

func TestAnswerCacheLoadsFieldsANewerBuildAdded(t *testing.T) {
	pwd := t.TempDir()
	writeCacheFile(t, pwd, `{"version":1,"future":{"x":1},"entries":{"k":{"etag":"e","body":"aGk=","expires":"soon","extra":[1,2]}}}`)
	a, ok := ReadAnswerCache(pwd).get("k")
	if !ok || a.ETag != "e" || string(a.Body) != "hi" {
		t.Fatalf("entry = %+v, %v; want known fields loaded", a, ok)
	}
}

// The literal is frozen: a later build that changes the shape within version 1
// must still read it.
func TestAnswerCacheReadsAFileAnOlderBuildWrote(t *testing.T) {
	pwd := t.TempDir()
	writeCacheFile(t, pwd, `{"version":1,"entries":{"k":{"etag":"\"v1\"","lastModified":"Mon, 02 Jan 2006 15:04:05 GMT","header":{"Content-Type":["application/json"]},"body":"aGk="}}}`)
	a, ok := ReadAnswerCache(pwd).get("k")
	if !ok {
		t.Fatal("entry missed")
	}
	want := cachedAnswer{
		ETag:         `"v1"`,
		LastModified: "Mon, 02 Jan 2006 15:04:05 GMT",
		Header:       http.Header{"Content-Type": {"application/json"}},
		Body:         []byte("hi"),
	}
	if !reflect.DeepEqual(a, want) {
		t.Fatalf("entry = %+v, want %+v", a, want)
	}
}

func TestAnswerCacheConcurrentSavesLeaveOneWritersFile(t *testing.T) {
	pwd := t.TempDir()
	const n = 16
	caches := make([]*AnswerCache, n)
	for i := range caches {
		caches[i] = ReadAnswerCache(pwd)
		caches[i].put(fmt.Sprintf("w%d", i), cachedAnswer{ETag: "e"})
	}
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for _, c := range caches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- c.Save()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
	}
	got := cacheKeys(ReadAnswerCache(pwd))
	if len(got) != 1 {
		t.Fatalf("keys = %v, want exactly one writer's set", got)
	}
}

func TestAnswerCacheNotDueUntilHitsOnlyStrictlyBeforeTheInstant(t *testing.T) {
	c := ReadAnswerCache("")
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	c.PutNotDueUntil("k", at)
	if got, ok := c.NotDueUntil("k", at.Add(-time.Nanosecond)); !ok || !got.Equal(at) {
		t.Fatalf("before the instant = (%v, %v), want (%v, true)", got, ok, at)
	}
	if _, ok := c.NotDueUntil("k", at); ok {
		t.Fatal("now == instant hit, want a miss")
	}
	if _, ok := c.NotDueUntil("k", at.Add(time.Hour)); ok {
		t.Fatal("now after instant hit, want a miss")
	}
	if _, ok := c.NotDueUntil("other", at.Add(-time.Hour)); ok {
		t.Fatal("unknown key hit")
	}
}

func TestAnswerCacheNotDueUntilHTTPEntryIsAMiss(t *testing.T) {
	c := ReadAnswerCache("")
	c.put(notDueKey("k"), cachedAnswer{ETag: `"abc"`, Body: []byte("x")})
	if _, ok := c.NotDueUntil("k", time.Unix(0, 0)); ok {
		t.Fatal("an entry with no instant hit")
	}
}

func TestAnswerCacheNotDueUntilRoundTripsAtNanosecondPrecision(t *testing.T) {
	pwd := t.TempDir()
	c := ReadAnswerCache(pwd)
	at := time.Date(2027, 1, 1, 12, 0, 0, 123456789, time.UTC)
	c.PutNotDueUntil("k", at)
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, ok := ReadAnswerCache(pwd).NotDueUntil("k", at.Add(-time.Second))
	if !ok || !got.Equal(at) {
		t.Fatalf("reloaded = (%v, %v), want (%v, true)", got, ok, at)
	}
}

func TestAnswerCacheNotDueUntilHitIsKeptAndExpiredEntryAgesOut(t *testing.T) {
	pwd := t.TempDir()
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	seed := ReadAnswerCache(pwd)
	seed.PutNotDueUntil("live", at)
	seed.PutNotDueUntil("stale", at.Add(-time.Hour))
	if err := seed.Save(); err != nil {
		t.Fatal(err)
	}
	c := ReadAnswerCache(pwd)
	if _, ok := c.NotDueUntil("live", at.Add(-time.Minute)); !ok {
		t.Fatal("live entry missed")
	}
	if _, ok := c.NotDueUntil("stale", at.Add(-time.Minute)); ok {
		// stale's instant is an hour before at, so at-1m is past it
		t.Fatal("expired entry hit")
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	got := cacheKeys(ReadAnswerCache(pwd))
	if !got[notDueKey("live")] || got[notDueKey("stale")] {
		t.Fatalf("kept keys = %v, want only live", got)
	}
}

// A Security entry shares the file with the HTTP replay entries, so saving and
// reloading one must not cost the other its validators or body.
func TestAnswerCacheNotDueUntilLeavesHTTPEntriesIntactAcrossSave(t *testing.T) {
	pwd := t.TempDir()
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	want := cachedAnswer{ETag: `"abc"`, LastModified: "Wed, 21 Oct 2015 07:28:00 GMT", Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte("{}")}
	seed := ReadAnswerCache(pwd)
	seed.put("deadbeef", want)
	seed.PutNotDueUntil("deadbeef", at)
	if err := seed.Save(); err != nil {
		t.Fatal(err)
	}

	c := ReadAnswerCache(pwd)
	got, ok := c.get("deadbeef")
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("HTTP entry after reload = (%+v, %v), want (%+v, true)", got, ok, want)
	}
	if next, ok := c.NotDueUntil("deadbeef", at.Add(-time.Minute)); !ok || !next.Equal(at) {
		t.Fatalf("Security instant after reload = (%v, %v), want (%v, true)", next, ok, at)
	}
}
