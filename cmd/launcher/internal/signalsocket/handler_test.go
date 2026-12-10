package signalsocket_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/signalsocket"
	"spindrift.dev/launcher/internal/signalwire"
)

// do serves one request against a fresh recorder and returns it.
func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func decodeReject(t *testing.T, w *httptest.ResponseRecorder) signalwire.Reject {
	t.Helper()
	var rej signalwire.Reject
	if err := json.Unmarshal(w.Body.Bytes(), &rej); err != nil {
		t.Fatalf("reject reply %q: %v", w.Body.String(), err)
	}
	return rej
}

func wantReject(t *testing.T, w *httptest.ResponseRecorder, status string, code int) signalwire.Reject {
	t.Helper()
	rej := decodeReject(t, w)
	if rej.Status != status || w.Code != code {
		t.Fatalf("got %d/%q (reason %q), want %d/%q", w.Code, rej.Status, rej.Reason, code, status)
	}
	if strings.Contains(rej.Reason, "\n") {
		t.Errorf("reason %q spans more than one line", rej.Reason)
	}
	return rej
}

func TestHandlerAcceptsEveryKind(t *testing.T) {
	b := newAll(t)
	h := signalsocket.NewHandler(b, nil, nil, nil)

	for _, tc := range []struct {
		path string
		body string
		kind signalwire.Kind
	}{
		{"/comment", `{"body":"looks good"}`, signalwire.KindComment},
		{"/pr-intent", `{"title":"fix the thing","body":"details"}`, signalwire.KindPRIntent},
		{"/issue-intent", `{"title":"flaky test","body":"details","type":"bug"}`, signalwire.KindIssueIntent},
		{"/thread-reply", `{"target_id":"PRRT_1","target_kind":"thread","disposition":"addressed","body":"fixed"}`, signalwire.KindThreadReply},
	} {
		w := do(t, h, http.MethodPost, tc.path, tc.body)
		if w.Code != http.StatusOK {
			t.Fatalf("POST %s = %d (%s), want 200", tc.path, w.Code, w.Body.String())
		}
		var rec signalwire.Receipt
		if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil {
			t.Fatalf("POST %s receipt %q: %v", tc.path, w.Body.String(), err)
		}
		if rec.Kind != tc.kind || rec.Bytes == 0 || !strings.HasPrefix(rec.Hash, "sha256:") || rec.Sequence == 0 {
			t.Errorf("POST %s receipt = %+v, want a complete receipt for %q", tc.path, rec, tc.kind)
		}
	}

	if c, ok := b.Comment(); !ok || c.Body != "looks good" {
		t.Errorf("buffered comment = %+v (ok=%v), want the posted body", c, ok)
	}
	if p, ok := b.PRIntent(); !ok || p.Title != "fix the thing" {
		t.Errorf("buffered pr intent = %+v (ok=%v), want the posted title", p, ok)
	}
	if got := b.IssueIntents(); len(got) != 1 || got[0].Type != "bug" {
		t.Errorf("buffered issue intents = %+v, want one bug intent", got)
	}

	if got := b.ThreadReplies(); len(got) != 1 || got[0].TargetID != "PRRT_1" {
		t.Errorf("buffered thread replies = %+v, want one for PRRT_1", got)
	}

	w := do(t, h, http.MethodGet, "/status", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /status = %d (%s), want 200", w.Code, w.Body.String())
	}
	var st signalwire.Status
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("GET /status body %q: %v", w.Body.String(), err)
	}
	if st.Comment == nil || st.PRIntent == nil || len(st.IssueIntents) != 1 || len(st.ThreadReplies) != 1 {
		t.Errorf("GET /status = %+v, want all four kinds reported", st)
	}
}

func TestHandlerRejectsUnknownPathWithoutEchoingIt(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)
	for _, path := range []string{"/merge", "/comment/7", "/"} {
		w := do(t, h, http.MethodPost, path, `{"body":"x"}`)
		wantReject(t, w, "unknown_kind", http.StatusNotFound)
		if path != "/" && strings.Contains(w.Body.String(), strings.TrimPrefix(path, "/")) {
			t.Errorf("POST %s reply %q echoes the requested path", path, w.Body.String())
		}
	}
}

// The mirror names an unknown route "unknown", never the Box-controlled path,
// so a caller cannot write its own text into the launcher's log.
func TestHandlerMirrorsUnknownKindWithoutEchoingPath(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)
	w := do(t, h, http.MethodPost, "/comments-typo-xyz", `{"body":"x"}`)
	wantReject(t, w, "unknown_kind", http.StatusNotFound)

	ops := mirroredOps(t, log.String())
	if len(ops) != 1 {
		t.Fatalf("mirrored %d ops, want one per request (1): %+v", len(ops), ops)
	}
	if ops[0].Kind != "unknown" || ops[0].Decision != "reject" {
		t.Fatalf("mirrored %+v, want an unknown-kind reject", ops[0])
	}
	if strings.Contains(log.String(), "comments-typo-xyz") {
		t.Errorf("mirror line %q echoes the requested path", log.String())
	}
}

