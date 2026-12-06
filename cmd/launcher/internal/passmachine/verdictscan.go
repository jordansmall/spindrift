package passmachine

import (
	"bufio"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"spindrift.dev/launcher/internal/outcome"
)

// Composed from outcome.ReviewVerdictToken, never a bare "VERDICT:" literal:
// lib/prompt-contract.nix's markerChannels registry is its one source of truth.
const (
	verdictBlockToken   = outcome.ReviewVerdictToken + " BLOCK"
	verdictApproveToken = outcome.ReviewVerdictToken + " APPROVE"
)

// ScanResult is what Scan returns.
type ScanResult struct {
	Verdict Verdict
	// BlockLine indexes into strings.Split(rendered, "\n"), for a caller that
	// reads on from there to collect the reviewer's findings. Only KindReview
	// sets it; every other kind, and VerdictNone, leave it -1.
	BlockLine int
}

// Scan returns the verdict the loop should act on, reading the "[role]" line
// format Driver.RenderTranscript produces (issue #2980). Each pass kind has its
// own match rule, so the caller must pass the kind that produced the text.
// Only a review pass states its verdict in its own top-level message; for every
// other kind a verdict can arrive only inside a nested subagent's tool_result
// (see scanSubagentReviewVerdict).
func Scan(rendered string, kind PassKind) ScanResult {
	if kind == KindReview {
		return scanReviewVerdict(rendered)
	}
	return scanSubagentReviewVerdict(rendered)
}

// Capture group 1 is the bracketed role name. A line that does not match is a
// bare physical-line continuation of a prior multi-line rendered entry.
var renderedRolePrefixRe = regexp.MustCompile(`^\[([^\]]*)\]`)

var renderedEventPrefix = regexp.MustCompile(`^\[\S+\] `)

// scanReviewVerdict is strict-first-line, last-block-wins: a review pass states
// its verdict in its own top-level final assistant message, so only a top-level
// "[reviewer]" line counts, and only when it starts with a verdict token. A
// finding quoting "VERDICT: APPROVE" mid-message never counts. Kept physically
// apart from scanSubagentReviewVerdict so the two rule sets cannot be merged.
func scanReviewVerdict(rendered string) ScanResult {
	lines := strings.Split(rendered, "\n")
	blockLine := -1
	var verdict Verdict
	for i, line := range lines {
		m := renderedRolePrefixRe.FindStringSubmatch(line)
		if m == nil || m[1] != "reviewer" {
			continue
		}
		text := line
		if loc := renderedEventPrefix.FindStringIndex(text); loc != nil {
			text = text[loc[1]:]
		}
		switch {
		case strings.HasPrefix(text, verdictBlockToken):
			verdict = VerdictBlock
			blockLine = i
		case strings.HasPrefix(text, verdictApproveToken):
			verdict = VerdictApprove
			blockLine = i
		}
	}
	if blockLine == -1 {
		return ScanResult{Verdict: VerdictNone, BlockLine: -1}
	}
	return ScanResult{Verdict: verdict, BlockLine: blockLine}
}

// Matches only a tool_result line tagged with a completed "reviewer" subagent
// report (issue #2980), so attacker-controlled Bash or Read output echoing the
// verdict string cannot flip a non-review pass's fold.
var reviewerToolResultPrefixRe = regexp.MustCompile(`^\[[^\]]*\]   -> \[reviewer\] `)

// scanSubagentReviewVerdict folds BLOCK-dominant over the reviewer-tagged
// lines, not last-match-wins: an eligible line can still carry
// attacker-influenced text after a genuine verdict (the report may quote
// earlier tool output), so a BLOCK anywhere beats an APPROVE anywhere. The
// reviewer-tag filter is the structural defense; this fold is defense in depth.
func scanSubagentReviewVerdict(rendered string) ScanResult {
	var sawBlock, sawApprove bool
	sc := bufio.NewScanner(strings.NewReader(rendered))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !reviewerToolResultPrefixRe.MatchString(line) {
			continue
		}
		switch {
		case strings.Contains(line, verdictBlockToken):
			sawBlock = true
		case strings.Contains(line, verdictApproveToken):
			sawApprove = true
		}
	}
	switch {
	case sawBlock:
		return ScanResult{Verdict: VerdictBlock, BlockLine: -1}
	case sawApprove:
		return ScanResult{Verdict: VerdictApprove, BlockLine: -1}
	default:
		return ScanResult{Verdict: VerdictNone, BlockLine: -1}
	}
}

