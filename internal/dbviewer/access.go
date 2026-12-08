package dbviewer

import (
	"context"
	"fmt"
	"strings"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/identity"
	"otto/internal/state"
)

// dbAccess is shared by HTTP, query, MCP, widgets and assistant paths. All user
// IDs arrive from authenticated adapters; a caller's cached User is never proof
// that the current account, feature grant or workspace membership still exists.
type dbAccess struct {
	policies  *access.ResourceAccessRepo
	users     *identity.Repo
	grants    *access.GrantsRepo
	roles     *access.RoleChecker
	resources *access.ResourceAccess
}

func newDBAccess(pool *state.Store) *dbAccess {
	return &dbAccess{access.NewResourceAccessRepo(pool), identity.New(pool), access.NewGrantsRepo(pool), access.NewRoleChecker(pool), access.NewResourceAccess(pool)}
}
func accessTarget(connection string, child *string) access.ResourceRef {
	if child != nil && *child == "" {
		child = nil
	}
	return access.ResourceRef{Kind: access.Connection, ID: connection, Child: child}
}
func accessChild(node *string) *string {
	scope := model.ParseScope(node)
	if scope == nil {
		return nil
	}
	v := scope.Child()
	return &v
}
func canonicalNode(node *string) *string {
	scope := model.ParseScope(node)
	if scope == nil {
		return nil
	}
	v := scope.Node()
	return &v
}
func (a *dbAccess) policy(ctx context.Context, id string) (access.AccessPolicy, error) {
	return a.policies.GetPolicy(ctx, access.Connection, id)
}
func (a *dbAccess) currentUser(ctx context.Context, connection connectionsrepo.Connection, id string) (identity.User, error) {
	user, e := a.users.Get(ctx, id)
	if e != nil {
		return user, e
	}
	if user.Disabled {
		return user, core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	if e = a.grants.CheckGlobal(ctx, user, access.Database, access.View, "Database feature access required"); e != nil {
		return user, e
	}
	if connection.WorkspaceID != nil {
		role, e := a.roles.RoleOf(ctx, user, *connection.WorkspaceID)
		if e != nil {
			return user, e
		}
		if role == nil {
			return user, core.Error{Kind: core.NotFound, Detail: "connection"}
		}
	}
	return user, nil
}
func (a *dbAccess) checkWith(ctx context.Context, c connectionsrepo.Connection, p access.AccessPolicy, user string, child *string, operation string) error {
	if p.Mode == access.Legacy {
		return nil
	}
	current, e := a.currentUser(ctx, c, user)
	if e != nil {
		return e
	}
	return a.checkLoadedUser(ctx, c, current, child, operation)
}
func (a *dbAccess) checkLoadedUser(ctx context.Context, c connectionsrepo.Connection, user identity.User, child *string, operation string) error {
	d, e := a.resources.Evaluate(ctx, user, accessTarget(c.ID, nil), "discover")
	if e != nil {
		return e
	}
	if !d.Allowed {
		return core.Error{Kind: core.NotFound, Detail: "connection"}
	}
	return a.resources.Check(ctx, user, accessTarget(c.ID, child), operation)
}
func (a *dbAccess) checkMany(ctx context.Context, c connectionsrepo.Connection, p access.AccessPolicy, user string, children []*string, operation string) ([]bool, error) {
	out := make([]bool, len(children))
	if p.Mode == access.Legacy {
		for i := range out {
			out[i] = true
		}
		return out, nil
	}
	current, e := a.currentUser(ctx, c, user)
	if e != nil {
		return out, nil
	}
	d, e := a.resources.Evaluate(ctx, current, accessTarget(c.ID, nil), "discover")
	if e != nil {
		return nil, e
	}
	if !d.Allowed {
		return out, nil
	}
	for i, child := range children {
		out[i] = a.resources.Check(ctx, current, accessTarget(c.ID, child), operation) == nil
	}
	return out, nil
}

type credentialSelection struct {
	ID    string
	Scope *string
}

func (a *dbAccess) credentialProfileWith(ctx context.Context, c connectionsrepo.Connection, p access.AccessPolicy, user string, child *string, operation string) (credentialSelection, error) {
	if p.Mode == access.Legacy {
		return credentialSelection{ID: c.ID}, nil
	}
	current, e := a.currentUser(ctx, c, user)
	if e != nil {
		return credentialSelection{}, e
	}
	if e = a.checkLoadedUser(ctx, c, current, child, operation); e != nil {
		return credentialSelection{}, e
	}
	decision, e := a.resources.Evaluate(ctx, current, accessTarget(c.ID, child), operation)
	if e != nil {
		return credentialSelection{}, e
	}
	matched := make(map[string]bool, len(decision.MatchedRuleIDs))
	for _, id := range decision.MatchedRuleIDs {
		matched[id] = true
	}
	profiles := map[string]bool{}
	for _, rule := range p.Rules {
		if rule.Effect == access.Allow && matched[rule.ID] {
			id := c.ID
			if rule.CredentialConnectionID != nil {
				id = *rule.CredentialConnectionID
			}
			profiles[id] = true
		}
	}
	if len(profiles) > 1 {
		return credentialSelection{}, nativeScopeError("matching access rules select conflicting credential profiles")
	}
	id := c.ID
	for profile := range profiles {
		id = profile
	}
	childText := ""
	if child != nil {
		childText = *child
	}
	scope := fmt.Sprintf("%s:%d:%s:%s:%s", current.ID, p.Revision, operation, childText, strings.Join(decision.MatchedRuleIDs, ","))
	return credentialSelection{ID: id, Scope: &scope}, nil
}
func nativeScopeError(reason string) error {
	return core.Error{Kind: core.Forbidden, Detail: "native_scope_required: " + reason + "; configure an administrator-provisioned restricted credential profile"}
}
