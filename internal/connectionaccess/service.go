// Package connectionaccess shares the source connection resource gates between
// HTTP, API tunnels and other actual service consumers. It never opens SSH.
package connectionaccess

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

type Service struct {
	store       *state.Store
	connections *connectionsrepo.ConnectionsRepo
	users       *identity.Repo
	roles       *access.RoleChecker
	grants      *access.GrantsRepo
	resources   *access.ResourceAccessRepo
	decisions   *access.ResourceAccess
}

func New(store *state.Store) (*Service, error) {
	if store == nil || store.Reader == nil || store.Writer == nil {
		return nil, errors.New("connection access requires actual selected Store")
	}
	return &Service{store: store, connections: connectionsrepo.New(store), users: identity.New(store), roles: access.NewRoleChecker(store), grants: access.NewGrantsRepo(store), resources: access.NewResourceAccessRepo(store), decisions: access.NewResourceAccess(store)}, nil
}

func (service *Service) UsesStore(store *state.Store) bool {
	return service != nil && service.store == store && service.connections != nil && service.store != nil
}

func (service *Service) Enforced(ctx context.Context, id string) (bool, error) {
	policy, err := service.resources.GetPolicy(ctx, access.Connection, id)
	return policy.Mode == access.Enforced, err
}

// Check mirrors otto-connections/access.rs::check, including its legacy early
// return and fresh database root identity (not a separate consent authority).
func (service *Service) Check(ctx context.Context, conn connectionsrepo.Connection, actor, operation string) error {
	enforced, err := service.Enforced(ctx, conn.ID)
	if err != nil || !enforced {
		return err
	}
	user, err := service.users.Get(ctx, actor)
	if err != nil {
		return err
	}
	if user.Disabled {
		return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	if err := service.grants.CheckGlobal(ctx, user, access.Connections, access.View, "Connections feature access required"); err != nil {
		return err
	}
	if conn.WorkspaceID != nil {
		role, err := service.roles.RoleOf(ctx, user, *conn.WorkspaceID)
		if err != nil {
			return err
		}
		if role == nil {
			return core.Error{Kind: core.NotFound, Detail: "connection"}
		}
	}
	resource := access.ResourceRef{Kind: access.Connection, ID: conn.ID}
	decision, err := service.decisions.Evaluate(ctx, user, resource, "discover")
	if err != nil {
		return err
	}
	if !decision.Allowed {
		return core.Error{Kind: core.NotFound, Detail: "connection"}
	}
	return service.decisions.Check(ctx, user, resource, operation)
}

func (service *Service) AuthorizeByID(ctx context.Context, id, actor, operation string) error {
	conn, err := service.connections.Get(ctx, id)
	if err != nil {
		return err
	}
	return service.Check(ctx, conn, actor, operation)
}
