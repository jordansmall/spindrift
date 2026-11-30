package promptassembly

import (
	"strings"
	"testing"
)

const thirdPartyName = "acme-hub"

// githubShapedForward is what a host launcher forwards for a name it does not
// know: the github arm's axis facts and no capability bits. The Box places the
// name itself and must ignore all of it.
func githubShapedForward(e *Env) {
	e.IssueTracker, e.CodeForge = thirdPartyName, thirdPartyName
	e.TrackerAxisRead, e.TrackerAxisWrite, e.TrackerAxisFiler = "GITHUB", "GITHUB", "GH"
	e.ForgeBackend = "GH"
	e.OutboxRelayCapable, e.HostMediatedRemote = false, false
	e.SignalIssueRead, e.SignalIssueSearch = true, true
}

// A third-party tracker and forge take the one fixed host-mediated arm; no
// gate keyed on a first-party backend may fire for it (issue #7648).
func TestGatesThirdPartyBackendTakesHostMediatedArm(t *testing.T) {
	for _, forwarded := range []bool{true, false} {
		env := coveredEnv()
		if forwarded {
			githubShapedForward(&env)
		} else {
			env.IssueTracker, env.CodeForge = thirdPartyName, thirdPartyName
			env.TrackerAxisRead, env.TrackerAxisWrite, env.TrackerAxisFiler, env.ForgeBackend = "", "", "", ""
			env.SignalIssueRead, env.SignalIssueSearch = true, true
		}
		got := Gates(env)

		for gate, want := range map[string]bool{
			"ISSUE_TRACKER_UNWRITABLE":      true,
			"ISSUE_TRACKER_WRITABLE":        false,
			"PR_FORGE_READ_ONLY":            true,
			"NO_PR_FORGE":                   false,
			"OUTBOX_PUSH_READ_ONLY":         true,
			"HOST_MEDIATED_PUSH":            false,
			"ISSUE_TRACKER_REACHABLE":       true,
			"ISSUE_TRACKER_LINKS_READABLE":  true,
			"ISSUE_TRACKER_SEARCHABLE":      true,
			"ISSUE_TRACKER_UNSEARCHABLE":    false,
			"ISSUE_TRACKER_LINKS_REACHABLE": true,
		} {
			if got[gate] != want {
				t.Errorf("forwarded=%v: Gates[%s] = %v, want %v", forwarded, gate, got[gate], want)
			}
		}
		for gate, on := range got {
			if !on {
				continue
			}
			for _, keyed := range []string{"GITHUB", "_GH", "FORGEJO", "LOCAL", "JIRA", "PR_BODY_CLOSES"} {
				if strings.Contains(gate, keyed) {
					t.Errorf("forwarded=%v: first-party-keyed gate %s is on for a third-party backend", forwarded, gate)
				}
			}
		}
	}
}

// PR_BODY_CLOSES needs the forge and tracker to be the same registered row, so
// a third-party backend paired with a different one never closes by reference.
func TestGatesThirdPartyMixedPairingDoesNotClose(t *testing.T) {
	for _, tc := range []struct{ name, tracker, forge string }{
		{"third-party tracker, github forge", thirdPartyName, "github"},
		{"github tracker, third-party forge", "github", thirdPartyName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := coveredEnv()
			env.IssueTracker, env.CodeForge = tc.tracker, tc.forge
			if got := Gates(env)["PR_BODY_CLOSES"]; got {
				t.Errorf("Gates[PR_BODY_CLOSES] = true, want false")
			}
		})
	}
}

// The linked-issue read and search gates follow the forwarded host verbs.
func TestGatesThirdPartyTrackerLinkedIssueFollowsVerbs(t *testing.T) {
	env := coveredEnv()
	githubShapedForward(&env)
	env.SignalIssueRead, env.SignalIssueSearch = false, false
	got := Gates(env)
	for gate, want := range map[string]bool{
		"ISSUE_TRACKER_LINKS_READABLE":   false,
		"ISSUE_TRACKER_LINKS_UNREADABLE": true,
		"ISSUE_TRACKER_SEARCHABLE":       false,
		"ISSUE_TRACKER_UNSEARCHABLE":     true,
	} {
		if got[gate] != want {
			t.Errorf("Gates[%s] = %v, want %v", gate, got[gate], want)
		}
	}
}

