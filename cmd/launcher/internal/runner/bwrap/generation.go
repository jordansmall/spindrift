package bwrap

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"spindrift.dev/launcher/internal/flock"
	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/runner"
)

// statHostNixDB is the test seam for VacuumStoreDBInto's hostNixDBPath preflight,
// so the missing-host-db assertion does not depend on the test machine having a
// real /nix/var/nix/db/db.sqlite.
var statHostNixDB = func() error {
	_, err := os.Stat(hostNixDBPath)
	return err
}

// lockRaceWindowHook runs between the os.OpenFile that opens a lock path and the
// flock attempt that follows (the shared Flock or tryExclusive), so a test can
// deterministically swap the path's inode inside the window
// flock.FDMatchesPath guards (issue #3005). No-op in production.
var lockRaceWindowHook = func() {}

// tryExclusive is flock.TryExclusive behind a seam so a test can force a
// non-contention failure (ENOLCK) that no real filesystem here produces.
var tryExclusive = flock.TryExclusive

// vacuumTempRaceWindowHook runs in createLockedVacuumTemp's CreateTemp-to-Flock
// window so a test can sweep the fresh temp. No-op in production.
var vacuumTempRaceWindowHook = func() {}

// NixVarSnapshotDir is the host-side directory standing in for /nix/var inside a
// bwrap Box's overlay lower (ADR 0042): a VACUUMed host db.sqlite lands at
// <dir>/db-<V>/nix/db/db.sqlite, V the host DB version (issue #6072), so the
// Box's nix trusts host-present store paths. generation scopes it to one
// agent-closure (issue #2680); empty means the flat pre-#2680 path.
func NixVarSnapshotDir(pwd, generation string) string {
	return filepath.Join(NixVarSnapshotRoot(pwd), generation)
}

// NixVarSnapshotRoot is the directory NixVarSnapshotDir nests generation subdirs
// under, and the sweep root reclaimStaleSnapshots RemoveAlls entries of. Derive
// it from pwd, never by filepath.Dir on an already-joined NixVarSnapshotDir:
// with an empty generation the flat path IS the snapshot dir, so its parent is
// .spindrift, home to unrelated siblings a sweep must never touch (issue #2680).
func NixVarSnapshotRoot(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "nix-var-snapshot")
}

// NixGCRootsRoot is the directory holding one GC-root dir per closure
// generation (issue #5995). A sibling of NixVarSnapshotRoot, never inside it:
// reclaimStaleSnapshots treats every entry under the snapshot root as a
// generation, so a GC-roots dir there would be swept as a stale one.
func NixGCRootsRoot(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "nix-gcroots")
}

// HostPrebuildLockPath is the per-checkout lock ordering the host pre-build
// against Boxes. A sibling of the snapshot and GC-roots roots, never inside
// them, and never removed, so a plain open plus flock needs no identity retry.
func HostPrebuildLockPath(pwd string) string {
	return filepath.Join(pwd, ".spindrift", "nix-host-prebuild.lock")
}

func openHostPrebuildLock(pwd string) (*os.File, error) {
	path := HostPrebuildLockPath(pwd)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
}

// lockHostPrebuildShared takes the shared lock a Box with nix holds for life,
// calling onWait before it blocks behind a running pre-build so a starting Box
// waits it out instead of racing it. Closing cancel ends that wait with
// runner.ErrKilled and no lock held.
func lockHostPrebuildShared(pwd string, onWait func(), cancel <-chan struct{}) (*os.File, error) {
	lf, err := openHostPrebuildLock(pwd)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(lf.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		onWait()
		err = pollHostPrebuildShared(lf, cancel)
	}
	if err != nil {
		lf.Close()
		return nil, err
	}
	return lf, nil
}

// hostPrebuildPollInterval paces the shared-lock retry: a blocking flock
// cannot be interrupted from Go, so the wait polls LOCK_NB to stay cancellable.
const hostPrebuildPollInterval = 250 * time.Millisecond

