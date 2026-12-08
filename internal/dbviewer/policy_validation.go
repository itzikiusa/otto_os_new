package dbviewer

import (
	"context"
	"errors"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/identity"
)

// ValidateAccessPolicy probes native readiness before activation. Runtime
// authorization repeats the ceiling: this result is never cached as a grant.
func (s *Service) ValidateAccessPolicy(ctx context.Context, candidate access.AccessPolicy, actorUser string) error {
	if candidate.Mode != access.Enforced {
		return nil
	}
	if e := access.ValidatePolicy(candidate); e != nil {
		return e
	}
	actor, e := s.access.users.Get(ctx, actorUser)
	if e != nil {
		return e
	}
	if !actor.IsRoot || actor.Disabled {
		return core.Error{Kind: core.Forbidden, Detail: "root must verify native credential setup before enforcing connection access"}
	}
	logical, e := s.connections.Get(ctx, candidate.ResourceID)
	if e != nil {
		return e
	}
	engine, browsable := engineForKind(logical.Kind)
	if !browsable {
		return nil
	}
	type pair struct{ user, source string }
	checked := map[pair]bool{}
	for _, rule := range candidate.Rules {
		if rule.Effect != access.Allow {
			continue
		}
		scripts := false
		for _, op := range rule.Operations {
			switch op {
			case "db_query", "db_data", "db_schema", "change_execute":
				scripts = true
			}
		}
		if !scripts {
			continue
		}
		subjects := []string{rule.SubjectID}
		if rule.SubjectKind == access.SubjectGroup {
			subjects, e = s.access.policies.GroupMembers(ctx, rule.SubjectID)
			if e != nil {
				return e
			}
		}
		source := logical.ID
		if rule.CredentialConnectionID != nil {
			source = *rule.CredentialConnectionID
		}
		profile, e := s.connections.Get(ctx, source)
		if e != nil {
			return e
		}
		if e = requireCompatibleCredential(logical, profile); e != nil {
			var typed core.Error
			if errors.As(e, &typed) && typed.Kind == core.Forbidden {
				return nativeScopeError("credential profile differs from the logical endpoint, database, TLS or SSH configuration")
			}
			return e
		}
		for _, subject := range subjects {
			key := pair{subject, source}
			if checked[key] {
				continue
			}
			checked[key] = true
			user, e := s.access.users.Get(ctx, subject)
			if e != nil {
				return e
			}
			if user.IsRoot || user.Disabled || user.ID == logical.CreatedBy && source == logical.ID {
				continue
			}
			if engine != model.Mysql && engine != model.Postgres {
				return nativeScopeError("restricted script execution is unsupported for this engine")
			}
			if e = s.validateSubjectNative(ctx, candidate, logical, source, actorUser, user); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *Service) validateSubjectNative(ctx context.Context, candidate access.AccessPolicy, logical connectionsrepo.Connection, source, actor string, user identity.User) error {
	r, e := s.resolve(ctx, source, actor, nil, "configure", false)
	if e != nil {
		return e
	}
	defer r.release()
	grants, e := r.driver.NativeGrants(ctx, r.config)
	if e != nil {
		return e
	}
	for _, grant := range grants {
		resource := accessTarget(logical.ID, &grant.Child)
		permission, e := s.access.resources.Preview(ctx, user, candidate, resource, grant.Operation)
		if e != nil {
			return e
		}
		matched := map[string]bool{}
		for _, id := range permission.MatchedRuleIDs {
			matched[id] = true
		}
		profiles := map[string]bool{}
		for _, rule := range candidate.Rules {
			if rule.Effect == access.Allow && matched[rule.ID] {
				profile := logical.ID
				if rule.CredentialConnectionID != nil {
					profile = *rule.CredentialConnectionID
				}
				profiles[profile] = true
			}
		}
		if len(profiles) > 1 {
			return nativeScopeError("candidate rules select conflicting credential profiles")
		}
		if !permission.Allowed {
			change, e := s.access.resources.Preview(ctx, user, candidate, resource, "change_execute")
			if e != nil {
				return e
			}
			if permission.Reason == "explicit_deny" || !change.Allowed {
				return nativeScopeError("native credential privileges exceed a candidate user's effective scope")
			}
		}
	}
	return nil
}
