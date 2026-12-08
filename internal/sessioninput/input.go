// Package sessioninput holds the source server's shared session-input authority.
// It borrows the Store and manager; it starts no background tasks.
package sessioninput

import (
	"context"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

// CheckUser re-reads identity and workspace authority at the actual write
// boundary. Owning a session alone never grants permission to type into it.
func CheckUser(ctx context.Context, store *state.Store, userID string, session sessionmodel.Session) error {
	user, e := identity.New(store).Get(ctx, userID)
	if e != nil {
		return e
	}
	if user.Disabled {
		return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	role, e := access.NewRoleChecker(store).RoleOf(ctx, user, session.WorkspaceID)
	if e != nil {
		return e
	}
	if role == nil || (*role != auth.Editor && *role != auth.Admin) {
		return core.Error{Kind: core.Forbidden, Detail: "workspace Editor access is required for session input"}
	}
	if !user.IsRoot && user.ID != session.CreatedBy && *role != auth.Admin {
		return core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"}
	}
	return resourceaccess.New(store).Check(ctx, user, session)
}
