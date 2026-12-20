package cargo_test

import (
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/cargo"
	"spindrift.dev/launcher/internal/ecosystemtest"
)

var corpusDir = filepath.Join("testdata", "corpus")

// TestCorpus replays the cargo Ecosystem corpus through the ecosystemtest kit
// (ADR 0066 decision 4).
func TestCorpus(t *testing.T) {
	ecosystemtest.Run(t, cargo.Strategy, corpusDir, lookup)
}

func lookup(name string) (ecosystem.Strategy, bool) {
	if name == cargo.Strategy.Name {
		return cargo.Strategy, true
	}
	return ecosystem.Strategy{}, false
}
