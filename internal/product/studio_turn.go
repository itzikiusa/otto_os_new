package product

import (
	"context"
	"fmt"
	"sync"
	"unicode"

	"otto/internal/core"
)

type studioKey struct{ kind, workspace, conversation string }
type studioRunning struct {
	id               string
	cancel, finished chan struct{}
	cancelOnce       sync.Once
}

var studioRegistry = struct {
	sync.Mutex
	active map[studioKey]*studioRunning
}{active: make(map[studioKey]*studioRunning)}

type studioTurn struct {
	once    sync.Once
	key     studioKey
	running *studioRunning
}

func claimStudioTurn(kind, workspace, conversation string, id *string) (*studioTurn, error) {
	actual := core.NewID()
	if id != nil {
		actual = *id
		if actual == "" || len(actual) > 128 {
			return nil, invalidTurnID()
		}
		for _, r := range actual {
			if unicode.IsControl(r) {
				return nil, invalidTurnID()
			}
		}
	}
	key := studioKey{kind, workspace, conversation}
	studioRegistry.Lock()
	defer studioRegistry.Unlock()
	if studioRegistry.active[key] != nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "a turn is already running in this conversation"}
	}
	running := &studioRunning{id: actual, cancel: make(chan struct{}), finished: make(chan struct{})}
	studioRegistry.active[key] = running
	return &studioTurn{key: key, running: running}, nil
}
func invalidTurnID() error {
	return core.Error{Kind: core.Invalid, Detail: "turn_id must contain 1–128 bytes without control characters"}
}
func (t *studioTurn) Cancelled() <-chan struct{} { return t.running.cancel }
func (t *studioTurn) CheckRunning() error {
	select {
	case <-t.running.cancel:
		return core.Error{Kind: core.Conflict, Detail: "product turn stopped"}
	default:
		return nil
	}
}
func (t *studioTurn) Close() {
	if t != nil {
		t.once.Do(func() {
			studioRegistry.Lock()
			defer studioRegistry.Unlock()
			if studioRegistry.active[t.key] == t.running {
				delete(studioRegistry.active, t.key)
			}
			close(t.running.finished)
		})
	}
}
func stopStudioTurn(ctx context.Context, kind, workspace, conversation, id string) (bool, error) {
	studioRegistry.Lock()
	r := studioRegistry.active[studioKey{kind, workspace, conversation}]
	if r != nil && r.id != id {
		r = nil
	}
	studioRegistry.Unlock()
	if r == nil {
		return false, nil
	}
	r.cancelOnce.Do(func() { close(r.cancel) })
	select {
	case <-r.finished:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// studioTasks owns accepted work independently of the HTTP response lifetime.
// The actual Runtime must Close this owner before releasing its borrowed host.
// Work receives this owner's cancellation; a disconnected caller only stops
// waiting. Close fences admission and retains all workers until they join.
type studioTasks struct {
	mu      sync.Mutex
	closed  bool
	active  int
	changed chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
}

func newStudioTasks() *studioTasks {
	ctx, cancel := context.WithCancel(context.Background())
	return &studioTasks{changed: make(chan struct{}), ctx: ctx, cancel: cancel}
}
func (o *studioTasks) notify()                         { close(o.changed); o.changed = make(chan struct{}) }
func (o *studioTasks) Close(ctx context.Context) error { return o.closeWithCancel(ctx, true) }
func (o *studioTasks) closeWithCancel(ctx context.Context, cancelWork bool) error {
	o.mu.Lock()
	o.closed = true
	if cancelWork {
		o.cancel()
	}
	for o.active > 0 {
		changed := o.changed
		o.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
		o.mu.Lock()
	}
	o.cancel()
	o.mu.Unlock()
	return nil
}

type studioResult[T any] struct {
	value T
	err   error
}

// startStudio reserves accepted ownership before returning. Detached callers
// may ignore its buffered result, while Close still cancels and joins the job.
func startStudio[T any](o *studioTasks, work func(context.Context) (T, error)) (<-chan studioResult[T], error) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, core.Error{Kind: core.Conflict, Detail: "product service is closing"}
	}
	o.active++
	o.mu.Unlock()
	done := make(chan studioResult[T], 1)
	go func() {
		result := studioResult[T]{}
		defer func() {
			if p := recover(); p != nil {
				result.err = core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("product turn task failed: %v", p)}
			}
			o.mu.Lock()
			o.active--
			o.notify()
			o.mu.Unlock()
			done <- result
		}()
		result.value, result.err = work(o.ctx)
	}()
	return done, nil
}
func completeStudio[T any](ctx context.Context, o *studioTasks, work func(context.Context) (T, error)) (T, error) {
	var zero T
	done, e := startStudio(o, work)
	if e != nil {
		return zero, e
	}
	select {
	case result := <-done:
		return result.value, result.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
