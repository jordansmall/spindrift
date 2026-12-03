package forge

import (
	"iter"
	"regexp"
	"strings"
)

// repoQualifier is the "owner/repo" grammar of a qualified issue ref, shared by
// the body parser and ForeignRef so a parsed foreign ID always round-trips.
const repoQualifier = `[A-Za-z0-9_./-]+/[A-Za-z0-9_.-]+`

// urlHost is the [user@]host[:port] of a qualified URL. It stays inside a
// printable alphabet so a control byte cannot reach the operator's terminal through an
// ID, and "#" cannot split an ID's host from its issue number.
const urlHost = `[A-Za-z0-9.:@_-]+`

// QualifiedRef joins a repo path and an issue number into the ID ForeignRef
// splits: repo is "owner/repo" or "https://host/owner/repo".
func QualifiedRef(repo, num string) string { return repo + "#" + num }

// ForeignRef splits a Dependency ID ParseBlockerRefs emits for an issue in
// another repo, "owner/repo#N" or "https://host/owner/repo#N", into host, repo
// and N. host is empty for the short form (the tracker's own host). Every other
// ID (a bare number, a Jira key, a local slug) reports ok false.
func ForeignRef(id string) (host, repo, num string, ok bool) {
	m := foreignID.FindStringSubmatch(id)
	if m == nil {
		return "", "", "", false
	}
	return m[1], m[2], m[3], true
}

var (
	blockKeyword = regexp.MustCompile(`(?i)(?:depends on|blocked by)\s*:?\s*`)
	issueRef     = regexp.MustCompile(`#([0-9]+)`)
	// bulletRef also captures the optional "owner/repo" qualifier that issueRef
	// would drop, leaving a foreign ref indistinguishable from a bare "#N". The
	// qualifier takes the whole slash path so "x/o/r#9" is not read as "o/r#9".
	// It is deliberately looser than connectortracker's qualifiedRepo: a strict
	// qualifier would fail on a malformed "a//b#9" and fall back to a bare "#9",
	// collapsing onto the local issue.
	bulletRef = regexp.MustCompile(`(` + repoQualifier + `)?#([0-9]+)`)
	// The "https://" prefix keeps an other-host ID unambiguous against a nested
	// short-form path such as "group/sub/repo#8".
	foreignID = regexp.MustCompile(`^(?:https://(` + urlHost + `)/)?(` + repoQualifier + `)#([0-9]+)$`)
	// bulletIssueURL matches a bare issue or PR/MR URL or a Markdown link to one,
	// whole: a link's text ("#100") must not also yield a ref. Group 1 is the host,
	// group 2 the repo path, which on GitLab ends in "/-".
	bulletIssueURL  = regexp.MustCompile(`(?:\[[^\]]*\]\()?https?://(` + urlHost + `)/([A-Za-z0-9_./-]+?)/(?:issues|pulls?|merge_requests)/([0-9]+)(?:[/?#][^\s)]*)?\)?`)
	blockedByHeader = regexp.MustCompile(`(?i)^#+\s*blocked by\s*:?\s*$`)
	anyHeading      = regexp.MustCompile(`^#{1,6}(?:[ \t]|$)`)
	bulletItem      = regexp.MustCompile(`^[ \t]*[-*][ \t]*`)
	refListPrefix   = regexp.MustCompile(`^(?:#[0-9]+|[,/]|\s+|\band\b)+`)
	fenceDelimiter  = regexp.MustCompile("^(```+|~~~+)")
	inlineCodeSpan  = regexp.MustCompile("`[^`]*`")
	// In sentinelBullet a dash or colon may abut the word, but an ASCII
	// hyphen must have whitespace before it so "None-existent" is not read
	// as "None" plus a dash.
	sentinelBullet = regexp.MustCompile(`(?i)^(?:none|n/a)(?:\s*[—–:]\s*.*|\s+-\s*.*)?$`)
)

// IsFenceDelimiter reports whether line opens or closes a fenced code block.
// It does not recognise indented 4-space code blocks.
func IsFenceDelimiter(line string) bool {
	return fenceDelimiter.MatchString(line)
}

// UnfencedLines yields body's lines with trailing CRs stripped, skipping fenced
// code blocks, delimiter lines included. The toggle ignores fence char and
// length, so ~~~ closes a ``` block and an unclosed fence swallows the rest.
func UnfencedLines(body string) iter.Seq[string] {
	return func(yield func(string) bool) {
		inFence := false
		for _, rawLine := range strings.Split(body, "\n") {
			line := strings.TrimRight(rawLine, "\r")
			if IsFenceDelimiter(line) {
				inFence = !inFence
				continue
			}
			if !inFence && !yield(line) {
				return
			}
		}
	}
}

// StripInlineCode blanks out inline code spans in line, so the parsers do not
// read a trigger phrase or ref quoted inside backticks as a real declaration.
func StripInlineCode(line string) string {
	return inlineCodeSpan.ReplaceAllString(line, "")
}

