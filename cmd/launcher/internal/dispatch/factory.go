package dispatch

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"sync"

	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/retry"
	"spindrift.dev/launcher/internal/runner"
)

// Clock is the injectable time seam, owned by the retry leaf (issue #2154).
type Clock = retry.Clock

// RealClock returns a Clock backed by the real time.Now and time.Sleep.
func RealClock() Clock { return retry.RealClock() }

// Factory is constructed once per top-level dispatch entry point (run, the
// selective `dispatch <nums>` path, or recover) and holds what every issue in
// that invocation shares, including the driver-cache root.
type Factory struct {
	cfg Config
	pwd string
	// boxNamespace is BoxNamespace(pwd), resolved once so every Box name this
	// Factory and its Dispatches derive agrees for the process lifetime.
	boxNamespace string
	runner       runner.Runner
	driver       driver.Driver
	clock        Clock
	cache        *cache

	// genMu guards agentGeneration: a store-closure staleness hot-swap (issue
	// #2682) can land concurrently with New() and an in-flight Run().
	genMu           sync.RWMutex
	agentGeneration *runner.AgentGeneration

	// killMu guards killLatches, the per-claim kill latches (issue #3521). A
	// reap by container name cannot match a Box whose container does not exist
	// yet — the New-to-runner.Run window, and the transient-backoff hold — so
	// Kill closes a latch the Dispatch checks before launching and waits on
	// during backoff. New re-arms it, so the latch tracks the current claim.
	killMu      sync.Mutex
	killLatches map[string]chan struct{}
}

// NewFactory constructs a Factory and its driver-cache root. An empty
// DriverSessionCacheDir means there is no in-box target to mount a cache over,
// so the Factory skips creating one. A creation failure also degrades to a nil
// cache (fix boxes cold-start) rather than failing construction; the returned
// error is diagnostic only and the Factory is still usable.
func NewFactory(cfg Config, pwd string, r runner.Runner, drv driver.Driver, clock Clock) (*Factory, error) {
	if cfg.DriverSessionCacheDir == "" {
		return &Factory{cfg: cfg, pwd: pwd, boxNamespace: BoxNamespace(pwd), runner: r, driver: drv, clock: clock, cache: nil}, nil
	}
	remove := os.RemoveAll
	if r != nil {
		remove = r.RemoveHostTree
	}
	c, err := newCache(remove)
	return &Factory{cfg: cfg, pwd: pwd, boxNamespace: BoxNamespace(pwd), runner: r, driver: drv, clock: clock, cache: c}, err
}

// New constructs a Dispatch for one issue, claiming its per-issue driver-cache
// directory up front and minting its per-run nonce (issue #1937).
func (f *Factory) New(number, title string) *Dispatch {
	return f.newDispatch(issueSubject(number, title))
}

// NewClaimed is New for an issue the caller already holds a Claim on: the
// Dispatch adopts the Claim's Record ID and claim time and releases it on Close.
func (f *Factory) NewClaimed(c *Claim, title string) *Dispatch {
	d := f.New(c.number, title)
	d.claimTime, d.recordID = c.claimTime, c.recordID
	d.releaseClaim = c.Release
	return d
}

// newDispatch derives the Dispatch's log/lock/cache key from subj rather than
// taking one from the caller, so the two can never drift apart (issue #3954).
func (f *Factory) newDispatch(subj subject) *Dispatch {
	key := subj.key.String()
	cfg := f.cfg
	if cfg.IssueTextFor != nil {
		cfg.IssueTextFor = memoize(cfg.IssueTextFor)
	}
	if cfg.PRReviewTextFor != nil {
		cfg.PRReviewTextFor = memoize(cfg.PRReviewTextFor)
	}
	return &Dispatch{
		number:          key,
		pwd:             f.pwd,
		boxNamespace:    f.boxNamespace,
		runner:          f.runner,
		driver:          f.driver,
		clock:           f.clock,
		cfg:             cfg,
		cacheDir:        f.cache.dirFor(key),
		cache:           f.cache,
		nonce:           newNonce(),
		agentGeneration: f.AgentGeneration(),
		killed:          f.armKillLatch(key),
		subject:         subj,
	}
}

// NewChore constructs a Dispatch for one one-shot butler run, keyed by
// dispatchkey.LedgerChore(kind, c.Name) rather than a tracker issue number
// (ADR 0056).
func (f *Factory) NewChore(c Chore) *Dispatch {
	d := f.newDispatch(choreSubject(f.cfg.ledgerKind(), c))
	if !c.ClaimTime.IsZero() {
		d.claimTime = c.ClaimTime
		d.mintRecordID()
	}
	return d
}

// newNonce mints an unpredictable per-run nonce (issue #1937) that lets the
// host tell a control-signal line produced by this run's own Box from one an
// untrusted issue or comment author echoed into the log. crypto/rand.Read
// fails only when the OS entropy source is broken, so this panics rather than
// threading an error.
func newNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("dispatch: crypto/rand.Read failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Cleanup removes the whole driver-cache root. Whichever entry point
// constructed the Factory calls it once, on exit.
func (f *Factory) Cleanup() {
	f.cache.cleanup()
}

// SetAgentGeneration overrides the agent-closure generation every Box launched
// afterward binds (issue #2682, the store-closure staleness hot-swap). A nil
// gen restores the runner adapter's own startup-baked default. A runner that
// holds a lifetime lock on its generation is moved onto gen too.
func (f *Factory) SetAgentGeneration(gen *runner.AgentGeneration) {
	f.genMu.Lock()
	defer f.genMu.Unlock()
	f.agentGeneration = gen
	// Under genMu so two swaps cannot leave the hold on a different generation
	// than the stored one; it may wait out a reclaim's brief exclusive lock,
	// stalling New meanwhile.
	if h, ok := f.runner.(runner.GenerationHolder); ok {
		h.HoldAgentGeneration(gen)
	}
}

// AgentGeneration returns the agent-closure generation this Factory carries,
// nil meaning the runner adapter's own default. New() snapshots it into each
// Dispatch, so a swap never affects a Dispatch already in flight.
func (f *Factory) AgentGeneration() *runner.AgentGeneration {
	f.genMu.RLock()
	defer f.genMu.RUnlock()
	return f.agentGeneration
}
