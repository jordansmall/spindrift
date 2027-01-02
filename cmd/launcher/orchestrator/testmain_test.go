package main

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points TMPDIR at a private directory for the whole package run.
// Production leaves its seeded-prompt and round-log temp files behind because
// the Box is ephemeral; under test that would litter the host's TMPDIR.
func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "orchestrator-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "TestMain: os.MkdirTemp: %v\n", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Setenv("TMPDIR", dir); err != nil {
		fmt.Fprintf(os.Stderr, "TestMain: os.Setenv(TMPDIR): %v\n", err)
		return 1
	}
	return m.Run()
}
