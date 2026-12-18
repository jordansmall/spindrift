package butler

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/signalwire"
)

const defaultSeverityPriorities = "critical=agent-priority-critical high=agent-priority-high"

func severeAlert(id, severity string) forge.SecurityAlert {
	a := securityAlert(id)
	a.Severity = severity
	return a
}

// newSeveritySecurityRunner is the promoting Security runner with the given
// severity knobs loaded and perDay promotions a day.
func newSeveritySecurityRunner(t *testing.T, fake *forge.Fake, perDay int, floor, priorities string) *Runner {
	t.Helper()
	chores, err := chore.LoadSources(chore.Knobs{
		Chores: securitySource, Classes: "dependency=dependency-bump",
		SeverityFloor: floor, SeverityPriorities: priorities,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := newPromotingSecurityRunner(t, securityBackend(t), fake, perDay)
	r.policy.Chores = chores
	return r
}

func floorChores(t *testing.T, floor string) []chore.Chore {
	t.Helper()
	chores, err := chore.LoadSources(chore.Knobs{
		Chores: securitySource, Classes: "dependency=dependency-bump",
		SeverityFloor: floor, SeverityPriorities: defaultSeverityPriorities,
	})
	if err != nil {
		t.Fatal(err)
	}
	return chores
}

func priorityLabels(call forge.PostIssueCall) []string {
	var got []string
	for _, l := range call.Labels {
		if slices.Contains(forge.PriorityLabelNames(), l) {
			got = append(got, l)
		}
	}
	return got
}

func sweepOneIntent(t *testing.T, r *Runner, fake *forge.Fake, intent string) (boxInput string) {
	t.Helper()
	fake.PostIssueURL = "https://forge.test/o/r/issues/41"
	r.newBox = func(c dispatch.Chore) dispatch.Dispatcher {
		boxInput = c.Input
		d := dispatch.NewFake()
		d.RunResult = dispatch.Succeeded(readyResult(intent))
		return d
	}
	if _, err := r.Sweep([]string{securitySource}); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	return boxInput
}

// The host maps the forge's own severity to a priority label; a finding
// covering several alerts takes the highest, and promoted and advise-only
// findings alike carry it.
func TestSecurityFindingCarriesThePriorityLabelOfItsHighestAlert(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		severities map[string]string
		want       []string
	}{
		{"critical", map[string]string{"1": "critical"}, []string{"agent-priority-critical"}},
		{"high", map[string]string{"1": "high"}, []string{"agent-priority-high"}},
		{"medium", map[string]string{"1": "medium"}, nil},
		{"low", map[string]string{"1": "low"}, nil},
		{"no severity", map[string]string{"1": ""}, nil},
		{"the highest of several", map[string]string{"1": "medium", "2": "critical", "3": "high"}, []string{"agent-priority-critical"}},
		{"a mapped severity over an unmapped one", map[string]string{"1": "low", "2": "high"}, []string{"agent-priority-high"}},
	}
	for _, tc := range cases {
		for _, perDay := range []int{0, 1} {
			name := tc.name + " advise-only"
			if perDay > 0 {
				name = tc.name + " promoted"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				fake := forge.NewFake()
				cites := slices.Sorted(maps.Keys(tc.severities))
				var alerts []forge.SecurityAlert
				for _, id := range cites {
					alerts = append(alerts, severeAlert(id, tc.severities[id]))
				}
				fake.SetSecurityAlerts(alerts...)
				r := newSeveritySecurityRunner(t, fake, perDay, "", defaultSeverityPriorities)
				sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", cites...))
				if len(fake.PostIssueCalls) != 1 {
					t.Fatalf("PostIssueCalls = %d, want 1", len(fake.PostIssueCalls))
				}
				call := fake.PostIssueCalls[0]
				if got := priorityLabels(call); !slices.Equal(got, tc.want) {
					t.Errorf("priority labels = %q, want %q (labels %q)", got, tc.want, call.Labels)
				}
				if labelled(call) != (perDay > 0) {
					t.Errorf("ready-for-agent = %v with a promotion budget of %d (labels %q)", labelled(call), perDay, call.Labels)
				}
			})
		}
	}
}

