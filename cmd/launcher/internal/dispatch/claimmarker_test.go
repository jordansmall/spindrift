package dispatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/runner"
)

var markerClaimTime = time.Date(2026, 3, 4, 5, 6, 7, 8, time.UTC)

type claimMarkerFile struct {
	Kind      string `json:"kind"`
	RecordID  string `json:"record_id"`
	ClaimTime string `json:"claim_time"`
}

func readClaimMarker(t *testing.T, pwd, number string) claimMarkerFile {
	t.Helper()
	b, err := os.ReadFile(issueClaimMarkerPath(pwd, number))
	if err != nil {
		t.Fatalf("read claim marker: %v", err)
	}
	var m claimMarkerFile
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("parse claim marker %q: %v", b, err)
	}
	return m
}

func assertNoClaimMarker(t *testing.T, pwd, number string) {
	t.Helper()
	if _, err := os.Stat(issueClaimMarkerPath(pwd, number)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("claim marker: want absent, stat err = %v", err)
	}
}

func newMarkerFactory(t *testing.T, dir string, r runner.Runner, cfg Config) *Factory {
	t.Helper()
	f, err := NewFactory(cfg, dir, r, fakeDriver{}, fakeClock(markerClaimTime, new([]time.Duration)))
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	t.Cleanup(f.Cleanup)
	return f
}

func TestFactoryClaim_HoldsLockAndWritesMarker(t *testing.T) {
	dir := tempLogDir(t)
	cfg := retryConfig(1, 0, 0)
	f := newMarkerFactory(t, dir, runner.NewFake(), cfg)

	c, err := f.Claim("7")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	defer c.Release()

	if _, err := ClaimIssue(dir, "7"); !errors.Is(err, ErrIssueClaimed) {
		t.Fatalf("ClaimIssue while claimed: want ErrIssueClaimed, got %v", err)
	}
	m := readClaimMarker(t, dir, "7")
	if m.Kind != cfg.kindName() {
		t.Errorf("kind = %q, want %q", m.Kind, cfg.kindName())
	}
	if want := dispatchrecord.RecordID(cfg.kindName(), "7", markerClaimTime); m.RecordID != want {
		t.Errorf("record_id = %q, want %q", m.RecordID, want)
	}
	if m.ClaimTime != "2026-03-04T05:06:07.000000008Z" {
		t.Errorf("claim_time = %q", m.ClaimTime)
	}
}

func TestClaimRelease_FreesLockAndRemovesMarker(t *testing.T) {
	dir := tempLogDir(t)
	f := newMarkerFactory(t, dir, runner.NewFake(), retryConfig(1, 0, 0))
	c, err := f.Claim("7")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	c.Release()
	c.Release() // idempotent

	assertNoClaimMarker(t, dir, "7")
	release, err := ClaimIssue(dir, "7")
	if err != nil {
		t.Fatalf("ClaimIssue after Release: %v", err)
	}
	release()
}

func TestFactoryClaim_HeldLockKeepsHoldersMarker(t *testing.T) {
	dir := tempLogDir(t)
	f1 := newMarkerFactory(t, dir, runner.NewFake(), retryConfig(1, 0, 0))
	f2 := newMarkerFactory(t, dir, runner.NewFake(), retryConfig(1, 0, 0))
	c, err := f1.Claim("7")
	if err != nil {
		t.Fatalf("first Claim: %v", err)
	}
	defer c.Release()
	before := readClaimMarker(t, dir, "7")

	if _, err := f2.Claim("7"); !errors.Is(err, ErrIssueClaimed) {
		t.Fatalf("second Claim: want ErrIssueClaimed, got %v", err)
	}
	if after := readClaimMarker(t, dir, "7"); after != before {
		t.Errorf("holder's marker clobbered: %+v -> %+v", before, after)
	}
}

func TestNewClaimed_MarkerRemovedOnCloseAndRecordIDMatches(t *testing.T) {
	cases := map[string]func(*runner.Fake){
		"success": func(fr *runner.Fake) {
			fr.RunFunc = func(box runner.Box) error {
				box.Output.Write(nonceLineFromEnv(box, "SPINDRIFT_OUTCOME issue=1 landing=https://github.com/o/r/pull/1 status=ready note=ok")) //nolint:errcheck
				return nil
			}
		},
		"failure": func(fr *runner.Fake) { fr.RunErrs = []error{boxErr} },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			dir := tempLogDir(t)
			fr := runner.NewFake()
			setup(fr)
			f := newMarkerFactory(t, dir, fr, retryConfig(1, 0, 0))
			c, err := f.Claim("1")
			if err != nil {
				t.Fatalf("Claim: %v", err)
			}
			d := f.NewClaimed(c, "t")

			d.Run()
			if _, err := ClaimIssue(dir, "1"); !errors.Is(err, ErrIssueClaimed) {
				t.Fatalf("lock after Run, before Close: want ErrIssueClaimed, got %v", err)
			}
			if got := readClaimMarker(t, dir, "1").RecordID; got != d.recordID {
				t.Errorf("marker record_id = %q, Dispatch recordID = %q", got, d.recordID)
			}

			d.Close()
			assertNoClaimMarker(t, dir, "1")
			release, err := ClaimIssue(dir, "1")
			if err != nil {
				t.Fatalf("ClaimIssue after Close: %v", err)
			}
			release()
		})
	}
}

