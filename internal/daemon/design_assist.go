package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/designassist"
	"otto/internal/designhallhttp"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/memory"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sourcetemp"
	"otto/internal/state"
	"otto/internal/workspaces"
	"sync"
	"time"
)

type designAssistHostOptions struct {
	Design     *designHallRuntime
	Runs       *agentrun.Service
	Product    *productrepo.Repository
	Improve    *improve.Engine
	Memory     *memory.Service
	Roles      *access.RoleChecker
	Workspaces *workspaces.Repo
	Resolver   *providerresolve.Resolver
	Trust      *sessionmanager.TrustStore
	Home       string
	Temps      *sourcetemp.Roots
}

// The owner borrows the actual Design handler and every runtime authority. It
// owns only its own request bridges and concrete AssistJobs/learning children.
type designAssistRuntime struct {
	runtime   *designassist.Runtime
	leaf      *designhallhttp.AssistHandler
	ctx       context.Context
	cancel    context.CancelFunc
	admission sync.Mutex
	closed    bool
	requests  sync.WaitGroup
	once      sync.Once
	done      chan struct{}
	closeErr  error
}

func composeDesignAssist(parent context.Context, store *state.Store, bus *events.Bus, manager *sessionmanager.Manager, providers *meta.Registry, o designAssistHostOptions) (*designAssistRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || bus == nil || manager == nil || providers == nil || o.Design == nil || o.Design.service == nil || o.Design.leaf == nil || o.Design.ctx == nil {
		return nil, errors.New("Design assist composition requires actual lifetime, same-state Design and shared host authorities")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	o.Design.admission.Lock()
	closed := o.Design.closed || o.Design.ctx.Err() != nil
	o.Design.admission.Unlock()
	if closed {
		return nil, errors.New("Design Hall service shutting down")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	runtime, e := designassist.New(ctx, designassist.Options{Store: store, Events: bus, Design: o.Design.service, Roles: o.Roles, Workspaces: o.Workspaces, ProductRepo: o.Product, Improve: o.Improve, Memory: o.Memory, Manager: manager, Runs: o.Runs, Providers: providers, Resolver: o.Resolver, Trust: o.Trust, Home: o.Home, Temps: o.Temps})
	if e != nil {
		cancel()
		return nil, e
	}
	leaf, e := designhallhttp.NewAssist(o.Design.leaf, runtime)
	if e != nil {
		cancel()
		_ = runtime.Close(context.Background())
		return nil, e
	}
	return &designAssistRuntime{runtime: runtime, leaf: leaf, ctx: ctx, cancel: cancel, done: make(chan struct{})}, nil
}
func (r *designAssistRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Design assist service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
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
	r.leaf.ServeHTTP(w, request.WithContext(ctx))
}
func (r *designAssistRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closed = true
		r.cancel()
		r.admission.Unlock()
		go func() { r.requests.Wait(); r.closeErr = r.runtime.Close(context.Background()); close(r.done) }()
	})
	select {
	case <-r.done:
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func dispatchDesignAssist(next http.Handler, runtime *designAssistRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.leaf.Handles(r) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// bindDesignAssist is a construction-time operation. The original Design Hall
// owner remains the one app field and one HTTP/body lifetime boundary. Its Close
// joins the child before any shared Product/Improve/Memory/agent owner closes.
func bindDesignAssist(base *designHallRuntime, assist *designAssistRuntime) error {
	if base == nil || assist == nil || assist.runtime == nil || assist.leaf == nil || !assist.runtime.UsesDesign(base.service) {
		return errors.New("Design assist binding requires the exact existing Design authority")
	}
	base.admission.Lock()
	defer base.admission.Unlock()
	if base.closed || base.ctx == nil || base.ctx.Err() != nil {
		return errors.New("Design Hall service shutting down")
	}
	if base.assist != nil {
		if base.assist == assist {
			return nil
		}
		return errors.New("Design assist already bound")
	}
	assist.admission.Lock()
	closed := assist.closed || assist.ctx.Err() != nil
	assist.admission.Unlock()
	if closed {
		return errors.New("Design assist service shutting down")
	}
	old := base.handler
	base.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if assist.leaf.Handles(r) {
			assist.leaf.ServeHTTP(w, r)
			return
		}
		old.ServeHTTP(w, r)
	})
	base.assist = assist
	return nil
}
func (r *designHallRuntime) handles(request *http.Request) bool {
	r.admission.Lock()
	assist := r.assist
	r.admission.Unlock()
	return r.leaf.Handles(request) || (assist != nil && assist.leaf.Handles(request))
}
