package forge

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

// maxIssueTextBytes bounds the string IssueText returns: it reaches a Box
// through the runner's environment (OffArgvKeys, issue #3470), and execve
// bounds each environment string. The subject text and any rendered link
// chain share this one budget.
const maxIssueTextBytes = 64 * 1024

// issueTextCommentWindow bounds the trailing slice of comments IssueText
// renders, the last-10-comment snapshot every prompt fragment promises.
const issueTextCommentWindow = 10

// maxSiblingListBytes caps the open-sibling bullet list in ISSUE_TEXT, so a
// wide parent cannot crowd out the link chain that shares the 64 KiB budget.
const maxSiblingListBytes = 4 * 1024

// Comment is a single issue comment, normalized from an adapter's native shape.
type Comment struct {
	Author    string
	CreatedAt string
	Body      string
	// Minimized marks a comment a maintainer hid on the forge; IssueText leaves
	// it out of the transcript. Adapters that don't map moderation leave it
	// zero.
	Minimized       bool
	MinimizedReason string
	// Association is the author's GitHub author_association (OWNER, MEMBER,
	// COLLABORATOR, CONTRIBUTOR, NONE, ...), empty when the tracker cannot
	// attest the author's standing. A value outside KnownAssociation's
	// vocabulary arrives as "".
	Association string
	// Bot is true when the forge reports the author as an automated account.
	// Adapters that cannot tell leave it false.
	Bot bool
}

