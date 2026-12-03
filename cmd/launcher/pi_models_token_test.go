package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/inputdoc"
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

// The PI_MODELS_TOKEN schema doc hand-copies the refresh and retry cadences.
func TestPiModelsTokenDocPinsCadences(t *testing.T) {
	var doc string
	for _, k := range inputdoc.SecretKnobs {
		if k.Env == "PI_MODELS_TOKEN" {
			doc = k.Doc
		}
	}
	if doc == "" {
		t.Fatal("PI_MODELS_TOKEN not found in inputdoc.SecretKnobs")
	}
	for _, d := range []time.Duration{piModelsTokenRefresh, piModelsTokenRetry} {
		want := fmt.Sprintf("every %d minutes", int(d.Minutes()))
		if !strings.Contains(doc, want) {
			t.Errorf("PI_MODELS_TOKEN doc lacks %q; update lib/env-schema.nix's PI_MODELS_TOKEN doc and docs/reference.md, then run `nix run .#regen`", want)
		}
	}
}
