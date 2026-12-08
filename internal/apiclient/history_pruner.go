package apiclient

import (
	"context"
	"sync"
	"time"
)

// The source launches retention off the response path at most once per30s per
// workspace. One owned worker coalesces pending work instead of spawning an
// unjoined goroutine on each send. No retention limit is invented here.
type historyPruner struct {
	ctx     context.Context
	repo    *Repository
	mu      sync.Mutex
	pending map[string]bool
	last    map[string]time.Time
	wake    chan struct{}
	done    chan struct{}
}

func (e *Executor) scheduleHistoryPruneAt(wid string, now time.Time) {
	e.admission.Lock()
	if e.closing || e.lifetime.Err() != nil {
		e.admission.Unlock()
		return
	}
	p := e.pruner
	if p == nil {
		p = &historyPruner{ctx: e.lifetime, repo: e.repo, pending: map[string]bool{}, last: map[string]time.Time{}, wake: make(chan struct{}, 1), done: make(chan struct{})}
		e.pruner = p
		go p.run()
	}
	e.admission.Unlock()
	p.mu.Lock()
	if previous, present := p.last[wid]; present && now.Sub(previous) < 30*time.Second {
		p.mu.Unlock()
		return
	}
	p.last[wid] = now
	p.pending[wid] = true
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *historyPruner) run() {
	defer close(p.done)
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-p.wake:
		}
		for {
			if p.ctx.Err() != nil {
				return
			}
			p.mu.Lock()
			wid := ""
			for next := range p.pending {
				wid = next
				delete(p.pending, next)
				break
			}
			p.mu.Unlock()
			if wid == "" {
				break
			}
			p.repo.pruneConfiguredHistory(p.ctx, wid)
		}
	}
}
