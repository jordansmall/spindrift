// Package piseam is the seam that runs the locked pi binary against a local
// stub OpenAI-compatible Provider, in integration-tagged test files. pi comes
// from SPINDRIFT_PI_BIN, else the flake's locked nixpkgs, else the tests skip.
// SPINDRIFT_PI_CAPTURE_DIR captures pi's raw event stream for the driver
// corpus; the hook-bridge tests need jq on PATH.
package piseam
