package dispatch

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/seamtest"
	"spindrift.dev/launcher/internal/signalsocket"
	"spindrift.dev/launcher/internal/signalwire"
)

var allKinds = []signalwire.Kind{signalwire.KindComment, signalwire.KindPRIntent, signalwire.KindIssueIntent, signalwire.KindThreadReply}

// newSocketDispatch builds a Dispatch configured for BOX_SIGNAL_CARRIER=socket,
// mirroring newTestDispatch but with the knob set and no listener actually
// started -- tests wire buf onto d.signalBuffer directly, the way
// startSignalSocket does at runtime.
func newSocketDispatch(t *testing.T) *Dispatch {
	t.Helper()
	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) {
		return driver.Classification{}, nil
	}}
	var sleeps []time.Duration
	cfg := retryConfig(3, 0, 0)
	cfg.SignalCarrier = "socket"
	return newTestDispatch(t, cfg, fr, drv, fakeClock(time.Time{}, &sleeps))
}

// resolvedReady is the outcome.Resolved shared by these tests: outcomeResult
// only cares that resolved is Found and genuine, never its Status.
var resolvedReady = outcome.Resolved{Found: true, Provenance: outcome.ProvenanceGenuine, Outcome: outcome.Outcome{Status: "ready"}}

// writeEmptyLog creates an empty log file at d.logPath -- the scanners need
// an openable file, and an empty one carries no marker lines.
func writeEmptyLog(t *testing.T, d *Dispatch) string {
	t.Helper()
	p := d.logPath()
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatalf("write empty log: %v", err)
	}
	return p
}

// markerLines renders comment/prIntent/issueIntents as the marker lines a
// log-carrier Box would have printed for d's nonce, the log-mode fixture the
// carrier-equivalence tests compare against.
func markerLines(d *Dispatch, comment *signalwire.Comment, prIntent *signalwire.PRIntent, issueIntents []signalwire.IssueIntent, threadReplies ...signalwire.ThreadReply) string {
	var b strings.Builder
	for _, r := range threadReplies {
		raw, err := json.Marshal(r)
		if err != nil {
			panic(err)
		}
		b.WriteString("SPINDRIFT_THREAD_REPLY " + d.nonce + " " + base64.StdEncoding.EncodeToString(raw) + "\n")
	}
	if comment != nil {
		b.WriteString("SPINDRIFT_COMMENT " + d.nonce + " " + base64.StdEncoding.EncodeToString([]byte(comment.Body)) + "\n")
	}
	if prIntent != nil {
		payload := prIntent.Title + "\n\n" + prIntent.Body
		b.WriteString("SPINDRIFT_PR_INTENT " + d.nonce + " " + base64.StdEncoding.EncodeToString([]byte(payload)) + "\n")
	}
	for _, i := range issueIntents {
		raw, err := json.Marshal(i)
		if err != nil {
			panic(err)
		}
		b.WriteString("SPINDRIFT_ISSUE_INTENT " + d.nonce + " " + base64.StdEncoding.EncodeToString(raw) + "\n")
	}
	return b.String()
}

// bufferWith builds a Buffer pre-loaded with comment/prIntent/issueIntents/
// threadReplies, nil-skipping whichever channel a case leaves absent. It
// returns how many thread replies the Buffer refused (the distinct-target
// cap); any other refusal is a fixture bug.
func bufferWith(t *testing.T, comment *signalwire.Comment, prIntent *signalwire.PRIntent, issueIntents []signalwire.IssueIntent, threadReplies []signalwire.ThreadReply) (buf *signalsocket.Buffer, threadRejected int) {
	t.Helper()
	buf = signalsocket.New(signalsocket.Config{Consumes: allKinds})
	if comment != nil {
		if _, rej := buf.AcceptComment(*comment); rej != nil {
			t.Fatalf("AcceptComment rejected: %+v", rej)
		}
	}
	if prIntent != nil {
		if _, rej := buf.AcceptPRIntent(*prIntent); rej != nil {
			t.Fatalf("AcceptPRIntent rejected: %+v", rej)
		}
	}
	for _, i := range issueIntents {
		if _, rej := buf.AcceptIssueIntent(i); rej != nil {
			t.Fatalf("AcceptIssueIntent rejected: %+v", rej)
		}
	}
	for _, r := range threadReplies {
		if _, rej := buf.AcceptThreadReply(r); rej != nil {
			threadRejected++
		}
	}
	return buf, threadRejected
}

