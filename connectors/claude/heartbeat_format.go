package main

import (
	"strings"

	"spindrift.dev/sdk/driver"
)

// ModelFamily shortens a full model ID to its family label ("claude-opus-…"
// becomes "opus"), returning the id unchanged when no known family matches.
// The rank orders the final per-model table: opus, haiku, sonnet, then the
// rest (including "unknown"). That table stays keyed by exact id, so the rank
// only orders; within a rank, rows sort by raw id. The table lists families in
// match order, not rank order: the first family named in the id wins.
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
