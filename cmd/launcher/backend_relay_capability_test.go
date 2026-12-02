package main

import (
	"fmt"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/backendkit"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/local"
)

// relayCapabilityViolations builds each CODE_FORGE-valid row's forge the way
// production does (newCodeForge) and reports every disagreement between the
// row's RelayCapable and OutboxRelayCapable bits and the interfaces that forge
// implements.
func relayCapabilityViolations(t *testing.T, forgejoBase string) []string {
	var out []string
	for _, row := range backendkit.Strategies() {
		if !row.ValidAsCodeForge {
			continue
		}
		c := minimalValidConfig()
		c.CodeForge = row.Name
		if row.Name == "forgejo" {
			c.setRowKnob("FORGEJO_BASE_URL", forgejoBase)
		}
		c.connectors = forgejoFixtureRuntime(t)
		cf, err := newCodeForge(c, local.SanitizedParent{}, forge.NewFake())
		if err != nil {
			out = append(out, row.Name+": newCodeForge: "+err.Error())
			continue
		}

		_, relay := forge.AsCodeForge[forge.BundleRelay](cf)
		_, draft := forge.AsCodeForge[forge.DraftPRCreator](cf)
		_, subjects := forge.AsCodeForge[forge.BundleCommitSubjects](cf)

		if relay != row.RelayCapable {
			out = append(out, fmt.Sprintf("%s: RelayCapable=%v but forge %T implements BundleRelay=%v", row.Name, row.RelayCapable, cf, relay))
		}
		if draft != subjects {
			out = append(out, fmt.Sprintf("%s: forge %T implements DraftPRCreator=%v but BundleCommitSubjects=%v; the PR pair must move together", row.Name, cf, draft, subjects))
		}
		if (draft || subjects) && !row.RelayCapable {
			out = append(out, fmt.Sprintf("%s: forge %T implements a PR capability but RelayCapable=false", row.Name, cf))
		}
		// The IF BLOCKED PR gates read OutboxRelayCapable as "this forge has pull
		// requests", so it must track DraftPRCreator, not RelayCapable (local is
		// RelayCapable without PRs).
		if draft != row.OutboxRelayCapable {
			out = append(out, fmt.Sprintf("%s: OutboxRelayCapable=%v but forge %T implements DraftPRCreator=%v", row.Name, row.OutboxRelayCapable, cf, draft))
		}
	}
	return out
}

// TestRelayCapableMatchesForgeInterfaces checks the registry's RelayCapable
// and OutboxRelayCapable bits against what each row's live forge implements:
// BundleRelay iff RelayCapable, DraftPRCreator iff BundleCommitSubjects, no PR
// capability without RelayCapable, and OutboxRelayCapable iff DraftPRCreator.
// TestStrategiesCoverRegistry plus nix/checks/regen-clean.nix's
// "regen is clean" check already catch a nix-only row with no Go row.
func TestRelayCapableMatchesForgeInterfaces(t *testing.T) {
	if v := relayCapabilityViolations(t, useForgejoFixtureRow(t)); len(v) > 0 {
		t.Errorf("RelayCapable or OutboxRelayCapable disagrees with the forge's interfaces:\n%s", strings.Join(v, "\n"))
	}
}

// bareForge hides every optional interface of the CodeForge it wraps.
type bareForge struct{ forge.CodeForge }

// draftOnlyForge adds DraftPRCreator but not BundleCommitSubjects.
type draftOnlyForge struct{ forge.CodeForge }

func (draftOnlyForge) CreateDraftPR(title, body, base, head string) (string, bool, error) {
	return "", false, nil
}

// relayOnlyForge adds BundleRelay and nothing else.
type relayOnlyForge struct{ forge.CodeForge }

func (relayOnlyForge) RelayBundle(outboxDir, ref string) error { return nil }

// relayDraftForge adds BundleRelay and DraftPRCreator but not
// BundleCommitSubjects.
type relayDraftForge struct{ relayOnlyForge }

func (relayDraftForge) CreateDraftPR(title, body, base, head string) (string, bool, error) {
	return "", false, nil
}

// prPairForge adds both PR capabilities but not BundleRelay.
type prPairForge struct{ draftOnlyForge }

func (prPairForge) CommitSubjects(outboxDir, base, ref string) ([]string, error) {
	return nil, nil
}

// relayPRPairForge is a full PR forge: BundleRelay plus both PR
// capabilities.
type relayPRPairForge struct{ relayDraftForge }

func (relayPRPairForge) CommitSubjects(outboxDir, base, ref string) ([]string, error) {
	return nil, nil
}

// TestRelayCapabilityViolations_ReportsLyingRows swaps one lying Strategy per rule
// into the registry, each fixture tripping only the rule it names, so a check
// loosened to one direction or dropped outright fails here.
func TestRelayCapabilityViolations_ReportsLyingRows(t *testing.T) {
	tests := []struct {
		name               string
		relayCapable       bool
		outboxRelayCapable bool
		newForge           func() forge.CodeForge
		want               string
	}{
		{name: "relay bit without BundleRelay", relayCapable: true, newForge: func() forge.CodeForge { return bareForge{forge.NewFake()} }, want: "RelayCapable=true but"},
		{name: "BundleRelay without relay bit", newForge: func() forge.CodeForge { return relayOnlyForge{forge.NewFake()} }, want: "RelayCapable=false but"},
		{name: "PR pair split", relayCapable: true, outboxRelayCapable: true, newForge: func() forge.CodeForge { return relayDraftForge{relayOnlyForge{forge.NewFake()}} }, want: "must move together"},
		{name: "PR capability without relay bit", outboxRelayCapable: true, newForge: func() forge.CodeForge { return prPairForge{draftOnlyForge{forge.NewFake()}} }, want: "implements a PR capability but RelayCapable=false"},
		{name: "outbox bit without pull requests", outboxRelayCapable: true, newForge: func() forge.CodeForge { return bareForge{forge.NewFake()} }, want: "OutboxRelayCapable=true but"},
		{name: "pull requests without outbox bit", relayCapable: true, newForge: func() forge.CodeForge { return relayPRPairForge{relayDraftForge{relayOnlyForge{forge.NewFake()}}} }, want: "OutboxRelayCapable=false but"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			row := fakeGitlabRow()
			row.RelayCapable = tc.relayCapable
			row.OutboxRelayCapable = tc.outboxRelayCapable
			row.NewCodeForge = func(backendkit.Shared, backendkit.Lookup, forge.SanitizedParent, forge.IssueTracker) (forge.CodeForge, error) {
				return tc.newForge(), nil
			}
			t.Cleanup(backendkit.ReplaceRegistryForTest([]backendkit.Strategy{row}))

			got := relayCapabilityViolations(t, "")
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Errorf("violations = %q, want exactly one containing %q", got, tc.want)
			}
		})
	}
}
