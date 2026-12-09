package forge_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/forge"
)

type stubThreadReader struct {
	threads []forge.ReviewThread
	reviews []forge.Review
	err     error
}

func (s stubThreadReader) PRReview(string) (forge.PRReview, error) {
	return forge.PRReview{Threads: s.threads, Reviews: s.reviews}, s.err
}

func cmt(author, body string) forge.Comment {
	return forge.Comment{Author: author, CreatedAt: "2024-01-01T00:00:00Z", Body: body}
}

func TestPRReviewText(t *testing.T) {
	const url = "https://example.test/o/r/pull/7"
	const head = "headsha"
	big := strings.Repeat("x", 60*1024)
	cm := func(ts, body string) forge.Comment { return forge.Comment{Author: "a", CreatedAt: ts, Body: body} }

	t.Run("renders open and outdated threads, drops resolved", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{ID: "PRRT_a", Path: "a.go", Line: 0, OriginalLine: 10, Outdated: ptr(true),
				DiffHunk: "@@ -1,2 +1,2 @@\n-old\n+new",
				Comments: []forge.Comment{cmt("alice", "why?"), cmt("bob", "fixed")}},
			{Path: "b.go", Line: 5, Resolved: true, Comments: []forge.Comment{cmt("carol", "done")}},
			{ID: "PRRT_c", Path: "c.go", Line: 7, Outdated: ptr(false), DiffHunk: "@@ ignored @@",
				Comments: []forge.Comment{cmt("dave", "rename this")}},
		}}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		want := "### `a.go:10` (outdated, original diff hunk below)\n" +
			"Thread id: `PRRT_a`\n" +
			"```diff\n@@ -1,2 +1,2 @@\n-old\n+new\n```\n" +
			"alice (2024-01-01T00:00:00Z): why?\n" +
			"bob (2024-01-01T00:00:00Z): fixed\n" +
			"\n" +
			"### `c.go:7`\n" +
			"Thread id: `PRRT_c`\n" +
			"dave (2024-01-01T00:00:00Z): rename this\n"
		if got != want {
			t.Errorf("PRReviewText =\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("hunk fence outgrows backticks inside the hunk", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.md", OriginalLine: 3, Outdated: ptr(true), DiffHunk: "+```go\n+x\n+```",
				Comments: []forge.Comment{cmt("a", "b")}},
		}}
		got, _ := reviewText(r, url, head, io.Discard)
		if !strings.Contains(got, "````diff\n+```go\n+x\n+```\n````\n") {
			t.Errorf("fence not widened: %q", got)
		}
	})

	t.Run("minimized comments dropped with a warn line; empty thread dropped", func(t *testing.T) {
		min := cmt("spammer", "buy now")
		min.Minimized, min.MinimizedReason = true, "SPAM"
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 1, Outdated: ptr(false), Comments: []forge.Comment{min}},
			{ID: "PRRT_b", Path: "b.go", Line: 2, Outdated: ptr(false), Comments: []forge.Comment{min, cmt("erin", "ok")}},
		}}
		var warn bytes.Buffer
		got, err := reviewText(r, url, head, &warn)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if want := "### `b.go:2`\nThread id: `PRRT_b`\nerin (2024-01-01T00:00:00Z): ok\n"; got != want {
			t.Errorf("PRReviewText = %q, want %q", got, want)
		}
		if n := strings.Count(warn.String(), "dropped minimized comment by spammer (SPAM)"); n != 2 {
			t.Errorf("warn has %d minimized lines, want 2: %q", n, warn.String())
		}
	})

	t.Run("minimized review summary dropped with a warn line", func(t *testing.T) {
		r := stubThreadReader{reviews: []forge.Review{
			{Author: "spammer", State: "COMMENTED", Body: "buy now", CommitID: head,
				SubmittedAt: "2024-01-01T00:00:00Z", Minimized: true, MinimizedReason: "SPAM"},
			{Author: "erin", State: "COMMENTED", Body: "ok", CommitID: head, SubmittedAt: "2024-01-02T00:00:00Z"},
		}}
		var warn bytes.Buffer
		got, err := reviewText(r, url, head, &warn)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if strings.Contains(got, "buy now") || !strings.Contains(got, "erin") {
			t.Errorf("PRReviewText = %q; want only erin's summary", got)
		}
		if !strings.Contains(warn.String(), "dropped minimized review by spammer (SPAM)") {
			t.Errorf("warn = %q; want a minimized-review line", warn.String())
		}
	})

	t.Run("empty when nothing remains", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 1, Resolved: true, Comments: []forge.Comment{cmt("a", "b")}},
		}}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil || got != "" {
			t.Errorf("PRReviewText = %q, %v; want empty, nil", got, err)
		}
	})

	t.Run("read error is returned", func(t *testing.T) {
		boom := errors.New("boom")
		got, err := reviewText(stubThreadReader{err: boom}, url, head, io.Discard)
		if !errors.Is(err, boom) || got != "" {
			t.Errorf("PRReviewText = %q, %v; want empty, boom", got, err)
		}
	})

	t.Run("over the cap keeps the newest items and counts the dropped", func(t *testing.T) {
		const cap = 96 * 1024
		var threads []forge.ReviewThread
		for i := 0; i < 40; i++ {
			threads = append(threads, forge.ReviewThread{
				ID: fmt.Sprintf("PRRT_%02d", i), Path: fmt.Sprintf("f%02d.go", i), Line: i + 1,
				Comments: []forge.Comment{cmt("a", strings.Repeat("x", 4000))},
			})
		}
		got, err := reviewText(stubThreadReader{threads: threads}, url, head, io.Discard)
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
		wantLine := fmt.Sprintf("[%d older review items dropped: PR review text exceeded 96KB]", 40-kept)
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
			{ID: "PRRT_a", Path: "a.go", Line: 1, Outdated: ptr(false), Comments: []forge.Comment{cmt("a", big)}},
		}}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if len(got) > cap {
			t.Errorf("len = %d, over cap %d", len(got), cap)
		}
		if !utf8.ValidString(got) {
			t.Error("output is not valid UTF-8")
		}
		if !strings.HasPrefix(got, "### `a.go:1`\nThread id: `PRRT_a`\n") {
			t.Errorf("thread head lost: %q", got[:40])
		}
	})

	t.Run("a thread whose last comment carries the reply marker awaits the reviewer", func(t *testing.T) {
		replied := cmt("spindrift", "done, renamed\n\n"+forge.ThreadReplyMarker+"  \n")
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 3, Outdated: ptr(false), Comments: []forge.Comment{cmt("alice", "rename"), replied}},
			{Path: "b.go", Line: 4, Outdated: ptr(true), OriginalLine: 9, DiffHunk: "@@ h",
				Comments: []forge.Comment{cmt("alice", "x"), replied}},
		}}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		const label = "awaiting reviewer: spindrift replied last; context only, no action needed"
		for _, want := range []string{
			"### `a.go:3` (" + label + ")\n",
			"### `b.go:9` (outdated, original diff hunk below; " + label + ")\n",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %q", want, got)
			}
		}
	})

	t.Run("a human comment after a spindrift reply reopens the thread", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 3, Outdated: ptr(false), Comments: []forge.Comment{
				cmt("spindrift", "done\n"+forge.ThreadReplyMarker), cmt("alice", "still wrong")}},
		}}
		got, _ := reviewText(r, url, head, io.Discard)
		if want := "### `a.go:3`\n"; !strings.HasPrefix(got, want) || strings.Contains(got, "awaiting") {
			t.Errorf("PRReviewText = %q, want an open thread", got)
		}
	})

	t.Run("a marker in the middle of the last comment does not await", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 3, Outdated: ptr(false), Comments: []forge.Comment{cmt("alice", forge.ThreadReplyMarker+" quoted")}},
		}}
		got, _ := reviewText(r, url, head, io.Discard)
		if strings.Contains(got, "awaiting") {
			t.Errorf("PRReviewText = %q, want an open thread", got)
		}
	})

	t.Run("a minimized human comment after the marker leaves the thread awaiting", func(t *testing.T) {
		min := cmt("spammer", "buy now")
		min.Minimized = true
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 3, Comments: []forge.Comment{cmt("spindrift", "ok "+forge.ThreadReplyMarker), min}},
		}}
		got, _ := reviewText(r, url, head, io.Discard)
		if !strings.Contains(got, "awaiting reviewer") {
			t.Errorf("PRReviewText = %q, want an awaiting thread", got)
		}
	})

	t.Run("a resolved thread is dropped even with the marker last", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "a.go", Line: 3, Resolved: true, Comments: []forge.Comment{cmt("spindrift", "ok "+forge.ThreadReplyMarker)}},
		}}
		if got, _ := reviewText(r, url, head, io.Discard); got != "" {
			t.Errorf("PRReviewText = %q, want empty", got)
		}
	})

	t.Run("summaries are tagged fresh on the head and stale otherwise", func(t *testing.T) {
		rev := func(commit string) forge.Review {
			return forge.Review{ID: "PRR_1", Author: "octocat", State: "CHANGES_REQUESTED", Body: "fix it",
				CommitID: commit, SubmittedAt: "2026-12-08T10:00:00Z"}
		}
		const fresh = "### Review summary (fresh: left on the PR's current head)\n" +
			"Review id: `PRR_1`\n" +
			"octocat (CHANGES_REQUESTED, 2026-12-08T10:00:00Z): fix it\n"
		const stale = "### Review summary (stale: left on an earlier head)\n" +
			"Review id: `PRR_1`\n" +
			"octocat (CHANGES_REQUESTED, 2026-12-08T10:00:00Z): fix it\n"
		for _, tc := range []struct {
			name, head, commit, want string
		}{
			{"matching commit", head, head, fresh},
			{"different commit", head, "older", stale},
			{"empty head", "", "", stale},
			{"empty head, commit set", "", "older", stale},
		} {
			got, err := reviewText(stubThreadReader{reviews: []forge.Review{rev(tc.commit)}}, url, tc.head, io.Discard)
			if err != nil || got != tc.want {
				t.Errorf("%s: PRReviewText = %q, %v; want %q", tc.name, got, err, tc.want)
			}
		}
	})

	t.Run("dismissed and empty-bodied reviews are skipped", func(t *testing.T) {
		r := stubThreadReader{reviews: []forge.Review{
			{Author: "a", State: "DISMISSED", Body: "stale", Dismissed: true, CommitID: head},
			{Author: "b", State: "APPROVED", Body: "", CommitID: head},
			{Author: "c", State: "COMMENTED", Body: " \n\t", CommitID: head},
		}}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil || got != "" {
			t.Errorf("PRReviewText = %q, %v; want empty, nil", got, err)
		}
	})

	t.Run("summaries and threads interleave oldest first by latest activity", func(t *testing.T) {
		r := stubThreadReader{
			threads: []forge.ReviewThread{
				{Path: "late.go", Line: 1, Comments: []forge.Comment{cm("2026-12-08T12:00:00Z", "t")}},
				{Path: "early.go", Line: 1, Comments: []forge.Comment{cm("2026-12-08T08:00:00Z", "t")}},
				{Path: "bad.go", Line: 1, Comments: []forge.Comment{cm("not a time", "t")}},
				{Path: "busy.go", Line: 1, Comments: []forge.Comment{
					cm("2026-12-08T07:00:00Z", "t"), cm("2026-12-08T13:00:00Z", "t")}},
			},
			reviews: []forge.Review{{Author: "o", State: "COMMENTED", Body: "mid", SubmittedAt: "2026-12-08T10:00:00Z"}},
		}
		got, _ := reviewText(r, url, head, io.Discard)
		prev := -1
		for _, m := range []string{"bad.go", "early.go", "Review summary", "late.go", "busy.go"} {
			idx := strings.Index(got, m)
			if idx <= prev {
				t.Fatalf("%s out of order in %q", m, got)
			}
			prev = idx
		}
	})

	t.Run("summaries count toward the cap and drop before newer threads", func(t *testing.T) {
		r := stubThreadReader{
			reviews: []forge.Review{{Author: "o", State: "COMMENTED", Body: big, SubmittedAt: "2026-12-08T08:00:00Z"}},
			threads: []forge.ReviewThread{
				{Path: "new.go", Line: 1, Comments: []forge.Comment{
					{Author: "a", CreatedAt: "2026-12-08T09:00:00Z", Body: big}}},
			},
		}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if len(got) > 96*1024 {
			t.Errorf("len = %d, over cap", len(got))
		}
		if strings.Contains(got, "Review summary") || !strings.Contains(got, "### `new.go:1`") {
			t.Errorf("want the old summary dropped and the newer thread kept; head %q", got[:80])
		}
		if want := "[1 older review item dropped: PR review text exceeded 96KB]"; !strings.Contains(got, want) {
			t.Errorf("missing %q in head %q", want, got[:80])
		}
	})

	t.Run("a thread's latest comment, not its opening, decides what the cap drops", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "old.go", Line: 1, Comments: []forge.Comment{
				cm("2026-12-01T00:00:00Z", big), cm("2026-12-08T12:00:00Z", "fresh reply")}},
			{Path: "mid.go", Line: 1, Comments: []forge.Comment{cm("2026-12-05T00:00:00Z", big)}},
		}}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if len(got) > 96*1024 {
			t.Errorf("len = %d, over cap", len(got))
		}
		if !strings.Contains(got, "fresh reply") || strings.Contains(got, "### `mid.go:1`") {
			t.Errorf("want the recently active thread kept and mid.go dropped; head %q", got[:80])
		}
		if want := "[1 older review item dropped: PR review text exceeded 96KB]"; !strings.HasPrefix(got, want) {
			t.Errorf("missing %q at start of %q", want, got[:80])
		}
	})

	t.Run("spindrift's own reply does not make a thread fresh", func(t *testing.T) {
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "waiting.go", Line: 1, Comments: []forge.Comment{
				cm("2026-12-01T00:00:00Z", big), cm("2026-12-08T00:00:00Z", "done\n\n"+forge.ThreadReplyMarker)}},
			{Path: "open.go", Line: 1, Comments: []forge.Comment{cm("2026-12-05T00:00:00Z", big)}},
		}}
		got, err := reviewText(r, url, head, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		if !strings.Contains(got, "### `open.go:1`") || strings.Contains(got, "### `waiting.go:1`") {
			t.Errorf("want the open thread kept and the awaiting one dropped; head %q", got[:80])
		}
		if len(got) > 96*1024 {
			t.Errorf("len = %d, over cap", len(got))
		}
		if want := "[1 older review item dropped: PR review text exceeded 96KB]"; !strings.HasPrefix(got, want) {
			t.Errorf("missing %q at start of %q", want, got[:80])
		}
	})

	t.Run("a thread of only spindrift replies ranks by its opening comment", func(t *testing.T) {
		reply := func(ts string) forge.Comment { return cm(ts, "done\n\n"+forge.ThreadReplyMarker) }
		r := stubThreadReader{threads: []forge.ReviewThread{
			{Path: "other.go", Line: 1, Comments: []forge.Comment{cm("2026-12-05T00:00:00Z", "t")}},
			{Path: "solo.go", Line: 1, Comments: []forge.Comment{reply("2026-12-01T00:00:00Z"), reply("2026-12-09T00:00:00Z")}},
		}}
		got, _ := reviewText(r, url, head, io.Discard)
		solo, other := strings.Index(got, "solo.go"), strings.Index(got, "other.go")
		if solo < 0 || other < 0 || solo > other {
			t.Errorf("want solo.go before other.go; got %q", got)
		}
	})
}