func pollHostPrebuildShared(lf *os.File, cancel <-chan struct{}) error {
	tick := time.NewTicker(hostPrebuildPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-cancel:
			return runner.ErrKilled
		case <-tick.C:
		}
		err := syscall.Flock(int(lf.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
	}
}

// tryLockHostPrebuildExclusive reports held (with a nil file) when a Box or a
// sibling pre-build has the lock. It never waits: a failed probe proves a Box
// on this checkout is live, and a realise now would leave paths in its lower
// store but invalid in its DB (the #6095 EPERM). The lock is per checkout; a
// launcher on another checkout sharing the host store is not covered.
func tryLockHostPrebuildExclusive(pwd string) (lf *os.File, held bool, err error) {
	lf, err = openHostPrebuildLock(pwd)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lf.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return lf, false, nil
}

// snapshotDBPath is where a generation dir's snapshot lands. Its presence, not
// the dir's, marks the snapshot complete: VacuumStoreDBInto creates the dir
// before it installs db.sqlite.
func snapshotDBPath(dir string) string {
	return filepath.Join(dir, "nix", "db", StoreDBName)
}

// RealizeLockPath is the lock concurrent cold starts on one snapshot root
// serialize their snapshot write on. A sibling of root, since
// reclaimStaleSnapshots sweeps any NAME.lock under root, and distinct from
// SnapshotLockPath, which a running Box holds shared for life. Never removed,
// so its inode is stable.
func RealizeLockPath(root string) string {
	return root + ".realize.lock"
}

// lockRealize takes the exclusive realize lock on root, calling onWait (if
// non-nil) before it blocks behind a sibling launcher. Callers hold it only
// around the snapshot write.
func lockRealize(root string, onWait func()) (*os.File, error) {
	lf, err := os.OpenFile(RealizeLockPath(root), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		if onWait != nil {
			onWait()
		}
		err = syscall.Flock(int(lf.Fd()), syscall.LOCK_EX)
	}
	if err != nil {
		lf.Close()
		return nil, err
	}
	return lf, nil
}

// registerGenerationRoot keeps storePaths, otherwise realized --no-link, from
// being garbage-collected under a running Box, via --out-link indirect roots
// under <rootsRoot>/<generation>/. One build per path, so one invalid path
// leaves the rest rooted. The flat path (empty generation) is never reclaimed,
// so a root there would leak forever. Never fails the build: a missed root
// only risks a later GC.
func registerGenerationRoot(rootsRoot, generation string, storePaths []string) {
	if generation == "" || rootsRoot == "" {
		return
	}
	var paths []string
	for _, p := range storePaths {
		if p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return
	}
	genDir, ok := generationRootsDir(rootsRoot, generation)
	if !ok {
		return
	}
	for i, p := range paths {
		outLinkRoot(filepath.Join(genDir, artifactRootLink(i)), generation, p)
	}
}

// generationRootsDir creates and returns the GC-root dir of generation; false
// (after a warning) when it cannot be made.
func generationRootsDir(rootsRoot, generation string) (string, bool) {
	genDir := filepath.Join(rootsRoot, generation)
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		fmt.Printf("==> bwrap runner: warning: could not create GC-root dir %s for generation %s (%v); its store paths are not protected from garbage collection\n", genDir, generation, err)
		return "", false
	}
	return genDir, true
}

// outLinkRoot roots storePath through an indirect --out-link at link, warning
// rather than failing. The warning names link, not storePath: nix's own stderr
// already names the path, and CodeQL reads the passwd file's path as a secret.
func outLinkRoot(link, generation, storePath string) {
	cmd := execCommand("nix", "build", "--out-link", link, "--", storePath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("==> bwrap runner: warning: could not register GC root %s in generation %s (%v); its store path is not protected from garbage collection\n", link, generation, err)
	}
}

