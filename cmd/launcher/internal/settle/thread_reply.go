package settle

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/bundlerelay"
	"spindrift.dev/launcher/internal/signalwire"
)

// threadReplyNoteLead opens the issue note naming threads left unanswered.
const threadReplyNoteLead = "Could not post thread replies on "

// idSpanSanitizer keeps an Agent-supplied id inside one inline code span.
var idSpanSanitizer = strings.NewReplacer("`", "'", "\r", " ", "\n", " ")

// postReviewAnswers answers the Agent's review dispositions on pr, once the
// branch push or relay has succeeded and the PR is known: a reply per thread
// and one comment for the review summaries.
func (s *Settle) postReviewAnswers(num, pr string, result dispatch.Result) {
	// The relay force-pushes exactly the bundle's tip for the agent branch, so
	// that is the head to cite; a forge read after the push could still name an
	// older head, or one a human pushed meanwhile.
	head := sync.OnceValues(func() (string, error) {
		return bundlerelay.Tip(s.cfg.OutboxDir(num), s.agentBranch(num))
	})
	s.postThreadReplies(num, pr, result, head)
	s.postSummaryReply(num, pr, result, head)
}

// postThreadReplies answers the Agent's Thread dispositions on pr. Replies are
// best-effort: failures are logged and noted once on the issue, and never
// change the settle outcome. Review summaries are answered by
// postSummaryReply, and a thread is never resolved. A forge declaring
// forge.threadReply without forge.reviewThreads posts no replies and writes no
// note.
func (s *Settle) postThreadReplies(num, pr string, result dispatch.Result, head func() (string, error)) {
	var replying []signalwire.ThreadReply
	for _, r := range result.ThreadDispositions {
		if r.TargetKind == signalwire.TargetThread && r.Disposition != signalwire.DispositionNoResponseNeeded {
			replying = append(replying, r)
		}
	}
	if len(replying) == 0 {
		return
	}
	caps := s.capsFor(num)
	replier, reader := caps.ThreadReplier, caps.PRReviewReader
	if replier == nil || reader == nil {
		return
	}
	var failed []string
	onPR, err := threadsOn(reader, pr)
	if errors.Is(err, backendkit.ErrUnsupported) {
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not read review threads of %s: %v\n", num, pr, err)
		for _, r := range replying {
			failed = append(failed, r.TargetID)
		}
		replying = nil
	}
	for _, r := range replying {
		// The thread id is Agent-supplied, so untrusted: replying to a thread of
		// another PR would plant the marker there and silence that reviewer's thread.
		// Only this PR's own threads are answered, and an unreadable list answers none.
		if !onPR[r.TargetID] {
			fmt.Fprintf(os.Stderr, "    ?? #%s: thread %q is not on %s; not replying\n", num, r.TargetID, pr)
			failed = append(failed, r.TargetID)
			continue
		}
		body := strings.TrimSpace(r.Body)
		if r.Disposition == signalwire.DispositionAddressed {
			// The Launcher stamps the head: the Agent cannot know the SHA the
			// relay produced, and a reply naming no commit is not worth posting.
			sha, err := head()
			if err != nil {
				fmt.Fprintf(os.Stderr, "    ?? #%s: no head to cite for thread %q reply: %v\n", num, r.TargetID, err)
				failed = append(failed, r.TargetID)
				continue
			}
			body = stampAddressed(body, sha)
		}
		if err := replier.ReplyToThread(pr, r.TargetID, body+"\n\n"+forge.ThreadReplyMarker); err != nil {
			// The GitHub execClient adapter always satisfies forge.ThreadReplier,
			// so a Connector without forge.threadReply surfaces here as
			// ErrUnsupported on every reply, not as a nil replier. Silent, like
			// the other unsupported paths, so no note names only some ids.
			if errors.Is(err, backendkit.ErrUnsupported) {
				return
			}
			fmt.Fprintf(os.Stderr, "    ?? #%s: could not reply to thread %q: %v\n", num, r.TargetID, err)
			failed = append(failed, r.TargetID)
		}
	}
	if len(failed) == 0 {
		return
	}
	if err := s.it.Comment(num, threadReplyNote(pr, failed)); err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not post thread-reply failure note: %v\n", num, err)
	}
}

// threadReplyNote is the issue comment naming the threads left unanswered on pr.
func threadReplyNote(pr string, failed []string) string {
	return threadReplyNoteLead + pr + " for: " + idSpans(failed) + ". The review threads were left unanswered."
}

// idSpans lists ids as code spans so an injected mention or link does not
// render; a backtick or line break would end the span or paragraph.
func idSpans(ids []string) string {
	spans := make([]string, len(ids))
	for i, id := range ids {
		spans[i] = "`" + idSpanSanitizer.Replace(id) + "`"
	}
	return strings.Join(spans, ", ")
}

// threadsOn returns the ids of the review threads on pr.
func threadsOn(reader forge.PRReviewReader, pr string) (map[string]bool, error) {
	review, err := reader.PRReview(pr)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(review.Threads))
	for _, t := range review.Threads {
		ids[t.ID] = true
	}
	return ids, nil
}

// stampAddressed appends the "Addressed in <sha>." line to body.
func stampAddressed(body, sha string) string {
	stamp := "Addressed in " + sha + "."
	if body == "" {
		return stamp
	}
	return body + "\n\n" + stamp
}
