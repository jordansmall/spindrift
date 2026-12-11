package main

import (
	"strings"

	"spindrift.dev/sdk/driver"
)

// ModelFamily drops the provider prefix from an opencode model id
// ("anthropic/claude-sonnet-4-5" becomes "claude-sonnet-4-5"). The rank is
// constant so the per-model usage table keeps sorting by raw id. An id with
// nothing after its last slash keeps the raw id, so a header never goes blank.
func ModelFamily(id string) (label string, rank int) {
	if label = id[strings.LastIndex(id, "/")+1:]; label == "" {
		label = id
	}
	return label, 0
}

// heartbeatTools classifies opencode's tools for the heartbeat; any tool not
// listed counts under its lowercased name and reads as "explore".
var heartbeatTools = driver.HeartbeatTools{
	"read":            {Kind: "read"},
	"edit":            {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"write":           {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"patch":           {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"multiedit":       {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"grep":            {Kind: "grep", Phase: driver.FixedPhase("search")},
	"glob":            {Kind: "grep", Phase: driver.FixedPhase("search")},
	"webfetch":        {Kind: "search", Phase: driver.FixedPhase("search")},
	"websearch":       {Kind: "search", Phase: driver.FixedPhase("search")},
	"bash":            {Kind: "bash", Phase: driver.CommandPhase},
	subagentSpawnTool: {Kind: "subagent", Phase: driver.SpawnPhase("subagent_type")},
}