// Only an empty tracker or forge means github.
func TestGatesEmptyBackendMeansGithub(t *testing.T) {
	env := coveredEnv()
	env.IssueTracker, env.CodeForge = "", ""
	env.TrackerAxisRead, env.TrackerAxisWrite, env.TrackerAxisFiler, env.ForgeBackend = "", "", "", ""
	env.OutboxRelayCapable, env.HostMediatedRemote = true, true
	got := Gates(env)
	for gate, want := range map[string]bool{
		"ISSUE_TRACKER_GITHUB":   true,
		"ISSUE_TRACKER_WRITABLE": true,
		"PR_BODY_CLOSES":         true,
		"FIX_CI_READ_GH":         true,
	} {
		if got[gate] != want {
			t.Errorf("Gates[%s] = %v, want %v", gate, got[gate], want)
		}
	}
}

func TestAxisFolderThirdPartyAndEmpty(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		mutate                func(*Env)
		tracker, filer, forge string
	}{
		{"third party ignores forwarded github axes", githubShapedForward, thirdPartyName, thirdPartyName, thirdPartyName},
		{"empty tracker and forge are github", func(e *Env) {
			e.IssueTracker, e.CodeForge = "", ""
			e.TrackerAxisRead, e.TrackerAxisFiler, e.ForgeBackend = "", "", ""
		}, "github", "github", "github"},
		{"jira filer rides the github folder", func(e *Env) {
			e.IssueTracker, e.TrackerAxisRead, e.TrackerAxisFiler = "jira", "JIRA", "GH"
		}, "jira", "github", "github"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := coveredEnv()
			tc.mutate(&env)
			for axis, want := range map[string]string{"tracker": tc.tracker, "filer": tc.filer, "forge": tc.forge} {
				got, err := FragmentRow{Axis: axis}.axisFolder(env)
				if err != nil || got != want {
					t.Errorf("axisFolder(%s) = %q, %v; want %q", axis, got, err, want)
				}
			}
		})
	}
}

// The tracker, filer and forge axis rows read from the third-party name's own
// folder, never from github's.
func TestAssembleThirdPartyBackendRendersOwnFolder(t *testing.T) {
	reg, env := syntheticRegistry(t,
		[]FragmentRow{
			{Axis: "tracker", Fragment: "read.md", Var: "READ"},
			{Axis: "filer", Fragment: "file.md", Var: "FILE"},
			{Axis: "forge", Fragment: "pr.md", Var: "PR"},
			{Gate: "ISSUE_TRACKER_UNWRITABLE", Fragment: "relay.md", Var: "RELAY"},
			{Gate: "PR_FORGE_READ_ONLY", Fragment: "pr-ro.md", Var: "PRRO"},
			{Gate: "PR_BODY_CLOSES", Fragment: "closes.md", Var: "CLOSES"},
		},
		map[string]string{
			"issue-prompt.md":            "${READ}|${FILE}|${PR}|${RELAY}|${PRRO}|${CLOSES}|\n",
			"fragments/acme-hub/read.md": "ACME-READ",
			"fragments/acme-hub/file.md": "ACME-FILE",
			"fragments/acme-hub/pr.md":   "ACME-PR",
			"fragments/github/read.md":   "GH-READ",
			"fragments/github/file.md":   "GH-FILE",
			"fragments/github/pr.md":     "GH-PR",
			"fragments/relay.md":         "RELAY",
			"fragments/pr-ro.md":         "PRRO",
			"fragments/closes.md":        "CLOSES",
		})
	githubShapedForward(&env)
	result, err := Assemble(env, reg)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	want := "ACME-READ|ACME-FILE|ACME-PR|RELAY|PRRO||"
	if got := strings.Join(strings.Fields(result.Prompt), ""); got != want {
		t.Errorf("Prompt = %q, want %q", got, want)
	}
}

