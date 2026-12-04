package bindregistry

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"spindrift.dev/launcher/internal/registrymanifest"
)

// LockfileFilterMapName is the mapping file's name under the clone's git
// directory; the bind-time writer and the filter verb agree on it.
const LockfileFilterMapName = "spindrift-lockfile-filter.json"

// lockfileFilterPair is one exact upstream-base-URL to Forwarder-base-URL
// substitution, both ending in "/" so a lookalike host
// (registry.acme.test.evil) is not a prefix match.
type lockfileFilterPair struct {
	Upstream  string `json:"upstream"`
	Forwarder string `json:"forwarder"`
}

// lockfileFilterPairs derives one pair per route buildIntreeHostRewrites keeps
// (a host shared by several routes is dropped there too: a lockfile URL cannot
// say which prefix it belongs to). A route without an upstream scheme yields no
// pair, as its upstream base URL cannot be rebuilt.
func lockfileFilterPairs(routes []registrymanifest.Route, port int) []lockfileFilterPair {
	rewrites, _ := buildIntreeHostRewrites(routes, port)
	var pairs []lockfileFilterPair
	for _, rw := range rewrites {
		for _, route := range routes {
			if route.UpstreamHost != rw.UpstreamHost || route.UpstreamScheme == "" {
				continue
			}
			pairs = append(pairs, lockfileFilterPair{
				Upstream:  route.UpstreamScheme + "://" + route.UpstreamHost + "/",
				Forwarder: rw.LocalURL + "/",
			})
			break
		}
	}
	return pairs
}

// WriteLockfileFilterMap writes the lockfile filter's mapping for routes bound
// to the Forwarder on port to path.
func WriteLockfileFilterMap(path string, routes []registrymanifest.Route, port int) error {
	pairs := lockfileFilterPairs(routes, port)
	if pairs == nil {
		pairs = []lockfileFilterPair{}
	}
	raw, err := json.Marshal(pairs)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// LockfileFilterDirection names a git filter driver direction. The values are
// git's own `filter.<name>.<key>` keys, so they double as config key names.
type LockfileFilterDirection string

const (
	LockfileFilterClean  LockfileFilterDirection = "clean"
	LockfileFilterSmudge LockfileFilterDirection = "smudge"
)

// ParseLockfileFilterDirection turns the direction text git passes on the
// filter command line into a LockfileFilterDirection.
func ParseLockfileFilterDirection(s string) (LockfileFilterDirection, error) {
	switch d := LockfileFilterDirection(s); d {
	case LockfileFilterClean, LockfileFilterSmudge:
		return d, nil
	}
	return "", fmt.Errorf("lockfile filter: direction %q, want clean or smudge", s)
}

// RunLockfileFilter is git's clean or smudge filter over a yarn v1 lockfile:
// smudge swaps each upstream base URL for its Forwarder's, clean swaps back.
// Matching is byte-exact (no case folding) and one-pass, so text naming no
// mapped URL passes through unchanged. A missing or malformed map is an
// error, never a silent pass-through: the filter is git-required.
func RunLockfileFilter(direction LockfileFilterDirection, mapPath string, in io.Reader, out io.Writer) error {
	raw, err := os.ReadFile(mapPath)
	if err != nil {
		return fmt.Errorf("lockfile filter: %w", err)
	}
	var pairs []lockfileFilterPair
	if err := json.Unmarshal(raw, &pairs); err != nil {
		return fmt.Errorf("lockfile filter: parse %s: %w", mapPath, err)
	}
	oldnew := make([]string, 0, 2*len(pairs))
	for _, p := range pairs {
		if direction == LockfileFilterSmudge {
			oldnew = append(oldnew, p.Upstream, p.Forwarder)
		} else {
			oldnew = append(oldnew, p.Forwarder, p.Upstream)
		}
	}
	body, err := io.ReadAll(in)
	if err != nil {
		return fmt.Errorf("lockfile filter: %w", err)
	}
	_, err = io.WriteString(out, strings.NewReplacer(oldnew...).Replace(string(body)))
	return err
}
