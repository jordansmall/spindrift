package driverkit

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"spindrift.dev/launcher/internal/hostop"
)

// HeartbeatWriter forwards every byte to raw unchanged and, as a side effect,
// decodes the stream into per-issue heartbeat lines on out. Each message
// narrates at most once, from its first KindText event, and only when that
// event is top-level and non-empty after TrimNarration; a later text event
// never stands in for it. Each KindHostOp payload gets one FormatSpindriftOp
// line, except pass_model. With Track set it also emits per-role phase and
// count lines, and a turn line at each KindResult.
type HeartbeatWriter struct {
	raw          io.Writer
	issue        string
	out          io.Writer
	decode       Decoder
	topLevelRole string

	onModel func(model, role string)
	track   HeartbeatTracking

	mu    sync.Mutex
	frame LineFramer
	last  modelChange
	// pendingModels holds changes found during one Write, delivered after mu
	// is released. Callback order matches last only because Writes are serial
	// (os/exec runs one copy goroutine when Stdout and Stderr share a writer).
	pendingModels []modelChange

	turns           int
	currentRole     string                    // role of the message being decoded
	currentModel    string                    // family label of the current message
	lastHeader      string                    // role of the last emitted switch header
	lastHeaderModel string                    // model label of the last emitted switch header
	roleCounts      map[string]map[string]int // tool counts per role
	rolePhase       map[string]string         // current phase per role
}

type modelChange struct{ model, role string }

// ModelFamily maps a model id to its family label and the family's rank. The
// heartbeat groups by label; UsageByModel orders rows by rank, then exact id.
type ModelFamily func(model string) (label string, rank int)

// HeartbeatTracking opts a HeartbeatWriter into phase and count lines. Every
// hook is optional: no Kind yields no counts, no Phase an empty phase, and no
// Family labels a model by its exact id.
type HeartbeatTracking struct {
	// Phase maps a tool call to the work phase it puts its role in.
	Phase func(tool string, input json.RawMessage) string
	// Kind maps a tool call to the bucket its count line tallies it under.
	Kind func(tool string) string
	// KindOrder lists the kinds a count line names first, in this order; the
	// rest follow sorted.
	KindOrder []string
	// KindPlurals maps a kind to its irregular plural; others append "s".
	KindPlurals map[string]string
	// NarrateReasoning opts the live heartbeat into narrating every decoded
	// message, subagent ones included, from its first non-empty text event and
	// falling back to its first reasoning event. Off, only a top-level
	// message's first text event narrates.
	NarrateReasoning bool
	// Family maps a model id to the label a switch header shows (the rank is
	// ignored here). The live heartbeat groups by this coarse label, not the
	// exact id OnModel reports.
	Family ModelFamily
}

// NewHeartbeatWriter returns a HeartbeatWriter that forwards every byte to raw
// and writes heartbeat lines to out. It decodes with one decoder from
// newDecoder for its whole life. topLevelRole is the role reported for a model
// event with no role of its own.
func NewHeartbeatWriter(raw io.Writer, issue string, out io.Writer, newDecoder func() Decoder, topLevelRole string) *HeartbeatWriter {
	return &HeartbeatWriter{
		raw: raw, issue: issue, out: out, decode: newDecoder(), topLevelRole: topLevelRole,
		roleCounts: make(map[string]map[string]int),
		rolePhase:  make(map[string]string),
	}
}

// OnModel registers fn to be called with each new (model id, role) pair a
// KindModel event names. It returns w for chaining; nil means no one listens.
// A message carrying no model id, or flagged Synthetic, is skipped.
func (w *HeartbeatWriter) OnModel(fn func(model, role string)) *HeartbeatWriter {
	w.onModel = fn
	return w
}

// Track turns on phase and count lines using t and returns w. Call it before
// the first Write.
func (w *HeartbeatWriter) Track(t HeartbeatTracking) *HeartbeatWriter {
	w.track = t
	return w
}

// Write forwards p to raw before decoding any line it completes. onModel runs
// after mu is released because it emits to the reporter.
func (w *HeartbeatWriter) Write(p []byte) (int, error) {
	n, err := w.raw.Write(p)
	if err != nil {
		return n, err
	}
	for _, c := range w.parse(p[:n]) {
		w.onModel(c.model, c.role)
	}
	return n, nil
}

// parse feeds p to the line framer under mu and returns the model changes it
// found. The deferred unlock keeps mu released if decoding panics.
func (w *HeartbeatWriter) parse(p []byte) []modelChange {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.frame.Push(p, w.parseLine)
	pending := w.pendingModels
	w.pendingModels = nil
	return pending
}

// parseLine handles one decoded line message by message: pi folds a subagent
// run's child messages into one line.
func (w *HeartbeatWriter) parseLine(line string) {
	evs := w.decode(line)
	for len(evs) > 0 {
		n := messageLen(evs)
		w.parseMessage(evs[:n])
		evs = evs[n:]
	}
}

// messageLen returns how many leading events form one message: those up to the
// first non-empty MessageID that differs from the message's own. Splitting on
// the id rather than on KindModel holds whether a decoder puts the KindModel
// first or last; an event with no id joins its neighbours.
func messageLen(evs []Event) int {
	id := ""
	for i, ev := range evs {
		if id == "" {
			id = ev.MessageID
		} else if ev.MessageID != "" && ev.MessageID != id {
			return i
		}
	}
	return len(evs)
}

