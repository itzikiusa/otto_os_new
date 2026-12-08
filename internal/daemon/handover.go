package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/handover"
	"otto/internal/handoverhttp"
	"otto/internal/identity"
	"otto/internal/orchestrator"
	"otto/internal/orderedjson"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
	"time"
)

var handoverRoutes = []authRoute{{"/api/v1/sessions/:id/handover", []string{"POST"}}, {"/api/v1/sessions/:id/handover/brief", []string{"POST"}}, {"/api/v1/sessions/:id/handover/retry", []string{"POST"}}, {"/api/v1/sessions/:id/handover/acknowledge", []string{"POST"}}}

type handoverRuntime struct {
	service *handover.Service
	http    *handoverhttp.Handler
}

func (h *handoverRuntime) Close() {
	if h != nil {
		h.service.Close()
	}
}

type handoverAuthority struct {
	roles     *access.RoleChecker
	resources *resourceaccess.Checker
}

func (a handoverAuthority) Editor(ctx context.Context, u identity.User, workspace string) error {
	return a.roles.Check(ctx, u, workspace, auth.Editor)
}
func (a handoverAuthority) Owner(ctx context.Context, u identity.User, row sessionmodel.Session) error {
	if e := a.resources.Check(ctx, u, row); e != nil {
		return e
	}
	if !access.SessionOwnerOrAdmin(ctx, a.roles, u, row.WorkspaceID, row.CreatedBy) {
		return forbidden("not the session owner or a workspace admin")
	}
	return nil
}
func composeHandover(ctx context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, summary *orchestrator.Orchestrator, gitEnricher func(context.Context, sessionmodel.Session) (string, error), bus *events.Bus, environment []string) (*handoverRuntime, error) {
	if ctx == nil || store == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || !manager.DependenciesMatch(store, bus) || summary == nil || bus == nil {
		return nil, errors.New("handover requires actual shared session/state/authority/orchestrator/Git/events and lifetime")
	}
	if gitEnricher == nil {
		gitEnricher = func(context.Context, sessionmodel.Session) (string, error) { return "", nil }
	}
	gather := handover.NewContextGatherer(environment, func(id string, lines int) []byte {
		if h := manager.LiveHandle(id); h != nil {
			return h.Scrollback(lines)
		}
		return nil
	})
	service, e := handover.New(handover.Options{Lifecycle: ctx, Manager: manager, Authority: handoverAuthority{access.NewRoleChecker(store), resourceaccess.New(store)}, Create: func(ctx context.Context, u identity.User, source sessionmodel.Session, provider, title string) (sessionmodel.Session, error) {
		ws, e := workspaces.New(store).Get(ctx, source.WorkspaceID)
		if e != nil {
			return sessionmodel.Session{}, e
		}
		meta, e := orderedjson.Marshal(map[string]any{"handover_from": source.ID, "handover_pending": true})
		if e != nil {
			return sessionmodel.Session{}, e
		}
		return manager.Create(ctx, ws, u.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, CWD: &source.CWD, Meta: meta}, nil)
	}, Gather: gather, Git: gitEnricher, Summarize: summary.RunAgent, WaitReady: func(ctx context.Context, id string) error { return handoverWaitReady(ctx, manager, id) }, Notice: func(level, title, body string) {
		_, _ = bus.Publish(events.Notice{Level: level, Title: title, Body: body})
	}})
	if e != nil {
		return nil, e
	}
	leaf, e := handoverhttp.New(handoverhttp.Options{Service: service, Resolve: productHTTPResolve(tokens), Guard: func(r *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, pattern) {
			if e := policy.managedWrite(r, a); e != nil {
				return e
			}
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		return policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, access.Edit, "requires agents:edit")
	}})
	if e != nil {
		service.Close()
		return nil, e
	}
	return &handoverRuntime{service: service, http: leaf}, nil
}
func dispatchHandover(next http.Handler, h *handoverRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h != nil && handoverhttp.Handles(r.URL.EscapedPath()) {
			h.http.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func handoverWaitReady(ctx context.Context, manager *sessionmanager.Manager, id string) error {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for {
		if h := manager.LiveHandle(id); h != nil && len(h.Scrollback(1)) != 0 && time.Since(h.LastOutputAt()) >= 500*time.Millisecond {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return nil
		case <-poll.C:
		}
	}
}
