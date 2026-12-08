package product

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

type WatcherOptions struct {
	Store           *state.Store
	Repository      *productrepo.Repository
	Product         *Service
	Orchestrator    *orchestrator.Orchestrator
	Improve         *improve.Engine
	Events          *events.Bus
	Trust           *sessionmanager.TrustStore
	DefaultProvider string
}
type watchClock interface {
	Now() time.Time
	Sleep(context.Context, time.Duration) error
}
type realWatchClock struct{}

func (realWatchClock) Now() time.Time { return time.Now() }
func (realWatchClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Watcher borrows actual source authorities and owns only its supervisor/polls.
// NewWatcher is inert. Start is explicit; Close must join before dependencies.
type Watcher struct {
	options         WatcherOptions
	clock           watchClock
	mu              sync.Mutex
	started, closed bool
	cancel          context.CancelFunc
	done            chan struct{}
}

func NewWatcher(o WatcherOptions) (*Watcher, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || !o.Repository.UsesStore(o.Store) || o.Product == nil || !o.Product.UsesRepository(o.Repository) || o.Orchestrator == nil || !o.Improve.UsesStore(o.Store) || !o.Improve.UsesEvents(o.Events) {
		return nil, errors.New("Product watcher requires actual same selected repository, Product, Orchestrator, Improve and events")
	}
	home, root := o.Orchestrator.UntrustedTrustTarget()
	if !filepath.IsAbs(home) || !filepath.IsAbs(root) || !o.Trust.UsesHome(home) {
		return nil, errors.New("Product watcher requires actual captured untrusted runner home/root and matching trust owner")
	}
	return &Watcher{options: o, clock: realWatchClock{}, done: make(chan struct{})}, nil
}
func (w *Watcher) Start(parent context.Context) error {
	if parent == nil {
		return errors.New("Product watcher lifetime is required")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.started {
		return errors.New("Product watcher is closed or already started")
	}
	if e := parent.Err(); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(parent)
	w.cancel = cancel
	w.started = true
	polls := newWatchPollTasks(ctx)
	go func() { defer close(w.done); defer polls.Close(context.Background()); w.supervise(ctx, polls) }()
	return nil
}
func (w *Watcher) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		if w.started {
			w.cancel()
		} else {
			close(w.done)
		}
	}
	done := w.done
	w.mu.Unlock()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (w *Watcher) ShutdownComplete() bool {
	if w == nil {
		return true
	}
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}
func (w *Watcher) supervise(ctx context.Context, polls *watchPollTasks) {
	last := map[string]time.Time{}
	for {
		if ctx.Err() != nil {
			return
		}
		stories, e := w.options.Repository.ListWatching(ctx)
		if e != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("story watcher: list_watching failed", "error", e)
			if w.clock.Sleep(ctx, watchScanInterval) != nil {
				return
			}
			continue
		}
		prioritizeWatched(stories, last)
		live := make(map[string]bool, len(stories))
		for _, story := range stories {
			live[story.ID] = true
		}
		for id := range last {
			if !live[id] {
				delete(last, id)
			}
		}
		now := w.clock.Now()
		for _, story := range stories {
			if ctx.Err() != nil {
				return
			}
			previous, seen := last[story.ID]
			if !watchStoryDue(story.WatchCadenceMin, previous, seen, now) {
				continue
			}
			if w.options.DefaultProvider != "" && w.options.DefaultProvider != "claude" {
				slog.Debug("story watcher: reconcile is claude-only by architecture; configured default_provider is not applied", "provider", w.options.DefaultProvider, "story", story.ID)
			}
			if polls.TrySpawn(story.ID, func(work context.Context) {
				if e := w.pollStory(work, story); e != nil && work.Err() == nil {
					slog.Warn("story watcher: poll_story failed", "error", e)
				}
			}) {
				last[story.ID] = now
			}
		}
		if w.clock.Sleep(ctx, watchScanInterval) != nil {
			return
		}
	}
}
func watchStoryDue(cadenceMinutes int64, previous time.Time, seen bool, now time.Time) bool {
	if !seen {
		return true
	}
	if cadenceMinutes < 5 {
		cadenceMinutes = 5
	}
	elapsed := now.Sub(previous)
	if elapsed < 0 {
		return false
	}
	// Source Duration uses u64 seconds; avoid Go's duration multiplication
	// overflow for persisted large cadences. u64 arithmetic follows release Rust.
	return uint64(elapsed/time.Second) >= uint64(cadenceMinutes)*60
}
