package history

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/events"
	"otto/internal/transcript"
	"sync"
	"sync/atomic"
)

type RootConfig struct {
	Env           transcript.RootsEnv
	Home, DataDir string
}

func (c RootConfig) Discover() transcript.TranscriptRoots { return c.Env.Discover(c.Home, c.DataDir) }

var scanning atomic.Bool

type Indexer struct {
	ctx    context.Context
	cancel context.CancelFunc
	repo   *IndexRepo
	bus    *events.Bus
	roots  RootConfig
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
	once   sync.Once
}

func NewIndexer(parent context.Context, repo *IndexRepo, bus *events.Bus, roots RootConfig) (*Indexer, error) {
	if parent == nil || repo == nil || repo.store == nil || bus == nil || roots.DataDir == "" {
		return nil, errors.New("history indexer: actual shutdown context, store, event bus and data directory required")
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Indexer{ctx: ctx, cancel: cancel, repo: repo, bus: bus, roots: roots}
	go func() { <-ctx.Done(); s.Close() }()
	return s, nil
}
func (s *Indexer) Spawn(workspace *string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !scanning.CompareAndSwap(false, true) {
		return false
	}
	var wid *string
	if workspace != nil {
		value := *workspace
		wid = &value
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer scanning.Store(false)
		defer func() {
			if v := recover(); v != nil {
				slog.Warn("history index scan panicked", "panic", v)
			}
		}()
		if _, e := Scan(s.ctx, s.repo, s.bus, s.roots.Discover(), wid); e != nil && !errors.Is(e, context.Canceled) {
			slog.Warn("history index scan failed", "error", e)
		}
	}()
	return true
}
func (s *Indexer) Close() {
	s.once.Do(func() { s.mu.Lock(); s.closed = true; s.cancel(); s.mu.Unlock(); s.wg.Wait() })
}
