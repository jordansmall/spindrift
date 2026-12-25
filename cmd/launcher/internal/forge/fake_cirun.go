package forge

import "sync"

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

// checkRunAnswer is the /forge/checks answer CheckRun reads: the state and the
// run URL together.
type checkRunAnswer struct {
	State RollupState `json:"state"`
	Run   string      `json:"run"`
}

// CheckRun is CheckState plus the next scripted run URL, answered by one
// /forge/checks read as the 0.4.2 rollup's ciRun is. A scripted lookup failure
// after a successful state read returns the state, "" and an error wrapping
// ErrRunLinkUnread, as the CIRunReporter contract requires (a 0.4.1 Connector's
// separate forge.ciRun read failing). Any other read failure (undeclared route,
// seam error) is returned as is.
func (f *RunURLFake) CheckRun(url string) (RollupState, string, error) {
	f.Fire("CheckState")
	var got checkRunAnswer
	var scripted error
	err := f.read(PathChecks, &got, func() (any, error) {
		var run string
		run, scripted = f.nextRun(url)
		state, err := f.nextCheck(url)
		if err != nil {
			return nil, err
		}
		return checkRunAnswer{state, run}, nil
	})
	switch {
	case err != nil:
		return StateNone, "", err
	case scripted != nil:
		return got.State, "", RunLinkUnread(scripted)
	}
	return got.State, got.Run, nil
}

// nextRun pops the next scripted run URL and lookup failure for url. Both
// queues advance on every call, so they stay in step with the check states.
func (f *RunURLFake) nextRun(url string) (run string, scripted error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if q := f.urlsQ[url]; len(q) > 0 {
		run, f.urlsQ[url] = q[0], q[1:]
	}
	if q := f.errsQ[url]; len(q) > 0 {
		scripted, f.errsQ[url] = q[0], q[1:]
	}
	return run, scripted
}
