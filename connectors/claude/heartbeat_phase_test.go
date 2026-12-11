package main

import (
	"encoding/json"
	"testing"
)

func TestToolToPhase(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"Read", `{"file_path":"main.go"}`, "explore"},
		{"Grep", `{"pattern":"foo"}`, "search"},
		{"Glob", `{"pattern":"*.go"}`, "search"},
		{"WebSearch", `{"query":"go test"}`, "search"},
		{"WebFetch", `{"url":"https://example.com"}`, "search"},
		{"Agent", `{}`, "explore"},
		{"Task", `{"subagent_type":"reviewer"}`, "review"},
		{"Agent", `{"subagent_type":"reviewer"}`, "review"},
		// The code-review skill's two-axis fan-out (issue #3447) is review
		// work, not exploration -- phase telemetry must file it alongside
		// the reviewer that spawned it.
		{"Task", `{"subagent_type":"review-axis"}`, "review"},
		{"Agent", `{"subagent_type":"review-axis"}`, "review"},
		{"Task", `{"subagent_type":"scout"}`, "plan"},
		{"Task", `{"subagent_type":"Plan"}`, "plan"},
		{"Agent", `{"subagent_type":"scout"}`, "plan"},
		{"Edit", `{"file_path":"main.go"}`, "edit"},
		{"Write", `{"file_path":"main.go"}`, "edit"},
		{"NotebookEdit", `{}`, "edit"},
		{"Bash", `{"command":"go test ./..."}`, "test"},
	}
	for _, tc := range cases {
		got := heartbeatTools.Phase(tc.name, json.RawMessage(tc.input))
		if got != tc.want {
			t.Errorf("heartbeatTools.Phase(%q, %s) = %q, want %q", tc.name, tc.input, got, tc.want)
		}
	}
}

// Task/Agent Kind drives recordSpawns role attribution, so spawn detection must
// survive any change to the table (issue #2078).
func TestToolKind(t *testing.T) {
	cases := map[string]string{
		"Read":         "read",
		"Edit":         "edit",
		"Write":        "edit",
		"NotebookEdit": "edit",
		"Grep":         "grep",
		"Glob":         "grep",
		"WebSearch":    "search",
		"WebFetch":     "search",
		"Bash":         "bash",
		"Task":         "subagent",
		"Agent":        "subagent",
		"MultiEdit":    "multiedit",
	}
	for tool, want := range cases {
		if got := heartbeatTools.Kind(tool); got != want {
			t.Errorf("heartbeatTools.Kind(%q) = %q, want %q", tool, got, want)
		}
	}
	for tool, want := range map[string]bool{"Task": true, "Agent": true, "Bash": false} {
		if got := isSubagentSpawnTool(tool); got != want {
			t.Errorf("isSubagentSpawnTool(%q) = %v, want %v", tool, got, want)
		}
	}
}
