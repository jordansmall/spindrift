package main

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"spindrift.dev/sdk/driver"
	"spindrift.dev/sdk/event"
)

// WriteTool is the claude CLI's file-write tool name.
const WriteTool = "Write"

// field returns the last value of obj's member that name selects, decoded with
// decode as json.Unmarshal would a struct field of that name; ok is false when
// decode rejects any such member.
func field[T any](obj driver.Value, name string, decode func(driver.Value, *T) bool) (t T, ok bool) {
	for k, v := range obj.Members() {
		if driver.KeyMatches(k, name) && !decode(v, &t) {
			return t, false
		}
	}
	return t, true
}

// toolTarget is driver.ToolTarget over a scanned input. The key is matched
// exactly, as a map key is.
func toolTarget(fields map[string]string, tool string, input driver.Value) string {
	name, ok := fields[tool]
	if !ok {
		return ""
	}
	var target string
	for k, v := range input.Members() {
		if k == name {
			target = ""
			v.DecodeString(&target)
		}
	}
	return target
}

// newDecoderAt returns a fresh claude stream-json decoder. It is stateful, so
// each scan or writer takes its own. now resolves a plain-text
// "resets <time> (UTC)" suffix.
func newDecoderAt(now time.Time) driver.Decoder {
	d := &decoder{
		now:       now,
		taskRole:  map[string]string{},
		toolNames: map[string]string{},
	}
	return d.decode
}

type decoder struct {
	now time.Time

	taskRole  map[string]string
	toolNames map[string]string
	topRole   string

	// The latest agent content quoted a marker, so a type:"result" line
	// echoing it is not a fresh signal. The latch must survive intervening
	// non-content lines, such as type:"system" heartbeats.
	echoReason  driver.Reason
	echoPending bool
}

// decode turns one line into events. claude's CLI reports API failures in many
// shapes, so every line that is not host-written or agent content is a
// KindError candidate, never KindUnparsed.
func (d *decoder) decode(line string) []event.Event {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	root, ok := driver.Scan(line)
	if !ok {
		return []event.Event{d.errorEvent(line)}
	}
	top := readTopLevel(root)
	evs := d.decodeLine(line, root, top)
	if ts, ok := topLevelTimestamp(line, top); ok {
		for i := range evs {
			evs[i].Timestamp = ts
		}
	}
	return evs
}

// topLevel is the one top-level read of a line that every probe shares. The
// fields other than Type stay scanned values so a mistyped one fails only the
// probe that reads it.
type topLevel struct {
	Type                              string
	Error, Message, Result, Timestamp driver.Value
}

// readTopLevel returns nil when root is neither an object nor null, or has a
// mistyped "type". JSON null reads as an empty topLevel, which no probe
// matches.
func readTopLevel(root driver.Value) *topLevel {
	if k := root.Kind(); k != driver.Object && k != driver.Null {
		return nil
	}
	var top topLevel
	for k, v := range root.Members() {
		switch {
		case driver.KeyMatches(k, "type"):
			if !v.DecodeString(&top.Type) {
				return nil
			}
		case driver.KeyMatches(k, "error"):
			top.Error = v
		case driver.KeyMatches(k, "message"):
			top.Message = v
		case driver.KeyMatches(k, "result"):
			top.Result = v
		case driver.KeyMatches(k, "timestamp"):
			top.Timestamp = v
		}
	}
	return &top
}

