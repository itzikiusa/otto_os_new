package mcp

import (
	"context"
	"otto/internal/access"
	"otto/internal/identity"
	"otto/internal/state"
)

// CallerAccess caches caller-level facts within one request. It must belong to
// the supplied user and must not survive that request. Live resource policy is
// intentionally excluded: final-send checks load a fresh policy separately.
type CallerAccess struct {
	capability   *access.Capability
	groups       []string
	groupsLoaded bool
	memberOf     map[string]bool
}
type ResourceCheck struct {
	Operation string
	Child     *string
}
type ToolLister interface {
	ListForServer(context.Context, string) ([]Tool, error)
}
type ResourceAuthorizer struct {
	resources *access.ResourceAccessRepo
	grants    *access.GrantsRepo
	roles     *access.RoleChecker
	tools     ToolLister
}

func NewResourceAuthorizer(store *state.Store, tools ToolLister) *ResourceAuthorizer {
	return &ResourceAuthorizer{resources: access.NewResourceAccessRepo(store), grants: access.NewGrantsRepo(store), roles: access.NewRoleChecker(store), tools: tools}
}
func (a *ResourceAuthorizer) ResourceAllowed(ctx context.Context, server ServerDetail, user identity.User, operation string, child *string) (bool, error) {
	policy, err := a.resources.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		return false, err
	}
	answers, err := a.AllowedUnder(ctx, &CallerAccess{}, policy, server, user, []ResourceCheck{{Operation: operation, Child: child}})
	if err != nil {
		return false, err
	}
	return answers[0], nil
}
func (a *ResourceAuthorizer) AllowedUnder(ctx context.Context, caller *CallerAccess, policy access.AccessPolicy, server ServerDetail, user identity.User, checks []ResourceCheck) ([]bool, error) {
	return a.AllowedInWorkspace(ctx, caller, policy, server, user, server.WorkspaceID, checks)
}

// AllowedInWorkspace evaluates the original server's policy after the caller
// has verified that workspace reaches it.
func (a *ResourceAuthorizer) AllowedInWorkspace(ctx context.Context, caller *CallerAccess, policy access.AccessPolicy, server ServerDetail, user identity.User, workspace string, checks []ResourceCheck) ([]bool, error) {
	out := make([]bool, len(checks))
	// Source Legacy grants every operation for an enabled identity, without
	// feature/workspace queries or validation of arbitrary operation names here.
	if policy.Mode == access.Legacy {
		for i := range out {
			out[i] = !user.Disabled
		}
		return out, nil
	}
	if caller == nil {
		caller = &CallerAccess{}
	}
	if caller.capability == nil {
		capability, err := a.grants.CapabilityOf(ctx, user, access.Mcp)
		if err != nil {
			return nil, err
		}
		caller.capability = &capability
	}
	if *caller.capability < access.View {
		return out, nil
	}
	if caller.memberOf == nil {
		caller.memberOf = map[string]bool{}
	}
	member, known := caller.memberOf[workspace]
	if !known {
		role, err := a.roles.RoleOf(ctx, user, workspace)
		if err != nil {
			return nil, err
		}
		member = role != nil
		caller.memberOf[workspace] = member
	}
	if !member {
		return out, nil
	}
	if !caller.groupsLoaded {
		groups, err := a.resources.GroupsForUser(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		caller.groups = groups
		caller.groupsLoaded = true
	}
	type key struct {
		op, child string
		hasChild  bool
	}
	memo := map[key]bool{}
	for i, check := range checks {
		resource := access.ResourceRef{Kind: access.MCPServer, ID: server.ID, Child: check.Child}
		ops := []string{"discover"}
		if check.Operation != "discover" {
			ops = append(ops, check.Operation)
		}
		allowed := true
		for _, op := range ops {
			k := key{op: op, hasChild: check.Child != nil}
			if check.Child != nil {
				k.child = *check.Child
			}
			verdict, known := memo[k]
			if !known {
				decision, err := access.EvaluatePolicy(user.ID, user.IsRoot, user.Disabled, caller.groups, policy, resource, op)
				if err != nil {
					return nil, err
				}
				verdict = decision.Allowed
				memo[k] = verdict
			}
			if !verdict {
				allowed = false
				break
			}
		}
		out[i] = allowed
	}
	return out, nil
}
func (a *ResourceAuthorizer) VisibleTools(ctx context.Context, server ServerDetail, user identity.User) ([]Tool, error) {
	policy, err := a.resources.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		return nil, err
	}
	return a.VisibleToolsUnder(ctx, &CallerAccess{}, policy, server, user)
}
func (a *ResourceAuthorizer) VisibleToolsUnder(ctx context.Context, caller *CallerAccess, policy access.AccessPolicy, server ServerDetail, user identity.User) ([]Tool, error) {
	return a.VisibleToolsInWorkspace(ctx, caller, policy, server, user, server.WorkspaceID)
}

func (a *ResourceAuthorizer) VisibleToolsInWorkspace(ctx context.Context, caller *CallerAccess, policy access.AccessPolicy, server ServerDetail, user identity.User, workspace string) ([]Tool, error) {
	tools, err := a.tools.ListForServer(ctx, server.ID)
	if err != nil {
		return nil, err
	}
	checks := make([]ResourceCheck, 0, len(tools)*3)
	for i := range tools {
		for _, op := range []string{"discover", "invoke", "configure"} {
			checks = append(checks, ResourceCheck{Operation: op, Child: &tools[i].Name})
		}
	}
	verdicts, err := a.AllowedInWorkspace(ctx, caller, policy, server, user, workspace, checks)
	if err != nil {
		return nil, err
	}
	out := []Tool{}
	for i, tool := range tools {
		if verdicts[i*3] && (verdicts[i*3+1] || verdicts[i*3+2]) {
			out = append(out, tool)
		}
	}
	return out, nil
}
