// Package signalsocket holds the in-memory buffer behind the Box's Signal
// socket (ADR 0052, issue #3724).
//
// Three rules shape every type here. The kind is the route, never a request
// field. Content is never destination: an issue number, label, branch or
// target is unrepresentable, not merely rejected. And the buffer never acts:
// the host posts, opens or files at settle, on its own terms.
//
// A Receipt describes the content and a Reject the verdict; the two are
// independent, so every Accept* method returns both on a reject. Sequence alone means "buffered": it stays
// zero on a reject.
package signalsocket

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"

	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/signalwire"
)

// DefaultMaxIssueIntents caps distinct issue intents per run when Config
// leaves MaxIssueIntents zero.
const DefaultMaxIssueIntents = 8

// TrackerReadFloor and TrackerReadsPerIntent size the issue reads and
// searches one Pass may make: the larger of the floor and the allowance
// times the Buffer's intent cap. The allowance covers the Filer's dedup
// fragment (six searches and three reads per finding) with retry headroom;
// the floor covers a Pass with few intents. Both keep one Box far below the
// launcher token's hourly budget.
const (
	TrackerReadFloor      = 300
	TrackerReadsPerIntent = 12
)

// Config configures a Buffer.
type Config struct {
	// Consumes is the set of kinds this Dispatch will actually consume at
	// settle. A kind outside it is refused on receipt rather than accepted
	// and silently dropped later.
	Consumes []signalwire.Kind
	// MaxIssueIntents caps distinct issue intents per run. Zero means
	// DefaultMaxIssueIntents.
	MaxIssueIntents int
	// BotOnly is the dispatch-time review snapshot's bot-only thread ids; an
	// addressed reply on one must carry a body.
	BotOnly map[string]bool
}

// Buffer holds one run's accepted signals. It is safe for concurrent use: the
// handler serves requests concurrently.
type Buffer struct {
	consumes   []signalwire.Kind
	maxIntents int
	botOnly    map[string]bool

	mu       sync.Mutex
	seq      int
	comment  *storedComment
	prIntent *storedPRIntent
	intents  []storedIssueIntent
	// threadReplies is keyed by content.TargetID, one entry per target.
	threadReplies []storedThreadReply
}

type storedComment struct {
	content signalwire.Comment
	receipt signalwire.Receipt
}

type storedPRIntent struct {
	content signalwire.PRIntent
	receipt signalwire.Receipt
}

type storedThreadReply struct {
	content signalwire.ThreadReply
	receipt signalwire.Receipt
}

type storedIssueIntent struct {
	content signalwire.IssueIntent
	receipt signalwire.Receipt
}

// New returns an empty Buffer for cfg.
func New(cfg Config) *Buffer {
	maxIntents := cfg.MaxIssueIntents
	if maxIntents <= 0 {
		maxIntents = DefaultMaxIssueIntents
	}
	return &Buffer{consumes: slices.Clone(cfg.Consumes), maxIntents: maxIntents, botOnly: cfg.BotOnly}
}

// MaxTrackerReads is the issue reads and searches a Pass may make. The intent
// cap scales it because each intent is a finding the Filer dedups.
func (b *Buffer) MaxTrackerReads() int {
	return max(TrackerReadFloor, TrackerReadsPerIntent*b.maxIntents)
}

