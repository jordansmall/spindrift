// Package driverkit holds the vocabulary shared across the Driver seam (ADR
// 0009, 0065, 0066). Each Driver supplies a Decoder that turns one raw
// Pass-log line into canonical Events (Event, Kind; see event.go), and the
// readers are written once here over those events, so a reader never learns a
// CLI's grammar: Classify (transient classification), the heartbeat writer,
// usage (Driver.ExtractUsageAfter and its per-model and per-agent breakdowns),
// RenderTranscript, the result text (Driver.ResultText), and ReadPasses
// (Dispatch Record ingestion). The low-level helpers they share live here
// too, so no Driver strategy mirrors its own copy.
//
// It is the shared leaf under the Driver seam's host-side half: every Driver
// Strategy, the parent driver package, and the orchestrator import it, and it
// imports nothing from the driver package. Alongside the vocabulary it owns the
// role constants, the Strategy type, and its conformance kit (package
// conformance, ADR 0066).
package driverkit

import "time"

// Class describes whether a non-zero agent exit is retryable or not.
type Class string

const (
	// Transient exits are retryable infrastructure failures. The agent never got
	// a fair chance: rate limit, API overload, network blip.
	Transient Class = "transient"
	// Terminal exits are genuine task failures. The agent ran but produced no
	// valid result, or hit an unrecoverable error.
	Terminal Class = "terminal"
)

// Reason identifies the specific cause of a classified exit.
type Reason string

const (
	RateLimit       Reason = "rateLimit"       // API rate limit
	Overloaded      Reason = "overloaded"      // API overload / capacity error
	Network         Reason = "network"         // transient network failure
	TaskFailed      Reason = "taskFailed"      // agent ran but produced no valid result
	UnsupportedFlag Reason = "unsupportedFlag" // driver rejected a CLI option we passed (version skew)
)

// AllReasons enumerates every Reason this package declares, in declaration
// order, so a test can fail on a Reason without an alias in the driver
// package's classification.go (issue #2269).
var AllReasons = []Reason{RateLimit, Overloaded, Network, TaskFailed, UnsupportedFlag}

// Classification is the result of a Driver's ClassifyTransient. Every Driver
// strategy translates its own tool's error taxonomy into these values at its
// own boundary (ADR 0009).
type Classification struct {
	Class   Class
	Reason  Reason
	ResetAt *time.Time // non-nil only for RateLimit with a known reset time
}
