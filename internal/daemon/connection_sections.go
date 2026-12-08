package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/connectionsectionsrepo"
	"otto/internal/connectionshttp"
	"otto/internal/core"
	"otto/internal/state"
	"sync"
	"time"
)

type connectionSectionsRuntime struct {
	repo     *connectionsectionsrepo.Repo
	handler  http.Handler
	handles  interface{ Handles(*http.Request) bool }
	dir      string
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

// The borrowed exporter must be the actual connection handler already used by
// this profile. NewSections verifies its concrete identity and selected Store.
func composeConnectionSections(parent context.Context, store *state.Store, profiles connectionshttp.ProfileExporter) (*connectionSectionsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil {
		return nil, errors.New("connection sections require explicit lifetime and actual selected state")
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
	existing, ok := profiles.(http.Handler)
	if !ok {
		return nil, errors.New("connection sections require actual existing connection HTTP service")
	}
	repo := connectionsectionsrepo.New(store)
	h, e := connectionshttp.NewSections(repo, existing)
	if e != nil {
		return nil, e
	}
	matcher, ok := h.(interface{ Handles(*http.Request) bool })
	if !ok {
		return nil, errors.New("connection sections lack exact source matching")
	}
	ctx, cancel := context.WithCancel(parent)
	return &connectionSectionsRuntime{repo: repo, handler: h, handles: matcher, dir: dir, ctx: ctx, cancel: cancel}, nil
}
func (r *connectionSectionsRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.requests.Wait() })
}
func (r *connectionSectionsRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, q, 503, core.Problem{Code: "upstream", Message: "upstream: connection sections shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := q.Body, w
	ctx, cancel := context.WithCancel(q.Context())
	ownerDone := make(chan struct{})
	stopOwner := context.AfterFunc(r.ctx, func() { defer close(ownerDone); cancel() })
	interrupted := make(chan struct{})
	stopTransport := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(originalWriter)
		now := time.Now()
		_ = controller.SetReadDeadline(now)
		_ = controller.SetWriteDeadline(now)
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopOwner() {
			<-ownerDone
		}
		if !stopTransport() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, q.WithContext(ctx))
}
func dispatchConnectionSections(next http.Handler, runtime *connectionSectionsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.handles.Handles(r) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var connectionSectionsRoutes = []authRoute{{"/api/v1/workspaces/:id/connection-sections", []string{"GET", "HEAD", "POST"}}, {"/api/v1/workspaces/:id/connection-sections/reorder", []string{"POST"}}, {"/api/v1/connection-sections/:id", []string{"PATCH", "DELETE"}}, {"/api/v1/connection-sections/:id/move", []string{"POST"}}}
