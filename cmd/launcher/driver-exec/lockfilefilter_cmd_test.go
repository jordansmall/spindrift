package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/registrymanifest"
)

func TestRunLockfileFilter_PassesStdoutThrough(t *testing.T) {
	mapPath := filepath.Join(t.TempDir(), bindregistry.LockfileFilterMapName)
	routes := []registrymanifest.Route{
		{Prefix: "registry-acme-test", UpstreamHost: "registry.acme.test", UpstreamScheme: "https"},
	}
	if err := bindregistry.WriteLockfileFilterMap(mapPath, routes, 4873); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	rc := runLockfileFilter([]string{"smudge", mapPath}, strings.NewReader("https://registry.acme.test/x"), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("rc = %d, stderr = %q", rc, stderr.String())
	}
	if want := "http://127.0.0.1:4873/registry-acme-test/x"; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestRunLockfileFilter_ArgvFailures(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{"bad direction", []string{"sideways", "map.json"}, "sideways"},
		{"no args", nil, "usage"},
		{"one arg", []string{"clean"}, "usage"},
		{"extra arg", []string{"clean", "a", "b"}, "usage"},
		{"filter error", []string{"smudge", filepath.Join(t.TempDir(), "absent.json")}, "lockfile filter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			rc := runLockfileFilter(tc.args, strings.NewReader("data"), &stdout, &stderr)
			if rc == 0 {
				t.Errorf("rc = 0, want nonzero")
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty on failure", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tc.wantStderr)
			}
		})
	}
}

func TestMainRun_LockfileFilterVerb(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if rc := mainRun([]string{"lockfile-filter"}, &stdout, &stderr); rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
	if !strings.Contains(stderr.String(), "usage") {
		t.Errorf("stderr = %q, want usage", stderr.String())
	}
}
