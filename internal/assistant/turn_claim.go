package assistant

import (
	"context"
	"otto/internal/core"
	"sync"
	"time"
)

type turnControl struct {
	id        string
	ctx       context.Context
	cancel    context.CancelFunc
	finished  chan struct{}
	stopError string
	mu        sync.Mutex
}
type TurnClaim struct {
	thread  string
	control *turnControl
	once    sync.Once
}

var turns = struct {
	sync.Mutex
	active map[string]*turnControl
}{active: map[string]*turnControl{}}

func ClaimTurn(thread string) *TurnClaim {
	turns.Lock()
	defer turns.Unlock()
	if turns.active[thread] != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &turnControl{id: core.NewID(), ctx: ctx, cancel: cancel, finished: make(chan struct{})}
	turns.active[thread] = c
	return &TurnClaim{thread: thread, control: c}
}
func (c *TurnClaim) ID() string               { return c.control.id }
func (c *TurnClaim) Context() context.Context { return c.control.ctx }
func (c *TurnClaim) Release() {
	c.once.Do(func() {
		turns.Lock()
		if turns.active[c.thread] == c.control {
			delete(turns.active, c.thread)
		}
		turns.Unlock()
		close(c.control.finished)
	})
}
func IsInFlight(thread string) bool {
	turns.Lock()
	defer turns.Unlock()
	return turns.active[thread] != nil
}
func ExecutionID(thread string) *string {
	turns.Lock()
	defer turns.Unlock()
	if c := turns.active[thread]; c != nil {
		return stringPointer(c.id)
	}
	return nil
}
func StopExecution(ctx context.Context, thread, id string) error {
	turns.Lock()
	c := turns.active[thread]
	if c == nil || c.id != id {
		turns.Unlock()
		return nil
	}
	turns.Unlock()
	c.cancel()
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	select {
	case <-c.finished:
	case <-timer.C:
		return core.Error{Kind: core.Conflict, Detail: "the execution is still stopping; retry shortly"}
	case <-ctx.Done():
		return ctx.Err()
	}
	c.mu.Lock()
	e := c.stopError
	c.mu.Unlock()
	if e != "" {
		return core.Error{Kind: core.Internal, Detail: e}
	}
	return nil
}
func (c *TurnClaim) setStopError(e error) {
	if e != nil {
		c.control.mu.Lock()
		c.control.stopError = e.Error()
		c.control.mu.Unlock()
	}
}
