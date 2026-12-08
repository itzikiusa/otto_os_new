package connectionshttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionaccess"
	"otto/internal/connectionsrepo"
	"otto/internal/identity"
	"otto/internal/state"
)

type sharedPolicy struct {
	pool      *state.Store
	roles     *access.RoleChecker
	grants    *access.GrantsRepo
	resources *access.ResourceAccessRepo
	decisions *access.ResourceAccess
	authority *connectionaccess.Service
}

// NewPolicy adapts real shared authorization repositories, never grants access
// by default. A nil pool yields a missing dependency rejected by New.
func NewPolicy(pool *state.Store) Policy {
	if pool == nil {
		return nil
	}
	authority, err := connectionaccess.New(pool)
	if err != nil {
		return nil
	}
	return &sharedPolicy{pool: pool, roles: access.NewRoleChecker(pool), grants: access.NewGrantsRepo(pool), resources: access.NewResourceAccessRepo(pool), decisions: access.NewResourceAccess(pool), authority: authority}
}
func policyUser(ctx context.Context, a auth.Context) identity.User {
	u := a.EffectiveUser
	// Source feature/workspace/resource gates use identity, not consent authority.
	_ = ctx
	return u
}
func (p *sharedPolicy) Feature(ctx context.Context, a auth.Context, cap string) error {
	var need access.Capability
	switch cap {
	case "view":
		need = access.View
	case "edit":
		need = access.Edit
	case "admin":
		need = access.Admin
	default:
		return forbidden("unknown connection capability")
	}
	return p.grants.CheckGlobal(ctx, policyUser(ctx, a), access.Connections, need, "Connections feature access required")
}
func (p *sharedPolicy) Workspace(ctx context.Context, a auth.Context, ws string, role auth.Role) error {
	return p.roles.Check(ctx, policyUser(ctx, a), ws, role)
}
func (p *sharedPolicy) Enforced(ctx context.Context, id string) (bool, error) {
	return p.authority.Enforced(ctx, id)
}
func (p *sharedPolicy) Authorize(ctx context.Context, a auth.Context, c connectionsrepo.Connection, op string) error {
	return p.authority.Check(ctx, c, a.EffectiveUser.ID, op)
}
func (p *sharedPolicy) OwnerPrivate(ctx context.Context) (bool, error) {
	var raw string
	e := p.pool.Reader.QueryRowContext(ctx, "SELECT value_json FROM settings WHERE key='connections.owner_private'").Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, internal("read connection owner setting failed")
	}
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return false, internal("connection owner setting contains invalid JSON")
	}
	private, _ := v.(bool)
	return private, nil
}
func (p *sharedPolicy) InitializeOwner(ctx context.Context, a auth.Context, c connectionsrepo.Connection, ops []string) error {
	actor := access.AccessActor{RealUserID: a.RealUser.ID}
	if actor.RealUserID == "" {
		actor.RealUserID = a.EffectiveUser.ID
	}
	if actor.RealUserID != a.EffectiveUser.ID {
		id := a.EffectiveUser.ID
		actor.EffectiveUserID = &id
	}
	_, e := p.resources.InitializeOwnerPolicy(ctx, access.Connection, c.ID, a.EffectiveUser.ID, ops, ops, actor)
	return e
}
