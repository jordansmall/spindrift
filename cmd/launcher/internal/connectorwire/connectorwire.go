// Package connectorwire holds the wire records and text rules both Connector
// adapters (connectortracker and connectorforge) decode, so the issue-comment
// and review-comment trust paths share one decoder. Neither adapter may
// import the other; both import this package.
package connectorwire

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"spindrift.dev/launcher/internal/forge"
)

// CleanText reports whether s is non-empty and free of control characters, so
// text a Connector supplies cannot forge lines in a transcript or log.
func CleanText(s string) bool {
	return s != "" && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Comment mirrors the protocol's comment record.
type Comment struct {
	Author          string `json:"author"`
	CreatedAt       string `json:"createdAt"`
	Body            string `json:"body"`
	Minimized       bool   `json:"minimized"`
	MinimizedReason string `json:"minimizedReason"`
	Association     string `json:"association"`
	// ResearchMarker reports that the comment carries the research marker in
	// a side store; Body excludes it.
	ResearchMarker bool `json:"researchMarker"`
}

// ReviewComment mirrors the protocol's reviewComment: a comment that also
// reports whether its author is an automated account.
type ReviewComment struct {
	Comment
	Bot bool `json:"bot"`
}

// Check refuses a comment whose author or createdAt would corrupt a
// transcript. Its messages continue the caller's "comment N" prefix. An
// unknown Association is not refused; Core blanks it.
func (c Comment) Check() error {
	if !CleanText(c.Author) {
		return errors.New("has an empty or control-character author")
	}
	if _, err := time.Parse(time.RFC3339, c.CreatedAt); err != nil {
		return fmt.Errorf("has an unparseable createdAt %q", c.CreatedAt)
	}
	return nil
}

// Core maps the wire comment to core's. Association passes through
// forge.KnownAssociation, so a Connector cannot mint trust with an invented
// value. A ResearchMarker comment gets the marker line re-prefixed on both the
// issue and review paths.
func (c Comment) Core() forge.Comment {
	body := c.Body
	if c.ResearchMarker {
		body = forge.ResearchMarker + "\n" + body
	}
	return forge.Comment{
		Author:          c.Author,
		CreatedAt:       c.CreatedAt,
		Body:            body,
		Minimized:       c.Minimized,
		MinimizedReason: c.MinimizedReason,
		Association:     forge.KnownAssociation(c.Association),
	}
}

// Core is Comment.Core plus the Bot flag.
func (c ReviewComment) Core() forge.Comment {
	fc := c.Comment.Core()
	fc.Bot = c.Bot
	return fc
}
