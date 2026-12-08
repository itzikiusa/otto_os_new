package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/state"
)

// notificationsRuntime owns only HTTP admission/execution. Its repository,
// stateless service, auth and event bus use the caller's borrowed Store/Bus.
// Close must join before the application closes those shared dependencies.
type notificationsRuntime struct {
	repo      *notifications.Repo
	service   *notifications.Service
	handler   http.Handler
	ctx       context.Context
	cancel    context.CancelFunc
	admission sync.Mutex
	closed    bool
	requests  sync.WaitGroup
	once      sync.Once
}

// composeNotifications never selects a default profile or activates producers.
// The caller must already hold the profile lock; the duplicate marker check
// protects direct composition and happens before building any service/handler.
func composeNotifications(parent context.Context, store *state.Store, tokens *auth.Repo, bus *events.Bus) (*notificationsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || bus == nil {
		return nil, errors.New("notifications composition requires actual lifetime, owned state, authentication and events")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	repo, e := notifications.New(store)
	if e != nil {
		return nil, e
	}
	service, e := notifications.NewService(repo, bus)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	runtime := &notificationsRuntime{repo: repo, service: service, ctx: ctx, cancel: cancel}
	runtime.handler, e = notifications.NewHTTP(notifications.HTTPOptions{Service: service, Policy: notifications.NewHTTPPolicy(store), Resolve: func(request *http.Request) (auth.Context, error) {
		if resolved, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return resolved, nil
		}
		header := request.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(request.Context(), header[7:])
	}})
	if e != nil {
		cancel()
		return nil, e
	}
	return runtime, nil
}

func (r *notificationsRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "upstream: notifications service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	// Capture original transport resources before any downstream body/writer
	// adapters. Neither a close refusal nor a completed handler touches the body.
	originalBody := request.Body
	originalWriter := w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	// Either caller cancellation or the borrowed parent lifetime interrupts an
	// admitted Body.Read. Cancellation alone cannot release a transport reader.
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		// stop(false) does not join a started callback. Keep admission until both
		// the cancellation bridge and original Body.Close have finished completely.
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *notificationsRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() { r.admission.Lock(); r.closed = true; r.cancel(); r.admission.Unlock(); r.requests.Wait() })
	return nil
}

// Dispatch every method on only the source notification shapes. Raw escaped
// paths preserve encoded slashes as one ID; the leaf owns method rejection.
func dispatchNotifications(next http.Handler, runtime *notificationsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if runtime != nil && notifications.HandlesHTTP(request.URL.EscapedPath()) {
			runtime.ServeHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