// AcceptComment validates c and replaces any comment already buffered.
func (b *Buffer) AcceptComment(c signalwire.Comment) (signalwire.Receipt, *signalwire.Reject) {
	partial := signalwire.Receipt{
		Kind:  signalwire.KindComment,
		Bytes: len(c.Body),
		Hash:  contentHash(signalwire.KindComment, c.Body),
	}
	if rej := b.checkKind(signalwire.KindComment); rej != nil {
		return partial, rej
	}
	if rej := signalwire.CheckFields(signalwire.Field{Name: "body", Value: c.Body}); rej != nil {
		return partial, rej
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.receipt(partial.Kind, partial.Bytes, partial.Hash)
	b.comment = &storedComment{content: c, receipt: r}
	return r, nil
}

// AcceptPRIntent validates p and replaces any PR intent already buffered.
func (b *Buffer) AcceptPRIntent(p signalwire.PRIntent) (signalwire.Receipt, *signalwire.Reject) {
	partial := signalwire.Receipt{
		Kind:  signalwire.KindPRIntent,
		Bytes: len(p.Title) + len(p.Body),
		Hash:  contentHash(signalwire.KindPRIntent, p.Title, p.Body),
	}
	if rej := b.checkKind(signalwire.KindPRIntent); rej != nil {
		return partial, rej
	}
	if rej := p.Validate(); rej != nil {
		return partial, rej
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.receipt(partial.Kind, partial.Bytes, partial.Hash)
	b.prIntent = &storedPRIntent{content: p, receipt: r}
	return r, nil
}

// AcceptIssueIntent validates i and appends it. A repeat identical once blank
// dedup terms are pruned returns the stored receipt, sequence included,
// without growing the list, so a Box retrying a signal whose receipt it never
// saw gets no duplicate issue, spends no cap, and is never told a sequence
// Status() does not list.
func (b *Buffer) AcceptIssueIntent(i signalwire.IssueIntent) (signalwire.Receipt, *signalwire.Reject) {
	// The relay path (settle/dedup.go's splitDedupTerms) drops a blank term
	// and files normally, so the socket must not reject one: prune first,
	// before Bytes/Hash and validation.
	i = i.PruneBlankDedupTerms()

	// One field list feeds both Bytes and Hash, so a field added to the intent
	// cannot reach one and miss the other (issue #6083). Each list is
	// count-framed so a term moved between Cites and DedupTerms, or a field
	// appended later, cannot reproduce another intent's hash.
	values := []string{i.Title, i.Body, i.Type, i.Class, i.Concurrence, i.Patch, i.Metric}
	total := 0
	for _, v := range values {
		total += len(v)
	}
	for _, list := range [][]string{i.Cites, i.DedupTerms} {
		values = append(values, strconv.Itoa(len(list)))
		for _, v := range list {
			total += len(v)
			values = append(values, v)
		}
	}
	partial := signalwire.Receipt{
		Kind:  signalwire.KindIssueIntent,
		Bytes: total,
		Hash:  contentHash(signalwire.KindIssueIntent, values...),
	}
	if rej := b.checkKind(signalwire.KindIssueIntent); rej != nil {
		return partial, rej
	}
	if rej := i.ValidateTypeRequired(); rej != nil {
		return partial, rej
	}
	if _, ok := doctor.FindingTypeLabels[i.Type]; !ok {
		return partial, &signalwire.Reject{
			Status: "invalid_type",
			Reason: "type is not one of the supported issue-intent types",
			Code:   http.StatusBadRequest,
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	h := partial.Hash
	if idx := slices.IndexFunc(b.intents, func(s storedIssueIntent) bool { return s.receipt.Hash == h }); idx >= 0 {
		return b.intents[idx].receipt, nil
	}
	if len(b.intents) >= b.maxIntents {
		return partial, &signalwire.Reject{
			Status: "intent_cap",
			Reason: fmt.Sprintf("this dispatch accepts at most %d issue intents", b.maxIntents),
			Code:   http.StatusTooManyRequests,
		}
	}
	r := b.receipt(signalwire.KindIssueIntent, partial.Bytes, h)
	b.intents = append(b.intents, storedIssueIntent{content: i, receipt: r})
	return r, nil
}

// AcceptThreadReply validates r and stores it under its target id, replacing
// any earlier disposition for that target in place so the read-back keeps each
// target's first-arrival position.
func (b *Buffer) AcceptThreadReply(r signalwire.ThreadReply) (signalwire.Receipt, *signalwire.Reject) {
	partial := signalwire.Receipt{
		Kind:  signalwire.KindThreadReply,
		Bytes: len(r.TargetID) + len(r.TargetKind) + len(r.Disposition) + len(r.Body),
		Hash:  contentHash(signalwire.KindThreadReply, r.TargetID, string(r.TargetKind), string(r.Disposition), r.Body),
	}
	if rej := b.checkKind(signalwire.KindThreadReply); rej != nil {
		return partial, rej
	}
	if rej := r.Validate(b.botOnly); rej != nil {
		return partial, rej
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	targetID := func(o storedThreadReply) string { return o.content.TargetID }
	replies, i, ok := signalwire.SupersedeByTarget(b.threadReplies, storedThreadReply{content: r}, targetID, signalwire.MaxThreadReplyTargets)
	if !ok {
		return partial, &signalwire.Reject{
			Status: "thread_reply_cap",
			Reason: fmt.Sprintf("this dispatch accepts dispositions for at most %d distinct review items", signalwire.MaxThreadReplyTargets),
			Code:   http.StatusTooManyRequests,
		}
	}
	// The receipt is minted only once the cap passes, so a rejected reply
	// burns no sequence number.
	rc := b.receipt(partial.Kind, partial.Bytes, partial.Hash)
	replies[i].receipt = rc
	b.threadReplies = replies
	return rc, nil
}

// Comment returns the buffered comment, if any.
func (b *Buffer) Comment() (signalwire.Comment, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.comment == nil {
		return signalwire.Comment{}, false
	}
	return b.comment.content, true
}

// PRIntent returns the buffered PR intent, if any.
func (b *Buffer) PRIntent() (signalwire.PRIntent, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.prIntent == nil {
		return signalwire.PRIntent{}, false
	}
	return b.prIntent.content, true
}

// IssueIntents returns the buffered issue intents in accept order.
func (b *Buffer) IssueIntents() []signalwire.IssueIntent {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]signalwire.IssueIntent, 0, len(b.intents))
	for _, s := range b.intents {
		out = append(out, s.content)
	}
	return out
}

// ThreadReplies returns the latest buffered disposition per target id, in the
// order each target first arrived. It is nil when none are buffered, and on a
// nil Buffer (a Dispatch with no socket).
func (b *Buffer) ThreadReplies() []signalwire.ThreadReply {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []signalwire.ThreadReply
	for _, s := range b.threadReplies {
		out = append(out, s.content)
	}
	return out
}

// Status reports the kinds and hashes accepted so far.
func (b *Buffer) Status() signalwire.Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	var st signalwire.Status
	if b.comment != nil {
		r := b.comment.receipt
		st.Comment = &r
	}
	if b.prIntent != nil {
		r := b.prIntent.receipt
		st.PRIntent = &r
	}
	for _, s := range b.intents {
		st.IssueIntents = append(st.IssueIntents, s.receipt)
	}
	for _, s := range b.threadReplies {
		st.ThreadReplies = append(st.ThreadReplies, s.receipt)
	}
	return st
}

// receipt stamps the next buffer-wide sequence number. Callers hold b.mu.
func (b *Buffer) receipt(k signalwire.Kind, bytes int, h string) signalwire.Receipt {
	b.seq++
	return signalwire.Receipt{Kind: k, Bytes: bytes, Hash: h, Sequence: b.seq}
}

func (b *Buffer) checkKind(k signalwire.Kind) *signalwire.Reject {
	if slices.Contains(b.consumes, k) {
		return nil
	}
	return &signalwire.Reject{
		Status: "kind_not_consumed",
		Reason: "this dispatch does not consume " + string(k) + " signals",
		Code:   http.StatusConflict,
	}
}

// contentHash content-hashes a signal, domain-separated by kind and
// length-framed per field, so neither two kinds nor two ways of splitting the
// same bytes across fields can collide. A caller passing more than one
// variable-length list must precede each with its element count, or the
// boundary between the lists is lost.
func contentHash(k signalwire.Kind, values ...string) string {
	h := sha256.New()
	writeFramed(h, string(k))
	for _, v := range values {
		writeFramed(h, v)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func writeFramed(h io.Writer, s string) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(s)))
	_, _ = h.Write(n[:])
	_, _ = h.Write([]byte(s))
}