// connectorHostRootLink names connector-host's root beside the artifact-<i>
// links, which index only the Box's mounted artifacts.
const connectorHostRootLink = "connector-host"

// registerMountedArtifactRoots roots everything a Box on generation mounts:
// closureSide (the build path's per-file artifacts, or the hot-swap path's
// whole closure, which contains them) plus the host-side passwd, group and
// syscall filter. It names that host-side set once for both callers.
func registerMountedArtifactRoots(rootsRoot, generation string, closureSide []string, passwdFile, groupFile, syscallFilterPath string) {
	registerGenerationRoot(rootsRoot, generation, append(slices.Clone(closureSide), passwdFile, groupFile, syscallFilterPath))
}

// ClosureGeneration derives NixVarSnapshotDir's generation subdir from a
// bwrap artifacts part's ImageTag. The tag is untrusted and becomes a path
// reclaimStaleSnapshots RemoveAlls, hence SafePathComponent. A rejected
// non-empty tag warns, since its flat-path fallback disables stale reclaim.
func ClosureGeneration(imageTag string) string {
	gen := runner.SafePathComponent(imageTag)
	if imageTag != "" && gen == "" {
		fmt.Printf("==> bwrap runner: warning: generation source %q is not a usable generation label; falling back to the legacy flat nix-var snapshot path (stale-generation reclaim disabled)\n", truncateGenerationLabel(imageTag))
	}
	return gen
}

// generationLabelWarnLimit bounds how much of an untrusted, unbounded rejected
// generation source ClosureGeneration's warning echoes into the log.
const generationLabelWarnLimit = 256

// truncateGenerationLabel cuts s on a rune boundary so the tail cannot become a
// mangled half-rune that %q would escape as \xNN noise.
func truncateGenerationLabel(s string) string {
	if len(s) <= generationLabelWarnLimit {
		return s
	}
	r := []rune(s)
	if len(r) <= generationLabelWarnLimit {
		return s
	}
	return string(r[:generationLabelWarnLimit]) + "..."
}

// SnapshotLockPath spells the "<generation dir>.lock" convention: a sibling,
// since --overlay-src binds the dir itself into the sandbox.
func SnapshotLockPath(dir string) string {
	return dir + ".lock"
}

// LockSnapshotShared takes a blocking shared flock on dir's SnapshotLockPath,
// creating it. A concurrent sweepOrphanedLock can remove the path between open
// and Flock, so identity is verified afterwards and a fresh fd retried, bounded
// (issues #2680, #3005).
func LockSnapshotShared(dir string) (*os.File, error) {
	const maxAttempts = 100
	path := SnapshotLockPath(dir)
	for attempt := 0; attempt < maxAttempts; attempt++ {
		lf, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, err
		}
		lockRaceWindowHook()
		if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_SH); err != nil {
			lf.Close()
			return nil, err
		}
		if flock.FDMatchesPath(lf, path) {
			return lf, nil
		}
		UnlockSnapshot(lf)
	}
	return nil, fmt.Errorf("lockSnapshotShared: %s kept changing identity after locking across %d attempts", path, maxAttempts)
}

// UnlockSnapshot releases lf's flock and closes it; a nil lf is a no-op so
// callers can defer this unconditionally.
func UnlockSnapshot(lf *os.File) {
	if lf == nil {
		return
	}
	_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	lf.Close()
}

// tryLockIdle takes lockPath's exclusive lock, or returns nil once it has
// skipped: silently when a Box holds it or the file was replaced under us,
// with a warning naming leftInPlace when the lock can't be opened or flocked.
// The caller defers UnlockSnapshot on a non-nil result.
func tryLockIdle(lockPath, leftInPlace string) *os.File {
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		fmt.Printf("==> bwrap runner: warning: could not open lock %s (%v); leaving %s in place\n", lockPath, err, leftInPlace)
		return nil
	}
	lockRaceWindowHook()
	if err := tryExclusive(lf); err != nil {
		lf.Close()
		if !errors.Is(err, flock.ErrHeld) {
			fmt.Printf("==> bwrap runner: warning: could not lock %s (%v); leaving %s in place\n", lockPath, err, leftInPlace)
		}
		return nil
	}
	if !flock.FDMatchesPath(lf, lockPath) {
		UnlockSnapshot(lf)
		return nil
	}
	return lf
}

