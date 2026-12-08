package sessionmanager

import (
	"context"
	"log/slog"

	"otto/internal/chronotime"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

func (m *Manager) prepareMCP(ctx context.Context, spec *pty.CommandSpec, row sessionmodel.Session) error {
	if m.options.MCP == nil {
		return nil
	}
	m.mu.Lock()
	live := make([]string, 0, len(m.sessions))
	for id, s := range m.sessions {
		if s.handle != nil || nativeAliveLocked(s) {
			live = append(live, id)
		}
	}
	m.mu.Unlock()
	injection, e := m.options.MCP.Prepare(ctx, row, live)
	if e != nil {
		return e
	}
	spec.Args = append(spec.Args, injection.Args...)
	spec.Env = append(spec.Env, injection.Env...)
	return nil
}

// Retirement owns cleanup even if its initiating HTTP request was cancelled.
// A superseded observer never calls this for a replacement generation.
func (m *Manager) retireCredentials(ctx context.Context, row sessionmodel.Session) {
	ctx = context.WithoutCancel(ctx)
	var e error
	if m.options.MCP != nil {
		e = m.options.MCP.Cleanup(ctx, row.CreatedBy, row.ID)
	} else if m.options.Auth != nil {
		_, e = m.options.Auth.RevokeSessionTokens(ctx, row.CreatedBy, row.ID)
	}
	if e != nil {
		slog.Warn("revoke retired session credentials", "session", row.ID, "error", e)
	}
}
func (m *Manager) expireOrphanedCredentials(ctx context.Context, keep []string) {
	if m.options.Auth == nil {
		return
	}
	if _, e := m.options.Auth.ExpireManagedSessionTokensExcept(ctx, keep); e != nil {
		slog.Warn("boot credential sweep (managed)", "error", e)
	}
	// This is the source managed-ownership migration boundary, never a wall-clock
	// heuristic: new human tokens with similar labels must remain untouched.
	cutover, e := chronotime.ParseRFC3339("2026-09-23T00:00:00Z")
	if e != nil {
		panic(e)
	}
	if _, e = m.options.Auth.ExpireLegacySessionLabelTokens(ctx, cutover); e != nil {
		slog.Warn("boot credential sweep (legacy)", "error", e)
	}
}
