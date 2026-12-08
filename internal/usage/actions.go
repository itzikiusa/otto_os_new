package usage

import (
	"context"
	"sync"
)

// actionOwnership covers only the two explicit external usage tool actions.
// Admission closes before Wait; Add cannot race with the final shutdown Wait.
type actionOwnership struct {
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
}

func (e *Engine) beginAction(request context.Context) (context.Context, func(), error) {
	e.actions.mu.Lock()
	if e.actions.closed {
		e.actions.mu.Unlock()
		return nil, nil, context.Canceled
	}
	if err := request.Err(); err != nil {
		e.actions.mu.Unlock()
		return nil, nil, err
	}
	if e.ctx != nil && e.ctx.Err() != nil {
		e.actions.mu.Unlock()
		return nil, nil, e.ctx.Err()
	}
	e.actions.active.Add(1)
	e.actions.mu.Unlock()
	ctx, cancel := context.WithCancel(request)
	var stop func() bool
	var callback chan struct{}
	if e.ctx != nil {
		callback = make(chan struct{})
		stop = context.AfterFunc(e.ctx, func() { defer close(callback); cancel() })
	}
	var once sync.Once
	finish := func() {
		once.Do(func() {
			if stop != nil && !stop() {
				<-callback
			}
			cancel()
			e.actions.active.Done()
		})
	}
	return ctx, finish, nil
}

func (o *actionOwnership) closeAdmission() {
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
}
func (o *actionOwnership) wait() { o.active.Wait() }