// SnapshotGeneration prepares a closure hot-swapped mid-run before binding it.
// For a nixInBox Consumer it writes the nix-var snapshot for the host DB's
// current version (ADR 0043, issues #2682, #6072), so the copy happens here
// rather than in Run's recreate; an existing db.sqlite is not re-vacuumed, as
// a live Box may be reading it. It never reclaims; the launcher's lifetime hold
// normally covers this generation between Boxes once swapped in; a deferred or
// failed hold leaves it unheld until Run retries (issue #8511).
//
// It always GC-roots what a Box on the swapped generation mounts, even when
// db.sqlite already exists, so a re-swap onto a generation still roots it
// (issue #5995). With nixInBox off only the lock and roots happen (issue
// #5996). It drops the version lock before returning; Run
// takes it for the Box's life.
func SnapshotGeneration(art inputdoc.BwrapArtifacts, pwd, closurePath string) error {
	generation := ClosureGeneration(closurePath)
	dir := NixVarSnapshotDir(pwd, generation)
	root := NixVarSnapshotRoot(pwd)

	if mkErr := os.MkdirAll(root, 0o755); mkErr != nil {
		fmt.Printf("==> bwrap runner: warning: could not create nix-var snapshot root %s (%v); a concurrent build cannot detect this generation is mid-write\n", root, mkErr)
	}
	if art.NixConfigFile.String() != "" {
		retireFlatSnapshot(dir)
	}
	lf, lockErr := LockSnapshotShared(dir)
	if lockErr != nil {
		fmt.Printf("==> bwrap runner: warning: could not acquire generation lock %s (%v); a concurrent build cannot detect this generation is mid-write\n", SnapshotLockPath(dir), lockErr)
	}
	defer UnlockSnapshot(lf)

	registerMountedArtifactRoots(NixGCRootsRoot(pwd), generation, []string{closurePath}, art.PasswdFile.String(), art.GroupFile.String(), art.SyscallFilter.String())

	if art.NixConfigFile.String() == "" {
		return nil
	}
	_, vlf, err := prepareSnapshotVersion(dir)
	UnlockSnapshot(vlf)
	return err
}

// hostNixDBPath is the host's real, live nix store database, never a path inside
// a sandbox: the snapshot writers run host-side, on both the build and run paths.
// It is the one Go call site that reaches into live host store metadata.
const hostNixDBPath = "/nix/var/nix/db/db.sqlite"

