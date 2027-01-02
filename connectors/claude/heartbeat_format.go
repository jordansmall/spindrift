package main

import (
	"strings"

	"spindrift.dev/sdk/driver"
)

// ModelFamily shortens a full model ID to its family label ("claude-opus-…"
// becomes "opus"). The rank orders the final per-model table; the loop lists
// families in match order instead.
func ModelFamily(id string) (label string, rank int) {
	for _, f := range []struct {
		label string
		rank  int
	}{{"haiku", 1}, {"sonnet", 2}, {"opus", 0}} {
		if strings.Contains(id, f.label) {
			return f.label, f.rank
		}
	}
	return id, 3
}

// heartbeatTools classifies claude's tools for the heartbeat; any tool not
// listed counts under its lowercased name and reads as "explore".
var heartbeatTools = driver.HeartbeatTools{
	"Read":         {Kind: "read"},
	"Edit":         {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"Write":        {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"NotebookEdit": {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"Grep":         {Kind: "grep", Phase: driver.FixedPhase("search")},
	"Glob":         {Kind: "grep", Phase: driver.FixedPhase("search")},
	"WebSearch":    {Kind: "search", Phase: driver.FixedPhase("search")},
	"WebFetch":     {Kind: "search", Phase: driver.FixedPhase("search")},
	"Bash":         {Kind: "bash", Phase: driver.CommandPhase},
	taskTool:       {Kind: "subagent", Phase: driver.SpawnPhase("subagent_type")},
	agentTool:      {Kind: "subagent", Phase: driver.SpawnPhase("subagent_type")},
}
