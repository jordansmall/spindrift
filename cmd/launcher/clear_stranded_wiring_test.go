package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/localloop"
	"spindrift.dev/launcher/internal/recoverrecord"
)

// Both settle paths (a normal settle and a Box failure) must reach the real
// stranded record, resolved against the working directory at call time.
func TestClearStrandedWiring_RemovesRealRecord(t *testing.T) {
	fc := forge.NewFake()
	c := minimalValidConfig()
	clears := map[string]func(string) error{
		"settleConfig": settleConfig(c, localloop.Wire(localloopConfig(c), fc), fc, forge.Capabilities{}).ClearStranded,
		"wavesConfig":  wavesConfig(c).ClearStranded,
	}
	for name, clearFn := range clears {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.MkdirAll(filepath.Dir(recoverrecord.StrandedPath(dir, "7")), 0o755); err != nil {
				t.Fatal(err)
			}
			rec := recoverrecord.LoadStranded(dir, "7")
			rec.Count = 2
			if err := rec.Save(); err != nil {
				t.Fatal(err)
			}
			path := recoverrecord.StrandedPath(dir, "7")

			if clearFn == nil {
				t.Fatal("ClearStranded unwired")
			}
			if err := clearFn("7"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("stranded record at %s survived: stat err = %v", path, err)
			}
		})
	}
}
