package dbviewer

import (
	"context"
	"otto/internal/core"
	"sync"
	"time"

	"otto/internal/dbdrivers/model"
)

type connectionLifecycle struct {
	token   *model.Lifecycle
	closing chan struct{}
}
type connectionLifecycles struct {
	mu           sync.Mutex
	entries      map[string]*connectionLifecycle
	phaseTimeout time.Duration
	closed       bool
}

func newConnectionLifecycles(phaseTimeout time.Duration) *connectionLifecycles {
	return &connectionLifecycles{entries: map[string]*connectionLifecycle{}, phaseTimeout: phaseTimeout}
}
func (l *connectionLifecycles) entryLocked(id string) *connectionLifecycle {
	v := l.entries[id]
	if v == nil {
		v = &connectionLifecycle{token: model.NewLifecycle()}
		l.entries[id] = v
	}
	return v
}
func (l *connectionLifecycles) admit(id string) (*model.Lifecycle, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, core.Error{Kind: core.Conflict, Detail: "database service is closed"}
	}
	v := l.entryLocked(id)
	return v.token, v.token.Check()
}

// Every callback captures resources from the retired generation while the
// admission lock is held. Callbacks must never resolve resources by cache key
// later: a replacement may own that same key by then.
type closeBundle struct {
	cancel, close []func(context.Context)
	release       []func()
}

func (l *connectionLifecycles) close(ctx context.Context, id string, capture func() closeBundle) error {
	return l.closePrepared(ctx, id, func() func() closeBundle { return capture })
}
func (l *connectionLifecycles) closePrepared(ctx context.Context, id string, prepare func() func() closeBundle) error {
	l.mu.Lock()
	entry := l.entryLocked(id)
	done := entry.closing
	if done == nil {
		token := entry.token
		capture := prepare()
		token.Retire()
		done = make(chan struct{})
		entry.closing = done
		bundle := capture()
		// Ownership transition and launch are synchronous. A canceled observer can
		// stop waiting but cannot prevent cleanup or strand a retired token.
		go func() {
			defer func() {
				l.mu.Lock()
				if v := l.entries[id]; v != nil && v.token == token {
					l.entries[id] = &connectionLifecycle{token: model.NewLifecycle()}
				}
				close(done)
				l.mu.Unlock()
			}()
			defer func() {
				for _, release := range bundle.release {
					release()
				}
			}()
			runClosePhase(l.phaseTimeout, bundle.cancel)
			runClosePhase(l.phaseTimeout, bundle.close)
		}()
	}
	l.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}
func (l *connectionLifecycles) wait(ctx context.Context, id string) error {
	l.mu.Lock()
	v := l.entries[id]
	var done chan struct{}
	if v != nil {
		done = v.closing
	}
	l.mu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return nil
	}
}
func runClosePhase(timeout time.Duration, calls []func(context.Context)) {
	if len(calls) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, call := range calls {
			if ctx.Err() != nil {
				return
			}
			call(ctx)
		}
	}()
	select {
	case <-ctx.Done():
	case <-done:
	}
}
