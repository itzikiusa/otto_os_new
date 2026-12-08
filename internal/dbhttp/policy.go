// Package dbhttp adapts the source database explorer HTTP surface. Host routing,
// authenticated identity and concrete native service composition are explicit.
package dbhttp

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"otto/internal/state"
)

type policy struct {
	db        *dbviewer.Service
	roles     *access.RoleChecker
	grants    *access.GrantsRepo
	users     *identity.Repo
	resources *access.ResourceAccess
}

func newPolicy(pool *state.Store, db *dbviewer.Service) *policy {
	return &policy{db: db, roles: access.NewRoleChecker(pool), grants: access.NewGrantsRepo(pool), users: identity.New(pool), resources: access.NewResourceAccess(pool)}
}
func (p *policy) connectionRole(ctx context.Context, user identity.User, c connectionsrepo.Connection, min auth.Role) error {
	enforced, e := p.db.IsEnforced(ctx, c.ID)
	if e != nil {
		return e
	}
	if enforced {
		min = auth.Viewer
		current, e := p.users.Get(ctx, user.ID)
		if e != nil {
			return e
		}
		if current.Disabled {
			return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
		}
		if e = p.grants.CheckGlobal(ctx, current, access.Database, access.View, "Database feature access required"); e != nil {
			return e
		}
		if c.WorkspaceID != nil {
			role, e := p.roles.RoleOf(ctx, current, *c.WorkspaceID)
			if e != nil {
				return e
			}
			if role == nil {
				return core.Error{Kind: core.NotFound, Detail: "connection"}
			}
		}
		decision, e := p.resources.Evaluate(ctx, current, access.ResourceRef{Kind: access.Connection, ID: c.ID}, "discover")
		if e != nil {
			return e
		}
		if !decision.Allowed {
			return core.Error{Kind: core.NotFound, Detail: "connection"}
		}
	}
	if c.WorkspaceID != nil {
		return p.roles.Check(ctx, user, *c.WorkspaceID, min)
	}
	need := access.CapabilityForRole(min)
	return p.grants.CheckGlobal(ctx, user, access.Database, need, fmt.Sprintf("global connections need the Database '%s' grant", need.String()))
}
func (p *policy) ownerOrAdmin(ctx context.Context, user identity.User, creator, workspace string) error {
	if user.IsRoot || user.ID == creator {
		return nil
	}
	if e := p.roles.Check(ctx, user, workspace, auth.Admin); e != nil {
		return core.Error{Kind: core.Forbidden, Detail: "not the owner of this resource"}
	}
	return nil
}
func (p *policy) authorizeDeleteConnection(ctx context.Context, user identity.User, id string) error {
	_, e := p.db.GetConnection(ctx, id)
	var typed core.Error
	if errors.As(e, &typed) && typed.Kind == core.NotFound {
		return nil
	}
	if e != nil {
		return e
	}
	return p.db.Authorize(ctx, id, user.ID, nil, "db_query")
}
