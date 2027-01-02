package freshness

// NonConverging reports whether staleRev repeats the rev the prior launcher
// process already exited stale on: a rebuild against that tip left it stale.
// An empty staleRev is never non-converging.
func NonConverging(staleRev, priorStaleRev string) bool {
	return staleRev != "" && staleRev == priorStaleRev
}
