package dispatch

import "sync"

// memoize resolves a Dispatch's injected issue text or PR review snapshot at
// most once: every Box the Dispatch builds must see byte-identical text because
// it sits in the prompt's stable prefix (issue #3445). It must not widen to the
// Factory, which a long-lived process reuses across dispatches of the same
// issue (issue #4160). After the first success it ignores its argument. An error
// is returned uncached and fails the Dispatch.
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
