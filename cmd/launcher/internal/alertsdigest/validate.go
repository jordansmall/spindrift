// Package alertsdigest renders the Security digest: the dependency alerts that
// need a decision, from host-validated structured fields only. The Box reads
// the digest as prompt input, so every field it carries is checked against a
// tight expected shape first; a record failing validation is dropped for the
// caller to log, never rendered (ADR 0083). It takes the canonical
// forge.SecurityAlert, which carries no advisory prose.
package alertsdigest

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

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
)

// rangeRE admits a comma-separated list of version constraints and nothing
// else: a free-text range would carry a forge-controlled sentence into the
// prompt. The 128-byte cap is checked in Validate, as RE2 has no lookahead.
var rangeRE = func() *regexp.Regexp {
	const constraint = `(?:(?:<=|>=|!=|~>|<|>|=|~|\^) ?)?(?:v?[0-9]|\*)[A-Za-z0-9.+_*-]*`
	return regexp.MustCompile(`^` + constraint + `(?: ?, ?` + constraint + `)*$`)
}()

const maxRangeLen = 128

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
func Validate(a forge.SecurityAlert) error {
	if a.Kind != forge.AlertKindDependency || a.Dependency == nil {
		return errors.New("not a dependency alert")
	}
	if a.Severity != "" && !slices.Contains(severities, a.Severity) {
		return errors.New("severity outside the fixed set")
	}
	d := a.Dependency
	checks := []struct {
		field string
		re    *regexp.Regexp
		val   string
	}{
		{"id", idRE, a.ID},
		{"ecosystem", ecosystemRE, d.Ecosystem},
		{"package", packageRE, d.Package},
		{"vulnerable range", rangeRE, d.VulnerableRange},
		{"advisory id", advisoryRE, d.AdvisoryID},
	}
	for _, c := range checks {
		if !c.re.MatchString(c.val) {
			return fmt.Errorf("%s has an unexpected shape", c.field)
		}
	}
	if len(d.VulnerableRange) > maxRangeLen {
		return errors.New("vulnerable range has an unexpected shape")
	}
	if err := validManifestPath(d.ManifestPath); err != nil {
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

// validManifestPath accepts only a clean repo-relative path. The character
// class already bars backslashes and control characters, so what remains is
// escaping the repo.
func validManifestPath(p string) error {
	if !manifestRE.MatchString(p) || path.IsAbs(p) || path.Clean(p) != p || p == "." {
		return errors.New("manifest path is not a clean repo-relative path")
	}
	for _, el := range strings.Split(p, "/") {
		if el == ".." {
			return errors.New("manifest path escapes the repo")
		}
	}
	return nil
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
