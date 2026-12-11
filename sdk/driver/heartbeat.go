package driver

import (
	"encoding/json"
	"strings"
)

// HeartbeatTool classifies one tool for the heartbeat; a nil Phase reads as
// "explore".
type HeartbeatTool struct {
	Kind  string
	Phase func(input json.RawMessage) string
}

// HeartbeatTools maps a Driver's tool names to their heartbeat classification.
// Its Phase and Kind methods plug into Heartbeat.
type HeartbeatTools map[string]HeartbeatTool

// Kind returns the tool's heartbeat kind, or its lowercased name when unknown.
func (t HeartbeatTools) Kind(tool string) string {
	if h, ok := t[tool]; ok {
		return h.Kind
	}
	return strings.ToLower(tool)
}

// Phase returns the tool's heartbeat phase, "explore" when unknown or
// unclassified.
func (t HeartbeatTools) Phase(tool string, input json.RawMessage) string {
	if h, ok := t[tool]; ok && h.Phase != nil {
		return h.Phase(input)
	}
	return "explore"
}

// FixedPhase classifies every call of a tool as phase.
func FixedPhase(phase string) func(json.RawMessage) string {
	return func(json.RawMessage) string { return phase }
}

// CommandPhase classifies a shell tool by its "command" field.
func CommandPhase(input json.RawMessage) string {
	var m map[string]any
	if len(input) == 0 || json.Unmarshal(input, &m) != nil {
		return "explore"
	}
	cmd, _ := m["command"].(string)
	switch {
	case strings.Contains(cmd, "go test"):
		return "test"
	case strings.Contains(cmd, "git commit"):
		return "commit"
	case strings.Contains(cmd, "git "), strings.Contains(cmd, "gh pr"):
		return "git"
	}
	return "explore"
}

// SpawnPhase classifies a subagent-spawning tool by the agent type in
// typeField.
func SpawnPhase(typeField string) func(json.RawMessage) string {
	return func(input json.RawMessage) string {
		in, _ := Scan(string(input)) // unscannable input reads as no agent type
		switch strings.ToLower(MemberString(in, typeField)) {
		case "reviewer", "review-axis":
			return "review"
		case "scout", "plan":
			return "plan"
		}
		return "explore"
	}
}
