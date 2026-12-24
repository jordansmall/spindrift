package settle

import (
	"errors"
	"fmt"
	"strings"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/passmanifest"
)

// TextSource records where Open's returned PR title/body came from.
type TextSource int

const (
	// TextSourceUnknown is the zero value every Open error return carries.
	// It stays distinct from TextSourceIntent so an error is never misread
	// as text the box's own PR-intent line supplied.
	TextSourceUnknown TextSource = iota
	TextSourceIntent
	TextSourceReconstructed
	TextSourceDefault
)

// Fallback selects Open's behavior when the Box's own PR-intent line is
// missing or malformed.
type Fallback int

const (
	FallbackNone Fallback = iota
	FallbackReconstruct
	FallbackDefault
)

// ErrNoPRIntent is Open's sentinel for FallbackNone, and for
// FallbackReconstruct when reconstruction also fails. blockHandoff posts its
// text verbatim to an operator, so it carries no "settle:" package prefix.
var ErrNoPRIntent = errors.New("no usable PR-intent line found in the box's log")

// errRelayBundle lets callers tell Open's RelayBundle failure from a
// draft-PR-create failure with errors.Is instead of matching message text.
var errRelayBundle = errors.New("relay bundle failed")

// relayFailureParkable reports an exhausted relay of a bundle still in the
// outbox, which `spindrift recover` can retry; a missing bundle or a wiring
// error leaves nothing recover can fix.
func relayFailureParkable(err error) bool {
	return errors.Is(err, errRelayBundle) && !errors.Is(err, forge.ErrBundleNotFound)
}

// errCreateDraftPR is the CreateDraftPR analog of errRelayBundle.
var errCreateDraftPR = errors.New("draft PR create failed")

// Mediation coordinates the host-mediated relay-then-create-PR hand-off: relay
// the bundle, read the PR intent, apply the closes-ref, then create or adopt
// the draft PR, all behind Open.
type Mediation struct {
	it         forge.IssueTracker
	forgeRow   backend.Descriptor
	trackerRow backend.Descriptor
	outboxDir  func(num string) string
	baseBranch string

	// onOpen receives each PR URL Open resolves, latching the host-proven PR at
	// its source for every hand-off path. Nil outside mediationFor.
	onOpen func(url string)

	// adoptedOwn is set when Open returned created=false for a PR the host's own
	// earlier create attempt made, not a pre-existing one (issue #5173). Never
	// reset: a Mediation is single-use (mediationFor builds a fresh one per Open).
	adoptedOwn bool

	br  forge.BundleRelay
	dpc forge.DraftPRCreator
	bcs forge.BundleCommitSubjects
}

// capsFor resolves num's capabilities from num's own cf (ADR 0033), not
// s.cfg.Capabilities, which was resolved once against New's cf and is wrong
// for every other num; only its descriptors are config-time and safe to reuse.
func (s *Settle) capsFor(num string) forge.Capabilities {
	return forge.ResolveCapabilities(s.cfForNum(num), s.it, s.cfg.Capabilities.ForgeDescriptor, s.cfg.Capabilities.TrackerDescriptor)
}

// mediationFor resolves num's own Code Forge and builds the branch and
// Mediation every host-mediated hand-off call site shares.
func (s *Settle) mediationFor(num string, gen uint64) (branch string, m *Mediation) {
	caps := s.capsFor(num)
	m = NewMediation(caps, s.it, s.cfg.OutboxDir, s.cfg.BaseBranch)
	// Wrapped here, not in NewMediation, so Open and relayBlockedWork's direct
	// relay share one retry policy (issue #4649), as does the draft-PR create
	// (issue #5146).
	m.br = s.retryingRelay(num, gen, m.br)
	m.dpc = s.retryingDraftPR(num, gen, m.dpc, caps.PRForge, func() { m.adoptedOwn = true })
	m.onOpen = func(url string) { s.latchPR(num, url) }
	return s.agentBranch(num), m
}

// NewMediation builds a Mediation from caps' relay and PR-creating fields
// (issue #2945) rather than asserting them from cf itself.
func NewMediation(caps forge.Capabilities, it forge.IssueTracker, outboxDir func(num string) string, baseBranch string) *Mediation {
	m := &Mediation{it: it, forgeRow: caps.ForgeDescriptor, trackerRow: caps.TrackerDescriptor, outboxDir: outboxDir, baseBranch: baseBranch}
	m.br, m.dpc, m.bcs = caps.BundleRelay, caps.DraftPRCreator, caps.BundleCommitSubjects
	return m
}

