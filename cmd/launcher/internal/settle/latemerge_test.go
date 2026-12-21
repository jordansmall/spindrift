package settle

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostop"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/seamtest"
)

// day is the unit the late-merge tests count windows in.
const day = 24 * time.Hour

// lateMergeClaim is the claim time writeSettledLog stamps; lateMergeNow is a
// clock a day later, inside LateMergeWindow.
var (
	lateMergeClaim = time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	lateMergeNow   = lateMergeClaim.Add(day)
)

// writeSettledLog writes issue-<key>.log: a stamp, one pass, then a
// dispatch_settled op with the given reason and PR.
func writeSettledLog(t *testing.T, root, key, reason, prURL string) (id, path string) {
	t.Helper()
	return writeLogAt(t, root, key, lateMergeClaim, "complete", reason, prURL)
}

func writeLogAt(t *testing.T, root, key string, ts time.Time, state, reason, prURL string) (id, path string) {
	t.Helper()
	id = "work:" + key + "@x"
	dir := hostpaths.LogDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "issue-"+key+".log")
	body := hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpDispatchStart, Start: &hostop.DispatchStart{
		RecordID: id, Kind: "work", DispatchKey: key, ClaimTime: ts, Started: ts, HostToken: "tok-" + key,
	}}) +
		seamtest.Line(driverkit.Event{Kind: driverkit.KindResult, Timestamp: seamtest.Millis("2026-05-01T09:00:00Z"), Text: "done"}) +
		hostop.EncodeSpindriftOp(hostop.SpindriftOp{Op: hostop.OpDispatchSettled, Settled: &hostop.DispatchSettled{
			RecordID: id, State: state, Reason: reason, PRURL: prURL, HostToken: "tok-" + key,
		}})
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return id, path
}

func storedRecordsByID(t *testing.T, root string) map[string]dispatchrecord.Record {
	t.Helper()
	return storedRecordsFiltered(t, root, func(err error) error { return err })
}

// storedRecordsSkippingUnreadable is storedRecordsByID that also accepts the
// Ingest error for logs the store could not decode, by the rule LateMerges
// applies.
func storedRecordsSkippingUnreadable(t *testing.T, root string) map[string]dispatchrecord.Record {
	t.Helper()
	return storedRecordsFiltered(t, root, func(err error) error {
		return skipUnreadable(io.Discard, map[string]bool{}, err)
	})
}

func storedRecordsFiltered(t *testing.T, root string, ingestErr func(error) error) map[string]dispatchrecord.Record {
	t.Helper()
	store, err := dispatchrecord.Open(root, testDrivers)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Ingest(); ingestErr(err) != nil {
		t.Fatal(err)
	}
	recs, err := store.Records()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]dispatchrecord.Record{}
	for _, r := range recs {
		out[r.ID] = r
	}
	return out
}

