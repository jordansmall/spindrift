package main

import (
	"encoding/json"
	"testing"

	"spindrift.dev/sdk/event"
)

// A subagent's thinking decodes like its text: attributed to the child and
// keyed by its message, so the heartbeat narrates it with the message's role.
func TestDecodeAssistant_ChildThinkingIsKeptAttributed(t *testing.T) {
	m := message{
		Content:   json.RawMessage(`[{"type":"thinking","thinking":"Checking the config."},{"type":"toolCall","id":"c1","name":"read","arguments":{"path":"a.go"}}]`),
		Model:     "m",
		Timestamp: 7,
	}
	evs := decodeAssistant(m, scope{role: "scout", idPrefix: "p/"})
	var got *event.Event
	for i, ev := range evs {
		if ev.Kind == event.KindReasoning {
			got = &evs[i]
		}
	}
	if got == nil {
		t.Fatalf("no KindReasoning in %+v", evs)
	}
	if !got.InSubagent || got.Role != "scout" || got.Text != "Checking the config." || got.MessageID != evs[0].MessageID {
		t.Errorf("child reasoning = %+v, want InSubagent scout in the message's id %q", *got, evs[0].MessageID)
	}
}
