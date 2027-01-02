package settle

import (
	"fmt"
	"strings"
)

// buildFiledIssuesSection renders filed's entries as a "## Filed issues"
// Markdown list. A failed filing, or a non-http(s) URL that would be a dead
// link, degrades to a bullet so a human notices; an Unusable filing's bullet
// says the issue exists, so nobody refiles it.
func buildFiledIssuesSection(filed []filedIntent) string {
	lines := make([]string, 0, len(filed))
	for _, f := range filed {
		// A skip was never posted (issue #3609), so it renders no bullet.
		if f.Skipped {
			continue
		}
		title := markdownInlineText(f.Title)
		if f.Unusable {
			lines = append(lines, fmt.Sprintf("- **%s** (filed, but the tracker returned an unusable URL — do not refile; find it on the tracker) — %s", title, markdownInlineText(f.Body)))
			continue
		}
		if f.Failed {
			lines = append(lines, fmt.Sprintf("- **%s** (filing failed) — %s", title, markdownInlineText(f.Body)))
			continue
		}
		if strings.HasPrefix(f.URL, "http://") || strings.HasPrefix(f.URL, "https://") {
			lines = append(lines, fmt.Sprintf("- [%s](%s)", title, f.URL))
			continue
		}
		lines = append(lines, fmt.Sprintf("- **%s** — %s", title, f.URL))
	}
	if len(lines) == 0 {
		return ""
	}
	return "## Filed issues\n\n" + strings.Join(lines, "\n")
}

// buildSkippedIssuesSection renders filed's Skipped entries as a "## Skipped
// (deduplicated)" Markdown list, "" when none: without it a reader cannot tell
// "deduplicated" from "never filed".
func buildSkippedIssuesSection(filed []filedIntent) string {
	lines := make([]string, 0, len(filed))
	for _, f := range filed {
		if !f.Skipped {
			continue
		}
		title := markdownInlineText(f.Title)
		ref := markdownInlineText(f.DupRef)
		lines = append(lines, fmt.Sprintf("- **%s** — already tracked: %s", title, ref))
	}
	if len(lines) == 0 {
		return ""
	}
	// The lead must hold for an open or closed finding (issue #3873) and
	// for this run's own peer.
	lead := "These findings matched an already-filed issue — open, closed, or one this run filed itself — and were not filed again."
	return "## Skipped (deduplicated)\n\n" + lead + "\n\n" + strings.Join(lines, "\n")
}

// buildVerdictCommentSections joins the filed and skipped renderers, in that
// order, blank-line separated, for the verdict-comment call site to append
// as one block. Returns "" when neither has anything to render.
func buildVerdictCommentSections(filed []filedIntent) string {
	sections := make([]string, 0, 2)
	if s := buildFiledIssuesSection(filed); s != "" {
		sections = append(sections, s)
	}
	if s := buildSkippedIssuesSection(filed); s != "" {
		sections = append(sections, s)
	}
	return strings.Join(sections, "\n\n")
}

// firstLine truncates s at its first line break, LF or CR (CommonMark treats a
// lone CR as a line ending). A finding's Body rendered whole could break out
// of the Markdown bullet and inject arbitrary markup.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// markdownLinkTextEscaper escapes backslashes and brackets in a single pass,
// so the backslashes it adds before brackets are not re-escaped.
var markdownLinkTextEscaper = strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]")

// escapeMarkdownLinkText escapes the backslashes and brackets in s. A raw
// backslash before a bracket would escape the escaping backslash and re-open
// the bracket as a live link.
func escapeMarkdownLinkText(s string) string {
	return markdownLinkTextEscaper.Replace(s)
}

// markdownInlineText renders an agent-authored value inside a Markdown bullet:
// it cuts s at its first line break, then escapes backslashes and brackets.
func markdownInlineText(s string) string {
	return escapeMarkdownLinkText(firstLine(s))
}
