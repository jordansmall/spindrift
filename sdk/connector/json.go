package connector

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// SendJSON sends req with in JSON-encoded as its body and decodes a 2xx answer
// into out. A failed send and an empty or cut-off 2xx answer are Transient, a
// non-2xx status has ClassForStatus's class, and a malformed answer is
// Permanent. The Response is returned beside the error when an answer arrived.
func SendJSON(req Request, in, out any) (Response, error) {
	headers := make(map[string]string, len(req.Headers)+2)
	for k, v := range req.Headers {
		headers[k] = v
	}
	setDefault := func(name, value string) {
		for k := range headers {
			if strings.EqualFold(k, name) {
				return
			}
		}
		headers[name] = value
	}
	setDefault("Accept", "application/json")
	if in != nil {
		body, err := json.Marshal(in)
		if err != nil {
			return Response{}, Errorf(Permanent, "%s %s: encode: %w", req.Method, req.URL, err)
		}
		req.Body = string(body)
		setDefault("Content-Type", "application/json")
	}
	req.Headers = headers

	resp, err := HTTPRequest(req)
	if err != nil {
		return Response{}, Errorf(Transient, "%s %s: %w", req.Method, req.URL, err)
	}
	if resp.Status < 200 || resp.Status > 299 {
		return resp, Errorf(ClassForStatus(resp.Status), "%s %s: status %d", req.Method, req.URL, resp.Status)
	}
	if out != nil {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			class := Permanent
			// Unmarshal reports an empty or cut-off body as the same SyntaxError as a
			// malformed one; only a Decoder tells the two apart.
			probeErr := json.NewDecoder(bytes.NewReader(resp.Body)).Decode(new(json.RawMessage))
			if errors.Is(probeErr, io.EOF) || errors.Is(probeErr, io.ErrUnexpectedEOF) {
				class = Transient
			}
			return resp, Errorf(class, "%s %s: decode: %w", req.Method, req.URL, err)
		}
	}
	return resp, nil
}
