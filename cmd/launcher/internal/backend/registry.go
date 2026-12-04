// Package backend holds the config-independent metadata for the launcher's
// registered backends, so a pre-CLI consumer such as Quickstart can read it
// without pulling in the launcher's full config machinery. The
// config-dependent constructor closures stay in package main
// (cmd/launcher/backend.go).
package backend

import (
	"sort"
	"strings"
)

// QuickstartBlock is a row's quickstart declaration: Hosts are the git remote
// hosts that identify the backend, Axes the axes it sets ("tracker", "forge").
// renderBackendRegistryGo guarantees Axes includes "tracker".
type QuickstartBlock struct {
	Hosts []string
	Axes  []string
}

// Registry and its named per-backend vars are generated into registry_gen.go
// from lib/backends/default.nix (issue #2521). Its order (github, git, local,
// jira, forgejo) is load-bearing: env-schema.nix derives issueTracker.choices
// and codeForge.choices from that same Nix list as an order-preserving filter,
// so each axis's pinned choice order falls out of one filter.

// ByName looks up the descriptor for name (an ISSUE_TRACKER or CODE_FORGE knob
// value). ok is false for an unregistered name.
func ByName(name string) (Descriptor, bool) {
	for _, d := range Registry {
		if d.Name == name {
			return d, true
		}
	}
	return Descriptor{}, false
}

// ThirdPartySignal is the axis signal core derives for a backend no first-party
// row owns: the name upper-cased with `-` as `_` (`my-thing` -> `MY_THING`),
// the credential variable's rule (lib/connector-names.nix) minus `_TOKEN`.
func ThirdPartySignal(name string) string {
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

// TrackerAxisSignals reads the tracker-axis facts off the matching Registry
// entry rather than a name switch, so nix and Go can never drift (issue
// #2533). renderBackendRegistryGo rejects a row that sets write/filer without
// read, so the early return never drops a declared axis (issue #4183), and
// read without write, so past it "" is a declared empty write axis (issue
// #2673). An empty name is github; a non-empty name no row owns is a
// third-party backend and takes ThirdPartySignal on every axis.
func TrackerAxisSignals(issueTracker string) (read, write, filer string) {
	if issueTracker == "" {
		return "GITHUB", "GITHUB", "GH"
	}
	row, ok := ByName(issueTracker)
	if !ok {
		s := ThirdPartySignal(issueTracker)
		return s, s, s
	}
	if row.TrackerAxisRead == "" {
		return "GITHUB", "GITHUB", "GH"
	}
	// The "GITHUB" fallbacks above and filer's "GH" default mirror
	// lib/mkHarness.nix's `or "GITHUB"` / `or "GH"` for a registered row.
	filer = row.TrackerAxisFiler
	if filer == "" {
		filer = "GH"
	}
	return row.TrackerAxisRead, row.TrackerAxisWrite, filer
}

// ForgeBackendSignal mirrors lib/backends/default.nix's registry rows, the
// same registry-driven shape as TrackerAxisSignals (issue #2533). An empty or
// registered-without-signal name rides "GH"; an unregistered one takes
// ThirdPartySignal.
func ForgeBackendSignal(codeForge string) string {
	if codeForge == "" {
		return "GH"
	}
	row, ok := ByName(codeForge)
	if !ok {
		return ThirdPartySignal(codeForge)
	}
	if row.ForgeBackend == "" {
		return "GH"
	}
	return row.ForgeBackend
}

// ClosesRef reports whether a `Closes #N` in a PR body on forge auto-closes
// tracker's issue N: forge has pull requests and is the same backend as the
// tracker, so the two share an issue namespace. Any other pairing names a
// foreign tracker's number, or a key the forge never parses. An unknown
// name's zero row is false, and so is a third-party row: core cannot know
// whether its forge parses `Closes #N`. Settle's host append
// (closeOnlyOwnIssue), the prompt's PR_BODY_CLOSES gate, and the
// closing-keyword defuse of the Box-authored PR body (#7079) all read it.
func ClosesRef(forge, tracker Descriptor) bool {
	_, firstParty := ByName(forge.Name)
	return firstParty && forge.OutboxRelayCapable && tracker.ValidAsTracker && forge.Name == tracker.Name
}

// OutboxRelayBackends lists, sorted, the first-party CODE_FORGE names recover-kind
// enablement accepts; a registered forge-axis Connector row is accepted too but
// has no Registry entry to list.
func OutboxRelayBackends() []string {
	var names []string
	for _, d := range Registry {
		if d.OutboxRelayCapable {
			names = append(names, d.Name)
		}
	}
	sort.Strings(names)
	return names
}

// RelaysBundle reports whether a Box on forge d hands its finished branch back
// as an outbox bundle the host relays (ADR 0033, issues #1918, #6898). The
// launcher's outbox mount and the Box's relay, push guard, and outcome
// backstop all decide through this.
func RelaysBundle(d Descriptor) bool {
	return d.HostMediatedRemote || d.RelayCapable
}

// ThirdPartyTracker is the one descriptor core gives a tracker Connector no
// first-party row owns, the Go mirror of lib/connector-names.nix's
// thirdPartyTrackerRow: host-mediated like jira, every axis the derived signal,
// and no route kinds (core cannot know which a third-party Route translates).
// HostPostingCapable is earned by backendkit requiring comment and fileIssue at
// load. IssuesWearLabels stays false although the row requires editLabels: body
// markers still count, so a labelless read errs safe.
func ThirdPartyTracker(name, displayName string) Descriptor {
	s := ThirdPartySignal(name)
	return Descriptor{
		Name: name, DisplayName: displayName,
		ValidAsTracker: true, ConnectorOnly: true, InBoxUnwritableTracker: true, HostPostingCapable: true,
		TrackerAxisRead: s, TrackerAxisWrite: s, TrackerAxisFiler: s,
	}
}

// ThirdPartyForge is the one descriptor core gives a Code Forge Connector no
// first-party row owns, the Go mirror of lib/connector-names.nix's
// thirdPartyForgeRow: relay-capable like forgejo, so a read-only Box's finished
// branch hands off through the host, and its signal the derived one.
func ThirdPartyForge(name, displayName string) Descriptor {
	s := ThirdPartySignal(name)
	return Descriptor{
		Name: name, DisplayName: displayName,
		ValidAsCodeForge: true, ConnectorOnly: true, RelayCapable: true, OutboxRelayCapable: true,
		ForgeBackend: s,
	}
}

// ThirdParty is the descriptor of a third-party row declaring the tracker axis,
// the forge axis, or both, as Nix's `thirdPartyTrackerRow // thirdPartyForgeRow`:
// the shared keys (name, connectorOnly) agree, so the merge is a union.
func ThirdParty(name, displayName string, tracker, forge bool) Descriptor {
	d := Descriptor{Name: name, DisplayName: displayName, ConnectorOnly: true}
	if tracker {
		d = ThirdPartyTracker(name, displayName)
	}
	if forge {
		f := ThirdPartyForge(name, displayName)
		d.ValidAsCodeForge, d.RelayCapable, d.OutboxRelayCapable, d.ForgeBackend =
			f.ValidAsCodeForge, f.RelayCapable, f.OutboxRelayCapable, f.ForgeBackend
	}
	return d
}
