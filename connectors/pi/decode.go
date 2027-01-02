package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"spindrift.dev/sdk/driver"
	"spindrift.dev/sdk/event"
)

// WriteTool is the pi CLI's file-write tool name.
const WriteTool = "write"

// NewDecoder returns a pi decoder with fresh state for one scan.
func NewDecoder(_ time.Time) driver.Decoder {
	d := &decoder{seen: map[seenKey]int{}}
	return d.decode
}

// decoder counts the child messages already emitted per subagent result: the
// extension's tool_execution_updates repeat them cumulatively.
type decoder struct{ seen map[seenKey]int }

type seenKey struct {
	call   string
	result int
}

// decode turns one line of a pi `--print --mode json` Pass log into canonical
// events. pi repeats an assistant message, and its usage, on message_update,
// turn_end and agent_end, so only its message_end is read.
func (d *decoder) decode(line string) []event.Event {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	var l logLine
	if json.Unmarshal([]byte(line), &l) != nil {
		return []event.Event{{Kind: event.KindUnparsed, Text: line}}
	}
	// The retry events only repeat the failed message_end's errorMessage. A
	// subagent update is read, not just its end, to keep the usage of a run
	// killed mid-subagent.
	switch l.Type {
	case "message_end":
		if l.Message.Role == "assistant" {
			return decodeAssistant(l.Message, scope{})
		}
	case "tool_execution_update":
		if l.ToolName == subagentTool {
			children, _ := d.decodeSubagent(l.ToolCallID, l.PartialResult, false)
			return children
		}
	case "tool_execution_end":
		ev := event.Event{
			Kind:       event.KindToolResult,
			ToolID:     l.ToolCallID,
			ToolName:   l.ToolName,
			ToolOutput: resultText(l.Result),
			IsError:    l.IsError,
		}
		if l.ToolName == subagentTool {
			children, agents := d.decodeSubagent(l.ToolCallID, l.Result, true)
			ev.Subagent = agents
			return append(children, ev)
		}
		return []event.Event{ev}
	}
	return nil
}

// subagentTool is the tool name of pi's official subagent extension.
const subagentTool = "subagent"

// subagentResult is the part of a subagent result decodeSubagent reads. The
// per-child usage summed beside the messages repeats what they already carry,
// so reading it too would count the cost twice.
type subagentResult struct {
	Details subagentDetails `json:"details"`
}

type subagentDetails struct {
	Results []childResult `json:"results"`
}

type childResult struct {
	Agent    string    `json:"agent"`
	Messages []message `json:"messages"`
}

// decodeSubagent returns the child events of a subagent result not yet
// emitted, skipping by count the prefix a cumulative update repeats. The final
// result forgets the counts, so a reused toolCallId starts from zero.
func (d *decoder) decodeSubagent(toolCallID string, raw json.RawMessage, final bool) (children []event.Event, agents string) {
	var res subagentResult
	if json.Unmarshal(raw, &res) != nil {
		return nil, ""
	}
	agents = eachChild(res.Details.Results, func(i int, r childResult) {
		key := seenKey{toolCallID, i}
		children = append(children, childEvents(r, i, "", min(d.seen[key], len(r.Messages)))...)
		if final {
			delete(d.seen, key)
		} else {
			d.seen[key] = max(d.seen[key], len(r.Messages))
		}
	})
	return children, agents
}

// eachChild calls emit for each named result and returns the agents joined.
func eachChild(results []childResult, emit func(i int, r childResult)) string {
	var names []string
	for i, r := range results {
		if r.Agent == "" {
			continue
		}
		names = append(names, r.Agent)
		emit(i, r)
	}
	return strings.Join(names, ",")
}

// childEvents decodes result i's messages from index from on. i and
// parentPrefix keep the message ids of parallel children and grandchildren
// apart when their timestamps collide. A grandchild's usage reaches the log
// only with its parent's toolResult, so a kill before that loses it.
func childEvents(r childResult, i int, parentPrefix string, from int) []event.Event {
	prefix := parentPrefix + r.Agent + ":" + strconv.Itoa(i) + ":"
	var events []event.Event
	for _, m := range r.Messages[from:] {
		switch m.Role {
		case "assistant":
			events = append(events, decodeAssistant(m, scope{role: r.Agent, idPrefix: prefix})...)
		case "toolResult":
			ev := event.Event{
				Kind:       event.KindToolResult,
				Role:       r.Agent,
				InSubagent: true,
				ToolID:     m.ToolCallID,
				ToolName:   m.ToolName,
				ToolOutput: contentText(m.Content, driver.CompactJSON(m.Content)),
				IsError:    m.IsError,
			}
			if m.ToolName == subagentTool {
				var nested subagentDetails
				if json.Unmarshal(m.Details, &nested) == nil {
					ev.Subagent = eachChild(nested.Results, func(j int, g childResult) {
						events = append(events, childEvents(g, j, prefix, 0)...)
					})
				}
			}
			events = append(events, ev)
		}
	}
	return events
}

// logLine is one Pass-log line.
type logLine struct {
	Type       string  `json:"type"`
	Message    message `json:"message"`
	ToolCallID string  `json:"toolCallId"`
	ToolName   string  `json:"toolName"`
	// Result is raw so a malformed one costs only itself rather than the line.
	Result json.RawMessage `json:"result"`
	// PartialResult is a tool_execution_update's counterpart of Result.
	PartialResult json.RawMessage `json:"partialResult"`
	IsError       bool            `json:"isError"`
}