func TestSecurityPriorityMappingIsTheKnobsNotTheBoxs(t *testing.T) {
	t.Parallel()
	t.Run("a remapped severity files the remapped label", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("1", "high"))
		r := newSeveritySecurityRunner(t, fake, 0, "", "high=agent-priority-critical")
		sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"))
		if got := priorityLabels(fake.PostIssueCalls[0]); !slices.Equal(got, []string{"agent-priority-critical"}) {
			t.Errorf("priority labels = %q, want agent-priority-critical", got)
		}
	})

	t.Run("an empty mapping files no priority label", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("1", "critical"))
		r := newSeveritySecurityRunner(t, fake, 0, "", "")
		sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"))
		if got := priorityLabels(fake.PostIssueCalls[0]); len(got) != 0 {
			t.Errorf("priority labels = %q, want none", got)
		}
	})

	t.Run("labels the Box names are not filed", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("1", "low"))
		r := newSeveritySecurityRunner(t, fake, 0, "", defaultSeverityPriorities)
		raw, err := json.Marshal(struct {
			signalwire.IssueIntent
			Labels []string `json:"labels"`
		}{
			IssueIntent: signalwire.IssueIntent{Title: "bump", Body: "b", Type: "chore", Class: "dependency-bump", Cites: []string{"1"}, DedupTerms: []string{"web/package.json:left-pad"}},
			Labels:      []string{"agent-priority-critical", "ready-for-agent"},
		})
		if err != nil {
			t.Fatal(err)
		}
		sweepOneIntent(t, r, fake, string(raw))
		call := fake.PostIssueCalls[0]
		if got := priorityLabels(call); len(got) != 0 || labelled(call) {
			t.Errorf("labels = %q, want none of the Box's own", call.Labels)
		}
	})
}

// An alert below the floor never reaches the Box, a finding, or the due check.
func TestSecuritySeverityFloor(t *testing.T) {
	t.Parallel()
	t.Run("a below-floor alert is not rendered and cannot be cited", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("1", "high"), severeAlert("2", "medium"), severeAlert("3", "low"), severeAlert("4", ""))
		r := newSeveritySecurityRunner(t, fake, 0, "high", defaultSeverityPriorities)
		input := sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1", "2"))
		if !strings.Contains(input, "## Alert 1\n") {
			t.Errorf("Box input lacks the at-floor alert:\n%s", input)
		}
		for _, id := range []string{"2", "3", "4"} {
			if strings.Contains(input, "## Alert "+id+"\n") {
				t.Errorf("Box input renders below-floor alert %s:\n%s", id, input)
			}
		}
		if len(fake.PostIssueCalls) != 0 {
			t.Errorf("a finding citing a below-floor alert was filed: %+v", fake.PostIssueCalls)
		}
	})

	t.Run("an at-floor alert is filed", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("1", "medium"), severeAlert("2", "low"))
		r := newSeveritySecurityRunner(t, fake, 0, "medium", defaultSeverityPriorities)
		sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"))
		if len(fake.PostIssueCalls) != 1 {
			t.Errorf("PostIssueCalls = %d, want 1", len(fake.PostIssueCalls))
		}
	})

	t.Run("only below-floor alerts leave the source not due", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("1", "medium"), severeAlert("2", ""))
		r := newSeveritySecurityRunner(t, fake, 0, "high", defaultSeverityPriorities)
		r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
			t.Fatal("a source with only below-floor alerts must start no Box")
			return nil
		}
		out, err := r.Sweep([]string{securitySource})
		if err != nil || out.Kind != NotDue {
			t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
		}
	})

	t.Run("a disposition recorded below the floor survives a raise and a later lowering", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("2", "medium"))
		r := newSeveritySecurityRunner(t, fake, 0, "", defaultSeverityPriorities)
		sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "2"))
		fake.SetIssue(forge.Issue{Number: "41", State: forge.IssueOpen})
		tip, err := r.backend.Read(securitySource)
		if err != nil {
			t.Fatal(err)
		}
		want := ledger.AlertDisposition{State: ledger.AlertFiled, Issue: "41", Filings: 1}
		if got := tip.State.AlertDispositions["2"]; got != want {
			t.Fatalf("alert 2 = %+v, want %+v", got, want)
		}

		// A new at-floor alert makes the raised sweep write a Ledger state.
		fake.SetSecurityAlerts(severeAlert("1", "high"), severeAlert("2", "medium"))
		r.policy.Chores = floorChores(t, "high")
		sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"))
		if tip, err = r.backend.Read(securitySource); err != nil {
			t.Fatal(err)
		}
		if got := tip.State.AlertDispositions["2"]; got != want {
			t.Fatalf("below-floor alert 2 = %+v after the raised sweep, want its filed disposition %+v", got, want)
		}

		r.policy.Chores = floorChores(t, "")
		r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
			t.Fatal("a lowered floor re-opened an alert that was already filed")
			return nil
		}
		if out, err := r.Sweep([]string{securitySource}); err != nil || out.Kind != NotDue {
			t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
		}
		if len(fake.PostIssueCalls) != 2 {
			t.Errorf("PostIssueCalls = %d, want 2 (alert 2 filed once)", len(fake.PostIssueCalls))
		}
	})

	t.Run("no floor considers every severity", func(t *testing.T) {
		t.Parallel()
		fake := forge.NewFake()
		fake.SetSecurityAlerts(severeAlert("1", ""))
		r := newSeveritySecurityRunner(t, fake, 0, "", defaultSeverityPriorities)
		input := sweepOneIntent(t, r, fake, promotableSecurityIntent(t, "dependency-bump", "web/package.json", "1"))
		if !strings.Contains(input, "## Alert 1\n") {
			t.Errorf("Box input lacks the no-severity alert:\n%s", input)
		}
	})
}