// VacuumStoreDBInto writes dir/nix/db/db.sqlite for an explicit version dir
// rather than an adapter's baked field, so the hot-swap caller
// (SnapshotGeneration) reuses it too (issue #2682). The finished temp is
// linked in only if db.sqlite is absent, never replacing one a running Box may
// be reading (ADR 0043). It compacts in the same step (ADR 0042: ~302MB raw vs
// ~104MB, and overlay copy-up rewrites a file whole into the Box's tmpfs). The
// temp is the launcher's own, so the snapshot needs no chown.
func VacuumStoreDBInto(dir string) error {
	if err := checkHostNixDB(); err != nil {
		return err
	}

	dest := snapshotDBPath(dir)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("mkdir nix-var-snapshot: %w", err)
	}

	// Vacuum into a uniquely named temp and install only on success, so dest
	// only ever names a complete snapshot: existence checks trust it, and a
	// failed vacuum must neither leave a partial dest nor destroy a previous
	// one (#2664, #4817). The name must be unique: concurrent launchers hold
	// only a shared lock.
	sweepStaleVacuumTemps(filepath.Dir(dest))
	tmpFile, err := createLockedVacuumTemp(filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer tmpFile.Close()
	tmp := tmpFile.Name()
	// "VACUUM INTO" accepts the empty file CreateTemp leaves and keeps its mode,
	// so without this chmod CreateTemp's 0600 would carry into the snapshot.
	if err := tmpFile.Chmod(0o644); err != nil {
		removeVacuumTemp(tmp)
		return fmt.Errorf("prepare temp nix store db snapshot %s: %w", tmp, err)
	}

	// VACUUM INTO uses sqlite's online backup, so unlike a plain copy it cannot
	// catch a concurrent nix-daemon write mid-write. tmp is escaped for a
	// single-quoted SQL literal; unlike sqlite3's dot-commands, a SQL
	// statement on argv is not whitespace-tokenized.
	escapedTmp := strings.ReplaceAll(tmp, "'", "''")
	stmt := fmt.Sprintf("VACUUM INTO '%s';", escapedTmp)
	vacuumInto := execCommand("sqlite3", hostNixDBPath, stmt)
	vacuumInto.Stdout = os.Stdout
	vacuumInto.Stderr = os.Stderr
	if err := vacuumInto.Run(); err != nil {
		removeVacuumTemp(tmp)
		return fmt.Errorf("sqlite3 vacuum-into nix store db snapshot: %w", err)
	}

	// Link, never rename: a Box may already be reading a concurrently
	// installed dest (ADR 0043).
	err = os.Link(tmp, dest)
	removeVacuumTemp(tmp)
	if errors.Is(err, fs.ErrExist) {
		fmt.Printf("==> bwrap runner: nix-var snapshot %s was installed concurrently; keeping it\n", dest)
		return nil
	}
	if err != nil {
		return fmt.Errorf("install nix store db snapshot %s: %w", dest, err)
	}
	return nil
}

// maxVacuumTempAttempts bounds createLockedVacuumTemp's retries against a
// concurrent sweep.
const maxVacuumTempAttempts = 3

// createLockedVacuumTemp creates a vacuum temp in dir holding the exclusive
// flock that marks it owned. A concurrent sweep can unlink the temp between
// CreateTemp and Flock, so a path mismatch retries with a new temp; once the
// locked fd matches the path, no sweep can remove it. A stat failure also
// reads as a mismatch and may leave that temp behind, unlocked, for the next
// sweepStaleVacuumTemps.
func createLockedVacuumTemp(dir string) (*os.File, error) {
	for range maxVacuumTempAttempts {
		f, err := os.CreateTemp(dir, vacuumTempPrefix+"*")
		if err != nil {
			return nil, fmt.Errorf("create temp nix store db snapshot: %w", err)
		}
		tmp := f.Name()
		vacuumTempRaceWindowHook()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			f.Close()
			removeVacuumTemp(tmp)
			return nil, fmt.Errorf("lock temp nix store db snapshot %s: %w", tmp, err)
		}
		if flock.FDMatchesPath(f, tmp) {
			return f, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("create temp nix store db snapshot in %s: swept by a concurrent launcher across %d attempts", dir, maxVacuumTempAttempts)
}

// StoreDBName is the snapshot file name under <dir>/nix/db, where <dir> is a
// version dir (db-<V>, or a flat pre-#6072 generation dir); vacuumTempPrefix
// derives from it.
const StoreDBName = "db.sqlite"

// vacuumTempPrefix names the temp siblings VacuumStoreDBInto writes before
// installing them over db.sqlite.
const vacuumTempPrefix = StoreDBName + ".tmp-"

// removeVacuumTemp deletes a vacuum temp and its sqlite3 journal, warning on
// any failure but a file already gone: a leaked temp is ~100MB until the next
// sweep, and a journal outliving its temp is never swept (see isVacuumTempName).
func removeVacuumTemp(path string) {
	for _, p := range []string{path, path + "-journal"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Printf("==> bwrap runner: warning: could not remove temp nix store db snapshot %s: %v\n", p, err)
		}
	}
}

