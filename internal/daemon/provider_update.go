package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionshttp"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// providerUpdateRuntime borrows the live registry and SessionManager. Updates
// are visible shell sessions; this owner only queues the source's delayed input
// and joins that queue before the session/state owners can close.
type providerUpdateRuntime struct {
	http        *borrowedHTTP
	ctx         context.Context
	cancel      context.CancelFunc
	tokens      *auth.Repo
	policy      authRoutePolicy
	registry    *meta.Registry
	workspaces  *workspaces.Repo
	inputPolicy sessionshttp.Policy
	create      func(context.Context, workspaces.Workspace, string, sessionmanager.CreateRequest, *pty.CommandSpec) (sessionmodel.Session, error)
	get         func(context.Context, string) (sessionmodel.Session, error)
	input       func(context.Context, string, string, bool, bool, []byte) error
	wait        func(context.Context, time.Duration) error
	logger      *slog.Logger
	mu          sync.Mutex
	closed      bool
	jobs        sync.WaitGroup
	once        sync.Once
}

func composeProviderUpdate(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, registry *meta.Registry, bus *events.Bus) (*providerUpdateRuntime, error) {
	if parent == nil || store == nil || tokens == nil || manager == nil || registry == nil || bus == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || !manager.DependenciesMatch(store, bus) || !manager.UsesProviders(registry) {
		return nil, errors.New("provider update requires actual same-state auth, policy, manager, registry, bus and lifetime")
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
	ctx, cancel := context.WithCancel(parent)
	r := &providerUpdateRuntime{ctx: ctx, cancel: cancel, tokens: tokens, policy: policy, registry: registry, workspaces: workspaces.New(store), inputPolicy: sessionshttp.NewPolicy(store, func(q *http.Request, a auth.Context, _ string) error { return policy.managedWrite(q, a) }), create: manager.Create, get: manager.Get, input: manager.HumanInput, logger: slog.Default(), wait: func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}}
	r.http, e = newBorrowedHTTP(ctx, http.HandlerFunc(r.serve))
	if e != nil {
		cancel()
		return nil, e
	}
	return r, nil
}
func providerUpdatePath(path string) (string, bool) {
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return "", false
	}
	parts := strings.Split(tail, "/")
	return parts[0], len(parts) == 3 && parts[0] != "" && parts[1] == "providers" && parts[2] == "update"
}
func (r *providerUpdateRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.http.ServeHTTP(w, q)
}
func (r *providerUpdateRuntime) serve(w http.ResponseWriter, q *http.Request) {
	raw, ok := providerUpdatePath(q.URL.EscapedPath())
	if !ok {
		w.WriteHeader(404)
		return
	}
	a, e := awsFullAuthContext(r.tokens)(q)
	if e != nil {
		WriteProblem(w, e)
		return
	}
	// The global source scratch guard wraps provider_routes before feature policy.
	if !scratchPathAllowed(q.URL.EscapedPath()) {
		w.WriteHeader(404)
		return
	}
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	read := q.Method == "GET" || q.Method == "HEAD" || q.Method == "OPTIONS"
	*q = *q.WithContext(auth.WithRequestCredential(q.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if a.MCPOnly {
		WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return
	}
	if e = r.policy.managedWrite(q, a); e != nil {
		WriteProblem(w, e)
		return
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		WriteProblem(w, forbidden(detail))
		return
	}
	if e = r.policy.grants.CheckGlobal(q.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit"); e != nil {
		WriteProblem(w, e)
		return
	}
	if q.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	wsID, e := url.PathUnescape(raw)
	if e != nil || !utf8.ValidString(wsID) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return
	}
	fields, ok := httpjson.Decode(w, q, httpjson.Schema{Name: "UpdateProvidersReq", Fields: []httpjson.Field{{Name: "provider", Kind: httpjson.String, Nullable: true, Default: true}}})
	if !ok {
		return
	}
	if e = access.NewRoleChecker(r.policy.store).Check(q.Context(), a.EffectiveUser, wsID, auth.Editor); e != nil {
		WriteProblem(w, e)
		return
	}
	workspace, e := r.workspaces.Get(q.Context(), wsID)
	if e != nil {
		WriteProblem(w, e)
		return
	}
	selected := httpjson.StringField(fields, "provider")
	all := r.registry.UpdateCommands()
	commands := make([]string, 0, len(all))
	for _, pair := range all {
		if selected == nil || pair.Provider == *selected {
			commands = append(commands, pair.Command)
		}
	}
	if len(commands) == 0 {
		message := "no providers have an update command configured"
		if selected != nil {
			message = "provider '" + *selected + "' has no update command"
		}
		WriteProblem(w, core.Error{Kind: core.Invalid, Detail: message})
		return
	}
	provider, title := "shell", "Update CLIs"
	session, e := r.create(q.Context(), workspace, a.EffectiveUser.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title}, nil)
	if e != nil {
		WriteProblem(w, e)
		return
	}
	r.enqueue(a.EffectiveUser.ID, session.ID, strings.Join(commands, "; echo; "), q.Header.Get("Authorization")[7:])
	writeJSON(w, q, 200, session)
}
func (r *providerUpdateRuntime) enqueue(user, session, command, token string) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return
	}
	r.jobs.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.jobs.Done()
		if e := r.deliver(user, session, command, token); e != nil && r.ctx.Err() == nil {
			r.logger.Warn("delayed session input denied or failed", "session", session, "error", e)
		}
	}()
}
func (r *providerUpdateRuntime) deliver(user, session, command, token string) error {
	if e := r.wait(r.ctx, 800*time.Millisecond); e != nil {
		return e
	}
	if e := r.ctx.Err(); e != nil {
		return e
	}
	a, e := r.tokens.Authenticate(r.ctx, token)
	if e != nil {
		return e
	}
	if a.EffectiveUser.ID != user || a.MCPOnly || a.Scope != nil {
		return core.Error{Kind: core.Unauthorized}
	}
	row, e := r.get(r.ctx, session)
	if e != nil {
		return e
	}
	if e = r.inputPolicy.Input(r.ctx, a, row); e != nil {
		return e
	}
	if e = r.ctx.Err(); e != nil {
		return e
	}
	return r.input(r.ctx, session, user, false, true, []byte(command+"\n"))
}
func (r *providerUpdateRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.http.Close()
		r.jobs.Wait()
	})
}
func dispatchProviderUpdate(next http.Handler, r *providerUpdateRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if _, ok := providerUpdatePath(q.URL.EscapedPath()); r != nil && ok {
			telemetryrequest.SelectedRoute(q, "/api/v1/workspaces/{id}/providers/update")
			r.ServeHTTP(w, q)
			return
		}
		next.ServeHTTP(w, q)
	})
}