// TestOutcomeResult_SocketCarrierEquivalentToLogMarkerLines pins the carrier
// contract (issue #3725): a socket-carrier Result must equal the log-carrier
// Result built from equivalent marker lines, field for field, whichever of
// the four channels are present. The socket carrier reports no rejections (the
// Buffer refuses at accept time), so the thread-reply cap case asserts the log
// scan rejected exactly what the Buffer refused.
func TestOutcomeResult_SocketCarrierEquivalentToLogMarkerLines(t *testing.T) {
	comment := &signalwire.Comment{Body: "verdict body"}
	prIntent := &signalwire.PRIntent{Title: "feat: widget", Body: "Adds a widget."}
	issueIntents := []signalwire.IssueIntent{
		{Title: "first", Body: "first body", Type: "bug"},
		{Title: "second", Body: "second body", Type: "chore"},
	}
	a1 := signalwire.ThreadReply{TargetID: "A", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "fixed"}
	b := signalwire.ThreadReply{TargetID: "B", TargetKind: signalwire.TargetSummary, Disposition: signalwire.DispositionNoResponseNeeded}
	a2 := signalwire.ThreadReply{TargetID: "A", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined, Body: "out of scope"}
	var overCap []signalwire.ThreadReply
	for n := range signalwire.MaxThreadReplyTargets + 1 {
		overCap = append(overCap, signalwire.ThreadReply{TargetID: fmt.Sprintf("T%d", n), TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed})
	}

	cases := []struct {
		name           string
		comment        *signalwire.Comment
		prIntent       *signalwire.PRIntent
		issueIntents   []signalwire.IssueIntent
		threadReplies  []signalwire.ThreadReply
		wantThreads    []signalwire.ThreadReply
		wantThreadsRej int
	}{
		{"all present", comment, prIntent, issueIntents, []signalwire.ThreadReply{a1, b}, []signalwire.ThreadReply{a1, b}, 0},
		{"comment absent", nil, prIntent, issueIntents, []signalwire.ThreadReply{a1}, []signalwire.ThreadReply{a1}, 0},
		{"pr intent absent", comment, nil, issueIntents, []signalwire.ThreadReply{a1}, []signalwire.ThreadReply{a1}, 0},
		{"issue intents absent", comment, prIntent, nil, []signalwire.ThreadReply{a1}, []signalwire.ThreadReply{a1}, 0},
		{"thread replies absent", comment, prIntent, issueIntents, nil, nil, 0},
		{"thread replies alone, latest wins in first-arrival order", nil, nil, nil, []signalwire.ThreadReply{a1, b, a2}, []signalwire.ThreadReply{a2, b}, 0},
		{"thread replies past the target cap", nil, nil, nil, overCap, overCap[:signalwire.MaxThreadReplyTargets], 1},
		{"all absent", nil, nil, nil, nil, nil, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dSocket := newSocketDispatch(t)
			buf, threadRejected := bufferWith(t, tc.comment, tc.prIntent, tc.issueIntents, tc.threadReplies)
			if threadRejected != tc.wantThreadsRej {
				t.Fatalf("Buffer refused %d thread replies, want %d", threadRejected, tc.wantThreadsRej)
			}
			dSocket.signalBuffer = buf
			socketLog := writeEmptyLog(t, dSocket)
			gotSocket := dSocket.outcomeResult(socketLog, resolvedReady)

			var sleeps []time.Duration
			dLog := newTestDispatch(t, retryConfig(3, 0, 0), runner.NewFake(),
				fakeDriver{ClassifyFn: func(string) (driver.Classification, error) { return driver.Classification{}, nil }},
				fakeClock(time.Time{}, &sleeps))
			logPath := dLog.logPath()
			if err := os.WriteFile(logPath, []byte(markerLines(dLog, tc.comment, tc.prIntent, tc.issueIntents, tc.threadReplies...)), 0o644); err != nil {
				t.Fatalf("write marker log: %v", err)
			}
			gotLog := dLog.outcomeResult(logPath, resolvedReady)

			if gotSocket.Comment != gotLog.Comment || gotSocket.CommentFound != gotLog.CommentFound {
				t.Errorf("Comment: socket=(%q,%v) log=(%q,%v)", gotSocket.Comment, gotSocket.CommentFound, gotLog.Comment, gotLog.CommentFound)
			}
			if gotSocket.PRIntent != gotLog.PRIntent || gotSocket.PRIntentFound != gotLog.PRIntentFound {
				t.Errorf("PRIntent: socket=(%q,%v) log=(%q,%v)", gotSocket.PRIntent, gotSocket.PRIntentFound, gotLog.PRIntent, gotLog.PRIntentFound)
			}
			if len(gotSocket.IssueIntents) != len(gotLog.IssueIntents) || gotSocket.IssueIntentsFound != gotLog.IssueIntentsFound {
				t.Fatalf("IssueIntents: socket=%v (found=%v) log=%v (found=%v)", gotSocket.IssueIntents, gotSocket.IssueIntentsFound, gotLog.IssueIntents, gotLog.IssueIntentsFound)
			}
			for i := range gotSocket.IssueIntents {
				if gotSocket.IssueIntents[i] != gotLog.IssueIntents[i] {
					t.Errorf("IssueIntents[%d]: socket=%q log=%q", i, gotSocket.IssueIntents[i], gotLog.IssueIntents[i])
				}
			}
			if !reflect.DeepEqual(gotSocket.ThreadDispositions, tc.wantThreads) {
				t.Errorf("socket ThreadDispositions = %+v, want %+v", gotSocket.ThreadDispositions, tc.wantThreads)
			}
			if !reflect.DeepEqual(gotLog.ThreadDispositions, tc.wantThreads) {
				t.Errorf("log ThreadDispositions = %+v, want %+v", gotLog.ThreadDispositions, tc.wantThreads)
			}
			if got := gotLog.ThreadDispositionsRejected.Total(); got != tc.wantThreadsRej {
				t.Errorf("log ThreadDispositionsRejected = %d, want %d", got, tc.wantThreadsRej)
			}
			if gotSocket.ThreadDispositionsRejected.Total() != 0 {
				t.Errorf("socket ThreadDispositionsRejected = %+v, want none", gotSocket.ThreadDispositionsRejected)
			}
		})
	}
}

