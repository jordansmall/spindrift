package forge

import (
	"fmt"
	"io"
	"strings"
)

// maxPRReviewTextBytes bounds the string PRReviewText returns: like
// maxIssueTextBytes it reaches a Box through the runner's environment, and
// execve bounds each environment string. It is a budget of its own, separate
// from ISSUE_TEXT's 64 KiB, and sits under the 128 KiB execve bound (ADR 0080).
const maxPRReviewTextBytes = 96 * 1024

// PRReviewText reads the PR's review threads and renders the ones still worth
// acting on: resolved threads are dropped, outdated ones are kept, marked, and
// carry their original diff hunk. Each thread's comments pass dropMinimized,
// the trust step IssueThread applies to issue comments, so #382 has one place
// to filter both; a thread left with no live comment is dropped. It returns ""
// when nothing remains, and a read error as is: the caller decides whether a
// missing review fails the dispatch. Over the cap the oldest threads go first
// and a line states how many.
func PRReviewText(r ReviewThreadReader, url string, warn io.Writer) (string, error) {
	threads, err := r.ReviewThreads(url)
	if err != nil {
		return "", err
	}
	var blocks []string
	for _, th := range threads {
		if th.Resolved {
			continue
		}
		th.Comments = dropMinimized(th.Comments, url, warn)
		if len(th.Comments) == 0 {
			continue
		}
		blocks = append(blocks, renderReviewThread(th))
	}
	return capPRReviewText(blocks), nil
}

// renderReviewThread renders one thread as a heading, the original hunk when
// the thread is outdated (the live file no longer shows what it was left on),
// and its comments oldest first in IssueText's per-comment format. The block
// ends in a newline.
func renderReviewThread(th ReviewThread) string {
	var b strings.Builder
	line := th.Line
	if th.Outdated {
		line = th.OriginalLine
	}
	b.WriteString("### `" + th.Path)
	if line > 0 {
		fmt.Fprintf(&b, ":%d", line)
	}
	b.WriteString("`")
	if th.Outdated {
		b.WriteString(" (outdated, original diff hunk below)\n")
		hunk := strings.TrimRight(th.DiffHunk, "\n")
		// A fence longer than any backtick run in the hunk keeps hunk text from
		// closing it early.
		fence := strings.Repeat("`", max(3, longestBacktickRun(hunk)+1))
		b.WriteString(fence + "diff\n" + hunk + "\n" + fence)
	}
	b.WriteString("\n")
	for _, c := range th.Comments {
		fmt.Fprintf(&b, "%s (%s): %s\n", c.Author, c.CreatedAt, c.Body)
	}
	return b.String()
}

func longestBacktickRun(s string) int {
	best, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			best = max(best, run)
		} else {
			run = 0
		}
	}
	return best
}

func prReviewDroppedLine(n int) string {
	noun := "threads"
	if n == 1 {
		noun = "thread"
	}
	return fmt.Sprintf("[%d older review %s dropped: PR review text exceeded %dKB]\n\n", n, noun, maxPRReviewTextBytes/1024)
}

// capPRReviewText joins blocks (oldest first) with a blank line, keeping the
// newest ones whole when the total passes maxPRReviewTextBytes and leading with
// a line that counts the dropped. Room for that line is reserved up front, so
// the result never exceeds the cap. A newest block that alone overshoots is cut
// on a rune boundary.
func capPRReviewText(blocks []string) string {
	if len(blocks) == 0 {
		return ""
	}
	const sep = "\n"
	total := len(blocks) - 1
	for _, b := range blocks {
		total += len(b)
	}
	if total <= maxPRReviewTextBytes {
		return strings.Join(blocks, sep)
	}

	// len grows with the count's digits, so the worst case (nothing kept) bounds it.
	budget := maxPRReviewTextBytes - len(prReviewDroppedLine(len(blocks)))
	keep, used := 0, 0
	for i := len(blocks) - 1; i >= 0; i-- {
		cost := len(blocks[i])
		if keep > 0 {
			cost += len(sep)
		}
		if used+cost > budget {
			break
		}
		used += cost
		keep++
	}
	if keep > 0 {
		return prReviewDroppedLine(len(blocks)-keep) + strings.Join(blocks[len(blocks)-keep:], sep)
	}

	newest := blocks[len(blocks)-1]
	const cut = "\n[thread truncated]\n"
	out := cutOnRune(newest, budget-len(cut)) + cut
	if dropped := len(blocks) - 1; dropped > 0 {
		out = prReviewDroppedLine(dropped) + out
	}
	return out
}
