// Package outcome owns the SPINDRIFT_OUTCOME grammar, parsing, and log scan
// (CONTEXT.md, Outcome line). The line is evidence, not the verdict (ADR
// 0039), and has no nonce: it is defended by structure (ADR 0055).
package outcome

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/logscan"
)

// Token is the exact SPINDRIFT_OUTCOME marker literal. issue-prompt.md's
// OUTCOME contract must emit it verbatim (ADR 0035): rewording either side
// alone hides the line from its readers.
const Token = markerChannelOutcomeToken

// PRIntentToken is the exact SPINDRIFT_PR_INTENT marker literal: a read-only
// Box's draft-PR title/body hand-off, scanned host-side by LastPRIntentInLog
// and in-box by the required-marker gate.
const PRIntentToken = markerChannelPRIntentToken

// CommentToken is the exact SPINDRIFT_COMMENT marker literal:
// the mid-run comment-relay channel LastCommentLineInLog scans for. Generated
// from the markerChannels registry.
const CommentToken = markerChannelCommentToken

// IssueIntentToken is the exact SPINDRIFT_ISSUE_INTENT marker literal (issue
// #2018): the file-an-issue relay channel AllIssueIntentLinesInLog scans for.
// Generated from the markerChannels registry.
const IssueIntentToken = markerChannelIssueIntentToken

// ReviewVerdictToken is the bare review-verdict channel token, distinct from
// the full "VERDICT: APPROVE" / "VERDICT: BLOCK" values composed from it.
const ReviewVerdictToken = markerChannelReviewVerdictToken

// Outcome is the machine-readable result written by a Box as its final line.
// Grammar: SPINDRIFT_OUTCOME issue=<num> landing=<landing-ref> status=<status> note=<text>
// Note may contain spaces and '='; all other fields are space-delimited tokens.
type Outcome struct {
	Issue string
	// Landing is a PR URL under CODE_FORGE=github, a branch ref (e.g.
	// "agent/issue-42") under the push-only CODE_FORGE=git, or a
	// verdict-comment URL for the research dispatch kind.
	Landing string
	Status  string // ready | blocked | failed | merged | …
	// Synthetic flags a line the outcome backstop generated (ADR 0036) rather
	// than the Driver authoring it. Rendered before the greedy note= tail.
	Synthetic bool
	Note      string // free text; may contain spaces and '='
}

// ErrNearMiss marks a Parse error where the SPINDRIFT_OUTCOME token is present
// but the line fails to parse, so a resume nudge can tell "almost got it" from
// "never tried".
var ErrNearMiss = errors.New("outcome: near-miss")

// IsNearMiss reports whether err came from a present-but-unparseable
// SPINDRIFT_OUTCOME token rather than an absent one.
func IsNearMiss(err error) bool {
	return errors.Is(err, ErrNearMiss)
}

// Parse parses a single SPINDRIFT_OUTCOME line. A missing landing or status
// field, and a token that does not prefix the line, are wrapped in ErrNearMiss.
// Choosing which line to hand Parse belongs to the caller.
func Parse(line string) (Outcome, error) {
	line = strings.TrimSpace(line)
	rest, ok := stripToken(line, Token)
	if !ok {
		if containsToken(line, Token) {
			return Outcome{}, fmt.Errorf("%w: line contains %q but does not match the standalone-line grammar", ErrNearMiss, Token)
		}
		return Outcome{}, fmt.Errorf("outcome: line missing %q prefix", Token+" ")
	}
	fields := fieldsPart(rest)
	o := Outcome{
		Issue:     tokenField(fields, "issue"),
		Landing:   tokenField(fields, "landing"),
		Status:    tokenField(fields, "status"),
		Synthetic: tokenField(fields, "synthetic") == "true",
		Note:      noteField(rest),
	}
	if o.Landing == "" {
		return Outcome{}, fmt.Errorf("%w: missing landing field", ErrNearMiss)
	}
	if o.Status == "" {
		return Outcome{}, fmt.Errorf("%w: missing or empty status field", ErrNearMiss)
	}
	return o, nil
}

