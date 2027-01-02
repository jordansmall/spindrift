package driverkit

// nix/regen.nix copies this file whole into sdk/driver/sessionflag_gen.go:
// keep it self-contained and standard-library only.

// SessionFlag is the CLI flag that pins or resumes a session and its value;
// Value is absent for a bare flag. The two reach the CLI as separate argv
// words, so nothing splits a value on whitespace.
type SessionFlag struct {
	Flag  string `json:"flag,omitempty"`
	Value string `json:"value,omitempty"`
}
