package oci

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

var imageIDPattern = regexp.MustCompile(`sha256:[0-9a-f]{64}`)

// loadedImageID returns the one image ID that `<cli> load` reported. A tagged
// archive reports only its shared name, so callers load an untaggedArchive.
func loadedImageID(output string) (string, error) {
	// Progress lines may carry layer or config digests beside the image's own;
	// a "Loaded image" line is the authority when there is one.
	scope := output
	var loaded []string
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "Loaded image") && imageIDPattern.MatchString(line) {
			loaded = append(loaded, line)
		}
	}
	if len(loaded) > 0 {
		scope = strings.Join(loaded, "\n")
	}
	ids := map[string]bool{}
	for _, id := range imageIDPattern.FindAllString(scope, -1) {
		ids[id] = true
	}
	switch len(ids) {
	case 1:
		for id := range ids {
			return id, nil
		}
	case 0:
		return "", fmt.Errorf("image load reported no image ID: %q", strings.TrimSpace(output))
	}
	return "", fmt.Errorf("image load reported more than one image ID: %q", strings.TrimSpace(output))
}

// untaggedArchive streams the image archive at path as an uncompressed tar
// whose manifest.json entries carry no RepoTags, so loading it names no image.
func untaggedArchive(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(f)
	var src io.Reader = br
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			f.Close()
			return nil, err
		}
		src = gz
	}
	pr, pw := io.Pipe()
	go func() {
		defer f.Close()
		pw.CloseWithError(stripRepoTags(pw, src))
	}()
	return pr, nil
}

// Only manifest.json is rewritten: an OCI-layout index.json annotation or a
// legacy repositories file would still name the image. buildLayeredImage
// archives carry neither, and a named load fails loudly with "no image ID".
func stripRepoTags(w io.Writer, r io.Reader) error {
	tr := tar.NewReader(r)
	tw := tar.NewWriter(w)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return tw.Close()
		}
		if err != nil {
			return err
		}
		if h.Name != "manifest.json" {
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			if _, err := io.Copy(tw, tr); err != nil {
				return err
			}
			continue
		}
		raw, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		var entries []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			return fmt.Errorf("manifest.json: %w", err)
		}
		for _, e := range entries {
			delete(e, "RepoTags")
		}
		if raw, err = json.Marshal(entries); err != nil {
			return err
		}
		h.Size = int64(len(raw))
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := tw.Write(raw); err != nil {
			return err
		}
	}
}
