package dispatch

import "sync"

// memoize resolves a Dispatch's injected text at most once: every Box the
// Dispatch builds must see byte-identical text in the prompt's stable prefix.
// It must not widen to the Factory, which is reused across dispatches of one
// issue.
func memoize[K, T any](resolve func(K) (T, error)) func(K) (T, error) {
	var (
		mu  sync.Mutex
		val T
		ok  bool
	)
	return func(arg K) (T, error) {
		mu.Lock()
		defer mu.Unlock()
		if ok {
			return val, nil
		}
		v, err := resolve(arg)
		if err != nil {
			var zero T
			return zero, err
		}
		val, ok = v, true
		return val, nil
	}
}
