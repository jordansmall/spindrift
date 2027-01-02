package driverkit

// RenderOptions controls role attribution for a Driver's heartbeat-writer and
// transcript-render output. One options value serves both, so an implementor
// ignoring a field skips it by name, not by a positional argument.
type RenderOptions struct {
	// TopLevelRole is the role attributed to top-level (empty
	// parent_tool_use_id) messages; empty means the implementor's own
	// default.
	TopLevelRole string

	// OnModel is called with the exact model id and the role whenever the
	// (role, model) pair behind the streamed messages changes; nil means no
	// one listens.
	OnModel func(model, role string)
}
