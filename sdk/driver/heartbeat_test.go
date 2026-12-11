package driver

import (
	"encoding/json"
	"testing"
)

func TestCommandPhase(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"go test", `{"command":"go test ./..."}`, "test"},
		{"go test redirected", `{"command":"go test ./internal/... > /tmp/out 2>&1"}`, "test"},
		{"git commit", `{"command":"git commit -m 'fix: something'"}`, "commit"},
		{"git commit amend", `{"command":"git commit --amend"}`, "commit"},
		{"ls", `{"command":"ls -la"}`, "explore"},
		{"find", `{"command":"find . -name '*.go'"}`, "explore"},
		{"gh issue", `{"command":"gh issue view 1"}`, "explore"},
		{"git push", `{"command":"git push --force-with-lease"}`, "git"},
		{"git rebase", `{"command":"git rebase main"}`, "git"},
		{"git branch", `{"command":"git branch -D old"}`, "git"},
		{"gh pr", `{"command":"gh pr create --title 'fix'"}`, "git"},
		{"missing field", `{}`, "explore"},
		{"non-string field", `{"command":7}`, "explore"},
		{"invalid JSON", `{`, "explore"},
		{"empty input", ``, "explore"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CommandPhase(json.RawMessage(tc.input)); got != tc.want {
				t.Errorf("CommandPhase(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestSpawnPhase(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"reviewer", `{"subagent_type":"reviewer"}`, "review"},
		// The code-review skill's two-axis fan-out (issue #3447) is review
		// work, not exploration -- phase telemetry must file it alongside
		// the reviewer that spawned it.
		{"review-axis", `{"subagent_type":"review-axis"}`, "review"},
		{"scout", `{"subagent_type":"scout"}`, "plan"},
		{"Plan is case-insensitive", `{"subagent_type":"Plan"}`, "plan"},
		{"missing field", `{}`, "explore"},
		{"unknown type", `{"subagent_type":"worker"}`, "explore"},
		{"unscannable input", `{`, "explore"},
	}
	phase := SpawnPhase("subagent_type")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := phase(json.RawMessage(tc.input)); got != tc.want {
				t.Errorf("SpawnPhase(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestHeartbeatTools(t *testing.T) {
	tools := HeartbeatTools{
		"read":  {Kind: "read"},
		"edit":  {Kind: "edit", Phase: FixedPhase("edit")},
		"sh":    {Kind: "bash", Phase: CommandPhase},
		"spawn": {Kind: "subagent", Phase: SpawnPhase("agent")},
	}

	kinds := []struct{ tool, want string }{
		{"read", "read"},
		{"edit", "edit"},
		{"sh", "bash"},
		{"spawn", "subagent"},
		{"WebThing", "webthing"},
	}
	for _, tc := range kinds {
		if got := tools.Kind(tc.tool); got != tc.want {
			t.Errorf("Kind(%q) = %q, want %q", tc.tool, got, tc.want)
		}
	}

	phases := []struct{ name, tool, input, want string }{
		{"nil Phase reads as explore", "read", `{}`, "explore"},
		{"fixed", "edit", `{}`, "edit"},
		{"command dispatches", "sh", `{"command":"go test"}`, "test"},
		{"spawn reads its own field", "spawn", `{"agent":"reviewer"}`, "review"},
		{"unknown tool", "WebThing", `{}`, "explore"},
	}
	for _, tc := range phases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tools.Phase(tc.tool, json.RawMessage(tc.input)); got != tc.want {
				t.Errorf("Phase(%q, %s) = %q, want %q", tc.tool, tc.input, got, tc.want)
			}
		})
	}
}
