package forge

import "sync"

var _ CIRerunner = (*RerunFake)(nil)

// RerunFake is a Fake that also re-runs failed CI. It is a wrapper rather than
// part of PRForgeFake so the plain Fake stays a forge with no CIRerunner
// capability, like forgejo. A re-run is recorded in the wrapper, not on the
// Fake's Connector.
type RerunFake struct {
	*Fake

	mu       sync.Mutex
	err      error
	neverErr error
	calls    []string
}

// NewRerunFake returns a RerunFake over an empty Fake.
func NewRerunFake(labels ...DispatchLabels) *RerunFake {
	return &RerunFake{Fake: NewFake(labels...)}
}

// SetRerunErr scripts the error every RerunFailedCI call returns.
func (f *RerunFake) SetRerunErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// SetNeverStartedErr scripts the error every NeverStartedChecks call returns.
func (f *RerunFake) SetNeverStartedErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.neverErr = err
}

// Reruns returns the PR URL of each RerunFailedCI call, in order.
func (f *RerunFake) Reruns() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// RerunFailedCI records the call and returns the scripted error.
func (f *RerunFake) RerunFailedCI(url string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, url)
	return f.err
}

// NeverStartedChecks returns the names SetNeverStarted scripted for url, or
// the error SetNeverStartedErr scripted.
func (f *RerunFake) NeverStartedChecks(url string) ([]string, error) {
	f.mu.Lock()
	err := f.neverErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.scriptedNeverStarted(url), nil
}
