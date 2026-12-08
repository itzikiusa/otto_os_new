package daemon

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/provideraccountservice"
	"otto/internal/provideraccountshttp"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

type providerAccountsRuntime struct {
	service  *provideraccountservice.Service
	handler  *provideraccountshttp.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
	joined   chan struct{}
	closeErr error
}

func composeProviderAccounts(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, options BootOptions) (*providerAccountsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || manager == nil || policy.store != store || policy.grants == nil || options.Home == nil {
		return nil, errors.New("provider accounts require actual lifetime, owned state/HOME, authentication, manager and shared policy")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	home, ok := options.Home()
	if !ok {
		return nil, errors.New("provider accounts require explicit owned HOME")
	}
	service, err := provideraccountservice.New(provideraccountservice.Options{Store: store, Manager: manager, DataDir: dir, Home: home, Inherited: orchestratorLookup(options)})
	if err != nil {
		return nil, err
	}
	handler, err := provideraccountshttp.New(provideraccountshttp.Options{Service: service, Resolve: awsFullAuthContext(tokens), Guard: func(r *http.Request, a auth.Context) error { return policy.managedWrite(r, a) }})
	if err != nil {
		_ = service.Close(context.Background())
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	return &providerAccountsRuntime{service: service, handler: handler, ctx: ctx, cancel: cancel, joined: make(chan struct{})}, nil
}
func (r *providerAccountsRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Provider accounts shutting down"})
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
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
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

// Root first cancels/joins account HTTP, then retained CLI status workers, before
// releasing borrowed Manager/store. Login PTYs belong to the real Manager and
// follow its source session lifecycle; closing this adapter does not kill them.
func (r *providerAccountsRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		go func() { r.requests.Wait(); r.closeErr = r.service.Close(context.Background()); close(r.joined) }()
	})
	select {
	case <-r.joined:
		return r.closeErr
	default:
	}
	select {
	case <-r.joined:
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func dispatchProviderAccounts(next http.Handler, runtime *providerAccountsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime.handler.Handles(r) {
			runtime.serveHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
