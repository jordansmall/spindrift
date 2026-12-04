package forge

import (
	"errors"
	"sync"
)

var _ CIRunReporter = (*RunURLFake)(nil)

// RunURLFake is a Fake that also reports a CI run URL per check poll. It is a
// wrapper rather than part of PRForgeFake so the plain Fake stays a forge with
// no CIRunReporter capability, like forgejo.
type RunURLFake struct {
	*Fake

	mu    sync.Mutex
	urlsQ map[string][]string
	errsQ map[string][]error
}

// NewRunURLFake returns a RunURLFake over an empty Fake.
func NewRunURLFake(labels ...DispatchLabels) *RunURLFake {
	return &RunURLFake{Fake: NewFake(labels...), urlsQ: map[string][]string{}, errsQ: map[string][]error{}}
}

// SetRunURLs scripts the run URLs successive CheckRun calls return for url,
// one per call alongside the SetCheckStates queue. Once drained, CheckRun
// returns "", the answer for a PR with no run registered yet.
func (f *RunURLFake) SetRunURLs(url string, urls []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.urlsQ[url] = append([]string(nil), urls...)
}

// SetRunURLErrs scripts the run-link lookup failures successive CheckRun calls
// hit for url: one entry per call, in step with the SetRunURLs queue, a nil
// entry meaning the lookup succeeds. A failing call still consumes its
// SetRunURLs entry (discarded), so both tables index by tick. Once drained,
// lookups succeed.
func (f *RunURLFake) SetRunURLErrs(url string, errs []error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errsQ[url] = append([]error(nil), errs...)
}

// CheckRun is CheckState plus the next scripted run URL. A scripted lookup
// failure after a successful CheckState returns the state, "" and an error
// wrapping ErrRunLinkUnread, as the CIRunReporter contract requires. Any other
// read failure (undeclared route, seam error) is returned as is.
func (f *RunURLFake) CheckRun(url string) (RollupState, string, error) {
	state, err := f.CheckState(url)
	var run string
	var scripted error
	rerr := f.read(pathRunURL, &run, func() (any, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var next string
		if q := f.urlsQ[url]; len(q) > 0 {
			next, f.urlsQ[url] = q[0], q[1:]
		}
		if q := f.errsQ[url]; len(q) > 0 {
			scripted, f.errsQ[url] = q[0], q[1:]
		}
		return next, scripted
	})
	switch {
	case err != nil:
		return state, run, errors.Join(err, rerr)
	case scripted != nil && errors.Is(rerr, scripted):
		return state, "", RunLinkUnread(rerr)
	case rerr != nil:
		return state, "", rerr
	}
	return state, run, nil
}
