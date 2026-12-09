package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/lockeddir"
)

func TestStartPiModelsToken_RefreshesFile(t *testing.T) {
	var calls atomic.Int32
	orig := secretCmdRunner
	t.Cleanup(func() { secretCmdRunner = orig })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "mint-token" {
			t.Errorf("runner got %q, want mint-token", cmd)
		}
		return "token-" + strconv.Itoa(int(calls.Add(1))), nil
	}

	dir, release, err := startPiModelsToken(t.TempDir(), "initial", "mint-token", 10*time.Millisecond, time.Millisecond, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, piModelsTokenFile)
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "initial" {
		t.Fatalf("initial file = %q, %v; want %q (no second _CMD run)", got, err, "initial")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ = os.ReadFile(file)
		if strings.HasPrefix(string(got), "token-") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("file never refreshed; last %q", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
	release()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dir %s survives release: %v", dir, err)
	}
	if _, err := os.Stat(lockeddir.LockPath(dir)); !os.IsNotExist(err) {
		t.Errorf("lock %s survives release: %v", lockeddir.LockPath(dir), err)
	}
}

// seedRun makes the on-disk shape a crashed launcher leaves behind: the run
// dir holding a token, with its lock file beside it when withLock is set.
func seedRun(t *testing.T, root, name string, withLock bool) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, piModelsTokenFile), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if withLock {
		if err := os.WriteFile(lockeddir.LockPath(dir), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func seedCredentialRoot(t *testing.T, pwd string) string {
	t.Helper()
	root := hostpaths.CredentialRoot(pwd)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestSweepOrphanedLockedDirs_RemovesStaleCredentialsRun(t *testing.T) {
	pwd := t.TempDir()
	stale := seedRun(t, seedCredentialRoot(t, pwd), "run-stale", true)

	sweepOrphanedLockedDirs(pwd, io.Discard)
	if pathExists(stale) || pathExists(lockeddir.LockPath(stale)) {
		t.Errorf("stale run %s (or its lock) survives the sweep", stale)
	}
}

func TestSweepOrphanedLockedDirs_KeepsLiveCredentialsRun(t *testing.T) {
	pwd := t.TempDir()
	dir, release, err := startPiModelsToken(pwd, "tok", "", time.Hour, time.Minute, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	sweepOrphanedLockedDirs(pwd, io.Discard)
	if !pathExists(filepath.Join(dir, piModelsTokenFile)) || !pathExists(lockeddir.LockPath(dir)) {
		t.Errorf("live run %s was swept", dir)
	}
}

func TestStartPiModelsToken_UnsetCreatesNothing(t *testing.T) {
	pwd := t.TempDir()
	dir, release, err := startPiModelsToken(pwd, "", "", time.Hour, time.Minute, io.Discard)
	if err != nil || dir != "" {
		t.Fatalf("dir=%q err=%v, want empty", dir, err)
	}
	release()
	if _, err := os.Stat(filepath.Join(pwd, ".spindrift")); !os.IsNotExist(err) {
		t.Errorf(".spindrift created: %v", err)
	}
}

// The PI_MODELS_TOKEN schema doc and the docs/reference.md paragraph
// hand-copy the refresh and retry cadences.
func TestPiModelsTokenDocPinsCadences(t *testing.T) {
	var schemaDoc string
	for _, k := range inputdoc.SecretKnobs {
		if k.Env == "PI_MODELS_TOKEN" {
			schemaDoc = k.Doc
		}
	}
	if schemaDoc == "" {
		t.Fatal("PI_MODELS_TOKEN not found in inputdoc.SecretKnobs")
	}
	ref, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference.md"))
	if err != nil {
		t.Fatal(err)
	}
	var refDoc string
	for _, para := range strings.Split(string(ref), "\n\n") {
		if strings.Contains(para, "`--pi-models-token-cmd`, the launcher") && strings.Contains(para, "re-runs the command") {
			refDoc = strings.Join(strings.Fields(para), " ")
		}
	}
	if refDoc == "" {
		t.Fatal("docs/reference.md lacks the PI_MODELS_TOKEN_CMD refresh paragraph")
	}
	docs := map[string]string{
		"lib/env-schema.nix PI_MODELS_TOKEN doc": schemaDoc,
		"docs/reference.md refresh paragraph":    refDoc,
	}
	for name, doc := range docs {
		for _, d := range []time.Duration{piModelsTokenRefresh, piModelsTokenRetry} {
			want := "every minute"
			if n := int(d.Minutes()); n != 1 {
				want = fmt.Sprintf("every %d minutes", n)
			}
			if !regexp.MustCompile(`\b` + regexp.QuoteMeta(want) + `\b`).MatchString(doc) {
				t.Errorf("%s lacks %q; update it, then run `nix run .#regen`", name, want)
			}
		}
	}
}
