// Package usage holds Driver-agnostic usage-report types and formatting,
// plus BudgetExceeded, the shared fix-pass budget rule.
// Each Driver parses a Box log into a Report behind its ExtractUsageAfter
// method (ADR 0009); this package never reads a log itself.
package usage

import (
	"fmt"
	"strings"
)

// FormatDuration renders a millisecond count as "Xh Ym Zs", "Xm Ys", or "Xs".
func FormatDuration(ms int64) string {
	s := ms / 1000
	h := s / 3600
	m := (s % 3600) / 60
	sec := s % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm %ds", h, m, sec)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, sec)
	}
	return fmt.Sprintf("%ds", sec)
}

// Usage holds the aggregate statistics from a result event.
type Usage struct {
	InputTokens              int     `json:"input_tokens"`
	OutputTokens             int     `json:"output_tokens"`
	CacheReadInputTokens     int     `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int     `json:"cache_creation_input_tokens"`
	TotalCostUSD             float64 `json:"total_cost_usd"`
	DurationMs               int64   `json:"duration_ms"`
	DurationApiMs            int64   `json:"duration_api_ms"`
	NumTurns                 int     `json:"num_turns"`
}

// TotalTokens sums Usage's four billable token categories. Budget-cap
// comparisons share this sum rather than repeat the addition (issue #2694).
func (u Usage) TotalTokens() int {
	return u.InputTokens + u.OutputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
}

// Add returns the field-wise sum of u and o. Callers that need a different
// rule for a field, such as a wall-clock span for DurationMs, override it after.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:              u.InputTokens + o.InputTokens,
		OutputTokens:             u.OutputTokens + o.OutputTokens,
		CacheReadInputTokens:     u.CacheReadInputTokens + o.CacheReadInputTokens,
		CacheCreationInputTokens: u.CacheCreationInputTokens + o.CacheCreationInputTokens,
		TotalCostUSD:             u.TotalCostUSD + o.TotalCostUSD,
		DurationMs:               u.DurationMs + o.DurationMs,
		DurationApiMs:            u.DurationApiMs + o.DurationApiMs,
		NumTurns:                 u.NumTurns + o.NumTurns,
	}
}

// UnknownModel is the Model value for a log that carried no model field.
const UnknownModel = "unknown"

// ModelUsage holds token usage aggregated across every turn and subagent for
// one model. Tokens only, never dollars: the API's counts are exact, whereas
// a cost figure needs pricing spindrift does not own (issue #2085).
type ModelUsage struct {
	Model                string // exact model id, e.g. "claude-opus-4-8"; UnknownModel if the log carried none
	UncachedInputTokens  int
	OutputTokens         int
	CacheReadInputTokens int
	CacheWrite5mTokens   int // cache_creation.ephemeral_5m_input_tokens, summed
	CacheWrite1hTokens   int // cache_creation.ephemeral_1h_input_tokens, summed
	// OutputUnavailable is true when the Driver's session summary attributes
	// no output to this model (or not every result in the log carries
	// per-model figures): OutputTokens is then 0 and must not be shown as a
	// real figure. omitempty keeps other Drivers' serialized rows unchanged.
	OutputUnavailable bool `json:",omitempty"`
}

// MarkOutputUnavailable flags the row's output as unknown, zeroing
// OutputTokens so the two fields cannot disagree.
func (m *ModelUsage) MarkOutputUnavailable() {
	m.OutputUnavailable = true
	m.OutputTokens = 0
}

// MainLoopAgent is the Agent label SummedByAgent uses for messages with no
// parent_tool_use_id. It is deliberately not driverkit.ImplementorRole: a
// review pass's main loop is the reviewer, so only a role-neutral label is
// accurate here. The orchestrator's spindrift_op carries the pass's role.
const MainLoopAgent = "main"

// SubagentsAgent is the synthetic SummedByAgent row holding subagent output
// the session summary reports but cannot attribute to a role: modelUsage is
// keyed by model, not agent. The parens keep it from colliding with a
// subagent_type.
const SubagentsAgent = "(subagents)"

// AgentUsage holds token usage aggregated across every turn for one agent,
// either the main loop (MainLoopAgent) or one spawned subagent keyed by its
// subagent_type.
type AgentUsage struct {
	Agent               string // MainLoopAgent, or a subagent_type (e.g. "scout"); driverkit.DefaultRole ("subagent") when a Task carried none
	APICalls            int    // count of distinct (deduplicated) messages attributed to this agent
	UncachedInputTokens int
	// OutputTokens breaks its sibling fields' per-message-sum rule under
	// session totals: the per-message figure is a placeholder, so the main
	// row takes the result events' main-loop output and the (subagents) row
	// the rest of the session's.
	OutputTokens             int
	CacheReadInputTokens     int
	CacheCreationInputTokens int
}

// Add returns the field-wise sum of a and o's counters, keeping a's Agent.
func (a AgentUsage) Add(o AgentUsage) AgentUsage {
	a.APICalls += o.APICalls
	a.UncachedInputTokens += o.UncachedInputTokens
	a.OutputTokens += o.OutputTokens
	a.CacheReadInputTokens += o.CacheReadInputTokens
	a.CacheCreationInputTokens += o.CacheCreationInputTokens
	return a
}

// TotalTokens sums AgentUsage's four billable token fields, excluding
// APICalls, which counts calls rather than tokens.
func (a AgentUsage) TotalTokens() int {
	return a.UncachedInputTokens + a.OutputTokens + a.CacheReadInputTokens + a.CacheCreationInputTokens
}

// Report combines a Box run's aggregate usage totals with its per-model and
// per-agent breakdowns. Found is false when the log is missing or has no
// result event, and Totals is then zero-valued. Totals sums whole sessions
// while the Summed breakdowns sum per call, deduplicated by message id, so
// they deliberately do not reconcile. Under session totals, though, their
// OutputTokens come from the result events' summary, because the per-call
// output is a placeholder (issue #6269); ModelUsage.OutputUnavailable marks a
// model row with no such figure.
type Report struct {
	Totals        Usage
	Found         bool
	SummedByModel []ModelUsage
	SummedByAgent []AgentUsage

	// EarliestEventMs and LatestEventMs bound the log's top-level event
	// timestamps (unix ms), so a caller can span several logs' wall time.
	EarliestEventMs, LatestEventMs int64
	// HasEventSpan is false when the log carried no usable event timestamp;
	// the span fields are then zero.
	HasEventSpan bool
}

// BudgetExceeded reports whether tokens or usd has reached either cap, naming
// the cap or caps that tripped. A zero cap means no cap on that dimension
// (issue #2001). Settle's fix-pass loop and the pass machine share this rule
// (issue #6617).
func BudgetExceeded(tokens int, usd float64, capTokens int, capUSD float64) (bool, string) {
	var reasons []string
	if capTokens > 0 && tokens >= capTokens {
		reasons = append(reasons, fmt.Sprintf("%d tokens >= cap %d", tokens, capTokens))
	}
	if capUSD > 0 && usd >= capUSD {
		reasons = append(reasons, fmt.Sprintf("$%.4f >= cap $%.4f", usd, capUSD))
	}
	if len(reasons) == 0 {
		return false, ""
	}
	return true, strings.Join(reasons, "; ")
}