func TestHandlerRejectsWrongMethod(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)
	cases := []struct {
		method, path, wantKind string
	}{
		{http.MethodGet, "/comment", "comment"},
		{http.MethodGet, "/pr-intent", "pr-intent"},
		{http.MethodPut, "/issue-intent", "issue-intent"},
		{http.MethodGet, "/thread-reply", "thread-reply"},
		{http.MethodPost, "/status", "status"},
	}
	for _, tc := range cases {
		w := do(t, h, tc.method, tc.path, "")
		wantReject(t, w, "method_not_allowed", http.StatusMethodNotAllowed)
	}

	// A wrong method still resolves from the path: the mirrored kind is the
	// route's own, not "unknown".
	ops := mirroredOps(t, log.String())
	if len(ops) != len(cases) {
		t.Fatalf("mirrored %d ops, want one per request (%d): %+v", len(ops), len(cases), ops)
	}
	for i, tc := range cases {
		if ops[i].Kind != tc.wantKind {
			t.Errorf("%s %s mirrored kind %q, want %q", tc.method, tc.path, ops[i].Kind, tc.wantKind)
		}
	}
}

func TestHandlerRejectsMalformedBody(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)
	for _, body := range []string{``, `{`, `[{"body":"x"}]`, `"just a string"`, `{"body":"x"} {"body":"y"}`} {
		w := do(t, h, http.MethodPost, "/comment", body)
		wantReject(t, w, "malformed_json", http.StatusBadRequest)
	}
}

// TestHandlerRejectsMalformedPatch drives a malformed patch over the real
// HTTP route (ADR 0057, issue #4072).
func TestHandlerRejectsMalformedPatch(t *testing.T) {
	b := newAll(t)
	h := signalsocket.NewHandler(b, nil, nil, nil)

	w := do(t, h, http.MethodPost, "/issue-intent",
		`{"title":"t","body":"b","type":"bug","patch":"just some ordinary text"}`)
	rej := wantReject(t, w, "invalid_patch", http.StatusBadRequest)
	if !strings.Contains(rej.Reason, "unified diff") {
		t.Errorf("reason = %q, want it to say the patch is not a unified diff", rej.Reason)
	}

	big := strings.Repeat("x", signalwire.MaxBodyBytes+1)
	w = do(t, h, http.MethodPost, "/issue-intent",
		`{"title":"t","body":"b","type":"bug","patch":"`+big+`"}`)
	rej = wantReject(t, w, "oversize", http.StatusRequestEntityTooLarge)
	if !strings.HasPrefix(rej.Reason, "patch ") {
		t.Errorf("reason = %q, want it to name patch", rej.Reason)
	}

	if got := b.IssueIntents(); len(got) != 0 {
		t.Fatalf("IssueIntents() = %+v, want none buffered after two rejects", got)
	}
}

// TestHandlerRequestSizeAccommodatesBodyAndPatch pins MaxRequestBytes as sized
// for two worst-case-escaped fields (issue #4072): a max body plus a max
// escaped patch must reach per-field validation (invalid_patch), not the
// generic request-size reject.
func TestHandlerRequestSizeAccommodatesBodyAndPatch(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)

	// \u0001 escapes to one control byte, so MaxBodyBytes repeats decode to
	// exactly MaxBodyBytes bytes while costing 6*MaxBodyBytes on the wire.
	escaped := strings.Repeat(`\u0001`, signalwire.MaxBodyBytes)
	w := do(t, h, http.MethodPost, "/issue-intent",
		`{"title":"t","body":"`+escaped+`","type":"bug","patch":"`+escaped+`"}`)
	rej := wantReject(t, w, "invalid_patch", http.StatusBadRequest)
	if !strings.Contains(rej.Reason, "unified diff") {
		t.Errorf("reason = %q, want it to say the patch is not a unified diff", rej.Reason)
	}
}

// Content is never destination (issue #3724): a request that tries to name one
// must fail loudly rather than have the field dropped on the floor.
func TestHandlerRejectsDestinationFields(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)
	for _, tc := range []struct{ path, body string }{
		{"/comment", `{"body":"x","issue":7}`},
		{"/pr-intent", `{"title":"t","body":"x","branch":"main"}`},
		{"/issue-intent", `{"title":"t","body":"x","type":"bug","labels":["p1"]}`},
	} {
		w := do(t, h, http.MethodPost, tc.path, tc.body)
		wantReject(t, w, "malformed_json", http.StatusBadRequest)
	}
}

