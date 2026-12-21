package oci

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testConfigHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestLoadedImageID(t *testing.T) {
	id := "sha256:" + testConfigHex
	other := "sha256:" + strings.Repeat("a", 64)
	cases := []struct {
		name, out string
		want      string
		wantErr   string
	}{
		{"docker", "Loaded image ID: " + id + "\n", id, ""},
		{"podman", "Loaded image: " + id + "\n", id, ""},
		{"nerdctl modern", "application/vnd.docker.distribution.manifest.v2+json " + id + "\nLoaded image: import@" + id + "\n", id, ""},
		{"nerdctl older", "unpacking import-2024-05-01@" + id + " (" + id + ")...done\n", id, ""},
		{"nerdctl progress digests", "layer-sha256:" + other[7:] + " 12.0 B\nLoaded image: import@" + id + "\n", id, ""},
		{"name only", "Loaded image: spindrift:latest\n", "", "no image ID"},
		{"empty", "", "", "no image ID"},
		{"two images", "Loaded image ID: " + id + "\nLoaded image ID: " + other + "\n", "", "more than one"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := loadedImageID(c.out)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, c.wantErr)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

var archiveFiles = []struct{ name, body string }{
	{"layer1/layer.tar", "layer-bytes"},
	{"abc.json", `{"architecture":"amd64"}`},
	{"manifest.json", `[{"Config":"abc.json","RepoTags":["spindrift:latest"],"Layers":["layer1/layer.tar"]}]`},
}

// writeTar writes entries to a new tar file named file, gzipped if gz.
func writeTar(t *testing.T, file string, gz bool, entries []struct{ name, body string }) string {
	t.Helper()
	var buf bytes.Buffer
	var w io.Writer = &buf
	var gw *gzip.Writer
	if gz {
		gw = gzip.NewWriter(&buf)
		w = gw
	}
	tw := tar.NewWriter(w)
	for _, f := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if gw != nil {
		if err := gw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), file)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeArchive(t *testing.T, gz bool) string {
	t.Helper()
	return writeTar(t, "image", gz, archiveFiles)
}

func TestUntaggedArchive(t *testing.T) {
	for _, gz := range []bool{false, true} {
		name := "plain"
		if gz {
			name = "gzip"
		}
		t.Run(name, func(t *testing.T) {
			rc, err := untaggedArchive(writeArchive(t, gz))
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			got := map[string]string{}
			tr := tar.NewReader(rc)
			for {
				h, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(tr)
				got[h.Name] = string(b)
			}
			if len(got) != len(archiveFiles) {
				t.Fatalf("entries = %v", got)
			}
			for _, f := range archiveFiles {
				if f.name != "manifest.json" && got[f.name] != f.body {
					t.Errorf("%s = %q, want %q", f.name, got[f.name], f.body)
				}
			}
			var m []map[string]json.RawMessage
			if err := json.Unmarshal([]byte(got["manifest.json"]), &m); err != nil {
				t.Fatal(err)
			}
			if _, ok := m[0]["RepoTags"]; ok {
				t.Errorf("RepoTags survived: %s", got["manifest.json"])
			}
			if string(m[0]["Config"]) != `"abc.json"` || string(m[0]["Layers"]) != `["layer1/layer.tar"]` {
				t.Errorf("manifest fields lost: %s", got["manifest.json"])
			}
		})
	}
}

func TestUntaggedArchiveMissingFile(t *testing.T) {
	if _, err := untaggedArchive(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("want error")
	}
}

// writeImageArchive writes a plain tar archive shaped like buildLayeredImage
// output: a manifest tagging the image spindrift:latest, whose config file is
// named for configHex, so two archives differ in the ID a runtime reports.
func writeImageArchive(t *testing.T, configHex string) string {
	t.Helper()
	return writeTar(t, "image.tar", false, []struct{ name, body string }{
		{configHex + ".json", `{"architecture":"amd64"}`},
		{"manifest.json", `[{"Config":"` + configHex + `.json","RepoTags":["spindrift:latest"],"Layers":[]}]`},
	})
}

// loadedStdout is what a runtime prints when it loads an untagged archive
// whose config digest is testConfigHex.
const loadedStdout = "Loaded image ID: sha256:" + testConfigHex + "\n"

// stageArchiveShell is a fake-CLI Shell snippet for the container-build `run`:
// it stands in for the builder by copying an archive into the /build-output
// staging dir the Launcher mounted.
func stageArchiveShell(t *testing.T) string {
	t.Helper()
	return `for a; do case $a in *:/build-output) cp ` + writeImageArchive(t, testConfigHex) + ` "${a%:/build-output}/image.tar" ;; esac; done`
}
