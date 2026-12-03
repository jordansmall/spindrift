package local

import (
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
)

// hostPostedCommentHarness runs the host-posted-comment contract against a real
// LocalTracker over a temp issues directory.
type hostPostedCommentHarness struct {
	t   *testing.T
	dir string
	lt  *LocalTracker
}

func newHostPostedCommentHarness(t *testing.T) *hostPostedCommentHarness {
	t.Helper()
	dir := t.TempDir()
	return &hostPostedCommentHarness{t: t, dir: dir, lt: NewLocalTracker(dir, testLabels)}
}

func (h *hostPostedCommentHarness) Tracker() forge.IssueTracker { return h.lt }

func (h *hostPostedCommentHarness) SeedCommentTarget(failing bool) (num string) {
	if failing {
		return "no-such-issue"
	}
	writeLocalIssue(h.t, h.dir, "fix-thing", localIssue{
		frontmatter: localFrontmatter{Title: "Fix thing", State: testLabels.Dispatchable, Created: "2026-07-09T12:00:00Z"},
		body:        "## What to build\n\nDo the thing.\n",
	})
	return "fix-thing"
}

func (h *hostPostedCommentHarness) CommentPosted(num, body string) bool {
	iss, err := h.lt.Issue(num)
	if err != nil {
		h.t.Fatalf("Issue(%q): %v", num, err)
	}
	return strings.Contains(iss.Body, body)
}

func TestLocalTracker_HostPostedCommentContract(t *testing.T) {
	forgetest.RunHostPostedCommentContract(t, newHostPostedCommentHarness(t))
}