// IsSentinelBullet reports whether content is a "no blockers" sentinel.
// ParseBlockerSlugs calls it too, so both grammars agree on what
// "no blockers" means.
func IsSentinelBullet(content string) bool {
	return sentinelBullet.MatchString(content)
}

// IsBlockedByHeader reports whether line is a "## Blocked by" section header.
// It trims line first, so an indented header still opens a section, while
// IsAnyHeading does not trim and so an indented heading never closes one.
// The asymmetry is deliberate; touches.go repeats it.
func IsBlockedByHeader(line string) bool {
	return blockedByHeader.MatchString(strings.TrimSpace(line))
}

// IsAnyHeading reports whether line is an unindented CommonMark ATX heading
// (one to six "#" then a space, tab or end of line), so "#6 is related" is
// not one. It does not trim line; see IsBlockedByHeader for what that implies.
func IsAnyHeading(line string) bool {
	return anyHeading.MatchString(line)
}

// IsBulletItem reports whether line is a "-" or "*" bullet list item.
func IsBulletItem(line string) bool {
	return bulletItem.MatchString(line)
}

// ExtractBulletContent strips the bullet prefix from line and trims whitespace.
func ExtractBulletContent(line string) string {
	return strings.TrimSpace(bulletItem.ReplaceAllString(line, ""))
}

// ParseBlockerRefs extracts blocker issue numbers from a body, both inline
// ("depends on #N", "blocked by #N") and under a "## Blocked by" header. An
// inline ref list ends at the first prose token, so prose that follows cannot
// add false blockers.
//
// A section bullet's "owner/repo#N" ref, issue URL or Markdown link to one
// yields N only when owner/repo is targetRepo (case-insensitively). Any other
// qualified ref, or any at all when targetRepo is empty, is returned in foreign as
// "owner/repo#N": N numbers an issue in another repo, not targetRepo's own.
//
// A URL on trackerHost reads exactly like the short form. A URL on any other
// host, or any URL when trackerHost is empty, is foreign as
// "https://host/owner/repo#N" even when its path is targetRepo's: the same path
// on another host is another repo, so it never collapses to a local number.
func ParseBlockerRefs(body, targetRepo, trackerHost string) (refs, foreign []string) {
	seen := map[string]bool{}
	add := func(dst *[]string, s string) {
		if !seen[s] {
			seen[s] = true
			*dst = append(*dst, s)
		}
	}
	addQualified := func(qual, n string) {
		if qual == "" || strings.EqualFold(qual, targetRepo) {
			add(&refs, n)
		} else {
			add(&foreign, QualifiedRef(qual, n))
		}
	}
	addURL := func(host, qual, n string) {
		if trackerHost != "" && SameHTTPSHost(host, trackerHost) {
			addQualified(qual, n)
		} else {
			add(&foreign, QualifiedRef("https://"+strings.ToLower(host)+"/"+qual, n))
		}
	}

	inSection := false
	for line := range UnfencedLines(body) {
		line = StripInlineCode(line)

		if IsBlockedByHeader(line) {
			inSection = true
			continue
		}
		if IsAnyHeading(line) {
			inSection = false
		}

		if inSection && IsBulletItem(line) {
			if IsSentinelBullet(ExtractBulletContent(line)) {
				continue
			}
			rest := bulletIssueURL.ReplaceAllStringFunc(line, func(u string) string {
				m := bulletIssueURL.FindStringSubmatch(u)
				addURL(m[1], strings.TrimSuffix(m[2], "/-"), m[3])
				return " "
			})
			for _, m := range bulletRef.FindAllStringSubmatch(rest, -1) {
				addQualified(m[1], m[2])
			}
		}

		remaining := line
		for {
			loc := blockKeyword.FindStringIndex(remaining)
			if loc == nil {
				break
			}
			after := remaining[loc[1]:]
			listStr := refListPrefix.FindString(after)
			for _, m := range issueRef.FindAllStringSubmatch(listStr, -1) {
				add(&refs, m[1])
			}
			remaining = after
		}
	}
	return refs, foreign
}

// ParseBlockerSlugs returns the filename slugs under body's "## Blocked by"
// section, the local tracker's dependency grammar. It reads only the
// description: comments are host-written on the agent's behalf and must not
// alter the declared blockers.
func ParseBlockerSlugs(body string) []string {
	body = Description(body)
	seen := map[string]bool{}
	var refs []string
	inSection := false
	for line := range UnfencedLines(body) {
		if IsBlockedByHeader(line) {
			inSection = true
			continue
		}
		if IsAnyHeading(line) {
			inSection = false
		}
		if inSection && IsBulletItem(line) {
			// Unlike ParseBlockerRefs, the sentinel check runs after
			// backtick-stripping, so a quoted "`None`" is a sentinel too; no
			// real slug is a quoted "None".
			slug := strings.Trim(ExtractBulletContent(line), "`")
			if IsSentinelBullet(slug) {
				continue
			}
			if slug != "" && !seen[slug] {
				seen[slug] = true
				refs = append(refs, slug)
			}
		}
	}
	return refs
}
