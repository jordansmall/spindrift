package ledger

import "time"

// SetNetworkTimeout shrinks the bound on each git network step and returns
// the func that restores it.
func SetNetworkTimeout(d time.Duration) (restore func()) {
	old := networkTimeout
	networkTimeout = d
	return func() { networkTimeout = old }
}

// LsRemote exposes lsRemote to the external ledger tests.
func (r Remote) LsRemote(ref string) (string, error) { return r.lsRemote(ref) }
