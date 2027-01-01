package butler

import (
	"errors"
	"os/exec"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/chore"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/report"
	"spindrift.dev/launcher/internal/testutil"
)

// verdictRunner is a Security-kind Runner over a fresh Ledger whose Box must
// never start: Verdicts is read-only.
func verdictRunner(t *testing.T, fake *forge.Fake) (*Runner, ledger.Local) {
	t.Helper()
	backend := securityBackend(t)
	r := newSecurityRunner(t, backend, fake)
	r.newBox = func(dispatch.Chore) dispatch.Dispatcher {
		t.Fatal("a verdict must start no Box")
		return nil
	}
	return r, backend
}

// ledgerRefs lists every ref under the Ledger namespace with its commit, so a
// before/after comparison catches any write, not just a moved tip.
func ledgerRefs(t *testing.T, backend ledger.Local) string {
	t.Helper()
	out, err := exec.Command("git", "-C", backend.Repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/spindrift/").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestVerdictsReportsADueSourceWithoutClaimingIt(t *testing.T) {
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	r, backend := verdictRunner(t, fake)
	before := ledgerRefs(t, backend)

	got, err := r.Verdicts([]string{securitySource})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != securitySource || !got[0].Due || !got[0].Next.IsZero() {
		t.Errorf("Verdicts = %+v, want %s due with no next instant", got, securitySource)
	}
	if after := ledgerRefs(t, backend); after != before {
		t.Errorf("Ledger refs changed:\n%s\n->\n%s", before, after)
	}
}

// Each case is one not-due reason; Verdicts must report the instant Sweep
// reports for it and, unlike Sweep, leave the Ledger exactly as it found it.
func TestVerdictsNotDueMatchesSweepAndWritesNothing(t *testing.T) {
	cases := []struct {
		name string
		// arrange prepares the runner's forge and Ledger.
		arrange func(t *testing.T, fake *forge.Fake, r *Runner, backend ledger.Local)
		// wantWrite says Sweep records the disposition on this fixture, so the
		// absence of a write under Verdicts is a real finding.
		wantWrite bool
	}{
		{
			name: "alert still inside its grace period",
			arrange: func(t *testing.T, fake *forge.Fake, r *Runner, backend ledger.Local) {
				young := alertAt("1", 23*time.Hour+30*time.Minute, nil)
				young.URL = "https://forge.test/o/r/security/dependabot/1"
				fake.SetSecurityAlerts(young)
			},
			wantWrite: true,
		},
		{
			name: "no alert at all",
			arrange: func(t *testing.T, fake *forge.Fake, r *Runner, backend ledger.Local) {
			},
		},
		{
			name: "live claim",
			arrange: func(t *testing.T, fake *forge.Fake, r *Runner, backend ledger.Local) {
				fake.SetSecurityAlerts(securityAlert("1"))
				if _, err := ledger.Claim(backend, securitySource, ledger.Tip{}, ledger.ClaimedBy{Host: "rival", Start: alertsNow.Add(-time.Minute)}); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "daily finding budget spent",
			arrange: func(t *testing.T, fake *forge.Fake, r *Runner, backend ledger.Local) {
				fake.SetSecurityAlerts(securityAlert("1"))
				r.policy.Budgets = chore.Budgets{MaxFindingsPerDay: 1}
				at := alertsNow.Add(-2 * time.Hour)
				claim, err := ledger.Claim(backend, securitySource, ledger.Tip{}, ledger.ClaimedBy{Host: "seed", Start: at})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := ledger.Finish(backend, securitySource, claim, ledger.State{Filed: []string{"https://forge.test/o/r/issues/1"}}, at); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readRecords := testutil.InstallPipeReporter(t)
			fakeA, fakeB := forge.NewFake(), forge.NewFake()
			verdictSide, verdictBackend := verdictRunner(t, fakeA)
			sweepSide, sweepBackend := verdictRunner(t, fakeB)
			tc.arrange(t, fakeA, verdictSide, verdictBackend)
			tc.arrange(t, fakeB, sweepSide, sweepBackend)
			before := ledgerRefs(t, verdictBackend)

			got, err := verdictSide.Verdicts([]string{securitySource})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Due {
				t.Fatalf("Verdicts = %+v, want %s not due", got, securitySource)
			}
			if after := ledgerRefs(t, verdictBackend); after != before {
				t.Errorf("Verdicts wrote to the Ledger:\n%s\n->\n%s", before, after)
			}

			sweepBefore := ledgerRefs(t, sweepBackend)
			if out, err := sweepSide.Sweep([]string{securitySource}); err != nil || out.Kind != NotDue {
				t.Fatalf("Sweep = %+v, %v, want NotDue", out, err)
			}
			if wrote := ledgerRefs(t, sweepBackend) != sweepBefore; wrote != tc.wantWrite {
				t.Errorf("Sweep wrote the disposition record = %v, want %v: the fixture no longer tests what it says", wrote, tc.wantWrite)
			}
			var want report.NextDue
			for _, rec := range readRecords() {
				if rec.Event == report.EventNotDue {
					want = rec.NextDue
				}
			}
			if got[0].Next != want {
				t.Errorf("Next = %+v, want Sweep's %+v", got[0].Next, want)
			}
		})
	}
}

// The demand seam shows the reason and the untouched Ledger; only the
// errors.Is wrapping, which Sweep's refusal handling relies on, is not visible there.
func TestVerdictsWrapsAPermissionRefusalAsUnreadable(t *testing.T) {
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	fake.SetSecurityAlertsRefusalFor("", connectorhost.PermissionDenied, permissionText)
	r, _ := verdictRunner(t, fake)

	got, err := r.Verdicts([]string{securitySource})
	if err != nil {
		t.Fatalf("Verdicts error = %v, want the reason on the verdict", err)
	}
	if len(got) != 1 || got[0].Due || !errors.Is(got[0].Unreadable, errSecuritySourceRefused) {
		t.Errorf("Verdicts = %+v, want %s unreadable, wrapping %v", got, securitySource, errSecuritySourceRefused)
	}
}

var errBadGateway = errors.New("502 bad gateway")

func TestVerdictsJudgesTheReadableSourceBesideAnUnreadableOne(t *testing.T) {
	fake := forge.NewFake()
	fake.SetSecurityAlerts(securityAlert("1"))
	fake.SetSecurityAlertsErrorFor(forge.AlertKindCode, errBadGateway)
	r, _ := verdictRunner(t, fake)
	chores, err := chore.LoadSources(chore.Knobs{Chores: securitySource + " " + codeSource})
	if err != nil {
		t.Fatal(err)
	}
	r.policy.Chores = chores

	got, err := r.Verdicts([]string{codeSource, securitySource})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("Verdicts = %+v, want two", got)
	}
	if got[0].Name != codeSource || !errors.Is(got[0].Unreadable, errBadGateway) || got[0].Due {
		t.Errorf("first = %+v, want %s unreadable and not due", got[0], codeSource)
	}
	if got[1].Name != securitySource || got[1].Unreadable != nil || !got[1].Due {
		t.Errorf("second = %+v, want %s read and due", got[1], securitySource)
	}
}

func TestVerdictsTreatsANotEnabledSourceAsReadAndNotDue(t *testing.T) {
	fake := forge.NewFake()
	fake.SetSecurityAlertsRefusal(connectorhost.NotEnabled)
	r, _ := verdictRunner(t, fake)

	got, err := r.Verdicts([]string{securitySource})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Due || got[0].Unreadable != nil {
		t.Errorf("Verdicts = %+v, want %s read and not due", got, securitySource)
	}
}

func TestVerdictsFailsOnAnUnknownName(t *testing.T) {
	r, _ := verdictRunner(t, forge.NewFake())
	if got, err := r.Verdicts([]string{"nope"}); err == nil {
		t.Errorf("Verdicts = %+v, nil, want an unconfigured-chore error", got)
	}
}
