// Package terminate carries the signal that ends a claimed Dispatch/Settle
// loop by hand (ADR 0024, issue #649). Two triggers send it: the launcher's
// stage-two signalled abort on a second SIGTERM/SIGINT, or the shutdown gate
// declining, once a stop or abort has arrived, to launch an issue the
// launcher claimed but never launched. Reclaim reaps any running Box, moves
// the tracker, and comments (issue #3519); Registry only stops a surviving
// goroutine from corrupting the issue's state afterwards.
package terminate

import "sync"

// Registry tracks which issues the launcher has terminated this session. Mark
// records generation 0, the only generation, so Marked is true only for gen 0
// of a marked issue. A nil *Registry is safe to call (Mark is a no-op, Marked
// reports false); only tests reach it.
type Registry struct {
	mu sync.Mutex
	// dead records each marked issue at generation 0 (#743), the only key Mark
	// writes.
	dead map[string]map[uint64]bool
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{dead: map[string]map[uint64]bool{}}
}

// Mark records num as terminated at generation 0.
func (r *Registry) Mark(num string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dead[num] == nil {
		r.dead[num] = map[uint64]bool{}
	}
	r.dead[num][0] = true
}

// Marked reports whether num was marked terminated. Mark writes only
// generation 0, so it is always false for any non-zero gen.
func (r *Registry) Marked(num string, gen uint64) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dead[num][gen]
}
