package agentrun

import (
	"context"
	"otto/internal/identity"
	"otto/internal/workspaces"
)

// RunOwnedChatTurn preserves chat reply-file validation and joins this exact
// worker's startup and original process retirement before releasing callbacks.
// Startup and native retirement may remain unbounded; a deadline is not proof.
func (s *Service) RunOwnedChatTurn(ctx context.Context, ws workspaces.Workspace, user identity.User, req TurnRequest) (TurnResult, error) {
	req.captureRetirement = true
	return s.runChatTurnOwned(ctx, ws, user, req, false, true)
}
