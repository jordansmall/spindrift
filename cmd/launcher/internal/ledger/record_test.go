package ledger_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
)

func TestRecordKeepsStateWithoutClaimingOrFinishing(t *testing.T) {
	t.Parallel()
	b := ledger.Local{Repo: ledgertest.NewRepo(t)}
	at := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	claim, err := ledger.Claim(b, "security", ledger.Tip{}, ledger.ClaimedBy{Host: "h", Start: at.Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	done, err := ledger.Finish(b, "security", claim, ledger.State{LastSwept: "abc", Cursor: "c1"}, at.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	disp := map[string]ledger.AlertDisposition{"1": {State: ledger.AlertDeferred, FixPR: "9"}}

	rec, err := ledger.Record(b, "security", done, disp, at)
	if err != nil {
		t.Fatal(err)
	}
	read, err := b.Read("security")
	if err != nil {
		t.Fatal(err)
	}
	if read.Commit != rec.Commit || read.State.Phase != ledger.Recorded {
		t.Fatalf("tip = %+v, want the Recorded commit %s", read, rec.Commit)
	}
	if read.State.LastSwept != "abc" || read.State.Cursor != "c1" || !reflect.DeepEqual(read.State.AlertDispositions, disp) {
		t.Errorf("state = %+v, want position carried and dispositions recorded", read.State)
	}

	totals, err := ledger.DayTotals(b, "security", at)
	if err != nil {
		t.Fatal(err)
	}
	if want := (ledger.Totals{Claims: 1}); totals != want {
		t.Errorf("DayTotals = %+v, want %+v: a Recorded state is neither a claim nor a Done", totals, want)
	}

	next, err := ledger.Claim(b, "security", rec, ledger.ClaimedBy{Host: "h", Start: at})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(next.State.AlertDispositions, disp) || next.State.LastSwept != "abc" {
		t.Errorf("claim over Recorded = %+v, want dispositions and position carried", next.State)
	}
}

func TestRecordLosesTheRaceOnAMovedTip(t *testing.T) {
	t.Parallel()
	b := ledger.Local{Repo: ledgertest.NewRepo(t)}
	at := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	stale := ledger.Tip{}
	if _, err := ledger.Claim(b, "security", ledger.Tip{}, ledger.ClaimedBy{Host: "h", Start: at}); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Record(b, "security", stale, nil, at); !errors.Is(err, ledger.ErrLostRace) {
		t.Fatalf("Record on a moved tip: err = %v, want ErrLostRace", err)
	}
}

func TestRecordRefusesAClaimedTip(t *testing.T) {
	t.Parallel()
	b := ledger.Local{Repo: ledgertest.NewRepo(t)}
	at := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	claim, err := ledger.Claim(b, "security", ledger.Tip{}, ledger.ClaimedBy{Host: "h", Start: at})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Record(b, "security", claim, nil, at); !errors.Is(err, ledger.ErrClaimed) {
		t.Fatalf("Record on a Claimed tip: err = %v, want ErrClaimed", err)
	}
	read, err := b.Read("security")
	if err != nil {
		t.Fatal(err)
	}
	if read.Commit != claim.Commit {
		t.Errorf("tip moved to %s, want the claim %s untouched", read.Commit, claim.Commit)
	}
}