// accepted verdict: the first line mentioning the verdict token, case-
// insensitively so "Verdict: approve" is caught, and why scanReviewVerdict
// would not take it. found is false when no line mentions the token or when
// the message is in fact acceptable. It reads the Driver's final result text,
// never a rendered transcript or a tool result.
//
// The first such line, not the last: the reviewer's verdict leads the message,
// while a later finding may quote the token ("the guard lets a verdict: approve
// through") and must never stand in for it.
//
// scanReviewVerdict only sees the first physical line of a message (the
// transcript renderer trims the message and prefixes only that line with
// "[reviewer]"), so a well-formed line anywhere else is rejected too.
func RejectedVerdictLine(finalText string) (line, reason string, found bool) {
	if hasVerdictPrefix(firstLine(strings.TrimSpace(finalText))) {
		return "", "", false
	}
	for _, raw := range strings.Split(finalText, "\n") {
		l := strings.TrimRight(raw, "\r")
		idx := indexVerdictToken(l)
		if idx < 0 {
			continue
		}
		if hasVerdictPrefix(l) {
			return l, "the " + outcome.ReviewVerdictToken + " line must be the first line of your final message", true
		}
		if idx > 0 {
			return l, outcome.TokenNotFirstReason(outcome.ReviewVerdictToken), true
		}
		value, _ := verdictAfter(l, idx)
		if value == "APPROVE" || value == "BLOCK" {
			return l, "write the line exactly as " + outcome.ReviewVerdictToken + " APPROVE or " + outcome.ReviewVerdictToken + " BLOCK: upper-case token, one space after the colon", true
		}
		return l, fmt.Sprintf("unknown verdict value %q: it must be APPROVE or BLOCK", value), true
	}
	return "", "", false
}

// RejectedVerdictValue returns the verdict a rejected line already names, else
// VerdictNone. A restate session has no review context, so it must not be free
// to change a decision the reviewer already made, but it pins only on a strict
// shape: the token exactly as "VERDICT:", then exactly APPROVE or BLOCK (a
// struck-out "~~APPROVE~~" or a lower-case value names nothing), and either the
// token leads the line past markdown or, in the glued "text.VERDICT: BLOCK"
// case, token and value end the line. A prose mention mid-line ("lets a
// verdict: approve through") therefore never pins.
func RejectedVerdictValue(line string) Verdict {
	idx := indexVerdictToken(line)
	if idx < 0 || line[idx:idx+len(outcome.ReviewVerdictToken)] != outcome.ReviewVerdictToken {
		return VerdictNone
	}
	value, rest := verdictAfter(line, idx)
	v := Verdict(value)
	if v != VerdictApprove && v != VerdictBlock {
		return VerdictNone
	}
	if strings.Trim(line[:idx], " \t*_`#>-") == "" {
		return v
	}
	if strings.IndexFunc(rest, unicode.IsLetter) < 0 {
		return v
	}
	return VerdictNone
}

// indexVerdictToken is the byte index of the verdict token in s, matched with
// ASCII-only case folding: strings.ToLower can change byte lengths, so its
// offsets would not index s.
func indexVerdictToken(s string) int {
	t := outcome.ReviewVerdictToken
	lower := func(c byte) byte {
		if 'A' <= c && c <= 'Z' {
			return c + 'a' - 'A'
		}
		return c
	}
	for i := 0; i+len(t) <= len(s); i++ {
		j := 0
		for j < len(t) && lower(s[i+j]) == lower(t[j]) {
			j++
		}
		if j == len(t) {
			return i
		}
	}
	return -1
}

// verdictAfter reads the verdict token starting at byte idx of l: value is
// the first field after it, less trailing sentence punctuation, and rest what
// follows. Emphasis markers (*, _, backtick) are dropped first so
// "**VERDICT:** BLOCK" and "VERDICT: ** BLOCK" read as BLOCK; "~" is kept so a
// struck-out "~~APPROVE~~" stays unreadable.
func verdictAfter(l string, idx int) (value, rest string) {
	after := strings.Map(func(r rune) rune {
		if r == '*' || r == '_' || r == '`' {
			return -1
		}
		return r
	}, l[idx+len(outcome.ReviewVerdictToken):])
	fields := strings.Fields(after)
	if len(fields) == 0 {
		return "", ""
	}
	return strings.TrimRight(fields[0], ".,;:!"), strings.Join(fields[1:], " ")
}

func hasVerdictPrefix(s string) bool {
	return strings.HasPrefix(s, verdictBlockToken) || strings.HasPrefix(s, verdictApproveToken)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
