package butler

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/ledger/ledgertest"
	"spindrift.dev/launcher/internal/testutil"
)

// runHookDispatcher runs onRun inside Run, the way a stop signal lands while
// a Box is running.
type runHookDispatcher struct {
	*dispatch.Fake
	onRun func()
}

func (d runHookDispatcher) Run() dispatch.Disposition {
	d.onRun()
	return d.Fake.Run()
}

// killRecorder is a WithStop kill seam that records the keys it was asked to
// kill and signals the first one.
type killRecorder struct {
	mu     sync.Mutex
	keys   []string
	killed chan struct{}
	err    error // returned from every kill
}

func newKillRecorder() *killRecorder { return &killRecorder{killed: make(chan struct{})} }

func (k *killRecorder) kill(key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.keys) == 0 {
		close(k.killed)
	}
	k.keys = append(k.keys, key)
	return k.err
}

func (k *killRecorder) got() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.keys...)
}

func TestSweep_StopBeforeBoxLeavesNoClaim(t *testing.T) {
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	seedDone(t, backend, "bugs", "head0", now.Add(-time.Hour))
	before, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	stop := make(chan struct{})
	close(stop)
	d := dispatch.NewFake()
	k := newKillRecorder()
	r := New(backend, fakeTree{head: "headsha", files: []string{"a.go"}}, forge.NewFake().AsIssueFiler(),
		func(dispatch.Chore) dispatch.Dispatcher { return d }, testRunPolicy(noRunEvery, "bugs"), func() time.Time { return now }).
		WithStop(stop, nil, k.kill)

	out, err := r.Sweep([]string{"bugs"})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if out.Kind != Stopped || out.Chore != "bugs" {
		t.Errorf("Outcome = %+v, want Kind=Stopped Chore=bugs", out)
	}
	if d.RunCalls != 0 {
		t.Errorf("Run calls = %d, want 0", d.RunCalls)
	}
	after, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if after.Commit != before.Commit {
		t.Errorf("Ledger tip moved %s -> %s, want no claim commit", before.Commit, after.Commit)
	}
}

func TestSweep_StopDuringBoxKillsAndSettlesStopped(t *testing.T) {
	readRecords := testutil.InstallPipeReporter(t)
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	// The seeded Done is older than every, so the unit is due apart from the
	// stopped run; releasing must not stamp a fresh Done that restarts the interval.
	const every = 30 * time.Minute
	seedDone(t, backend, "bugs", "head0", now.Add(-time.Hour))
	seeded, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	stop := make(chan struct{})
	k := newKillRecorder()
	d := runHookDispatcher{Fake: crashedDispatcher(), onRun: func() {
		close(stop)
		select {
		case <-k.killed:
		case <-time.After(5 * time.Second):
			t.Error("kill was never called after stop")
		}
	}}
	tree := fakeTree{head: "headsha", files: []string{"a.go"}}
	r := New(backend, tree, forge.NewFake().AsIssueFiler(),
		func(dispatch.Chore) dispatch.Dispatcher { return d }, testRunPolicy(every, "bugs"), func() time.Time { return now }).
		WithStop(stop, nil, k.kill)

	var out Outcome
	stdout := captureSweepOutput(t, r, func() { out, err = r.Sweep([]string{"bugs"}) })
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if out.Kind != Stopped || out.Chore != "bugs" {
		t.Errorf("Outcome = %+v, want Kind=Stopped Chore=bugs", out)
	}
	if want := []string{dispatchkey.Chore("bugs").String()}; len(k.got()) != 1 || k.got()[0] != want[0] {
		t.Errorf("kill keys = %v, want %v", k.got(), want)
	}

	tip, err := backend.Read("bugs")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if tip.State.Phase != ledger.Recorded || tip.State.ClaimedBy != nil {
		t.Errorf("tip Phase=%q ClaimedBy=%v, want Recorded and no claimant", tip.State.Phase, tip.State.ClaimedBy)
	}
	if tip.State.LastSwept != seeded.State.LastSwept || tip.State.Cursor != seeded.State.Cursor {
		t.Errorf("tip LastSwept=%q Cursor=%q, want unchanged %q/%q", tip.State.LastSwept, tip.State.Cursor, seeded.State.LastSwept, seeded.State.Cursor)
	}

	recs := readRecords()
	if len(recs) != 1 || recs[0].Event != "settled" || recs[0].Reason != dispatchrecord.ReasonStopped {
		t.Errorf("records = %+v, want one settled record with reason %q", recs, dispatchrecord.ReasonStopped)
	}
	if want := "#" + dispatchkey.Chore("bugs").String() + "  status=stopped"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout, want)
	}

	// The unit stays due: a later unsignalled sweep claims it at once rather
	// than waiting out the claim timeout.
	d2 := readyDispatcher()
	r2 := New(backend, tree, forge.NewFake().AsIssueFiler(),
		func(dispatch.Chore) dispatch.Dispatcher { return d2 }, testRunPolicy(every, "bugs"), func() time.Time { return now })
	out2, err := r2.Sweep([]string{"bugs"})
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if out2.Kind != Swept {
		t.Errorf("second Outcome = %+v, want Kind=Swept", out2)
	}
}

func TestSweep_NeverFiringStopChangesNothing(t *testing.T) {
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	k := newKillRecorder()
	d := readyDispatcher()
	r := New(backend, fakeTree{head: "headsha", files: []string{"a.go"}}, forge.NewFake().AsIssueFiler(),
		func(dispatch.Chore) dispatch.Dispatcher { return d }, testRunPolicy(noRunEvery, "bugs"), func() time.Time { return now }).
		WithStop(make(chan struct{}), make(chan struct{}), k.kill)

	out, err := r.Sweep([]string{"bugs"})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if out.Kind != Swept {
		t.Errorf("Outcome = %+v, want Kind=Swept", out)
	}
	if got := k.got(); len(got) != 0 {
		t.Errorf("kill keys = %v, want none", got)
	}
}

// A failed kill leaves the Box presumed running, so the sweep must settle the
// Box's real result rather than report Stopped and release a live claim.
func TestSweep_FailedKillSettlesRealResultNotStopped(t *testing.T) {
	backend := ledger.Local{Repo: ledgertest.NewRepo(t)}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	stop := make(chan struct{})
	k := newKillRecorder()
	k.err = errors.New("docker kill: no such container")
	d := runHookDispatcher{Fake: readyDispatcher(), onRun: func() {
		close(stop)
		select {
		case <-k.killed:
		case <-time.After(5 * time.Second):
			t.Error("kill was never called after stop")
		}
	}}
	r := New(backend, fakeTree{head: "headsha", files: []string{"a.go"}}, forge.NewFake().AsIssueFiler(),
		func(dispatch.Chore) dispatch.Dispatcher { return d }, testRunPolicy(noRunEvery, "bugs"), func() time.Time { return now }).
		WithStop(stop, nil, k.kill)
	var warn bytes.Buffer
	r.warn = &warn

	out, err := r.Sweep([]string{"bugs"})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if out.Kind != Swept {
		t.Errorf("Outcome = %+v, want Kind=Swept (real result, not Stopped)", out)
	}
	if want := "kill on stop: docker kill: no such container"; !strings.Contains(warn.String(), want) {
		t.Errorf("warn = %q, want it to contain %q", warn.String(), want)
	}
}
