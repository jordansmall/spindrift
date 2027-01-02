package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"spindrift.dev/sdk/driver"
)

// resetsAtRe matches the JSON field "resetsAt":UNIX_TIMESTAMP (integer).
var resetsAtRe = regexp.MustCompile(`"resetsAt"\s*:\s*(\d+)`)

// resetsTextRe matches the reset suffix claude emits on plain-text rate-limit
// messages, e.g. "resets 6:30pm (UTC)" or "resets Mon 12:00am (UTC)".
var resetsTextRe = regexp.MustCompile(`resets\s+(?:([A-Za-z]{3})\w*\s+)?(\d{1,2}):(\d{2})(am|pm)\s*\(UTC\)`)

// staleGraceWindow bounds how stale a bare-form (no weekday) reset time can be
// and still be returned as-is: the host retries a past ResetAt almost at once,
// where rolling it a day forward for mere clock skew would wait ~24h.
const staleGraceWindow = 5 * time.Minute

var weekdayAbbrs = map[string]time.Weekday{
	"sun": time.Sunday,
	"mon": time.Monday,
	"tue": time.Tuesday,
	"wed": time.Wednesday,
	"thu": time.Thursday,
	"fri": time.Friday,
	"sat": time.Saturday,
}

// TransientPatterns is claude's ordered API-error marker list, checked before
// baseTransientPatterns. The patterns are specific so a digit run in ordinary
// log content (an issue number, a byte count) does not match.
var TransientPatterns = []driver.Pattern{
	{Substr: "rate_limit_error", Reason: driver.RateLimit},
	{Substr: "overloaded_error", Reason: driver.Overloaded},
	{Substr: "usage_limit_reached", Reason: driver.RateLimit},
	{Substr: "server_error", Reason: driver.Overloaded},
	{Substr: "429 Too Many Requests", Reason: driver.RateLimit},
	{Substr: "529 Overloaded", Reason: driver.Overloaded},
	{Substr: "Claude Code usage limit reached", Reason: driver.RateLimit},
	{Substr: "hit your session limit", Reason: driver.RateLimit},
	{Substr: "hit your weekly limit", Reason: driver.RateLimit},
	{Substr: "hit your Opus limit", Reason: driver.RateLimit},
	{Substr: "Overloaded", Reason: driver.Overloaded},
	{Substr: "net/http: request canceled", Reason: driver.Network},
}

// TerminalPatterns holds markers for non-retryable failures worth naming to
// the operator. They run through the same self-poison guard as
// TransientPatterns, so a Box quoting one in its own content is not blamed.
var TerminalPatterns = []driver.Pattern{
	// A claude-code build predating --agents rejects it outright; a retry
	// cannot help, only a newer claude-code or blanked subagent model knobs.
	{Substr: "unknown option '--agents'", Reason: driver.UnsupportedFlag},
}

// matchMarker classifies one log line, preferring a transient API or network
// marker over a terminal CLI-usage one.
func matchMarker(line string) (driver.Reason, bool) {
	for _, ps := range [][]driver.Pattern{TransientPatterns, baseTransientPatterns, TerminalPatterns} {
		for _, p := range ps {
			if strings.Contains(line, p.Substr) {
				return p.Reason, true
			}
		}
	}
	return "", false
}

// baseTransientPatterns is the network suffix core's driverkit appends to
// every Driver's transient markers; copied because a Connector cannot import
// driverkit.
var baseTransientPatterns = []driver.Pattern{
	{Substr: "connection refused", Reason: driver.Network},
	{Substr: "connection reset", Reason: driver.Network},
	{Substr: "dial tcp", Reason: driver.Network},
	{Substr: "context deadline exceeded", Reason: driver.Network},
	{Substr: "no such host", Reason: driver.Network},
}

// ClassifyOptions are claude's driver.ClassifyOptions. FirstMatch is safe for
// the terminal --agents marker, which aborts before any API call. Known gap: a
// chunk of an oversized agent-content line is scanned like any error line.
var ClassifyOptions = driver.ClassifyOptions{ChunkOversized: true, FirstMatch: true}