func reviewText(r forge.PRReviewReader, url, head string, warn io.Writer) (string, error) {
	snap, err := forge.PRReviewText(r, url, head, false, warn)
	return snap.Text, err
}

// Settle has no dispatch-time head, so the snapshot hands it exactly the
// summaries its Text tags fresh.
func TestPRReviewText_SnapshotFreshHoldsOnlyFreshSummaries(t *testing.T) {
	const url = "https://example.test/o/r/pull/7"
	const head = "headsha"
	rev := func(id, commit, body string) forge.Review {
		return forge.Review{ID: id, Author: "octocat", State: "COMMENTED", Body: body, CommitID: commit, SubmittedAt: "2026-12-08T10:00:00Z"}
	}
	freshA, freshB := rev("A", head, "one"), rev("B", head, "two")
	dismissed, minimized := rev("D", head, "x"), rev("M", head, "x")
	dismissed.Dismissed, minimized.Minimized = true, true
	r := stubThreadReader{reviews: []forge.Review{
		freshA, rev("S", "older", "stale"), dismissed, minimized, rev("E", head, "  "), freshB,
	}}
	snap, err := forge.PRReviewText(r, url, head, false, io.Discard)
	if err != nil {
		t.Fatalf("PRReviewText: %v", err)
	}
	if want := []forge.Review{freshA, freshB}; !slices.Equal(snap.Fresh, want) {
		t.Errorf("Fresh = %+v, want %+v", snap.Fresh, want)
	}
	if snap, _ := forge.PRReviewText(r, url, "", false, io.Discard); len(snap.Fresh) != 0 {
		t.Errorf("Fresh with an empty head = %+v, want none", snap.Fresh)
	}
}

