package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartPiModelsToken_RefreshesFileForLaterBoxes(t *testing.T) {
	var calls atomic.Int32
	orig, origCmds := secretCmdRunner, secretKnobCmds
	t.Cleanup(func() { secretCmdRunner, secretKnobCmds = orig, origCmds })
	secretCmdRunner = func(cmd string) (string, error) {
		if cmd != "mint-token" {
			t.Errorf("runner got %q, want mint-token", cmd)
		}
		return "token-" + string(rune('0'+calls.Add(1))), nil
	}
	secretKnobCmds = map[string]string{"PI_MODELS_TOKEN": "mint-token"}
	t.Setenv("PI_MODELS_TOKEN", "initial")

	dir, release, err := startPiModelsToken(t.TempDir(), 10*time.Millisecond, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "pi-models-token")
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
	t.Setenv("PI_MODELS_TOKEN", "")
	pwd := t.TempDir()
	dir, release, err := startPiModelsToken(pwd, time.Hour, t.Logf)
	if err != nil || dir != "" {
		t.Fatalf("dir=%q err=%v, want empty", dir, err)
	}
	release()
	if _, err := os.Stat(filepath.Join(pwd, ".spindrift")); !os.IsNotExist(err) {
		t.Errorf(".spindrift created: %v", err)
	}
}
