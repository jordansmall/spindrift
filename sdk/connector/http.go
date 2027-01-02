package connector

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrNoHost is returned by HTTPRequest outside a wasip1 build, where there is
// no host to serve the call.
var ErrNoHost = errors.New("connector: no host to serve http_request outside wasip1")

// Response is the answer to a Request that came back from the server.
type Response struct {
	Status int
	Body   []byte
	// Header is what a FakeHost answer serves to ResponseHeader; HTTPRequest
	// never sets it. A repeated header is one value joined with ", ".
	Header map[string]string
}

// respBuf is the one buffer the host writes responses into. The SDK collects
// garbage only between connector_calls, so a fresh buffer per request would
// exhaust the host's memory cap within one call. Body is copied out of it.
var respBuf []byte

// hostCall is the http_request Host call, swapped by tests. It writes the
// answer into resp and returns the host's status<<32 | n.
var hostCall = hostHTTPRequest

// HTTPRequest sends req through the host's http_request Host call. An error
// means the request did not complete; its text is a fixed reason. A request
// the host refuses, or a response over MaxHTTPResponse, does not return: the
// host closes the Connector.
func HTTPRequest(req Request) (Response, error) {
	if len(req.URL) > MaxHTTPURL {
		return Response{}, Errorf(Permanent, "connector: url is %d bytes, over the %d-byte limit", len(req.URL), MaxHTTPURL)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return Response{}, fmt.Errorf("connector: encode request: %w", err)
	}
	if respBuf == nil {
		respBuf = make([]byte, MaxHTTPResponse)
	}
	buf := respBuf
	packed, err := hostCall(raw, buf)
	if err != nil {
		return Response{}, err
	}
	status, n := int(packed>>32), int(uint32(packed))
	if n > len(buf) {
		return Response{}, fmt.Errorf("connector: host reported %d response bytes for a %d byte buffer", n, len(buf))
	}
	if status == 0 {
		return Response{}, errors.New(string(buf[:n]))
	}
	addReclaimBytes(n)
	return Response{Status: status, Body: bytes.Clone(buf[:n])}, nil
}

// headerBufStart is ResponseHeader's first buffer; a longer value costs one
// more host call, which is repeatable because the host holds the response.
const headerBufStart = 1024

// headerCall is the http_response_header Host call, swapped by tests. It writes
// as much of the value as fits into out and returns found<<32 | n, found being
// 1 when the header is present and n the value's full length.
var headerCall = hostResponseHeader

// ResponseHeader returns the named header of the response to the most recent
// HTTPRequest, joining repeated values with ", ". ok is false when the header
// is absent or that request did not complete. Set-Cookie is never served.
func ResponseHeader(name string) (value string, ok bool) {
	buf := make([]byte, headerBufStart)
	for range 2 {
		packed, err := headerCall([]byte(name), buf)
		if err != nil || packed>>32 == 0 {
			return "", false
		}
		n := int(uint32(packed))
		if n <= len(buf) {
			return string(buf[:n]), true
		}
		buf = make([]byte, n)
	}
	return "", false
}
