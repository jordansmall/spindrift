package signalwire

import (
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestIssueIntentValidate pins Validate's rule set. Type is not required:
// a log-carrier payload's Type can be blank, and the socket enforces it on
// top (signalsocket_test.go's TestRejectEmpty).
func TestIssueIntentValidate(t *testing.T) {
	bad := string([]byte{0xff})
	big := strings.Repeat("x", MaxBodyBytes+1)
	const validUnifiedDiff = "--- a/foo.go\n+++ b/foo.go\n@@ -1,2 +1,2 @@\n package foo\n-func Old() {}\n+func New() {}\n"

	cases := []struct {
		name       string
		intent     IssueIntent
		wantStatus string // "" means Validate must return nil
		wantCode   int
	}{
		{"valid minimal", IssueIntent{Title: "t", Body: "b"}, "", 0},
		{
			"valid with class, concurrence, dedup",
			IssueIntent{Title: "t", Body: "b", Type: "bug", Class: "flaky-test", Concurrence: "confirmed", DedupTerms: []string{"term"}},
			"", 0,
		},
		{"blank dedup term ok", IssueIntent{Title: "t", Body: "b", DedupTerms: []string{"   "}}, "", 0},
		{"40-char class ok", IssueIntent{Title: "t", Body: "b", Class: strings.Repeat("a", MaxClassLen)}, "", 0},
		{
			"valid patch accepted",
			IssueIntent{Title: "t", Body: "b", Patch: validUnifiedDiff},
			"", 0,
		},
		{
			"non-diff patch rejected",
			IssueIntent{Title: "t", Body: "b", Patch: "just some ordinary text\n"},
			"invalid_patch", 400,
		},
		{
			"oversize patch rejected",
			IssueIntent{Title: "t", Body: "b", Patch: big},
			"oversize", 413,
		},
		{
			"binary hunk patch rejected",
			IssueIntent{Title: "t", Body: "b", Patch: "diff --git a/foo.bin b/foo.bin\nindex 1234567..89abcde 100644\nBinary files a/foo.bin and b/foo.bin differ\n"},
			"invalid_patch", 400,
		},
		{"blank title", IssueIntent{Title: " ", Body: "b"}, "empty", 400},
		{"blank body", IssueIntent{Title: "t", Body: ""}, "empty", 400},
		{"invalid utf-8 in title", IssueIntent{Title: bad, Body: "b"}, "invalid_utf8", 400},
		{"invalid utf-8 in body", IssueIntent{Title: "t", Body: bad}, "invalid_utf8", 400},
		{"invalid utf-8 in type", IssueIntent{Title: "t", Body: "b", Type: bad}, "invalid_utf8", 400},
		{"invalid utf-8 in dedup term", IssueIntent{Title: "t", Body: "b", DedupTerms: []string{bad}}, "invalid_utf8", 400},
		{"invalid utf-8 in class", IssueIntent{Title: "t", Body: "b", Class: bad}, "invalid_utf8", 400},
		{"invalid utf-8 in concurrence", IssueIntent{Title: "t", Body: "b", Concurrence: bad}, "invalid_utf8", 400},
		{"oversize body", IssueIntent{Title: "t", Body: big}, "oversize", 413},
		{"oversize class", IssueIntent{Title: "t", Body: "b", Class: big}, "oversize", 413},
		{"bad class uppercase/underscore", IssueIntent{Title: "t", Body: "b", Class: "Error_Handling"}, "invalid_class", 400},
		{"bad class leading hyphen", IssueIntent{Title: "t", Body: "b", Class: "-x"}, "invalid_class", 400},
		{"bad class over max length", IssueIntent{Title: "t", Body: "b", Class: strings.Repeat("a", MaxClassLen+1)}, "invalid_class", 400},
		{"bad class embedded space", IssueIntent{Title: "t", Body: "b", Class: "a b"}, "invalid_class", 400},
		{"cites and metric ok", IssueIntent{Title: "t", Body: "b", Cites: []string{"summary:usd-per-record", "role:implement:avg-usd"}, Metric: "usd-per-record"}, "", 0},
		{"blank cite", IssueIntent{Title: "t", Body: "b", Cites: []string{" "}}, "empty", 400},
		{"invalid utf-8 in cite", IssueIntent{Title: "t", Body: "b", Cites: []string{bad}}, "invalid_utf8", 400},
		{"oversize cite", IssueIntent{Title: "t", Body: "b", Cites: []string{big}}, "oversize", 413},
		{"invalid utf-8 in metric", IssueIntent{Title: "t", Body: "b", Metric: bad}, "invalid_utf8", 400},
		{"bad metric uppercase", IssueIntent{Title: "t", Body: "b", Metric: "Block_Rate"}, "invalid_metric", 400},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rej := tc.intent.Validate()
			if tc.wantStatus == "" {
				if rej != nil {
					t.Fatalf("Validate() = %+v, want accept", *rej)
				}
				return
			}
			if rej == nil {
				t.Fatalf("Validate() = accept, want reject %q", tc.wantStatus)
			}
			if rej.Status != tc.wantStatus || rej.Code != tc.wantCode {
				t.Fatalf("Validate() = (%q, %d), want (%q, %d): %q", rej.Status, rej.Code, tc.wantStatus, tc.wantCode, rej.Reason)
			}
		})
	}
}

