// Package signalwire is the Signal socket's wire contract (ADR 0052). It
// imports only the standard library, deliberately: the Box binary links it.
package signalwire

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

// Kind is the closed set of signal kinds. A Kind names the route the handler
// serves, so it is a receipt field, never a request field.
type Kind string

const (
	KindComment     Kind = "comment"
	KindPRIntent    Kind = "pr-intent"
	KindIssueIntent Kind = "issue-intent"
	KindThreadReply Kind = "thread-reply"
)

// UsageRoute is the diagnostics-only path segment a client-side usage
// failure posts to. It buffers nothing and is only logged (ADR 0052).
const UsageRoute = "usage"

// UsagePath returns the usage route for kind, or "/usage" when the client
// could not name a kind. Both ends call it so the path shape cannot drift.
func UsagePath(kind string) string {
	if kind == "" {
		return "/" + UsageRoute
	}
	return "/" + kind + "/" + UsageRoute
}

// MaxUsageReasonBytes bounds a usage report's Reason, so the diagnostics
// route stays bounded like every other request (ADR 0052).
const MaxUsageReasonBytes = 1024

// UsageReport is a `driver-exec signal` flag-usage failure, unrelated to
// token usage (dispatch.UsageReport). The kind is the route, so this carries
// only the reason.
type UsageReport struct {
	Reason string `json:"reason"`
}

// MaxBodyBytes bounds a signal's body. It is separate from internal/forge's
// text bound, an argv (execve) constraint on text flowing into the Box.
const MaxBodyBytes = 64 * 1024

// MaxRequestBytes bounds a request body before decoding. It is sized for two
// worst-case fields (a body and a patch, each inflated sixfold by JSON
// escaping), so the per-field "oversize" reject stays the binding limit.
const MaxRequestBytes = 12*MaxBodyBytes + 64*1024

// SecretHeader is the signal socket's own TCP bearer header, deliberately not
// registrymanifest.TCPSecretHeader: compromising one gate never opens the
// other (ADR 0052).
const SecretHeader = "X-Spindrift-Signal-Secret"

// Comment is a comment signal's content.
type Comment struct {
	Body string `json:"body"`
}

// PRIntent is a pull-request-intent signal's content.
type PRIntent struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Validate reports why p cannot be accepted, or nil. Dispatch joins the PR
// text as title+"\n\n"+body and settle cuts the title at the first newline,
// so a multi-line title accepted here would be split there.
func (p PRIntent) Validate() *Reject {
	if rej := CheckFields(Field{"title", p.Title}, Field{"body", p.Body}); rej != nil {
		return rej
	}
	if strings.ContainsAny(p.Title, "\r\n") {
		return &Reject{Status: "multiline_title", Reason: "title must be a single line", Code: http.StatusBadRequest}
	}
	return nil
}

// TargetKind and Disposition are a ThreadReply's two closed vocabularies, so a
// typo is a reject rather than a silently unmatched reply.
type (
	TargetKind  string
	Disposition string
)

const (
	TargetThread  TargetKind = "thread"
	TargetSummary TargetKind = "summary"

	DispositionAddressed        Disposition = "addressed"
	DispositionDeclined         Disposition = "declined"
	DispositionNoResponseNeeded Disposition = "no-response-needed"
)

// ThreadReply is the Box's disposition on one PR review target. Body is
// required for DispositionDeclined (the reason) and for DispositionAddressed
// on a bot-only thread (the evidence of what was checked, ADR 0082).
type ThreadReply struct {
	TargetID    string      `json:"target_id"`
	TargetKind  TargetKind  `json:"target_kind"`
	Disposition Disposition `json:"disposition"`
	Body        string      `json:"body"`
}

