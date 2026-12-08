package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/hostguard"
	"otto/internal/rooms/session"
	"otto/internal/rooms/session/recap"
	"otto/internal/rooms/sessionhttp"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// sessionRoomsRuntime owns the leaf HTTP and room lifetimes only. The root
// retains the shared manager, bus, auth, secrets and state until Close joins.
type sessionRoomsRuntime struct {
	service  *session.Service
	server   *sessionhttp.Server
	registry *session.Registry
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	closeErr error // Published before done closes; retained across timed-out Close.
}

// ocrExecutable is supplied only by the trusted host root from its finished
// ottod helper adapter. It is never inferred from this process, a test/desktop
// executable or PATH. Empty preserves genuine unavailable OCR without disabling
// unrelated room routes; filesystem validation does not attest provenance.
func validateRoomOCRExecutable(path string) error {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return errors.New("session room OCR requires an explicit absolute ottod helper")
	}
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("session room OCR helper must be a regular executable")
	}
	return nil
}

func composeSessionRooms(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, guard *hostguard.Guard, manager *sessionmanager.Manager, secretStore secrets.SecretStore, baseURL, ocrExecutable string, archiveIndex recap.JournalProjector) (*sessionRoomsRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || guard == nil || manager == nil || secretStore == nil {
		return nil, errors.New("session rooms require actual lifetime, state, auth, shared policy, host guard, manager and secrets")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if e := validateRoomOCRExecutable(ocrExecutable); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	registry := session.NewRegistry()
	service, e := session.NewService(session.ServiceOptions{Store: store, Manager: manager, Registry: registry, Secrets: secretStore, DataDir: dir, BaseURL: baseURL, OCRExecutable: ocrExecutable, ArchiveIndex: archiveIndex})
	if e != nil {
		return nil, e
	}
	server, e := sessionhttp.New(sessionhttp.Options{Store: store, Auth: tokens, Service: service, HostGuard: guard, RequestGuard: func(request *http.Request, a auth.Context, _ string) error {
		human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
		read := request.Method == http.MethodGet || request.Method == http.MethodHead || request.Method == http.MethodOptions
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		return policy.managedWrite(request, a)
	}})
	if e != nil {
		_ = service.Close(context.Background())
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	runtime := &sessionRoomsRuntime{service: service, server: server, registry: registry, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	// The callback itself is retained by done: HTTP ownership must join before
	// room maintenance/recognizers/archive writers and borrowed dependencies.
	context.AfterFunc(ctx, func() {
		httpErr := server.Close(context.Background())
		serviceErr := service.Close(context.Background())
		runtime.closeErr = errors.Join(httpErr, serviceErr)
		close(runtime.done)
	})
	return runtime, nil
}

func (r *sessionRoomsRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.cancel()
	select {
	case <-r.done:
		return r.closeErr
	default:
	}
	select {
	case <-r.done:
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *sessionRoomsRuntime) serveHTTP(w http.ResponseWriter, request *http.Request) {
	if r.ctx.Err() != nil {
		writeJSON(w, request, http.StatusConflict, core.Problem{Code: "conflict", Message: "conflict: Session rooms closed"})
		return
	}
	r.server.ServeHTTP(w, request)
}

var sessionRoomRoutes = []string{
	"/api/v1/room-join", "/api/v1/sessions/{id}/room", "/api/v1/rooms", "/api/v1/rooms/{id}", "/api/v1/rooms/{id}/invites", "/api/v1/room-settings", "/api/v1/rooms/{id}/recaps",
	"/api/v1/room-recaps", "/api/v1/room-recaps/{id}", "/api/v1/room-recaps/{id}/revision", "/api/v1/room-recaps/{id}/export", "/api/v1/room-recaps/{id}/images/{image}", "/api/v1/room-recaps/{id}/audio", "/api/v1/room-recaps/{id}/screen", "/api/v1/room-recaps/{id}/gap", "/api/v1/room-recaps/{id}/summary", "/api/v1/room-recap-settings", "/api/v1/room-recap-capabilities",
	"/ws/rooms/{id}", "/ws/rooms/{id}/terminal",
}

func sessionRoomRoute(path string) bool {
	parts := strings.Split(path, "/")
	for _, template := range sessionRoomRoutes {
		wanted := strings.Split(template, "/")
		if len(parts) != len(wanted) {
			continue
		}
		match := true
		for i, want := range wanted {
			if strings.HasPrefix(want, "{") {
				match = match && parts[i] != ""
			} else {
				match = match && parts[i] == want
			}
		}
		if match {
			return true
		}
	}
	return false
}

func dispatchSessionRooms(next http.Handler, runtime *sessionRoomsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if sessionRoomRoute(request.URL.EscapedPath()) {
			runtime.serveHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
