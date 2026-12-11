package main

import (
	"encoding/json"
	"testing"
)

func TestHeartbeatToolPhase(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"read", `{"path":"main.go"}`, "explore"},
		{"edit", `{"path":"main.go"}`, "edit"},
		{"write", `{"path":"main.go"}`, "edit"},
		{"ls", `{"path":"."}`, "search"},
		{"grep", `{"pattern":"foo"}`, "search"},
		{"find", `{"pattern":"*.go"}`, "search"},
		{"bash", `{"command":"go test ./..."}`, "test"},
		{"bash", `{"command":"git commit -m x"}`, "commit"},
		{"subagent", `{}`, "explore"},
		{"subagent", `{"agent":"scout"}`, "plan"},
		{"subagent", `{"agent":"reviewer"}`, "review"},
	}
	for _, tc := range cases {
		if got := heartbeatTools.Phase(tc.name, json.RawMessage(tc.input)); got != tc.want {
			t.Errorf("Phase(%q, %s) = %q, want %q", tc.name, tc.input, got, tc.want)
		}
	}
}

func TestHeartbeatToolKind(t *testing.T) {
	cases := map[string]string{
		"read":     "read",
		"edit":     "edit",
		"write":    "edit",
		"ls":       "grep",
		"grep":     "grep",
		"find":     "grep",
		"bash":     "bash",
		"subagent": "subagent",
		"Custom":   "custom",
	}
	for tool, want := range cases {
		if got := heartbeatTools.Kind(tool); got != want {
			t.Errorf("Kind(%q) = %q, want %q", tool, got, want)
		}
	}
}

func TestModelFamily(t *testing.T) {
	cases := []struct{ id, want string }{
		{"wadsworth/glm-5.3-flash", "glm-5.3-flash"},
		{"a/b/c-1", "c-1"},
		{"glm-5.3-flash", "glm-5.3-flash"},
		{"", ""},
		{"wadsworth/", "wadsworth/"},
	}
	for _, tc := range cases {
		label, rank := ModelFamily(tc.id)
		if label != tc.want || rank != 0 {
			t.Errorf("ModelFamily(%q) = (%q, %d), want (%q, 0)", tc.id, label, rank, tc.want)
		}
	}
}
