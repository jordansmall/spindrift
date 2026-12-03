package local

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
)

// localHostPostedCommentHarness runs the host-posted-comment contract against a real
// LocalTracker over a temp issues directory.
type localHostPostedCommentHarness struct {
	t   *testing.T
	dir string
	lt  *LocalTracker
}

func newLocalHostPostedCommentHarness(t *testing.T) *localHostPostedCommentHarness {
	t.Helper()
	dir := t.TempDir()
	writeLocalIssue(t, dir, "fix-thing", localIssue{
		frontmatter: localFrontmatter{Title: "Fix thing", State: testLabels.Dispatchable, Created: "2026-07-09T12:00:00Z"},
		body:        "## What to build\n\nDo the thing.\n",
	})
	return &localHostPostedCommentHarness{t: t, dir: dir, lt: NewLocalTracker(dir, testLabels)}
}

func (h *localHostPostedCommentHarness) Tracker() forge.IssueTracker { return h.lt }

func (h *localHostPostedCommentHarness) SeedCommentTarget(failing bool) (num string) {
	if failing {
		return "no-such-issue"
	}
	return "fix-thing"
}

// PostedComments reads the "## Comments" section as the "- " bullets
// forge.AppendComment writes for a single-line comment; the "---" form of a
// multi-line comment is not parsed, which the contract's bodies never need.
func (h *localHostPostedCommentHarness) PostedComments(num string) []string {
	iss, err := h.lt.Issue(num)
	if err != nil {
		h.t.Logf("Issue(%q): %v", num, err)
		return nil
	}
	thread := strings.TrimPrefix(iss.Body, forge.Description(iss.Body))
	var bodies []string
	for _, line := range strings.Split(thread, "\n") {
		if body, ok := strings.CutPrefix(line, "- "); ok {
			bodies = append(bodies, body)
		}
	}
	return bodies
}

func TestLocalTracker_HostPostedCommentContract(t *testing.T) {
	forgetest.RunHostPostedCommentContract(t, newLocalHostPostedCommentHarness(t))
}

// localIssueFilerHarness runs the issue-filer contract against a real
// LocalTracker. The failing case points the tracker at an issues directory
// that cannot be created, as it lies beneath a regular file.
type localIssueFilerHarness struct {
	dir, blocker string
	lt           *LocalTracker
}

func newLocalIssueFilerHarness(t *testing.T) *localIssueFilerHarness {
	t.Helper()
	root := t.TempDir()
	blocker := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "issues")
	return &localIssueFilerHarness{dir: dir, blocker: blocker, lt: NewLocalTracker(dir, testLabels)}
}

func (h *localIssueFilerHarness) IssueFilerTracker() forge.IssueTracker { return h.lt }

// SeedIssueFilerTarget repoints h.lt in place: the contract fetches the
// tracker before it seeds the input.
func (h *localIssueFilerHarness) SeedIssueFilerTarget(failing bool) (title, body string, labels []string) {
	if failing {
		h.lt.dir = filepath.Join(h.blocker, "issues")
		return "fail title", "fail body", nil
	}
	h.lt.dir = h.dir
	return "queued finding", "filed from review", []string{"agent-review-finding"}
}

func (h *localIssueFilerHarness) IssuePosted(title, body string, labels []string) bool {
	issues, err := h.lt.AllIssues()
	if err != nil {
		return false
	}
	for _, iss := range issues {
		if iss.Title == title && iss.Body == body && slices.Equal(iss.Labels, labels) {
			return true
		}
	}
	return false
}

func TestLocalTracker_IssueFilerContract(t *testing.T) {
	forgetest.RunIssueFilerContract(t, newLocalIssueFilerHarness(t))
}
