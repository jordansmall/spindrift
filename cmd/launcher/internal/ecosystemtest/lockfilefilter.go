package ecosystemtest

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/ecosystem"
)

// lockfileFilter runs the git filter's smudge and clean over each tracked
// identity lockfile of a git copy of repo/, and renders the smudged content
// and the clean of it under a header naming the lockfile. A lockfile that
// names no Forwarder URL must round-trip and be clean-stable; a failure is
// the stage's error, not a golden. A lockfile already naming the Forwarder
// is the stale case the lockfile scan warns about: clean maps it back to the
// upstream, so it is rendered but outside the invariant.
func (c *replay) lockfileFilter() ([]byte, error) {
	routes, err := c.manifestRoutes()
	if err != nil {
		return nil, err
	}
	work, cleanup, err := c.gitCopy()
	if err != nil {
		return nil, err
	}
	defer cleanup()

	paths, _, err := bindregistry.FilterLockfiles(io.Discard, work, c.allRows)
	if err != nil {
		return nil, err
	}
	slices.Sort(paths)

	mapPath := filepath.Join(work, bindregistry.LockfileFilterMapName)
	if err := bindregistry.WriteLockfileFilterMap(mapPath, routes, c.port); err != nil {
		return nil, err
	}
	run := func(direction bindregistry.LockfileFilterDirection, in []byte) ([]byte, error) {
		var out bytes.Buffer
		err := bindregistry.RunLockfileFilter(direction, mapPath, bytes.NewReader(in), &out)
		return out.Bytes(), err
	}
	forwarder := []byte(ecosystem.RouteLocalURL("", c.port))

	var buf bytes.Buffer
	for _, p := range paths {
		original, err := os.ReadFile(filepath.Join(work, p))
		if err != nil {
			return nil, err
		}
		smudged, err := run(bindregistry.LockfileFilterSmudge, original)
		if err != nil {
			return nil, fmt.Errorf("%s: smudge: %w", p, err)
		}
		cleaned, err := run(bindregistry.LockfileFilterClean, smudged)
		if err != nil {
			return nil, fmt.Errorf("%s: clean: %w", p, err)
		}
		if !bytes.Contains(original, forwarder) {
			if !bytes.Equal(cleaned, original) {
				return nil, fmt.Errorf("%s: clean(smudge(x)) != x:\n%s", p, cleaned)
			}
			if again, err := run(bindregistry.LockfileFilterClean, original); err != nil || !bytes.Equal(again, original) {
				return nil, fmt.Errorf("%s: clean(x) != x for a lockfile naming no Forwarder URL (err %v)", p, err)
			}
		}
		fmt.Fprintf(&buf, "=== %s: smudged ===\n", p)
		writeSection(&buf, smudged)
		fmt.Fprintf(&buf, "=== %s: clean of smudged ===\n", p)
		writeSection(&buf, cleaned)
	}
	return buf.Bytes(), nil
}

// writeSection writes content on lines of its own, so the next header never
// joins a file's unterminated last line.
func writeSection(buf *bytes.Buffer, content []byte) {
	buf.Write(content)
	if len(content) > 0 && content[len(content)-1] != '\n' {
		buf.WriteByte('\n')
	}
}
