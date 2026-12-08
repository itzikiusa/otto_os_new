package usage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/usage/budget"
	"otto/internal/usage/budgetdedup"
	"sync"
	"time"
)

// RuntimeSampler retains one source sampler across ticks. Fixture factories
// wrap raw injected snapshots; production constructs the real native sampler.
type RuntimeSampler interface{ Sample(uint32) Metric }
type RuntimeClock interface {
	Wait(context.Context, uint64) bool
}
type RuntimeOptions struct {
	Engine         *Engine
	Sessions       *sessionsrepo.Repo
	Manager        *sessionmanager.Manager
	Events         *events.Bus
	Budgets        *budget.Service
	Tailer         TailerOptions
	Clock          RuntimeClock
	SamplerFactory func() (RuntimeSampler, error)
	onBudgetTick   func()
}
type Runtime struct {
	engine   *Engine
	options  RuntimeOptions
	ctx      context.Context
	cancel   context.CancelFunc
	unlink   func() bool
	wg       sync.WaitGroup
	stopOnce sync.Once
}
type runtimeOwnership struct {
	mu    sync.Mutex
	child *Runtime
}
type wallRuntimeClock struct{}

func (wallRuntimeClock) Wait(ctx context.Context, seconds uint64) bool {
	for seconds > 0 {
		chunk := min(seconds, uint64(math.MaxInt64/int64(time.Second)))
		timer := time.NewTimer(time.Duration(chunk) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
		seconds -= chunk
	}
	return ctx.Err() == nil
}

// StartRuntime explicitly activates a normal host's source usage supervisors.
// A handler constructor never calls it, and validation-profile activation stays
// the daemon owner's decision. Every worker borrows the same engine/store.
func StartRuntime(parent context.Context, options RuntimeOptions) (*Runtime, error) {
	if options.Engine == nil || options.Sessions == nil || options.Manager == nil || options.Events == nil || options.Budgets == nil {
		return nil, internal("usage runtime requires engine, sessions, manager, event bus and real budget service", nil)
	}
	e := options.Engine
	e.runtime.mu.Lock()
	defer e.runtime.mu.Unlock()
	e.mu.RLock()
	closing := e.closed || e.closing
	e.mu.RUnlock()
	if closing {
		return nil, core.Error{Kind: core.Conflict, Detail: "usage engine closing"}
	}
	if e.runtime.child != nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "usage runtime already started"}
	}
	if options.Clock == nil {
		options.Clock = wallRuntimeClock{}
	}
	if options.SamplerFactory == nil {
		options.SamplerFactory = func() (RuntimeSampler, error) { return NewMetricsSampler() }
	}
	ctx, cancel := context.WithCancel(parent)
	if _, err := e.StartTailer(ctx, options.Sessions, options.Tailer); err != nil {
		cancel()
		return nil, err
	}
	r := &Runtime{engine: e, options: options, ctx: ctx, cancel: cancel}
	r.unlink = context.AfterFunc(e.ctx, cancel)
	// Subscribe synchronously before any producer can publish its first tick.
	recorder, budgets := options.Events.Subscribe(), options.Events.Subscribe()
	r.wg.Add(3)
	e.runtime.child = r
	go func() { defer r.wg.Done(); defer recorder.Close(); r.record(recorder) }()
	go func() { defer r.wg.Done(); defer budgets.Close(); r.budgetLoop(budgets) }()
	go func() { defer r.wg.Done(); r.sample() }()
	return r, nil
}
func (r *Runtime) Close() error { return r.engine.Close() }
func (r *Runtime) stop()        { r.stopOnce.Do(func() { r.cancel(); r.wg.Wait(); r.unlink() }) }
func (e *Engine) closeRuntime() {
	e.runtime.mu.Lock()
	runtime := e.runtime.child
	e.runtime.mu.Unlock()
	if runtime != nil {
		runtime.stop()
	}
}
func (r *Runtime) record(sub *events.Subscription) {
	providers := map[string]string{}
	for {
		event, err := sub.Recv(r.ctx)
		if err != nil {
			var lagged *events.LaggedError
			if errors.As(err, &lagged) {
				continue
			}
			return
		}
		var trail *events.TrailAppended
		switch e := event.(type) {
		case events.TrailAppended:
			trail = &e
		case *events.TrailAppended:
			trail = e
		case events.SessionRemoved:
			delete(providers, e.SessionID)
		case *events.SessionRemoved:
			delete(providers, e.SessionID)
		case events.SessionStatus:
			if e.Status == sessionmodel.Exited {
				delete(providers, e.SessionID)
			}
		case *events.SessionStatus:
			if e.Status == sessionmodel.Exited {
				delete(providers, e.SessionID)
			}
		case events.SessionArchiveChanged:
			delete(providers, e.Session.ID)
		case *events.SessionArchiveChanged:
			delete(providers, e.Session.ID)
		}
		if trail == nil {
			continue
		}
		provider, known := providers[trail.SessionID]
		if !known {
			if session, err := r.options.Manager.Get(r.ctx, trail.SessionID); err == nil {
				provider = session.Provider
				providers[trail.SessionID] = provider
			}
		}
		if r.ctx.Err() != nil {
			return
		}
		if row := TrailToUsage(trail.WorkspaceID, trail.SessionID, provider, trail.Event); row != nil {
			r.engine.Record(*row)
		}
	}
}
func sampleRuntime(s RuntimeSampler, active uint32) (metric Metric, err error) {
	defer func() {
		if panicValue := recover(); panicValue != nil {
			err = fmt.Errorf("metrics sampler join error: %v", panicValue)
		}
	}()
	return s.Sample(active), nil
}
func (r *Runtime) sample() {
	if !r.options.Clock.Wait(r.ctx, 3) {
		return
	}
	sampler, err := r.options.SamplerFactory()
	if err != nil {
		slog.Warn("usage: metrics sampler unavailable", "error", err)
		return
	}
	for {
		if r.ctx.Err() != nil {
			return
		}
		live := r.options.Manager.LiveCount()
		if r.engine.Available() && r.engine.SamplerWanted(live) {
			metric, err := sampleRuntime(sampler, uint32(live))
			if r.ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Warn("usage: metrics sampler join error", "error", err)
			} else {
				if err = r.engine.StoreMetric(r.ctx, metric); err != nil {
					slog.Warn("usage: store metric failed", "error", err)
				}
				if r.ctx.Err() != nil {
					return
				}
				_, _ = r.options.Events.Publish(events.UsageMetricsTick{TS: r.engine.now().UTC().Format("2006-01-02T15:04:05Z")})
			}
		}
		if !r.options.Clock.Wait(r.ctx, r.engine.MetricsInterval()) {
			return
		}
	}
}
func (r *Runtime) budgetLoop(sub *events.Subscription) {
	dedup := budgetdedup.New()
	for {
		event, err := sub.Recv(r.ctx)
		if err != nil {
			var lagged *events.LaggedError
			if errors.As(err, &lagged) {
				continue
			}
			return
		}
		if event.TypeName() != "usage_metrics_tick" {
			continue
		}
		r.checkBudgets(dedup)
		if r.options.onBudgetTick != nil {
			r.options.onBudgetTick()
		}
	}
}
func (r *Runtime) checkBudgets(dedup *budgetdedup.BudgetDedup) {
	cfg := r.options.Budgets.Config(r.ctx)
	if !cfg.Enforce {
		dedup.Clear()
		return
	}
	raw, _ := cfg.CanonicalJSON()
	stamp := budgetdedup.At(r.engine.UsageGeneration(), string(raw), r.engine.now())
	if dedup.UnchangedSinceLastCheck(stamp) {
		return
	}
	status, ok := r.options.Budgets.StatusBackground(r.ctx, cfg)
	if !ok {
		return
	}
	dedup.MarkChecked(stamp)
	for _, row := range status.Rows {
		signal := dedup.Apply(row.Scope, row.Key, row.Exceeded)
		direction := ""
		switch signal {
		case budgetdedup.Exceeded:
			direction = "exceeded"
		case budgetdedup.Recovered:
			direction = "recovered"
		default:
			continue
		}
		event := events.BudgetExceeded{SpendUSD: events.Float64(row.SpentUSD), CapUSD: events.Float64(row.LimitUSD), Direction: direction}
		if row.Scope == "workspace" {
			event.WorkspaceID = row.Key
		}
		if row.Scope == "provider" {
			event.Provider = row.Key
		}
		_, _ = r.options.Events.Publish(event)
		slog.Info("budget crossing — BudgetExceeded emitted", "scope", row.Scope, "key", row.Key, "spent", row.SpentUSD, "cap", row.LimitUSD, "direction", direction)
	}
}