// sweepStaleVacuumTemps removes vacuum temps in dir whose owner's exclusive
// flock is gone; an owner that has not locked yet re-checks and retries. Only
// CreateTemp-shaped names count: sqlite3's <tmp>-journal shares the prefix but
// holds no flock, so a live vacuum's journal would look stale. A stale temp's
// journal goes with it. Best-effort: errors only warn.
func sweepStaleVacuumTemps(dir string) {
	matches, err := filepath.Glob(filepath.Join(dir, vacuumTempPrefix+"*"))
	if err != nil {
		fmt.Printf("==> bwrap runner: warning: could not list stale temp nix store db snapshots in %s: %v\n", dir, err)
		return
	}
	for _, path := range matches {
		if !isVacuumTempName(filepath.Base(path)) {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				fmt.Printf("==> bwrap runner: warning: could not open temp nix store db snapshot %s: %v\n", path, err)
			}
			continue
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			removeVacuumTemp(path)
		} else if !errors.Is(err, syscall.EWOULDBLOCK) {
			fmt.Printf("==> bwrap runner: warning: could not probe temp nix store db snapshot %s: %v\n", path, err)
		}
		f.Close()
	}
}

// isVacuumTempName reports whether name has the shape os.CreateTemp gives a
// vacuum temp: vacuumTempPrefix followed only by decimal digits. It says
// nothing about ownership, which is the flock.
func isVacuumTempName(name string) bool {
	suffix, ok := strings.CutPrefix(name, vacuumTempPrefix)
	return ok && isDecimal(suffix)
}

// snapshotVersionPrefix names the per-host-DB-version dirs nested under a
// generation dir (issue #6072): <generation>/db-<V>.
const snapshotVersionPrefix = "db-"

// snapshotVersionDir is the snapshot dir for host-DB version under genDir. Each
// version is its own immutable lower with its own SnapshotLockPath sibling, so a
// newer host DB never replaces a snapshot a running Box mounts.
func snapshotVersionDir(genDir, version string) string {
	return filepath.Join(genDir, snapshotVersionPrefix+version)
}

// checkHostNixDB stats the host store DB, naming the path in the error.
func checkHostNixDB() error {
	if err := statHostNixDB(); err != nil {
		return fmt.Errorf("host nix store db not found at %s: %w", hostNixDBPath, err)
	}
	return nil
}

// hostStoreDBVersion is the host DB's version, "<max>-<count>" over
// ValidPaths. nix never reuses an id, so at a fixed max rows only shrink and
// (max, count) names one ValidPaths set in the DB's history. A GC deletion
// changes count (or max), so every host GC lands in a fresh db-<V> dir rather than reusing a snapshot listing deleted
// paths (issue #6101). The probe precedes VACUUM INTO, so a snapshot may be
// slightly newer than its key. Its own seam, so tests counting sqlite3 calls
// need not model it.
var hostStoreDBVersion = func() (string, error) {
	if err := checkHostNixDB(); err != nil {
		return "", err
	}
	out, err := execCommand("sqlite3", hostNixDBPath, "SELECT coalesce(max(id), 0) || '-' || count(*) FROM ValidPaths;").Output()
	if err != nil {
		return "", fmt.Errorf("sqlite3 probe of host nix store db version: %w", err)
	}
	v := strings.TrimSpace(string(out))
	if _, ok := parseSnapshotVersion(v); !ok {
		return "", fmt.Errorf("host nix store db version %q is not <max>-<count>", v)
	}
	return v, nil
}

// snapshotVersion is a host DB version: the max id and row count of ValidPaths.
type snapshotVersion struct{ maxID, count int }

