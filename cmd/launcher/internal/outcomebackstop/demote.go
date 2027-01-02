package outcomebackstop

import (
	"fmt"
	"io"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/outcome"
)

// DemoteAlreadyResolved corrects a status=already-resolved claim to
// status=blocked when Base..Branch carries commits, which contradict it, and
// relays them as a blocked run's would be. Any other prior line, an
// advise-only kind, or a zero commit count writes nothing to w.
func DemoteAlreadyResolved(cfg Config, priorOutcomeLine string, w io.Writer) error {
	if d, ok := dispatchkind.ByName(cfg.Kind); ok && d.AdviseOnly {
		return nil
	}
	prior, err := outcome.Parse(priorOutcomeLine)
	if err != nil || prior.Status != outcome.StatusAlreadyResolved {
		return nil
	}

	git := cfg.Git
	if git == nil {
		git = realGit(cfg.Repo)
	}

	count, countErr := commitCount(git, cfg.Base, cfg.Branch)
	var note string
	switch {
	case countErr != nil:
		// Fail closed like Run's own rev-list handling: an unresolvable
		// count must not let a false already-resolved claim through unchallenged.
		note = fmt.Sprintf("agent reported already-resolved but commits on %s could not be counted: %s", cfg.Branch, countErr)
	case count == 0:
		return nil
	default:
		note = fmt.Sprintf("agent reported already-resolved but %d commits exist on %s", count, cfg.Branch)
		// bundleout fails on the same count error and writes no bundle, so only
		// this arm has a relay to note.
		note += cfg.relayNote()
	}

	return emit(w, cfg.Issue, cfg.Branch, outcome.StatusBlocked, note)
}
