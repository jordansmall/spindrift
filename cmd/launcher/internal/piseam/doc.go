// Package piseam runs the locked pi binary (SPINDRIFT_PI_BIN, else the flake's
// locked nixpkgs, else the tests skip) against a local stub OpenAI-compatible
// Provider, in integration-tagged test files. SPINDRIFT_PI_CAPTURE_DIR captures
// pi's raw event stream for the driver corpus; hook-bridge tests need jq.
package piseam