// parseMessage handles one message. Its narration and tool calls act on the
// role and model its KindModel set, whatever order its blocks stream in, and
// narration comes before the tool calls, so both wait for the loop to finish.
func (w *HeartbeatWriter) parseMessage(evs []Event) {
	var texts, thoughts, tools []Event
	for _, ev := range evs {
		switch ev.Kind {
		case KindModel:
			w.onModelEvent(ev)
		case KindText:
			texts = append(texts, ev)
		case KindReasoning:
			thoughts = append(thoughts, ev)
		case KindToolCall:
			tools = append(tools, ev)
		case KindResult:
			// A result with an undecodable turn count is dropped whole.
			if ev.NoTurns {
				continue
			}
			if ev.NumTurns > 0 {
				w.turns = ev.NumTurns
			}
			w.emit()
		case KindHostOp:
			// pass_model is not a heartbeat line: a Driver's decoder consumes it
			// itself, so the writer skips it.
			if ev.HostOp != nil && ev.HostOp.Op != hostop.OpPassModel {
				fmt.Fprintln(w.out, FormatSpindriftOp(w.issue, *ev.HostOp))
			}
		}
	}
	w.narrate(w.narration(texts, thoughts))
	if w.track.Kind != nil {
		for _, tool := range tools {
			w.countTool(tool)
		}
	}
}

// narration picks the text a message narrates, or "" for none. With
// NarrateReasoning off only the message's first text event is a candidate, even
// when it trims to nothing, and a subagent's never narrates. With it on, the
// first text that trims to something wins, then the first such reasoning,
// subagent or not.
func (w *HeartbeatWriter) narration(texts, thoughts []Event) string {
	if !w.track.NarrateReasoning {
		if len(texts) > 0 && !texts[0].InSubagent {
			return texts[0].Text
		}
		return ""
	}
	for _, evs := range [][]Event{texts, thoughts} {
		for _, ev := range evs {
			if TrimNarration(ev.Text) != "" {
				return ev.Text
			}
		}
	}
	return ""
}

func (w *HeartbeatWriter) onModelEvent(ev Event) {
	role := ev.Role
	if role == "" {
		role = w.topLevelRole
	}
	if cur := (modelChange{ev.Model, role}); w.onModel != nil && cur.model != "" && !ev.Synthetic && cur != w.last {
		w.last = cur
		w.pendingModels = append(w.pendingModels, cur)
	}
	model := ev.Model
	if w.track.Family != nil {
		model, _ = w.track.Family(model)
	}
	// The shared header notation is `model:effort`; a Driver opts in by
	// setting Effort on its KindModel events. OnModel above keeps the bare id.
	if ev.Effort != "" {
		model += ":" + ev.Effort
	}
	if role != w.currentRole || model != w.currentModel {
		w.flushRole(w.rolePhase[w.currentRole])
		w.currentRole = role
		w.currentModel = model
	}
}

func (w *HeartbeatWriter) narrate(text string) {
	narration := TrimNarration(text)
	if narration == "" {
		return
	}
	phase := w.rolePhase[w.currentRole]
	var narLine string
	if phase != "" {
		narLine = "#" + w.issue + " [" + phase + "] " + narration
	} else {
		narLine = "#" + w.issue + " \xc2\xb7 " + narration
	}
	w.header()
	fmt.Fprintln(w.out, narLine)
	w.flushRole(phase)
}

// countTool tallies a tool call under its role, first flushing the role's
// counts if the call moves it to another phase. Subagent calls count too.
func (w *HeartbeatWriter) countTool(ev Event) {
	var phase string
	if w.track.Phase != nil {
		phase = w.track.Phase(ev.ToolName, ev.ToolInput)
	}
	if currPhase := w.rolePhase[w.currentRole]; phase != currPhase {
		w.flushRole(currPhase)
		w.rolePhase[w.currentRole] = phase
	}
	if w.roleCounts[w.currentRole] == nil {
		w.roleCounts[w.currentRole] = make(map[string]int)
	}
	w.roleCounts[w.currentRole][w.track.Kind(ev.ToolName)]++
}

func (w *HeartbeatWriter) emit() {
	w.flushRole(w.rolePhase[w.currentRole])
	if w.turns > 0 {
		fmt.Fprintln(w.out, FormatHeartbeat(w.issue, w.turns, "", w.currentRole, w.rolePhase[w.currentRole]))
	}
}

// header prints the current role's switch header unless it is already the
// one on screen for the current model.
func (w *HeartbeatWriter) header() {
	role := w.currentRole
	if role == "" || (role == w.lastHeader && w.currentModel == w.lastHeaderModel) {
		return
	}
	fmt.Fprintln(w.out, FormatRoleHeader(w.issue, role, w.currentModel))
	w.lastHeader = role
	w.lastHeaderModel = w.currentModel
}

// flushRole prints and clears the current role's counts under phase, behind a
// switch header when needed. A role with no counts prints nothing.
func (w *HeartbeatWriter) flushRole(phase string) {
	role := w.currentRole
	counts := w.roleCounts[role]
	if role == "" || !hasCounts(counts) {
		return
	}
	w.header()
	fmt.Fprintln(w.out, w.track.FormatCountLine(w.issue, role, phase, counts))
	clearCounts(counts)
}

func hasCounts(counts map[string]int) bool {
	for _, n := range counts {
		if n > 0 {
			return true
		}
	}
	return false
}

func clearCounts(counts map[string]int) {
	for k := range counts {
		delete(counts, k)
	}
}
