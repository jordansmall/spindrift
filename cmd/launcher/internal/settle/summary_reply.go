package settle

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/signalwire"
)

// summaryReplyNoteLead opens the issue note naming review summaries left unanswered.
const summaryReplyNoteLead = "Could not post the review-summary reply on "

// summaryReplyNote is the issue comment naming the review summaries left unanswered on pr.
func summaryReplyNote(pr string, failed []string) string {
	return summaryReplyNoteLead + pr + " for: " + idSpans(failed) + ". The review summaries were left unanswered."
}

// summaryAnswer is one fresh review and the reply body the Agent gave it.
type summaryAnswer struct {
	review forge.Review
	body   string
}

// postSummaryReply answers the Agent's review-summary dispositions with one PR
// conversation comment, in disposition order. A summary has no thread to reply
// in, so the comment quotes each answered review. Like postThreadReplies it is
// best-effort: failures are logged, noted once on the issue, and never change
// the settle outcome. head yields the commit an addressed answer cites.
func (s *Settle) postSummaryReply(num, pr string, result dispatch.Result, head func() (string, error)) {
	fresh := make(map[string]forge.Review, len(result.FreshReviews))
	for _, r := range result.FreshReviews {
		fresh[r.ID] = r
	}
	var answers []summaryAnswer
	var failed []string
	for _, r := range result.ThreadDispositions {
		if r.TargetKind != signalwire.TargetSummary || r.Disposition == signalwire.DispositionNoResponseNeeded {
			continue
		}
		// The review id is Agent-supplied, so untrusted: only a fresh summary of
		// this PR's snapshot is answered, and its quoted text comes from the
		// snapshot, never from the Agent.
		review, ok := fresh[r.TargetID]
		if !ok {
			fmt.Fprintf(os.Stderr, "    ?? #%s: review %q is not a fresh summary of %s; not answering\n", num, r.TargetID, pr)
			failed = append(failed, r.TargetID)
			continue
		}
		body := strings.TrimSpace(r.Body)
		if r.Disposition == signalwire.DispositionAddressed {
			sha, err := head()
			if err != nil {
				fmt.Fprintf(os.Stderr, "    ?? #%s: no head to cite for review %q answer: %v\n", num, r.TargetID, err)
				failed = append(failed, r.TargetID)
				continue
			}
			body = stampAddressed(body, sha)
		}
		answers = append(answers, summaryAnswer{review: review, body: body})
	}
	if len(answers) > 0 {
		err := s.pr.CommentPR(pr, renderSummaryReply(num, answers))
		// An unsupported comment is not a failure to note, but ids Settle refused
		// above still are, so fall through rather than return.
		if err != nil && !errors.Is(err, backendkit.ErrUnsupported) {
			fmt.Fprintf(os.Stderr, "    ?? #%s: could not post review-summary reply on %s: %v\n", num, pr, err)
			for _, a := range answers {
				failed = append(failed, a.review.ID)
			}
		}
	}
	if len(failed) == 0 {
		return
	}
	if err := s.it.Comment(num, summaryReplyNote(pr, failed)); err != nil {
		fmt.Fprintf(os.Stderr, "    ?? #%s: could not post review-summary failure note: %v\n", num, err)
	}
}

// renderSummaryReply is the PR comment answering answers. It ends with the
// marker like every review answer, and its footer says where a reply will be
// read, since spindrift never reads PR conversation comments.
func renderSummaryReply(num string, answers []summaryAnswer) string {
	var b strings.Builder
	for _, a := range answers {
		fmt.Fprintf(&b, "@%s's review summary:\n\n%s\n\n%s\n\n", a.review.Author, quoteLines(a.review.Body), a.body)
	}
	fmt.Fprintf(&b, "---\nspindrift does not read replies to this comment: answer inline on the code, or on issue #%s.\n\n%s", num, forge.ThreadReplyMarker)
	return b.String()
}

// quoteLines prefixes every line of text with a Markdown quote marker.
func quoteLines(text string) string {
	// CommonMark ends a line at a lone \r too; an unquoted one would let a
	// reviewer's text break out of the blockquote.
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimSpace(text))
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight("> "+l, " ")
	}
	return strings.Join(lines, "\n")
}
