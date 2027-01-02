package driverkit

import (
	"encoding/json"
	"time"

	"spindrift.dev/launcher/internal/hostop"
)

// Kind names one canonical event a Driver's decoder derives from a Pass log
// line (ADR 0065). The shared readers consume only Events and never see a
// CLI's grammar.
type Kind string

const (
	// KindStart marks a model call (turn) beginning. Fills Timestamp and
	// MessageID. A CLI with no per-call start record (claude) emits one per
	// assistant or user turn, even for a line with no decodable content.
	KindStart Kind = "start"

	// KindText is assistant prose. Fills Text (untrimmed), MessageID,
	// Timestamp, Role.
	KindText Kind = "text"

	// KindReasoning is assistant reasoning, kept apart from KindText so it
	// never reaches the transcript or the verdict scan. The heartbeat narrates
	// it only under HeartbeatTracking.NarrateReasoning, when a message has no
	// text. Fills Text, MessageID, Timestamp, Role.
	KindReasoning Kind = "reasoning"

	// KindToolCall is the agent invoking a tool. Fills ToolID, ToolName,
	// ToolInput, ToolTarget, MessageID, Timestamp, Role. The transcript
	// renderer shows it; it counts as agent progress.
	KindToolCall Kind = "tool_call"

	// KindToolResult is a tool's output. Fills ToolID, ToolName, ToolTarget,
	// ToolOutput, IsError, Subagent (a spawn tool's report), MessageID,
	// Timestamp, Role. A CLI that reports call and result in one record emits
	// both kinds, call first, the result repeating ToolInput and ToolTarget.
	KindToolResult Kind = "tool_result"

	// KindUsage is one model call's token tally. Fills Tokens, Model, Effort
	// (when known), MessageID, Timestamp, Role. The usage reader sums every
	// one (so emit one per call, not a running total) and dedups the
	// per-model breakdown by non-empty MessageID.
	KindUsage Kind = "usage"

	// KindModel reports a model id observed. Fills Model, MessageID,
	// Timestamp, Role, and Effort when known; the heartbeat then shows
	// `model:effort` in the role header.
	KindModel Kind = "model"

	// KindError is an error the CLI reported inside its grammar. Text stays
	// raw, because the classifier matches transient markers on it; ResetAt
	// carries a rate-limit reset. A CLI that reports failures as plain text
	// (claude) decodes every non-content line to this kind.
	KindError Kind = "error"

	// KindUnparsed is a line outside the grammar: stderr shares the Pass log,
	// so the CLI's own diagnostics land here. Text is the trimmed line. Only
	// the classifier reads it, for terminal markers.
	KindUnparsed Kind = "unparsed"

	// KindResult is the final result text of a CLI that reports one as its own
	// event; it replaces the text gathered so far. Fills Text, and may carry
	// Tokens, DurationMs, DurationAPIMs, NumTurns and Models. A CLI whose
	// result is its last message's prose emits none.
	KindResult Kind = "result"

	// KindHostOp is spindrift's own host-written spindrift_op line, which
	// rides the Pass log in every Driver's stream. Fills HostOp and
	// Timestamp. The heartbeat writer renders it via FormatSpindriftOp.
	KindHostOp Kind = "host_op"
)

// IsProgress reports whether k shows the agent working past an earlier error.
// KindUsage is deliberately not progress: it can close the step whose error
// was just emitted.
func IsProgress(k Kind) bool {
	switch k {
	case KindStart, KindText, KindReasoning, KindToolCall, KindToolResult:
		return true
	}
	return false
}

