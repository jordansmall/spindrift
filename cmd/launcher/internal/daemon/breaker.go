package daemon

import (
	"slices"
	"time"
)

// breaker counts unclassified failures across the whole pool, not per slot:
// failures piling up inside a short window signal a systemic fault no per-slot
// retry clears. A plain value held under p.mu.
type breaker struct {
	threshold int
	window    time.Duration

	times []time.Time
}

// newBreaker builds a breaker that trips once threshold failures have
// landed within window of each other.
func newBreaker(threshold int, window time.Duration) breaker {
	return breaker{threshold: threshold, window: window}
}

// recordAndCheck notes a failure at now and reports the in-window count and
// whether this call crossed threshold. Stored back under the same p.mu hold,
// exactly one caller sees the crossing: one breaker_trip, not one per slot.
func (b breaker) recordAndCheck(now time.Time) (breaker, int, bool) {
	b.times = b.evict(now)
	before := len(b.times)
	b.times = append(b.times, now)
	count := len(b.times)
	crossed := before < b.threshold && count >= b.threshold
	return b, count, crossed
}

// evict drops times older than window. It reuses b.times' backing array, so
// despite the value receiver it writes through: safe only because the pool
// stores the result straight back under p.mu.
func (b breaker) evict(now time.Time) []time.Time {
	cutoff := now.Add(-b.window)
	kept := b.times[:0]
	for _, t := range b.times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	return kept
}

// restore seeds the breaker from a handoff, copying so the document does not
// share the array evict reuses. It keeps only the newest threshold-1:
// recordAndCheck crosses only from below threshold, so more would never trip.
func (b breaker) restore(times []time.Time) breaker {
	keep := b.threshold - 1
	if len(times) > keep {
		times = times[len(times)-keep:]
	}
	b.times = slices.Clone(times)
	return b
}

// snapshot is the inverse of restore: a copy of the failure times held, so the
// document does not alias the array evict reuses in place.
func (b breaker) snapshot() []time.Time {
	return slices.Clone(b.times)
}
