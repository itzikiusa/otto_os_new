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
	"otto/internal/hostguard"
	"otto/internal/rooms/gamehttp"
	"otto/internal/rooms/games"
	"otto/internal/state"
)

// The real capability registry and HTTP server are daemon-owned. The shared
// incoming HostGuard is also used by root's outer CORS layer; public invite and
// capability socket routes must not be wrapped in owner-bearer middleware.
type gameRoomsRuntime struct {
	server             *gamehttp.Server
	registry           *games.Registry
	ctx                context.Context
	cancel             context.CancelFunc
	mu                 sync.Mutex
	closed             bool
	requests           sync.WaitGroup
	once               sync.Once
	serverDone, joined chan struct{}
	closeErr           error // Published before serverDone closes.
}

func composeGameRooms(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, guard *hostguard.Guard, baseURL string) (*gameRoomsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || guard == nil {
		return nil, errors.New("game rooms require actual lifetime, owned state, authentication, shared policy/grants and host guard")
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
	registry := games.NewRegistry()
	server, err := gamehttp.New(gamehttp.Options{Store: store, Auth: tokens, Registry: registry, HostGuard: guard, BaseURL: baseURL, RequestGuard: func(request *http.Request, a auth.Context) error {
		human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
		read := request.Method == http.MethodGet || request.Method == http.MethodHead || request.Method == http.MethodOptions
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		// The leaf retains MCP -> this central guard -> share -> Agents View ->
		// JSON -> owner credential classification in the source order.
		return policy.managedWrite(request, a)
	}})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r := &gameRoomsRuntime{server: server, registry: registry, ctx: ctx, cancel: cancel, serverDone: make(chan struct{}), joined: make(chan struct{})}
	// The leaf deliberately has an independent context. Retain and join this
	// callback rather than detaching its real socket/maintainer shutdown.
	context.AfterFunc(ctx, func() { r.closeErr = server.Close(context.Background()); close(r.serverDone) })
	return r, nil
}

func (r *gameRoomsRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, http.StatusConflict, core.Problem{Code: "conflict", Message: "conflict: Game rooms closed"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	originalBody := request.Body
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	// Keep the writer intact: the leaf performs real websocket Hijack and owns
	// tracked sockets. Do not decode paths or tokens in this host adapter.
	r.server.ServeHTTP(w, request.WithContext(ctx))
}

// Close cancels and joins accepted HTTP/body callbacks and the actual leaf
// sockets, maintainers and registry retirement before borrowed store/bus close.
// A deadline is a failed join, not permission to tear down borrowed resources;
// later calls can finish observation. No installed services or user files stop.
func (r *gameRoomsRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		go func() { <-r.serverDone; r.requests.Wait(); close(r.joined) }()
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

func dispatchGameRooms(next http.Handler, runtime *gameRoomsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		tail, socket := strings.CutPrefix(path, "/ws/game-rooms/")
		if path == "/api/v1/game-rooms" || path == "/api/v1/game-room-join" || (socket && tail != "" && !strings.Contains(tail, "/")) {
			runtime.serveHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
