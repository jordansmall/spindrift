// Package alertsdigest renders the Security digest: the dependency or code
// alerts that need a decision, from host-validated structured fields only. The
// Box reads the digest as prompt input, so every field it carries is checked
// against a tight expected shape first; a record failing validation is dropped
// for the caller to log, never rendered (ADR 0083). It takes the canonical
// forge.SecurityAlert, which carries no advisory prose; a code alert's analysis
// message, the one free-text field, is sanitised and capped at render.
package alertsdigest

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"spindrift.dev/launcher/internal/forge"
)

var (
	idRE        = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	ecosystemRE = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	packageRE   = regexp.MustCompile(`^[A-Za-z0-9@/:._+-]{1,214}$`)
	manifestRE  = regexp.MustCompile(`^[A-Za-z0-9@/._+-]{1,256}$`)
	versionRE   = regexp.MustCompile(`^[A-Za-z0-9.+_-]{1,64}$`)
	advisoryRE  = regexp.MustCompile(`^(GHSA(-[23456789cfghjmpqrvwx]{4}){3}|CVE-[0-9]{4}-[0-9]{4,7})$`)
	weaknessRE  = regexp.MustCompile(`^CWE-[0-9]{1,5}$`)
	prNumberRE  = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	// ruleRE and toolRE fit code scanning rule ids (go/sql-injection) and tool
	// names (CodeQL, Semgrep OSS); the tool may carry spaces, the rule may not.
	ruleRE = regexp.MustCompile(`^[A-Za-z0-9@/:._+-]{1,128}$`)
	toolRE = regexp.MustCompile(`^[A-Za-z0-9 ._+-]{1,64}$`)
)

// rangeRE admits a comma-separated list of version constraints and nothing
// else: a free-text range would carry a forge-controlled sentence into the
// prompt. The 128-byte cap is checked in Validate, as RE2 has no lookahead.
var rangeRE = func() *regexp.Regexp {
	const constraint = `(?:(?:<=|>=|!=|~>|<|>|=|~|\^) ?)?(?:v?[0-9]|\*)[A-Za-z0-9.+_*-]*`
	return regexp.MustCompile(`^` + constraint + `(?: ?, ?` + constraint + `)*$`)
}()

const maxRangeLen = 128

// maxPathBytes is Linux PATH_MAX, generous on purpose: a dropped alert is never
// filed. A longer path is no riskier, as it stays one line either way.
const maxPathBytes = 4096

// maxLine bounds a code alert's line number.
const maxLine = 10_000_000

// maxWeaknesses bounds a record's weakness list so one alert cannot crowd the
// digest.
const maxWeaknesses = 16

// severities are the fixed severity names an alert may report, highest first;
// the unreported "" is not one of them.
var severities = []string{"critical", "high", "medium", "low"}

// Severities returns the fixed severity names, highest first.
func Severities() []string { return slices.Clone(severities) }

// SeverityRank orders severities, 0 the highest. "" (the Connector contract's
// unreported severity) and a name outside the fixed set rank last, below every
// named severity.
func SeverityRank(severity string) int {
	if i := slices.Index(severities, severity); i >= 0 {
		return i
	}
	return len(severities)
}

// Highest returns the highest-ranked of the given severities, "" for none.
// An unreported or unknown severity is outranked by any named one.
func Highest(sevs ...string) string {
	best := ""
	for i, s := range sevs {
		if i == 0 || SeverityRank(s) < SeverityRank(best) {
			best = s
		}
	}
	return best
}

// AtOrAboveFloor reports whether an alert of the given severity is at or above
// floor, one of Severities or "" for every severity.
func AtOrAboveFloor(severity, floor string) bool {
	return floor == "" || SeverityRank(severity) <= SeverityRank(floor)
}

// Validate reports why a is not safe to render, or nil. Its messages never echo
// the offending value: the value is untrusted and the message reaches a log.
// The code alert's Message is not checked here: it is free text by nature, so
// Render sanitises it instead.
func Validate(a forge.SecurityAlert) error {
	switch {
	case a.Kind == forge.AlertKindDependency && a.Dependency != nil && a.Code == nil:
	case a.Kind == forge.AlertKindCode && a.Code != nil && a.Dependency == nil:
	default:
		return errors.New("not a dependency or code alert")
	}
	if a.Severity != "" && !slices.Contains(severities, a.Severity) {
		return errors.New("severity outside the fixed set")
	}
	if !idRE.MatchString(a.ID) {
		return errors.New("id has an unexpected shape")
	}
	if a.Code != nil {
		return validCode(a.Code)
	}
	return validDependency(a.Dependency)
}

