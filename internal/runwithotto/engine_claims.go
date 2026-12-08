package runwithotto

import (
	"context"
	"sync"
	"time"
)

// Engine owns the source per-run inflight registry and cancellation tokens.
// The full runtime performs the stages; this primitive does not manufacture a
// stage result. Retiring a claim removes its token so a later drive is fresh.
type Engine struct {
	mu       sync.Mutex
	parent   context.Context
	inflight map[string]*engineClaim
	owned    map[string]struct{}
}
type engineClaim struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func NewEngine(parent context.Context) *Engine {
	if parent == nil {
		parent = context.Background()
	}
	return &Engine{parent: parent, inflight: map[string]*engineClaim{}, owned: map[string]struct{}{}}
}
func (e *Engine) claim(id string) (context.Context, func(), bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.inflight[id]; ok || e.parent.Err() != nil {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(e.parent)
	entry := &engineClaim{ctx: ctx, cancel: cancel}
	e.inflight[id] = entry
	// Retiring a cancellation token does not retire recorded child ownership.
	// The Runtime rereads these exact admitted runs during joined shutdown.
	e.owned[id] = struct{}{}
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			e.mu.Lock()
			if e.inflight[id] == entry {
				delete(e.inflight, id)
			}
			e.mu.Unlock()
			cancel()
		})
	}, true
}
func (e *Engine) Cancel(id string) {
	e.mu.Lock()
	entry := e.inflight[id]
	e.mu.Unlock()
	if entry != nil {
		entry.cancel()
	}
}
func (e *Engine) IsInflight(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.inflight[id]
	return ok
}
func (e *Engine) WaitIdle(ctx context.Context, id string, budget time.Duration) bool {
	deadline := time.Now().Add(budget)
	for e.IsInflight(id) {
		if !time.Now().Before(deadline) {
			return false
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	return true
}

func (e *Engine) ids() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := make([]string, 0, len(e.owned))
	for id := range e.owned {
		ids = append(ids, id)
	}
	return ids
}

func (e *Engine) releaseOwned() { e.mu.Lock(); defer e.mu.Unlock(); clear(e.owned) }

func (e *Engine) retireOwnedIfIdle(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, active := e.inflight[id]; !active {
		delete(e.owned, id)
	}
}
