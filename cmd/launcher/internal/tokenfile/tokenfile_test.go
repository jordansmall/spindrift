package tokenfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met before deadline")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestStartWritesInitialValueWorldReadable(t *testing.T) {
	dir := t.TempDir()
	stop, err := Start(Options{Dir: dir, Name: "tok", Value: "v0", Env: "PI_MODELS_TOKEN", Every: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	path := filepath.Join(dir, "tok")
	if got := read(t, path); got != "v0" {
		t.Fatalf("content = %q, want v0", got)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, want 0644", fi.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("dir holds %d entries, want only the token (no temp leftovers)", len(entries))
	}
}

func TestEmptyCmdStartsNoRefresher(t *testing.T) {
	var calls atomic.Int32
	run := func(string) (string, error) { calls.Add(1); return "x", nil }
	stop, err := Start(Options{Dir: t.TempDir(), Name: "tok", Value: "v0", Env: "E", Run: run, Every: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	stop()
	if calls.Load() != 0 {
		t.Fatalf("run called %d times, want 0", calls.Load())
	}
}

func TestRefreshReachesFile(t *testing.T) {
	dir := t.TempDir()
	var n atomic.Int32
	run := func(cmd string) (string, error) {
		if cmd != "mint" {
			t.Errorf("cmd = %q", cmd)
		}
		return "v" + strconv.Itoa(int(n.Add(1))), nil
	}
	stop, err := Start(Options{Dir: dir, Name: "tok", Value: "v0", Env: "E", Cmd: "mint", Run: run, Every: 5 * time.Millisecond, Retry: time.Millisecond, OnRefreshError: func(error) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	// Each tick overwrites the last, so wait for "v2 or later": an exact match
	// is missed for good by a poller descheduled across one tick.
	waitFor(t, func() bool {
		got, err := strconv.Atoi(strings.TrimPrefix(read(t, filepath.Join(dir, "tok")), "v"))
		return err == nil && got >= 2
	})
}

func TestFailedRefreshKeepsLastValueAndLogsNoSecret(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	run := func(string) (string, error) {
		if calls.Add(1) == 1 {
			return "v1", nil
		}
		return "", errors.New("boom s3cret")
	}
	var mu sync.Mutex
	var logs []string
	report := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, fmt.Sprintf("refresh failed: %v", err))
	}
	stop, err := Start(Options{Dir: dir, Name: "tok", Value: "v0", Env: "E", Cmd: "mint", Run: run, Every: 5 * time.Millisecond, Retry: time.Millisecond, OnRefreshError: report})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	waitFor(t, func() bool { return calls.Load() >= 3 })
	mu.Lock()
	defer mu.Unlock()
	if len(logs) == 0 {
		t.Fatal("failed refresh was not logged")
	}
	for _, l := range logs {
		if strings.Contains(l, "s3cret") || strings.Contains(l, "v1") {
			t.Fatalf("log leaks a value: %q", l)
		}
	}
	if got := read(t, filepath.Join(dir, "tok")); got != "v1" {
		t.Fatalf("content = %q, want last good v1", got)
	}
}

func TestStopHaltsRefresh(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	run := func(string) (string, error) { return "v" + strconv.Itoa(int(calls.Add(1))), nil }
	stop, err := Start(Options{Dir: dir, Name: "tok", Value: "v0", Env: "E", Cmd: "mint", Run: run, Every: 2 * time.Millisecond, Retry: time.Millisecond, OnRefreshError: func(error) {}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return calls.Load() >= 1 })
	stop()
	// An in-flight run may still return after stop; its value must not land.
	frozen := read(t, filepath.Join(dir, "tok"))
	time.Sleep(30 * time.Millisecond)
	if got := read(t, filepath.Join(dir, "tok")); got != frozen {
		t.Fatalf("file changed after stop: %q -> %q", frozen, got)
	}
	stop()
}

func TestStopDoesNotWaitOnAHungCommand(t *testing.T) {
	dir := t.TempDir()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	run := func(string) (string, error) {
		once.Do(func() { close(entered) })
		<-release
		return "late", nil
	}
	var reported atomic.Int32
	stop, err := Start(Options{Dir: dir, Name: "tok", Value: "v0", Env: "E", Cmd: "mint", Run: run, Every: 2 * time.Millisecond, Retry: time.Millisecond,
		OnRefreshError: func(error) { reported.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh never started")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("stop blocked on a hung command")
	}
	close(release)
	// The straggler resolves after stop; give it a chance to (wrongly) act.
	time.Sleep(20 * time.Millisecond)
	if got := read(t, filepath.Join(dir, "tok")); got != "v0" {
		t.Fatalf("content = %q, want pre-stop v0", got)
	}
	if reported.Load() != 0 {
		t.Fatalf("reporter called %d times after stop, want 0", reported.Load())
	}
}

func TestFailedRefreshRetriesBeforeEveryThenResumesEvery(t *testing.T) {
	const every = 500 * time.Millisecond
	var mu sync.Mutex
	var at []time.Time
	run := func(string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		at = append(at, time.Now())
		if len(at) == 1 {
			return "", errors.New("boom")
		}
		return "v2", nil
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(at) }
	// The first call waits out one Every; the second lands well inside another
	// Every, so only the Retry delay can have scheduled it.
	stop, err := Start(Options{Dir: t.TempDir(), Name: "tok", Value: "v0", Env: "E", Cmd: "mint", Run: run,
		Every: every, Retry: 10 * time.Millisecond, OnRefreshError: func(error) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	waitFor(t, func() bool { return count() >= 2 })
	mu.Lock()
	gap := at[1].Sub(at[0])
	mu.Unlock()
	if gap >= every/2 {
		t.Fatalf("retry after failure took %v, want well under Every=%v", gap, every)
	}
	// Success returns to Every: several Retry delays pass with no further call.
	time.Sleep(100 * time.Millisecond)
	if n := count(); n != 2 {
		t.Fatalf("run called %d times, want 2: success must wait Every, not Retry", n)
	}
}

func TestConsecutiveFailuresEachWaitRetry(t *testing.T) {
	const (
		every = 500 * time.Millisecond
		retry = 20 * time.Millisecond
	)
	var mu sync.Mutex
	var at []time.Time
	run := func(string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		at = append(at, time.Now())
		if len(at) <= 2 {
			return "", errors.New("boom")
		}
		return "v2", nil
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(at) }
	stop, err := Start(Options{Dir: t.TempDir(), Name: "tok", Value: "v0", Env: "E", Cmd: "mint", Run: run,
		Every: every, Retry: retry, OnRefreshError: func(error) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	waitFor(t, func() bool { return count() >= 3 })
	mu.Lock()
	defer mu.Unlock()
	for i := 1; i < 3; i++ {
		// Each wait is measured from the end of the previous attempt, so Retry
		// is a floor; the ceiling only has to prove Every was not used.
		if gap := at[i].Sub(at[i-1]); gap < retry || gap >= every/2 {
			t.Fatalf("gap after failure %d = %v, want in [%v, %v)", i, gap, retry, every/2)
		}
	}
}

func TestStartWithCmdRejectsBadOptions(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Options)
	}{
		{"no reporter", func(o *Options) { o.OnRefreshError = nil }},
		{"zero every", func(o *Options) { o.Every = 0 }},
		{"negative every", func(o *Options) { o.Every = -time.Second }},
		{"zero retry", func(o *Options) { o.Retry = 0 }},
		{"negative retry", func(o *Options) { o.Retry = -time.Second }},
		{"retry equals every", func(o *Options) { o.Retry = o.Every }},
		{"retry above every", func(o *Options) { o.Retry = 2 * o.Every }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := Options{Dir: t.TempDir(), Name: "tok", Value: "v0", Env: "E", Cmd: "mint",
				Run:   func(string) (string, error) { return "x", nil },
				Every: time.Second, Retry: time.Millisecond, OnRefreshError: func(error) {}}
			tc.mutate(&o)
			_, err := Start(o)
			if err == nil {
				t.Fatal("Start succeeded, want error")
			}
			if strings.Contains(err.Error(), "v0") {
				t.Fatalf("error leaks a value: %v", err)
			}
		})
	}
}
