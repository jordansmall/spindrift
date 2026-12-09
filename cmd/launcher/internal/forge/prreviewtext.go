package forge

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// maxPRReviewTextBytes bounds the string PRReviewText returns: like
// maxIssueTextBytes it reaches a Box through the runner's environment, and
// execve bounds each environment string. It is a budget of its own, separate
// from ISSUE_TEXT's 64 KiB, and sits under the 128 KiB execve bound (ADR 0080).
const maxPRReviewTextBytes = 96 * 1024

// ThreadReplyMarker ends every reply spindrift posts to a review thread. A
// thread whose last live comment ends in it is waiting on the reviewer, not on
// the agent.
const ThreadReplyMarker = "<!-- spindrift-thread-reply -->"

// actionsLogin is the login GitHub reports for the Actions App; it relays
// whatever a workflow posts, which is rarely review feedback.
const actionsLogin = "github-actions"

func isSpindriftReply(c Comment) bool {
	return strings.HasSuffix(strings.TrimSpace(c.Body), ThreadReplyMarker)
}

// isActionsComment reports a comment the Actions App posted, other than a
// spindrift reply: spindrift may post under that identity, and dropping its
// replies would lose the thread's "awaiting reviewer" state. The exemption
// matches only the body's suffix, so a github-actions (or other bot) comment
// whose relayed text ends in ThreadReplyMarker is kept untagged and does not
// set Automated; that gives a poster nothing a human commenter lacks.
func isActionsComment(c Comment) bool {
	return isActionsAuthor(c.Bot, c.Author) && !isSpindriftReply(c)
}

func isActionsAuthor(bot bool, login string) bool {
	return bot && login == actionsLogin
}

// isAutomatedComment reports a comment rendered with the automated-reviewer tag.
func isAutomatedComment(c Comment) bool {
	return c.Bot && !isSpindriftReply(c)
}

// PRReviewSnapshot is one Dispatch's read of its open agent PR's review feedback.
type PRReviewSnapshot struct {
	Text string // the rendered PR_REVIEW_TEXT
	// Fresh holds every summary fresh at head, in read order, including any the
	// cap dropped from Text, so Settle may answer one the Agent never saw. They
	// are the only ones Settle answers: it has no head of its own to judge by.
	Fresh []Review
	// Automated is true when a block kept in Text, possibly truncated, renders
	// a comment tagged as an automated reviewer's.
	Automated bool
	// BotOnly holds the id of each bot-only thread kept in Text, possibly
	// truncated; it is empty unless the reader opted into automated reviewers.
	// Fix passes reuse the snapshot, and the evidence rule for an `addressed`
	// bot-only thread will read it (ADR 0082).
	BotOnly map[string]bool
}

