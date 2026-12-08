package daemon

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"otto/internal/accesshttp"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcprepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmcp"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Resource access borrows the same state, grants and native-policy validator as
// database execution. Its owner fences and joins extraction as well as SQL work.
type accessRuntime struct {
	handler  *accesshttp.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeAccess(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, database *databaseRuntime, manager *sessionmanager.Manager, launchers *sessionmcp.Launchers) (*accessRuntime, error) {
	if parent == nil || store == nil || tokens == nil || database == nil || database.db == nil || manager == nil || !manager.UsesStore(store) || launchers == nil {
		return nil, errors.New("resource access requires actual lifetime, state, authentication, database policy validation, same-state manager and launcher owner")
	}
	ctx, cancel := context.WithCancel(parent)
	runtime := &accessRuntime{ctx: ctx, cancel: cancel}
	handler, err := accesshttp.New(accesshttp.Options{Store: store, Grants: policy.grants, DB: database.db,
		Resolve: func(r *http.Request) (auth.Context, error) {
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
				return auth.Context{}, core.Error{Kind: core.Unauthorized}
			}
			return tokens.Authenticate(r.Context(), header[7:])
		},
		Guard: func(r *http.Request, a auth.Context, pattern string) error {
			write := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
			admin := strings.HasPrefix(pattern, "/access/groups") || strings.HasPrefix(pattern, "/access/roles") || pattern == "/access/{kind}/{id}"
			if write && admin && (a.ManagedSessionID != nil || a.MCPSessionID != nil || a.Scope != nil) {
				return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
			}
			return policy.managedWrite(r, a)
		},
		RetireMCP: func(ctx context.Context, id string, apply bool) error {
			server, err := mcprepo.NewRegistry(store).Get(ctx, id)
			if err != nil {
				return err
			}
			sessions, err := manager.ListByWorkspace(ctx, server.WorkspaceID)
			if err != nil {
				return err
			}
			workspace, err := workspaces.New(store).Get(ctx, server.WorkspaceID)
			if err != nil {
				return err
			}
			roots := map[string]struct{}{workspace.RootPath: {}}
			for _, session := range sessions {
				roots[session.CWD] = struct{}{}
				if manager.IsLive(session.ID) {
					if !apply {
						return core.Error{Kind: core.Conflict, Detail: "stop active workspace sessions before switching a direct MCP server to governed access"}
					}
					if err := manager.KillSession(ctx, session.ID); err != nil {
						return err
					}
				}
			}
			// Source BTreeSet order, with no canonicalization or workspace fence:
			// historical session cwds retain their original launcher authority.
			ordered := make([]string, 0, len(roots))
			for root := range roots {
				ordered = append(ordered, root)
			}
			sort.Strings(ordered)
			for _, root := range ordered {
				if err := launchers.RetireUserServer(ctx, root, server.Name, apply); err != nil {
					return core.Error{Kind: core.Conflict, Detail: err.Error()}
				}
			}
			return nil
		},
	})
	if err != nil {
		cancel()
		return nil, err
	}
	runtime.handler = handler
	return runtime, nil
}

func (r *accessRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		http.Error(w, "resource access runtime is closed", http.StatusServiceUnavailable)
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		if request.Body != nil {
			_ = request.Body.Close()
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

func (r *accessRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
	})
}

func dispatchAccess(next http.Handler, runtime *accessRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.handler.Handles(r) {
			runtime.serveHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
