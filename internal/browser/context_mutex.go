package browser

import (
	"context"
	"sync"
)

// contextMutex is the slot's async-mutex equivalent: waiting callers may leave
// without starting work or allocating a waiter goroutine behind a cold start.
// Lock/Unlock retain ordinary mutex semantics for short ownership operations.
type contextMutex struct {
	once  sync.Once
	token chan struct{}
}

func (m *contextMutex) init()   { m.once.Do(func() { m.token = make(chan struct{}, 1) }) }
func (m *contextMutex) Lock()   { m.init(); m.token <- struct{}{} }
func (m *contextMutex) Unlock() { <-m.token }
func (m *contextMutex) lockContext(ctx context.Context) error {
	m.init()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case m.token <- struct{}{}:
		if ctx.Err() != nil {
			m.Unlock()
			return context.Cause(ctx)
		}
		return nil
	}
}