// PRReviewText reads the PR's review feedback and renders what is still worth
// acting on, oldest activity first (a thread by its latest non-spindrift
// comment, a summary by its submitted-at); head is the PR's head commit at
// dispatch, and an empty head matches no summary. The rendering rules are in
// docs/reference.md "PR review feedback". Its Text is "" when nothing remains,
// and a read error as is: the caller decides whether a missing review fails
// the dispatch. Automated reviewers' summaries are dropped, and so are threads
// no human joined unless readBots, which renders them labeled bot-only (a kept
// thread tags their comments either way). Also dropped is
// whatever github-actions posts other than spindrift's own marker replies
// under that identity, which are kept. Over the cap the least recently active
// items go first, after that filtering.
func PRReviewText(r PRReviewReader, url, head string, readBots bool, warn io.Writer) (PRReviewSnapshot, error) {
	pr, err := r.PRReview(url)
	if err != nil {
		return PRReviewSnapshot{}, err
	}
	type item struct {
		at        time.Time
		block     string
		automated bool
		botOnlyID string // the thread id when the block is a rendered bot-only thread
	}
	var items []item
	var fresh []Review
	var botThreads, botSummaries, actionsDrops int
	for _, th := range pr.Threads {
		if th.Resolved {
			continue
		}
		th.Comments = dropMinimized(th.Comments, url, warn)
		kept := th.Comments[:0:0]
		var threadDrops int
		for _, c := range th.Comments {
			if isActionsComment(c) {
				threadDrops++
				continue
			}
			kept = append(kept, c)
		}
		actionsDrops += threadDrops
		th.Comments = kept
		if len(th.Comments) == 0 {
			continue
		}
		var hasBot, hasHuman bool
		for _, c := range th.Comments {
			if isAutomatedComment(c) {
				hasBot = true
			} else if !isSpindriftReply(c) {
				hasHuman = true
			}
		}
		botOnly := hasBot && !hasHuman
		if botOnly && !readBots {
			botThreads++
			continue
		}
		// A thread the github-actions drop left with no human or bot comment
		// holds nothing to act on, only spindrift's own replies at best.
		if !hasHuman && !hasBot && threadDrops > 0 {
			continue
		}
		last := th.Comments[len(th.Comments)-1]
		awaiting := isSpindriftReply(last)
		// Spindrift's own replies are not activity: a thread waiting on the
		// reviewer ranks by the reviewer's latest comment. The walk relies on
		// comments arriving oldest first; a thread of only spindrift replies
		// falls back to its opening comment.
		activity := th.Comments[0].CreatedAt
		for i := len(th.Comments) - 1; i >= 0; i-- {
			if !isSpindriftReply(th.Comments[i]) {
				activity = th.Comments[i].CreatedAt
				break
			}
		}
		it := item{at: reviewTime(activity), block: renderReviewThread(th, awaiting, botOnly), automated: hasBot}
		if botOnly {
			it.botOnlyID = th.ID
		}
		items = append(items, it)
	}
	for _, rv := range pr.Reviews {
		if rv.Minimized {
			warnMinimized(warn, url, "review", rv.Author, rv.MinimizedReason)
			continue
		}
		if rv.Dismissed || strings.TrimSpace(rv.Body) == "" {
			continue
		}
		// Before freshness: a bot summary must not enter Fresh, which Settle answers.
		if rv.Bot {
			if rv.Author == actionsLogin {
				actionsDrops++
			} else {
				botSummaries++
			}
			continue
		}
		isFresh := head != "" && rv.CommitID == head
		if isFresh {
			fresh = append(fresh, rv)
		}
		items = append(items, item{at: reviewTime(rv.SubmittedAt), block: renderReviewSummary(rv, isFresh)})
	}
	fmt.Fprintf(warn, "    ?? %s: dropped %d bot-only threads, %d bot summaries, %d github-actions posts\n",
		logRef(url), botThreads, botSummaries, actionsDrops)
	slices.SortStableFunc(items, func(a, b item) int { return a.at.Compare(b.at) })
	blocks := make([]string, len(items))
	for i, it := range items {
		blocks[i] = it.block
	}
	text, kept := capPRReviewText(blocks)
	// Not a search of text: comment bodies are untrusted and could hold the tag.
	automated := false
	var botOnly map[string]bool
	for _, it := range items[len(items)-kept:] {
		automated = automated || it.automated
		if it.botOnlyID != "" {
			if botOnly == nil {
				botOnly = map[string]bool{}
			}
			botOnly[it.botOnlyID] = true
		}
	}
	return PRReviewSnapshot{Text: text, Fresh: fresh, Automated: automated, BotOnly: botOnly}, nil
}

// reviewTime parses a forge timestamp; an unparseable one is the zero time, so
// it sorts oldest and is the first dropped over the cap.
func reviewTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// renderReviewSummary renders one review summary in IssueText's comment format
// with the review's state and id added; the id is what a Box passes to
// `signal thread-reply -target` to name the summary. Only a fresh summary,
// left on the head the agent sees, is feedback it must answer.
func renderReviewSummary(rv Review, fresh bool) string {
	tag := "stale: left on an earlier head"
	if fresh {
		tag = "fresh: left on the PR's current head"
	}
	return fmt.Sprintf("### Review summary (%s)\nReview id: `%s`\n%s (%s, %s): %s\n", tag, rv.ID, rv.Author, rv.State, rv.SubmittedAt, rv.Body)
}

