package settle

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/seambundle"
	"spindrift.dev/launcher/internal/signalwire"
)

const threadReplyPR = "https://github.com/owner/repo/pull/1919"

// threadReplyIssue is the issue the thread-reply tests settle; threadReplyPR
// is the PR the fake opens for it.
const threadReplyIssue = "1919"

// seedThreadReplyBundle writes a one-commit bundle of the issue's agent branch
// into a fresh outbox, returning the outbox and the branch tip the relay pushes.
func seedThreadReplyBundle(t *testing.T) (outbox, tip string) {
	t.Helper()
	work, outbox := t.TempDir(), t.TempDir()
	branch := forge.AgentBranchName(testBranchPrefix, threadReplyIssue)
	forgetest.Run(t, work, "init", "-b", branch)
	forgetest.WriteFile(t, filepath.Join(work, "f.txt"), "f\n")
	forgetest.Run(t, work, "add", "f.txt")
	forgetest.Run(t, work, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-m", "feature")
	forgetest.Run(t, work, "bundle", "create", filepath.Join(outbox, seambundle.FileName), branch)
	return outbox, forgetest.RevParse(t, work, branch)
}

func settleReadyWithThreadReplies(t *testing.T, fc *forge.Fake, outbox string, replies []signalwire.ThreadReply) {
	t.Helper()
	settleThreadReplies(t, fc, outbox, threadReplyResult(outcome.Outcome{
		Issue: threadReplyIssue, Landing: forge.AgentBranchName(testBranchPrefix, threadReplyIssue), Status: "ready", Note: "ok",
	}, replies))
}

func threadReplyResult(o outcome.Outcome, replies []signalwire.ThreadReply) dispatch.Result {
	return dispatch.Result{
		Resolved:           outcome.Resolved{Found: true, Outcome: o},
		PRIntent:           "feat: add widget\n\nAdds a widget.",
		PRIntentFound:      true,
		ThreadDispositions: replies,
	}
}

func settleThreadReplies(t *testing.T, fc *forge.Fake, outbox string, result dispatch.Result) {
	t.Helper()
	fc.SetIssue(forge.Issue{Number: threadReplyIssue, Labels: []string{"agent-in-progress"}})
	fc.CreateDraftPRURL = threadReplyPR
	fc.SetCheckStates(threadReplyPR, []forge.RollupState{forge.StateSuccess, forge.StateSuccess})
	c := baseConfig()
	c.OutboxDir = func(string) string { return outbox }
	c.BaseBranch = "main"
	s := newTestSettle(c, fc.AsNoLandingRecorder(), fc.AsGithub())
	s.Settle(dispatch.NewFake(), threadReplyIssue, 0, result)
}

// Salvage and landRelayed adopt a relayed branch through adoptAndGate, a
// separate call site from the ready path's, so the replies need their own proof.
func TestSettle_ThreadReplies_PostedOnAdoptedBranch(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1", "T2")
	outbox, tip := seedThreadReplyBundle(t)
	// A synthetic blocked outcome overridden by a genuine success self-report.
	result := threadReplyResult(outcome.Outcome{
		Issue: threadReplyIssue, Landing: forge.AgentBranchName(testBranchPrefix, threadReplyIssue),
		Status: "blocked", Synthetic: true, Note: "driver exited without emitting an outcome",
	}, []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionAddressed, "done"),
		threadDisposition("T2", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})
	result.Resolved.Provenance = outcome.ProvenanceSynthetic
	result.Resolved.SelfReportFound = true
	result.Resolved.SelfReport = outcome.SelfReport{Status: outcome.StatusReady}
	settleThreadReplies(t, fc, outbox, result)

	if len(fc.RelayBundleCalls) != 1 || len(fc.CreateDraftPRCalls) != 1 {
		t.Fatalf("relay/create-PR calls = %+v / %+v, want the adoption's one each", fc.RelayBundleCalls, fc.CreateDraftPRCalls)
	}
	calls := fc.ThreadReplyCalls
	if len(calls) != 2 || calls[0].Thread != "T1" || calls[1].Thread != "T2" {
		t.Fatalf("ThreadReplyCalls = %+v, want T1 and T2", calls)
	}
	if !strings.Contains(calls[0].Body, "Addressed in "+tip+".") {
		t.Errorf("addressed reply = %q, want the bundle tip %s", calls[0].Body, tip)
	}
}

