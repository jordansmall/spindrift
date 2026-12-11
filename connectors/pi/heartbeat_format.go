package main

import (
	"strings"

	"spindrift.dev/sdk/driver"
)

// ModelFamily drops the provider prefix pi's decoder composes
// ("wadsworth/glm-5.3-flash" becomes "glm-5.3-flash"). The rank is constant so
// the per-model usage table keeps sorting by raw id. An id with nothing after
// its last slash keeps the raw id, so a header never goes blank.
func ModelFamily(id string) (label string, rank int) {
	if label = id[strings.LastIndex(id, "/")+1:]; label == "" {
		label = id
	}
	return label, 0
}

// heartbeatTools classifies pi's tools for the heartbeat; any tool not listed
// counts under its lowercased name and reads as "explore".
var heartbeatTools = driver.HeartbeatTools{
	"read":       {Kind: "read"},
	"edit":       {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"write":      {Kind: "edit", Phase: driver.FixedPhase("edit")},
	"ls":         {Kind: "grep", Phase: driver.FixedPhase("search")},
	"grep":       {Kind: "grep", Phase: driver.FixedPhase("search")},
	"find":       {Kind: "grep", Phase: driver.FixedPhase("search")},
	"bash":       {Kind: "bash", Phase: driver.CommandPhase},
	subagentTool: {Kind: "subagent", Phase: driver.SpawnPhase("agent")},
}
