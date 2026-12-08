package dbviewer

import (
	"context"
	"encoding/json"
	"fmt"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

func (s *Service) currentScopeSnapshot(ctx context.Context, snap accessSnapshot, user string, child *string, operation string) (*string, error) {
	logical := snap.connection
	selection, e := s.access.credentialProfileWith(ctx, logical, snap.policy, user, child, operation)
	if e != nil {
		return nil, e
	}
	if selection.Scope == nil {
		return nil, nil
	}
	profile := logical
	if selection.ID != logical.ID {
		profile, e = s.connections.Get(ctx, selection.ID)
		if e != nil {
			return nil, e
		}
	}
	var secret *string
	if profile.SecretRef != nil {
		secret, e = s.secrets.get(*profile.SecretRef, false)
		if e != nil {
			return nil, e
		}
	}
	parsed, e := dbconfig.Parse(profile, secret)
	if e != nil {
		return nil, e
	}
	if e = s.resolveTLSClientKey(&parsed, false); e != nil {
		return nil, e
	}
	scope := fmt.Sprintf("%s:%s:%s:%t", *selection.Scope, model.FromConfig(parsed.Config).CacheKey(), logical.Environment.String(), logical.ReadOnly)
	return &scope, nil
}
func scopeChanged() error {
	return core.Error{Kind: core.Forbidden, Detail: "connection authorization or credentials changed during execution"}
}
func (s *Service) checkResolvedScopeSnapshot(ctx context.Context, snap accessSnapshot, user string, node *string, operation string, r *resolved) error {
	current, e := s.currentScopeSnapshot(ctx, snap, user, accessChild(node), operation)
	if e != nil {
		return e
	}
	var old *string
	var value string
	if json.Unmarshal(r.config.Params["__access_scope"], &value) == nil {
		old = &value
	}
	if (current == nil) != (old == nil) || current != nil && *current != *old {
		return scopeChanged()
	}
	return nil
}
func (s *Service) queryEligibleSnapshot(ctx context.Context, snap accessSnapshot, user string, req model.QueryRequest, r *resolved) error {
	if snap.policy.Mode != access.Enforced {
		if r.config.Params["__access_scope"] != nil {
			return scopeChanged()
		}
		return nil
	}
	if e := s.executionAccessSnapshot(ctx, snap, user, req); e != nil {
		return e
	}
	return s.checkResolvedScopeSnapshot(ctx, snap, user, req.Node, "db_query", r)
}
func (s *Service) queryEligible(ctx context.Context, id, user string, req model.QueryRequest, r *resolved) error {
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return e
	}
	return s.queryEligibleSnapshot(ctx, snap, user, req, r)
}