// newerThan orders versions newest first: max descending, then count ascending,
// since at a fixed max rows are only ever deleted.
func (v snapshotVersion) newerThan(o snapshotVersion) bool {
	return v.maxID > o.maxID || (v.maxID == o.maxID && v.count < o.count)
}

// legacyVersionCount is the count a bare "<max>" gets, ranking a pre-#6101
// db-<max> behind any "<max>-<count>" at the same max as the older write.
const legacyVersionCount = math.MaxInt

// parseSnapshotVersion splits a "<max>-<count>" host DB version.
func parseSnapshotVersion(v string) (snapshotVersion, bool) {
	m, c, found := strings.Cut(v, "-")
	if !found || !isDecimal(m) || !isDecimal(c) {
		return snapshotVersion{}, false
	}
	maxID, err1 := strconv.Atoi(m)
	count, err2 := strconv.Atoi(c)
	if err1 != nil || err2 != nil { // both halves are digits: overflow only
		return snapshotVersion{}, false
	}
	return snapshotVersion{maxID, count}, true
}

// snapshotVersionRank parses the V of a db-<V> dir name. It also takes the
// bare "<max>" a pre-#6101 launcher wrote (see legacyVersionCount). ok is false
// for any other shape.
func snapshotVersionRank(v string) (snapshotVersion, bool) {
	if isDecimal(v) {
		n, err := strconv.Atoi(v)
		return snapshotVersion{n, legacyVersionCount}, err == nil
	}
	return parseSnapshotVersion(v)
}

// isSnapshotVersion reports whether v is a V the launcher writes or once wrote.
func isSnapshotVersion(v string) bool {
	_, ok := snapshotVersionRank(v)
	return ok
}

// isDecimal reports whether s is a non-empty run of ASCII digits.
func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// newestSnapshotDir is the complete snapshot under genDir with the newest
// version, so a failed host probe can still reuse what a prior run wrote; ""
// when there is none. A flat pre-#6072 snapshot never counts (issue #6100).
func newestSnapshotDir(genDir string) string {
	entries, err := os.ReadDir(genDir)
	if err != nil && !os.IsNotExist(err) {
		fmt.Printf("==> bwrap runner: warning: could not read nix-var snapshot dir %s (%v); treating it as having no snapshot\n", genDir, err)
	}
	var best string
	var bestV snapshotVersion
	for _, e := range entries {
		v, ok := strings.CutPrefix(e.Name(), snapshotVersionPrefix)
		if !ok || !e.IsDir() {
			continue
		}
		ver, ok := snapshotVersionRank(v)
		if !ok || (best != "" && !ver.newerThan(bestV)) {
			continue
		}
		dir := filepath.Join(genDir, e.Name())
		if _, err := os.Stat(snapshotDBPath(dir)); err == nil {
			best, bestV = dir, ver
		}
	}
	return best
}

// currentSnapshotDir is the snapshot dir a Box should mount for the host DB as
// it is now. When the version probe fails it degrades to the newest snapshot on
// disk, which may be stale but is DB-valid for what it covers; with none, the
// probe error stands.
func currentSnapshotDir(genDir string) (string, error) {
	v, err := hostStoreDBVersion()
	if err == nil {
		return snapshotVersionDir(genDir, v), nil
	}
	if dir := newestSnapshotDir(genDir); dir != "" {
		fmt.Printf("==> bwrap runner: warning: could not read host nix store db version (%v); reusing the newest existing snapshot %s\n", err, dir)
		return dir, nil
	}
	return "", fmt.Errorf("read host nix store db version: %w", err)
}