// A third-party backend's forwarded display name reaches ${FORGE_DISPLAY_NAME}
// on every row that resolves to its folder, and on a plain row and the base
// template; the name falls back to the folder name when none is forwarded.
func TestAssembleThirdPartyBackendDisplayName(t *testing.T) {
	const zeta = "zeta-forge"
	for _, tc := range []struct {
		name                string
		tracker, forge      string
		mutate              func(*Env)
		tracker2, filer, fg string // expected axis, filer and forge rows
		plain               string
	}{
		{
			name: "same third-party tracker and forge", tracker: thirdPartyName, forge: thirdPartyName,
			mutate:   func(e *Env) { e.TrackerDisplayName, e.ForgeDisplayName = "Acme Hub", "Acme Hub" },
			tracker2: "Acme Hub", filer: "Acme Hub", fg: "Acme Hub", plain: "Acme Hub",
		},
		{
			name: "third-party tracker, github forge", tracker: thirdPartyName, forge: "github",
			mutate:   func(e *Env) { e.TrackerDisplayName = "Acme Hub" },
			tracker2: "Acme Hub", filer: "Acme Hub", fg: "GitHub", plain: "Acme Hub",
		},
		{
			name: "github tracker, third-party forge", tracker: "github", forge: zeta,
			mutate:   func(e *Env) { e.ForgeDisplayName = "Zeta Forge" },
			tracker2: "GitHub", filer: "GitHub", fg: "Zeta Forge", plain: "GitHub",
		},
		{
			name: "split third-party tracker and forge", tracker: thirdPartyName, forge: zeta,
			mutate:   func(e *Env) { e.TrackerDisplayName, e.ForgeDisplayName = "Acme Hub", "Zeta Forge" },
			tracker2: "Acme Hub", filer: "Acme Hub", fg: "Zeta Forge", plain: "Acme Hub",
		},
		{
			name: "no forwarded display name falls back to the name", tracker: thirdPartyName, forge: zeta,
			mutate:   func(e *Env) {},
			tracker2: thirdPartyName, filer: thirdPartyName, fg: zeta, plain: thirdPartyName,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, env := syntheticRegistry(t,
				[]FragmentRow{
					{Axis: "tracker", Fragment: "a.md", Shared: true, Var: "A", ExtraSubstVars: []string{"FORGE_DISPLAY_NAME"}},
					{Axis: "filer", Fragment: "b.md", Shared: true, Var: "B", ExtraSubstVars: []string{"FORGE_DISPLAY_NAME"}},
					{Axis: "forge", Fragment: "c.md", Shared: true, Var: "C", ExtraSubstVars: []string{"FORGE_DISPLAY_NAME"}},
					{Fragment: "d.md", Var: "D", ExtraSubstVars: []string{"FORGE_DISPLAY_NAME"}},
				},
				map[string]string{
					"issue-prompt.md": "${A}|${B}|${C}|${D}|${FORGE_DISPLAY_NAME}\n",
					"fragments/a.md":  "${FORGE_DISPLAY_NAME}",
					"fragments/b.md":  "${FORGE_DISPLAY_NAME}",
					"fragments/c.md":  "${FORGE_DISPLAY_NAME}",
					"fragments/d.md":  "${FORGE_DISPLAY_NAME}",
				})
			env.IssueTracker, env.CodeForge = tc.tracker, tc.forge
			tc.mutate(&env)
			result, err := Assemble(env, reg)
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			want := strings.Join([]string{tc.tracker2, tc.filer, tc.fg, tc.plain, tc.plain}, "|")
			if got := strings.TrimSpace(strings.ReplaceAll(result.Prompt, "\n\n", "")); got != want {
				t.Errorf("Prompt = %q, want %q", got, want)
			}
		})
	}
}
