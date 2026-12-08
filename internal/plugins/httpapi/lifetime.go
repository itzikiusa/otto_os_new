package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// handlerLifetime owns only HTTP work. Supervisor, Store, secrets and agent
// services remain borrowed and must outlive successful Close.
type handlerLifetime struct {
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	closing       bool
	requests      sync.WaitGroup
	done          chan struct{}
	managerStop   func() bool
	managerJoined chan struct{}
}

func newHandlerLifetime(parent, manager context.Context) (*handlerLifetime, error) {
	if manager == nil {
		return nil, errors.New("plugin HTTP requires actual supervisor lifetime")
	}
	if parent == nil {
		parent = manager
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if e := manager.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	life := &handlerLifetime{ctx: ctx, cancel: cancel, managerJoined: make(chan struct{})}
	life.managerStop = context.AfterFunc(manager, func() { defer close(life.managerJoined); cancel() })
	return life, nil
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	life := h.lifetime
	life.mu.Lock()
	if life.closing || life.ctx.Err() != nil {
		life.mu.Unlock()
		text(w, r, 503, "plugin HTTP service shutting down")
		return
	}
	life.requests.Add(1)
	life.mu.Unlock()
	defer life.requests.Done()
	originalBody, originalWriter := r.Body, w
	ctx, cancel := context.WithCancel(r.Context())
	linked := make(chan struct{})
	stopLifetime := context.AfterFunc(life.ctx, func() { defer close(linked); cancel() })
	interrupted := make(chan struct{})
	stopInterrupt := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(originalWriter)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-linked
		}
		if !stopInterrupt() {
			<-interrupted
		}
		cancel()
	}()
	h.serveHTTP(w, r.WithContext(ctx))
}

// Close fences/cancels and joins HTTP requests AND their original transport/body
// interruption callbacks. A deadline preserves the owner for a subsequent retry.
// It joins the explicit owned Codex runtime; other agent services, supervisor,
// Store and SecretStore remain borrowed.
func (h *Handler) Close(ctx context.Context) error {
	if h == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("plugin HTTP Close requires context")
	}
	life := h.lifetime
	if life == nil {
		return errors.New("plugin HTTP lifetime is not initialized")
	}
	life.mu.Lock()
	if !life.closing {
		life.closing = true
		life.cancel()
		life.done = make(chan struct{})
		go func() {
			life.requests.Wait()
			if h.ownedClient != nil {
				h.ownedClient.CloseIdleConnections()
			}
			if !life.managerStop() {
				<-life.managerJoined
			}
			close(life.done)
		}()
	}
	done := life.done
	life.mu.Unlock()
	select {
	case <-done:
		if host, ok := h.o.Host.(*SQLHost); ok {
			return host.closeOwnedAgents(ctx)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ShutdownComplete is positive proof of HTTP/callback and explicit Codex owner
// joins. Terminal artifact cleanup diagnostics do not revoke that receipt.
func (h *Handler) ShutdownComplete() bool {
	if h == nil {
		return true
	}
	life := h.lifetime
	if life == nil {
		return false
	}
	life.mu.Lock()
	done := life.done
	life.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
	default:
		return false
	}
	if host, ok := h.o.Host.(*SQLHost); ok {
		return host.ownedAgentsShutdownComplete()
	}
	return true
}
