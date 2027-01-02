package waves

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
)

// LabelClaimer is the Claimer that moves an issue from Dispatchable to
// InProgress through the tracker's labels. A refused claim is commented on the
// issue once per unchanged refusal; the memo is per process.
type LabelClaimer struct {
	it              forge.IssueTracker
	label           string
	inProgressLabel string

	// mu guards refused: wave mode calls Claim from concurrent goroutines.
	mu sync.Mutex
	// refused maps an issue number to the refusal text last posted for it.
	refused map[string]string
}

// NewLabelClaimer constructs a LabelClaimer bound to the given tracker.
func NewLabelClaimer(it forge.IssueTracker, label, inProgressLabel string) *LabelClaimer {
	return &LabelClaimer{it: it, label: label, inProgressLabel: inProgressLabel, refused: map[string]string{}}
}

// Claim moves the issue from Dispatchable to InProgress. The caller must
// treat a non-nil error as a skip, not a fatal error, because a stale
// listing racing a concurrent claimant fails here routinely.
func (c *LabelClaimer) Claim(num string) error {
	if err := c.it.TransitionState(num, forge.Dispatchable, forge.InProgress); err != nil {
		// ErrAlreadyClaimed means another claimant already won this issue, not
		// a failure, so the "??" warning line would be noise.
		if !errors.Is(err, forge.ErrAlreadyClaimed) {
			fmt.Fprintf(os.Stderr, "    ?? #%s: could not claim (%s -> %s): %v\n", num, c.label, c.inProgressLabel, err)
		}
		c.commentRefusalOnce(num, err)
		return err
	}
	c.mu.Lock()
	delete(c.refused, num)
	c.mu.Unlock()
	return nil
}

// commentRefusalOnce posts err on the issue when it differs from the refusal
// last posted for num. The memo entry is reserved before the post, so
// concurrent claims comment once without the lock spanning the network call,
// and released if the post fails.
func (c *LabelClaimer) commentRefusalOnce(num string, err error) {
	var refusal *forge.TransitionRefusedError
	if !errors.As(err, &refusal) {
		return
	}
	text := refusal.Error()
	c.mu.Lock()
	if c.refused[num] == text {
		c.mu.Unlock()
		return
	}
	c.refused[num] = text
	c.mu.Unlock()
	if _, cerr := forge.CommentRefusal(c.it, num, err); cerr != nil {
		c.mu.Lock()
		if c.refused[num] == text {
			delete(c.refused, num)
		}
		c.mu.Unlock()
	}
}

// claimIssue takes the per-issue lock, then runs trackerClaim. The lock comes
// first so a live holder is skipped without touching the tracker; a failed
// trackerClaim releases the lock, leaving it free and no marker behind.
func claimIssue(f *dispatch.Factory, num string, trackerClaim func(string) error) (*dispatch.Claim, error) {
	c, err := f.Claim(num)
	if err != nil {
		return nil, err
	}
	if err := trackerClaim(num); err != nil {
		c.Release()
		return nil, err
	}
	return c, nil
}

// claimSkipLine renders the line a caller prints when Claim fails and it moves
// on. ErrAlreadyClaimed is not a failure, so it gets a quieter message;
// ErrIssueClaimed, checked first, means another launcher holds the issue lock.
func claimSkipLine(num string, err error) string {
	if errors.Is(err, dispatch.ErrIssueClaimed) {
		return fmt.Sprintf("    ~~ #%s already in flight; skipping (live run continues)\n", num)
	}
	if errors.Is(err, forge.ErrAlreadyClaimed) {
		return fmt.Sprintf("    ~~ #%s skipped: already claimed\n", num)
	}
	return fmt.Sprintf("    ~~ #%s claim failed; skipping (%v)\n", num, err)
}
