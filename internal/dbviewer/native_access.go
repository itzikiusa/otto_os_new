package dbviewer

import (
	"context"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func (a *dbAccess) verifyNative(ctx context.Context, c connectionsrepo.Connection, p access.AccessPolicy, userID, profileID string, driver model.Driver, cfg model.Config) error {
	if p.Mode != access.Enforced {
		return nil
	}
	user, e := a.currentUser(ctx, c, userID)
	if e != nil {
		return e
	}
	if user.IsRoot || user.ID == c.CreatedBy && profileID == c.ID {
		return nil
	}
	grants, e := model.RunWithLifecycle(ctx, cfg, func(run context.Context) ([]model.NativeGrant, error) { return driver.NativeGrants(run, cfg) })
	if e != nil {
		return e
	}
	for _, grant := range grants {
		decision, e := a.resources.Evaluate(ctx, user, accessTarget(c.ID, &grant.Child), grant.Operation)
		if e != nil {
			return e
		}
		if !decision.Allowed {
			return nativeScopeError("credential privileges exceed the caller's current database/operation scope")
		}
	}
	return nil
}
func (a *dbAccess) requireLocalPathUser(ctx context.Context, c connectionsrepo.Connection, userID string) error {
	user, e := a.currentUser(ctx, c, userID)
	if e != nil {
		return e
	}
	if !user.IsRoot {
		return core.Error{Kind: core.Forbidden, Detail: "Only the root user can read or write files on the Otto host computer; use the browser export or file upload instead"}
	}
	return nil
}