// TestIssueIntentValidateInvalidClassNamesRule pins invalid_class's Reason
// to ClassRule, so a Box learns the grammar it violated.
func TestIssueIntentValidateInvalidClassNamesRule(t *testing.T) {
	rej := IssueIntent{Title: "t", Body: "b", Class: "Not_A_Slug"}.Validate()
	if rej == nil {
		t.Fatal("Validate() = accept, want invalid_class reject")
	}
	if !strings.Contains(rej.Reason, ClassRule) {
		t.Errorf("Reason = %q, want it to contain ClassRule %q", rej.Reason, ClassRule)
	}
}

func TestPRIntentValidate(t *testing.T) {
	cases := []struct {
		name       string
		intent     PRIntent
		wantStatus string // "" means Validate must return nil
		wantCode   int
	}{
		{"single line", PRIntent{Title: "fix: x", Body: "line one\nline two"}, "", 0},
		{"empty title", PRIntent{Title: "", Body: "b"}, "empty", 400},
		{"oversize multi-line title", PRIntent{Title: strings.Repeat("a\n", MaxBodyBytes), Body: "b"}, "oversize", 413},
		{"LF in title", PRIntent{Title: "a\nb", Body: "b"}, "multiline_title", 400},
		{"leading LF in title", PRIntent{Title: "\na", Body: "b"}, "multiline_title", 400},
		{"CR in title", PRIntent{Title: "a\rb", Body: "b"}, "multiline_title", 400},
		{"CRLF in title", PRIntent{Title: "a\r\nb", Body: "b"}, "multiline_title", 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rej := tc.intent.Validate()
			if tc.wantStatus == "" {
				if rej != nil {
					t.Fatalf("Validate() = %+v, want nil", *rej)
				}
				return
			}
			if rej == nil {
				t.Fatalf("Validate() = nil, want (%q, %d)", tc.wantStatus, tc.wantCode)
			}
			if rej.Status != tc.wantStatus || rej.Code != tc.wantCode {
				t.Fatalf("Validate() = (%q, %d), want (%q, %d): %q", rej.Status, rej.Code, tc.wantStatus, tc.wantCode, rej.Reason)
			}
		})
	}
}

func issueSnapshotOf(bodyLen int, comments ...IssueComment) IssueSnapshot {
	return IssueSnapshot{
		Ref: "owner/repo#7", Title: "title", State: "open", Labels: []string{"bug"},
		Body: strings.Repeat("b", bodyLen), Comments: comments,
	}
}

func TestCapIssueSnapshotLeavesASmallSnapshotAlone(t *testing.T) {
	in := issueSnapshotOf(10, IssueComment{Author: "a", CreatedAt: "t", Body: "c"})
	got := CapIssueSnapshot(in)
	if got.Truncated || len(got.Comments) != 1 || got.Body != in.Body {
		t.Fatalf("got %+v, want the snapshot untouched", got)
	}
}

