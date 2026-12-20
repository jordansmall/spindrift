package backendkit

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"spindrift.dev/launcher/internal/backend"
	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/connectorprotocol"
	"spindrift.dev/launcher/internal/connectorruntime"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/gitremote"
)

// ErrTrackerAxisUncovered is a Connector whose handshake does not cover the
// tracker axis its row declares.
var ErrTrackerAxisUncovered = errors.New("Connector does not cover the tracker axis its row declares")

// trackerAxisCapabilities is the least a Connector must advertise to serve the
// tracker axis: reads, the transition and label writes core's lifecycle claims
// and settles through, and comment and fileIssue. The last two are required
// because the third-party row is HostPostingCapable and the read-only gate
// trusts that bit: host-posted verdicts, IF BLOCKED comments and filed
// findings go through them. Everything else a tracker offers is optional and
// reaches core as a capability the tracker either has or lacks.
var trackerAxisCapabilities = []string{
	connectorprotocol.CapTracker, connectortracker.CapTransition, connectortracker.CapEditLabels,
	connectortracker.CapComment, connectortracker.CapFileIssue,
}

// ErrForgeAxisUncovered is a Connector whose handshake does not cover the
// forge axis its row declares.
var ErrForgeAxisUncovered = errors.New("Connector does not cover the forge axis its row declares")

// forgeAxisCapabilities is the least a Connector must advertise to serve the
// forge axis: the PR surface connectorforge composes, plus forge.draftPRs
// (forge.openPR), without which core cannot host-mediate a read-only Box's
// hand-off and the descriptor's relay-capable claim would be false.
var forgeAxisCapabilities = []string{
	connectorprotocol.CapForge, connectorprotocol.CapForgeBranches, connectorprotocol.CapForgeProbe,
	connectorprotocol.CapForgePrs, connectorprotocol.CapForgeDraftPRs,
}

// RelaysOutbox reports whether the Code Forge named resolves to a forge that
// relays the Box's outbox bundle; the one predicate behind the recover kind's
// enablement, shared by the daemon's gateKinds and doctor.
func RelaysOutbox(name string, rows backendrows.Set) bool {
	s, _ := Resolve(name, rows)
	return s.OutboxRelayCapable
}

// Resolve is the Strategy for a backend name: the registered first-party one
// when there is one, so a first-party name always selects the first-party
// Connector, else the generic Connector backend of the row of that name that
// declares axes. ok is false when neither exists.
func Resolve(name string, rows backendrows.Set) (Strategy, bool) {
	if s, ok := ByName(name); ok {
		return s, true
	}
	if row, ok := rows.Lookup(name); ok && len(row.Axes) > 0 {
		return Connector(row), true
	}
	return Strategy{}, false
}

// Connector is the one generic backend serving every document row that
// declares axes, not one per name. It has a tracker only when the row declares
// the tracker axis, and a Code Forge only when it declares the forge axis.
// Credentials are never captured here: the runtime reads the row's variable at
// each request.
func Connector(row backendrows.Row) Strategy {
	hasTracker, hasForge := declaresTrackerAxis(row), declaresForgeAxis(row)
	s := Strategy{Descriptor: backend.ThirdParty(row.Name, row.DisplayName, hasTracker, hasForge), ConnectorRouted: true}
	if hasTracker {
		s.NewIssueTracker = func(sh Shared, _ Lookup) (forge.IssueTracker, error) { return newConnectorTracker(row, sh) }
	}
	if hasForge {
		s.LandedBanner = func(sh Shared) string { return "branches pushed and PRs opened on " + sh.RepoSlug }
		s.NewCodeForge = func(sh Shared, _ Lookup, _ forge.SanitizedParent, _ forge.IssueTracker) (forge.CodeForge, error) {
			return newConnectorCodeForge(row, sh)
		}
		s.RemoteMatch = func(sh Shared, _ Lookup, remote string) bool {
			return connectorRemoteMatch(row.GitRemote, sh.RepoSlug, remote)
		}
	}
	return s
}

// connectorRemoteMatch reports whether remote names repoSlug on gitRemote's
// host. Hostname only: the web port and the git transport port are independent
// (#8019). A gitRemote subpath (https://host/gitea) must prefix the path of an
// http(s) remote, case-sensitively, and is stripped so ParseHostSlug sees
// owner/repo; ssh and scp remotes never carry it, so they pass through
// unchanged.
func connectorRemoteMatch(gitRemote, repoSlug, remote string) bool {
	base, err := url.Parse(gitRemote)
	if repoSlug == "" || err != nil || base.Hostname() == "" {
		return false
	}
	if prefix := strings.TrimSuffix(base.Path, "/"); prefix != "" && strings.Contains(remote, "://") {
		r, err := url.Parse(remote)
		if err != nil {
			return false
		}
		if r.Scheme == "http" || r.Scheme == "https" {
			if !strings.HasPrefix(r.Path, prefix+"/") {
				return false
			}
			remote = r.Scheme + "://" + r.Host + r.Path[len(prefix):]
		}
	}
	host, slug := gitremote.ParseHostSlug(remote)
	return strings.EqualFold(host, base.Hostname()) && strings.EqualFold(slug, repoSlug)
}

