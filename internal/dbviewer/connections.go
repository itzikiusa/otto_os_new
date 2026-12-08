package dbviewer

import (
	"context"
	"otto/internal/access"
	"otto/internal/connectionsrepo"
)

func (s *Service) GetConnection(ctx context.Context, id string) (connectionsrepo.Connection, error) {
	return s.connections.Get(ctx, id)
}
func (s *Service) IsEnforced(ctx context.Context, id string) (bool, error) {
	policy, e := s.access.policy(ctx, id)
	return policy.Mode == access.Enforced, e
}

func (s *Service) RequireLocalPathAccess(ctx context.Context, id, user string) error {
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return e
	}
	return s.access.requireLocalPathUser(ctx, c, user)
}