func TestCapIssueSnapshotDropsOldestCommentsFirst(t *testing.T) {
	chunk := strings.Repeat("c", MaxIssueReplyBytes/4)
	in := issueSnapshotOf(10,
		IssueComment{Author: "a", Body: "oldest" + chunk},
		IssueComment{Author: "a", Body: "second" + chunk},
		IssueComment{Author: "a", Body: "third" + chunk},
		IssueComment{Author: "a", Body: "newest" + chunk},
		IssueComment{Author: "a", Body: "latest" + chunk},
	)
	got := CapIssueSnapshot(in)
	if !got.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if n := got.TextBytes(); n > MaxIssueReplyBytes {
		t.Fatalf("text = %d bytes, want <= %d", n, MaxIssueReplyBytes)
	}
	if len(got.Comments) == 0 || len(got.Comments) == len(in.Comments) {
		t.Fatalf("kept %d of %d comments, want some dropped and some kept", len(got.Comments), len(in.Comments))
	}
	if last := got.Comments[len(got.Comments)-1]; !strings.HasPrefix(last.Body, "latest") {
		t.Errorf("newest comment was dropped; kept tail %q", last.Body[:6])
	}
	if got.Body != in.Body {
		t.Error("body was cut while comments could still be dropped")
	}
}

func TestCapIssueSnapshotCutsBodyOnARuneBoundary(t *testing.T) {
	in := issueSnapshotOf(0)
	in.Body = strings.Repeat("é", MaxIssueReplyBytes) // 2 bytes per rune
	got := CapIssueSnapshot(in)
	if !got.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if !utf8.ValidString(got.Body) {
		t.Error("cut body is not valid utf-8")
	}
	if n := got.TextBytes(); n > MaxIssueReplyBytes {
		t.Fatalf("text = %d bytes, want <= %d", n, MaxIssueReplyBytes)
	}
	if got.Body == "" {
		t.Error("body cut to nothing; want the head of the body kept")
	}
}

func TestCapIssueSnapshotBoundsEveryField(t *testing.T) {
	big := strings.Repeat("x", 2*MaxIssueReplyBytes)
	got := CapIssueSnapshot(IssueSnapshot{Title: big, Labels: []string{big, big}, Body: big,
		Comments: []IssueComment{{Body: big}}})
	if n := got.TextBytes(); n > MaxIssueReplyBytes {
		t.Fatalf("text = %d bytes, want <= %d", n, MaxIssueReplyBytes)
	}
	if !got.Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestThreadReplyValidate(t *testing.T) {
	ok := func(mut func(*ThreadReply)) ThreadReply {
		r := ThreadReply{TargetID: "PRRT_1", TargetKind: TargetThread, Disposition: DispositionAddressed, Body: "done"}
		if mut != nil {
			mut(&r)
		}
		return r
	}
	cases := []struct {
		name       string
		reply      ThreadReply
		wantStatus string // "" means Validate must return nil
		wantCode   int
	}{
		{"addressed", ok(nil), "", 0},
		{"addressed without body", ok(func(r *ThreadReply) { r.Body = "" }), "", 0},
		{"summary target", ok(func(r *ThreadReply) { r.TargetKind = TargetSummary }), "", 0},
		{"no-response-needed", ok(func(r *ThreadReply) { r.Disposition = DispositionNoResponseNeeded; r.Body = "" }), "", 0},
		{"declined with reason", ok(func(r *ThreadReply) { r.Disposition = DispositionDeclined; r.Body = "out of scope" }), "", 0},
		{"declined without body", ok(func(r *ThreadReply) { r.Disposition = DispositionDeclined; r.Body = "" }), "empty", 400},
		{"declined blank body", ok(func(r *ThreadReply) { r.Disposition = DispositionDeclined; r.Body = " \n" }), "empty", 400},
		{"empty target id", ok(func(r *ThreadReply) { r.TargetID = "" }), "empty", 400},
		{"blank target id", ok(func(r *ThreadReply) { r.TargetID = "  " }), "empty", 400},
		{"bad target kind", ok(func(r *ThreadReply) { r.TargetKind = "comment" }), "invalid_target_kind", 400},
		{"empty target kind", ok(func(r *ThreadReply) { r.TargetKind = "" }), "invalid_target_kind", 400},
		{"case-variant target kind", ok(func(r *ThreadReply) { r.TargetKind = "Thread" }), "invalid_target_kind", 400},
		{"bad disposition", ok(func(r *ThreadReply) { r.Disposition = "ignored" }), "invalid_disposition", 400},
		{"empty disposition", ok(func(r *ThreadReply) { r.Disposition = "" }), "invalid_disposition", 400},
		{"oversize body", ok(func(r *ThreadReply) { r.Body = strings.Repeat("a", MaxBodyBytes+1) }), "oversize", 413},
		{"oversize target id", ok(func(r *ThreadReply) { r.TargetID = strings.Repeat("a", MaxBodyBytes+1) }), "oversize", 413},
		{"invalid utf-8 body", ok(func(r *ThreadReply) { r.Body = "a\xff" }), "invalid_utf8", 400},
		{"invalid utf-8 target id", ok(func(r *ThreadReply) { r.TargetID = "a\xff" }), "invalid_utf8", 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rej := tc.reply.Validate(nil)
			if tc.wantStatus == "" {
				if rej != nil {
					t.Fatalf("Validate() = %+v, want nil", *rej)
				}
				return
			}
			if rej == nil {
				t.Fatalf("Validate() = nil, want (%q, %d)", tc.wantStatus, tc.wantCode)
			}
			if rej.Status != tc.wantStatus || rej.Code != tc.wantCode {
				t.Fatalf("Validate() = (%q, %d), want (%q, %d): %q", rej.Status, rej.Code, tc.wantStatus, tc.wantCode, rej.Reason)
			}
		})
	}
}