// fieldsPart returns the part of rest before the first " note=": the note is
// the grammar's greedy tail, so a key=value mention inside it must never count
// as a field. A non-empty result starts with a space.
func fieldsPart(rest string) string {
	before, _, _ := strings.Cut(" "+rest, " note=")
	return before
}

// ReadyBeforeNote reports whether line leads with the SPINDRIFT_OUTCOME token
// and carries "status=ready" before the first " note=". It skips Parse's full
// validity contract, which rejects an empty landing.
func ReadyBeforeNote(line string) bool {
	line = strings.TrimSpace(line)
	rest, ok := stripToken(line, Token)
	if !ok {
		return false
	}
	for _, tok := range strings.Fields(fieldsPart(rest)) {
		if tok == "status=ready" {
			return true
		}
	}
	return false
}

// hasField reports whether line (already stripped of the leading token)
// carries key as a space-delimited field. Unlike tokenField it tells an absent
// field from one with an empty value.
func hasField(line, key string) bool {
	prefix := key + "="
	for _, tok := range strings.Fields(line) {
		if strings.HasPrefix(tok, prefix) {
			return true
		}
	}
	return false
}

// hasOutcomeFields reports whether rest carries both a landing= and a status=
// field marker, any value included: looser than Parse, which rejects an empty
// landing as ErrNearMiss.
func hasOutcomeFields(rest string) bool {
	fields := fieldsPart(rest)
	return hasField(fields, "landing") && hasField(fields, "status")
}