func TestHandlerRejectsOversizeBody(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)

	// Over the reader's ceiling: the decoder never sees a whole value.
	huge := strings.Repeat("a", signalwire.MaxRequestBytes+1)
	for _, tc := range []struct{ path, body string }{
		{"/comment", `{"body":"` + huge + `"}`},
		{"/pr-intent", `{"title":"t","body":"` + huge + `"}`},
	} {
		w := do(t, h, http.MethodPost, tc.path, tc.body)
		wantReject(t, w, "oversize", http.StatusRequestEntityTooLarge)
	}

	// Under the reader's ceiling but over the buffer's own body limit.
	big := strings.Repeat("b", signalwire.MaxBodyBytes+1)
	for _, tc := range []struct{ path, body string }{
		{"/comment", `{"body":"` + big + `"}`},
		{"/pr-intent", `{"title":"t","body":"` + big + `"}`},
	} {
		w := do(t, h, http.MethodPost, tc.path, tc.body)
		wantReject(t, w, "oversize", http.StatusRequestEntityTooLarge)
	}
}

// A field over the buffer's limit still decodes, so the mirror carries its
// receipt's size and hash though it was never buffered.
func TestHandlerMirrorsSizeAndHashOnAFieldOversizeReject(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)
	body := strings.Repeat("c", signalwire.MaxBodyBytes+1)
	w := do(t, h, http.MethodPost, "/comment", `{"body":"`+body+`"}`)
	wantReject(t, w, "oversize", http.StatusRequestEntityTooLarge)

	ops := mirroredOps(t, log.String())
	if len(ops) != 1 {
		t.Fatalf("mirrored %d ops, want one per request (1): %+v", len(ops), ops)
	}
	if ops[0].Kind != "comment" || ops[0].Decision != "reject" {
		t.Fatalf("mirrored %+v, want a comment reject", ops[0])
	}
	if ops[0].Size != len(body) || !strings.HasPrefix(ops[0].Hash, "sha256:") {
		t.Errorf("mirrored %+v, want size %d and a sha256 hash of the refused body", ops[0], len(body))
	}
}

// A max-size body escapes to more bytes than it holds, so the reader's ceiling
// must leave the buffer's own limit room to be the binding one.
func TestHandlerAcceptsMaxSizeBody(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)
	body, err := json.Marshal(signalwire.Comment{Body: strings.Repeat("\x01", signalwire.MaxBodyBytes)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	w := do(t, h, http.MethodPost, "/comment", string(body))
	if w.Code != http.StatusOK {
		t.Fatalf("POST /comment with a max-size escaped body = %d (%s), want 200", w.Code, w.Body.String())
	}
}

// A usage report (a client-side bad or missing flag that never reached a real
// route) mirrors as one spindrift_op with decision "usage" and leaves the
// buffer, and so settle, untouched (ADR 0052, issue #3867).
func TestHandlerMirrorsUsageReportWithoutTouchingTheBuffer(t *testing.T) {
	for _, tc := range []struct {
		path, wantKind string
	}{
		{"/comment/usage", "comment"},
		{"/pr-intent/usage", "pr-intent"},
		{"/issue-intent/usage", "issue-intent"},
		{"/status/usage", "status"},
		{"/usage", "unknown"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var log strings.Builder
			b := newAll(t)
			h := signalsocket.NewHandler(b, &log, nil, nil)

			w := do(t, h, http.MethodPost, tc.path, `{"reason":"flag provided but not defined: -nonce"}`)
			if w.Code != http.StatusNoContent {
				t.Fatalf("POST %s = %d (%s), want 204", tc.path, w.Code, w.Body.String())
			}

			ops := mirroredOps(t, log.String())
			if len(ops) != 1 {
				t.Fatalf("mirrored %d ops, want one per request (1): %+v", len(ops), ops)
			}
			if ops[0].Kind != tc.wantKind || ops[0].Decision != "usage" || ops[0].Reason != "flag provided but not defined: -nonce" {
				t.Fatalf("mirrored %+v, want kind %q decision usage with the reason", ops[0], tc.wantKind)
			}
			if ops[0].Size != 0 || ops[0].Hash != "" {
				t.Errorf("mirrored %+v, want no size or hash -- nothing was buffered", ops[0])
			}

			if c, ok := b.Comment(); ok {
				t.Errorf("buffered comment = %+v, want none after a usage report", c)
			}
			if p, ok := b.PRIntent(); ok {
				t.Errorf("buffered pr intent = %+v, want none after a usage report", p)
			}
			if got := b.IssueIntents(); len(got) != 0 {
				t.Errorf("buffered issue intents = %+v, want none after a usage report", got)
			}
			st := b.Status()
			if st.Comment != nil || st.PRIntent != nil || len(st.IssueIntents) != 0 {
				t.Errorf("status = %+v, want an untouched buffer after a usage report", st)
			}
		})
	}
}

