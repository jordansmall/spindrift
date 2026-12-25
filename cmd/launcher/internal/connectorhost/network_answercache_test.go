package connectorhost_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
)

// etagBackend answers 200 with an ETag and body, or 304 when If-None-Match
// matches; it records the validator each request carried.
func etagBackend(t *testing.T, etag, body *string, seen *[]string) *backend {
	t.Helper()
	return newBackend(t, func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, r.Header.Get("If-None-Match"))
		w.Header().Set("ETag", *etag)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("If-None-Match") == *etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		fmt.Fprint(w, *body)
	})
}

func cachedNet(b *backend, audit *bytes.Buffer, answers *connectorhost.AnswerCache) *connectorhost.Network {
	n := netFor(b, audit, connectorhost.Route{Method: "GET", Host: b.host(), Path: "/repos"})
	n.Answers = answers
	return n
}

func cacheReq(b *backend, headers string) []byte {
	return []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos/x","headers":{%s}}`, b.URL, headers))
}

func TestAnswerCacheReplaysA304AsTheStored200(t *testing.T) {
	etag, body := `"v1"`, `{"a":1}`
	var seen []string
	b := etagBackend(t, &etag, &body, &seen)
	var audit bytes.Buffer
	n := cachedNet(b, &audit, connectorhost.ReadAnswerCache(""))
	ctx := context.Background()

	s1, b1, h1, err := n.DoHeader(ctx, cacheReq(b, ""), 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	s2, b2, h2, err := n.DoHeader(ctx, cacheReq(b, ""), 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	if s2 != 200 || s1 != 200 || string(b2) != body || string(b1) != body {
		t.Fatalf("got %d %q then %d %q, want the same 200 twice", s1, b1, s2, b2)
	}
	if h2.Get("ETag") != etag || h2.Get("Content-Type") != "application/json" || h1.Get("ETag") != h2.Get("ETag") {
		t.Errorf("replayed header = %v, want the stored readable header %v", h2, h1)
	}
	if len(seen) != 2 || seen[0] != "" || seen[1] != etag {
		t.Errorf("validators sent = %q, want none then %q", seen, etag)
	}
	lines := auditLines(t, &audit)
	if len(lines) != 2 || lines[0].Status != 200 || lines[1].Status != 304 {
		t.Errorf("audit statuses = %+v, want 200 then the wire 304, one entry each", lines)
	}
}

func TestAnswerCacheOffSendsNoValidator(t *testing.T) {
	etag, body := `"v1"`, `{}`
	var seen []string
	b := etagBackend(t, &etag, &body, &seen)
	var audit bytes.Buffer
	n := cachedNet(b, &audit, nil)
	for range 2 {
		if s, _, err := n.Do(context.Background(), cacheReq(b, ""), 1<<10); err != nil || s != 200 {
			t.Fatalf("got %d, %v", s, err)
		}
	}
	if seen[0] != "" || seen[1] != "" {
		t.Errorf("validators sent = %q, want none", seen)
	}
}

func TestAnswerCacheLeavesAGuestValidatorAlone(t *testing.T) {
	etag, body := `"v1"`, `{}`
	var seen []string
	b := etagBackend(t, &etag, &body, &seen)
	var audit bytes.Buffer
	n := cachedNet(b, &audit, connectorhost.ReadAnswerCache(""))
	ctx := context.Background()
	if _, _, err := n.Do(ctx, cacheReq(b, ""), 1<<10); err != nil {
		t.Fatal(err)
	}
	own := cacheReq(b, `"If-None-Match":"\"v1\""`)
	// Not a readable-route header unless declared.
	n.Routes[0].RequestHeaders = []string{"If-None-Match"}
	s, data, err := n.Do(ctx, own, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	if s != 304 || len(data) != 0 {
		t.Errorf("guest's own validator answered %d %q, want a bare 304", s, data)
	}
	if seen[1] != `"v1"` {
		t.Errorf("sent %q, want the guest's validator untouched", seen[1])
	}
}

func TestAnswerCacheReplacesAChangedAnswer(t *testing.T) {
	etag, body := `"v1"`, `old`
	var seen []string
	b := etagBackend(t, &etag, &body, &seen)
	var audit bytes.Buffer
	n := cachedNet(b, &audit, connectorhost.ReadAnswerCache(""))
	ctx := context.Background()
	if _, _, err := n.Do(ctx, cacheReq(b, ""), 1<<10); err != nil {
		t.Fatal(err)
	}
	etag, body = `"v2"`, `new`
	if s, data, err := n.Do(ctx, cacheReq(b, ""), 1<<10); err != nil || s != 200 || string(data) != "new" {
		t.Fatalf("got %d %q, %v, want the changed 200", s, data, err)
	}
	if s, data, err := n.Do(ctx, cacheReq(b, ""), 1<<10); err != nil || s != 200 || string(data) != "new" {
		t.Fatalf("got %d %q, %v, want the updated entry replayed", s, data, err)
	}
	if seen[1] != `"v1"` || seen[2] != `"v2"` {
		t.Errorf("validators sent = %q, want v1 then the updated v2", seen)
	}
}

func TestAnswerCacheFileHoldsNoCredential(t *testing.T) {
	etag, body := `"v1"`, `{}`
	var seen []string
	b := etagBackend(t, &etag, &body, &seen)
	var audit bytes.Buffer
	pwd := t.TempDir()
	cache := connectorhost.ReadAnswerCache(pwd)
	n := cachedNet(b, &audit, cache)
	if _, _, err := n.Do(context.Background(), cacheReq(b, ""), 1<<10); err != nil {
		t.Fatal(err)
	}
	if err := cache.Save(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(connectorhost.AnswerCachePath(pwd))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"etag"`) {
		t.Fatalf("cache file = %s, want the stored entry", raw)
	}
	if strings.Contains(string(raw), "s3cret") {
		t.Errorf("credential leaked into the cache file: %s", raw)
	}
}

func TestAnswerCacheReplayedBodyAnswersToThisCallsMaxBody(t *testing.T) {
	etag, body := `"v1"`, strings.Repeat("x", 64)
	var seen []string
	b := etagBackend(t, &etag, &body, &seen)
	var audit bytes.Buffer
	n := cachedNet(b, &audit, connectorhost.ReadAnswerCache(""))
	ctx := context.Background()
	if _, _, err := n.Do(ctx, cacheReq(b, ""), 1<<10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.Do(ctx, cacheReq(b, ""), 16); !errors.Is(err, connectorhost.ErrResponseTooLarge) {
		t.Fatalf("err = %v, want ErrResponseTooLarge for the replayed body", err)
	}
}

func TestAnswerCacheKeysOnTheRequestBody(t *testing.T) {
	etag, body := `"v1"`, `{}`
	var seen []string
	b := etagBackend(t, &etag, &body, &seen)
	var audit bytes.Buffer
	n := cachedNet(b, &audit, connectorhost.ReadAnswerCache(""))
	ctx := context.Background()
	req := func(reqBody string) []byte {
		return []byte(fmt.Sprintf(`{"method":"GET","url":"%s/repos/x","body":%q}`, b.URL, reqBody))
	}
	for _, rb := range []string{"a", "b"} {
		if _, _, err := n.Do(ctx, req(rb), 1<<10); err != nil {
			t.Fatal(err)
		}
	}
	if seen[1] != "" {
		t.Errorf("a different body sent validator %q, want a full read", seen[1])
	}
}