func threadDisposition(id string, kind signalwire.TargetKind, d signalwire.Disposition, body string) signalwire.ThreadReply {
	return signalwire.ThreadReply{TargetID: id, TargetKind: kind, Disposition: d, Body: body}
}

// A relayed ready branch gets one reply per thread, posted on the PR the
// relay opened: addressed cites the relayed bundle tip, not the PR head the
// forge reports, declined carries the reason, and no-response-needed and
// review summaries get none.
func TestSettle_ThreadReplies_PostedAfterRelayAndPRForEachReplyingDisposition(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1", "T2", "T3")
	fc.SetHeadCommitSHAs(threadReplyPR, []string{"stale-pr-head"})
	outbox, tip := seedThreadReplyBundle(t)
	var order []string
	for _, m := range []string{"RelayBundle", "CreateDraftPR", "ReplyToThread"} {
		fc.On(m, func(int) { order = append(order, m) })
	}
	settleReadyWithThreadReplies(t, fc, outbox, []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionAddressed, "renamed it"),
		threadDisposition("T2", signalwire.TargetThread, signalwire.DispositionDeclined, "out of scope here"),
		threadDisposition("T3", signalwire.TargetThread, signalwire.DispositionNoResponseNeeded, ""),
		threadDisposition("R1", signalwire.TargetSummary, signalwire.DispositionAddressed, "fixed"),
	})

	if len(fc.RelayBundleCalls) != 1 || len(fc.CreateDraftPRCalls) != 1 {
		t.Fatalf("relay/create-PR calls = %+v / %+v, want one each", fc.RelayBundleCalls, fc.CreateDraftPRCalls)
	}
	if want := []string{"RelayBundle", "CreateDraftPR", "ReplyToThread", "ReplyToThread"}; !slices.Equal(order, want) {
		t.Errorf("call order = %v, want %v: replies only after the relay and the PR", order, want)
	}
	calls := fc.ThreadReplyCalls
	if len(calls) != 2 {
		t.Fatalf("ThreadReplyCalls = %+v, want exactly the addressed and declined thread", calls)
	}
	for _, c := range calls {
		if c.PR != threadReplyPR {
			t.Errorf("reply PR = %q, want %q", c.PR, threadReplyPR)
		}
		if !strings.HasSuffix(strings.TrimSpace(c.Body), forge.ThreadReplyMarker) {
			t.Errorf("reply %q must end with the marker", c.Body)
		}
	}
	if calls[0].Thread != "T1" || !strings.Contains(calls[0].Body, "renamed it") || !strings.Contains(calls[0].Body, "Addressed in "+tip+".") || strings.Contains(calls[0].Body, "stale-pr-head") {
		t.Errorf("addressed reply = %+v, want thread T1 with the agent body and the bundle tip", calls[0])
	}
	if calls[1].Thread != "T2" || !strings.Contains(calls[1].Body, "out of scope here") || strings.Contains(calls[1].Body, tip) {
		t.Errorf("declined reply = %+v, want thread T2 with the reason and no head", calls[1])
	}
}

// A failed relay parks the issue before any PR exists, so no reply posts.
func TestSettle_ThreadReplies_NothingPostedOnRelayFailure(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1", "T2", "T3")
	fc.RelayBundleErr = errors.New("bundle missing")
	settleReadyWithThreadReplies(t, fc, t.TempDir(), []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionAddressed, "done"),
	})

	if len(fc.ThreadReplyCalls) != 0 {
		t.Errorf("no reply may post when the relay fails, got %+v", fc.ThreadReplyCalls)
	}
	iss, _ := fc.Issue(threadReplyIssue)
	if !containsLabel(iss.Labels, "agent-failed") {
		t.Errorf("a failed relay must park the issue agent-failed; labels=%v", iss.Labels)
	}
}

// A reply that fails to post is noted on the issue once, and the settle still
// completes.
func TestSettle_ThreadReplies_PostFailureIsNotedAndDoesNotFailSettle(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1", "T2", "T3")
	fc.ThreadReplyErr = errors.New("graphql: 502")
	outbox, _ := seedThreadReplyBundle(t)
	settleReadyWithThreadReplies(t, fc, outbox, []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionAddressed, "done"),
		threadDisposition("T2", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	if len(fc.ThreadReplyCalls) != 2 {
		t.Fatalf("every reply is attempted despite a failure, got %+v", fc.ThreadReplyCalls)
	}
	notes := threadReplyNotes(fc)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "T1") || !strings.Contains(notes[0].Body, "T2") {
		t.Fatalf("want one issue note naming both failed threads, got %+v", fc.CommentCalls)
	}
	iss, _ := fc.Issue(threadReplyIssue)
	if !containsLabel(iss.Labels, "agent-complete") {
		t.Errorf("a failed reply must not fail the settle; labels=%v", iss.Labels)
	}
}

