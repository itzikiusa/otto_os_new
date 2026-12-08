package accesshttp

import (
	"slices"

	"otto/internal/access"
	"otto/internal/identity"
)

func ptrEqual(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func ruleEqual(a, b access.AccessRule) bool {
	return a.ID == b.ID && a.SubjectKind == b.SubjectKind && a.SubjectID == b.SubjectID && a.Effect == b.Effect && slices.Equal(a.Operations, b.Operations) && slices.Equal(a.GrantableOperations, b.GrantableOperations) && ptrEqual(a.CredentialConnectionID, b.CredentialConnectionID) && (a.Children == nil && b.Children == nil || a.Children != nil && b.Children != nil && slices.Equal(*a.Children, *b.Children))
}
func includes(rules []access.AccessRule, r access.AccessRule) bool {
	for _, old := range rules {
		if ruleEqual(old, r) {
			return true
		}
	}
	return false
}
func applies(r access.AccessRule, u identity.User, groups []string) bool {
	if r.SubjectKind == access.SubjectUser {
		return r.SubjectID == u.ID
	}
	return slices.Contains(groups, r.SubjectID)
}
func covers(r access.AccessRule, child *string) bool {
	return r.Children == nil || child != nil && slices.Contains(*r.Children, *child)
}
func validateDelegation(u identity.User, groups []string, old, next access.AccessPolicy) error {
	if u.Disabled {
		return forbidden("account disabled")
	}
	if u.IsRoot {
		return nil
	}
	deny := forbidden("change exceeds your delegated access authority")
	if old.Mode != next.Mode || old.Kind != next.Kind || old.ResourceID != next.ResourceID {
		return deny
	}
	changed := []access.AccessRule{}
	for _, r := range old.Rules {
		if !includes(next.Rules, r) {
			changed = append(changed, r)
		}
	}
	for _, r := range next.Rules {
		if !includes(old.Rules, r) {
			changed = append(changed, r)
		}
	}
	for _, r := range changed {
		if applies(r, u, groups) || len(r.GrantableOperations) != 0 {
			return deny
		}
		if includes(old.Rules, r) && r.Effect == access.Deny {
			return deny
		}
		if r.CredentialConnectionID != nil {
			found := false
			for _, o := range old.Rules {
				if o.ID == r.ID && ptrEqual(o.CredentialConnectionID, r.CredentialConnectionID) {
					found = true
				}
			}
			if !found {
				return deny
			}
		}
		scopes := []*string{nil}
		if r.Children != nil {
			scopes = []*string{}
			for i := range *r.Children {
				scopes = append(scopes, &(*r.Children)[i])
			}
		}
		for _, child := range scopes {
			for _, op := range r.Operations {
				authority, restricted := false, false
				for _, o := range old.Rules {
					if !applies(o, u, groups) {
						continue
					}
					if covers(o, child) && o.Effect == access.Allow && slices.Contains(o.GrantableOperations, op) {
						authority = true
					}
					if o.Effect == access.Deny && (covers(o, child) || child == nil) && (slices.Contains(o.Operations, op) || slices.Contains(o.Operations, "manage_access") || slices.Contains(o.Operations, "discover")) {
						restricted = true
					}
				}
				if !authority || restricted {
					return deny
				}
			}
		}
	}
	return nil
}