// connectorOptions is the transport and address check the generic backend's
// loads use; zero in production. Tests swap it through ConnectorOptionsForTest.
var connectorOptions backendrows.Options

// ConnectorOptionsForTest swaps the loading options of the generic Connector
// backend (a test backend listens on a loopback address, which the default
// check refuses) and returns the func that restores them.
func ConnectorOptionsForTest(o backendrows.Options) (restore func()) {
	old := connectorOptions
	connectorOptions = o
	return func() { connectorOptions = old }
}

func newConnectorTracker(row backendrows.Row, sh Shared) (forge.IssueTracker, error) {
	row.Routes = connectortracker.Routes(row.Routes, sh.RepoSlug)
	it, err := sh.Connectors.Tracker(row, connectorruntime.TrackerSpec{
		SessionSpec: connectorruntime.SessionSpec{
			Target:   connectortracker.Target{API: connectorAPI(row), Repo: sh.RepoSlug},
			Requires: trackerAxisCapabilities,
			Options:  connectorOptions,
		},
		Lifecycle: connectortracker.Lifecycle{Labels: sh.Labels, VerdictLabels: sh.VerdictLabels, Route: sh.Route},
	})
	if errors.Is(err, connectorruntime.ErrMissingCapabilities) {
		return nil, fmt.Errorf("%w: backend %q: %w", ErrTrackerAxisUncovered, row.Name, err)
	}
	return it, err
}

// newConnectorCodeForge composes the Code Forge from row's Connector with
// core's own git doing every git operation, over the clone URL core derives
// from the row's Git remote.
func newConnectorCodeForge(row backendrows.Row, sh Shared) (forge.CodeForge, error) {
	row.Routes = connectortracker.Routes(row.Routes, sh.RepoSlug)
	cf, err := sh.Connectors.CodeForge(row, connectorruntime.ForgeSpec{
		SessionSpec: connectorruntime.SessionSpec{
			Target:   connectortracker.Target{API: connectorAPI(row), Repo: sh.RepoSlug},
			Requires: forgeAxisCapabilities,
			Options:  connectorOptions,
		},
		WebBase:  row.GitRemote,
		Base:     sh.BaseBranch,
		Plumbing: sh.GitPlumbing,
	})
	if errors.Is(err, connectorruntime.ErrMissingCapabilities) {
		return nil, fmt.Errorf("%w: backend %q: %w", ErrForgeAxisUncovered, row.Name, err)
	}
	return cf, err
}

// connectorAPI is the Target.API a Connector builds its requests on: the row's
// base URL, else the origin of its first route.
func connectorAPI(row backendrows.Row) string {
	if row.BaseURL != "" {
		return row.BaseURL
	}
	if len(row.Routes) > 0 {
		return "https://" + row.Routes[0].Host
	}
	return ""
}

// TrackerNames lists every name Resolve builds an Issue Tracker for: the
// registered trackers in registry order, then the rows' tracker names no
// registered backend owns. It is the one "valid ISSUE_TRACKER" list.
func TrackerNames(rows backendrows.Set) []string {
	return validNames(rows, func(s Strategy) bool { return s.ValidAsTracker })
}

// ForgeNames is TrackerNames' twin: the one "valid CODE_FORGE" list.
func ForgeNames(rows backendrows.Set) []string {
	return validNames(rows, func(s Strategy) bool { return s.ValidAsCodeForge })
}

func validNames(rows backendrows.Set, valid func(Strategy) bool) []string {
	var names []string
	for _, s := range Strategies() {
		if valid(s) {
			names = append(names, s.Name)
		}
	}
	for _, row := range rows.All() {
		if s, ok := Resolve(row.Name, rows); ok && valid(s) && !slices.Contains(names, row.Name) {
			names = append(names, row.Name)
		}
	}
	return names
}

// TrackerReadsThroughConnector reports whether the issue tracker of row reads
// through its Connector: the registered first-party backend of that name,
// else the row itself when it declares the tracker axis (the choice Resolve
// makes).
func TrackerReadsThroughConnector(row backendrows.Row) bool {
	if s, ok := ByName(row.Name); ok {
		return s.ConnectorRouted
	}
	return declaresTrackerAxis(row)
}

// ForgeReadsThroughConnector reports whether the Code Forge of row is built
// from its Connector: the registered first-party backend of that name, else the
// row itself when it declares the forge axis (the choice Resolve makes). The
// launcher gates credential resolution on it.
func ForgeReadsThroughConnector(row backendrows.Row) bool {
	if s, ok := ByName(row.Name); ok {
		return s.ConnectorRouted
	}
	return declaresForgeAxis(row)
}

func declaresTrackerAxis(row backendrows.Row) bool {
	return slices.Contains(row.Axes, string(connectorprotocol.AxisTracker))
}

func declaresForgeAxis(row backendrows.Row) bool {
	return slices.Contains(row.Axes, string(connectorprotocol.AxisForge))
}