// LastFieldedOutcomeLine returns the last token-leading line in the file at
// path that satisfies hasOutcomeFields. Filtering before taking the last
// matters: a later non-fielded line must not shadow a genuine one.
func LastFieldedOutcomeLine(path string) (line string, found bool, err error) {
	var last string
	scanErr := logscan.ForEachLine(path, logscan.SkipOversized, func(l string) {
		trimmed := strings.TrimSpace(l)
		rest, ok := stripToken(trimmed, Token)
		if !ok || !hasOutcomeFields(rest) {
			return
		}
		last = trimmed
	})
	if scanErr != nil {
		if errors.Is(scanErr, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, scanErr
	}
	if last == "" {
		return "", false, nil
	}
	return last, true, nil
}

// LastNearMissOutcomeLine returns the last token-leading line in the file at
// path that does not satisfy hasOutcomeFields, for the corrective resume
// prompt to quote. A missing file is not found.
func LastNearMissOutcomeLine(path string) (line string, found bool, err error) {
	var last string
	scanErr := logscan.ForEachLine(path, logscan.SkipOversized, func(l string) {
		trimmed := strings.TrimSpace(l)
		rest, ok := stripToken(trimmed, Token)
		if !ok || hasOutcomeFields(rest) {
			return
		}
		last = trimmed
	})
	if scanErr != nil {
		if errors.Is(scanErr, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, scanErr
	}
	if last == "" {
		return "", false, nil
	}
	return last, true, nil
}

// LastRejectedOutcomeLine returns the line a corrective nudge should quote, and
// why it was rejected. It mirrors markergate.ShouldNudgeOutcome's rule, not
// Parse's: only the last fielded line counts, else the last token-bearing one.
func LastRejectedOutcomeLine(path string, statuses []string) (line, reason string, found bool, err error) {
	var fielded, other string
	scanErr := logscan.ForEachLine(path, logscan.SkipOversized, func(l string) { fielded, other = classifyOutcomeLine(l, fielded, other) })
	if scanErr != nil {
		if errors.Is(scanErr, os.ErrNotExist) {
			return "", "", false, nil
		}
		return "", "", false, scanErr
	}
	line, reason, found = rejectionOf(fielded, other, statuses)
	return line, reason, found, nil
}

// RejectedOutcomeLine is LastRejectedOutcomeLine over text in memory: a
// Driver's final result text, as StripResultText returns it.
func RejectedOutcomeLine(text string, statuses []string) (line, reason string, found bool) {
	var fielded, other string
	for _, l := range strings.Split(text, "\n") {
		fielded, other = classifyOutcomeLine(l, fielded, other)
	}
	return rejectionOf(fielded, other, statuses)
}

// classifyOutcomeLine folds one line into the last fielded and last other
// token-bearing lines seen so far.
func classifyOutcomeLine(l, fielded, other string) (string, string) {
	trimmed := strings.TrimSpace(l)
	if rest, ok := stripToken(trimmed, Token); ok && hasOutcomeFields(rest) {
		return trimmed, other
	} else if containsToken(trimmed, Token) {
		return fielded, trimmed
	}
	return fielded, other
}

func rejectionOf(fielded, other string, statuses []string) (line, reason string, found bool) {
	if fielded != "" {
		rest, _ := stripToken(fielded, Token)
		status := tokenField(fieldsPart(rest), "status")
		switch {
		case status == "":
			return fielded, "status is empty: the status= field has no value", true
		case !slices.Contains(statuses, status):
			return fielded, fmt.Sprintf("status %q is not one of the valid values (%s)", status, strings.Join(statuses, ", ")), true
		}
		return "", "", false
	}
	if other == "" {
		return "", "", false
	}
	rest, ok := stripToken(other, Token)
	if !ok {
		return other, TokenNotFirstReason(Token), true
	}
	fields := fieldsPart(rest)
	switch missingLanding, missingStatus := !hasField(fields, "landing"), !hasField(fields, "status"); {
	case missingLanding && missingStatus:
		reason = "the line has no landing= or status= field"
	case missingLanding:
		reason = "the line has no landing= field"
	default:
		reason = "the line has no status= field"
	}
	return other, reason, true
}

// Line returns the canonical SPINDRIFT_OUTCOME representation of o.
// Parse(o.Line()) == o for all valid Outcomes.
func (o Outcome) Line() string {
	if o.Synthetic {
		return fmt.Sprintf("%s issue=%s landing=%s status=%s synthetic=true note=%s",
			Token, o.Issue, o.Landing, o.Status, o.Note)
	}
	return fmt.Sprintf("%s issue=%s landing=%s status=%s note=%s",
		Token, o.Issue, o.Landing, o.Status, o.Note)
}

// lastInLog parses the last line in the file at path that leads with the
// SPINDRIFT_OUTCOME token, so a mid-JSON echo of the token is never a
// candidate. No nonce gate (ADR 0055): the Box has exited by this read.
func lastInLog(path string) (o Outcome, found bool, err error) {
	var lastLeading string
	scanErr := logscan.ForEachLine(path, logscan.SkipOversized, func(line string) {
		if _, ok := stripToken(strings.TrimSpace(line), Token); ok {
			lastLeading = line
		}
	})
	if scanErr != nil {
		if errors.Is(scanErr, os.ErrNotExist) {
			return Outcome{}, false, nil
		}
		return Outcome{}, false, scanErr
	}

	if lastLeading == "" {
		return Outcome{}, false, nil
	}
	o, err = Parse(lastLeading)
	if err != nil {
		return Outcome{}, false, err
	}
	return o, true, nil
}

// SelfReport is the Driver's own last non-synthetic SPINDRIFT_OUTCOME line,
// kept apart so a synthetic backstop line (ADR 0036) can never shadow it. It
// is unauthenticated (ADR 0055), so a consumer acting on it owns that trust.
type SelfReport struct {
	Raw     string  // the raw driver-authored leading-token line
	Status  string  // best-effort self-reported status (field value or bare word)
	Outcome Outcome // populated only when Parsed
	Parsed  bool    // whether Raw parsed the full SPINDRIFT_OUTCOME grammar
}

// SelfReportFromLogLine reports whether one log line is a Driver-authored
// leading-token SPINDRIFT_OUTCOME line (not synthetic) and returns its
// SelfReport, for a caller that already scans the log itself.
func SelfReportFromLogLine(line string) (SelfReport, bool) {
	trimmed := strings.TrimSpace(line)
	rest, ok := stripToken(trimmed, Token)
	if !ok || tokenField(fieldsPart(rest), "synthetic") == "true" {
		return SelfReport{}, false
	}
	return selfReportFromLine(trimmed), true
}

// lastSelfReportInLog returns the last leading-token SPINDRIFT_OUTCOME line in
// the log at path not flagged synthetic=true, so the backstop's appended line
// cannot hide the Driver's real signal. A missing file is not found.
func lastSelfReportInLog(path string) (report SelfReport, found bool, err error) {
	scanErr := logscan.ForEachLine(path, logscan.SkipOversized, func(line string) {
		if r, ok := SelfReportFromLogLine(line); ok {
			report, found = r, true
		}
	})
	if scanErr != nil {
		if errors.Is(scanErr, os.ErrNotExist) {
			return SelfReport{}, false, nil
		}
		return SelfReport{}, false, scanErr
	}
	return report, found, nil
}

// LastSelfReport exposes lastSelfReportInLog outside this package. Unlike
// Resolve, which reaches that tier only when the genuine one found nothing, it
// always returns the self-report and never adjudicates the two.
func LastSelfReport(path string) (report SelfReport, found bool, err error) {
	return lastSelfReportInLog(path)
}

// selfReportFromLine builds a SelfReport from a leading-token line: a full
// parse when the grammar holds, otherwise a best-effort bare status word (the
// first field after the token delimiter that is not itself a key=value field).
func selfReportFromLine(line string) SelfReport {
	r := SelfReport{Raw: line}
	if o, perr := Parse(line); perr == nil {
		r.Outcome = o
		r.Parsed = true
		r.Status = o.Status
		return r
	}
	if rest, ok := stripToken(line, Token); ok {
		fields := strings.Fields(rest)
		if len(fields) > 0 && !strings.Contains(fields[0], "=") {
			r.Status = fields[0]
		}
	}
	return r
}

// Provenance names which tier of the SPINDRIFT_OUTCOME selection policy
// produced a Resolved value.
type Provenance string

const (
	// ProvenanceGenuine is a driver-authored, non-synthetic outcome line.
	ProvenanceGenuine Provenance = "genuine"
	// ProvenanceSynthetic is the outcome backstop's appended line (ADR 0036,
	// issue #2223): the driver itself never emitted an outcome.
	ProvenanceSynthetic Provenance = "synthetic"
	// ProvenanceSelfReport is the driver's unauthenticated self-report
	// fallback (see SelfReport), Resolve's last resort.
	ProvenanceSelfReport Provenance = "self-report"
)

// PassLog names one pass's log file for Resolve to scan, in the order the
// passes ran. dispatch.PassLog aliases this type: outcome importing dispatch
// would cycle, so the alias lives on the dispatch side.
type PassLog struct {
	Label string
	Path  string
}

// Resolved is the result of Resolve: the selected outcome, the tier that
// produced it, and the normalized dispatch kind the caller asked about.
type Resolved struct {
	Outcome    Outcome
	Provenance Provenance
	// Kind is the normalized dispatch kind ("" becomes "work"). It does not
	// affect selection: ADR 0022 rejected a kind-specific outcome grammar, so
	// Resolve is kind-agnostic by design.
	Kind  string
	Found bool
	// SelfReport and SelfReportFound carry the Driver's unauthenticated
	// self-report alongside whichever tier won Outcome.
	SelfReport      SelfReport
	SelfReportFound bool
	// SelfReportError is the last I/O error the self-report walk hit, distinct
	// from Resolve's returned error. Observability only.
	SelfReportError error
}

// IsGenuineOrSynthetic reports whether r settled on the genuine or synthetic
// tier. ProvenanceSelfReport is unauthenticated, so a caller must not settle
// on it.
func (r Resolved) IsGenuineOrSynthetic() bool {
	return r.Provenance == ProvenanceGenuine || r.Provenance == ProvenanceSynthetic
}

// Resolve picks among the SPINDRIFT_OUTCOME tiers (genuine, synthetic backstop,
// then unauthenticated self-report), last pass wins, and reports the winner as
// Resolved.Provenance. An unparsed self-report fills only Outcome.Status.
func Resolve(logs []PassLog, kind string) (Resolved, error) {
	if kind == "" {
		kind = dispatchkind.Default.Name
	}

	var (
		winner  Outcome
		found   bool
		lastErr error
	)
	for _, log := range logs {
		o, ok, err := lastInLog(log.Path)
		switch {
		case err != nil:
			// Last pass wins applies to a failed attempt too: a later log's
			// near-miss overrides an earlier log's successful match.
			lastErr = err
			found = false
		case ok:
			winner = o
			found = true
			lastErr = nil
		}
		// Neither case: this log had no candidate at all, so it leaves the
		// running state from prior logs untouched.
	}
	// Runs even when the tier above errored, so a caller wanting only the
	// self-report still gets it alongside a near-miss error.
	report, reportFound, reportErr := lastSelfReportAcrossLogs(logs)

	if lastErr != nil {
		return Resolved{Kind: kind, SelfReport: report, SelfReportFound: reportFound, SelfReportError: reportErr}, lastErr
	}

	if found {
		provenance := ProvenanceGenuine
		if winner.Synthetic {
			provenance = ProvenanceSynthetic
		}
		return Resolved{
			Outcome:         winner,
			Provenance:      provenance,
			Kind:            kind,
			Found:           true,
			SelfReport:      report,
			SelfReportFound: reportFound,
			SelfReportError: reportErr,
		}, nil
	}

	if !reportFound {
		return Resolved{Kind: kind, SelfReportError: reportErr}, nil
	}
	if report.Parsed {
		return Resolved{
			Outcome:         report.Outcome,
			Provenance:      ProvenanceSelfReport,
			Kind:            kind,
			Found:           true,
			SelfReport:      report,
			SelfReportFound: true,
			SelfReportError: reportErr,
		}, nil
	}
	return Resolved{
		Outcome:         Outcome{Status: report.Status},
		Provenance:      ProvenanceSelfReport,
		Kind:            kind,
		Found:           true,
		SelfReport:      report,
		SelfReportFound: true,
		SelfReportError: reportErr,
	}, nil
}

// lastSelfReportAcrossLogs keeps the last log's match. As the last-resort
// tier it skips an unreadable log rather than aborting, and returns the last
// I/O error seen so it stays observable.
func lastSelfReportAcrossLogs(logs []PassLog) (SelfReport, bool, error) {
	var (
		winner  SelfReport
		found   bool
		lastErr error
	)
	for _, log := range logs {
		report, ok, err := lastSelfReportInLog(log.Path)
		if err != nil {
			lastErr = err
		}
		if err != nil || !ok {
			continue
		}
		winner = report
		found = true
	}
	return winner, found, lastErr
}

// Rejections summarises the token occurrences a signal scan refused, split
// by cause so a caller can say what was actually wrong instead of reporting
// every rejection as a nonce mismatch.
type Rejections struct {
	NonceMismatch int
	Malformed     int
	// LongestPayload is the longest base64-alphabet run seen in a Malformed
	// occurrence, the length a human needs to recognise a payload the Box's Bash
	// output cap cut mid-stream.
	LongestPayload int
}

// Total is the count of rejected occurrences across both causes.
func (r Rejections) Total() int { return r.NonceMismatch + r.Malformed }

// Cause names the adjective for a rejected-line-count warning, without
// Detail's length detail. With no Malformed occurrence it keeps the pre-#3670
// wording.
func (r Rejections) Cause() string {
	switch {
	case r.NonceMismatch > 0 && r.Malformed > 0:
		return "nonce-mismatched or malformed"
	case r.Malformed > 0:
		return "malformed"
	default:
		return "nonce-mismatched"
	}
}

// Detail is the sentence a scanner error / failure note reports: the cause(s)
// seen and, for Malformed, the longest base64 run, not the Box's Bash output
// cap itself (that number belongs to the Box, not this repo).
func (r Rejections) Detail() string {
	const truncationNote = "longest base64 run %d chars (a payload longer than the Box's Bash output cap arrives truncated)"
	switch {
	case r.NonceMismatch > 0 && r.Malformed > 0:
		return fmt.Sprintf("nonce mismatch or malformed payload, "+truncationNote, r.LongestPayload)
	case r.Malformed > 0:
		return fmt.Sprintf("malformed payload, "+truncationNote, r.LongestPayload)
	case r.NonceMismatch > 0:
		return "nonce mismatch"
	default:
		return "nonce mismatch or malformed payload"
	}
}

// LastCommentLineInLog decodes the last verifying SPINDRIFT_COMMENT <nonce>
// <base64-body> occurrence in the file at path. err is set only when every
// token occurrence fails to verify, never when there was no comment.
func LastCommentLineInLog(path, expectedNonce string) (string, bool, Rejections, error) {
	return lastVerifiedSignalInLog(path, CommentToken, expectedNonce,
		"comment line found but did not verify")
}

// base64AlphabetPrefix returns the longest prefix of s made only of
// standard-base64 characters, the boundary a JSON-escaped trailing `\n`
// (backslash then 'n', neither a base64 character) never crosses.
func base64AlphabetPrefix(s string) string {
	for i := 0; i < len(s); i++ {
		if !isBase64Char(s[i]) {
			return s[:i]
		}
	}
	return s
}

func isBase64Char(b byte) bool {
	return ('A' <= b && b <= 'Z') || ('a' <= b && b <= 'z') || ('0' <= b && b <= '9') || b == '+' || b == '/' || b == '='
}

// LastPRIntentInLog decodes the last verifying SPINDRIFT_PR_INTENT <nonce>
// <base64-payload> occurrence in the file at path. The grammar is single-line
// because stream-json collapses a multi-line block onto one line.
func LastPRIntentInLog(path, expectedNonce string) (string, bool, Rejections, error) {
	return lastVerifiedSignalInLog(path, PRIntentToken, expectedNonce,
		"PR-intent line found but did not verify")
}

// AllIssueIntentLinesInLog decodes every verifying SPINDRIFT_ISSUE_INTENT
// occurrence in the file at path, in order, deduped by decoded bytes because a
// Filer subagent echoes its intent line twice.
func AllIssueIntentLinesInLog(path, expectedNonce string) ([]string, Rejections, error) {
	return scanSignalLines(path, IssueIntentToken, expectedNonce, true)
}

// lastVerifiedSignalInLog prefers the last verifying occurrence over a later
// one that merely carries the token, since an untrusted author wrote their
// echo before this run's nonce was minted. Keep notVerifiedPrefix stable:
// acceptance criteria elsewhere pin its leading words.
func lastVerifiedSignalInLog(path, token, expectedNonce, notVerifiedPrefix string) (string, bool, Rejections, error) {
	matches, rejected, err := scanSignalLines(path, token, expectedNonce, false)
	if err != nil {
		return "", false, Rejections{}, err
	}
	if len(matches) > 0 {
		return matches[len(matches)-1], true, rejected, nil
	}
	if rejected.Total() > 0 {
		return "", false, rejected, errors.New(notVerifiedPrefix + ": " + rejected.Detail())
	}
	return "", false, Rejections{}, nil
}

// scanSignalLines backs the public signal scanners: collectAll false is
// last-verifying-wins, true collects every verifying occurrence deduped by
// payload. A non-verifying occurrence is a Rejection, never an error.
func scanSignalLines(path, token, expectedNonce string, collectAll bool) (matches []string, rejected Rejections, err error) {
	var seen map[string]bool
	if collectAll {
		seen = make(map[string]bool)
	}
	scanErr := logscan.ForEachLine(path, logscan.SkipOversized, func(line string) {
		// One stream-json text message is one physical line, so a prose mention
		// of the token must not hide a later genuine marker on that line:
		// classify every standalone occurrence.
		for idx := tokenIndexFrom(line, token, 0); idx >= 0; idx = tokenIndexFrom(line, token, idx+1) {
			body, cause, payloadLen := classifySignalAt(line, idx, token, expectedNonce)
			switch cause {
			case causeNonceMismatch:
				rejected.NonceMismatch++
				continue
			case causeMalformed:
				rejected.Malformed++
				if payloadLen > rejected.LongestPayload {
					rejected.LongestPayload = payloadLen
				}
				continue
			}
			if body == "" {
				// Not a signal attempt at all: a one-field doc example, or a
				// non-leading mention that fails a leading-only reject rule.
				continue
			}
			if collectAll {
				if seen[body] {
					continue
				}
				seen[body] = true
			}
			matches = append(matches, body)
		}
	})
	if scanErr != nil {
		if errors.Is(scanErr, os.ErrNotExist) {
			return nil, Rejections{}, nil
		}
		return nil, Rejections{}, scanErr
	}
	return matches, rejected, nil
}

// rejectCause classifies a token-bearing line that did not verify.
type rejectCause int

const (
	causeNone          rejectCause = iota // verified, or not an attempt at the grammar at all
	causeNonceMismatch                    // token leads, but the nonce field doesn't match
	causeMalformed                        // nonce matches, but the base64 payload didn't decode
)

// tokenLeads reports whether the token occurrence at idx (as found by
// tokenIndexFrom) leads line: only whitespace, or a stream-json-escaped `\n`
// (backslash then 'n'), sits before it.
func tokenLeads(line string, idx int) bool {
	prefix := strings.TrimSpace(line[:idx])
	return prefix == "" || strings.HasSuffix(prefix, "\\n")
}

// classifySignalAt decides whether the token occurrence at idx verifies the
// "<token> <nonce> <base64-payload>" grammar and, when not, why. The decoder
// is strict, and a verified body is never empty.
func classifySignalAt(line string, idx int, token, expectedNonce string) (body string, cause rejectCause, payloadLen int) {
	// leadingFields never yields an empty field, so an empty expectedNonce can
	// never match: no separate LineHasNonce gate is needed here.
	nonce, rawPayload, ok := leadingFields(line[idx+len(token):])
	if !ok {
		// A one-field doc example: not a signal attempt at all.
		return "", causeNone, 0
	}
	leads := tokenLeads(line, idx)
	if nonce != expectedNonce {
		// Without this run's nonce there is no freshness proof, so prose naming
		// the token must not warn; only a leading-token line, the
		// Box's own output shape, is worth warning about.
		if leads {
			return "", causeNonceMismatch, 0
		}
		return "", causeNone, 0
	}
	payload := base64AlphabetPrefix(rawPayload)
	if payload == "" {
		// An echoed printf, a `grep -o` diagnostic, and the prompt's own
		// placeholder all sit mid-line with an empty base64 run; counting them
		// would warn on every run. A leading-token line stays warn-worthy.
		if leads {
			return "", causeMalformed, 0
		}
		return "", causeNone, 0
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil {
		// A non-empty run that fails to decode is a tool_result the Box's Bash
		// output cap truncated mid-payload; it counts wherever
		// the token sits.
		return "", causeMalformed, len(payload)
	}
	return string(decoded), causeNone, 0
}

// leadingFields returns the first two whitespace-delimited fields of s. Unlike
// strings.Fields it stops after two, so each token occurrence does not pay
// for the rest of the line.
func leadingFields(s string) (first, second string, ok bool) {
	next := func(s string) (field, rest string) {
		s = strings.TrimLeftFunc(s, unicode.IsSpace)
		if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
			return s[:i], s[i:]
		}
		return s, ""
	}
	first, s = next(s)
	second, _ = next(s)
	return first, second, second != ""
}

// LineHasNonce reports whether line carries expected as a standalone token,
// which separates this run's own signal line from one an untrusted author
// echoed before the per-run nonce was minted. An empty expected never matches.
func LineHasNonce(line, expected string) bool {
	if expected == "" {
		return false
	}
	return containsToken(line, expected)
}

// containsToken reports whether line contains token as a standalone word, not
// as a substring of a longer identifier ("SPINDRIFT_OUTCOMES" must not match).
func containsToken(line, token string) bool {
	return tokenIndex(line, token) >= 0
}

// tokenIndex returns the index of token's first standalone-word occurrence in
// line, or -1.
func tokenIndex(line, token string) int {
	return tokenIndexFrom(line, token, 0)
}

// tokenIndexFrom returns the index of token's first standalone-word occurrence
// at or after from, or -1. A literal `\n` before the token counts as a left
// boundary; otherwise the escape's 'n' would read as part of an identifier.
func tokenIndexFrom(line, token string, from int) int {
	for start := from; ; {
		i := strings.Index(line[start:], token)
		if i < 0 {
			return -1
		}
		begin := start + i
		end := begin + len(token)
		leftOK := begin == 0 || !isTokenChar(line[begin-1]) ||
			(line[begin-1] == 'n' && begin >= 2 && line[begin-2] == '\\')
		rightOK := end == len(line) || !isTokenChar(line[end])
		if leftOK && rightOK {
			return begin
		}
		start = begin + 1
	}
}

func isTokenChar(b byte) bool {
	return b == '_' || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || ('0' <= b && b <= '9')
}

// stripToken reports whether line begins with token followed by a space or a
// colon (the tolerated delimiters), and returns the remainder after the
// delimiter for field extraction.
func stripToken(line, token string) (string, bool) {
	if rest, ok := strings.CutPrefix(line, token+" "); ok {
		return rest, true
	}
	if rest, ok := strings.CutPrefix(line, token+":"); ok {
		return rest, true
	}
	return "", false
}

// tokenField extracts the value of key=<val> from a space-delimited line.
// val ends at the next space; use tailField for the note field.
func tokenField(line, key string) string {
	prefix := key + "="
	for _, tok := range strings.Fields(line) {
		if strings.HasPrefix(tok, prefix) {
			return tok[len(prefix):]
		}
	}
	return ""
}

// tailField returns everything after the first " key=" in line, allowing the
// value to contain spaces and '=' (used for the note field). line is
// space-prefixed first, matching fieldsPart, so a key opening line still counts.
func tailField(line, key string) string {
	marker := " " + key + "="
	padded := " " + line
	if idx := strings.Index(padded, marker); idx >= 0 {
		return padded[idx+len(marker):]
	}
	return ""
}

// noteField is tailField("note") with a trailing " nonce=<value>" stripped:
// the note is posted publicly, where a leaked nonce lets a comment author
// replay it against a later retry, which reuses one nonce.
func noteField(line string) string {
	v := tailField(line, "note")
	const marker = " nonce="
	if idx := strings.LastIndex(v, marker); idx >= 0 {
		if nonce := v[idx+len(marker):]; nonce != "" && !strings.Contains(nonce, " ") {
			return v[:idx]
		}
	}
	return v
}

// TokenNotFirstReason is the rejection reason for a marker line with text or
// formatting ahead of its token. The review verdict scan shares it so both
// markers' nudges and settle notes word the failure alike.
func TokenNotFirstReason(token string) string {
	return "the " + token + " token must start its own line, with no text or formatting before it"
}
