// Command pi is the pi Driver's host half as a Connector (ADR 0073). The
// conformance check replays the testdata corpus through the compiled wasm.
package main

import "spindrift.dev/sdk/driver"

func init() {
	driver.Register(driver.Strategy{
		Name:              "pi",
		NewDecoder:        NewDecoder,
		TransientPatterns: TransientPatterns,
		Totals:            driver.PerCallTotals,
		WriteTool:         WriteTool,
		Heartbeat: driver.Heartbeat{
			Phase:            heartbeatTools.Phase,
			Kind:             heartbeatTools.Kind,
			KindOrder:        []string{"read", "edit", "grep", "bash", "subagent"},
			KindPlurals:      map[string]string{"bash": "bashes"},
			Family:           ModelFamily,
			NarrateReasoning: true,
		},
		DefaultTopLevelRole: driver.ImplementorRole,
		Result:              driver.LastMessage,
		ResolveExit:         ResolveExit,
		ResultEvent:         ResultEvent,
		SessionFlags:        SessionFlags,
		NewStreamFilter:     NewStreamFilter,
	})
}

// A reactor's exports are all it does; main is never called.
func main() {}
