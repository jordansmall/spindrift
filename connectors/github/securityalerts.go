package main

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

// rawAlert decodes only the fields core renders. Advisory prose (summary,
// description) is deliberately absent: it is attacker-influenced text, and a
// field never decoded cannot reach a prompt.
type rawAlert struct {
	Number     int    `json:"number"`
	CreatedAt  string `json:"created_at"`
	HTMLURL    string `json:"html_url"`
	Dependency struct {
		Package struct {
			Ecosystem string `json:"ecosystem"`
			Name      string `json:"name"`
		} `json:"package"`
		ManifestPath string `json:"manifest_path"`
	} `json:"dependency"`
	Advisory struct {
		GHSAID string `json:"ghsa_id"`
		CWEs   []struct {
			ID string `json:"cwe_id"`
		} `json:"cwes"`
		Severity string `json:"severity"`
	} `json:"security_advisory"`
	Vulnerability struct {
		VulnerableRange string `json:"vulnerable_version_range"`
		FirstPatched    *struct {
			Identifier string `json:"identifier"`
		} `json:"first_patched_version"`
	} `json:"security_vulnerability"`
}

// severity is core's four-level vocabulary: GitHub's "moderate" is medium and
// anything unrecognised is unreported.
func severity(s string) string {
	switch s = strings.ToLower(s); s {
	case "critical", "high", "medium", "low":
		return s
	case "moderate":
		return "medium"
	}
	return ""
}

func (r rawAlert) alert() forge.SecurityAlert {
	d := &forge.AlertDependency{
		Ecosystem:       r.Dependency.Package.Ecosystem,
		Package:         r.Dependency.Package.Name,
		ManifestPath:    r.Dependency.ManifestPath,
		VulnerableRange: r.Vulnerability.VulnerableRange,
		AdvisoryID:      r.Advisory.GHSAID,
		WeaknessIDs:     []string{},
	}
	if r.Vulnerability.FirstPatched != nil {
		d.PatchedVersion = r.Vulnerability.FirstPatched.Identifier
	}
	for _, c := range r.Advisory.CWEs {
		d.WeaknessIDs = append(d.WeaknessIDs, c.ID)
	}
	return forge.SecurityAlert{
		ID:         strconv.Itoa(r.Number),
		Kind:       "dependency",
		Severity:   severity(r.Advisory.Severity),
		CreatedAt:  r.CreatedAt,
		URL:        r.HTMLURL,
		Dependency: d,
	}
}

// rawCodeAlert decodes only the fields core renders. Rule prose (description,
// full_description, help) is absent for the same reason as rawAlert's advisory
// text. Severity comes from the rule's security_severity_level alone: the
// rule's own `severity` (none/note/warning/error) is a different scale.
type rawCodeAlert struct {
	Number    int    `json:"number"`
	CreatedAt string `json:"created_at"`
	HTMLURL   string `json:"html_url"`
	Rule      struct {
		ID                    string `json:"id"`
		SecuritySeverityLevel string `json:"security_severity_level"`
	} `json:"rule"`
	Tool struct {
		Name string `json:"name"`
	} `json:"tool"`
	Instance struct {
		Location struct {
			Path      string `json:"path"`
			StartLine int    `json:"start_line"`
		} `json:"location"`
		Message struct {
			Text string `json:"text"`
		} `json:"message"`
	} `json:"most_recent_instance"`
}

func (r rawCodeAlert) alert() forge.SecurityAlert {
	return forge.SecurityAlert{
		ID:        strconv.Itoa(r.Number),
		Kind:      "code",
		Severity:  severity(r.Rule.SecuritySeverityLevel),
		CreatedAt: r.CreatedAt,
		URL:       r.HTMLURL,
		Code: &forge.AlertCode{
			RuleID:  r.Rule.ID,
			Tool:    r.Tool.Name,
			Path:    r.Instance.Location.Path,
			Line:    r.Instance.Location.StartLine,
			Message: r.Instance.Message.Text,
		},
	}
}

// securityAlerts serves forge.securityAlerts from Dependabot and code scanning
// alerts; secret scanning is never read.
func securityAlerts(t forge.Target, kind string) ([]forge.SecurityAlert, error) {
	switch kind {
	case "dependency":
	case "code":
		return codeAlerts(t)
	default:
		return nil, connector.Errorf(connector.Permanent, "unknown security alert kind %q", kind)
	}
	raw, err := dependabotAlerts(t)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	prs, err := openDependabotPRs(t)
	if err != nil {
		return nil, err
	}
	// One PR may fix several alerts; read its checks once.
	checked := map[int]string{}
	out := make([]forge.SecurityAlert, 0, len(raw))
	for _, r := range raw {
		a := r.alert()
		if n := fixPRFor(prs, r.Dependency.ManifestPath, r.Dependency.Package.Ecosystem, r.Dependency.Package.Name); n > 0 {
			state, ok := checked[n]
			if !ok {
				if state, err = fixPRChecks(t, n); err != nil {
					return nil, err
				}
				checked[n] = state
			}
			a.Dependency.FixPR = &forge.AlertFixPR{Number: strconv.Itoa(n), Checks: state}
		}
		out = append(out, a)
	}
	return out, nil
}

