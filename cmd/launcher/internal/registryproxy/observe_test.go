package registryproxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/registryvocab"
)

// Under Intercept Binding a matched response is observed, not rewritten (ADR
// 0079, #8124): the client already addressed the real host, so the body must
// reach it unchanged while the row's same-host edits still teach the proxy
// the subtrees ADR 0047 learns under Config Binding.

const observeAsset = "https://registry.example.com/downloads/pkg-1.0.tar.gz"

func observeRoute(upstream string) Route {
	return Route{
		MatchHost:        "registry.example.com",
		EnforcedPaths:    []string{"/index"},
		EnforcedSubtrees: []registryvocab.Subtree{{Ecosystem: "widget", Path: "/index"}},
		Upstream:         upstream,
		Credential:       "tok",
	}
}

// observeUpstream serves the manifest at /index/manifest.json and the asset at
// /downloads/, recording the Authorization each download carried.
func observeUpstream(t *testing.T, manifest string, gotAuth *string) *httptest.Server {
	t.Helper()
	return newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/index/manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, manifest)
		case strings.HasPrefix(r.URL.Path, "/downloads/"):
			*gotAuth = r.Header.Get("Authorization")
			_, _ = io.WriteString(w, "package bytes")
		default:
			http.NotFound(w, r)
		}
	})
}

// observingCopy is a streaming rewriter that relays src to dst in chunks of
// the given size and reports observeAsset as a same-host edit once src ends.
func observingCopy(t *testing.T, chunk int) func(io.Writer, io.Reader, registryvocab.RewriteContext, func(registryvocab.RewriteEdit)) error {
	return func(dst io.Writer, src io.Reader, rc registryvocab.RewriteContext, onEdit func(registryvocab.RewriteEdit)) error {
		if !rc.Observe {
			t.Error("RewriteContext.Observe = false under Intercept, want true")
		}
		buf := make([]byte, chunk)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return werr
				}
			}
			if err == io.EOF {
				onEdit(registryvocab.RewriteEdit{From: observeAsset, To: "http://x/y", LearnedPath: "/downloads"})
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
}

func observeGet(t *testing.T, c *http.Client, path string) (*http.Response, string) {
	t.Helper()
	resp, err := c.Get("https://registry.example.com" + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestNewIntercept_ObservedBufferedRowRelaysBodyUnchangedAndLearns(t *testing.T) {
	manifest := `{"asset":"` + observeAsset + `"}`
	var gotAuth string
	up := observeUpstream(t, manifest, &gotAuth)
	client := tlsHarnessRows(t, []registryvocab.RewriteRow{fakeManifestRow(rewriteFakeSingleAsset)}, []Route{observeRoute(up.URL)}, "registry.example.com")

	if resp, _ := observeGet(t, client, "/downloads/pkg-1.0.tar.gz"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("download before the manifest: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}

	resp, body := observeGet(t, client, "/index/manifest.json")
	if resp.StatusCode != http.StatusOK || body != manifest {
		t.Fatalf("manifest = %d %q, want 200 and the upstream body byte-identical", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(manifest)) {
		t.Errorf("Content-Length = %q, want the upstream's %d", got, len(manifest))
	}

	resp, body = observeGet(t, client, "/downloads/pkg-1.0.tar.gz")
	if resp.StatusCode != http.StatusOK || body != "package bytes" {
		t.Fatalf("download after the manifest = %d %q, want 200", resp.StatusCode, body)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("download Authorization = %q, want the route credential", gotAuth)
	}
}

func TestNewIntercept_ObservedForeignHostEditLearnsNothing(t *testing.T) {
	manifest := `{"asset":"https://cdn.example.com/downloads/pkg-1.0.tar.gz"}`
	var gotAuth string
	up := observeUpstream(t, manifest, &gotAuth)
	client := tlsHarnessRows(t, []registryvocab.RewriteRow{fakeManifestRow(rewriteFakeSingleAsset)}, []Route{observeRoute(up.URL)}, "registry.example.com")

	if resp, body := observeGet(t, client, "/index/manifest.json"); resp.StatusCode != http.StatusOK || body != manifest {
		t.Fatalf("manifest = %d %q, want 200 and the body unchanged", resp.StatusCode, body)
	}
	if resp, _ := observeGet(t, client, "/downloads/pkg-1.0.tar.gz"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("download on a path named only by a foreign host: status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
}

// An observing stream row must keep the upstream Content-Length: nothing is
// edited, so the body stays the length the upstream declared.
func TestNewIntercept_ObservedStreamRowKeepsContentLengthAndLearns(t *testing.T) {
	manifest := `{"asset":"` + observeAsset + `"}`
	var gotAuth string
	up := observeUpstream(t, manifest, &gotAuth)
	row := fakeStreamRow(observingCopy(t, 4096))
	client := tlsHarnessRows(t, []registryvocab.RewriteRow{row}, []Route{observeRoute(up.URL)}, "registry.example.com")

	resp, body := observeGet(t, client, "/index/manifest.json")
	if resp.StatusCode != http.StatusOK || body != manifest {
		t.Fatalf("manifest = %d %q, want 200 and the body unchanged", resp.StatusCode, body)
	}
	if resp.ContentLength != int64(len(manifest)) {
		t.Errorf("ContentLength = %d, want %d", resp.ContentLength, len(manifest))
	}
	if resp, _ := observeGet(t, client, "/downloads/pkg-1.0.tar.gz"); resp.StatusCode != http.StatusOK {
		t.Errorf("download after the streamed manifest: status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

// An observed stream must not be buffered whole (#5003): the client gets the
// first bytes while the upstream is still mid-body.
func TestNewIntercept_ObservedStreamRowRelaysBeforeUpstreamEOF(t *testing.T) {
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first-")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, "rest")
	})
	client := tlsHarnessRows(t, []registryvocab.RewriteRow{fakeStreamRow(observingCopy(t, 4))}, []Route{observeRoute(up.URL)}, "registry.example.com")

	resp, err := client.Get("https://registry.example.com/index/manifest.json")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()

	first := make([]byte, len("first-"))
	got := make(chan error, 1)
	go func() { _, err := io.ReadFull(resp.Body, first); got <- err }()
	select {
	case err := <-got:
		if err != nil || string(first) != "first-" {
			t.Fatalf("first chunk = %q, %v", first, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no bytes reached the client while the upstream was still open: the observed stream is buffered")
	}
	unblock()
	rest, _ := io.ReadAll(resp.Body)
	if string(rest) != "rest" {
		t.Errorf("remaining body = %q, want %q", rest, "rest")
	}
}
