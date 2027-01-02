package github

import "spindrift.dev/launcher/internal/forge"

// FailureDetail renders the PR's failing checks into a bounded report, or ""
// when none are failing. The fetch is best-effort: a non-nil error means the
// detail is unavailable, and callers should proceed without it.
func (e *execClient) FailureDetail(url string) (string, error) {
	return viaPR(e, "read a PR's failing checks", func(pf forge.PRForge) (string, error) { return pf.FailureDetail(url) })
}