// An oversized, malformed, or wrong-method usage report is refused like
// every other request -- mirrored once as a reject, buffer untouched.
func TestHandlerRejectsBadUsageReports(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body, wantStatus string
		wantCode                             int
	}{
		{"oversize reason", http.MethodPost, "/comment/usage", `{"reason":"` + strings.Repeat("x", signalwire.MaxUsageReasonBytes+1) + `"}`, "oversize", http.StatusRequestEntityTooLarge},
		{"oversize request", http.MethodPost, "/comment/usage", `{"reason":"` + strings.Repeat("x", signalwire.MaxRequestBytes+1) + `"}`, "oversize", http.StatusRequestEntityTooLarge},
		{"malformed json", http.MethodPost, "/comment/usage", `{`, "malformed_json", http.StatusBadRequest},
		{"unknown field", http.MethodPost, "/comment/usage", `{"reason":"x","kind":"comment"}`, "malformed_json", http.StatusBadRequest},
		{"empty reason", http.MethodPost, "/comment/usage", `{"reason":""}`, "malformed_json", http.StatusBadRequest},
		{"wrong method", http.MethodGet, "/comment/usage", "", "method_not_allowed", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log strings.Builder
			b := newAll(t)
			h := signalsocket.NewHandler(b, &log, nil, nil)

			w := do(t, h, tc.method, tc.path, tc.body)
			wantReject(t, w, tc.wantStatus, tc.wantCode)

			ops := mirroredOps(t, log.String())
			if len(ops) != 1 {
				t.Fatalf("mirrored %d ops, want one per request (1): %+v", len(ops), ops)
			}
			if ops[0].Kind != "comment" || ops[0].Decision != "reject" {
				t.Fatalf("mirrored %+v, want a comment reject", ops[0])
			}

			st := b.Status()
			if st.Comment != nil || st.PRIntent != nil || len(st.IssueIntents) != 0 {
				t.Errorf("status = %+v, want an untouched buffer after a refused usage report", st)
			}
		})
	}
}

func TestHandlerRejectsKindNotConsumed(t *testing.T) {
	b := signalsocket.New(signalsocket.Config{Consumes: []signalwire.Kind{signalwire.KindComment}})
	h := signalsocket.NewHandler(b, nil, nil, nil)
	w := do(t, h, http.MethodPost, "/pr-intent", `{"title":"t","body":"x"}`)
	wantReject(t, w, "kind_not_consumed", http.StatusConflict)
}