// renderReviewThread renders one thread as a heading, its id line, the
// original hunk when the thread is outdated (the live file no longer shows
// what it was left on), and its comments oldest first in IssueText's
// per-comment format. The block ends in a newline. A thread whose outdated
// state the forge does not report always carries its hunk, and its line is
// anchored to its commit (`path:N @ <short commit>`) because N may not count
// lines in the PR head.
func renderReviewThread(th ReviewThread, awaiting, botOnly bool) string {
	var b strings.Builder
	unknown := th.Outdated == nil
	outdated := !unknown && *th.Outdated
	line := th.Line
	// Base side is only detected on unknown threads: on GitHub a zero Line
	// means the thread is outdated, not that it sits on the base side.
	baseSide := unknown && th.Line == 0 && th.OriginalLine > 0
	if outdated || baseSide {
		line = th.OriginalLine
	}
	b.WriteString("### `" + th.Path)
	if line > 0 {
		fmt.Fprintf(&b, ":%d", line)
	}
	if unknown && th.CommitID != "" {
		b.WriteString(" @ " + shortCommit(th.CommitID))
	}
	b.WriteString("`")
	var labels []string
	if botOnly {
		labels = append(labels, "bot-only: automated reviewers only, no human has joined")
	}
	if baseSide {
		labels = append(labels, "base side: the line is in the old file")
	}
	if unknown {
		labels = append(labels, "outdated state unknown on this forge, diff hunk below")
	}
	if outdated {
		labels = append(labels, "outdated, original diff hunk below")
	}
	if awaiting {
		labels = append(labels, "awaiting reviewer: spindrift replied last; context only, no action needed")
	}
	if len(labels) > 0 {
		b.WriteString(" (" + strings.Join(labels, "; ") + ")")
	}
	// The id is what a Box passes to `signal thread-reply -target` to name the thread.
	b.WriteString("\nThread id: `" + th.ID + "`\n")
	if outdated || unknown {
		hunk := strings.TrimRight(th.DiffHunk, "\n")
		// A fence longer than any backtick run in the hunk keeps hunk text from
		// closing it early.
		fence := strings.Repeat("`", max(3, longestBacktickRun(hunk)+1))
		b.WriteString(fence + "diff\n" + hunk + "\n" + fence + "\n")
	}
	for _, c := range th.Comments {
		stamp := c.CreatedAt
		if isAutomatedComment(c) {
			stamp += ", automated reviewer"
		}
		fmt.Fprintf(&b, "%s (%s): %s\n", c.Author, stamp, c.Body)
	}
	return b.String()
}

// shortCommitLen is git's default abbreviated commit length.
const shortCommitLen = 7

// shortCommit abbreviates a commit id, cutting by rune so a Connector's
// non-hex id cannot be split mid-character.
func shortCommit(id string) string {
	r := []rune(id)
	if len(r) <= shortCommitLen {
		return id
	}
	return string(r[:shortCommitLen])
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
	noun := "items"
	if n == 1 {
		noun = "item"
	}
	return fmt.Sprintf("[%d older review %s dropped: PR review text exceeded %dKB]\n\n", n, noun, maxPRReviewTextBytes/1024)
}

// capPRReviewText joins blocks (oldest activity first) with a blank line,
// keeping the newest ones whole when the total passes maxPRReviewTextBytes and
// leading with a line that counts the dropped. Room for that line is reserved
// up front, so the result never exceeds the cap. A newest block that alone
// overshoots is cut on a rune boundary. It also returns how many of the newest
// blocks survive (a cut one counts).
func capPRReviewText(blocks []string) (string, int) {
	if len(blocks) == 0 {
		return "", 0
	}
	const sep = "\n"
	total := len(blocks) - 1
	for _, b := range blocks {
		total += len(b)
	}
	if total <= maxPRReviewTextBytes {
		return strings.Join(blocks, sep), len(blocks)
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
		return prReviewDroppedLine(len(blocks)-keep) + strings.Join(blocks[len(blocks)-keep:], sep), keep
	}

	newest := blocks[len(blocks)-1]
	const cut = "\n[item truncated]\n"
	out := cutOnRune(newest, budget-len(cut)) + cut
	if dropped := len(blocks) - 1; dropped > 0 {
		out = prReviewDroppedLine(dropped) + out
	}
	return out, 1
}
