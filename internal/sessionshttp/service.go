// Package sessionshttp implements the source session REST router with the real
// process manager, workspace repository and current resource authorization.
package sessionshttp

import (
	"context"
	"errors"
	"net/http"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/filesystemhttp"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type Policy interface {
	Input(context.Context, auth.Context, sessionmodel.Session) error
	InputAgents(context.Context, auth.Context, string) ([]sessionmodel.Session, error)
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
	Session(context.Context, auth.Context, sessionmodel.Session) error
	Visible(context.Context, auth.Context, []sessionmodel.Session) []sessionmodel.Session
}
type Options struct {
	Files        *filesystemhttp.SessionFiles
	SlashRoots   func() (home, codexHome string)
	NetworkStore *state.Store
	Events       *events.Bus
	Shutdown     context.Context
	Manager      *sessionmanager.Manager
	Sessions     *sessionsrepo.Repo
	Workspaces   *workspaces.Repo
	Resolve      func(*http.Request) (auth.Context, error)
	Policy       Policy
}
type handler struct {
	o      Options
	detail sessionDetailReader
}

func New(o Options) (http.Handler, error) {
	if o.Events == nil || o.Shutdown == nil || o.Manager == nil || o.Workspaces == nil || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("sessionshttp: actual manager, event bus, shutdown context, workspaces, authentication and policy are required")
	}
	if o.NetworkStore != nil && (!o.Manager.UsesStore(o.NetworkStore) || !o.Workspaces.UsesStore(o.NetworkStore)) {
		return nil, errors.New("sessionshttp: network repository must use the manager/workspace Store")
	}
	if o.Sessions == nil || !o.Manager.UsesStore(o.Sessions.Pool()) || !o.Workspaces.UsesStore(o.Sessions.Pool()) {
		return nil, errors.New("sessionshttp: saved sessions must use the manager/workspace Store")
	}
	return &handler{o: o, detail: sessionDetailReader{
		load: o.Sessions.Get, authorize: o.Policy.Session, observe: o.Manager.ObserveView,
	}}, nil
}
