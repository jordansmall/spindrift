package main

import "encoding/json"

// ResultEvent encodes text as one newline-terminated NDJSON text event: a
// synthetic final result the host appends to the Pass log.
func ResultEvent(text string) ([]byte, error) {
	type part struct {
		Text string `json:"text"`
	}
	b, err := json.Marshal(struct {
		Type string `json:"type"`
		Part part   `json:"part"`
	}{"text", part{text}})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
