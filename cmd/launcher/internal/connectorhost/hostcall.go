package connectorhost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// hostCalls is the Launcher-side half of a network Connector's Host calls. An
// engine only moves bytes across it; Route matching, credentials, audit and the
// response cap stay behind it.
type hostCalls interface {
	// httpRequest serves one http_request. A nil err is the guest's answer, with
	// status 0 and a fixed reason in body for a request that did not complete; a
	// non-nil err is fatal and already audited.
	httpRequest(ctx context.Context, raw []byte, bufCap int) (status int, body []byte, header http.Header, err error)
	// refuse audits a Host call the engine refused before serving it (a pointer
	// outside memory, an oversized argument) and returns the fatal error.
	refuse(call, why string) error
}

// networkCalls serves a Network's Host calls. failed records that a fatal
// failure was audited here, so Call does not audit it twice. sendErr is the full
// error of a last http_request that failed to send; the guest sees only the
// fixed reason.
type networkCalls struct {
	n       *Network
	failed  bool
	sendErr error
	limit   rateLimitSignal
}

var _ hostCalls = (*networkCalls)(nil)

func (h *networkCalls) httpRequest(ctx context.Context, raw []byte, bufCap int) (int, []byte, http.Header, error) {
	h.sendErr = nil
	h.limit = rateLimitSignal{}
	if len(raw) > maxRequest {
		return 0, nil, nil, h.refuse(hostRequest, fmt.Sprintf("request of %d bytes, cap %d", len(raw), maxRequest))
	}
	res, err := h.n.do(ctx, raw, min(bufCap, maxHTTPResponse))
	switch {
	case errors.Is(err, ErrHTTPSend):
		// A fixed reason for the guest: err carries the request URL and whatever
		// Authorize said. The detail stays host-side: the audit entry and Call's
		// returned error.
		h.sendErr = err
		return 0, []byte(ErrHTTPSend.Error()), nil, nil
	case err != nil:
		h.failed = true
		return 0, nil, nil, err
	}
	// Set-Cookie is withheld defensively: nothing a Connector needs rides in
	// one, and a session cookie is the header least meant for a sandboxed guest.
	res.header.Del("Set-Cookie")
	h.limit = res.limit
	return res.status, res.body, res.header, nil
}

func (h *networkCalls) refuse(call, why string) error {
	err := fmt.Errorf("%w: connector %q: %s.%s: %q", ErrMalformedOutput, h.n.Name, hostModule, call, why)
	// No request completed, so this is the call's one audit entry.
	h.n.recordFailure(DecisionRefused, err)
	h.failed = true
	// Engines refuse a bad http_request without entering httpRequest, so the
	// clear there may not have run; a refused header lookup is no request.
	if call == hostRequest {
		h.sendErr = nil
		h.limit = rateLimitSignal{}
	}
	return err
}
