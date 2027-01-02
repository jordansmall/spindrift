package main

import "encoding/json"

// ResultEvent encodes text as the assistant message_end the host appends to
// the Pass log as a synthetic final result. It carries no timestamp, so it
// stays the last message, and no usage, so it adds no turn.
func ResultEvent(text string) ([]byte, error) {
	type block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	type message struct {
		Role       string  `json:"role"`
		Content    []block `json:"content"`
		StopReason string  `json:"stopReason"`
	}
	b, err := json.Marshal(struct {
		Type    string  `json:"type"`
		Message message `json:"message"`
	}{"message_end", message{"assistant", []block{{"text", text}}, "stop"}})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