func ptr[T any](v T) *T { return &v }

func TestPRReviewTextUnknownOutdated(t *testing.T) {
	const url = "https://example.test/o/r/pull/7"
	render := func(th forge.ReviewThread) string {
		t.Helper()
		if th.Comments == nil {
			th.Comments = []forge.Comment{cmt("alice", "hm")}
		}
		got, err := reviewText(stubThreadReader{threads: []forge.ReviewThread{th}}, url, "headsha", io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		return got
	}
	const hunk = "@@ -1,2 +1,2 @@\n-old\n+new"
	const body = "```diff\n" + hunk + "\n```\n" + "alice (2024-01-01T00:00:00Z): hm\n"

	t.Run("new-side thread shows its hunk and short commit", func(t *testing.T) {
		got := render(forge.ReviewThread{ID: "T1", Path: "a.go", Line: 12, OriginalLine: 9,
			CommitID: "abc1234def5678", DiffHunk: hunk})
		want := "### `a.go:12 @ abc1234` (outdated state unknown on this forge, diff hunk below)\n" +
			"Thread id: `T1`\n" + body
		if got != want {
			t.Errorf("got\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("base-side thread marks the old file", func(t *testing.T) {
		got := render(forge.ReviewThread{ID: "T2", Path: "a.go", OriginalLine: 7,
			CommitID: "abc1234def5678", DiffHunk: hunk})
		want := "### `a.go:7 @ abc1234` (base side: the line is in the old file; " +
			"outdated state unknown on this forge, diff hunk below)\n" +
			"Thread id: `T2`\n" + body
		if got != want {
			t.Errorf("got\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("short commit id kept whole and base-side label precedes awaiting", func(t *testing.T) {
		got := render(forge.ReviewThread{ID: "T3", Path: "a.go", OriginalLine: 7,
			CommitID: "abc", DiffHunk: hunk,
			Comments: []forge.Comment{cmt("spindrift", "done "+forge.ThreadReplyMarker)}})
		if !strings.HasPrefix(got, "### `a.go:7 @ abc` (base side: the line is in the old file; "+
			"outdated state unknown on this forge, diff hunk below; awaiting reviewer:") {
			t.Errorf("heading = %q", got)
		}
	})

	t.Run("no commit id and no line", func(t *testing.T) {
		got := render(forge.ReviewThread{ID: "T4", Path: "a.go", DiffHunk: hunk})
		want := "### `a.go` (outdated state unknown on this forge, diff hunk below)\n" +
			"Thread id: `T4`\n" + body
		if got != want {
			t.Errorf("got\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("known false with a commit id renders as today", func(t *testing.T) {
		got := render(forge.ReviewThread{ID: "T5", Path: "a.go", Line: 12, OriginalLine: 9,
			Outdated: ptr(false), CommitID: "abc1234def5678", DiffHunk: hunk})
		if want := "### `a.go:12`\nThread id: `T5`\nalice (2024-01-01T00:00:00Z): hm\n"; got != want {
			t.Errorf("got\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("known true with a commit id renders as today", func(t *testing.T) {
		got := render(forge.ReviewThread{ID: "T6", Path: "a.go", Line: 0, OriginalLine: 9,
			Outdated: ptr(true), CommitID: "abc1234def5678", DiffHunk: hunk})
		want := "### `a.go:9` (outdated, original diff hunk below)\nThread id: `T6`\n" + body
		if got != want {
			t.Errorf("got\n%q\nwant\n%q", got, want)
		}
	})
}

func TestShortCommitCutsByRune(t *testing.T) {
	for in, want := range map[string]string{
		"":           "",
		"c0ffee":     "c0ffee",
		"c0ffee1234": "c0ffee1",
		"ééééééééé":  "ééééééé",
	} {
		if got := forge.ShortCommit(in); got != want {
			t.Errorf("shortCommit(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPRReviewText_AutomatedReviewers(t *testing.T) {
	const url = "https://example.test/o/r/pull/7"
	const head = "headsha"
	bot := func(author, body string) forge.Comment {
		c := cmt(author, body)
		c.Bot = true
		return c
	}
	marker := func(c forge.Comment) forge.Comment {
		c.Body += "\n" + forge.ThreadReplyMarker
		return c
	}
	th := func(id string, cs ...forge.Comment) forge.ReviewThread {
		return forge.ReviewThread{ID: id, Path: id + ".go", Line: 1, Outdated: ptr(false), Comments: cs}
	}
	run := func(r stubThreadReader) (forge.PRReviewSnapshot, string) {
		var warn bytes.Buffer
		snap, err := forge.PRReviewText(r, url, head, false, &warn)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		return snap, warn.String()
	}

	t.Run("a bot-only thread is dropped", func(t *testing.T) {
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_bot", bot("copilot", "nit"), bot("copilot", "another")),
		}})
		if snap.Text != "" || snap.Automated {
			t.Errorf("snapshot = %+v; want empty and not Automated", snap)
		}
	})

	t.Run("a mixed thread is kept with only its bot lines tagged", func(t *testing.T) {
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_mix", cmt("alice", "why?"), bot("copilot", "suggestion")),
		}})
		want := "### `PRRT_mix.go:1`\nThread id: `PRRT_mix`\n" +
			"alice (2024-01-01T00:00:00Z): why?\n" +
			"copilot (2024-01-01T00:00:00Z, automated reviewer): suggestion\n"
		if snap.Text != want {
			t.Errorf("Text =\n%q\nwant\n%q", snap.Text, want)
		}
		if !snap.Automated {
			t.Error("Automated = false; want true with a tagged line rendered")
		}
	})

	t.Run("a bot summary is dropped even when fresh at head", func(t *testing.T) {
		snap, _ := run(stubThreadReader{reviews: []forge.Review{
			{ID: "R1", Author: "copilot", Bot: true, State: "COMMENTED", Body: "overview", CommitID: head, SubmittedAt: "2024-01-02T00:00:00Z"},
			{ID: "R2", Author: "erin", State: "COMMENTED", Body: "human", CommitID: head, SubmittedAt: "2024-01-03T00:00:00Z"},
		}})
		if strings.Contains(snap.Text, "overview") || strings.Contains(snap.Text, "R1") {
			t.Errorf("Text = %q; want the bot summary absent", snap.Text)
		}
		if len(snap.Fresh) != 1 || snap.Fresh[0].ID != "R2" {
			t.Errorf("Fresh = %+v; want only R2", snap.Fresh)
		}
		if snap.Automated {
			t.Error("Automated = true; want false when the only bot text was dropped")
		}
	})

	t.Run("github-actions comments and reviews are dropped, even in a mixed thread", func(t *testing.T) {
		snap, warn := run(stubThreadReader{
			threads: []forge.ReviewThread{
				th("PRRT_mix", cmt("alice", "why?"), bot("github-actions", "lint output")),
				th("PRRT_ci", bot("github-actions", "ci says no")),
			},
			reviews: []forge.Review{
				{ID: "R1", Author: "github-actions", Bot: true, State: "COMMENTED", Body: "workflow summary", CommitID: head, SubmittedAt: "2024-01-02T00:00:00Z"},
			},
		})
		want := "### `PRRT_mix.go:1`\nThread id: `PRRT_mix`\nalice (2024-01-01T00:00:00Z): why?\n"
		if snap.Text != want {
			t.Errorf("Text =\n%q\nwant\n%q", snap.Text, want)
		}
		if len(snap.Fresh) != 0 || snap.Automated {
			t.Errorf("Fresh = %+v, Automated = %v; want none", snap.Fresh, snap.Automated)
		}
		if want := "    ?? " + url + ": dropped 0 bot-only threads, 0 bot summaries, 3 github-actions posts\n"; warn != want {
			t.Errorf("warn = %q, want %q", warn, want)
		}
	})

	t.Run("a minimized human comment does not make a bot thread mixed", func(t *testing.T) {
		human := cmt("alice", "spam")
		human.Minimized, human.MinimizedReason = true, "SPAM"
		snap, warn := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_min", bot("copilot", "nit"), human),
		}})
		if snap.Text != "" || snap.Automated {
			t.Errorf("snapshot = %+v; want empty and not Automated", snap)
		}
		if !strings.Contains(warn, "dropped 1 bot-only threads") {
			t.Errorf("warn = %q; want the thread counted as bot-only", warn)
		}
	})

	t.Run("a non-bot author named github-actions is kept", func(t *testing.T) {
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{th("PRRT_a", cmt("github-actions", "human"))}})
		if !strings.Contains(snap.Text, "github-actions (2024-01-01T00:00:00Z): human") {
			t.Errorf("Text = %q; want the comment kept", snap.Text)
		}
	})

	t.Run("a bot-flagged marker reply is neither bot nor dropped as github-actions", func(t *testing.T) {
		reply := marker(bot("github-actions", "on it"))
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_h", cmt("alice", "fix"), reply),
		}})
		if !strings.Contains(snap.Text, "awaiting reviewer") || !strings.Contains(snap.Text, "on it") {
			t.Errorf("Text = %q; want the thread kept, awaiting, with the reply", snap.Text)
		}
		if strings.Contains(snap.Text, "automated reviewer):") {
			t.Errorf("Text = %q; a marker reply is not tagged", snap.Text)
		}
		if snap.Automated {
			t.Error("Automated = true; want false: only a marker reply is bot-flagged")
		}
	})

	t.Run("a bot comment answered by a human marker reply is bot-only and dropped", func(t *testing.T) {
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_b", bot("copilot", "nit"), marker(cmt("spindrift", "done"))),
		}})
		if snap.Text != "" {
			t.Errorf("Text = %q; want the bot-only thread dropped", snap.Text)
		}
	})

	t.Run("a thread of only marker replies is not bot-only", func(t *testing.T) {
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_m", marker(bot("github-actions", "ack"))),
		}})
		if !strings.Contains(snap.Text, "ack") {
			t.Errorf("Text = %q; want the marker-only thread kept", snap.Text)
		}
	})

	t.Run("a thread left with only marker replies after the github-actions drop is dropped", func(t *testing.T) {
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_r", bot("github-actions", "ci says no"), marker(bot("github-actions", "on it"))),
		}})
		if snap.Text != "" || snap.Automated {
			t.Errorf("snapshot = %+v; want empty and not Automated", snap)
		}
	})

	t.Run("the cap applies after filtering", func(t *testing.T) {
		big := strings.Repeat("x", 100*1024)
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_big", bot("copilot", big)),
			th("PRRT_ok", cmt("alice", "small")),
		}})
		if strings.Contains(snap.Text, "dropped: PR review text exceeded") {
			t.Errorf("Text carries a cap line: %.200q", snap.Text)
		}
		if !strings.Contains(snap.Text, "alice (2024-01-01T00:00:00Z): small") {
			t.Errorf("Text = %.200q; want the human thread intact", snap.Text)
		}
	})

	t.Run("Automated tracks whether a tagged block survives the cap", func(t *testing.T) {
		pad := func(id, at string) forge.ReviewThread {
			c := forge.Comment{Author: "alice", CreatedAt: at, Body: strings.Repeat("y", 97*1024)}
			return th(id, c)
		}
		mixedAt := func(at string) forge.ReviewThread {
			b := bot("copilot", "tagged")
			b.CreatedAt = at
			a := cmt("alice", "human")
			a.CreatedAt = at
			return th("PRRT_mix", a, b)
		}
		// The tagged thread is oldest, so the cap drops it for the newer pad.
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{
			mixedAt("2024-01-01T00:00:00Z"), pad("PRRT_p1", "2024-01-02T00:00:00Z"),
		}})
		if !strings.Contains(snap.Text, "1 older review item dropped") {
			t.Fatalf("setup: tagged thread not dropped by the cap: %.200q", snap.Text)
		}
		if snap.Automated {
			t.Error("Automated = true; want false when the cap dropped the only tagged block")
		}
		// Swapped ages: the tagged thread is newest and survives.
		snap, _ = run(stubThreadReader{threads: []forge.ReviewThread{
			pad("PRRT_p1", "2024-01-01T00:00:00Z"), mixedAt("2024-01-02T00:00:00Z"),
		}})
		if !snap.Automated || !strings.Contains(snap.Text, "automated reviewer): tagged") {
			t.Errorf("Automated = %v, Text = %.200q; want a surviving tagged block", snap.Automated, snap.Text)
		}
		// A newest block the cap truncates still counts as surviving.
		snap, _ = run(stubThreadReader{threads: []forge.ReviewThread{
			th("PRRT_cut", cmt("alice", "human"), bot("copilot", "tagged"), cmt("alice", strings.Repeat("y", 97*1024))),
		}})
		if !snap.Automated || !strings.Contains(snap.Text, "[item truncated]") {
			t.Errorf("Automated = %v, Text = %.200q; want a truncated block counted as surviving", snap.Automated, snap.Text)
		}
	})

	t.Run("Automated stays false for human-only feedback", func(t *testing.T) {
		snap, _ := run(stubThreadReader{threads: []forge.ReviewThread{th("PRRT_h", cmt("alice", "hi"))}})
		if snap.Automated {
			t.Error("Automated = true; want false")
		}
	})

	t.Run("the drop counts log one warn line per read", func(t *testing.T) {
		_, warn := run(stubThreadReader{
			threads: []forge.ReviewThread{
				th("PRRT_1", bot("copilot", "a")),
				th("PRRT_2", bot("copilot", "b")),
				th("PRRT_3", cmt("alice", "k"), bot("github-actions", "ci")),
			},
			reviews: []forge.Review{
				{ID: "R1", Author: "copilot", Bot: true, State: "COMMENTED", Body: "o", CommitID: head, SubmittedAt: "2024-01-02T00:00:00Z"},
			},
		})
		want := "    ?? " + url + ": dropped 2 bot-only threads, 1 bot summaries, 1 github-actions posts\n"
		if warn != want {
			t.Errorf("warn = %q, want %q", warn, want)
		}
		_, warn = run(stubThreadReader{threads: []forge.ReviewThread{th("PRRT_h", cmt("alice", "hi"))}})
		want = "    ?? " + url + ": dropped 0 bot-only threads, 0 bot summaries, 0 github-actions posts\n"
		if warn != want {
			t.Errorf("warn = %q, want the zero-count line %q", warn, want)
		}
	})
}