// TestSignalResultFromBuffer_DedupTermsRoundTrip pins that DedupTerms
// (issue #3609) survives the socket buffer into Result.IssueIntents: the
// marshalled string settle's parseIssueIntent later decodes still carries
// the terms, in order.
func TestSignalResultFromBuffer_DedupTermsRoundTrip(t *testing.T) {
	buf := signalsocket.New(signalsocket.Config{Consumes: allKinds})
	intent := signalwire.IssueIntent{
		Title:      "t",
		Body:       "b",
		Type:       "bug",
		DedupTerms: []string{"a.go:Foo", "b.go:Bar"},
	}
	if _, rej := buf.AcceptIssueIntent(intent); rej != nil {
		t.Fatalf("AcceptIssueIntent rejected: %+v", rej)
	}

	_, _, _, _, issueIntents := signalResultFromBuffer(buf)
	if len(issueIntents) != 1 {
		t.Fatalf("issueIntents = %v, want 1", issueIntents)
	}
	if !strings.Contains(issueIntents[0], `"dedupTerms":["a.go:Foo","b.go:Bar"]`) {
		t.Errorf("issueIntents[0] = %s, want it to contain the dedupTerms array", issueIntents[0])
	}

	var decoded signalwire.IssueIntent
	if err := json.Unmarshal([]byte(issueIntents[0]), &decoded); err != nil {
		t.Fatalf("decode issueIntents[0]: %v", err)
	}
	if !reflect.DeepEqual(decoded.DedupTerms, intent.DedupTerms) {
		t.Errorf("decoded.DedupTerms = %v, want %v", decoded.DedupTerms, intent.DedupTerms)
	}
}

