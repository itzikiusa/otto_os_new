package sessionmanager

import (
	"context"
	"encoding/json"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

type turnAttention struct {
	handle               *pty.Handle
	spawn, output, input uint64
	outputAt, idleAt     time.Time
	confirm              uint64
}

// The source monitor's notice blacklist is intentionally narrower than the
// general sidebar foreground policy. Agent completion is independent of notices.
func turnAttentionWanted(row sessionmodel.Session) bool {
	if row.Kind != sessionmodel.Agent || row.Provider == "shell" {
		return false
	}
	var source string
	_ = json.Unmarshal(metadata(row.Meta)["source"], &source)
	switch source {
	case "channel", "insights", "workflow", "review", "skilleval", "skillreview", "product-analysis", "swarm", "canvas_assist", "mockup_assist", "db_assist", "browser_summarize", "assistant":
		return false
	}
	return true
}

func (m *Manager) confirmTurnAttention(ctx context.Context, id string, slot *sessionState, watch *statusWatch, now time.Time) {
	pending := watch.pending
	if pending == nil || !idleElapsedAtLeast(now, pending.idleAt, pending.confirm) || ctx.Err() != nil {
		return
	}
	probe := m.options.turnProbe
	if probe == nil {
		probe = probeTurnTree
	}
	if probe(ctx, pending.handle) != turnQuiet {
		// The reference monitor checks once: busy or unknown is no confirmed
		// turn end. Only fresh output can arm another confirmation.
		watch.pending, watch.worked = nil, false
		return
	}
	if !slot.lifecycle.TryLock() {
		return
	}
	defer slot.lifecycle.Unlock()
	m.mu.Lock()
	valid := m.sessions[id] == slot && !slot.removed && slot.handle == pending.handle && slot.inputEpoch == pending.input
	m.mu.Unlock()
	if !valid || ctx.Err() != nil || m.shuttingDown.Load() || pending.handle.HasExited() ||
		pending.handle.SpawnSeq() != pending.spawn || pending.handle.OutputRevision() != pending.output || !pending.handle.LastOutputAt().Equal(pending.outputAt) || watch.pending != pending {
		watch.pending = nil
		return
	}
	row, err := m.repo.Get(ctx, id)
	if err != nil || row.Status != sessionmodel.Idle || !turnAttentionWanted(row) || ctx.Err() != nil {
		return
	}
	// Final input/output fences follow the database read as well: input does not
	// acquire lifecycle and may have arrived while storage was busy.
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[id] != slot || slot.removed || slot.handle != pending.handle || slot.inputEpoch != pending.input ||
		ctx.Err() != nil || m.shuttingDown.Load() || pending.handle.HasExited() || pending.handle.OutputRevision() != pending.output || !pending.handle.LastOutputAt().Equal(pending.outputAt) {
		return
	}
	if _, err := m.events.Publish(events.SessionAttention{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Reason: "turn_end"}); err == nil {
		watch.pending, watch.worked = nil, false
	}
}
