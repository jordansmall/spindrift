package alertsdigest

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/forge"
)

// Why an alert needs a decision. The slug is the wire value in an Item; the
// digest renders its description.
const (
	ReasonNew        = "new"
	ReasonPastGrace  = "past-grace"
	ReasonFixFailing = "fix-pr-failing"
	ReasonFixGone    = "fix-pr-gone"
	ReasonResurfaced = "finding-closed"
)

var reasonText = map[string]string{
	ReasonNew:        "a new alert, with no Fix PR to wait for",
	ReasonPastGrace:  "no Fix PR past the grace period",
	ReasonFixFailing: "its Fix PR's checks are failing",
	ReasonFixGone:    "its recorded Fix PR is gone while the alert is open",
	ReasonResurfaced: "its finding was closed while the alert stayed open",
}

// Item is one alert that needs a decision and why.
type Item struct {
	Alert  forge.SecurityAlert
	Reason string
}

// Drop is an item Render refused, for the caller to log. ID is quoted: it is
// untrusted and may be the very field that failed validation.
type Drop struct {
	ID     string
	Reason string
	// Rendered marks an alert that is still in the digest and only lost its
	// footer link, not one Render refused.
	Rendered bool
}

// Rendered is the digest and what the caller needs to act on it.
type Rendered struct {
	Text string
	// IDs are the alert ids a finding may cite, in render order.
	IDs     []string
	Dropped []Drop
	// Links maps a rendered alert's id to its forge URL, for the host to put in
	// a finding's body. The URL never enters Text; an alert whose URL fails
	// validLink has no entry.
	Links map[string]string
	// Severities maps a rendered alert's id to its severity, "" when the forge
	// reports none. Render has validated it against the fixed set, and it is the
	// forge's, never the Box's.
	Severities map[string]string
}

const maxDropIDBytes = 80

// maxMessageBytes caps a code alert's analysis message in the digest.
const maxMessageBytes = 1024

const truncatedMarker = " [truncated]"

// kindText is the digest wording of an alert kind: its heading and the line
// that stands for an empty digest.
var kindText = map[string]struct{ heading, empty string }{
	forge.AlertKindDependency: {"# Dependency alerts needing a decision", "No dependency alert needs a decision."},
	forge.AlertKindCode:       {"# Code scanning alerts needing a decision", "No code scanning alert needs a decision."},
}

// Render writes the digest of items, all of the given alert kind. Items failing
// Validate, of another kind, naming an unknown reason, or repeating an earlier
// id are dropped, never rendered. Rendered alerts are ordered by severity
// (critical first) then id, so the digest does not depend on the order the
// forge listed them.
func Render(kind string, items []Item) Rendered {
	var out Rendered
	text, ok := kindText[kind]
	seen := map[string]bool{}
	var keep []Item
	for _, it := range items {
		err := Validate(it.Alert)
		if err == nil && (!ok || it.Alert.Kind != kind) {
			err = errors.New("alert kind differs from the digest's")
		}
		if err == nil && reasonText[it.Reason] == "" {
			err = errors.New("unknown reason")
		}
		if err == nil && seen[it.Alert.ID] {
			err = errors.New("duplicate alert id")
		}
		if err != nil {
			out.Dropped = append(out.Dropped, Drop{ID: quoteID(it.Alert.ID), Reason: err.Error()})
			continue
		}
		seen[it.Alert.ID] = true
		keep = append(keep, it)
	}
	sort.SliceStable(keep, func(i, j int) bool {
		ri, rj := SeverityRank(keep[i].Alert.Severity), SeverityRank(keep[j].Alert.Severity)
		if ri != rj {
			return ri < rj
		}
		return keep[i].Alert.ID < keep[j].Alert.ID
	})

	var b strings.Builder
	if len(keep) == 0 {
		b.WriteString(text.empty + "\n")
		out.Text = b.String()
		return out
	}
	b.WriteString(text.heading + "\n\n")
	b.WriteString("Each section's anchor is its alert id; a finding about an alert must cite that id.\n")
	for _, it := range keep {
		a := it.Alert
		out.IDs = append(out.IDs, a.ID)
		if out.Severities == nil {
			out.Severities = map[string]string{}
		}
		out.Severities[a.ID] = a.Severity
		switch {
		case validLink(a.URL):
			if out.Links == nil {
				out.Links = map[string]string{}
			}
			out.Links[a.ID] = a.URL
		case a.URL != "":
			out.Dropped = append(out.Dropped, Drop{ID: quoteID(a.ID), Reason: "URL unusable, left out of the finding footer", Rendered: true})
		}
		fmt.Fprintf(&b, "\n## Alert %s\n\n", a.ID)
		fmt.Fprintf(&b, "- needs a decision: %s\n", reasonText[it.Reason])
		fmt.Fprintf(&b, "- severity: %s\n", orNone(a.Severity))
		if d := a.Dependency; d != nil {
			fmt.Fprintf(&b, "- ecosystem: %s\n", d.Ecosystem)
			fmt.Fprintf(&b, "- package: %s\n", d.Package)
			fmt.Fprintf(&b, "- manifest: %s\n", d.ManifestPath)
			fmt.Fprintf(&b, "- vulnerable range: %s\n", d.VulnerableRange)
			fmt.Fprintf(&b, "- patched version: %s\n", orNone(d.PatchedVersion))
			fmt.Fprintf(&b, "- advisory: %s\n", d.AdvisoryID)
			fmt.Fprintf(&b, "- weaknesses: %s\n", orNone(strings.Join(d.WeaknessIDs, ", ")))
			if pr := d.FixPR; pr != nil {
				fmt.Fprintf(&b, "- fix PR: #%s (checks %s)\n", pr.Number, pr.Checks)
			}
		} else {
			c := a.Code
			fmt.Fprintf(&b, "- tool: %s\n", c.Tool)
			fmt.Fprintf(&b, "- rule: %s\n", c.RuleID)
			fmt.Fprintf(&b, "- path: %s\n", c.Path)
			fmt.Fprintf(&b, "- line: %d\n", c.Line)
			fmt.Fprintf(&b, "- message: %s\n", orNone(cleanMessage(c.Message)))
		}
	}
	out.Text = b.String()
	return out
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func quoteID(id string) string {
	if len(id) > maxDropIDBytes {
		id = id[:maxDropIDBytes]
	}
	return strconv.Quote(id)
}

// cleanMessage flattens and caps a code alert's analysis message. It is the one
// free-text field the forge controls and the Box reads it as prompt input, so
// it is sanitised rather than rejected: control and format characters (line
// breaks, ANSI escapes, bidi overrides) become a single space, which leaves it
// one line that cannot open a heading or a section of its own.
func cleanMessage(m string) string {
	out := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if breaksLine(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, m)), " ")
	if len(out) <= maxMessageBytes {
		return out
	}
	cut := maxMessageBytes
	for !utf8.RuneStart(out[cut]) {
		cut--
	}
	return strings.TrimSpace(out[:cut]) + truncatedMarker
}
