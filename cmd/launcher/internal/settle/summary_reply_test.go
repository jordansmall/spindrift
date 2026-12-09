package settle

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/signalwire"
)

func summaryDisposition(id string, d signalwire.Disposition, body string) signalwire.ThreadReply {
	return threadDisposition(id, signalwire.TargetSummary, d, body)
}

func settleSummaryReplies(t *testing.T, fc *forge.Fake, outbox string, fresh []forge.Review, replies []signalwire.ThreadReply) {
	t.Helper()
	result := threadReplyResult(outcome.Outcome{
		Issue: threadReplyIssue, Landing: forge.AgentBranchName(testBranchPrefix, threadReplyIssue), Status: "ready", Note: "ok",
	}, replies)
	result.FreshReviews = fresh
	settleThreadReplies(t, fc, outbox, result)
}

func summaryNotes(fc *forge.Fake) []forge.CommentCall {
	var notes []forge.CommentCall
	for _, c := range fc.CommentCalls {
		if strings.HasPrefix(c.Body, summaryReplyNoteLead) {
			notes = append(notes, c)
		}
	}
	return notes
}

var freshSummaries = []forge.Review{
	{ID: "R1", Author: "alice", State: "CHANGES_REQUESTED", Body: "please rename it\nand add a test"},
	{ID: "R2", Author: "bob", State: "COMMENTED", Body: "lgtm overall"},
}

// One comment answers every fresh summary the Agent did not mark
// no-response-needed, quoting the review text from the snapshot (never from the
// Agent) and citing the relayed tip; a summary id outside the snapshot is not
// answered and is noted.
func TestSettle_SummaryReply_PostsOneCommentForAnsweredFreshSummaries(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	outbox, tip := seedThreadReplyBundle(t)
	settleSummaryReplies(t, fc, outbox, freshSummaries, []signalwire.ThreadReply{
		summaryDisposition("R1", signalwire.DispositionAddressed, "renamed and tested"),
		summaryDisposition("R2", signalwire.DispositionNoResponseNeeded, ""),
		summaryDisposition("R_stale", signalwire.DispositionDeclined, "no"),
	})

	if len(fc.CommentPRCalls) != 1 {
		t.Fatalf("CommentPRCalls = %+v, want exactly one comment", fc.CommentPRCalls)
	}
	c := fc.CommentPRCalls[0]
	if c.PR != threadReplyPR {
		t.Errorf("comment PR = %q, want %q", c.PR, threadReplyPR)
	}
	for _, want := range []string{"@alice", "> please rename it\n> and add a test", "renamed and tested", "Addressed in " + tip + ".", "issue #" + threadReplyIssue} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("comment %q lacks %q", c.Body, want)
		}
	}
	for _, bad := range []string{"bob", "lgtm overall", "R_stale"} {
		if strings.Contains(c.Body, bad) {
			t.Errorf("comment %q must not mention %q", c.Body, bad)
		}
	}
	if !strings.HasSuffix(c.Body, "\n"+forge.ThreadReplyMarker) {
		t.Errorf("comment %q must end with the marker", c.Body)
	}
	notes := summaryNotes(fc)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "R_stale") || strings.Contains(notes[0].Body, "R1") {
		t.Errorf("want one issue note naming only the foreign R_stale, got %+v", fc.CommentCalls)
	}
}

func TestSettle_SummaryReply_NoCommentWhenEverySummaryNeedsNoResponse(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	outbox, _ := seedThreadReplyBundle(t)
	settleSummaryReplies(t, fc, outbox, freshSummaries, []signalwire.ThreadReply{
		summaryDisposition("R1", signalwire.DispositionNoResponseNeeded, ""),
		summaryDisposition("R2", signalwire.DispositionNoResponseNeeded, ""),
	})
	if len(fc.CommentPRCalls) != 0 || len(summaryNotes(fc)) != 0 {
		t.Errorf("no comment or note expected, got %+v / %+v", fc.CommentPRCalls, fc.CommentCalls)
	}
}

func TestSettle_SummaryReply_NoCommentWithoutSummaryDispositions(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	outbox, _ := seedThreadReplyBundle(t)
	settleSummaryReplies(t, fc, outbox, freshSummaries, nil)
	if len(fc.CommentPRCalls) != 0 {
		t.Errorf("no summary dispositions, got comments %+v", fc.CommentPRCalls)
	}
}