// Open relays num's finished branch out of the outbox and opens or adopts a
// draft PR on it, taking title/body from result's PR-intent line or, per
// fallback, from the branch's commits or an issue-derived default.
func (m *Mediation) Open(num, branch string, result dispatch.Result, fallback Fallback) (url string, created bool, source TextSource, err error) {
	if m.br == nil {
		return "", false, TextSourceUnknown, errors.New("settle: Code Forge does not implement forge.BundleRelay")
	}
	if m.dpc == nil {
		return "", false, TextSourceUnknown, errors.New("settle: Code Forge does not implement forge.DraftPRCreator")
	}
	if m.outboxDir == nil {
		return "", false, TextSourceUnknown, errors.New("settle: Config.OutboxDir is unset but the Code Forge implements forge.BundleRelay")
	}

	if err := m.br.RelayBundle(m.outboxDir(num), branch); err != nil {
		return "", false, TextSourceUnknown, fmt.Errorf("%w: %w", errRelayBundle, err)
	}

	title, body, foundIntent := parsePRIntent(result)
	source = TextSourceIntent
	if !foundIntent {
		switch fallback {
		case FallbackReconstruct:
			var rerr error
			title, body, rerr = m.reconstructPRText(num, branch)
			if rerr != nil {
				return "", false, TextSourceUnknown, fmt.Errorf("%w: reconstructing from the relayed branch's commits also failed: %w", ErrNoPRIntent, rerr)
			}
			source = TextSourceReconstructed
		case FallbackDefault:
			title, body = m.defaultAdoptPRText(num)
			source = TextSourceDefault
		default: // FallbackNone
			return "", false, TextSourceUnknown, ErrNoPRIntent
		}
	}
	body = closeOnlyOwnIssue(body, num, m.forgeRow, m.trackerRow)
	// One decoration site for all three text sources (issue #3244), so none of
	// them can silently lose the delta line or the dropped-delta notice.
	body = withLandDeltaContext(body, result.Passes)

	url, created, err = m.dpc.CreateDraftPR(title, body, m.baseBranch, branch)
	if err != nil {
		return "", false, TextSourceUnknown, fmt.Errorf("%w: %w", errCreateDraftPR, err)
	}
	if m.onOpen != nil && url != "" {
		m.onOpen(url)
	}
	return url, created, source, nil
}

// droppedDeltaNotice leads the body of a PR opened after the bounded delta
// review blocked the land pass's post-approval changes (issue #8549): the
// body below it still comes from the land pass, which wrote it for changes
// this PR no longer carries.
const droppedDeltaNotice = "The bounded delta review blocked the land pass's post-approval changes, so they were dropped: this PR carries the approved commit rebased onto the base. The description below, written by the land pass, may mention changes this PR does not contain. The delta review's findings are in the run's outcome note, posted to the issue when possible."

// withLandDeltaContext adds passes' land-delta context to body. Normally that
// is the one-liner appended after it (issue #3244); when the delta review
// blocked the delta and the approved commit landed instead (issue #8549), that
// delta is not in the PR, so the line becomes part of a notice prepended to
// body. A manifest from a Box built before either field existed adds nothing
// and must still produce a byte-identical PR body.
func withLandDeltaContext(body string, passes []passmanifest.Entry) string {
	line := landDeltaLine(passes)
	if passmanifest.ApprovedCommitLanded(passes) {
		notice := droppedDeltaNotice
		if line != "" {
			notice += "\n\nDropped changes: " + line
		}
		if strings.TrimSpace(body) == "" {
			return notice
		}
		return notice + "\n\n" + body
	}
	if line == "" {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return line
	}
	return body + "\n\n" + line
}

// landDeltaLine returns the sanitized land-delta line for passes' land entry,
// or "" when none carries one. It picks the last entry with a non-nil
// LandDelta because the manifest is Box-authored advisory evidence (issue
// #2983), so neither a single land entry nor a fixed position is guaranteed.
func landDeltaLine(passes []passmanifest.Entry) string {
	idx := -1
	for i := range passes {
		if passes[i].LandDelta != nil {
			idx = i
		}
	}
	if idx == -1 {
		return ""
	}
	return sanitizeLandDeltaLine(passes[idx].LandDelta.Summary())
}

// sanitizeLandDeltaLine defends against a hand-written manifest.json whose
// Delta.Reason is arbitrary Box text (issue #3244): collapsing newlines stops
// forged PR-body sections, and defusing stops a smuggled closing reference.
func sanitizeLandDeltaLine(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	return defuseClosingKeywords(s)
}

// reconstructPRText builds a title/body for num's already-relayed branch from
// its own commits, when no usable PR-intent line survived.
func (m *Mediation) reconstructPRText(num, branch string) (title, body string, err error) {
	if m.bcs == nil {
		return "", "", errors.New("settle: Code Forge does not implement forge.BundleCommitSubjects")
	}
	subjects, err := m.bcs.CommitSubjects(m.outboxDir(num), m.baseBranch, branch)
	if err != nil {
		return "", "", err
	}
	if len(subjects) == 0 {
		return "", "", errors.New("relayed branch carries no commits to reconstruct a PR description from")
	}

	var b strings.Builder
	b.WriteString("Reconstructed host-side: the box's log carried no usable PR-intent line, so this description was derived from the relayed branch's own commits.\n\nCommits:\n")
	for _, subject := range subjects {
		b.WriteString("- ")
		b.WriteString(defuseClosingKeywords(subject))
		b.WriteString("\n")
	}
	// The title goes back raw: GitHub's closing-keyword scanner reads only a
	// PR's body, so defusing the title would mangle it for no safety gain.
	return subjects[0], strings.TrimRight(b.String(), "\n"), nil
}

// defaultAdoptPRText builds the title/body Open uses under FallbackDefault.
// The title prefers the issue's own title, falling back to a generic one when
// the lookup fails or the title is blank.
func (m *Mediation) defaultAdoptPRText(num string) (title, body string) {
	title = fmt.Sprintf("Adopt agent work for #%s", num)
	if iss, err := m.it.Issue(num); err == nil && strings.TrimSpace(iss.Title) != "" {
		title = iss.Title
	}
	body = "Auto-adopted PR for the relayed agent branch: the run's driver self-reported success but its outcome line was missing or degraded to the synthetic backstop (ADR 0036/0039); this PR was opened host-side from the relayed outbox bundle."
	return title, body
}
