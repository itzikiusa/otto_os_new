package apiclient

import (
	"context"
	"errors"
	"otto/internal/core"
	"sync"
	"sync/atomic"
	"time"
)

type liveAutomation struct {
	cancel     context.CancelFunc
	userCancel atomic.Bool
	done       chan struct{}
}

// AutomationEngine borrows the one actual HTTP/script Executor. It owns only
// admitted durable jobs; Close must finish before Executor/scripts/state close.
type AutomationEngine struct {
	executor  *Executor
	lifetime  context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closing   bool
	live      map[string]*liveAutomation
	workers   sync.WaitGroup
	closeOnce sync.Once
}

func NewAutomationEngine(parent context.Context, executor *Executor) (*AutomationEngine, error) {
	if parent == nil || executor == nil || executor.repo == nil {
		return nil, errors.New("API automation requires context and actual shared executor")
	}
	ctx, cancel := context.WithCancel(parent)
	return &AutomationEngine{executor: executor, lifetime: ctx, cancel: cancel, live: map[string]*liveAutomation{}}, nil
}

// UsesExecutor proves immutable borrowed ownership without exposing pools,
// script configuration, authorization or lifecycle controls to a caller.
func (engine *AutomationEngine) UsesExecutor(executor *Executor) bool {
	return engine != nil && engine.executor == executor
}

func (engine *AutomationEngine) Close() error {
	if engine == nil {
		return nil
	}
	engine.closeOnce.Do(func() {
		engine.mu.Lock()
		engine.closing = true
		engine.cancel()
		engine.mu.Unlock()
		engine.workers.Wait()
	})
	return nil
}

func (engine *AutomationEngine) Cancel(ctx context.Context, wid, id string) (AutomationRun, error) {
	run, err := engine.executor.repo.GetRun(ctx, wid, id, nil)
	if err != nil {
		return run, err
	}
	engine.mu.Lock()
	if live := engine.live[id]; live != nil {
		live.userCancel.Store(true)
		live.cancel()
	}
	engine.mu.Unlock()
	return run, nil // Source returns the row read before signalling cancellation.
}

// Wait observes the owning job's closed progress lifetime, not repeated full
// report polling. The one-second source fallback is only for failed finalize.
func (engine *AutomationEngine) Wait(ctx context.Context, wid, id string) (AutomationRun, error) {
	if _, err := engine.executor.repo.GetRun(ctx, wid, id, nil); err != nil {
		return AutomationRun{}, err
	}
	engine.mu.Lock()
	live := engine.live[id]
	engine.mu.Unlock()
	if live != nil {
		select {
		case <-ctx.Done():
			return AutomationRun{}, ctx.Err()
		case <-live.done:
		}
	}
	for {
		run, err := engine.executor.repo.GetRun(ctx, wid, id, nil)
		if err != nil || run.Status != "running" {
			return run, err
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return AutomationRun{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func (engine *AutomationEngine) Run(ctx context.Context, wid, id string, actor Actor, options StartApiAutomationRunReq) (RunResult, error) {
	run, err := engine.Start(ctx, wid, id, actor, options)
	if err != nil {
		return RunResult{}, err
	}
	result, err := engine.Wait(ctx, wid, run.ID)
	return result.Report, err
}

var ErrAutomationClosed = core.Error{Kind: core.Upstream, Detail: "API automation engine is closed"}
