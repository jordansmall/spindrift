package connector

import (
	"bytes"
	"encoding/json"
)

// notEnabledAnswers names the methods whose not-enabled error is a real
// answer, not a failure: a forge may have no security alerts.
var notEnabledAnswers = map[string]bool{"forge.securityAlerts": true}

// Sample is one method's call in a CheckDeclared run: the Params the request
// carries and the Answer the fake host gives each HTTP request the handler
// makes. Answer may be nil for a method that makes none.
type Sample struct {
	Params any
	Answer func(Request) (Response, error)
}

// CheckDeclared calls every method each registered capability serves through
// the fake host and fails t unless each gives a non-null result, or a
// not-enabled error where notEnabledAnswers allows one. samples must cover
// every such method but the optional ones.
func (h *FakeHost) CheckDeclared(t TB, samples map[string]Sample) {
	t.Helper()
	for _, c := range capabilities {
		methods, ok := capabilityMethods[c]
		if !ok {
			t.Fatalf("connector declares capability %q, which the tracker and forge protocol does not define", c)
		}
		for _, m := range methods {
			h.checkMethod(t, c, m, samples)
		}
	}
}

func (h *FakeHost) checkMethod(t TB, capability, method string, samples map[string]Sample) {
	t.Helper()
	_, plain := handlers[method]
	if _, raw := rawHandlers[method]; !plain && !raw {
		t.Fatalf("connector declares capability %q but does not serve %q", capability, method)
	}
	s, ok := samples[method]
	if !ok {
		t.Fatalf("no sample for %q, which capability %q requires; add one to CheckDeclared", method, capability)
	}
	answer := s.Answer
	if answer == nil {
		answer = func(req Request) (Response, error) {
			t.Fatalf("%q made %s %s but its sample has no Answer", method, req.Method, req.URL)
			return Response{}, nil
		}
	}
	h.Serve(t, answer)

	req := struct {
		Method string `json:"method"`
		Params any    `json:"params,omitempty"`
	}{method, s.Params}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("sample params for %q do not encode: %v", method, err)
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *string         `json:"error"`
		Class  Class           `json:"class"`
	}
	if err := json.Unmarshal(call(raw), &resp); err != nil {
		t.Fatalf("%q answered something that is not a JSON object: %v", method, err)
	}
	if resp.Error != nil {
		if resp.Class == NotEnabled && notEnabledAnswers[method] {
			return
		}
		t.Fatalf("capability %q: %q answered an error (%s): %s", capability, method, resp.Class, *resp.Error)
	}
	if len(resp.Result) == 0 || bytes.Equal(resp.Result, []byte("null")) {
		t.Fatalf("capability %q: %q answered no result", capability, method)
	}
}
