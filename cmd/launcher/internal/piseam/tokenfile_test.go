//go:build integration

package piseam

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// The launcher keeps PI_MODELS_TOKEN current in a file by same-dir rename, and
// the operator's Provider apiKey is "!cat <file>". This proves pi runs that
// command for every request rather than once per process: one pi run, whose
// first tool call renames a new token over the file, must carry the new token
// on its next Provider request. The stub rejects any key but the file's current
// content with 401, so a cached key fails the run instead of passing silently.
func TestPiCommandAPIKeyIsResolvedPerRequest(t *testing.T) {
	t.Parallel()
	const (
		first  = "token-before-rotation"
		second = "token-after-rotation"
	)
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "pi-models-token")
	if err := os.WriteFile(tokenPath, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}

	var rejected atomic.Int32
	s := &stub{script: []reply{
		toolCallReply("call_1", "bash", `{"command":"printf %s `+second+` > `+tokenPath+`.new && mv `+tokenPath+`.new `+tokenPath+`"}`),
		textReply("done"),
	}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur, err := os.ReadFile(tokenPath)
		if err != nil {
			t.Errorf("stub: reading token file: %v", err)
		}
		if r.Header.Get("Authorization") != "Bearer "+string(cur) {
			rejected.Add(1)
			http.Error(w, `{"error":{"message":"stale key"}}`, http.StatusUnauthorized)
			return
		}
		s.serve(t, w, r)
	}))
	t.Cleanup(s.Close)

	dirs := newPiDirs(t)
	writeJSON(t, filepath.Join(dirs.agentDir, "models.json"), stubModelsJSON(s.URL, "!cat "+tokenPath, false))
	r := runPiWith(t, s, piOpts{noModels: true, dirs: &dirs}, "rotate the token")
	if r.err != nil {
		t.Fatalf("pi exit = %v, stderr = %q", r.err, r.stderr)
	}

	if n := rejected.Load(); n != 0 {
		t.Errorf("stub rejected %d requests with 401, want 0 (pi sent a stale key)\nstdout:\n%s", n, r.stdout)
	}
	var got []string
	for _, h := range s.Headers() {
		got = append(got, h.Get("Authorization"))
	}
	want := []string{"Bearer " + first, "Bearer " + second}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Authorization per request = %q, want %q", got, want)
	}
}