// TestSignalResultFromBuffer_ClassAndConcurrenceRoundTrip pins that Class and
// Concurrence (issue #3880) survive the socket buffer into
// Result.IssueIntents the same way DedupTerms does above.
func TestSignalResultFromBuffer_ClassAndConcurrenceRoundTrip(t *testing.T) {
	buf := signalsocket.New(signalsocket.Config{Consumes: allKinds})
	intent := signalwire.IssueIntent{
		Title:       "t",
		Body:        "b",
		Type:        "bug",
		Class:       "flaky-test",
		Concurrence: "confirmed by the reviewer",
	}
	if _, rej := buf.AcceptIssueIntent(intent); rej != nil {
		t.Fatalf("AcceptIssueIntent rejected: %+v", rej)
	}

	_, _, _, _, issueIntents := signalResultFromBuffer(buf)
	if len(issueIntents) != 1 {
		t.Fatalf("issueIntents = %v, want 1", issueIntents)
	}

	var decoded signalwire.IssueIntent
	if err := json.Unmarshal([]byte(issueIntents[0]), &decoded); err != nil {
		t.Fatalf("decode issueIntents[0]: %v", err)
	}
	if decoded.Class != intent.Class {
		t.Errorf("decoded.Class = %q, want %q", decoded.Class, intent.Class)
	}
	if decoded.Concurrence != intent.Concurrence {
		t.Errorf("decoded.Concurrence = %q, want %q", decoded.Concurrence, intent.Concurrence)
	}
}

// TestSignalResultFromBuffer_ReplaceSemantics pins that a second comment and
// a second PR intent through the buffer leave only the last, the same
// last-line-wins the log carrier's scanners give (issue #3725).
func TestSignalResultFromBuffer_ReplaceSemantics(t *testing.T) {
	buf := signalsocket.New(signalsocket.Config{Consumes: allKinds})
	if _, rej := buf.AcceptComment(signalwire.Comment{Body: "first"}); rej != nil {
		t.Fatalf("first AcceptComment rejected: %+v", rej)
	}
	if _, rej := buf.AcceptComment(signalwire.Comment{Body: "second"}); rej != nil {
		t.Fatalf("second AcceptComment rejected: %+v", rej)
	}
	if _, rej := buf.AcceptPRIntent(signalwire.PRIntent{Title: "first title", Body: "first body"}); rej != nil {
		t.Fatalf("first AcceptPRIntent rejected: %+v", rej)
	}
	if _, rej := buf.AcceptPRIntent(signalwire.PRIntent{Title: "second title", Body: "second body"}); rej != nil {
		t.Fatalf("second AcceptPRIntent rejected: %+v", rej)
	}

	comment, commentFound, prIntent, prIntentFound, _ := signalResultFromBuffer(buf)
	if !commentFound || comment != "second" {
		t.Errorf("Comment: got (%q,%v), want (%q,true)", comment, commentFound, "second")
	}
	wantPR := "second title\n\nsecond body"
	if !prIntentFound || prIntent != wantPR {
		t.Errorf("PRIntent: got (%q,%v), want (%q,true)", prIntent, prIntentFound, wantPR)
	}
}

// TestSignalResultFromBuffer_AppendWithDedup pins that a repeated
// byte-identical issue intent appears once while a different one appends, in
// order -- logic that lives in signalsocket.Buffer and must not be
// reimplemented here.
func TestSignalResultFromBuffer_AppendWithDedup(t *testing.T) {
	buf := signalsocket.New(signalsocket.Config{Consumes: allKinds})
	a := signalwire.IssueIntent{Title: "a", Body: "a body", Type: "bug"}
	b := signalwire.IssueIntent{Title: "b", Body: "b body", Type: "chore"}
	if _, rej := buf.AcceptIssueIntent(a); rej != nil {
		t.Fatalf("first AcceptIssueIntent(a) rejected: %+v", rej)
	}
	if _, rej := buf.AcceptIssueIntent(a); rej != nil {
		t.Fatalf("repeat AcceptIssueIntent(a) rejected: %+v", rej)
	}
	if _, rej := buf.AcceptIssueIntent(b); rej != nil {
		t.Fatalf("AcceptIssueIntent(b) rejected: %+v", rej)
	}

	_, _, _, _, issueIntents := signalResultFromBuffer(buf)
	if len(issueIntents) != 2 {
		t.Fatalf("IssueIntents: got %d entries, want 2: %v", len(issueIntents), issueIntents)
	}
	var gotA, gotB signalwire.IssueIntent
	if err := json.Unmarshal([]byte(issueIntents[0]), &gotA); err != nil {
		t.Fatalf("decode [0]: %v", err)
	}
	if err := json.Unmarshal([]byte(issueIntents[1]), &gotB); err != nil {
		t.Fatalf("decode [1]: %v", err)
	}
	if !reflect.DeepEqual(gotA, a) {
		t.Errorf("issueIntents[0]: got %+v, want %+v", gotA, a)
	}
	if !reflect.DeepEqual(gotB, b) {
		t.Errorf("issueIntents[1]: got %+v, want %+v", gotB, b)
	}
}