// Event is one canonical fact a decoder derived from a Pass log line. Only the
// fields named in its Kind's doc are meaningful; the rest are zero.
type Event struct {
	Kind Kind

	// Role is the role the decoder attributed: a subagent's, or the pass role
	// in force (empty = the reader's default). A grammar that attributes role
	// by a parent tool-use id (claude) resolves it in its stateful decoder:
	// the vocabulary carries no such id.
	Role string

	// InSubagent marks an event attributed to a subagent, so Role names it.
	// Per-role usage keys on it: a non-InSubagent event is the main loop whatever
	// pass Role it carries.
	InSubagent bool

	// Synthetic marks a turn the CLI wrote itself rather than the model: it is
	// not agent progress, so the classifier does not let a Synthetic content
	// event (text, reasoning, tool call or result) recover an earlier error.
	Synthetic bool

	// MessageID identifies the model message the event belongs to. It is the
	// usage dedup key and the result reader's message boundary; leave it ""
	// when the CLI's grammar gives none.
	MessageID string

	// Timestamp is epoch milliseconds, 0 when the line carries none.
	Timestamp int64

	// Text is prose for KindText, KindReasoning and KindResult, and raw text
	// for KindError and KindUnparsed.
	Text string

	// Model is the model id for KindUsage and KindModel. Leave it "" when the
	// grammar does not name one.
	Model string

	// Effort is the effort level for KindUsage and KindModel, "" when unknown.
	Effort string

	// ToolID, ToolName, ToolInput and IsError describe tool events.
	ToolID    string
	ToolName  string
	ToolInput json.RawMessage
	IsError   bool

	// ToolTarget is the input field that best identifies what a tool call
	// acted on (command, file path, pattern, url, query, subagent type), ""
	// when unknown. The decoder picks it: which field belongs to the grammar.
	ToolTarget string

	// ToolOutput is a KindToolResult's output text as the CLI reported it, or
	// the error message when IsError.
	ToolOutput string

	// Subagent is the role of the subagent whose completed report a
	// KindToolResult carries, "" for an ordinary tool; Role stays the loop the
	// event is attributed to. Set only when the result structurally answers
	// that subagent's spawn, so an ordinary tool's result cannot carry its tag.
	Subagent string

	// Tokens is the tally for KindUsage, and the totals a KindResult may carry
	// (see SessionID for which of them are cumulative).
	Tokens Tokens

	// ResetAt is the rate-limit reset a KindError's payload names, else nil.
	ResetAt *time.Time

	// HostOp is the decoded payload of a KindHostOp.
	HostOp *hostop.SpindriftOp

	// SessionID names the CLI session a KindResult belongs to. A decoder sets
	// it only when the CLI reports Tokens.CostUSD, DurationAPIMs and
	// ModelOutput cumulatively for that session, carried through a resume;
	// Log.Rebased then hands the readers per-query increments.
	SessionID string

	// DurationMs, DurationAPIMs and NumTurns are the totals a CLI reports on its
	// KindResult. DurationAPIMs is session-cumulative when SessionID is set.
	DurationMs    int64
	DurationAPIMs int64
	NumTurns      int

	// Models is the sorted model ids the CLI's session summary names,
	// meaningful on KindResult only. It is not a KindModel (which moves the
	// heartbeat) nor a KindUsage.Model (which includes synthetic turns).
	Models []string

	// ModelOutput is the output tokens a KindResult attributes to each model
	// id (session-cumulative when SessionID is set). Nil when the result has
	// no usable per-model figure, which is distinct from a figure of 0.
	ModelOutput map[string]int

	// NoTotals marks a KindResult whose session totals failed to decode: it
	// still carries Text, but the usage reader skips it entirely.
	NoTotals bool

	// NoTurns marks a KindResult whose turn count failed to decode; the
	// heartbeat drops such a result.
	NoTurns bool
}

// Tokens is one model call's token tally. A field the CLI does not report is
// 0; the decoder maps the CLI's own buckets onto these (opencode folds
// reasoning into Output and its one cache-write count into CacheWrite5m).
type Tokens struct {
	Input        int
	Output       int
	CacheRead    int
	CacheWrite5m int
	CacheWrite1h int
	CostUSD      float64
}

// Decoder turns one raw Pass log line (terminator stripped) into events. A
// line the grammar does not know yields none; one outside it, or whose
// strictly read field fails to decode, yields one KindUnparsed. See
// docs/reference.md, Host-side event layer; change the rule and it together.
type Decoder func(line string) []Event

// A BatchDecoder decodes lines in order on one stateful decoder, one result
// per line, for a decoder that pays a fixed cost per call, as a Connector's
// does. Obtain one from Strategy.BatchDecoder.
type BatchDecoder func(lines []string) [][]Event
