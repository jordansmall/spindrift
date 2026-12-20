package nuget_test

import (
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/nuget"
	"spindrift.dev/launcher/internal/ecosystemtest"
)

var corpusDir = filepath.Join("testdata", "corpus")

// TestCorpus replays the nuget Ecosystem corpus through the ecosystemtest kit
// (ADR 0066 decision 4).
func TestCorpus(t *testing.T) {
	ecosystemtest.Run(t, nuget.Strategy, corpusDir, lookup)
}

func lookup(name string) (ecosystem.Strategy, bool) {
	if name == nuget.Strategy.Name {
		return nuget.Strategy, true
	}
	return ecosystem.Strategy{}, false
}
