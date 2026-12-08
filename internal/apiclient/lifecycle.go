package apiclient

import (
	"context"
	"errors"
	"otto/internal/core"
)

// ErrExecutorClosed is returned at admission, before a retired executor can
// reach its borrowed state or secret store. Ordinary request failures retain
// their existing source error behavior.
var ErrExecutorClosed = core.Error{Kind: core.Upstream, Detail: "API-client executor is closed"}

func (e *Executor) operation(parent context.Context) (context.Context, func(), error) {
	if parent == nil {
		return nil, nil, errors.New("API-client execution requires context")
	}
	e.admission.Lock()
	if e.closing {
		e.admission.Unlock()
		return nil, nil, ErrExecutorClosed
	}
	e.executions.Add(1)
	e.admission.Unlock()
	ctx, cancel := context.WithCancel(parent)
	joined := make(chan struct{})
	stop := context.AfterFunc(e.lifetime, func() { defer close(joined); cancel() })
	return ctx, func() {
		if !stop() {
			<-joined
		}
		cancel()
		e.executions.Done()
	}, nil
}

// Close fences new HTTP/workflow sends, cancels and joins active operations,
// then releases the executor's pools, cookie jars and raw-body cache. Shared
// state/authentication, SecretStore and event bus are never closed here.
func (e *Executor) Close() error {
	if e == nil {
		return nil
	}
	e.closeOnce.Do(func() {
		e.admission.Lock()
		e.closing = true
		e.cancel()
		pruner := e.pruner
		e.admission.Unlock()
		e.executions.Wait()
		if pruner != nil {
			<-pruner.done
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, cached := range e.clients {
			cached.client.CloseIdleConnections()
		}
		for _, cached := range e.settingsClients {
			cached.client.CloseIdleConnections()
		}
		clear(e.settingsClients)
		clear(e.clients)
		clear(e.jars)
		for i := range e.bodies {
			clear(e.bodies[i].bytes)
		}
		e.bodies = nil
		e.bodyBytes = 0
	})
	return nil
}