// topLevelTimestamp returns the epoch milliseconds of the line's top-level
// "timestamp", never one nested in tool_result content, so the usage reader's
// event span covers exactly the lines claude stamps as events.
func topLevelTimestamp(line string, top *topLevel) (int64, bool) {
	if top == nil || !strings.Contains(line, `"timestamp"`) {
		return 0, false
	}
	var stamp string
	if top.Type == "" || !top.Timestamp.DecodeString(&stamp) || stamp == "" {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

func (d *decoder) decodeLine(line string, root driver.Value, top *topLevel) []event.Event {
	// A host line carries operator or Box text: scanning it for markers could
	// turn a terminal failure into retries. Only the role is tracked.
	if role, ok := driver.HostLineOf(root); ok {
		if role != "" {
			d.topRole = role
		}
		return nil
	}

	content, synthetic := classifyTurn(top)
	switch {
	case content:
		// The agent's own content can quote rate-limit markers verbatim; the
		// KindStart tells the classifier the run continued past any candidate
		// (issue #579), even when no block below decodes.
		d.echoReason, d.echoPending = matchMarker(line)
		return append([]event.Event{{Kind: event.KindStart}}, d.contentEvents(root, top.Type, false)...)
	case synthetic:
		return append([]event.Event{d.errorEvent(line)}, d.contentEvents(root, top.Type, true)...)
	}
	if top == nil || top.Type != "result" {
		return []event.Event{d.errorEvent(line)}
	}
	return d.resultEvents(line, root, top)
}

// resultEvents decodes a type:"result" line. The text, is_error, totals and
// num_turns read separately, so a mistyped one does not cost the others.
func (d *decoder) resultEvents(line string, root driver.Value, top *topLevel) []event.Event {
	var text string
	textOK := top.Result.Kind() == driver.Invalid || top.Result.DecodeString(&text) // a non-string result leaves text ""
	isError, errOK := field(root, "is_error", driver.Value.DecodeBool)
	notError := errOK && !isError
	result := event.Event{Kind: event.KindResult, Text: text}
	if tot, ok := readTotals(root); ok {
		// A result's usage carries only the flat cache_creation_input_tokens
		// total, so it lands in the 5m bucket. Output is the main loop's alone;
		// ModelOutput carries the whole session's.
		result.Tokens = event.Tokens{
			Input:        tot.usage.InputTokens,
			Output:       tot.usage.OutputTokens,
			CacheRead:    tot.usage.CacheReadInputTokens,
			CacheWrite5m: tot.usage.CacheCreationInputTokens,
			CostUSD:      tot.costUSD,
		}
		result.DurationMs, result.DurationAPIMs = int64(tot.durationMs), int64(tot.durationAPIMs)
	} else {
		result.NoTotals = true
	}
	// Read alone: the heartbeat drops a result only for a mistyped num_turns.
	if turns, ok := field(root, "num_turns", driver.Value.DecodeInt); ok {
		result.NumTurns = turns
	} else {
		// A mistyped num_turns is a mistyped total too: no totals at all.
		result.Tokens = event.Tokens{}
		result.DurationMs, result.DurationAPIMs = 0, 0
		result.NoTotals, result.NoTurns = true, true
	}
	// A mistyped modelUsage must not mark the result NoTotals.
	models, outputOK, modelsOK := modelUsage(root)
	if modelsOK {
		result.Models = slices.Sorted(maps.Keys(models))
	}
	// One mistyped output figure drops them all without touching Models.
	if modelsOK && outputOK && len(models) > 0 {
		result.ModelOutput = models
	}
	// Lenient: a mistyped session_id leaves the result unrebased rather than
	// costing it its totals.
	if sess, ok := field(root, "session_id", driver.Value.DecodeString); ok {
		result.SessionID = sess
	}
	out := []event.Event{result}
	// An is_error result is a genuine failure, never an echo of preceding content.
	if d.echoPending && textOK && notError {
		d.echoPending = false
		if reason, matched := matchMarker(text); matched && reason == d.echoReason {
			return out
		}
	}
	return append(out, d.errorEvent(line))
}

// totals is the numeric header of a result line.
type totals struct {
	costUSD                   float64
	durationMs, durationAPIMs int
	usage                     tokenUsage
}

// readTotals reads the result totals as one decode, so any mistyped total
// (usage's included) fails them all.
func readTotals(root driver.Value) (t totals, ok bool) {
	for k, v := range root.Members() {
		switch {
		case driver.KeyMatches(k, "total_cost_usd"):
			ok = v.DecodeFloat(&t.costUSD)
		case driver.KeyMatches(k, "duration_ms"):
			ok = v.DecodeInt(&t.durationMs)
		case driver.KeyMatches(k, "duration_api_ms"):
			ok = v.DecodeInt(&t.durationAPIMs)
		case driver.KeyMatches(k, "usage"):
			ok = t.usage.merge(v)
		default:
			continue
		}
		if !ok {
			return t, false
		}
	}
	return t, true
}

// modelUsage reads the result's modelUsage map as each model's outputTokens.
// Like a decoded map, a repeated member adds to it and a null resets it.
// outputOK is false once any copy, even a replaced one, had a mistyped figure.
func modelUsage(root driver.Value) (models map[string]int, outputOK, ok bool) {
	outputOK = true
	for k, v := range root.Members() {
		if !driver.KeyMatches(k, "modelUsage") {
			continue
		}
		switch v.Kind() {
		case driver.Null:
			models = nil
		case driver.Object:
			if models == nil {
				models = map[string]int{}
			}
			for model, u := range v.Members() {
				tokens, tokensOK := 0, false
				if kind := u.Kind(); kind == driver.Object || kind == driver.Null {
					tokens, tokensOK = field(u, "outputTokens", driver.Value.DecodeInt)
				}
				outputOK = outputOK && tokensOK
				models[model] = tokens
			}
		default:
			return nil, false, false
		}
	}
	return models, outputOK, true
}

func (d *decoder) errorEvent(line string) event.Event {
	return event.Event{Kind: event.KindError, Text: line, ResetAt: extractResetsAt(line, d.now)}
}

// block is the union of the content-block fields the decoder reads. Input,
// Thinking and Content stay scanned values so a stray key of another kind on
// a block type that does not read it cannot fail that block.
type block struct {
	Type, ID, Name, Text, ToolUseID string
	IsError                         bool
	Input, Thinking, Content        driver.Value
}

// readBlock reads one content block, ok being false on any mistyped member.
func readBlock(v driver.Value) (b block, ok bool) {
	for k, m := range v.Members() {
		ok = true
		switch {
		case driver.KeyMatches(k, "type"):
			ok = m.DecodeString(&b.Type)
		case driver.KeyMatches(k, "id"):
			ok = m.DecodeString(&b.ID)
		case driver.KeyMatches(k, "name"):
			ok = m.DecodeString(&b.Name)
		case driver.KeyMatches(k, "input"):
			b.Input = m
		case driver.KeyMatches(k, "text"):
			ok = m.DecodeString(&b.Text)
		case driver.KeyMatches(k, "thinking"):
			b.Thinking = m
		case driver.KeyMatches(k, "tool_use_id"):
			ok = m.DecodeString(&b.ToolUseID)
		case driver.KeyMatches(k, "is_error"):
			ok = m.DecodeBool(&b.IsError)
		case driver.KeyMatches(k, "content"):
			b.Content = m
		}
		if !ok {
			return b, false
		}
	}
	return b, true
}

// message is the envelope's "message" object.
type message struct {
	ID, Model string
	Content   driver.Value
	Usage     tokenUsage
}

// readMessage reads an assistant or user line's parent_tool_use_id and
// message. Like a decoded pointer field, a null message is nil and a repeated
// message object merges into the one before it.
func readMessage(root driver.Value) (parent string, msg *message, ok bool) {
	for k, v := range root.Members() {
		switch {
		case driver.KeyMatches(k, "parent_tool_use_id"):
			ok = v.DecodeString(&parent)
		case driver.KeyMatches(k, "message"):
			ok = true
			switch v.Kind() {
			case driver.Null:
				msg = nil
			case driver.Object:
				if msg == nil {
					msg = &message{}
				}
				ok = msg.merge(v)
			default:
				ok = false
			}
		default:
			continue
		}
		if !ok {
			return "", nil, false
		}
	}
	return parent, msg, true
}

func (m *message) merge(obj driver.Value) bool {
	for k, v := range obj.Members() {
		ok := true
		switch {
		case driver.KeyMatches(k, "id"):
			ok = v.DecodeString(&m.ID)
		case driver.KeyMatches(k, "model"):
			ok = v.DecodeString(&m.Model)
		case driver.KeyMatches(k, "content"):
			m.Content = v
		case driver.KeyMatches(k, "usage"):
			ok = m.Usage.merge(v)
		}
		if !ok {
			return false
		}
	}
	return true
}

// contentEvents decodes an assistant or user line: for an assistant line one
// KindModel, then its content blocks, then one KindUsage. A mistyped envelope
// field yields no events; a bad block costs only itself.
func (d *decoder) contentEvents(root driver.Value, typ string, synthetic bool) []event.Event {
	parent, msg, ok := readMessage(root)
	if !ok || msg == nil {
		return nil
	}
	var blocks []block
	for elem := range msg.Content.Elems() {
		// A null element reads as the zero block, which no case below keeps.
		if elem.Kind() != driver.Object {
			continue
		}
		if b, ok := readBlock(elem); ok {
			blocks = append(blocks, b)
		}
	}
	if typ == "assistant" {
		d.recordSpawns(blocks)
	}

	subagent := parent != ""
	role := d.topRole
	if subagent {
		role = d.subagentRole(parent)
	}

	var out []event.Event
	if typ == "assistant" {
		// One per line, even with no model: the heartbeat switches role on it.
		out = append(out, event.Event{
			Kind: event.KindModel, MessageID: msg.ID, Model: msg.Model,
			Role: role, InSubagent: subagent,
			Synthetic: synthetic || msg.Model == syntheticModelSentinel,
		})
	}
	for _, b := range blocks {
		ev := event.Event{MessageID: msg.ID, Role: role, InSubagent: subagent, Synthetic: synthetic}
		switch b.Type {
		case "text":
			// The transcript lists the agent's prose, not the user turns
			// (subagent prompts) that also carry text blocks.
			if typ != "assistant" {
				continue
			}
			ev.Kind, ev.Text = event.KindText, b.Text
		case "thinking":
			var thinking string
			if b.Thinking.Kind() != driver.Invalid && !b.Thinking.DecodeString(&thinking) {
				continue
			}
			ev.Kind, ev.Text = event.KindReasoning, thinking
		case "tool_use":
			// A call lives in an assistant turn and its result in the user turn
			// after it; a block in the other turn type was never rendered.
			if typ != "assistant" {
				continue
			}
			d.toolNames[b.ID] = b.Name
			ev.Kind, ev.ToolID, ev.ToolName = event.KindToolCall, b.ID, b.Name
			if b.Input.Kind() != driver.Invalid {
				ev.ToolInput = json.RawMessage(b.Input.Raw())
			}
			ev.ToolTarget = toolTarget(toolTargetField, b.Name, b.Input)
		case "tool_result":
			if typ != "user" {
				continue
			}
			ev.Kind, ev.ToolID, ev.ToolName, ev.IsError = event.KindToolResult, b.ToolUseID, d.toolNames[b.ToolUseID], b.IsError
			ev.ToolOutput = resultText(b.Content)
			// Key on the block's tool_use_id, not the event's parent: a subagent's
			// final report answers its own spawn ID, which taskRole records, and
			// any other result misses the map.
			ev.Subagent = d.taskRole[b.ToolUseID]
		default:
			continue
		}
		out = append(out, ev)
	}
	if typ == "assistant" {
		u := msg.Usage
		tok := event.Tokens{Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CacheReadInputTokens}
		if cc := u.CacheCreation; cc != nil {
			tok.CacheWrite5m, tok.CacheWrite1h = cc.Ephemeral5mInputTokens, cc.Ephemeral1hInputTokens
		} else {
			// Only the flat total is populated. The API's default cache TTL is
			// 5m and 1h is opt-in, so it is almost certainly all-5m.
			tok.CacheWrite5m = u.CacheCreationInputTokens
		}
		out = append(out, event.Event{
			Kind: event.KindUsage, MessageID: msg.ID, Model: msg.Model,
			Role: role, InSubagent: subagent, Tokens: tok,
		})
	}
	return out
}

// tokenUsage is the per-message token accounting in assistant and result lines.
type tokenUsage struct {
	InputTokens              int
	OutputTokens             int
	CacheReadInputTokens     int
	CacheCreationInputTokens int
	CacheCreation            *cacheCreation
}

// cacheCreation splits CacheCreationInputTokens by cache TTL; a line that
// predates the split has none.
type cacheCreation struct {
	Ephemeral5mInputTokens int
	Ephemeral1hInputTokens int
}

// merge reads a "usage" value into u as json.Unmarshal would: null changes
// nothing and an object adds its members to those already read.
func (u *tokenUsage) merge(v driver.Value) bool {
	switch v.Kind() {
	case driver.Null:
		return true
	case driver.Object:
	default:
		return false
	}
	for k, m := range v.Members() {
		ok := true
		switch {
		case driver.KeyMatches(k, "input_tokens"):
			ok = m.DecodeInt(&u.InputTokens)
		case driver.KeyMatches(k, "output_tokens"):
			ok = m.DecodeInt(&u.OutputTokens)
		case driver.KeyMatches(k, "cache_read_input_tokens"):
			ok = m.DecodeInt(&u.CacheReadInputTokens)
		case driver.KeyMatches(k, "cache_creation_input_tokens"):
			ok = m.DecodeInt(&u.CacheCreationInputTokens)
		case driver.KeyMatches(k, "cache_creation"):
			switch m.Kind() {
			case driver.Null:
				u.CacheCreation = nil
			case driver.Object:
				if u.CacheCreation == nil {
					u.CacheCreation = &cacheCreation{}
				}
				ok = u.CacheCreation.merge(m)
			default:
				ok = false
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (c *cacheCreation) merge(obj driver.Value) bool {
	for k, m := range obj.Members() {
		ok := true
		switch {
		case driver.KeyMatches(k, "ephemeral_5m_input_tokens"):
			ok = m.DecodeInt(&c.Ephemeral5mInputTokens)
		case driver.KeyMatches(k, "ephemeral_1h_input_tokens"):
			ok = m.DecodeInt(&c.Ephemeral1hInputTokens)
		}
		if !ok {
			return false
		}
	}
	return true
}

// The subagent-spawn tools. "Task" is the legacy name; "Agent" is the one the
// Box's claude writes.
const (
	taskTool  = "Task"
	agentTool = "Agent"
)

// isSubagentSpawnTool reports whether name is one of the heartbeat table's
// "subagent" rows.
func isSubagentSpawnTool(name string) bool {
	return heartbeatTools[name].Kind == "subagent"
}

// toolTargetField names, per Claude tool, the input field that best identifies
// what the call acted on.
var toolTargetField = map[string]string{
	taskTool:       "subagent_type",
	agentTool:      "subagent_type",
	"Read":         "file_path",
	"Edit":         "file_path",
	"Write":        "file_path",
	"NotebookEdit": "file_path",
	"Grep":         "pattern",
	"Glob":         "pattern",
	"Bash":         "command",
	"WebFetch":     "url",
	"WebSearch":    "query",
}

// recordSpawns records each spawn block's subagent_type into taskRole. The
// tool-use ID key is global rather than per-parent so that a nested spawn's
// role resolves.
func (d *decoder) recordSpawns(blocks []block) {
	for _, b := range blocks {
		if b.Type != "tool_use" || !isSubagentSpawnTool(b.Name) || b.ID == "" {
			continue
		}
		role := driver.MemberString(b.Input, "subagent_type")
		if role == "" {
			role = driver.DefaultRole
		}
		d.taskRole[b.ID] = role
	}
}

// subagentRole returns the role recorded for a spawn ID, or
// driver.DefaultRole when the parent is unknown.
func (d *decoder) subagentRole(parent string) string {
	if role, ok := d.taskRole[parent]; ok {
		return role
	}
	return driver.DefaultRole
}
