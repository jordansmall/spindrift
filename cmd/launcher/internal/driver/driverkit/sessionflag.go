package driverkit

// nix/regen.nix copies this file whole into sdk/driver/sessionflag_gen.go:
// keep it self-contained and standard-library only.

// SessionFlag is the CLI flag that pins or resumes a session and its value.
// Both are absent when the mode renders nothing, and Value is absent for a
// bare flag. The two reach the CLI as separate argv words: nothing splits a
// value on whitespace. Core refuses an answer the Driver's row does not allow.
type SessionFlag struct {
	Flag  string `json:"flag,omitempty"`
	Value string `json:"value,omitempty"`
}