func TestPRReviewText_BotOnlyThreads(t *testing.T) {
	const url = "https://example.test/o/r/pull/7"
	const head = "headsha"
	bot := func(author, body string) forge.Comment {
		c := cmt(author, body)
		c.Bot = true
		return c
	}
	th := func(id string, cs ...forge.Comment) forge.ReviewThread {
		return forge.ReviewThread{ID: id, Path: id + ".go", Line: 1, Outdated: ptr(false), Comments: cs}
	}
	run := func(readBots bool, threads ...forge.ReviewThread) forge.PRReviewSnapshot {
		snap, err := forge.PRReviewText(stubThreadReader{threads: threads}, url, head, readBots, io.Discard)
		if err != nil {
			t.Fatalf("PRReviewText: %v", err)
		}
		return snap
	}

	t.Run("on: a bot-only thread is rendered with its label and recorded", func(t *testing.T) {
		snap := run(true,
			th("PRRT_bot", bot("copilot", "nit"), bot("copilot", "another")),
			th("PRRT_mix", cmt("alice", "why?"), bot("copilot", "suggestion")),
		)
		want := "### `PRRT_bot.go:1` (bot-only: automated reviewers only, no human has joined)\nThread id: `PRRT_bot`\n" +
			"copilot (2024-01-01T00:00:00Z, automated reviewer): nit\n" +
			"copilot (2024-01-01T00:00:00Z, automated reviewer): another\n" +
			"\n" +
			"### `PRRT_mix.go:1`\nThread id: `PRRT_mix`\n" +
			"alice (2024-01-01T00:00:00Z): why?\n" +
			"copilot (2024-01-01T00:00:00Z, automated reviewer): suggestion\n"
		if snap.Text != want {
			t.Errorf("Text =\n%q\nwant\n%q", snap.Text, want)
		}
		if !snap.Automated {
			t.Error("Automated = false; want true")
		}
		if len(snap.BotOnly) != 1 || !snap.BotOnly["PRRT_bot"] {
			t.Errorf("BotOnly = %v; want exactly PRRT_bot", snap.BotOnly)
		}
	})

	t.Run("on: github-actions is still dropped", func(t *testing.T) {
		snap := run(true,
			th("PRRT_ci", bot("github-actions", "ci says no")),
			th("PRRT_bot", bot("copilot", "nit"), bot("github-actions", "lint output")),
		)
		if strings.Contains(snap.Text, "PRRT_ci") || strings.Contains(snap.Text, "ci says no") || strings.Contains(snap.Text, "lint output") {
			t.Errorf("Text = %q; want github-actions posts and its thread absent", snap.Text)
		}
		if !strings.Contains(snap.Text, "copilot (2024-01-01T00:00:00Z, automated reviewer): nit") {
			t.Errorf("Text = %q; want the bot-only thread kept", snap.Text)
		}
		if len(snap.BotOnly) != 1 || !snap.BotOnly["PRRT_bot"] {
			t.Errorf("BotOnly = %v; want exactly PRRT_bot", snap.BotOnly)
		}
	})

	t.Run("on: a bot summary is still dropped", func(t *testing.T) {
		snap, err := forge.PRReviewText(stubThreadReader{reviews: []forge.Review{
			{ID: "R1", Author: "copilot", Bot: true, State: "COMMENTED", Body: "overview", CommitID: head, SubmittedAt: "2024-01-02T00:00:00Z"},
		}}, url, head, true, io.Discard)
		if err != nil || snap.Text != "" || len(snap.Fresh) != 0 {
			t.Errorf("snapshot = %+v, err = %v; want empty", snap, err)
		}
	})

	t.Run("off: a bot-only thread is dropped and the set is empty", func(t *testing.T) {
		snap := run(false, th("PRRT_bot", bot("copilot", "nit")))
		if snap.Text != "" || snap.Automated || len(snap.BotOnly) != 0 {
			t.Errorf("snapshot = %+v; want empty", snap)
		}
	})

	t.Run("on: the set follows the cap", func(t *testing.T) {
		pad := forge.Comment{Author: "alice", CreatedAt: "2024-01-02T00:00:00Z", Body: strings.Repeat("y", 97*1024)}
		old := bot("copilot", "nit")
		// The bot-only thread is oldest, so the cap drops it for the newer pad.
		snap := run(true, th("PRRT_bot", old), th("PRRT_pad", pad))
		if !strings.Contains(snap.Text, "1 older review item dropped") {
			t.Fatalf("setup: bot-only thread not dropped by the cap: %.200q", snap.Text)
		}
		if len(snap.BotOnly) != 0 || snap.Automated {
			t.Errorf("BotOnly = %v, Automated = %v; want none for a capped thread", snap.BotOnly, snap.Automated)
		}
	})
}