// Validate reports why r cannot be accepted, or nil. botOnly holds the
// snapshot's bot-only thread ids (nil for none); summaries never consult it.
// The enum rejects name no submitted value, like every Reject reason.
func (r ThreadReply) Validate(botOnly map[string]bool) *Reject {
	fs := []Field{{"target_id", r.TargetID}}
	// An empty body is legitimate for a non-declined disposition, but a body
	// that is present still gets the UTF-8 and size checks.
	if r.Disposition == DispositionDeclined || strings.TrimSpace(r.Body) != "" {
		fs = append(fs, Field{"body", r.Body})
	}
	if rej := CheckFields(fs...); rej != nil {
		return rej
	}
	if r.TargetKind != TargetThread && r.TargetKind != TargetSummary {
		return &Reject{Status: "invalid_target_kind", Reason: "target_kind must be thread or summary", Code: http.StatusBadRequest}
	}
	if !slices.Contains([]Disposition{DispositionAddressed, DispositionDeclined, DispositionNoResponseNeeded}, r.Disposition) {
		return &Reject{Status: "invalid_disposition", Reason: "disposition must be addressed, declined or no-response-needed", Code: http.StatusBadRequest}
	}
	if r.TargetKind == TargetThread && r.Disposition == DispositionAddressed && botOnly[r.TargetID] && strings.TrimSpace(r.Body) == "" {
		return &Reject{Status: "evidence_required", Reason: "an addressed disposition on a bot-only thread needs a body saying what was checked", Code: http.StatusBadRequest}
	}
	return nil
}

// IssueIntent is an issue-intent finding's one wire shape, end to end. Class
// and Concurrence are the Box's own claims: the host holds the allow-lists and
// daily budget, so neither promotes anything, nor applies Patch, alone.
type IssueIntent struct {
	Title       string   `json:"title"`
	Body        string   `json:"body"`
	Type        string   `json:"type"`
	DedupTerms  []string `json:"dedupTerms,omitempty"`
	Cites       []string `json:"cites,omitempty"`
	Metric      string   `json:"metric,omitempty"`
	Class       string   `json:"class,omitempty"`
	Concurrence string   `json:"concurrence,omitempty"`
	Patch       string   `json:"patch,omitempty"`
}

// PruneBlankDedupTerms returns i with every whitespace-only DedupTerms entry
// removed. Validate and the socket's Bytes/Hash both use it, so the carriers
// cannot drift on which terms survive.
func (i IssueIntent) PruneBlankDedupTerms() IssueIntent {
	i.DedupTerms = slices.DeleteFunc(slices.Clone(i.DedupTerms), func(t string) bool {
		return strings.TrimSpace(t) == ""
	})
	return i
}

// Validate checks the rules every carrier shares. Type stays optional here
// because the log carrier lets the Box omit it; the socket requires it via
// ValidateTypeRequired.
func (i IssueIntent) Validate() *Reject {
	return i.validate(false)
}

// ValidateTypeRequired is Validate plus a non-blank Type, for the socket
// route. Type joins the same field list so CheckFields' fault order holds.
func (i IssueIntent) ValidateTypeRequired() *Reject {
	return i.validate(true)
}

func (i IssueIntent) validate(typeRequired bool) *Reject {
	i = i.PruneBlankDedupTerms()
	fs := []Field{{"title", i.Title}, {"body", i.Body}}
	if i.Type != "" || typeRequired {
		fs = append(fs, Field{"type", i.Type})
	}
	for idx, term := range i.DedupTerms {
		fs = append(fs, Field{fmt.Sprintf("dedupTerms[%d]", idx), term})
	}
	for idx, cite := range i.Cites {
		fs = append(fs, Field{fmt.Sprintf("cites[%d]", idx), cite})
	}
	if i.Metric != "" {
		fs = append(fs, Field{"metric", i.Metric})
	}
	if i.Class != "" {
		fs = append(fs, Field{"class", i.Class})
	}
	if i.Concurrence != "" {
		fs = append(fs, Field{"concurrence", i.Concurrence})
	}
	if i.Patch != "" {
		fs = append(fs, Field{"patch", i.Patch})
	}
	if rej := CheckFields(fs...); rej != nil {
		return rej
	}
	if i.Class != "" && !ValidClass(i.Class) {
		return &Reject{Status: "invalid_class", Reason: "class " + ClassRule, Code: http.StatusBadRequest}
	}
	// The metric slug deliberately shares the class grammar (ClassRule).
	if i.Metric != "" && !ValidClass(i.Metric) {
		return &Reject{Status: "invalid_metric", Reason: "metric " + ClassRule, Code: http.StatusBadRequest}
	}
	if i.Patch != "" {
		if err := ValidateUnifiedDiff(i.Patch); err != nil {
			return &Reject{Status: "invalid_patch", Reason: err.Error(), Code: http.StatusBadRequest}
		}
	}
	return nil
}

