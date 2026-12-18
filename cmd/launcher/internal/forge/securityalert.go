package forge

import "time"

// The kinds of security alert a forge reports, and a Fix PR's check states.
const (
	AlertKindDependency = "dependency"
	AlertKindCode       = "code"

	FixChecksPassing = "passing"
	FixChecksFailing = "failing"
	FixChecksPending = "pending"
)

// SecurityAlert is one forge security alert in canonical form. Severity is ""
// when the forge reports none. Dependency is set for a dependency alert only,
// Code for a code alert only. It carries no advisory prose: only fields core
// can check, bar a code alert's analysis message.
type SecurityAlert struct {
	ID         string
	Kind       string
	Severity   string
	CreatedAt  time.Time
	URL        string
	Dependency *AlertDependency
	Code       *AlertCode
}

// AlertCode is a code alert's finding: the rule and tool that raised it, and
// the path and line of its most recent instance on the default branch. Message
// is the analysis message as the forge gives it, and may span lines.
type AlertCode struct {
	RuleID  string
	Tool    string
	Path    string
	Line    int
	Message string
}

// AlertDependency is a dependency alert's package and advisory. PatchedVersion
// is "" when no fixed version exists; FixPR is nil when the forge opened no PR.
type AlertDependency struct {
	Ecosystem       string
	Package         string
	ManifestPath    string
	VulnerableRange string
	PatchedVersion  string
	AdvisoryID      string
	WeaknessIDs     []string
	FixPR           *AlertFixPR
}

// AlertFixPR is the forge's own fix PR for an alert: its number and check state
// (FixChecksPassing, FixChecksFailing or FixChecksPending).
type AlertFixPR struct {
	Number string
	Checks string
}

// SecurityAlertReader is the optional security-alert read. A forge or token
// that may not serve it answers with a connectorhost class, told apart by
// connectorhost.ErrorClass: PermissionDenied when the token lacks the
// permission, NotEnabled when the repository or forge has no such alerts.
type SecurityAlertReader interface {
	// SecurityAlerts returns the open alerts of kind (AlertKindDependency or
	// AlertKindCode).
	SecurityAlerts(kind string) ([]SecurityAlert, error)
}
