package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

type RoleChecker struct{ pool *state.Store }

func NewRoleChecker(pool *state.Store) *RoleChecker { return &RoleChecker{pool} }
func (r *RoleChecker) RoleOf(ctx context.Context, user identity.User, workspace string) (*auth.Role, error) {
	if user.IsRoot {
		v := auth.Admin
		return &v, nil
	}
	if workspace == "scratch" {
		v := auth.Editor
		return &v, nil
	}
	var raw string
	e := r.pool.Reader.QueryRowContext(ctx, "SELECT role FROM workspace_members WHERE workspace_id = ? AND user_id = ?", workspace, user.ID).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("role", e)
	}
	switch auth.Role(raw) {
	case auth.Viewer, auth.Editor, auth.Admin:
		v := auth.Role(raw)
		return &v, nil
	}
	return nil, nil
}
func (r *RoleChecker) Check(ctx context.Context, user identity.User, workspace string, min auth.Role) error {
	role, e := r.RoleOf(ctx, user, workspace)
	if e != nil {
		return e
	}
	if role == nil {
		return core.Error{Kind: core.Forbidden, Detail: "not a member of this workspace"}
	}
	if CapabilityForRole(*role) >= CapabilityForRole(min) {
		return nil
	}
	return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("requires at least %s role in this workspace", min)}
}

type WorkspaceRoleChecker interface {
	Check(context.Context, identity.User, string, auth.Role) error
}

func SessionOwnerOrAdmin(ctx context.Context, roles WorkspaceRoleChecker, user identity.User, workspace, creator string) bool {
	return user.IsRoot || user.ID == creator || roles.Check(ctx, user, workspace, auth.Admin) == nil
}