const claimDieHelperEnv = "SPINDRIFT_CLAIM_DIE_HELPER"

// TestHelperClaimAndDie is the child body for TestFactoryClaim_KilledLeavesMarker:
// it claims through the Factory, then kills itself without Release.
func TestHelperClaimAndDie(t *testing.T) {
	if os.Getenv(claimDieHelperEnv) != "1" {
		t.Skip("helper process for TestFactoryClaim_KilledLeavesMarker; not a standalone test")
	}
	f, err := NewFactory(retryConfig(1, 0, 0), os.Getenv("SPINDRIFT_CLAIM_PWD"), runner.NewFake(), fakeDriver{}, fakeClock(markerClaimTime, new([]time.Duration)))
	if err != nil {
		fmt.Println("ERR:", err)
		os.Exit(2)
	}
	if _, err := f.Claim("7"); err != nil {
		fmt.Println("ERR:", err)
		os.Exit(2)
	}
	p, _ := os.FindProcess(os.Getpid())
	_ = p.Kill()
	select {}
}

func TestFactoryClaim_KilledLeavesMarker(t *testing.T) {
	dir := tempLogDir(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperClaimAndDie$")
	cmd.Env = append(os.Environ(), claimDieHelperEnv+"=1", "SPINDRIFT_CLAIM_PWD="+dir)
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
		t.Fatalf("helper: want death by signal, got %v", err)
	}

	if m := readClaimMarker(t, dir, "7"); m.RecordID == "" {
		t.Errorf("marker after kill has no record_id: %+v", m)
	}
	release, err := ClaimIssue(dir, "7")
	if err != nil {
		t.Fatalf("ClaimIssue after kill: want free lock, got %v", err)
	}
	release()
}

func TestClaimMarkerPresent_TracksClaimLifecycle(t *testing.T) {
	dir := tempLogDir(t)
	present := func() bool {
		t.Helper()
		ok, err := ClaimMarkerPresent(dir, "7")
		if err != nil {
			t.Fatalf("ClaimMarkerPresent: %v", err)
		}
		return ok
	}
	if present() {
		t.Fatal("present before any claim")
	}
	f := newMarkerFactory(t, dir, runner.NewFake(), retryConfig(1, 0, 0))
	c, err := f.Claim("7")
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if !present() {
		t.Fatal("absent while claimed")
	}
	c.Release()
	if present() {
		t.Fatal("present after Release")
	}
}

func TestClaimMarkerTime(t *testing.T) {
	pwd := t.TempDir()
	if err := os.MkdirAll(HostLogDirFor(pwd), 0o755); err != nil {
		t.Fatal(err)
	}
	stamped := time.Date(2026, 3, 4, 5, 6, 7, 8, time.UTC)
	if err := writeClaimMarker(issueClaimMarkerPath(pwd, "1"), claimMarker{Kind: "work", ClaimTime: stamped.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	if got, err := ClaimMarkerTime(pwd, "1"); err != nil || !got.Equal(stamped) {
		t.Errorf("ClaimMarkerTime = %v, %v, want %v", got, err, stamped)
	}

	// A marker with no claim_time (a fixture, or an older launcher) is the zero
	// time, not an error.
	if err := writeClaimMarker(issueClaimMarkerPath(pwd, "2"), claimMarker{Kind: "work"}); err != nil {
		t.Fatal(err)
	}
	if got, err := ClaimMarkerTime(pwd, "2"); err != nil || !got.IsZero() {
		t.Errorf("ClaimMarkerTime of an unstamped marker = %v, %v, want zero, nil", got, err)
	}

	if _, err := ClaimMarkerTime(pwd, "3"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ClaimMarkerTime of an absent marker err = %v, want ErrNotExist", err)
	}

	if err := os.WriteFile(issueClaimMarkerPath(pwd, "4"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimMarkerTime(pwd, "4"); err == nil {
		t.Error("ClaimMarkerTime of a corrupt marker returned no error")
	}
}