// TestThreadReplyValidateBotOnly pins ADR 0082: an addressed disposition on a
// bot-only thread needs a body saying what was checked. Summaries and targets
// outside the bot-only set keep the plain rules, and declined needs its reason
// everywhere.
func TestThreadReplyValidateBotOnly(t *testing.T) {
	botOnly := map[string]bool{"PRRT_bot": true, "REV_1": true}
	targets := []struct {
		name string
		id   string
		kind TargetKind
		// evidence is whether an addressed reply with no body is rejected.
		evidence bool
	}{
		{"bot-only thread", "PRRT_bot", TargetThread, true},
		{"mixed thread", "PRRT_mixed", TargetThread, false},
		{"human thread", "PRRT_human", TargetThread, false},
		{"thread not in snapshot", "PRRT_gone", TargetThread, false},
		{"summary in set", "REV_1", TargetSummary, false},
	}
	for _, tg := range targets {
		for _, tc := range []struct {
			name   string
			disp   Disposition
			body   string
			status string
		}{
			{"addressed with body", DispositionAddressed, "ran the test", ""},
			{"addressed empty body", DispositionAddressed, "", "evidence_required"},
			{"addressed whitespace body", DispositionAddressed, " \n\t", "evidence_required"},
			{"declined with reason", DispositionDeclined, "out of scope", ""},
			{"declined without reason", DispositionDeclined, "", "empty"},
			{"no-response-needed with body", DispositionNoResponseNeeded, "n/a", ""},
			{"no-response-needed without body", DispositionNoResponseNeeded, "", ""},
		} {
			t.Run(tg.name+"/"+tc.name, func(t *testing.T) {
				want := tc.status
				if want == "evidence_required" && !tg.evidence {
					want = ""
				}
				r := ThreadReply{TargetID: tg.id, TargetKind: tg.kind, Disposition: tc.disp, Body: tc.body}
				rej := r.Validate(botOnly)
				if want == "" {
					if rej != nil {
						t.Fatalf("Validate() = %+v, want nil", *rej)
					}
					return
				}
				if rej == nil || rej.Status != want || rej.Code != http.StatusBadRequest {
					t.Fatalf("Validate() = %+v, want status %q code %d", rej, want, http.StatusBadRequest)
				}
			})
		}
	}
}

// TestSupersedeByTarget pins the carrier-shared buffer rule: replace in
// place keeps first-arrival position, a new target past max is refused, and
// the returned index names the stored item.
func TestSupersedeByTarget(t *testing.T) {
	type e struct{ id, v string }
	id := func(o e) string { return o.id }

	list, i, ok := SupersedeByTarget(nil, e{"a", "1"}, id, 2)
	if !ok || i != 0 {
		t.Fatalf("first append: i=%d ok=%v", i, ok)
	}
	list, i, ok = SupersedeByTarget(list, e{"b", "1"}, id, 2)
	if !ok || i != 1 {
		t.Fatalf("second append: i=%d ok=%v", i, ok)
	}
	list, i, ok = SupersedeByTarget(list, e{"a", "2"}, id, 2)
	if !ok || i != 0 || len(list) != 2 || list[0].v != "2" {
		t.Fatalf("supersede at cap: i=%d ok=%v list=%v", i, ok, list)
	}
	list, _, ok = SupersedeByTarget(list, e{"c", "1"}, id, 2)
	if ok || len(list) != 2 {
		t.Fatalf("new target past cap: ok=%v list=%v", ok, list)
	}
}