// Receipt is an accept reply's payload.
type Receipt struct {
	Kind     Kind   `json:"kind"`
	Bytes    int    `json:"bytes"`
	Hash     string `json:"hash"`
	Sequence int    `json:"sequence"`
}

// Reject is a reject reply's payload plus the HTTP status. Reason stays one
// lower-case line that names no path, token, issue or field value: it crosses
// back into the Box, which must learn nothing about the host.
type Reject struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
	Code   int    `json:"-"`
}

// Field is one content field. Every field, title and type included, is
// bounded by MaxBodyBytes; otherwise a title is held only by MaxRequestBytes,
// thirteen times what any tracker accepts.
type Field struct {
	Name  string
	Value string
}

// CheckFields runs the content checks every carrier of a wire shape shares,
// in their pinned order -- empty, then UTF-8, then size -- across every
// field, so a signal wrong in two ways always reports the same fault.
func CheckFields(fs ...Field) *Reject {
	for _, f := range fs {
		if strings.TrimSpace(f.Value) == "" {
			return &Reject{Status: "empty", Reason: f.Name + " is empty", Code: http.StatusBadRequest}
		}
	}
	for _, f := range fs {
		if !utf8.ValidString(f.Value) {
			return InvalidUTF8Reject(f.Name)
		}
	}
	for _, f := range fs {
		if len(f.Value) > MaxBodyBytes {
			return &Reject{
				Status: "oversize",
				Reason: fmt.Sprintf("%s exceeds the %d-byte limit", f.Name, MaxBodyBytes),
				Code:   http.StatusRequestEntityTooLarge,
			}
		}
	}
	return nil
}

// InvalidUTF8Reject is the package's one invalid_utf8 reject: the caller
// names the offending field or, for a raw request body, a fixed token.
func InvalidUTF8Reject(what string) *Reject {
	return &Reject{Status: "invalid_utf8", Reason: what + " is not valid utf-8", Code: http.StatusBadRequest}
}

// Status reports what the buffer has accepted so far: kinds and hashes, never
// content.
type Status struct {
	Comment       *Receipt  `json:"comment,omitempty"`
	PRIntent      *Receipt  `json:"prIntent,omitempty"`
	IssueIntents  []Receipt `json:"issueIntents,omitempty"`
	ThreadReplies []Receipt `json:"threadReplies,omitempty"`
}

// MaxThreadReplyTargets caps distinct thread-reply target ids per run: the
// Box is untrusted, so an uncapped buffer is a host memory exhaustion path.
const MaxThreadReplyTargets = 128

// SupersedeByTarget returns list with item replacing the entry for its target
// id, or appended. ok is false when item names a new target and list already
// holds max entries. Both thread-reply carriers share it.
func SupersedeByTarget[T any](list []T, item T, targetID func(T) string, max int) (out []T, idx int, ok bool) {
	id := targetID(item)
	if i := slices.IndexFunc(list, func(o T) bool { return targetID(o) == id }); i >= 0 {
		list[i] = item
		return list, i, true
	}
	if len(list) >= max {
		return list, -1, false
	}
	return append(list, item), len(list), true
}
