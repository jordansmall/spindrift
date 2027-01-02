// Package terminate carries the signal that ends a claimed Dispatch/Settle
// loop by hand (ADR 0024, issue #649). Two triggers send it: the launcher's
// stage-two signalled abort on a second SIGTERM/SIGINT, or the shutdown gate
// declining, once a stop or abort has arrived, to launch an issue the
// launcher claimed but never launched. Reclaim reaps any running Box, moves
// the tracker, and comments (issue #3519); Registry only stops a surviving
// goroutine from corrupting the issue's state afterwards.
package terminate

import "sync"

// Registry tracks which issues the launcher has terminated this session. A nil
// *Registry is safe to call (Mark is a no-op, Marked reports false); only tests
// reach it.
type Registry struct {
	mu   sync.Mutex
	dead map[string]bool
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{dead: map[string]bool{}}
}

// Mark records num as terminated.
func (r *Registry) Mark(num string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dead[num] = true
}

// Marked reports whether num was marked terminated.
func (r *Registry) Marked(num string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dead[num]
}
