package sessionmcp

import (
	"context"
	"otto/internal/core"
)

// Retirement is owned teardown, not new execution. The manager calls it after
// killing a nonheld generation even when the daemon/request was canceled. Keep
// its borrowed Auth/Store available until durable revocation finishes; Close
// fences new cleanup and joins the same workers before those dependencies close.
// Held generations do not call Cleanup during handoff, so Close itself still
// preserves their credentials exactly as the source does.
func (s *Service) admitCleanup(caller context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "session MCP service is closed"}
	}
	s.workers.Add(1)
	s.mu.Unlock()
	return context.WithoutCancel(caller), s.workers.Done, nil
}
