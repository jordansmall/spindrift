package connectorhost

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
		"wrong version": `{"version":99,"entries":{"k":{"etag":"x"}}}`,
		"no version":    `{"entries":{"k":{"etag":"x"}}}`,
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
