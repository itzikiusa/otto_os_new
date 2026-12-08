package daemon

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/brokershttp"
	"otto/internal/brokersrepo"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/state"
)

const brokersReaperInterval = 5 * time.Minute
const brokersIdleTimeout = 30 * time.Minute

// The source broker service has no PTY/session-manager or bus dependency. Its
// shared SSH runtime owns real system-ssh children only on a lazy connection
// miss; profiles/alerts and daemon construction do not start those children.
// Store, authentication and Secrets are borrowed from this application.
type brokersRuntime struct {
	handler         *brokershttp.Handler
	service         *brokers.Service
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed          bool
	requests        sync.WaitGroup
	background      sync.WaitGroup
	maintenanceDone chan struct{}
	once            sync.Once
}

func nilBrokersSecretStore(store secrets.SecretStore) bool {
	if store == nil {
		return true
	}
	value := reflect.ValueOf(store)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	}
	return false
}

func composeBrokers(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options BootOptions) (runtime *brokersRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || nilBrokersSecretStore(options.Secrets) {
		return nil, errors.New("Brokers composition requires actual lifetime, shared state/auth/grants and shared secrets")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	runtime = &brokersRuntime{ctx: ctx, cancel: cancel, maintenanceDone: make(chan struct{})}
	defer func() {
		if err != nil {
			runtime.Close()
		}
	}()
	runtime.service, err = brokers.NewService(brokersrepo.NewClusters(store), options.Secrets, brokers.ServiceOptions{Lifecycle: ctx, Audit: brokersrepo.NewAudit(store), Ops: brokersrepo.NewOps(store)})
	if err != nil {
		return runtime, err
	}
	runtime.handler, err = brokershttp.New(brokershttp.Options{Service: runtime.service, Store: store, Roles: access.NewRoleChecker(store), Resolve: func(r *http.Request) (auth.Context, error) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(r.Context(), header[7:])
	}, Guard: func(r *http.Request, a auth.Context, template string) error {
		// Source's read-only session list exempts consume, but not connectivity
		// test. Feature View exceptions are a separate decision below.
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, template) {
			if e := policy.managedWrite(r, a); e != nil {
				return e
			}
		}
		need := access.Edit
		// policy.rs uses get=GET only: HEAD's ordinary feature tier remains Edit.
		if r.Method == http.MethodGet || strings.HasSuffix(template, "/test") || strings.HasSuffix(template, "/consume") {
			need = access.View
		}
		return policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Database, need, "requires database:"+need.String())
	}})
	if err != nil {
		return runtime, err
	}
	runtime.background.Add(1)
	go func() {
		defer runtime.background.Done()
		defer close(runtime.maintenanceDone)
		timer := time.NewTicker(brokersReaperInterval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if n := runtime.service.ReapIdle(brokersIdleTimeout); n > 0 && options.Logger != nil {
					options.Logger.InfoContext(ctx, "brokers: reaped idle cluster connections", "count", n)
				}
			}
		}
	}()
	return runtime, nil
}
func (r *brokersRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		http.Error(w, "Brokers runtime is closed", http.StatusServiceUnavailable)
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	body := request.Body
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel()
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
		if body != nil {
			_ = body.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *brokersRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		r.background.Wait()
		if r.service != nil {
			r.service.Close()
		}
	})
}
func dispatchBrokers(next http.Handler, runtime *brokersRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime.handler.Handles(r) {
			runtime.serveHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