// TestOutcomeResult_SocketModeWarnsOnStaleLogMarkerLines: in socket mode a
// log marker line warns naming its channel and contributes no data.
// d.signalBuffer is left nil, which must degrade to empty signals rather
// than panic.
func TestOutcomeResult_SocketModeWarnsOnStaleLogMarkerLines(t *testing.T) {
	d := newSocketDispatch(t)
	comment := &signalwire.Comment{Body: "verdict body"}
	prIntent := &signalwire.PRIntent{Title: "feat: widget", Body: "Adds a widget."}
	issueIntents := []signalwire.IssueIntent{{Title: "first", Body: "first body", Type: "bug"}}
	logPath := d.logPath()
	if err := os.WriteFile(logPath, []byte(markerLines(d, comment, prIntent, issueIntents)), 0o644); err != nil {
		t.Fatalf("write marker log: %v", err)
	}

	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	got := d.outcomeResult(logPath, resolvedReady)
	w.Close()
	os.Stderr = old
	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}
	stderr := string(captured)

	for _, want := range []string{"comment marker line", "pr-intent marker line", "issue-intent marker line"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr must name %q, got: %s", want, stderr)
		}
	}
	if got.Comment != "" || got.CommentFound {
		t.Errorf("Comment: got (%q,%v), want empty/false", got.Comment, got.CommentFound)
	}
	if got.PRIntent != "" || got.PRIntentFound {
		t.Errorf("PRIntent: got (%q,%v), want empty/false", got.PRIntent, got.PRIntentFound)
	}
	if len(got.IssueIntents) != 0 || got.IssueIntentsFound {
		t.Errorf("IssueIntents: got (%v,%v), want empty/false", got.IssueIntents, got.IssueIntentsFound)
	}
	if got.CommentRejected.Total() != 0 || got.PRIntentRejected.Total() != 0 || got.IssueIntentsRejected.Total() != 0 {
		t.Errorf("Rejected counts must stay zero in socket mode: comment=%v pr=%v issue=%v",
			got.CommentRejected, got.PRIntentRejected, got.IssueIntentsRejected)
	}
}

// TestOutcomeResult_SocketModeWarnsOnRejectedLogMarkerLines: a
// nonce-mismatched line is still a log-carrier marker line, so socket mode
// warns on it too.
func TestOutcomeResult_SocketModeWarnsOnRejectedLogMarkerLines(t *testing.T) {
	d := newSocketDispatch(t)
	// A nonce no Box of this run could have printed, so every scanner counts
	// its line as rejected rather than found.
	stale := "SPINDRIFT_COMMENT " + d.nonce + "-stale " + base64.StdEncoding.EncodeToString([]byte("verdict body")) + "\n"
	logPath := d.logPath()
	if err := os.WriteFile(logPath, []byte(stale), 0o644); err != nil {
		t.Fatalf("write marker log: %v", err)
	}

	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	got := d.outcomeResult(logPath, resolvedReady)
	w.Close()
	os.Stderr = old
	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read captured stderr: %v", err)
	}

	if !strings.Contains(string(captured), "comment marker line") {
		t.Errorf("stderr must name the comment channel, got: %s", captured)
	}
	if got.Comment != "" || got.CommentFound || got.CommentRejected.Total() != 0 {
		t.Errorf("comment signals must stay empty in socket mode: (%q,%v,%v)", got.Comment, got.CommentFound, got.CommentRejected)
	}
}

// TestOutcomeResult_SocketModeIgnoresLogThreadReplyLines: under the socket
// carrier a thread-reply marker line in the log contributes nothing.
func TestOutcomeResult_SocketModeIgnoresLogThreadReplyLines(t *testing.T) {
	d := newSocketDispatch(t)
	r := signalwire.ThreadReply{TargetID: "A", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}
	logPath := d.logPath()
	if err := os.WriteFile(logPath, []byte(markerLines(d, nil, nil, nil, r)), 0o644); err != nil {
		t.Fatalf("write marker log: %v", err)
	}
	if got := d.outcomeResult(logPath, resolvedReady); len(got.ThreadDispositions) != 0 {
		t.Errorf("ThreadDispositions = %+v, want none from a stale log line", got.ThreadDispositions)
	}
}

