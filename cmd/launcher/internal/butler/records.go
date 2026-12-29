package butler

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/ledger"
	"spindrift.dev/launcher/internal/recordsdigest"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/signalwire"
)

// withStore runs fn against the Dispatch Records store, creating the store if
// it does not exist yet.
func (p Policy) withStore(fn func(*dispatchrecord.Store) error) error {
	if p.RecordsRoot == "" {
		return errNoRecordsRoot
	}
	store, err := dispatchrecord.Open(p.RecordsRoot, p.Drivers)
	if err != nil {
		return fmt.Errorf("open dispatch records store: %w", err)
	}
	defer store.Close()
	return fn(store)
}

// withExistingStore is withStore except a store that does not exist yet is
// never opened, since dispatchrecord.Open would create it, and fn does not run.
func (p Policy) withExistingStore(fn func(*dispatchrecord.Store) error) error {
	if p.RecordsRoot == "" {
		return errNoRecordsRoot
	}
	if _, err := os.Stat(hostpaths.DispatchRecordsDB(p.RecordsRoot)); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat dispatch records store: %w", err)
	}
	return p.withStore(fn)
}

var errNoRecordsRoot = errors.New("no dispatch records root configured")

// loadRecords reads the Dispatch Records store a records-scoped Chore sweeps
// (ADR 0062). A store that does not exist yet is no Records, not an error.
func (p Policy) loadRecords() (records []dispatchrecord.Record, err error) {
	if p.RecordsRoot == "" {
		return nil, nil
	}
	err = p.withExistingStore(func(s *dispatchrecord.Store) error {
		var rerr error
		if records, rerr = s.Records(); rerr != nil {
			return fmt.Errorf("read dispatch records: %w", rerr)
		}
		return nil
	})
	return records, err
}

// storeSnapshot writes a records Chore sweep's digest to the Dispatch Records
// store, creating it if this is the first write. The Ledger carries only the
// ref (ADR 0062, ADR 0070): the digest itself is never committed or pushed.
func (p Policy) storeSnapshot(snap dispatchrecord.Snapshot) error {
	return p.withStore(func(s *dispatchrecord.Store) error {
		if err := s.PutSnapshot(snap); err != nil {
			return fmt.Errorf("store %s snapshot: %w", snap.Chore, err)
		}
		return nil
	})
}

// loadSnapshot reads back the snapshot stored under the Chore and recordID; ok
// is false when the store, or the row, does not exist.
func (p Policy) loadSnapshot(chore, recordID string) (snap dispatchrecord.Snapshot, ok bool, err error) {
	err = p.withExistingStore(func(s *dispatchrecord.Store) error {
		var lerr error
		if snap, ok, lerr = s.Snapshot(chore, recordID); lerr != nil {
			return fmt.Errorf("load %s snapshot: %w", chore, lerr)
		}
		return nil
	})
	if err != nil {
		return snap, false, err
	}
	return snap, ok, nil
}

// recordsSettle is a records-scoped sweep's part of settle: it holds the
// digest's stored snapshot, vets the Box's findings against it, and puts the
// snapshot ref on the done commit. chore and ref.Sweep key the stored row;
// rendered is filled by validate; knobs are the values digest read, so Render
// and Validate see the same sample floor.
type recordsSettle struct {
	chore    string
	ref      ledger.Snapshot
	rendered string
	digest   recordsdigest.Strategy
	knobs    recordsdigest.Knobs
	policy   Policy
	tree     Tree
	head     string
	out      io.Writer
	now      func() time.Time
}

// load fills rendered from the stored snapshot rather than the digest the Box
// was handed, so validation holds the Box to what the store says it was served.
// A missing row, or one whose text no longer hashes to ref.SHA256, is an error:
// the settle fails and the claim stands.
func (r *recordsSettle) load() error {
	snap, ok, err := r.policy.loadSnapshot(r.chore, r.ref.Sweep)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s snapshot %s is missing from the dispatch records store", r.chore, r.ref.Sweep)
	}
	sum := sha256.Sum256([]byte(snap.Rendered))
	if got := hex.EncodeToString(sum[:]); snap.SHA256 != r.ref.SHA256 || got != r.ref.SHA256 {
		return fmt.Errorf("%s snapshot %s does not match its ledger ref %s", r.chore, r.ref.Sweep, r.ref.SHA256)
	}
	r.rendered = snap.Rendered
	return nil
}

// validate loads the stored snapshot, then vets raw against its anchors and the
// Digest's Validate hook (vetFindings). A tracked-files error fails the settle
// so the next sweep retries.
func (r *recordsSettle) validate(num string, raw []string) ([]string, []ledger.Drop, error) {
	if err := r.load(); err != nil {
		return nil, nil, err
	}
	var tracked map[string]bool
	trackedFiles := func() (map[string]bool, error) {
		if tracked != nil {
			return tracked, nil
		}
		files, err := r.tree.TrackedFiles(r.head)
		if err != nil {
			return nil, fmt.Errorf("list tracked files at %s: %w", r.head, err)
		}
		tracked = make(map[string]bool, len(files))
		for _, f := range files {
			tracked[f] = true
		}
		return tracked, nil
	}
	var refuse func(signalwire.IssueIntent) (string, error)
	if r.digest.Validate != nil {
		refuse = func(in signalwire.IssueIntent) (string, error) {
			return r.digest.Validate(in, r.rendered, r.knobs.Limits, trackedFiles)
		}
	}
	return vetFindings(r.out, num, r.chore, raw, r.digest.Anchors(r.rendered), refuse)
}

func (*recordsSettle) lead(settle.Finding) string           { return "" }
func (*recordsSettle) labels(settle.Finding) []string       { return nil }
func (*recordsSettle) filed(settle.Finding, forge.IssueRef) {}

// trailer is the host-rendered evidence rows. They follow any promotion note,
// so the visible body ends with them rather than the model's transcription.
func (r *recordsSettle) trailer(f settle.Finding) string {
	if r.digest.Evidence == nil {
		return ""
	}
	return strings.TrimRight(r.digest.Evidence(r.rendered, f.Cites), "\n")
}

// dedup keys a finding on the pattern it names and sets the cutoff from the
// Digest's cooldown knob, but only this Chore's own findings expire on it;
// other Chores' site keys never do. The cutoff must stay now-cooldown: a zero
// NotPlannedBefore never expires, but a zero cooldown would expire every
// not-planned close.
func (r *recordsSettle) dedup() settle.DedupPolicy {
	return settle.DedupPolicy{Chore: r.chore, Terms: r.digest.DedupTerms, NotPlannedBefore: r.now().Add(-r.knobs.Cooldown)}
}

func (r *recordsSettle) finish(state *ledger.State) { state.Snapshot = &r.ref }
