package outcomebackstop

import (
	"encoding/json"
	"os"

	"spindrift.dev/launcher/internal/runstate"
)

// readLastVerdict returns "" on any failure so the backstop still emits. It
// ignores the unmarshal error on purpose: runstate.ReadRunState drops a
// RunState whose sibling field failed to parse, and with it a LastVerdict that
// decoded fine.
func readLastVerdict(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var s runstate.RunState
	_ = json.Unmarshal(data, &s)
	return s.LastVerdict
}
