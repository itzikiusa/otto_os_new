package agentrun

import (
	"context"
	"otto/internal/identity"
	"otto/internal/workspaces"
)

// RunOwnedSessionTurnWith keeps the caller's run state and callbacks owned until
// startup, observation and cleanup finish, including after the absolute deadline.
// The existing turn runner still applies every oracle and completion option.
func (s *Service) RunOwnedSessionTurnWith(ctx context.Context, ws workspaces.Workspace, user identity.User, req TurnRequest, opts TurnOptions) (TurnResult, error) {
	opts.dropOnCancel = false
	opts.joinOnDeadline = true
	return s.RunSessionTurnWith(ctx, ws, user, req, opts)
}
