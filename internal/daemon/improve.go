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
	"otto/internal/improve"
	"otto/internal/mcp/caller"
	"otto/internal/state"
	"otto/internal/transcript"
)

type improveHTTPHandler interface {
	http.Handler
	Handles(*http.Request) bool
}

// Improve owns HTTP admission and its explicit supervisors/engine; feedback is
// the exact borrowed authority already constructed for Review, not another runner.
type improveRuntime struct {
	engine          *improve.Engine
	handler         improveHTTPHandler
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed          bool
	requests        sync.WaitGroup
	once            sync.Once
	closeErr        error
	scheduler, live *improve.BackgroundHandle
	started         bool
}

func composeImprove(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, reviewOwner *reviewRuntime, roots transcript.RootsEnv) (*improveRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || bus == nil || reviewOwner == nil || reviewOwner.runtime == nil || reviewOwner.feedback == nil || reviewOwner.ctx == nil || !reviewOwner.runtime.UsesStore(store) || !reviewOwner.runtime.UsesEvents(bus) {
		return nil, errors.New("Improve composition requires actual same-state auth, events and shared Review feedback authority")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	reviewOwner.mu.Lock()
	unavailable := reviewOwner.closed || reviewOwner.ctx.Err() != nil
	reviewOwner.mu.Unlock()
	if unavailable {
		return nil, errors.New("Improve requires live borrowed Review feedback authority")
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r := &improveRuntime{ctx: ctx, cancel: cancel}
	r.engine, err = improve.NewEngine(ctx, improve.EngineOptions{Feedback: reviewOwner.feedback, Roots: roots})
	if err != nil {
		cancel()
		return nil, err
	}
	if !r.engine.UsesStore(store) || !r.engine.UsesEvents(bus) {
		cancel()
		_ = r.engine.Close(context.Background())
		return nil, errors.New("Improve borrowed feedback must use the actual shared state and events")
	}
	handler, err := improve.NewHTTP(improve.HTTPOptions{Engine: r.engine,
		Resolve: func(request *http.Request) (auth.Context, error) {
			if resolved, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
				return resolved, nil
			}
			header := request.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
				return auth.Context{}, core.Error{Kind: core.Unauthorized}
			}
			return tokens.Authenticate(request.Context(), header[7:])
		},
		Guard: func(request *http.Request, a auth.Context, pattern string) error {
			write := request.Method != "GET" && request.Method != "HEAD" && request.Method != "OPTIONS"
			// Source route_class: config writes and structural human decisions are Admin;
			// run/evolve are ordinary writes and retain the actual managed read-only gate.
			admin := pattern == "/api/v1/workspaces/{id}/self-improvement" || strings.HasPrefix(pattern, "/api/v1/improvement/edits/")
			if write && admin && !caller.IsHuman(a) {
				return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
			}
			return policy.managedWrite(request, a)
		},
	})
	if err != nil {
		cancel()
		_ = r.engine.Close(context.Background())
		return nil, err
	}
	var ok bool
	r.handler, ok = handler.(improveHTTPHandler)
	if !ok {
		cancel()
		_ = r.engine.Close(context.Background())
		return nil, errors.New("Improve HTTP lacks actual source route matching")
	}
	return r, nil
}

// Activate after recovery only when source OTTO_SELF_IMPROVE is not off. HTTP
// remains available when that flag disables scheduled/live/channel learning.
// Failed partial activation retains its handles; the owner must still Close.
func (r *improveRuntime) StartBackground() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return errors.New("Improve service shutting down")
	}
	if r.started {
		return nil
	}
	if r.scheduler != nil || r.live != nil {
		return errors.New("Improve background activation incomplete")
	}
	var err error
	r.scheduler, err = r.engine.StartScheduler(improve.BackgroundOptions{})
	if err != nil {
		return err
	}
	r.live, err = r.engine.StartLiveEvolver(improve.BackgroundOptions{})
	if err != nil {
		return err
	}
	r.started = true
	return nil
}
func (r *improveRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Improve service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifeDone := make(chan struct{})
	stopLife := context.AfterFunc(r.ctx, func() { defer close(lifeDone); cancel() })
	ioDone := make(chan struct{})
	stopIO := context.AfterFunc(ctx, func() {
		defer close(ioDone)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLife() {
			<-lifeDone
		}
		if !stopIO() {
			<-ioDone
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *improveRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		if r.scheduler != nil {
			r.scheduler.Shutdown()
		}
		if r.live != nil {
			r.live.Shutdown()
		}
		r.mu.Unlock()
		r.requests.Wait()
		r.closeErr = r.engine.Close(context.Background())
		if r.scheduler != nil {
			r.closeErr = errors.Join(r.closeErr, r.scheduler.Wait(context.Background()))
		}
		if r.live != nil {
			r.closeErr = errors.Join(r.closeErr, r.live.Wait(context.Background()))
		}
	})
	return r.closeErr
}
func dispatchImprove(next http.Handler, owner *improveRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && owner.handler.Handles(r) {
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