func TestSettle_SummaryReply_NoCommentWithoutFreshReviews(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	outbox, _ := seedThreadReplyBundle(t)
	settleSummaryReplies(t, fc, outbox, nil, []signalwire.ThreadReply{
		summaryDisposition("R1", signalwire.DispositionAddressed, "done"),
	})
	if len(fc.CommentPRCalls) != 0 {
		t.Errorf("no fresh reviews, got comments %+v", fc.CommentPRCalls)
	}
	if len(summaryNotes(fc)) != 1 {
		t.Errorf("the unmatched id must still be noted, got %+v", fc.CommentCalls)
	}
}

func TestSettle_SummaryReply_NoCommentOnRelayFailure(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.RelayBundleErr = errors.New("bundle missing")
	settleSummaryReplies(t, fc, t.TempDir(), freshSummaries, []signalwire.ThreadReply{
		summaryDisposition("R1", signalwire.DispositionAddressed, "done"),
	})
	if len(fc.CommentPRCalls) != 0 {
		t.Errorf("no comment may post when the relay fails, got %+v", fc.CommentPRCalls)
	}
}

func TestSettle_SummaryReply_PostFailureIsNotedAndDoesNotFailSettle(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.CommentPRErr = errors.New("502")
	outbox, _ := seedThreadReplyBundle(t)
	settleSummaryReplies(t, fc, outbox, freshSummaries, []signalwire.ThreadReply{
		summaryDisposition("R1", signalwire.DispositionAddressed, "done"),
		summaryDisposition("R2", signalwire.DispositionDeclined, "no"),
	})
	notes := summaryNotes(fc)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "R1") || !strings.Contains(notes[0].Body, "R2") {
		t.Fatalf("want one note naming both review ids, got %+v", fc.CommentCalls)
	}
	iss, _ := fc.Issue(threadReplyIssue)
	if !containsLabel(iss.Labels, "agent-complete") {
		t.Errorf("a failed comment must not fail the settle; labels=%v", iss.Labels)
	}
}

func TestSettle_SummaryReply_UnreadableHeadOmitsAddressedReview(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	settleSummaryReplies(t, fc, t.TempDir(), freshSummaries, []signalwire.ThreadReply{
		summaryDisposition("R1", signalwire.DispositionAddressed, "done"),
		summaryDisposition("R2", signalwire.DispositionDeclined, "no thanks"),
	})
	if len(fc.CommentPRCalls) != 1 || strings.Contains(fc.CommentPRCalls[0].Body, "alice") || !strings.Contains(fc.CommentPRCalls[0].Body, "no thanks") {
		t.Fatalf("want one comment answering only the declined R2, got %+v", fc.CommentPRCalls)
	}
	if notes := summaryNotes(fc); len(notes) != 1 || !strings.Contains(notes[0].Body, "R1") {
		t.Errorf("the skipped addressed review must be noted, got %+v", fc.CommentCalls)
	}
}

// A Connector without a PR conversation comment is not a failure to note, but
// an id Settle itself refused is, whether or not some other answer was valid.
func TestSettle_SummaryReply_UnsupportedCommentNotesOnlyRefusedIDs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replies []signalwire.ThreadReply
	}{
		{"stale id only", []signalwire.ThreadReply{
			summaryDisposition("R_stale", signalwire.DispositionDeclined, "no"),
		}},
		// Pins the fall-through: an early return on ErrUnsupported would drop the R_stale note.
		{"stale id beside a valid answer", []signalwire.ThreadReply{
			summaryDisposition("R1", signalwire.DispositionAddressed, "done"),
			summaryDisposition("R_stale", signalwire.DispositionDeclined, "no"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := forge.NewFake(testDispatchLabels)
			fc.CommentPRErr = fmt.Errorf("%w: forge.commentPR", backendkit.ErrUnsupported)
			outbox, _ := seedThreadReplyBundle(t)
			settleSummaryReplies(t, fc, outbox, freshSummaries, tc.replies)

			notes := summaryNotes(fc)
			if len(notes) != 1 || !strings.Contains(notes[0].Body, "R_stale") || strings.Contains(notes[0].Body, "R1") {
				t.Errorf("want one note naming only R_stale, got %+v", fc.CommentCalls)
			}
		})
	}
}

// A lone carriage return starts a new Markdown line, so it must not let review
// text escape the blockquote.
func TestQuoteLines_CarriageReturnsStayQuoted(t *testing.T) {
	for in, want := range map[string]string{
		"a\r---": "> a\n> ---",
		"a\r\nb": "> a\n> b",
		"a\n\nb": "> a\n>\n> b",
	} {
		if got := quoteLines(in); got != want {
			t.Errorf("quoteLines(%q) = %q, want %q", in, got, want)
		}
	}
}
