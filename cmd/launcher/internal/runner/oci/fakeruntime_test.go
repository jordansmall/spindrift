package oci

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	fakeRuntimeEnv     = "SPINDRIFT_TEST_FAKE_RUNTIME_STATE"
	fakeRuntimeLoaders = "SPINDRIFT_TEST_FAKE_RUNTIME_LOADERS"
)

// newStatefulRuntime returns a CLI path backed by this test binary re-exec'd as
// a container runtime that remembers which image ID each name refers to, as a
// real image store does. A load reads its archive from stdin or `-i`, names
// the image only when the archive's manifest carries RepoTags (printing the
// name), else prints "Loaded image ID: sha256:<config digest>". With loaders
// > 1, every load waits until that many have loaded before it exits, so no
// load can finish before the others' names are in the store. Returns the
// state dir; `<name>` there holds the ID the name resolves to.
func newStatefulRuntime(t *testing.T, loaders int) (cli, state string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	state = t.TempDir()
	t.Setenv(fakeRuntimeEnv, state)
	t.Setenv(fakeRuntimeLoaders, fmt.Sprint(loaders))
	cli = filepath.Join(t.TempDir(), "fake-runtime")
	// a.cli is one executable path, so the re-exec's -test.run cannot be argv.
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run='^TestFakeRuntimeHelperProcess$' -- \"$@\"\n", exe)
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cli, state
}

func fakeRuntimeNameFile(state, name string) string {
	return filepath.Join(state, "names", strings.NewReplacer("/", "_", ":", "_").Replace(name))
}

// storedImageID reads the ID name resolves to in the fake runtime's store.
func storedImageID(state, name string) string {
	b, _ := os.ReadFile(fakeRuntimeNameFile(state, name))
	return string(b)
}

// TestFakeRuntimeHelperProcess is the re-exec target of newStatefulRuntime, a
// no-op in a normal test run.
func TestFakeRuntimeHelperProcess(t *testing.T) {
	state := os.Getenv(fakeRuntimeEnv)
	if state == "" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if err := fakeRuntime(state, args); err != nil {
		fmt.Fprintln(os.Stderr, "fake runtime:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func fakeRuntime(state string, args []string) error {
	if err := os.MkdirAll(filepath.Join(state, "names"), 0o755); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("no command")
	}
	switch {
	case len(args) == 3 && args[0] == "image" && args[1] == "inspect":
		if _, err := os.Stat(fakeRuntimeNameFile(state, args[2])); err != nil {
			return fmt.Errorf("no such image: %s", args[2])
		}
		return nil
	case args[0] == "load":
		return fakeLoad(state, args[1:])
	case args[0] == "tag" && len(args) == 3:
		id := args[1]
		if !strings.HasPrefix(id, "sha256:") {
			b, err := os.ReadFile(fakeRuntimeNameFile(state, id))
			if err != nil {
				return fmt.Errorf("no such image: %s", id)
			}
			id = string(b)
		}
		return os.WriteFile(fakeRuntimeNameFile(state, args[2]), []byte(id), 0o644)
	}
	return fmt.Errorf("unsupported command %v", args)
}

func fakeLoad(state string, args []string) error {
	var in io.Reader = os.Stdin
	if len(args) == 2 && args[0] == "-i" {
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	tr := tar.NewReader(in)
	var manifest []struct {
		Config   string
		RepoTags []string
	}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Name == "manifest.json" {
			if err := json.NewDecoder(tr).Decode(&manifest); err != nil {
				return err
			}
		}
	}
	if len(manifest) != 1 {
		return fmt.Errorf("manifest has %d entries", len(manifest))
	}
	id := "sha256:" + strings.TrimSuffix(manifest[0].Config, ".json")
	var report string
	for _, name := range manifest[0].RepoTags {
		if err := os.WriteFile(fakeRuntimeNameFile(state, name), []byte(id), 0o644); err != nil {
			return err
		}
		report += "Loaded image: " + name + "\n"
	}
	if report == "" {
		report = "Loaded image ID: " + id + "\n"
	}

	var want int
	if _, err := fmt.Sscan(os.Getenv(fakeRuntimeLoaders), &want); err != nil {
		return fmt.Errorf("%s: %w", fakeRuntimeLoaders, err)
	}
	if err := os.WriteFile(filepath.Join(state, fmt.Sprintf("loaded-%d", os.Getpid())), nil, 0o644); err != nil {
		return err
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		done, _ := filepath.Glob(filepath.Join(state, "loaded-*"))
		if len(done) >= want {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("only %d of %d loads arrived", len(done), want)
		}
	}
	fmt.Print(report)
	return nil
}