// syntheticModelSentinel is the claude CLI's message.model value on its
// synthetic terminator event for a mid-stream API error. The literal is
// undocumented: if a CLI changes it, classifyTurn silently stops matching.
const syntheticModelSentinel = "<synthetic>"

// classifyTurn splits an assistant or user stream-json line into agent content
// and the CLI's synthetic terminator. A user line is content too: the Claude
// API returns tool results as a user-role turn.
func classifyTurn(top *topLevel) (content, synthetic bool) {
	if top == nil {
		return false, false
	}
	model, ok := messageModel(top.Message)
	if !ok {
		return false, false
	}
	if top.Type == "assistant" && model == syntheticModelSentinel && errorPresent(top.Error) {
		return false, true
	}
	return top.Type == "assistant" || top.Type == "user", false
}

// messageModel reads the model of a top-level "message" value; an absent or
// null message has none, and one that is not an object fails the read.
func messageModel(msg driver.Value) (string, bool) {
	switch msg.Kind() {
	case driver.Invalid, driver.Null:
		return "", true
	case driver.Object:
		return field(msg, "model", driver.Value.DecodeString)
	}
	return "", false
}

// errorPresent reports whether a top-level "error" value is set: anything but
// a missing field, null or "". The CLI's value is normally a string, but
// another JSON type must not fail the envelope parse.
func errorPresent(v driver.Value) bool {
	s := v.Raw()
	return s != "" && s != "null" && s != `""`
}

// extractResetsAt parses the first "resetsAt":UNIX_TIMESTAMP in content as a
// UTC time, falling back to parseResetsAtText.
func extractResetsAt(content string, now time.Time) *time.Time {
	if m := resetsAtRe.FindStringSubmatch(content); m != nil {
		if secs, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			t := time.Unix(secs, 0).UTC()
			return &t
		}
	}
	return parseResetsAtText(content, now)
}

// parseResetsAtText parses claude's "resets [Weekday] <clock-time> (UTC)"
// suffix into that clock-time today, or on the next matching weekday. A stale
// occurrence is still returned or rolled forward, never nil.
func parseResetsAtText(content string, now time.Time) *time.Time {
	m := resetsTextRe.FindStringSubmatch(content)
	if m == nil {
		return nil
	}

	weekdayAbbr, hourStr, minuteStr, meridiem := m[1], m[2], m[3], m[4]

	hour, err := strconv.Atoi(hourStr)
	if err != nil || hour < 1 || hour > 12 {
		return nil
	}
	minute, err := strconv.Atoi(minuteStr)
	if err != nil || minute < 0 || minute > 59 {
		return nil
	}

	switch meridiem {
	case "am":
		if hour == 12 {
			hour = 0
		}
	case "pm":
		if hour != 12 {
			hour += 12
		}
	default:
		return nil
	}

	now = now.UTC()

	isWeekdayForm := weekdayAbbr != ""

	var candidate time.Time
	if !isWeekdayForm {
		candidate = time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, time.UTC)
	} else {
		wantWeekday, ok := weekdayAbbrs[strings.ToLower(weekdayAbbr)]
		if !ok {
			return nil
		}
		candidate = time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, time.UTC)
		daysUntil := (int(wantWeekday) - int(candidate.Weekday()) + 7) % 7
		candidate = candidate.AddDate(0, 0, daysUntil)
	}

	if candidate.After(now) {
		return &candidate
	}

	if isWeekdayForm {
		// A weekly-cadence marker off by even minutes still means next week,
		// and a short generic backoff on a weekly-scale reset is worse than one
		// correct week-long hold, so there is no grace window here.
		candidate = candidate.AddDate(0, 0, 7)
		return &candidate
	}

	if now.Sub(candidate) <= staleGraceWindow {
		return &candidate
	}

	candidate = candidate.AddDate(0, 0, 1)
	return &candidate
}

// ResultEvent encodes text as one newline-terminated stream-json result event:
// a synthetic final result the host appends to the Pass log.
func ResultEvent(text string) ([]byte, error) {
	b, err := json.Marshal(struct {
		Type   string `json:"type"`
		Result string `json:"result"`
	}{"result", text})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