// prepareSnapshotVersion resolves the current version dir under genDir, takes
// its shared lock and writes the snapshot unless one is already there. The lock
// is returned held, since a Box keeps it for its life. lf is nil on error, or
// when the lock cannot be taken, which only warns.
func prepareSnapshotVersion(genDir string) (dir string, lf *os.File, err error) {
	dir, err = currentSnapshotDir(genDir)
	if err != nil {
		return "", nil, err
	}
	// Survives when retireFlatSnapshot could not retire it: a live Box may still
	// mount it, or the lock, probe or removal failed.
	if _, err := os.Lstat(flatSnapshotPath(genDir)); err == nil {
		return "", nil, fmt.Errorf("pre-#6072 flat snapshot %s could not be retired (a live Box may still mount it); refusing to write a versioned snapshot beside it (issue #6100)", flatSnapshotPath(genDir))
	}
	// The version lock is a sibling of the version dir, so genDir must exist.
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		return "", nil, fmt.Errorf("mkdir nix-var-snapshot generation dir: %w", err)
	}
	lf, lockErr := LockSnapshotShared(dir)
	if lockErr != nil {
		fmt.Printf("==> bwrap runner: warning: could not acquire snapshot lock %s (%v); a concurrent build cannot detect this snapshot is in use, and a later Run's version sweep or reclaim may delete it under this Box\n", SnapshotLockPath(dir), lockErr)
		lf = nil
	}
	sweepStaleVacuumTemps(filepath.Dir(snapshotDBPath(dir)))
	if _, statErr := os.Stat(snapshotDBPath(dir)); statErr != nil {
		fmt.Printf("==> bwrap runner: snapshotting host nix store DB (VACUUMed) into %s\n", dir)
		if err := VacuumStoreDBInto(dir); err != nil {
			UnlockSnapshot(lf)
			return "", nil, err
		}
		return dir, lf, nil
	}
	fmt.Printf("==> bwrap runner: nix-var snapshot %s already exists; skipping vacuum\n", dir)
	return dir, lf, nil
}

// flatSnapshotPath is the pre-#6072 snapshot root directly under genDir. An
// older launcher's Box mounts genDir itself as its /nix/var lower, so a nix/
// there means db-<V> dirs written beside it would land inside that lower
// (issue #6100).
func flatSnapshotPath(genDir string) string {
	return filepath.Join(genDir, "nix")
}

// retireFlatSnapshot removes a pre-#6072 flat nix/ under genDir once nothing
// can be mounting it: every Box holds genDir's lock shared for life, so a
// non-blocking exclusive flock proves none does. Best effort;
// prepareSnapshotVersion refuses to write beside a survivor. A failed host
// probe with no complete db-<V> keeps it: --no-build's IsReady still counts
// it, and nothing replaces it this run.
// Call it before taking genDir's shared lock, which it would conflict with.
func retireFlatSnapshot(genDir string) {
	flat := flatSnapshotPath(genDir)
	if _, err := os.Lstat(flat); err != nil {
		return
	}
	if _, err := hostStoreDBVersion(); err != nil && newestSnapshotDir(genDir) == "" {
		fmt.Printf("==> bwrap runner: warning: could not read host nix store db version (%v); leaving flat nix-var snapshot %s in place\n", err, flat)
		return
	}
	lockPath := SnapshotLockPath(genDir)
	lf := tryLockIdle(lockPath, "flat nix-var snapshot "+flat)
	if lf == nil {
		return
	}
	defer UnlockSnapshot(lf)
	if err := os.RemoveAll(flat); err != nil {
		fmt.Printf("==> bwrap runner: warning: could not remove flat nix-var snapshot %s: %v\n", flat, err)
		return
	}
	fmt.Printf("==> bwrap runner: removed pre-#6072 flat nix-var snapshot %s; versioned snapshots replace it\n", flat)
}

// artifactRootLink names the i-th mounted artifact's root in a generation's
// roots dir. reRootIfReclaimed probes artifactRootLink(0): registerGenerationRoot
// indexes the non-empty paths from 0, so any registration that rooted
// something wrote artifact-0.
func artifactRootLink(i int) string { return fmt.Sprintf("artifact-%d", i) }
