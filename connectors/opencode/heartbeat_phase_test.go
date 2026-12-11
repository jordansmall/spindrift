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
		{"read", `{"filePath":"main.go"}`, "explore"},
		{"grep", `{"pattern":"foo"}`, "search"},
		{"glob", `{"pattern":"*.go"}`, "search"},
		{"webfetch", `{"url":"https://example.com"}`, "search"},
		{"websearch", `{"query":"go test"}`, "search"},
		{"edit", `{"filePath":"main.go"}`, "edit"},
		{"write", `{"filePath":"main.go"}`, "edit"},
		{"patch", `{}`, "edit"},
		{"multiedit", `{}`, "edit"},
		{"bash", `{"command":"go test ./..."}`, "test"},
		{"bash", `{"command":"git commit -m x"}`, "commit"},
		{"bash", `{"command":"git status"}`, "git"},
		{"task", `{}`, "explore"},
		{"task", `{"subagent_type":"reviewer"}`, "review"},
		{"task", `{"subagent_type":"scout"}`, "plan"},
		{"todowrite", `{}`, "explore"},
	}
	for _, tc := range cases {
		got := heartbeatTools.Phase(tc.name, json.RawMessage(tc.input))
		if got != tc.want {
			t.Errorf("heartbeatTools.Phase(%q, %s) = %q, want %q", tc.name, tc.input, got, tc.want)
		}
	}
}

func TestToolKind(t *testing.T) {
	cases := map[string]string{
		"read":            "read",
		"edit":            "edit",
		"write":           "edit",
		"patch":           "edit",
		"multiedit":       "edit",
		"grep":            "grep",
		"glob":            "grep",
		"webfetch":        "search",
		"websearch":       "search",
		"bash":            "bash",
		subagentSpawnTool: "subagent",
		"todowrite":       "todowrite",
	}
	for tool, want := range cases {
		if got := heartbeatTools.Kind(tool); got != want {
			t.Errorf("heartbeatTools.Kind(%q) = %q, want %q", tool, got, want)
		}
	}
}

func TestModelFamily(t *testing.T) {
	cases := []struct{ id, want string }{
		{"anthropic/claude-sonnet-4-5", "claude-sonnet-4-5"},
		{"openrouter/anthropic/claude-opus-4", "claude-opus-4"},
		{"gpt-5", "gpt-5"},
		{"unknown", "unknown"},
		{"anthropic/", "anthropic/"},
	}
	for _, tc := range cases {
		label, rank := ModelFamily(tc.id)
		if label != tc.want {
			t.Errorf("ModelFamily(%q) label = %q, want %q", tc.id, label, tc.want)
		}
		if rank != 0 {
			t.Errorf("ModelFamily(%q) rank = %d, want constant 0", tc.id, rank)
		}
	}
}
