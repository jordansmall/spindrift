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
// format Driver.RenderTranscript produces. The caller must pass the kind that
// produced the text: only a review pass states its verdict in its own top-level
// message, and any other kind's arrives inside a subagent's tool_result.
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

// scanReviewVerdict is strict-first-line, last-block-wins: only a top-level
// "[reviewer]" line starting with a verdict token counts, so a finding quoting
// the token never does. Kept apart from scanSubagentReviewVerdict so the two
// rule sets cannot be merged.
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
// report, so attacker-controlled Bash or Read output echoing the
// verdict string cannot flip a non-review pass's fold.
var reviewerToolResultPrefixRe = regexp.MustCompile(`^\[[^\]]*\]   -> \[reviewer\] `)

// scanSubagentReviewVerdict folds BLOCK-dominant, not last-match-wins: an
// eligible line can carry attacker-influenced text after a genuine verdict,
// so a BLOCK anywhere beats an APPROVE anywhere. The reviewer-tag filter is
// the structural defense; this fold is defense in depth.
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

// RejectedVerdictLine returns the line a restate nudge should quote when
// finalText holds no accepted verdict, and why it was rejected. It takes the
// first line mentioning the token: the verdict leads the message and a later
// finding may quote it.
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

// RejectedVerdictValue returns the verdict a rejected line already names, so a
// restate session cannot change the reviewer's decision. It pins only the
// strict "VERDICT: APPROVE|BLOCK" shape; a mid-line prose mention never pins.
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

// verdictAfter reads the verdict token at byte idx of l. Emphasis markers (*,
// _, backtick) are dropped so "**VERDICT:** BLOCK" reads as BLOCK; "~" is kept
// so a struck-out "~~APPROVE~~" stays unreadable.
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
