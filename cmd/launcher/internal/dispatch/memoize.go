package dispatch

import "sync"

// memoize resolves a Dispatch's injected issue text or PR review snapshot at
// most once: every Box the Dispatch builds must see byte-identical text because
// it sits in the prompt's stable prefix (issue #3445). It must not widen to the
// Factory, which a long-lived process reuses across dispatches of the same
// issue (issue #4160). A Dispatch has one subject, so after the first success
// it ignores number; an error is returned uncached and fails the Dispatch.
func memoize[T any](resolve func(string) (T, error)) func(string) (T, error) {
	var (
		mu  sync.Mutex
		val T
		ok  bool
	)
	return func(number string) (T, error) {
		mu.Lock()
		defer mu.Unlock()
		if ok {
			return val, nil
		}
		v, err := resolve(number)
		if err != nil {
			var zero T
			return zero, err
		}
		val, ok = v, true
		return val, nil
	}
}