// A usage report for a kind outside Consumes is still accepted: the Consumes
// gate lives in the buffer's Accept* methods, which usageReport never calls.
func TestHandlerAcceptsUsageReportForAKindNotConsumed(t *testing.T) {
	var log strings.Builder
	b := signalsocket.New(signalsocket.Config{Consumes: []signalwire.Kind{signalwire.KindComment}})
	h := signalsocket.NewHandler(b, &log, nil, nil)

	w := do(t, h, http.MethodPost, "/pr-intent/usage", `{"reason":"-title is required"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("POST /pr-intent/usage = %d (%s), want 204 even though pr-intent is not consumed", w.Code, w.Body.String())
	}

	ops := mirroredOps(t, log.String())
	if len(ops) != 1 {
		t.Fatalf("mirrored %d ops, want one per request (1): %+v", len(ops), ops)
	}
	if ops[0].Kind != "pr-intent" || ops[0].Decision != "usage" || ops[0].Reason != "-title is required" {
		t.Fatalf("mirrored %+v, want a pr-intent usage report despite the unconsumed kind", ops[0])
	}

	st := b.Status()
	if st.Comment != nil || st.PRIntent != nil || len(st.IssueIntents) != 0 {
		t.Errorf("status = %+v, want an untouched buffer after a usage report", st)
	}
}

func mirroredOps(t *testing.T, log string) []hostop.SpindriftOp {
	t.Helper()
	var ops []hostop.SpindriftOp
	for _, line := range strings.Split(strings.TrimSuffix(log, "\n"), "\n") {
		if line == "" {
			continue
		}
		var ev hostop.Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("mirror line %q: %v", line, err)
		}
		if ev.Type != "spindrift_op" || ev.SpindriftOp == nil {
			t.Fatalf("mirror line %q is not a spindrift_op event", line)
		}
		if ev.SpindriftOp.Op != "signal" {
			t.Fatalf("mirror line %q: op = %q, want %q", line, ev.SpindriftOp.Op, "signal")
		}
		ops = append(ops, *ev.SpindriftOp)
	}
	return ops
}

func TestHandlerMirrorsOneOpPerRequest(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)

	do(t, h, http.MethodPost, "/comment", `{"body":"looks good"}`)
	do(t, h, http.MethodPost, "/issue-intent", `{"title":"t","body":"x","type":"chore"}`)
	do(t, h, http.MethodGet, "/status", "")
	do(t, h, http.MethodPost, "/comment", `{"body":"   "}`)
	do(t, h, http.MethodGet, "/comment", "")
	do(t, h, http.MethodPost, "/nope", `{}`)

	ops := mirroredOps(t, log.String())
	if len(ops) != 6 {
		t.Fatalf("mirrored %d ops, want one per request (6): %+v", len(ops), ops)
	}
	for i, want := range []struct {
		kind, decision string
		// hasReceipt: the content decoded far enough for the buffer to
		// compute a receipt, accepted or refused.
		hasReceipt bool
	}{
		{"comment", "accept", true},
		{"issue-intent", "accept", true},
		{"status", "read", false},
		{"comment", "reject", true},  // empty body: decodes fine, the buffer refuses it
		{"comment", "reject", false}, // wrong method: never reaches the buffer
		{"unknown", "reject", false}, // unknown route: never reaches the buffer
	} {
		got := ops[i]
		if got.Kind != want.kind || got.Decision != want.decision {
			t.Errorf("op %d = kind %q decision %q, want %q/%q", i, got.Kind, got.Decision, want.kind, want.decision)
		}
		if want.hasReceipt && (got.Size == 0 || !strings.HasPrefix(got.Hash, "sha256:")) {
			t.Errorf("op %d = %+v, want the receipt's size and hash", i, got)
		}
		if !want.hasReceipt && (got.Size != 0 || got.Hash != "") {
			t.Errorf("op %d = %+v, want no size or hash", i, got)
		}
		if want.decision == "reject" && got.Reason == "" {
			t.Errorf("op %d = %+v, want the reject reason", i, got)
		}
		if want.decision != "reject" && got.Reason != "" {
			t.Errorf("op %d = %+v, want no reason on a non-reject", i, got)
		}
	}
}

func TestHandlerMirrorsSizeAndHashFromTheReceipt(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)
	w := do(t, h, http.MethodPost, "/comment", `{"body":"looks good"}`)
	var rec signalwire.Receipt
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil {
		t.Fatalf("receipt: %v", err)
	}
	ops := mirroredOps(t, log.String())
	if len(ops) != 1 || ops[0].Size != rec.Bytes || ops[0].Hash != rec.Hash {
		t.Errorf("mirrored %+v, want size %d and hash %q from the receipt", ops, rec.Bytes, rec.Hash)
	}
}

// A reply crosses back into the Box, so it may name no path, token or issue.
func TestHandlerReplyNamesNothingOutsideTheBox(t *testing.T) {
	b := signalsocket.New(signalsocket.Config{
		Consumes:        []signalwire.Kind{signalwire.KindComment, signalwire.KindIssueIntent},
		MaxIssueIntents: 1,
	})
	h := signalsocket.NewHandler(b, io.Discard, nil, nil)

	reqs := []struct{ method, path, body string }{
		{http.MethodPost, "/comment", `{"body":"looks good"}`},
		{http.MethodPost, "/issue-intent", `{"title":"t","body":"x","type":"bug"}`},
		{http.MethodPost, "/issue-intent", `{"title":"u","body":"y","type":"chore"}`}, // intent_cap
		{http.MethodGet, "/status", ""},
		{http.MethodPost, "/pr-intent", `{"title":"t","body":"x"}`},                  // kind_not_consumed
		{http.MethodPost, "/comment", `{"body":"x","issue":7}`},                      // malformed_json
		{http.MethodPost, "/comment", `{"body":""}`},                                 // empty
		{http.MethodPost, "/comment", "{\"body\":\"\xff\xfe\"}"},                     // invalid utf-8 bytes
		{http.MethodPost, "/issue-intent", `{"title":"t","body":"x","type":"epic"}`}, // invalid_type
		{http.MethodPost, "/comment", `{"body":"` + strings.Repeat("c", signalwire.MaxBodyBytes+1) + `"}`},
		{http.MethodGet, "/comment", ""},
		{http.MethodPost, "/tmp/escape", `{}`},
	}
	for _, r := range reqs {
		w := do(t, h, r.method, r.path, r.body)
		got := w.Body.String()
		for _, banned := range []string{"/", "#", "tmp"} {
			if strings.Contains(strings.ToLower(got), banned) {
				t.Errorf("%s %s reply %q contains %q", r.method, r.path, got, banned)
			}
		}
	}
}

func TestHandlerNilLogWriterDiscardsTheMirror(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)
	if w := do(t, h, http.MethodPost, "/comment", `{"body":"x"}`); w.Code != http.StatusOK {
		t.Fatalf("POST /comment with a nil log writer = %d, want 200", w.Code)
	}
}

// encoding/json substitutes U+FFFD for invalid bytes, so the check must sit
// ahead of the decoder.
func TestHandlerRejectsInvalidUTF8Bytes(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)
	for _, tc := range []struct{ path, body string }{
		{"/comment", "{\"body\":\"a\xffb\"}"},
		{"/pr-intent", "{\"title\":\"t\",\"body\":\"a\xfeb\"}"},
		{"/issue-intent", "{\"title\":\"a\xffb\",\"body\":\"x\",\"type\":\"bug\"}"},
	} {
		w := do(t, h, http.MethodPost, tc.path, tc.body)
		wantReject(t, w, "invalid_utf8", http.StatusBadRequest)
	}

	ops := mirroredOps(t, log.String())
	if len(ops) != 3 {
		t.Fatalf("mirrored %d ops, want one per request (3): %+v", len(ops), ops)
	}
	for i, want := range []string{"comment", "pr-intent", "issue-intent"} {
		if ops[i].Kind != want || ops[i].Decision != "reject" || ops[i].Reason == "" {
			t.Errorf("op %d = %+v, want a %q reject with a reason", i, ops[i], want)
		}
	}
}

// The bounded read runs before the utf-8 check, so a body over the reader's
// ceiling still reports oversize even when its bytes are invalid utf-8 too.
func TestHandlerRejectsOversizeBeforeInvalidUTF8(t *testing.T) {
	h := signalsocket.NewHandler(newAll(t), nil, nil, nil)
	for _, filler := range []string{"a", "\xff"} {
		huge := strings.Repeat(filler, signalwire.MaxRequestBytes+1)
		w := do(t, h, http.MethodPost, "/comment", `{"body":"`+huge+`"}`)
		wantReject(t, w, "oversize", http.StatusRequestEntityTooLarge)
	}
}

// http.ServeMux would answer a path it cleans (doubled slash, dot segment,
// trailing slash) with its own 307 before any route arm set a decision.
// httptest.NewRequest("//comment") parses as scheme-relative (host
// "comment"), so these use the absolute form; url.Parse leaves dot segments
// unresolved in RequestURI.
func TestHandlerRejectsPathsServeMuxWouldClean(t *testing.T) {
	for _, path := range []string{
		"http://box//comment",
		"http://box/comment/../comment",
		"http://box/comment/",
		"http://box/status/",
	} {
		t.Run(path, func(t *testing.T) {
			var log strings.Builder
			h := signalsocket.NewHandler(newAll(t), &log, nil, nil)
			w := do(t, h, http.MethodPost, path, `{"body":"x"}`)
			if w.Code >= 300 && w.Code < 400 {
				t.Fatalf("POST %s = %d, want a 404 reject, never a redirect", path, w.Code)
			}
			rej := wantReject(t, w, "unknown_kind", http.StatusNotFound)
			// Compare the fixed reason, not a raw-body substring: "status" is
			// the reply's own JSON field name.
			if rej.Reason != "no such signal kind" {
				t.Errorf("POST %s reply reason %q, want the fixed unknown-route reason", path, rej.Reason)
			}

			ops := mirroredOps(t, log.String())
			if len(ops) != 1 {
				t.Fatalf("mirrored %d ops, want one per request (1): %+v", len(ops), ops)
			}
			if ops[0].Kind != "unknown" || ops[0].Decision != "reject" {
				t.Fatalf("mirrored %+v, want an unknown-kind reject", ops[0])
			}
		})
	}
}

type fakeIssueReader struct {
	snap signalwire.IssueSnapshot
	rej  *signalwire.Reject
	refs []string
}

func (f *fakeIssueReader) ReadIssue(ref string) (signalwire.IssueSnapshot, *signalwire.Reject) {
	f.refs = append(f.refs, ref)
	return f.snap, f.rej
}

func TestHandlerIssueReadReturnsTheSnapshotAndMirrorsOneRead(t *testing.T) {
	want := signalwire.IssueSnapshot{
		Ref: "owner/repo#7", Title: "t", State: "open", Labels: []string{"bug"}, Body: "b",
		Comments: []signalwire.IssueComment{{Author: "a", CreatedAt: "2026-01-01T00:00:00Z", Body: "c"}},
	}
	rd := &fakeIssueReader{snap: want}
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, rd, nil)

	w := do(t, h, http.MethodGet, "/issue?ref=owner%2Frepo%237", "")

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s), want 200", w.Code, w.Body)
	}
	var got signalwire.IssueSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("reply %q: %v", w.Body, err)
	}
	if got.Title != "t" || got.State != "open" || len(got.Comments) != 1 || got.Truncated {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if len(rd.refs) != 1 || rd.refs[0] != "owner/repo#7" {
		t.Errorf("reader refs = %q, want [owner/repo#7]", rd.refs)
	}
	ops := mirroredOps(t, log.String())
	if len(ops) != 1 || ops[0].Kind != "issue" || ops[0].Decision != "read" {
		t.Fatalf("ops = %+v, want one issue/read", ops)
	}
	if ops[0].Size != len(strings.TrimSpace(w.Body.String())) || !strings.HasPrefix(ops[0].Hash, "sha256:") {
		t.Errorf("mirrored size/hash = %d/%q, want the reply body's length and a sha256", ops[0].Size, ops[0].Hash)
	}
}

func TestHandlerIssueReadPassesReaderRejectThrough(t *testing.T) {
	rd := &fakeIssueReader{rej: &signalwire.Reject{Status: "out_of_scope", Reason: "ref is outside this dispatch", Code: http.StatusForbidden}}
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, rd, nil)

	w := do(t, h, http.MethodGet, "/issue?ref=other%2Frepo%231", "")

	wantReject(t, w, "out_of_scope", http.StatusForbidden)
	ops := mirroredOps(t, log.String())
	if len(ops) != 1 || ops[0].Kind != "issue" || ops[0].Decision != "reject" {
		t.Fatalf("ops = %+v, want one issue/reject", ops)
	}
	if strings.Contains(log.String(), "other") {
		t.Errorf("mirror %q echoes the Box's ref", log.String())
	}
}

func TestHandlerIssueReadRejectsBadRequests(t *testing.T) {
	cases := []struct {
		name, method, target, status string
		code                         int
	}{
		{"post", http.MethodPost, "/issue?ref=7", "method_not_allowed", http.StatusMethodNotAllowed},
		{"missing ref", http.MethodGet, "/issue", "invalid_ref", http.StatusBadRequest},
		{"empty ref", http.MethodGet, "/issue?ref=", "invalid_ref", http.StatusBadRequest},
		{"blank ref", http.MethodGet, "/issue?ref=%20", "invalid_ref", http.StatusBadRequest},
		{"repeated ref", http.MethodGet, "/issue?ref=1&ref=2", "invalid_ref", http.StatusBadRequest},
		{"invalid utf-8", http.MethodGet, "/issue?ref=%ff", "invalid_ref", http.StatusBadRequest},
		{"oversize", http.MethodGet, "/issue?ref=" + strings.Repeat("a", signalwire.MaxIssueRefBytes+1), "invalid_ref", http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var log strings.Builder
			h := signalsocket.NewHandler(newAll(t), &log, &fakeIssueReader{}, nil)
			wantReject(t, do(t, h, c.method, c.target, ""), c.status, c.code)
			if ops := mirroredOps(t, log.String()); len(ops) != 1 || ops[0].Kind != "issue" || ops[0].Decision != "reject" {
				t.Fatalf("ops = %+v, want one issue/reject", ops)
			}
		})
	}
}

func TestHandlerIssueReadCapsAnOversizedSnapshot(t *testing.T) {
	rd := &fakeIssueReader{snap: signalwire.IssueSnapshot{
		Ref: "owner/repo#7", Title: "t", State: "open",
		Body: strings.Repeat("b", 2*signalwire.MaxIssueReplyBytes),
	}}
	h := signalsocket.NewHandler(newAll(t), nil, rd, nil)

	w := do(t, h, http.MethodGet, "/issue?ref=7", "")

	var got signalwire.IssueSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if !got.Truncated || got.TextBytes() > signalwire.MaxIssueReplyBytes {
		t.Errorf("truncated = %v, text = %d bytes; want truncated within %d", got.Truncated, got.TextBytes(), signalwire.MaxIssueReplyBytes)
	}
}

func TestHandlerIssueReadWithoutAReaderRejects(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)

	wantReject(t, do(t, h, http.MethodGet, "/issue?ref=7", ""), "unsupported", http.StatusNotImplemented)
	if ops := mirroredOps(t, log.String()); len(ops) != 1 || ops[0].Kind != "issue" || ops[0].Decision != "reject" {
		t.Fatalf("ops = %+v, want one issue/reject", ops)
	}
}

func TestHandlerIssueUsageReportIsMirroredUnderTheIssueKind(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)

	w := do(t, h, http.MethodPost, "/issue/usage", `{"reason":"missing ref"}`)

	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}
	if ops := mirroredOps(t, log.String()); len(ops) != 1 || ops[0].Kind != "issue" || ops[0].Decision != "usage" {
		t.Fatalf("ops = %+v, want one issue/usage", ops)
	}
}

func TestGatedHandlerIssueReadRequiresTheSecret(t *testing.T) {
	rd := &fakeIssueReader{snap: signalwire.IssueSnapshot{Ref: "r", Title: "t", State: "open"}}
	h, err := signalsocket.NewGatedHandler(newAll(t), nil, "s3cret", rd, nil)
	if err != nil {
		t.Fatal(err)
	}

	wantReject(t, do(t, h, http.MethodGet, "/issue?ref=7", ""), "unauthorized", http.StatusUnauthorized)
	if len(rd.refs) != 0 {
		t.Fatalf("reader was called %d times without the secret", len(rd.refs))
	}

	r := httptest.NewRequest(http.MethodGet, "/issue?ref=7", nil)
	r.Header.Set(signalwire.SecretHeader, "s3cret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status with the secret = %d (%s), want 200", w.Code, w.Body)
	}
}

func TestHandlerRejectsBadThreadReplies(t *testing.T) {
	big := strings.Repeat("a", signalwire.MaxBodyBytes+1)
	for _, tc := range []struct {
		name, body, status string
		code               int
	}{
		{"bad target_kind", `{"target_id":"A","target_kind":"comment","disposition":"addressed"}`, "invalid_target_kind", 400},
		{"bad disposition", `{"target_id":"A","target_kind":"thread","disposition":"ignored"}`, "invalid_disposition", 400},
		{"oversized body", `{"target_id":"A","target_kind":"thread","disposition":"addressed","body":"` + big + `"}`, "oversize", 413},
		{"declined without body", `{"target_id":"A","target_kind":"thread","disposition":"declined"}`, "empty", 400},
		{"declined blank body", `{"target_id":"A","target_kind":"thread","disposition":"declined","body":"  "}`, "empty", 400},
		{"empty target_id", `{"target_id":"","target_kind":"thread","disposition":"addressed"}`, "empty", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newAll(t)
			h := signalsocket.NewHandler(b, nil, nil, nil)
			wantReject(t, do(t, h, http.MethodPost, "/thread-reply", tc.body), tc.status, tc.code)
			if got := b.ThreadReplies(); len(got) != 0 {
				t.Errorf("buffered %+v after a reject, want nothing", got)
			}
		})
	}
}

func TestHandlerEvidenceFreeAddressedOnBotOnlyThreadRejectsThenCorrectionReplaces(t *testing.T) {
	b := signalsocket.New(signalsocket.Config{Consumes: allKinds(), BotOnly: map[string]bool{"T1": true}})
	h := signalsocket.NewHandler(b, nil, nil, nil)
	wantReject(t, do(t, h, http.MethodPost, "/thread-reply", `{"target_id":"T1","target_kind":"thread","disposition":"addressed"}`), "evidence_required", 400)
	if got := b.ThreadReplies(); len(got) != 0 {
		t.Fatalf("buffered %+v after a reject, want nothing", got)
	}
	if w := do(t, h, http.MethodPost, "/thread-reply", `{"target_id":"T1","target_kind":"thread","disposition":"addressed","body":"fixed in abc123"}`); w.Code != http.StatusOK {
		t.Fatalf("corrected resubmission = %d (%s), want 200", w.Code, w.Body)
	}
	if w := do(t, h, http.MethodPost, "/thread-reply", `{"target_id":"T1","target_kind":"thread","disposition":"declined","body":"out of scope"}`); w.Code != http.StatusOK {
		t.Fatalf("later disposition = %d (%s), want 200", w.Code, w.Body)
	}
	got := b.ThreadReplies()
	if len(got) != 1 || got[0].Disposition != signalwire.DispositionDeclined || got[0].Body != "out of scope" {
		t.Errorf("buffered %+v, want the latest declined reply for T1 only", got)
	}
}

func TestHandlerMirrorsThreadReplyUsage(t *testing.T) {
	var log strings.Builder
	h := signalsocket.NewHandler(newAll(t), &log, nil, nil)
	do(t, h, http.MethodPost, "/thread-reply/usage", `{"reason":"-target is required"}`)
	ops := mirroredOps(t, log.String())
	if len(ops) != 1 || ops[0].Kind != "thread-reply" {
		t.Fatalf("mirrored %+v, want one op of kind thread-reply", ops)
	}
}
