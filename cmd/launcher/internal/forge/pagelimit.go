package forge

import (
	"fmt"
	"os"

	"spindrift.dev/launcher/internal/connectorprotocol"
)

// ResultPageLimit bounds a single issue-tracker list/search page across
// adapters, except the Dispatchable read (DispatchablePoolLimit). It is also
// the candidate window discovery cuts that pool to; a backlog larger than it
// drains over successive dispatch runs.
const ResultPageLimit = 100

// DispatchablePoolLimit bounds the Dispatchable read. Priority (ADR 0040) must
// order the whole pool before discovery cuts it to ResultPageLimit candidates
// (issue #7819), so the read is far wider than the window.
const DispatchablePoolLimit = connectorprotocol.DispatchablePoolLimit

// WarnPageMayTruncateBacklog warns when a page of list/search results from
// source hit ResultPageLimit, so the real backlog may be larger.
func WarnPageMayTruncateBacklog(source string, count int) {
	if count >= ResultPageLimit {
		fmt.Fprintf(os.Stderr, "WARNING: %s returned %d issues (limit %d); backlog may be larger — rerun to drain\n",
			source, count, ResultPageLimit)
	}
}

// WarnPoolMayTruncatePriority warns when the Dispatchable read from source hit
// DispatchablePoolLimit, so issues past the bound escape priority ordering.
func WarnPoolMayTruncatePriority(source string, count int) {
	if count >= DispatchablePoolLimit {
		fmt.Fprintf(os.Stderr, "WARNING: %s returned %d dispatchable issues (pool bound %d); priority order past the bound may be inexact\n",
			source, count, DispatchablePoolLimit)
	}
}

// DedupScanLimit bounds each Connector tracker.labeled page (issue #3609); the
// Connector pages on past it by cursor. It is larger than ResultPageLimit: the
// label filter already keeps the scanned population small, and a truncated
// dedup scan files the exact duplicate the scan exists to prevent, worse than
// ResultPageLimit's "rerun to drain", which only delays triage.
const DedupScanLimit = 500

// WarnDedupScanMayTruncate warns when a single label's page of dedup-scan
// results from source hit DedupScanLimit, so older findings under label may
// have fallen off the scan and get re-filed as duplicates.
func WarnDedupScanMayTruncate(source, label string, count int) {
	if count >= DedupScanLimit {
		fmt.Fprintf(os.Stderr, "WARNING: %s returned %d %s issues (limit %d); older findings fell off the dedup scan and may be re-filed\n",
			source, count, label, DedupScanLimit)
	}
}

// WarnDedupScanStopped warns when a cursor walk of label's issues from source
// stopped at core's bound (named by bound, e.g. "page") after pages pages and
// count issues, before the end, so older findings may have fallen off the scan.
func WarnDedupScanStopped(source, label, bound string, pages, count int) {
	fmt.Fprintf(os.Stderr, "WARNING: %s stopped at the %s bound after %d pages (%d %s issues) without reaching the end; older findings fell off the dedup scan and may be re-filed\n",
		source, bound, pages, count, label)
}

// DispatchablePageLister is the optional IssueTracker interface for adapters
// whose ListIssues(Dispatchable) reads the whole DispatchablePoolLimit pool.
// ListDispatchablePage reads only the first ResultPageLimit of it, for a
// caller that needs no priority order (shell completion, #7859).
type DispatchablePageLister interface {
	ListDispatchablePage() ([]Issue, error)
}

// FullyPaginated is the optional IssueTracker interface for adapters that walk
// every page of the forge API instead of returning one page capped at
// ResultPageLimit (DispatchablePoolLimit for a Connector's Dispatchable read).
// When WalksAllPages reports true, a page-limit fail-safe (#707/#986) may treat
// a result of len >= ResultPageLimit as complete rather than truncated. The
// Connector tracker reports false.
type FullyPaginated interface {
	// WalksAllPages reports whether this tracker's list results are always
	// a complete, non-truncated set.
	WalksAllPages() bool
}