func TestLateMerges(t *testing.T) {
	root := t.TempDir()
	fc := forge.NewFake()
	const prA, prB, prC, prD = "https://x/pull/1", "https://x/pull/2", "https://x/pull/3", "https://x/pull/4"
	idA, pathA := writeSettledLog(t, root, "1", dispatchrecord.ReasonAutoMergeEnqueued, prA)
	idB, _ := writeSettledLog(t, root, "2", dispatchrecord.ReasonManual, prB)
	idC, pathC := writeSettledLog(t, root, "3", dispatchrecord.ReasonMergeBlocked, prC)
	idD, _ := writeSettledLog(t, root, "4", dispatchrecord.ReasonManual, prD) // PR unknown to the forge: PRState errors
	fc.SetPR("a", forge.PR{URL: prA})
	fc.SetPR("b", forge.PR{URL: prB})
	fc.SetPR("c", forge.PR{URL: prC})
	fc.SetPRState(prA, forge.PRMerged)
	fc.SetPRState(prB, forge.PRClosed)
	fc.SetPRState(prC, forge.PRMerged)

	// Ingest, then lose C's log: its Record is stored but cannot be appended to.
	storedRecordsByID(t, root)
	if err := os.Remove(pathC); err != nil {
		t.Fatal(err)
	}

	var w bytes.Buffer
	merged, err := LateMerges(root, testDrivers, fc, fc, lateMergeNow, &w)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || merged[0] != idA {
		t.Fatalf("merged = %v, want [%s]", merged, idA)
	}
	if !strings.Contains(w.String(), idD) || strings.Count(w.String(), "??") != 1 {
		t.Fatalf("warnings = %q, want exactly one naming %s", w.String(), idD)
	}

	recs := storedRecordsByID(t, root)
	a := recs[idA]
	if a.Outcome != "complete" || a.Reason != dispatchrecord.ReasonMerged || a.PRURL != prA {
		t.Fatalf("A = %+v, want complete/merged keeping its PR", a)
	}
	if recs[idB].Reason != dispatchrecord.ReasonManual {
		t.Fatalf("B reason = %q, want unchanged manual (PR closed unmerged)", recs[idB].Reason)
	}
	if c, ok := recs[idC]; !ok || c.Reason != dispatchrecord.ReasonMergeBlocked {
		t.Fatalf("C reason = %q, want present and unchanged merge-blocked", recs[idC].Reason)
	}

	before, err := os.Stat(pathA)
	if err != nil {
		t.Fatal(err)
	}
	w.Reset()
	merged, err = LateMerges(root, testDrivers, fc, fc, lateMergeNow, &w)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(pathA)
	if len(merged) != 0 || after.Size() != before.Size() {
		t.Fatalf("second run merged %v, size %d -> %d; want no-op", merged, before.Size(), after.Size())
	}
}

