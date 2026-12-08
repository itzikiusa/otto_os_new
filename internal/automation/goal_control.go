package automation

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
	"sync"
	"sync/atomic"
	"time"
)

const goalHardCap = 4 * time.Hour
const goalCleanupGrace = 10 * time.Second
const goalFlagSafety = 10 * time.Second

type GoalControl struct {
	Cancel, Paused, Interrupted atomic.Bool
	// Set before this generation is published; descendants retain this exact
	// generation even after the registry/outer controller has moved on.
	retirement *goalGeneration
}

func NewGoalControl() *GoalControl { return &GoalControl{} }
func (h *GoalControl) stopped() bool {
	return h.Interrupted.Load() || h.Cancel.Load() || h.Paused.Load()
}

type goalOperation struct {
	token chan struct{}
	refs  int
}

// GoalRegistry belongs to the selected daemon lifetime. One registry is shared
// by its API and controller; constructors activate neither work nor polling.
type GoalRegistry struct {
	mu         sync.Mutex
	handles    map[string]*GoalControl
	operations map[string]*goalOperation
	bell       chan struct{}
}

func NewGoalRegistry() *GoalRegistry {
	return &GoalRegistry{handles: map[string]*GoalControl{}, operations: map[string]*goalOperation{}, bell: make(chan struct{})}
}
func (r *GoalRegistry) Ring()       { r.mu.Lock(); r.ringLocked(); r.mu.Unlock() }
func (r *GoalRegistry) ringLocked() { close(r.bell); r.bell = make(chan struct{}) }
func (r *GoalRegistry) UntilFlag(ctx context.Context, raised func() bool) error {
	return r.untilFlagEvery(ctx, raised, goalFlagSafety)
}
func (r *GoalRegistry) untilFlagEvery(ctx context.Context, raised func() bool, safety time.Duration) error {
	for {
		// Subscribe before observing the predicate, as source Notify::enable does.
		r.mu.Lock()
		bell := r.bell
		r.mu.Unlock()
		if raised() {
			return nil
		}
		timer := time.NewTimer(safety)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-bell:
			timer.Stop()
		case <-timer.C:
		}
	}
}
func (r *GoalRegistry) current(id string) *GoalControl {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.handles[id]
}
func (r *GoalRegistry) isCurrent(id string, h *GoalControl) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.handles[id] == h
}
func (r *GoalRegistry) replace(id string, h *GoalControl) *GoalControl {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.handles[id]
	r.handles[id] = h
	if old != nil {
		old.Cancel.Store(true)
		old.Interrupted.Store(true)
		r.ringLocked()
	}
	return old
}
func (r *GoalRegistry) deregister(id string, h *GoalControl) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.handles[id] != h {
		return false
	}
	delete(r.handles, id)
	return true
}
func (r *GoalRegistry) RequireIdle(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.handles[id]; ok {
		return core.Error{Kind: core.Conflict, Detail: "loop work is still active or stopping; retry when it settles"}
	}
	return nil
}

// Operation serializes approval/retry/resume decisions, with reference-counted
// entries so historical loop IDs do not accumulate permanent mutex objects.
func (r *GoalRegistry) Operation(ctx context.Context, id string) (func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	r.mu.Lock()
	op := r.operations[id]
	if op == nil {
		op = &goalOperation{token: make(chan struct{}, 1)}
		op.token <- struct{}{}
		r.operations[id] = op
	}
	op.refs++
	r.mu.Unlock()
	drop := func() {
		r.mu.Lock()
		op.refs--
		if op.refs == 0 {
			delete(r.operations, id)
		}
		r.mu.Unlock()
	}
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-op.token:
	}
	var once sync.Once
	return func() { once.Do(func() { op.token <- struct{}{}; drop() }) }, nil
}
func remainingGoalRuntime(loop GoalLoop, now chronotime.Time) time.Duration {
	spent := loop.ElapsedSecsAt(now)
	if spent >= loop.Limits.MaxRuntimeSecs {
		return 0
	}
	seconds := min(loop.Limits.MaxRuntimeSecs-spent, uint64(goalHardCap/time.Second))
	return time.Duration(seconds) * time.Second
}
func admitGoalStart(status GoalLoopStatus, remaining time.Duration) bool {
	return !status.IsTerminal() && remaining > 0
}
