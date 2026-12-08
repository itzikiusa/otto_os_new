package vaultdocs

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// A single writer coalesces signals, snapshots after draining them, and
// acknowledges every flush only after the corresponding durable write settles.
type runPersister struct {
	mu               sync.Mutex
	pending, closing bool
	acks             []chan struct{}
	wake, done       chan struct{}
	repo             *Repository
	snapshot         func() *Run
	logger           *slog.Logger
}

func newRunPersister(repo *Repository, snapshot func() *Run, logger *slog.Logger) *runPersister {
	p := &runPersister{repo: repo, snapshot: snapshot, logger: logger, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go p.loop()
	return p
}
func (p *runPersister) signal(ack chan struct{}) bool {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return false
	}
	p.pending = true
	if ack != nil {
		p.acks = append(p.acks, ack)
	}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return true
}
func (p *runPersister) loop() {
	defer close(p.done)
	for range p.wake {
		p.mu.Lock()
		pending, acks, closing := p.pending, p.acks, p.closing
		p.pending = false
		p.acks = nil
		p.mu.Unlock()
		if pending {
			if run := p.snapshot(); run != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				e := p.repo.Upsert(ctx, RunToRow(*run))
				cancel()
				if e != nil {
					p.logger.Warn("vault_docs: persist run", "run", run.ID, "error", e)
				}
			}
		}
		for _, ack := range acks {
			close(ack)
		}
		if closing {
			return
		}
	}
}
func (p *runPersister) close() {
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	<-p.done
}