// nameUnknownDriver rewrites the log at path to stamp a Driver this Harness
// does not carry, so the store cannot decode it.
func nameUnknownDriver(t *testing.T, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	named := strings.Replace(string(body), `"host_token"`, `"driver":"no-such-driver","host_token"`, 1)
	if named == string(body) {
		t.Fatal("fixture did not gain a driver")
	}
	if err := os.WriteFile(path, []byte(named), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A log the store cannot decode (here, one naming a Driver this Harness does
// not carry) is warned about once, by name, and does not stop the Records that
// could be read from upgrading.
func TestLateMerges_SkipsUndecodableLog(t *testing.T) {
	root := t.TempDir()
	fc := forge.NewFake()
	const prGood, prBad = "https://x/pull/1", "https://x/pull/2"
	idGood, _ := writeSettledLog(t, root, "1", dispatchrecord.ReasonAutoMergeEnqueued, prGood)
	_, badPath := writeSettledLog(t, root, "2", dispatchrecord.ReasonAutoMergeEnqueued, prBad)
	nameUnknownDriver(t, badPath)
	fc.SetPRState(prGood, forge.PRMerged)
	fc.SetPRState(prBad, forge.PRMerged)

	var w bytes.Buffer
	merged, err := LateMerges(root, testDrivers, fc, fc, lateMergeNow, &w)
	if err != nil {
		t.Fatalf("LateMerges = %v, want the unreadable log to be a warning", err)
	}
	if len(merged) != 1 || merged[0] != idGood {
		t.Fatalf("merged = %v, want [%s]", merged, idGood)
	}
	if n := strings.Count(w.String(), filepath.Base(badPath)); n != 1 {
		t.Fatalf("warnings = %q, want the bad log named once, got %d", w.String(), n)
	}
	if r := storedRecordsSkippingUnreadable(t, root)[idGood]; r.Reason != dispatchrecord.ReasonMerged {
		t.Fatalf("good Record reason = %q, want merged", r.Reason)
	}
}

// An upgraded Record's chain holds a satellite the store cannot decode, so the
// full ingest and the post-upgrade chain re-ingest both meet it; it is still
// named once.
func TestLateMerges_UnreadableChainSatelliteWarnsOnce(t *testing.T) {
	root := t.TempDir()
	fc := forge.NewFake()
	const prGood = "https://x/pull/1"
	idGood, _ := writeSettledLog(t, root, "1", dispatchrecord.ReasonAutoMergeEnqueued, prGood)
	_, satPath := writeSettledLog(t, root, "1-fix-1", dispatchrecord.ReasonAutoMergeEnqueued, prGood)
	nameUnknownDriver(t, satPath)
	fc.SetPRState(prGood, forge.PRMerged)

	var w bytes.Buffer
	merged, err := LateMerges(root, testDrivers, fc, fc, lateMergeNow, &w)
	if err != nil {
		t.Fatalf("LateMerges = %v, want the unreadable satellite to be a warning", err)
	}
	if len(merged) != 1 || merged[0] != idGood {
		t.Fatalf("merged = %v, want [%s]", merged, idGood)
	}
	if n := strings.Count(w.String(), filepath.Base(satPath)); n != 1 {
		t.Fatalf("warnings = %q, want the satellite named once, got %d", w.String(), n)
	}
	if r := storedRecordsSkippingUnreadable(t, root)[idGood]; r.Reason != dispatchrecord.ReasonMerged {
		t.Fatalf("good Record reason = %q, want merged", r.Reason)
	}
}

// A store failure at the full ingest fails the sweep; only unreadable logs are
// warnings. The log dir turned into a regular file makes os.ReadDir fail with
// ENOTDIR after the store has opened.
func TestLateMerges_IngestStoreErrorFails(t *testing.T) {
	root := t.TempDir()
	dir := hostpaths.LogDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := dispatchrecord.Open(root, testDrivers)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LateMerges(root, testDrivers, forge.NewFake(), forge.NewFake(), lateMergeNow, &bytes.Buffer{}); err == nil {
		t.Fatal("LateMerges = nil, want the ingest failure")
	}
}

// swapLogDirOnSecondPRState turns the log dir into a regular file on its
// second PRState call, after the first Record's append has landed.
type swapLogDirOnSecondPRState struct {
	*forge.Fake
	t     *testing.T
	root  string
	calls int
}

func (f *swapLogDirOnSecondPRState) PRState(url string) (forge.PRState, error) {
	f.calls++
	if f.calls == 2 {
		dir := hostpaths.LogDir(f.root)
		if err := os.RemoveAll(dir); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(dir, nil, 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	return f.Fake.PRState(url)
}

// A store failure at the post-upgrade chain re-ingest fails the sweep, not
// only one at the full ingest: the log dir turns into a regular file after the
// first append, so that chain's ReadDir fails with ENOTDIR.
func TestLateMerges_ChainIngestStoreErrorFails(t *testing.T) {
	root := t.TempDir()
	fc := forge.NewFake()
	const prA, prB = "https://x/pull/1", "https://x/pull/2"
	writeSettledLog(t, root, "1", dispatchrecord.ReasonAutoMergeEnqueued, prA)
	writeSettledLog(t, root, "2", dispatchrecord.ReasonAutoMergeEnqueued, prB)
	fc.SetPRState(prA, forge.PRMerged)
	fc.SetPRState(prB, forge.PRMerged)
	pr := &swapLogDirOnSecondPRState{Fake: fc, t: t, root: root}
	if _, err := LateMerges(root, testDrivers, pr, fc, lateMergeNow, &bytes.Buffer{}); err == nil {
		t.Fatal("LateMerges = nil, want the chain re-ingest failure")
	}
}

func TestLateMerges_NoLogDirLeavesNothingBehind(t *testing.T) {
	root := t.TempDir()
	merged, err := LateMerges(root, testDrivers, forge.NewFake(), forge.NewFake(), lateMergeNow, &bytes.Buffer{})
	if err != nil || len(merged) != 0 {
		t.Fatalf("LateMerges = %v, %v; want no-op", merged, err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("root has %d entries, want none (store must not be created)", len(entries))
	}
}

// askedPR records the URLs LateMerges hands to PRState.
type askedPR struct {
	forge.PRForge
	asked []string
}

func (a *askedPR) PRState(u string) (forge.PRState, error) {
	a.asked = append(a.asked, u)
	return a.PRForge.PRState(u)
}

// Only a Complete settle with a dispatchrecord.ReasonLeavesPROpen reason, a
// usable PR URL, and a claim inside LateMergeWindow is asked about; the forge
// must never see the rest, and a PR that merged outside the filter stays as
// stored.
func TestLateMerges_SkipsRecordsOutsideTheCandidateSet(t *testing.T) {
	const pr = "https://x/pull/9"
	old := lateMergeNow.Add(-LateMergeWindow - time.Hour)
	for _, tc := range []struct {
		name  string
		claim time.Time
		state string
		url   string
	}{
		{"older than the window", old, "complete", pr},
		{"failed outcome", lateMergeClaim, "failed", pr},
		{"empty PR URL", lateMergeClaim, "complete", ""},
		{"flag-shaped PR URL", lateMergeClaim, "complete", "--repo=evil"},
		{"relative PR URL", lateMergeClaim, "complete", "/pull/9"},
		{"non-http PR URL", lateMergeClaim, "complete", "file:///etc/passwd"},
		{"hostless PR URL", lateMergeClaim, "complete", "https:///pull/9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			fake := forge.NewFake()
			fake.SetPRState(pr, forge.PRMerged)
			fake.SetPRState(tc.url, forge.PRMerged)
			fc := &askedPR{PRForge: fake}
			id, path := writeLogAt(t, root, "9", tc.claim, tc.state, dispatchrecord.ReasonManual, tc.url)
			before, _ := os.Stat(path)

			var w bytes.Buffer
			merged, err := LateMerges(root, testDrivers, fc, nil, lateMergeNow, &w)
			if err != nil {
				t.Fatal(err)
			}
			after, _ := os.Stat(path)
			if len(merged) != 0 || w.Len() != 0 || after.Size() != before.Size() {
				t.Fatalf("merged %v, warnings %q, size %d -> %d; want untouched", merged, w.String(), before.Size(), after.Size())
			}
			if got := storedRecordsByID(t, root)[id].Reason; got != dispatchrecord.ReasonManual {
				t.Fatalf("reason = %q, want unchanged manual", got)
			}
			if len(fc.asked) != 0 {
				t.Fatalf("forge asked about %v, want nothing", fc.asked)
			}
		})
	}
}

func TestLateMerges_UpgradesClaimJustInsideTheWindow(t *testing.T) {
	root := t.TempDir()
	fc := forge.NewFake()
	const pr = "https://x/pull/9"
	fc.SetPRState(pr, forge.PRMerged)
	id, _ := writeLogAt(t, root, "9", lateMergeNow.Add(-LateMergeWindow+time.Hour), "complete", dispatchrecord.ReasonManual, pr)
	merged, err := LateMerges(root, testDrivers, fc, fc, lateMergeNow, &bytes.Buffer{})
	if err != nil || len(merged) != 1 || merged[0] != id {
		t.Fatalf("merged = %v, %v; want [%s]", merged, err, id)
	}
}

// A rate-limited forge ends the sweep: one PRState call, no per-Record warning
// flood, and the error names the rate limit.
func TestLateMerges_StopsAtFirstRateLimit(t *testing.T) {
	root := t.TempDir()
	fake := forge.NewFake()
	const prA, prB, prC = "https://x/pull/1", "https://x/pull/2", "https://x/pull/3"
	for i, u := range []string{prA, prB, prC} {
		writeSettledLog(t, root, fmt.Sprint(i+1), dispatchrecord.ReasonManual, u)
		fake.SetPRState(u, forge.PRMerged)
	}
	fake.PRStateErr = &forge.RateLimitError{Err: errors.New("HTTP 403")}
	fc := &askedPR{PRForge: fake}

	var w bytes.Buffer
	merged, err := LateMerges(root, testDrivers, fc, nil, lateMergeNow, &w)
	if !errors.Is(err, forge.ErrRateLimit) {
		t.Fatalf("err = %v, want one wrapping forge.ErrRateLimit", err)
	}
	if len(fc.asked) != 1 || len(merged) != 0 {
		t.Fatalf("asked %v, merged %v; want exactly one PRState call and no merges", fc.asked, merged)
	}
	if n := strings.Count(w.String(), "??"); n != 0 {
		t.Fatalf("warnings = %q, want none", w.String())
	}
}

// Merges appended before the rate limit hits are kept and returned.
func TestLateMerges_RateLimitKeepsEarlierMerges(t *testing.T) {
	root := t.TempDir()
	fake := forge.NewFake()
	for _, k := range []string{"1", "2", "3"} {
		writeSettledLog(t, root, k, dispatchrecord.ReasonManual, "https://x/pull/"+k)
		fake.SetPRState("https://x/pull/"+k, forge.PRMerged)
	}
	fake.PRStateErrs = []error{nil, &forge.RateLimitError{Err: errors.New("HTTP 403")}}
	fc := &askedPR{PRForge: fake}

	merged, err := LateMerges(root, testDrivers, fc, nil, lateMergeNow, &bytes.Buffer{})
	if !errors.Is(err, forge.ErrRateLimit) {
		t.Fatalf("err = %v, want one wrapping forge.ErrRateLimit", err)
	}
	if len(fc.asked) != 2 || len(merged) != 1 {
		t.Fatalf("asked %v, merged %v; want two calls and one merge", fc.asked, merged)
	}
	if got := storedRecordsByID(t, root)[merged[0]].Reason; got != dispatchrecord.ReasonMerged {
		t.Fatalf("reason = %q, want merged (re-ingested before returning)", got)
	}
}

func TestClaimLateMergeSweep_Throttles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(hostpaths.LogDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	claim := func(at time.Time) bool {
		t.Helper()
		ok, err := ClaimLateMergeSweep(root, at)
		if err != nil {
			t.Fatalf("ClaimLateMergeSweep(%v): %v", at, err)
		}
		return ok
	}
	if !claim(lateMergeNow) {
		t.Fatal("first claim refused, want ok")
	}
	if claim(lateMergeNow.Add(time.Minute)) {
		t.Fatal("claim inside LateMergeSweepInterval ok, want refused")
	}
	if !claim(lateMergeNow.Add(LateMergeSweepInterval)) {
		t.Fatal("claim at LateMergeSweepInterval refused, want ok")
	}
}

// A stamp ahead of now (clock stepped back, or a hand-edited file) must not
// refuse claims until the clock catches up.
func TestClaimLateMergeSweep_FutureStampIsStale(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(hostpaths.LogDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := ClaimLateMergeSweep(root, lateMergeNow.Add(24*time.Hour)); err != nil || !ok {
		t.Fatalf("seed claim = ok %v, err %v, want ok", ok, err)
	}
	if ok, err := ClaimLateMergeSweep(root, lateMergeNow); err != nil || !ok {
		t.Fatalf("claim behind a future stamp = ok %v, err %v, want ok", ok, err)
	}
}

func TestClaimLateMergeSweep_RefusedWhileAnotherClaimantHoldsTheLock(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(hostpaths.LogDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(hostpaths.LateMergeSweepLock(root), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if ok, err := ClaimLateMergeSweep(root, lateMergeNow); err != nil || ok {
		t.Fatalf("claim while locked = ok %v, err %v, want refused", ok, err)
	}
	_ = f.Close()
	if ok, err := ClaimLateMergeSweep(root, lateMergeNow); err != nil || !ok {
		t.Fatalf("claim after unlock = ok %v, err %v, want ok", ok, err)
	}
}

func TestClaimLateMergeSweep_NoLogDirCreatesNothing(t *testing.T) {
	root := t.TempDir()
	if ok, err := ClaimLateMergeSweep(root, lateMergeNow); err != nil || ok {
		t.Fatalf("claim = ok %v, err %v, want refused", ok, err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("root has %d entries, want none", len(entries))
	}
}

// A late merge's re-settle carries the forge's merge commit onto the Record;
// a failed read still upgrades the Record, warns, and leaves it empty.
func TestLateMerges_FillsMergeCommit(t *testing.T) {
	root := t.TempDir()
	fc := forge.NewFake()
	const prA, prB = "https://x/pull/1", "https://x/pull/2"
	idA, _ := writeSettledLog(t, root, "1", dispatchrecord.ReasonManual, prA)
	fc.SetPR("a", forge.PR{URL: prA})
	fc.SetPRState(prA, forge.PRMerged)
	fc.SetMergeCommit(prA, "abc123")

	merged, err := LateMerges(root, testDrivers, fc, fc, lateMergeNow, &bytes.Buffer{})
	if err != nil || len(merged) != 1 {
		t.Fatalf("LateMerges = %v, %v; want one merged", merged, err)
	}
	if got := storedRecordsByID(t, root)[idA].MergeCommit; got != "abc123" {
		t.Fatalf("MergeCommit = %q, want abc123", got)
	}

	idB, _ := writeSettledLog(t, root, "2", dispatchrecord.ReasonManual, prB)
	fc.SetPR("b", forge.PR{URL: prB})
	fc.SetPRState(prB, forge.PRMerged)
	fc.MergeCommitErr = errors.New("boom")
	var w bytes.Buffer
	merged, err = LateMerges(root, testDrivers, fc, fc, lateMergeNow, &w)
	if err != nil || len(merged) != 1 || merged[0] != idB {
		t.Fatalf("LateMerges = %v, %v; want %s merged despite the failed read", merged, err, idB)
	}
	b := storedRecordsByID(t, root)[idB]
	if b.Reason != dispatchrecord.ReasonMerged || b.MergeCommit != "" {
		t.Fatalf("B = reason %q merge commit %q, want merged with none", b.Reason, b.MergeCommit)
	}
	if !strings.Contains(w.String(), "boom") || strings.Count(w.String(), "??") != 1 {
		t.Fatalf("warnings = %q, want one naming the read failure", w.String())
	}
}

func TestSkipUnreadable_OnlyUnreadableLogsAreWarnings(t *testing.T) {
	var w bytes.Buffer
	storeErr := errors.New("disk full")
	if got := skipUnreadable(&w, map[string]bool{}, storeErr); got != storeErr || w.Len() != 0 {
		t.Fatalf("skipUnreadable(store error) = %v, warned %q; want the error back, no warning", got, w.String())
	}
	unreadable := fmt.Errorf("%w: a.log", dispatchrecord.ErrUnreadableLog)
	if got := skipUnreadable(&w, map[string]bool{}, unreadable); got != nil || !strings.Contains(w.String(), "a.log") {
		t.Fatalf("skipUnreadable(unreadable) = %v, warned %q; want nil and a warning naming the log", got, w.String())
	}
	w.Reset()
	mixed := errors.Join(fmt.Errorf("%w: b.log", dispatchrecord.ErrUnreadableLog), storeErr)
	if got := skipUnreadable(&w, map[string]bool{}, mixed); got != mixed || w.Len() != 0 {
		t.Fatalf("skipUnreadable(mixed) = %v, warned %q; want the error back, no warning", got, w.String())
	}
}

func TestLateMerges_SuccessStampWidensWindow(t *testing.T) {
	old := lateMergeNow.Add(-30 * day)
	for _, tc := range []struct {
		name  string
		stamp string // written verbatim; "-" writes none
		want  bool
	}{
		{"no stamp keeps the fixed window", "-", false},
		{"stamp reaches back a window from the last sweep", lateMergeNow.Add(-25 * day).Format(time.RFC3339), true},
		{"unparseable stamp is ignored", "garbage", false},
		{"future stamp is ignored", lateMergeNow.Add(48 * time.Hour).Format(time.RFC3339), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			fc := forge.NewFake()
			const pr = "https://x/pull/9"
			fc.SetPRState(pr, forge.PRMerged)
			id, _ := writeLogAt(t, root, "9", old, "complete", dispatchrecord.ReasonManual, pr)
			if tc.stamp != "-" {
				writeSweepStamp(t, root, tc.stamp)
			}
			merged, err := LateMerges(root, testDrivers, fc, fc, lateMergeNow, &bytes.Buffer{})
			if err != nil {
				t.Fatal(err)
			}
			if got := len(merged) == 1 && merged[0] == id; got != tc.want {
				t.Fatalf("merged = %v, want upgraded=%v", merged, tc.want)
			}
		})
	}
}

func TestLateMerges_WritesSuccessStampOnlyOnSuccess(t *testing.T) {
	root := t.TempDir()
	fake := forge.NewFake()
	const pr = "https://x/pull/1"
	writeSettledLog(t, root, "1", dispatchrecord.ReasonManual, pr)
	fake.SetPRState(pr, forge.PRMerged)
	stampPath := hostpaths.LateMergeSweepSuccess(root)

	fake.PRStateErr = &forge.RateLimitError{Err: errors.New("HTTP 403")}
	if _, err := LateMerges(root, testDrivers, fake, nil, lateMergeNow, &bytes.Buffer{}); !errors.Is(err, forge.ErrRateLimit) {
		t.Fatalf("err = %v, want rate limit", err)
	}
	if _, err := os.Stat(stampPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stamp after a rate-limited sweep: %v, want none", err)
	}

	prior := lateMergeNow.Add(-time.Hour).Format(time.RFC3339)
	writeSweepStamp(t, root, prior)
	if _, err := LateMerges(root, testDrivers, fake, nil, lateMergeNow, &bytes.Buffer{}); !errors.Is(err, forge.ErrRateLimit) {
		t.Fatalf("err = %v, want rate limit", err)
	}
	if got, _ := os.ReadFile(stampPath); string(got) != prior {
		t.Fatalf("stamp after a failed sweep = %q, want unchanged %q", got, prior)
	}

	fake.PRStateErr = nil
	if _, err := LateMerges(root, testDrivers, fake, nil, lateMergeNow, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(stampPath); string(got) != lateMergeNow.UTC().Format(time.RFC3339) {
		t.Fatalf("stamp after a good sweep = %q, want now", got)
	}
}

// heldClaimFixture is a Record claimed 25 days before lateMergeNow, in reach of
// a sweep only through a stamp 30 days old.
func heldClaimFixture(t *testing.T) (root, id, path string, claim time.Time) {
	t.Helper()
	root = t.TempDir()
	claim = lateMergeNow.Add(-25 * day)
	id, path = writeLogAt(t, root, "9", claim, "complete", dispatchrecord.ReasonManual, "https://x/pull/9")
	old := lateMergeNow.Add(-30 * day).Format(time.RFC3339)
	writeSweepStamp(t, root, old)
	return root, id, path, claim
}

func TestLateMerges_FailedCheckHoldsStampAtClaim(t *testing.T) {
	root, id, _, claim := heldClaimFixture(t)
	fake := forge.NewFake()
	fake.SetPRState("https://x/pull/9", forge.PRMerged)
	fake.PRStateErr = errors.New("HTTP 503")

	merged, err := LateMerges(root, testDrivers, fake, nil, lateMergeNow, &bytes.Buffer{})
	if err != nil || len(merged) != 0 {
		t.Fatalf("merged, err = %v, %v; want none, nil", merged, err)
	}
	want := claim.Add(LateMergeWindow).UTC().Format(time.RFC3339)
	if got, _ := os.ReadFile(hostpaths.LateMergeSweepSuccess(root)); string(got) != want {
		t.Fatalf("stamp = %q, want claim+window %q, not now", got, want)
	}

	fake.PRStateErr = nil
	merged, err = LateMerges(root, testDrivers, fake, nil, lateMergeNow.Add(time.Hour), &bytes.Buffer{})
	if err != nil || len(merged) != 1 || merged[0] != id {
		t.Fatalf("retry merged, err = %v, %v; want [%s], nil", merged, err, id)
	}
}

func TestLateMerges_FailedAppendHoldsStampAtClaim(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores a read-only log")
	}
	root, _, path, claim := heldClaimFixture(t)
	fake := forge.NewFake()
	fake.SetPRState("https://x/pull/9", forge.PRMerged)
	storedRecordsByID(t, root)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}

	merged, err := LateMerges(root, testDrivers, fake, nil, lateMergeNow, &bytes.Buffer{})
	if err != nil || len(merged) != 0 {
		t.Fatalf("merged, err = %v, %v; want none, nil", merged, err)
	}
	want := claim.Add(LateMergeWindow).UTC().Format(time.RFC3339)
	if got, _ := os.ReadFile(hostpaths.LateMergeSweepSuccess(root)); string(got) != want {
		t.Fatalf("stamp = %q, want claim+window %q, not now", got, want)
	}
}

func TestLateMerges_StampWriteFailureWarnsButSweepSucceeds(t *testing.T) {
	root := t.TempDir()
	fake := forge.NewFake()
	const pr = "https://x/pull/1"
	id, _ := writeSettledLog(t, root, "1", dispatchrecord.ReasonManual, pr)
	fake.SetPRState(pr, forge.PRMerged)
	// A directory at the stamp path makes the final rename fail.
	if err := os.Mkdir(hostpaths.LateMergeSweepSuccess(root), 0o755); err != nil {
		t.Fatal(err)
	}

	var w bytes.Buffer
	merged, err := LateMerges(root, testDrivers, fake, nil, lateMergeNow, &w)
	if err != nil || len(merged) != 1 || merged[0] != id {
		t.Fatalf("merged, err = %v, %v; want [%s], nil", merged, err, id)
	}
	if !strings.Contains(w.String(), "?? ") || !strings.Contains(w.String(), "late-merge sweep stamp") {
		t.Fatalf("warnings = %q, want one naming the stamp", w.String())
	}
}

func TestLateMerges_RepeatedFailureHoldsOnlyWithinHoldLimit(t *testing.T) {
	root := t.TempDir()
	claim := lateMergeNow.Add(-90 * day)
	const pr = "https://x/pull/9"
	writeLogAt(t, root, "9", claim, "complete", dispatchrecord.ReasonManual, pr)
	stampPath := hostpaths.LateMergeSweepSuccess(root)
	writeSweepStamp(t, root, claim.Add(10*day).Format(time.RFC3339))
	fake := forge.NewFake()
	fake.PRStateErr = errors.New("HTTP 404")
	sweep := func(at time.Time) (stamp string, asked bool) {
		t.Helper()
		var w bytes.Buffer
		if _, err := LateMerges(root, testDrivers, fake, nil, at, &w); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(stampPath)
		return string(got), strings.Contains(w.String(), "could not read state")
	}
	held := claim.Add(LateMergeWindow).UTC().Format(time.RFC3339)

	for _, d := range []time.Duration{15 * day, 20 * day, 27 * day} {
		if got, asked := sweep(claim.Add(d)); got != held || !asked {
			t.Fatalf("sweep at claim+%v: stamp = %q asked = %v, want %q held and asked", d, got, asked, held)
		}
	}
	past := claim.Add(2*LateMergeWindow + day)
	if got, asked := sweep(past); got != past.UTC().Format(time.RFC3339) || !asked {
		t.Fatalf("sweep past the hold limit: stamp = %q asked = %v, want now and asked", got, asked)
	}
	if got, asked := sweep(past.Add(time.Hour)); asked {
		t.Fatalf("sweep after the stamp advanced still asked the forge (stamp %q)", got)
	}
}

func TestLateMerges_YoungerFailureHoldsWhenOlderIsPastHoldLimit(t *testing.T) {
	root := t.TempDir()
	young := lateMergeNow.Add(-20 * day)
	writeLogAt(t, root, "1", lateMergeNow.Add(-30*day), "complete", dispatchrecord.ReasonManual, "https://x/pull/1")
	writeLogAt(t, root, "2", young, "complete", dispatchrecord.ReasonManual, "https://x/pull/2")
	writeSweepStamp(t, root, lateMergeNow.Add(-40*day).Format(time.RFC3339))
	fake := forge.NewFake()
	fake.PRStateErr = errors.New("HTTP 404")

	if _, err := LateMerges(root, testDrivers, fake, nil, lateMergeNow, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	want := young.Add(LateMergeWindow).UTC().Format(time.RFC3339)
	if got, _ := os.ReadFile(hostpaths.LateMergeSweepSuccess(root)); string(got) != want {
		t.Fatalf("stamp = %q, want the younger claim+window %q", got, want)
	}
}

// writeSweepStamp writes stamp verbatim as the late-merge success stamp.
func writeSweepStamp(t *testing.T, root, stamp string) {
	t.Helper()
	if err := os.WriteFile(hostpaths.LateMergeSweepSuccess(root), []byte(stamp), 0o644); err != nil {
		t.Fatal(err)
	}
}