// TestOutcomeResult_LogModeReportsRejectedThreadReplyLine: a malformed line
// under the log carrier lands in Result.ThreadDispositionsRejected, which
// settle reports on its siblings' terms.
func TestOutcomeResult_LogModeReportsRejectedThreadReplyLine(t *testing.T) {
	d := newTestDispatch(t, retryConfig(3, 0, 0), runner.NewFake(), fakeDriver{}, fakeClock(time.Time{}, new([]time.Duration)))
	declinedNoReason := signalwire.ThreadReply{TargetID: "A", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined}
	logPath := d.logPath()
	if err := os.WriteFile(logPath, []byte(markerLines(d, nil, nil, nil, declinedNoReason)), 0o644); err != nil {
		t.Fatalf("write marker log: %v", err)
	}
	got := d.outcomeResult(logPath, resolvedReady)
	if len(got.ThreadDispositions) != 0 {
		t.Errorf("ThreadDispositions = %+v, want none from a rejected line", got.ThreadDispositions)
	}
	if want := (outcome.Rejections{Malformed: 1}); got.ThreadDispositionsRejected != want {
		t.Errorf("ThreadDispositionsRejected = %+v, want %+v", got.ThreadDispositionsRejected, want)
	}
}

// TestRun_LogCarrierThreadDispositionsReachTheDispatchResult drives Run end to
// end over the log carrier: the Box's thread-reply lines come back as the
// Result's ThreadDispositions, latest per target winning in first-arrival order.
func TestRun_LogCarrierThreadDispositionsReachTheDispatchResult(t *testing.T) {
	a1 := signalwire.ThreadReply{TargetID: "T1", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "fixed"}
	b := signalwire.ThreadReply{TargetID: "S", TargetKind: signalwire.TargetSummary, Disposition: signalwire.DispositionNoResponseNeeded}
	a2 := signalwire.ThreadReply{TargetID: "T1", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined, Body: "out of scope"}

	fr := runner.NewFake()
	drv := fakeDriver{ClassifyFn: func(string) (driver.Classification, error) { return driver.Classification{}, nil }}
	var sleeps []time.Duration
	d := newTestDispatch(t, retryConfig(3, 0, 0), fr, drv, fakeClock(time.Time{}, &sleeps))
	run := seamtest.PodmanRun{
		Outcome:            "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok\n",
		ThreadDispositions: []signalwire.ThreadReply{a1, b, a2},
	}
	out, err := seamtest.BoxOutput(run, []string{"-e", "RUN_NONCE=" + d.nonce})
	if err != nil {
		t.Fatal(err)
	}
	fr.WriteToOutput = []byte(out)

	disp := d.Run()
	t.Cleanup(d.Close)

	if !disp.ok() {
		t.Fatalf("Run did not succeed: %+v", disp)
	}
	if want := []signalwire.ThreadReply{a2, b}; !reflect.DeepEqual(disp.result.ThreadDispositions, want) {
		t.Errorf("Result.ThreadDispositions = %+v, want %+v", disp.result.ThreadDispositions, want)
	}
}

// An evidence-free addressed on a bot-only thread, taken from the snapshot the
// Box's env was built from, never reaches the Result on the log carrier.
func TestOutcomeResult_DropsEvidenceFreeAddressedOnBotOnlyThread(t *testing.T) {
	d := dispatchWithSnapshot(t, forge.PRReviewSnapshot{Text: "### Review", BotOnly: map[string]bool{"T1": true}})
	bare := signalwire.ThreadReply{TargetID: "T1", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}
	other := signalwire.ThreadReply{TargetID: "T2", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}
	p := d.logPath()
	if err := os.WriteFile(p, []byte(markerLines(d, nil, nil, nil, bare, other)), 0o644); err != nil {
		t.Fatal(err)
	}
	got := d.outcomeResult(p, resolvedReady)
	if want := []signalwire.ThreadReply{other}; !reflect.DeepEqual(got.ThreadDispositions, want) {
		t.Errorf("ThreadDispositions = %+v, want %+v", got.ThreadDispositions, want)
	}
	if got.ThreadDispositionsRejected.Malformed != 1 {
		t.Errorf("ThreadDispositionsRejected = %+v, want Malformed 1", got.ThreadDispositionsRejected)
	}
}