// dependabotAlerts reads every open alert. The endpoint is cursor-paged: the
// next page's `after` rides the Link header, and it deprecates `page=`.
func dependabotAlerts(t forge.Target) ([]rawAlert, error) {
	base := forgePath(t, "/dependabot/alerts?state=open&per_page="+strconv.Itoa(pageSize))
	var all []rawAlert
	err := connector.Pages(maxPages, "", func(after string) (string, bool, error) {
		reqPath := base
		if after != "" {
			reqPath += "&after=" + url.QueryEscape(after)
		}
		var page []rawAlert
		resp, err := send("GET", t.API, reqPath, nil, &page)
		if err != nil {
			return "", false, alertReadError(resp, err, dependencyWords)
		}
		all = append(all, page...)
		link, _ := connector.ResponseHeader("Link")
		next := nextCursor(link)
		return next, next != "", nil
	})
	return all, err
}

// codeAlerts reads every open code scanning alert on the default branch: with
// no `ref`, GitHub answers for it. A repo with no analysis answers 404, which
// here means the feature is not enabled; the dependency read keeps its 404 as
// not-found.
func codeAlerts(t forge.Target) ([]forge.SecurityAlert, error) {
	base := forgePath(t, "/code-scanning/alerts?state=open&per_page="+strconv.Itoa(pageSize)+"&page=")
	var out []forge.SecurityAlert
	err := connector.Pages(maxPages, 1, func(page int) (int, bool, error) {
		var raw []rawCodeAlert
		resp, err := send("GET", t.API, base+strconv.Itoa(page), nil, &raw)
		if err != nil {
			if resp.Status == 404 {
				return 0, false, connector.Errorf(connector.NotEnabled, "%s: %w", codeWords.notEnabled, err)
			}
			return 0, false, alertReadError(resp, err, codeWords)
		}
		for _, r := range raw {
			out = append(out, r.alert())
		}
		return page + 1, len(raw) >= pageSize, nil
	})
	return out, err
}

// nextCursor is the `after` cursor of a Link header's rel="next" entry, "" when
// there is none.
func nextCursor(link string) string {
	for _, part := range strings.Split(link, ",") {
		target, params, _ := strings.Cut(part, ";")
		if !strings.Contains(params, `rel="next"`) {
			continue
		}
		u, err := url.Parse(strings.Trim(strings.TrimSpace(target), "<>"))
		if err != nil {
			return ""
		}
		return u.Query().Get("after")
	}
	return ""
}

// alertWords is what a refused alert read tells the operator to fix. The host
// prints Connector error text verbatim and names no forge product, so the
// product wording lives here, ahead of the raw error: the host truncates long
// text.
type alertWords struct{ permission, notEnabled string }

var (
	dependencyWords = alertWords{
		permission: `the token may not read Dependabot alerts: grant the "Dependabot alerts" repository permission (read)`,
		notEnabled: "Dependabot alerts are not enabled on this repository",
	}
	codeWords = alertWords{
		permission: `the token may not read code scanning alerts: grant the "Code scanning alerts" repository permission (read)`,
		notEnabled: "code scanning is not set up on this repository",
	}
)

// alertReadError classes a refused alert read. A 403 that is not a rate limit
// is either the feature being off (GitHub says so in its message) or the token
// lacking the permission; send has already reclassed a rate-limited one.
func alertReadError(resp connector.Response, err error, w alertWords) error {
	if resp.Status != 403 || rateLimited(err) {
		return err
	}
	var msg struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(resp.Body, &msg)
	m := strings.ToLower(msg.Message)
	if strings.Contains(m, "disabled") || strings.Contains(m, "not available") ||
		strings.Contains(m, "not enabled") || strings.Contains(m, "must be enabled") {
		return connector.Errorf(connector.NotEnabled, "%s: %w", w.notEnabled, err)
	}
	return connector.Errorf(connector.PermissionDenied, "%s: %w", w.permission, err)
}

