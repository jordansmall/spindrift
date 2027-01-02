// Package backend holds the config-independent metadata for the launcher's
// registered backends, so a pre-CLI consumer such as Quickstart can read it
// without the launcher's config machinery.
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
// from lib/backends/default.nix. Its order is load-bearing: env-schema.nix
// derives each axis's pinned choice order from that list.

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

// TrackerAxisSignals reads the tracker-axis facts off the Registry row rather
// than a name switch, so nix and Go cannot drift. renderBackendRegistryGo
// rejects write or filer without read, so the early return drops no axis.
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

// ForgeBackendSignal reads the forge signal off the Registry row, as
// TrackerAxisSignals does. An empty or registered-without-signal name rides
// "GH"; an unregistered one takes ThirdPartySignal.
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
// tracker's issue N: the two must be the same backend, sharing an issue
// namespace. A third-party row is false, since core cannot know it parses.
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
// as an outbox bundle the host relays (ADR 0033). The launcher's outbox mount
// and the Box's relay, push guard, and outcome backstop all decide through this.
func RelaysBundle(d Descriptor) bool {
	return d.HostMediatedRemote || d.RelayCapable
}

// ThirdPartyTracker is the one descriptor core gives a tracker Connector no
// first-party row owns, mirroring lib/connector-names.nix's
// thirdPartyTrackerRow. IssuesWearLabels stays false: body markers still
// count, so a labelless read errs safe.
func ThirdPartyTracker(name, displayName string) Descriptor {
	s := ThirdPartySignal(name)
	return Descriptor{
		Name: name, DisplayName: displayName,
		ValidAsTracker: true, ConnectorOnly: true, InBoxUnwritableTracker: true, HostPostingCapable: true,
		TrackerAxisRead: s, TrackerAxisWrite: s, TrackerAxisFiler: s,
	}
}

// ThirdPartyForge is the one descriptor core gives a Code Forge Connector no
// first-party row owns, mirroring lib/connector-names.nix's
// thirdPartyForgeRow.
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
