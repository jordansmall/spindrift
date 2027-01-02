package connectorhost

import "context"

// engine runs a Connector's module; the Connector speaks the protocol over it.
// The in-process and out-of-process engines are interchangeable because a
// network Connector's Host-call policy stays in the Launcher behind hostCalls.
// Its methods, except abort, run with the Connector's mu held.
type engine interface {
	// handshake returns connector_handshake's result, checked to be UTF-8 JSON
	// within the output cap, for a call under limitsFor(0).
	handshake(ctx context.Context) ([]byte, error)
	// call sends req through connector_alloc and connector_call under
	// limitsFor(len(req)). A failure wrapping ErrExport leaves the module usable;
	// any other leaves it in an unknown state, and the Connector closes the engine.
	call(ctx context.Context, req []byte) ([]byte, error)
	// abort kills the module so a call in flight fails. It is safe without the
	// Connector's mu and concurrently with a call.
	abort()
	// close releases everything the engine holds; a second close returns nil.
	close(ctx context.Context) error
}
