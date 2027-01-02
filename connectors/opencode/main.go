// Command opencode is the opencode Driver's host half as a Connector (ADR
// 0073). The decoder attributes no subagent roles, so per-role usage is the
// main loop's alone.
package main

import "spindrift.dev/sdk/driver"

func init() {
	driver.Register(driver.Strategy{
		Name:              "opencode",
		NewDecoder:        newDecoder,
		TransientPatterns: TransientPatterns,
		TerminalPatterns:  TerminalPatterns,
		Totals:            driver.PerCallTotals,
		WriteTool:         WriteTool,
		Result:            driver.LastMessage,
		ResolveExit:       ResolveExit,
		ResultEvent:       ResultEvent,
		SessionFlags:      SessionFlags,
		Heartbeat: driver.Heartbeat{
			Phase:       heartbeatTools.Phase,
			Kind:        heartbeatTools.Kind,
			KindOrder:   []string{"read", "edit", "grep", "search", "bash", "subagent"},
			KindPlurals: map[string]string{"search": "searches", "bash": "bashes"},
			Family:      ModelFamily,
		},
	})
}

// A reactor's exports are all it does; main is never called.
func main() {}
