package daemon

import (
	"context"
	"sync"
	"sync/atomic"
)

// revisionFeed is the newest non-empty revision any resolution returned, moved
// or not (state.tip only follows a move), plus a signal for when the first
// arrives so the late-merge sweeper waits instead of polling.
type revisionFeed struct {
	latest atomic.Value // string; unset until the first set
	first  chan struct{}
	once   sync.Once
}

func newRevisionFeed() *revisionFeed {
	return &revisionFeed{first: make(chan struct{})}
}

func (f *revisionFeed) set(rev string) {
	f.latest.Store(rev)
	f.once.Do(func() { close(f.first) })
}

func (f *revisionFeed) load() string {
	rev, _ := f.latest.Load().(string)
	return rev
}

// firstSeen is closed once a revision has been set.
func (f *revisionFeed) firstSeen() <-chan struct{} { return f.first }

// startLateMergeSweeper runs the late-merge sweep beside the pool, not in it,
// and returns a channel closed once it has stopped. The first sweep runs as
// soon as the tip resolves: the verb's persistent stamp refuses a sweep inside
// the interval, so a frequently restarting daemon still sweeps. poolCtx only
// schedules sweeps; one in flight outlives a pool halt but not a handoff.
func (p *pool) startLateMergeSweeper(poolCtx, callerCtx context.Context) <-chan struct{} {
	done := make(chan struct{})
	interval := p.cfg.LateMergeSweepInterval
	if interval <= 0 {
		close(done)
		return done
	}
	sweepCtx, cancel := context.WithCancel(callerCtx)
	go func() {
		select {
		case <-p.cfg.Abort:
			cancel()
		case <-p.abandon:
			cancel()
		case <-sweepCtx.Done():
		}
	}()
	go func() {
		defer close(done)
		defer cancel()
		select {
		case <-p.rev.firstSeen():
		case <-poolCtx.Done():
			return
		}
		// sweepCtx too: abort or a handoff cancels it before poolCtx, and a
		// sweep on a dead context can only fail.
		for poolCtx.Err() == nil && sweepCtx.Err() == nil {
			revision := p.rev.load()
			if err := p.r.SweepLateMerges(sweepCtx, revision); err != nil && sweepCtx.Err() == nil {
				p.em.warnf("daemon: late-merge sweep failed: %v\n", err)
			}
			p.clk.Sleep(poolCtx, interval)
		}
	}()
	return done
}