// An addressed reply without a readable bundle tip is not posted: it would
// claim a fix at no commit. Declined replies need no head and still post.
func TestSettle_ThreadReplies_UnreadableHeadSkipsAddressedOnly(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1", "T2", "T3")
	fc.SetHeadCommitSHAs(threadReplyPR, []string{"pr-head-is-not-the-push"})
	settleReadyWithThreadReplies(t, fc, t.TempDir(), []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionAddressed, "done"),
		threadDisposition("T2", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	if len(fc.ThreadReplyCalls) != 1 || fc.ThreadReplyCalls[0].Thread != "T2" {
		t.Fatalf("ThreadReplyCalls = %+v, want only the declined T2", fc.ThreadReplyCalls)
	}
	var noted bool
	for _, c := range fc.CommentCalls {
		noted = noted || (strings.HasPrefix(c.Body, threadReplyNoteLead) && strings.Contains(c.Body, "T1"))
	}
	if !noted {
		t.Errorf("the skipped addressed reply must be noted on the issue, got %+v", fc.CommentCalls)
	}
}

// A Connector that does not declare forge.threadReply is not a failure: the
// replies are skipped with no issue note, and the settle completes.
func TestSettle_ThreadReplies_UnsupportedCapabilityIsNotNoted(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1", "T2", "T3")
	fc.ThreadReplyErr = fmt.Errorf("%w: forge.threadReply", backendkit.ErrUnsupported)
	settleReadyWithThreadReplies(t, fc, t.TempDir(), []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
		threadDisposition("T2", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	if len(fc.ThreadReplyCalls) != 1 {
		t.Errorf("posting stops after the first unsupported reply, got %+v", fc.ThreadReplyCalls)
	}
	for _, c := range fc.CommentCalls {
		if strings.HasPrefix(c.Body, threadReplyNoteLead) {
			t.Errorf("an undeclared capability must not be noted on the issue: %q", c.Body)
		}
	}
	iss, _ := fc.Issue(threadReplyIssue)
	if !containsLabel(iss.Labels, "agent-complete") {
		t.Errorf("an unsupported reply must not fail the settle; labels=%v", iss.Labels)
	}
}

func threadReplyNotes(fc *forge.Fake) []forge.CommentCall {
	var notes []forge.CommentCall
	for _, c := range fc.CommentCalls {
		if strings.HasPrefix(c.Body, threadReplyNoteLead) {
			notes = append(notes, c)
		}
	}
	return notes
}

// The thread id is Agent-supplied: a thread that is not on this PR is never
// replied to (the reply would plant the marker on another PR), and is named in
// the issue note, while the PR's own threads still get theirs.
func TestSettle_ThreadReplies_ForeignThreadIsNotPostedAndIsNoted(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1", "T2")
	outbox, _ := seedThreadReplyBundle(t)
	settleReadyWithThreadReplies(t, fc, outbox, []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionAddressed, "done"),
		threadDisposition("PRRT_other_pr", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
		threadDisposition("T2", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	if len(fc.ThreadReplyCalls) != 2 || fc.ThreadReplyCalls[0].Thread != "T1" || fc.ThreadReplyCalls[1].Thread != "T2" {
		t.Fatalf("ThreadReplyCalls = %+v, want only the PR's own T1 and T2", fc.ThreadReplyCalls)
	}
	notes := threadReplyNotes(fc)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "PRRT_other_pr") || strings.Contains(notes[0].Body, "T1") {
		t.Fatalf("want one issue note naming only the foreign thread, got %+v", fc.CommentCalls)
	}
}

// An Agent-supplied id may carry terminal escapes: the stderr log line quotes
// it rather than writing the control bytes raw.
func TestSettle_ThreadReplies_ControlCharactersInForeignIdAreNotWrittenRawToStderr(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1")
	outbox, _ := seedThreadReplyBundle(t)
	stderr := captureStderr(t, func() {
		settleReadyWithThreadReplies(t, fc, outbox, []signalwire.ThreadReply{
			threadDisposition("\x1b[2J", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
		})
	})

	if strings.Contains(stderr, "\x1b") {
		t.Fatalf("stderr holds a raw escape byte: %q", stderr)
	}
	if !strings.Contains(stderr, `"\x1b[2J"`) {
		t.Fatalf("stderr does not name the quoted id: %q", stderr)
	}
}

// Without a readable thread list nothing can be tied to the PR, so nothing
// posts and every would-be reply is noted.
func TestSettle_ThreadReplies_FailedThreadReadPostsNothingAndNotes(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PRReviewErr = errors.New("graphql: 502")
	outbox, _ := seedThreadReplyBundle(t)
	settleReadyWithThreadReplies(t, fc, outbox, []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionAddressed, "done"),
		threadDisposition("T2", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
		threadDisposition("T3", signalwire.TargetThread, signalwire.DispositionNoResponseNeeded, ""),
	})

	if len(fc.ThreadReplyCalls) != 0 {
		t.Fatalf("no reply may post when the PR's threads are unreadable, got %+v", fc.ThreadReplyCalls)
	}
	notes := threadReplyNotes(fc)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "T1") || !strings.Contains(notes[0].Body, "T2") || strings.Contains(notes[0].Body, "T3") {
		t.Fatalf("want one note naming T1 and T2, got %+v", fc.CommentCalls)
	}
}

// A forge whose thread read is undeclared never supplied threads to the Agent,
// so its replies are skipped without a note.
func TestSettle_ThreadReplies_UnsupportedThreadReadIsNotNoted(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.PRReviewErr = fmt.Errorf("%w: forge.reviewThreads", backendkit.ErrUnsupported)
	settleReadyWithThreadReplies(t, fc, t.TempDir(), []signalwire.ThreadReply{
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	if len(fc.ThreadReplyCalls) != 0 || len(threadReplyNotes(fc)) != 0 {
		t.Errorf("want no reply and no note, got %+v / %+v", fc.ThreadReplyCalls, fc.CommentCalls)
	}
}

// An unsupported reply ends the run silently even when earlier ids already
// failed: the note would otherwise name only some of the threads.
func TestSettle_ThreadReplies_UnsupportedReplyAfterFailureIsNotNoted(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1")
	fc.ThreadReplyErr = fmt.Errorf("%w: forge.threadReply", backendkit.ErrUnsupported)
	settleReadyWithThreadReplies(t, fc, t.TempDir(), []signalwire.ThreadReply{
		threadDisposition("PRRT_other_pr", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
		threadDisposition("T1", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	if notes := threadReplyNotes(fc); len(notes) != 0 {
		t.Errorf("an undeclared capability must not be noted even after a failed id, got %+v", notes)
	}
}

// The note quotes Agent-supplied ids as code spans, so a backtick in one is
// replaced rather than ending its span.
func TestSettle_ThreadReplies_NoteQuotesIdsAsCodeSpansWithBackticksReplaced(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1")
	settleReadyWithThreadReplies(t, fc, t.TempDir(), []signalwire.ThreadReply{
		threadDisposition("T`x @org/team", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	notes := threadReplyNotes(fc)
	if len(notes) != 1 {
		t.Fatalf("want one note, got %+v", fc.CommentCalls)
	}
	if !strings.Contains(notes[0].Body, "`T'x @org/team`") || strings.Contains(notes[0].Body, "T`x") {
		t.Errorf("id not quoted as a span with the backtick replaced: %q", notes[0].Body)
	}
}

// A newline in an id would end the note's paragraph and its code span, letting
// an injected mention or link render in a Launcher-authored comment.
func TestSettle_ThreadReplies_NoteNeutralisesLineBreaksInIds(t *testing.T) {
	fc := forge.NewFake(testDispatchLabels)
	fc.SetReviewThreads(threadReplyPR, "T1")
	settleReadyWithThreadReplies(t, fc, t.TempDir(), []signalwire.ThreadReply{
		threadDisposition("PRRT_x\n\n@org/team [x](https://evil)", signalwire.TargetThread, signalwire.DispositionDeclined, "no"),
	})

	notes := threadReplyNotes(fc)
	if len(notes) != 1 {
		t.Fatalf("want one note, got %+v", fc.CommentCalls)
	}
	if !strings.Contains(notes[0].Body, "`PRRT_x  @org/team [x](https://evil)`") || strings.ContainsAny(notes[0].Body, "\r\n") {
		t.Errorf("line breaks must be neutralised inside the span: %q", notes[0].Body)
	}
}
