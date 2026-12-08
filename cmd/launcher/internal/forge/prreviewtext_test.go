package forge_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/forge"
)

type stubThreadReader struct {
	threads []forge.ReviewThread
	err     error
}

func (s stubThreadReader) PRReview(string) (forge.PRReview, error) {
	return forge.PRReview{Threads: s.threads}, s.err
}

func cmt(author, body string) forge.Comment {
	return forge.Comment{Author: author, CreatedAt: "2024-01-01T00:00:00Z", Body: body}
}

func TestPRReviewText(t *testing.T) {
	const url = "https://example.test/o/r/pull/7"

	t.Run("renders open and outdated threads, drops resolved", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 0, OriginalLine: 10, Outdated: true,
				DiffHunk: "@@ -1,2 +1,2 @@\n-old\n+new",
				Comments: []forge.Comment{cmt("alice", "why?"), cmt("bob", "fixed")}},
			{Path: "b.go", Line: 5, Resolved: true, Comments: []forge.Comment{cmt("carol", "done")}},
			{Path: "c.go", Line: 7, DiffHunk: "@@ ignored @@",
				Comments: []forge.Comment{cmt("dave", "rename this")}},
		}}
		got, err := forge.PRReviewText(r, url, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		want := "### `a.go:10` (outdated, original diff hunk below)\n" +
			"```diff\n@@ -1,2 +1,2 @@\n-old\n+new\n```\n" +
			"alice (2024-01-01T00:00:00Z): why?\n" +
			"bob (2024-01-01T00:00:00Z): fixed\n" +
			"\n" +
			"### `c.go:7`\n" +
			"dave (2024-01-01T00:00:00Z): rename this\n"
		if got != want {
			t.Errorf("PRReviewText =\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("hunk fence outgrows backticks inside the hunk", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.md", OriginalLine: 3, Outdated: true, DiffHunk: "+```go\n+x\n+```",
				Comments: []forge.Comment{cmt("a", "b")}},
		}}
		got, _ := forge.PRReviewText(r, url, io.Discard)
		if !strings.Contains(got, "````diff\n+```go\n+x\n+```\n````\n") {
			t.Errorf("fence not widened: %q", got)
		}
	})

	t.Run("minimized comments dropped with a warn line; empty thread dropped", func(t *testing.T) {
		min := cmt("spammer", "buy now")
		min.Minimized, min.MinimizedReason = true, "SPAM"
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 1, Comments: []forge.Comment{min}},
			{Path: "b.go", Line: 2, Comments: []forge.Comment{min, cmt("erin", "ok")}},
		}}
		var warn bytes.Buffer
		got, err := forge.PRReviewText(r, url, &warn)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if want := "### `b.go:2`\nerin (2024-01-01T00:00:00Z): ok\n"; got != want {
			t.Errorf("PRReviewText = %q, want %q", got, want)
		}
		if n := strings.Count(warn.String(), "dropped minimized comment by spammer (SPAM)"); n != 2 {
			t.Errorf("warn has %d minimized lines, want 2: %q", n, warn.String())
		}
	})

	t.Run("empty when nothing remains", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 1, Resolved: true, Comments: []forge.Comment{cmt("a", "b")}},
		}}
		got, err := forge.PRReviewText(r, url, io.Discard)
		if err != nil || got != "" {
			t.Errorf("PRReviewText = %q, %v; want empty, nil", got, err)
		}
	})

	t.Run("read error is returned", func(t *testing.T) {
		boom := errors.New("boom")
		got, err := forge.PRReviewText(stubThreadReader{err: boom}, url, io.Discard)
		if !errors.Is(err, boom) || got != "" {
			t.Errorf("PRReviewText = %q, %v; want empty, boom", got, err)
		}
	})

	t.Run("over the cap keeps the newest threads and counts the dropped", func(t *testing.T) {
		const cap = 96 * 1024
		var threads []forge.ReviewThread
		for i := 0; i < 40; i++ {
			threads = append(threads, forge.ReviewThread{
				Path: fmt.Sprintf("f%02d.go", i), Line: i + 1,
				Comments: []forge.Comment{cmt("a", strings.Repeat("x", 4000))},
			})
		}
		got, err := forge.PRReviewText(stubThreadReader{threads: threads}, url, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if len(got) > cap {
			t.Fatalf("len = %d, over cap %d", len(got), cap)
		}
		if !strings.Contains(got, "`f39.go:40`") {
			t.Error("newest thread missing")
		}
		if strings.Contains(got, "`f00.go:1`") {
			t.Error("oldest thread kept")
		}
		kept := strings.Count(got, "### `")
		wantLine := fmt.Sprintf("[%d older review threads dropped: PR review text exceeded 96KB]", 40-kept)
		if !strings.Contains(got, wantLine) {
			t.Errorf("missing %q in head %q", wantLine, got[:120])
		}
		// Kept threads are the trailing run, not a gap-ridden subset.
		if !strings.Contains(got, fmt.Sprintf("`f%02d.go:%d`", 40-kept, 40-kept+1)) {
			t.Error("kept threads are not the newest contiguous run")
		}
	})

	t.Run("single oversized thread is cut within the cap on a rune boundary", func(t *testing.T) {
		const cap = 96 * 1024
		big := strings.Repeat("é", cap) // 2 bytes per rune
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 1, Comments: []forge.Comment{cmt("a", big)}},
		}}
		got, err := forge.PRReviewText(r, url, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if len(got) > cap {
			t.Errorf("len = %d, over cap %d", len(got), cap)
		}
		if !utf8.ValidString(got) {
			t.Error("output is not valid UTF-8")
		}
		if !strings.HasPrefix(got, "### `a.go:1`\n") {
			t.Errorf("thread head lost: %q", got[:40])
		}
	})
}
