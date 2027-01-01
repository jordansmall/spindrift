package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/golden"
)

// demandFixture is the demand record's producer-written fixture (ADR 0074): one
// line per shape the writer can print, in the order below. A reader outside this
// module tests against it instead of importing the writer. `nix run
// .#regen-goldens` rewrites it.
const demandFixture = "../../contracts/demand/records.jsonl"

// TestDemandRecordFixture drives the real writers through every shape the
// record takes and holds the output equal to the committed fixture.
func TestDemandRecordFixture(t *testing.T) {
	reset := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	var stdout, stderr bytes.Buffer

	// The first answer has no source enabled; the second and third between them
	// show each verdict: due, not due until an instant, not due with nothing that
	// lifts it, and unreadable with its reason.
	security := [][]demandUnit{
		{},
		{
			{Name: "code", Due: true},
			{Name: "dependency", NextDue: "2030-01-02T03:04:05.000000001Z"},
		},
		{
			{Name: "code", Unreadable: true, Reason: "the forge refused to read the Security source's alerts for lack of permission: grant the alerts permission"},
			{Name: "dependency"},
		},
	}
	none := demandInProgress{Unmarked: []string{}, MarkedLocked: []string{}, MarkedFree: []string{}}
	for i, work := range []demandWork{
		{Ready: 3, Held: []demandHeld{}, InProgress: demandInProgress{
			Unmarked: []string{"12"}, MarkedLocked: []string{"14"}, MarkedFree: []string{"15"},
		}},
		{Ready: 1, HeldOnRoute: 2, Held: []demandHeld{
			{Issue: "20", Blocker: "acme/x#4", State: "open"},
			{Issue: "21", Blocker: "33", State: "unreadable", Error: "read issue 33: 502 bad gateway"},
		}, InProgress: none},
		{Ready: 0, Held: []demandHeld{}, InProgress: none},
	} {
		code := writeDemand(demandRecord{V: demandRecordVersion, Kinds: &demandKinds{
			Work: work, Research: demandIssueKind{Ready: 1, InProgress: none}, Security: security[i],
		}}, exitcode.DemandAnswered, &stdout, &stderr)
		if code != int(exitcode.DemandAnswered) {
			t.Fatalf("answered: exit code = %d", code)
		}
	}
	for _, f := range []struct {
		name string
		err  error
		want exitcode.Demand
	}{
		{"rate limited with reset", &forge.RateLimitError{Reset: reset, Err: errors.New("API rate limit exceeded")}, exitcode.DemandRateLimited},
		{"rate limited without reset", &forge.RateLimitError{Err: errors.New("API rate limit exceeded")}, exitcode.DemandRateLimited},
		{"tracker", errors.New("list issues: 502 bad gateway"), exitcode.DemandTracker},
		{"config", demandConfigError{errors.New("demand takes no arguments")}, exitcode.DemandConfigInvalid},
		{"internal", demandInternalError{errors.New("working directory: getwd failed")}, exitcode.DemandInternal},
	} {
		if code := writeDemandFailure(f.err, &stdout, &stderr); code != int(f.want) {
			t.Fatalf("%s: exit code = %d, want %d", f.name, code, f.want)
		}
	}

	path, err := filepath.Abs(demandFixture)
	if err != nil {
		t.Fatal(err)
	}
	if golden.Update() {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := golden.CompareOrUpdateText(path, stdout.Bytes(), golden.Update()); err != nil {
		t.Errorf("%v (UPDATE_GOLDENS=1 regenerates)", err)
	}
}
