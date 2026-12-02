package driverkit

// nix/regen.nix copies this file whole into sdk/driver/streamfilter_gen.go:
// keep it self-contained and standard-library only.

import "io"

// StreamFilter sits between a Driver's stdout and its Pass-log tee. Flush
// writes out anything the filter still holds, and is safe to call repeatedly.
type StreamFilter interface {
	io.Writer
	Flush() error
}
