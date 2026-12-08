package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/core"
	"sync"
	"time"
)

// borrowedHTTP owns admission and accepted HTTP IO only. Its leaf retains the
// application's actual repositories/services; Close never releases those owners.
// Cancellation closes original body IO and fences its callback before returning.
// There is no scheduler, manager, listener or detached task.
type borrowedHTTP struct {
	leaf     http.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func newBorrowedHTTP(parent context.Context, leaf http.Handler) (*borrowedHTTP, error) {
	if parent == nil || leaf == nil {
		return nil, errors.New("borrowed HTTP requires actual lifetime and handler")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &borrowedHTTP{leaf: leaf, ctx: ctx, cancel: cancel}, nil
}
func (h *borrowedHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	if h.closed || h.ctx.Err() != nil {
		h.mu.Unlock()
		writeJSON(w, r, 503, core.Problem{Code: "upstream", Message: "upstream: HTTP service shutting down"})
		return
	}
	h.requests.Add(1)
	h.mu.Unlock()
	defer h.requests.Done()
	originalBody, originalWriter := r.Body, w
	ctx, cancel := context.WithCancel(r.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(h.ctx, func() { defer close(lifetimeDone); cancel() })
	bodyDone := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(bodyDone)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-bodyDone
		}
		cancel()
	}()
	h.leaf.ServeHTTP(w, r.WithContext(ctx))
}

// BeginClose fences new admission and cancels accepted IO without waiting.
// Splitting the fence lets enclosing owners stop independently owned streams
// before joining requests which may depend on those stream closes.
func (h *borrowedHTTP) BeginClose() {
	if h == nil {
		return
	}
	h.once.Do(func() { h.mu.Lock(); h.closed = true; h.cancel(); h.mu.Unlock() })
}

// Wait joins every admitted request and original IO cancellation callback.
// Fence first even for callers which have not separately called BeginClose.
func (h *borrowedHTTP) Wait() {
	if h == nil {
		return
	}
	h.BeginClose()
	h.requests.Wait()
}
func (h *borrowedHTTP) Close() {
	if h == nil {
		return
	}
	h.BeginClose()
	h.Wait()
}
