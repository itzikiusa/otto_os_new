package access

import (
	"context"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

func result(allowed bool, reason string, ids []string, mode AccessMode) AccessDecision {
	return AccessDecision{allowed, reason, stringsOrEmpty(ids), mode}
}
func EvaluatePolicy(user string, isRoot, disabled bool, groups []string, p AccessPolicy, resource ResourceRef, operation string) (AccessDecision, error) {
	if e := ValidateOperation(resource.Kind, operation); e != nil {
		return AccessDecision{}, e
	}
	if e := ValidatePolicy(p); e != nil {
		return AccessDecision{}, e
	}
	if p.Kind != resource.Kind || p.ResourceID != resource.ID {
		return AccessDecision{}, invalid("policy and evaluated resource do not match")
	}
	if disabled {
		return result(false, "user_disabled", nil, p.Mode), nil
	}
	if isRoot {
		return result(true, "root", nil, p.Mode), nil
	}
	if p.Mode == Legacy {
		return result(true, "legacy_access", nil, Legacy), nil
	}
	var requested AccessDecision
	if operation == "discover" && resource.Child == nil {
		requested = parentDiscovery(user, groups, p, resource)
	} else {
		requested = operationDecision(user, groups, p, resource, operation)
	}
	if operation == "discover" || !requested.Allowed {
		return requested, nil
	}
	var discover AccessDecision
	if resource.Child != nil {
		discover = operationDecision(user, groups, p, resource, "discover")
	} else {
		discover = unscopedDecision(user, groups, p, "discover")
	}
	if discover.Allowed {
		return requested, nil
	}
	return result(false, "discover_required", discover.MatchedRuleIDs, p.Mode), nil
}
func subjectMatches(r AccessRule, user string, groups []string) bool {
	if r.SubjectKind == SubjectUser {
		return r.SubjectID == user
	}
	return contains(groups, r.SubjectID)
}
func collect(p AccessPolicy, applies func(AccessRule) bool) AccessDecision {
	allow, deny := []string{}, []string{}
	for _, r := range p.Rules {
		if applies(r) {
			if r.Effect == Allow {
				allow = append(allow, r.ID)
			} else {
				deny = append(deny, r.ID)
			}
		}
	}
	if len(deny) > 0 {
		return result(false, "explicit_deny", deny, p.Mode)
	}
	if len(allow) > 0 {
		return result(true, "explicit_allow", allow, p.Mode)
	}
	return result(false, "no_matching_allow", nil, p.Mode)
}
func operationDecision(user string, groups []string, p AccessPolicy, resource ResourceRef, op string) AccessDecision {
	return collect(p, func(r AccessRule) bool {
		if !subjectMatches(r, user, groups) || !contains(r.Operations, op) {
			return false
		}
		if resource.Child != nil {
			if r.Children == nil {
				return true
			}
			return contains(*r.Children, *resource.Child)
		}
		return r.Children == nil || r.Effect == Deny
	})
}
func unscopedDecision(user string, groups []string, p AccessPolicy, op string) AccessDecision {
	return collect(p, func(r AccessRule) bool {
		return subjectMatches(r, user, groups) && contains(r.Operations, op) && r.Children == nil
	})
}
func extendUnique(target []string, values []string) []string {
	for _, v := range values {
		if !contains(target, v) {
			target = append(target, v)
		}
	}
	return target
}
func parentDiscovery(user string, groups []string, p AccessPolicy, resource ResourceRef) AccessDecision {
	unrestricted := unscopedDecision(user, groups, p, "discover")
	if unrestricted.Reason == "explicit_deny" || unrestricted.Allowed {
		return unrestricted
	}
	candidates := []string{}
	for _, r := range p.Rules {
		if r.Effect == Allow && subjectMatches(r, user, groups) && contains(r.Operations, "discover") && r.Children != nil {
			candidates = extendUnique(candidates, *r.Children)
		}
	}
	allows, denies := []string{}, []string{}
	for _, child := range candidates {
		c := resource
		c.Child = &child
		d := operationDecision(user, groups, p, c, "discover")
		if d.Allowed {
			allows = extendUnique(allows, d.MatchedRuleIDs)
		} else if d.Reason == "explicit_deny" {
			denies = extendUnique(denies, d.MatchedRuleIDs)
		}
	}
	if len(allows) > 0 {
		return result(true, "explicit_allow", allows, p.Mode)
	}
	if len(denies) > 0 {
		return result(false, "explicit_deny", denies, p.Mode)
	}
	return result(false, "no_matching_allow", nil, p.Mode)
}

type ResourceAccess struct{ repo *ResourceAccessRepo }

func NewResourceAccess(pool *state.Store) *ResourceAccess {
	return &ResourceAccess{NewResourceAccessRepo(pool)}
}
func (r *ResourceAccess) Evaluate(ctx context.Context, user identity.User, resource ResourceRef, operation string) (AccessDecision, error) {
	if e := ValidateOperation(resource.Kind, operation); e != nil {
		return AccessDecision{}, e
	}
	p, e := r.repo.GetLivePolicy(ctx, resource.Kind, resource.ID)
	if e != nil {
		return AccessDecision{}, e
	}
	groups, e := r.repo.GroupsForUser(ctx, user.ID)
	if e != nil {
		return AccessDecision{}, e
	}
	return EvaluatePolicy(user.ID, user.IsRoot, user.Disabled, groups, p, resource, operation)
}
func (r *ResourceAccess) Check(ctx context.Context, user identity.User, resource ResourceRef, operation string) error {
	d, e := r.Evaluate(ctx, user, resource, operation)
	if e != nil {
		return e
	}
	if !d.Allowed {
		return core.Error{Kind: core.Forbidden, Detail: d.Reason}
	}
	return nil
}
func (r *ResourceAccess) Preview(ctx context.Context, user identity.User, p AccessPolicy, resource ResourceRef, operation string) (AccessDecision, error) {
	groups, e := r.repo.GroupsForUser(ctx, user.ID)
	if e != nil {
		return AccessDecision{}, e
	}
	return EvaluatePolicy(user.ID, user.IsRoot, user.Disabled, groups, p, resource, operation)
}
