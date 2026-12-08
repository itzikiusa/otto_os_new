//go:build darwin || linux

package sessionmanager

import (
	"context"
	"strconv"

	"otto/internal/events"
)

// Caller owns the admitted writer and Manager.mu. Every repository transaction
// in the caller has committed before this helper runs. One scope may commit
// several projection rows; it invalidates their final authoritative revision.
// Snapshot reads never call this helper. No prompt, body, answer, RPC ID or
// inferred attention is included; receivers refetch their authorized snapshot.
func (m *Manager) publishNativeControlLocked(ctx context.Context, id string, s *sessionState, g *nativeGeneration) {
	if ctx.Err() != nil || m.shuttingDown.Load() || m.events == nil || m.sessions[id] != s || !nativeAliveLocked(s) || s.native != g || s.nativeEpoch != g.epoch {
		return
	}
	state, e := m.repo.NativeState(ctx, id)
	if e != nil || state.Epoch != g.epoch || state.Revision <= g.lastControlRevision {
		return
	}
	row, e := m.repo.Get(ctx, id)
	if e != nil || !isNativeSession(row) {
		return
	}
	// The ordinary bus is best-effort. Record the attempt even if no socket is
	// currently subscribed; hydration/reconnect obtains state via a fresh GET.
	g.lastControlRevision = state.Revision
	m.publish(events.SessionControlChanged{SessionID: id, WorkspaceID: row.WorkspaceID, Epoch: strconv.FormatUint(state.Epoch, 10), Revision: strconv.FormatUint(state.Revision, 10)})
}