// dependabotPR is the slice of a REST pull request that Fix PR matching reads.
type dependabotPR struct {
	Number int `json:"number"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		Ref string `json:"ref"`
	} `json:"head"`
}

// openDependabotPRs lists the open PRs Dependabot opened, by author and branch.
func openDependabotPRs(t forge.Target) ([]dependabotPR, error) {
	var out []dependabotPR
	err := pages(t.API, forgePath(t, "/pulls?state=open&per_page="+strconv.Itoa(pageSize)), func(page []dependabotPR) bool {
		for _, p := range page {
			if _, ok := dependabotBranch(p.Head.Ref); ok && p.User.Login == "dependabot[bot]" {
				out = append(out, p)
			}
		}
		return false
	})
	return out, err
}

// dependabotBranch is the part of a Dependabot branch after
// dependabot/<manager>/, ok false when ref is not one.
func dependabotBranch(ref string) (rest string, ok bool) {
	after, ok := strings.CutPrefix(ref, "dependabot/")
	if !ok {
		return "", false
	}
	_, rest, ok = strings.Cut(after, "/")
	return rest, ok
}

var (
	// nameSanitizer is how dependabot-core spells a dependency name in a branch.
	nameSanitizer  = strings.NewReplacer(":", "-", "[", "-", "]", "-", "@", "")
	branchInvalid  = regexp.MustCompile(`[^A-Za-z0-9/\-_.(){}]`)
	branchDotRuns  = regexp.MustCompile(`\.{2,}`)
	branchSlashRun = regexp.MustCompile(`/{2,}`)
)

// sanitizeBranch applies dependabot-core's branch-name sanitising.
func sanitizeBranch(ref string) string {
	ref = branchInvalid.ReplaceAllString(ref, "")
	ref = strings.ReplaceAll(ref, "/.", "/dot-")
	ref = branchDotRuns.ReplaceAllString(ref, ".")
	return branchSlashRun.ReplaceAllString(ref, "/")
}

// versionFollows reports whether rest is prefix then a version. The digit keeps
// "lodash-es-4.0.0" from being a branch of "lodash".
func versionFollows(rest, prefix string) bool {
	v, ok := strings.CutPrefix(rest, prefix)
	return ok && v != "" && v[0] >= '0' && v[0] <= '9'
}

// fixPRFor is the highest-numbered PR among those that bump pkg for
// manifestPath, 0 for none. A branch is
// dependabot/<manager>/[<job dir>/]<name>-<version>, and a job's directory is
// exact, so only the manifest's own directory matches; an Actions job at the
// repo root also covers .github/workflows. The manager segment is not matched:
// an alert ecosystem maps to several of them, so a same-named package of
// another ecosystem in the same directory can match, as can a root
// "@web/lodash" against "web/" plus "lodash".
//
// Known misses: grouped updates, a custom pull-request-branch-name separator, a
// root job bumping a nested manifest (Maven child poms, Gradle subprojects, pip
// requirements/*.txt), a target-branch job's extra segment, and any branch
// whose version does not start with a digit right after "<name>-", such as a
// multi-dependency security update or an Actions bump to a letter-led SHA.
func fixPRFor(prs []dependabotPR, manifestPath, ecosystem, pkg string) int {
	dir := path.Dir(strings.Trim(manifestPath, "/"))
	if dir == "." {
		dir = ""
	}
	prefixes := []string{branchPrefix(dir, pkg)}
	if ecosystem == "actions" && dir == ".github/workflows" {
		prefixes = append(prefixes, branchPrefix("", pkg))
	}
	best := 0
	for _, p := range prs {
		rest, ok := dependabotBranch(p.Head.Ref)
		if !ok || p.Number <= best {
			continue
		}
		for _, prefix := range prefixes {
			if versionFollows(rest, prefix) {
				best = p.Number
				break
			}
		}
	}
	return best
}

// branchPrefix is the branch text before the version for a job directory dir
// and dependency name, as dependabot-core spells it.
func branchPrefix(dir, name string) string {
	joined := path.Join(strings.ReplaceAll(dir, " ", "-"), nameSanitizer.Replace(name)) + "-"
	// The leading "/" makes sanitizeBranch rewrite a leading "." as it does after any "/".
	return strings.TrimPrefix(sanitizeBranch("/"+joined), "/")
}

// fixPRChecks folds the PR's rollup into core's three states.
func fixPRChecks(t forge.Target, number int) (string, error) {
	r, err := checks(t, strconv.Itoa(number))
	if err != nil {
		return "", err
	}
	switch r.State {
	case "SUCCESS":
		return "passing", nil
	case "FAILURE", "ERROR":
		return "failing", nil
	}
	return "pending", nil
}