type message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	Provider   string          `json:"provider"`
	Model      string          `json:"model"`
	Usage      *usage          `json:"usage"`
	StopReason string          `json:"stopReason"`
	// Raw for the same reason as logLine.Result.
	ErrorMessage  json.RawMessage `json:"errorMessage"`
	Timestamp     int64           `json:"timestamp"`
	DurationMs    float64         `json:"durationMs"`
	ThinkingLevel string          `json:"thinkingLevel"`
	// A toolResult message's fields, which only a subagent's children carry.
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
	IsError    bool   `json:"isError"`
	// Raw so a malformed one costs only its nested results.
	Details json.RawMessage `json:"details"`
}

// scope attributes a decoded assistant message; the zero value is the main
// loop.
type scope struct {
	role     string
	idPrefix string
}

type usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	Cost       struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

// block is one assistant content block.
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// decodeAssistant maps one assistant message_end to its events. A failed turn
// emits no start, so it recovers nothing. The message id is the timestamp:
// pi's responseId is absent on a failed turn, so it cannot key the usage dedup.
func decodeAssistant(m message, sc scope) []event.Event {
	var blocks []block
	if len(m.Content) > 0 && json.Unmarshal(m.Content, &blocks) != nil {
		return nil
	}
	ts := m.Timestamp
	id := ""
	if ts != 0 {
		id = sc.idPrefix + strconv.FormatInt(ts, 10)
	}
	model := observedModel(m)
	var events []event.Event
	if ts != 0 && m.StopReason != "error" {
		events = append(events, event.Event{Kind: event.KindStart, Timestamp: ts, MessageID: id})
	}
	if model != "" {
		events = append(events, event.Event{Kind: event.KindModel, Timestamp: ts, MessageID: id, Model: model, Effort: m.ThinkingLevel})
	}
	for _, b := range blocks {
		switch b.Type {
		case "thinking":
			events = append(events, event.Event{Kind: event.KindReasoning, Timestamp: ts, MessageID: id, Text: b.Thinking})
		case "text":
			events = append(events, event.Event{Kind: event.KindText, Timestamp: ts, MessageID: id, Text: b.Text})
		case "toolCall":
			events = append(events, event.Event{
				Kind:       event.KindToolCall,
				Timestamp:  ts,
				MessageID:  id,
				ToolID:     b.ID,
				ToolName:   b.Name,
				ToolInput:  b.Arguments,
				ToolTarget: driver.ToolTarget(toolTargetField, b.Name, b.Arguments),
			})
		}
	}
	if m.StopReason == "error" {
		events = append(events, event.Event{Kind: event.KindError, Timestamp: ts, MessageID: id, Text: driver.ErrorText(m.ErrorMessage)})
	}
	if u := m.Usage; u != nil {
		// A failed attempt still reports (zero-token) usage, so it counts as an
		// API call and a turn: pi did make the request.
		events = append(events, event.Event{
			Kind:      event.KindUsage,
			Timestamp: ts + int64(m.DurationMs),
			MessageID: id,
			Model:     model,
			Effort:    m.ThinkingLevel,
			Tokens: event.Tokens{
				Input:        u.Input,
				Output:       u.Output, // reasoning tokens are already inside output
				CacheRead:    u.CacheRead,
				CacheWrite5m: u.CacheWrite, // single un-split count; 5m is the default TTL
				CostUSD:      u.Cost.Total,
			},
		})
	}
	if sc.role == "" {
		return events
	}
	// A child's failure does not fail the run, so it is dropped. Its reasoning
	// is kept: a subagent writes text about once per run, so thinking is the
	// only narration the heartbeat has for it.
	kept := events[:0]
	for _, ev := range events {
		switch ev.Kind {
		case event.KindModel, event.KindReasoning, event.KindText, event.KindToolCall, event.KindUsage:
			ev.Role, ev.InSubagent = sc.role, true
			kept = append(kept, ev)
		}
	}
	return kept
}

// observedModel composes the model id as `<provider>/<model>`, the form
// --model names it. The thinking level rides apart as Event.Effort, so a
// mid-Pass level change never splits per-model accounting.
func observedModel(m message) string {
	if m.Model == "" {
		return ""
	}
	id := m.Model
	if m.Provider != "" {
		id = m.Provider + "/" + id
	}
	return id
}

// toolTargetField names, per pi tool, the input field that best identifies
// what the call acted on.
var toolTargetField = map[string]string{
	"bash":  "command",
	"read":  "path",
	"edit":  "path",
	"write": "path",
	"ls":    "path",
	"grep":  "pattern",
	"find":  "pattern",
}

// resultText joins a tool result's text blocks, falling back to the result's
// compact JSON when it holds none.
func resultText(raw json.RawMessage) string {
	var r struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &r) == nil {
		return contentText(r.Content, driver.CompactJSON(raw))
	}
	return driver.CompactJSON(raw)
}

// contentText joins a content array's text blocks, or returns fallback when it
// holds none.
func contentText(content json.RawMessage, fallback string) string {
	var blocks []block
	if json.Unmarshal(content, &blocks) == nil {
		var b strings.Builder
		for _, c := range blocks {
			if c.Type == "text" {
				b.WriteString(c.Text)
			}
		}
		if b.Len() > 0 {
			return b.String()
		}
	}
	return fallback
}