type shapeCheck struct {
	field string
	re    *regexp.Regexp
	val   string
}

// checkShapes reports the first check whose value misses its pattern.
func checkShapes(cs ...shapeCheck) error {
	for _, c := range cs {
		if !c.re.MatchString(c.val) {
			return fmt.Errorf("%s has an unexpected shape", c.field)
		}
	}
	return nil
}

func validCode(c *forge.AlertCode) error {
	if err := checkShapes(
		shapeCheck{"rule id", ruleRE, c.RuleID},
		shapeCheck{"tool", toolRE, c.Tool},
	); err != nil {
		return err
	}
	if err := validRepoPath("code path", c.Path); err != nil {
		return err
	}
	if c.Line < 1 || c.Line > maxLine {
		return errors.New("line is outside 1 to the cap")
	}
	return nil
}

func validDependency(d *forge.AlertDependency) error {
	if err := checkShapes(
		shapeCheck{"ecosystem", ecosystemRE, d.Ecosystem},
		shapeCheck{"package", packageRE, d.Package},
		shapeCheck{"vulnerable range", rangeRE, d.VulnerableRange},
		shapeCheck{"advisory id", advisoryRE, d.AdvisoryID},
		shapeCheck{"manifest path", manifestRE, d.ManifestPath},
	); err != nil {
		return err
	}
	if len(d.VulnerableRange) > maxRangeLen {
		return errors.New("vulnerable range has an unexpected shape")
	}
	if err := validRepoPath("manifest path", d.ManifestPath); err != nil {
		return err
	}
	if d.PatchedVersion != "" && !versionRE.MatchString(d.PatchedVersion) {
		return errors.New("patched version has an unexpected shape")
	}
	if len(d.WeaknessIDs) > maxWeaknesses {
		return errors.New("too many weakness ids")
	}
	for _, w := range d.WeaknessIDs {
		if !weaknessRE.MatchString(w) {
			return errors.New("weakness id has an unexpected shape")
		}
	}
	if d.FixPR != nil {
		return ValidFixPR(d.FixPR)
	}
	return nil
}

// ValidFixPR reports why pr is not safe to render or record, or nil. The Butler
// checks it before acting on a raw alert, so a Fix PR is never deferred to, or
// persisted, on a shape Validate would drop.
func ValidFixPR(pr *forge.AlertFixPR) error {
	if !prNumberRE.MatchString(pr.Number) {
		return errors.New("fix PR number has an unexpected shape")
	}
	switch pr.Checks {
	case forge.FixChecksPassing, forge.FixChecksFailing, forge.FixChecksPending:
		return nil
	}
	return errors.New("fix PR checks outside the fixed set")
}

// validRepoPath keeps a path inside the repo and on one line, so it cannot
// open a digest heading (render.go renders the code path as "- path: %s" and
// the dependency manifest as "- manifest: %s"). It sets no character class: a
// source path may hold brackets, spaces and non-ASCII names. Inline Markdown
// (backticks, `#`, brackets) is accepted on purpose, as on one list-item line
// it cannot open a heading or section. Only runes that break the line or
// reorder how it displays are refused.
func validRepoPath(field, p string) error {
	if p == "" || p == "." || path.IsAbs(p) || path.Clean(p) != p ||
		!utf8.ValidString(p) || len(p) > maxPathBytes {
		return fmt.Errorf("%s is not a clean repo-relative path", field)
	}
	for _, r := range p {
		if breaksLine(r) {
			return fmt.Errorf("%s is not a clean repo-relative path", field)
		}
	}
	for _, el := range strings.Split(p, "/") {
		if el == ".." {
			return fmt.Errorf("%s escapes the repo", field)
		}
	}
	return nil
}

// breaksLine reports a rune that can split a line or reorder its display:
// control, format, and line or paragraph separators.
func breaksLine(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// maxLinkBytes bounds a URL written into a finding's footer.
const maxLinkBytes = 512

// validLink reports whether u is safe to write into an issue body a human
// reads: an https URL with a host, no userinfo, and nothing a markdown or HTML
// renderer could take for structure.
func validLink(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil || len(u) > maxLinkBytes {
		return false
	}
	for _, r := range u {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune("<>\"'`\\()[]{}|^", r) {
			return false
		}
	}
	return true
}
