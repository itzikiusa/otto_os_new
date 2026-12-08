package daemon

import (
	"context"
	"errors"

	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/orchestrator"
	"otto/internal/product"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// productWatcherRuntime is an explicit background borrower. Root starts it
// after readiness and must join it before Product/Improve/Orchestrator/Store.
// Constructors neither scan stories nor touch a provider/profile.
type productWatcherRuntime struct {
	product *productRuntime
	watcher *product.Watcher
}

func composeProductWatcher(owner *productRuntime, store *state.Store, bus *events.Bus, orch *orchestrator.Orchestrator, engine *improve.Engine, trust *sessionmanager.TrustStore, defaultProvider string) (*productWatcherRuntime, error) {
	if owner == nil || owner.ctx == nil || owner.repo == nil || owner.service == nil || owner.launcher == nil || owner.leaf == nil || !owner.repo.UsesStore(store) || !owner.launcher.UsesImprovement(engine) || !owner.leaf.UsesImprovement(engine) {
		return nil, errors.New("Product watcher requires actual selected Product HTTP/runtime and its captured Improve owner")
	}
	watcher, e := product.NewWatcher(product.WatcherOptions{Store: store, Repository: owner.repo, Product: owner.service, Orchestrator: orch, Improve: engine, Events: bus, Trust: trust, DefaultProvider: defaultProvider})
	if e != nil {
		return nil, e
	}
	return &productWatcherRuntime{owner, watcher}, nil
}
func (r *productWatcherRuntime) Start() error {
	if r == nil || r.product == nil || r.watcher == nil {
		return errors.New("Product watcher owner is unavailable")
	}
	r.product.mu.Lock()
	closed := r.product.closed || r.product.ctx.Err() != nil
	r.product.mu.Unlock()
	if closed {
		return errors.New("Product owner is closed")
	}
	return r.watcher.Start(r.product.ctx)
}
func (r *productWatcherRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	return r.watcher.Close(ctx)
}
func (r *productWatcherRuntime) ShutdownComplete() bool {
	return r == nil || r.watcher.ShutdownComplete()
}