// CommentTrusted reports whether c's author is OWNER, MEMBER or COLLABORATOR,
// the check #382's vetted-transcript filter will apply. An empty Association
// (the tracker cannot attest standing) is untrusted: fail closed. Rationale:
// docs/reference.md#threat-model.
func CommentTrusted(c Comment) bool {
	switch c.Association {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

// KnownAssociation keeps an author_association from the vocabulary core
// understands; anything else becomes "", the no-standing value, rather than
// failing the read, so a Connector cannot mint trust with an invented value.
// It lives beside CommentTrusted so the two vocabularies cannot drift apart.
func KnownAssociation(a string) string {
	switch a {
	case "OWNER", "MEMBER", "COLLABORATOR", "CONTRIBUTOR", "FIRST_TIME_CONTRIBUTOR",
		"FIRST_TIMER", "MANNEQUIN", "NONE":
		return a
	}
	return ""
}

// CommentLister is the optional IssueTracker interface for adapters that can
// list an issue's comments, discovered via type assertion. The local adapter
// inlines its launcher- and Box-authored thread into the body instead, so
// this stays outside IssueTracker.
type CommentLister interface {
	// Comments returns issue num's comments, oldest first, the order IssueText
	// assumes when it takes the trailing window of the slice.
	Comments(num string) ([]Comment, error)
}

// Thread is an issue with its live comment window, as IssueThread returns it.
type Thread struct {
	Issue    Issue
	Comments []Comment
	// CommentsErr is the CommentLister failure, if any. Comments is then empty,
	// so a caller that serves the thread can say it is incomplete.
	CommentsErr error
}

// IssueThread reads issue num and, when t implements CommentLister, its last 10
// live comments, oldest first: the step IssueText renders and the Signal
// socket's issue read serves structured. A comments error lands in
// Thread.CommentsErr and on warn, never in the returned error, so losing the
// thread never fails a read the issue alone would have carried. Minimized
// comments are dropped (one warn line each) before the window is taken, so
// hidden ones cannot evict live ones.
func IssueThread(t IssueTracker, num string, warn io.Writer) (Thread, error) {
	iss, err := t.Issue(num)
	if err != nil {
		return Thread{}, err
	}
	cl, ok := As[CommentLister](t)
	if !ok {
		return Thread{Issue: iss}, nil
	}
	comments, cErr := cl.Comments(num)
	if cErr != nil {
		fmt.Fprintf(warn, "    ?? %s: comments unreadable: %v\n", refText(num), cErr)
		return Thread{Issue: iss, CommentsErr: cErr}, nil
	}
	comments = dropMinimized(comments, num, warn)
	if len(comments) > issueTextCommentWindow {
		comments = comments[len(comments)-issueTextCommentWindow:]
	}
	return Thread{Issue: iss, Comments: comments}, nil
}

// refText renders num as "#5" for a numeric number, or the bare key
// ("PROJ-5") for a tracker whose ids already name the project.
func refText(num string) string {
	if num != "" && strings.Trim(num, "0123456789") == "" {
		return "#" + num
	}
	return num
}

// IssueText renders issue num's body, its IssueThread comments under
// "## Comments", its native parent and open siblings under "## Parent and
// sibling issues" when t implements SubIssueReader, and num's transitive link
// chain under "## Linked issues" when t implements LinkedIssueLister. Only a
// t.Issue error is returned: losing any section never fails a dispatch the
// subject text alone would carry.
func IssueText(t IssueTracker, num string, warn io.Writer) (string, error) {
	th, err := IssueThread(t, num, warn)
	if err != nil {
		return "", err
	}
	text := th.Issue.Body
	if len(th.Comments) > 0 {
		var b strings.Builder
		b.WriteString(text)
		b.WriteString("\n\n## Comments\n\n")
		for _, c := range th.Comments {
			fmt.Fprintf(&b, "%s (%s): %s\n", c.Author, c.CreatedAt, c.Body)
		}
		text = b.String()
	}

	// No room left for a sibling or linked section.
	if len(text) > maxIssueTextBytes {
		return truncateIssueText(text), nil
	}

	si, sErr := SubIssuesOf(t, num)
	if sErr != nil {
		fmt.Fprintf(warn, "    ?? %s: siblings unreadable: %v\n", refText(num), sErr)
	} else {
		text += renderSubIssues(si, num, maxIssueTextBytes-len(text))
	}

	ll, ok := As[LinkedIssueLister](t)
	if !ok {
		return text, nil
	}
	links, lErr := ll.LinkedIssues(num)
	if lErr != nil || len(links) == 0 {
		return text, nil
	}
	// Backstop: renderLinkedIssues sizes itself to the budget, but a future
	// sizing mistake should degrade to the visible marker, not an overshoot.
	return truncateIssueText(text + renderLinkedIssues(links, maxIssueTextBytes-len(text))), nil
}

const subIssuesHeading = "\n\n## Parent and sibling issues\n\n"

// renderSubIssues renders si's parent and its open siblings other than num
// within budget bytes, or "" when there is no parent or the section does not
// fit. A parent with no open siblings still renders its line: the Box may want
// to read the parent. When open siblings exist but not even the "and N more"
// line fits, the whole section is dropped: a bare parent line would read as
// "no open siblings".
func renderSubIssues(si SubIssues, num string, budget int) string {
	if si.Parent == nil {
		return ""
	}
	out := subIssuesHeading + "Parent: " + subIssueLine(*si.Parent)
	if len(out) > budget {
		return ""
	}
	var lines []string
	for _, s := range si.Siblings {
		if s.State == IssueOpen && s.Number != num {
			lines = append(lines, "- "+subIssueLine(s))
		}
	}
	list := boundedList("", lines, min(maxSiblingListBytes, budget-len(out)-len(blockSep)))
	if list == "" {
		if len(lines) > 0 {
			return ""
		}
		return out
	}
	return out + blockSep + list
}

// subIssueLine renders an issue as "<ref> <title>".
func subIssueLine(i Issue) string {
	return refText(i.Number) + " " + i.Title
}

const linkedIssuesHeading = "\n\n## Linked issues\n\n"

// blockSep separates each top-level block (a rendered entry, the unresolved
// list, the omitted list) inside the "## Linked issues" section.
const blockSep = "\n\n"

// relationRank orders LinkBlockedBy ahead of LinkParent: a direct blocker is
// what stops num from proceeding now, so it earns budget priority over an
// informational parent link.
func relationRank(r LinkRelation) int {
	if r == LinkBlockedBy {
		return 0
	}
	return 1
}

// renderLinkedIssues renders links as the body of a "## Linked issues" section
// within budget bytes. An entry too big to fit is omitted whole and listed by
// ref, never cut mid-body. The heading, the unresolved list, and the worst
// case of every entry landing in the omitted list are reserved before bodies,
// so the section never ends over budget; a list that does not fit is cut line
// by line with the rest collapsed into an "and N more" line, or dropped if
// even that cannot fit.
func renderLinkedIssues(links []LinkedIssue, budget int) string {
	if budget <= len(linkedIssuesHeading) {
		return ""
	}
	budget -= len(linkedIssuesHeading)

	ordered := append([]LinkedIssue(nil), links...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Depth != ordered[j].Depth {
			return ordered[i].Depth < ordered[j].Depth
		}
		return relationRank(ordered[i].Relation) < relationRank(ordered[j].Relation)
	})

	var unresolved, resolved []LinkedIssue
	for _, l := range ordered {
		if l.Err != nil {
			unresolved = append(unresolved, l)
		} else {
			resolved = append(resolved, l)
		}
	}

	var unresolvedBlock string
	if len(unresolved) > 0 {
		lines := make([]string, len(unresolved))
		for i, l := range unresolved {
			lines[i] = fmt.Sprintf("- %s (%s of %s): %s", l.Ref, l.Relation, l.LinkedFrom, l.Err)
		}
		unresolvedBlock = boundedList("### Unresolved references\n\n", lines, budget-len(blockSep))
		if unresolvedBlock != "" {
			budget -= len(unresolvedBlock) + len(blockSep)
		}
	}

	// Reserve as if every resolvable entry ends up omitted, the worst case
	// admission can produce, before deciding which get rendered in full.
	omittedLines := make([]string, len(resolved))
	worstOmitted := 0
	if len(resolved) > 0 {
		worstOmitted += len("### Omitted for size\n\n") + len(blockSep)
	}
	for i, l := range resolved {
		omittedLines[i] = "- " + l.Ref
		worstOmitted += len(omittedLines[i]) + 1 // +1 for the '\n' joining bullets
	}
	entryBudget := budget - worstOmitted
	// remaining charges each admitted block in full, so what is left after
	// admission bounds the omitted list; entryBudget only gates admission.
	remaining := budget

	var blocks []string
	var omittedRefs []string
	for i, l := range resolved {
		block := renderLinkedEntry(l)
		// Net cost of promoting this entry from its reserved omitted-list
		// line to a full rendered block.
		netCost := len(block) + len(blockSep) - (len(omittedLines[i]) + 1)
		if netCost <= entryBudget {
			entryBudget -= netCost
			remaining -= len(block) + len(blockSep)
			blocks = append(blocks, block)
		} else {
			omittedRefs = append(omittedRefs, l.Ref)
		}
	}

	if unresolvedBlock != "" {
		blocks = append(blocks, unresolvedBlock)
	}
	if len(omittedRefs) > 0 {
		lines := make([]string, len(omittedRefs))
		for i, ref := range omittedRefs {
			lines[i] = "- " + ref
		}
		if omitted := boundedList("### Omitted for size\n\n", lines, remaining-len(blockSep)); omitted != "" {
			blocks = append(blocks, omitted)
		}
	}

	if len(blocks) == 0 {
		return ""
	}
	return linkedIssuesHeading + strings.Join(blocks, blockSep)
}

// boundedList renders heading plus lines joined by '\n', never longer than
// budget bytes. It keeps the longest prefix of lines that still leaves room for
// a "- … and N more" line counting the rest, and returns "" when no such
// prefix fits (not even a collapse line alone) or when lines is empty.
func boundedList(heading string, lines []string, budget int) string {
	n := len(lines)
	if n == 0 {
		return ""
	}
	render := func(k int) string {
		out := heading + strings.Join(lines[:k], "\n")
		if k < n {
			if k > 0 {
				out += "\n"
			}
			out += fmt.Sprintf("- … and %d more", n-k)
		}
		return out
	}
	if out := render(n); len(out) <= budget {
		return out
	}
	// Below n each kept line adds more bytes than the shrinking count saves,
	// so size grows with k and a binary search finds the longest fitting prefix.
	k := sort.Search(n, func(k int) bool { return len(render(k)) > budget })
	if k == 0 {
		return ""
	}
	return render(k - 1)
}

// renderLinkedEntry renders one resolved LinkedIssue as a heading, a status
// line built only from what the adapter recorded (nothing derived or invented),
// and the issue's body verbatim, which for the local adapter already carries
// its own "## Comments" section as plain body text.
func renderLinkedEntry(l LinkedIssue) string {
	var b strings.Builder
	b.WriteString("### ")
	b.WriteString(l.Ref)
	if l.Issue.Title != "" {
		b.WriteString(" — ")
		b.WriteString(l.Issue.Title)
	}
	fmt.Fprintf(&b, " (%s of %s)", l.Relation, l.LinkedFrom)

	b.WriteString("\n\nstatus: ")
	if l.Issue.State == IssueClosed {
		b.WriteString("closed")
	} else {
		b.WriteString("open")
	}
	if l.Issue.Landing != "" {
		b.WriteString(", landing: ")
		b.WriteString(l.Issue.Landing)
	}
	if l.Issue.Abandoned {
		b.WriteString(", abandoned")
	}

	if body := strings.TrimRight(l.Issue.Body, "\n"); body != "" {
		b.WriteString("\n\n")
		b.WriteString(body)
	}
	return b.String()
}

// truncateIssueText caps s at maxIssueTextBytes, cutting on a rune boundary so
// the tail cannot become a mangled half-rune, and appends a visible marker so
// an agent cannot mistake the cut for the issue simply having no more text.
func truncateIssueText(s string) string {
	if len(s) <= maxIssueTextBytes {
		return s
	}
	return cutOnRune(s, maxIssueTextBytes) + fmt.Sprintf("\n\n[truncated: issue text exceeded %dKB]\n", maxIssueTextBytes/1024)
}

// cutOnRune cuts s to at most n bytes, backing off any partial rune the cut
// leaves at the tail.
func cutOnRune(s string, n int) string {
	s = s[:n]
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size > 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

// dropMinimized returns comments without the minimized ones, in order, writing
// one line per drop to warn. It copies rather than filtering in place, so the
// adapter's slice is left untouched.
func dropMinimized(comments []Comment, num string, warn io.Writer) []Comment {
	live := make([]Comment, 0, len(comments))
	for _, c := range comments {
		if c.Minimized {
			warnMinimized(warn, num, "comment", c.Author, c.MinimizedReason)
			continue
		}
		live = append(live, c)
	}
	return live
}

func warnMinimized(warn io.Writer, num, kind, author, reason string) {
	if reason == "" {
		reason = "no reason"
	}
	fmt.Fprintf(warn, "    ?? %s: dropped minimized %s by %s (%s)\n", refText(num), kind, author, reason)
}
