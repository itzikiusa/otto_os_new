package sessionmanager

import (
	"context"
	"strings"

	"otto/internal/activitymodel"
	"otto/internal/core"
	"otto/internal/pty"
)

// This private context is installed only by the exact retained owner. Ordinary
// prompt/input callers retain their existing transport and authority behavior.
type ownedTurnContextKey struct{}

func (m *Manager) acquireOwnedTurn(ctx context.Context, r *SessionRetirement, live bool) (func(), error) {
	if r == nil || r.manager != m || r.slot == nil || r.original == nil || r.generation == nil {
		return nil, failure(core.Conflict, "original turn capability unavailable")
	}
	if err := r.slot.lifecycle.lockContext(ctx); err != nil {
		return nil, err
	}
	m.mu.Lock()
	same := m.sessions[r.id] == r.slot && !r.slot.removed && r.slot.generation == r.generation && r.slot.nativeEpoch == r.nativeEpoch && r.slot.native == nil
	same = same && (r.slot.handle == r.original || (!live && r.slot.handle == nil))
	m.mu.Unlock()
	if !same || (live && r.original.HasExited()) {
		r.slot.lifecycle.Unlock()
		return nil, failure(core.Conflict, "original turn generation is no longer current")
	}
	return r.slot.lifecycle.Unlock, nil
}

func (m *Manager) OwnedTurnCurrent(ctx context.Context, r *SessionRetirement) error {
	release, err := m.acquireOwnedTurn(ctx, r, false)
	if err != nil {
		return err
	}
	release()
	return nil
}
func (m *Manager) OwnedTurnHandle(ctx context.Context, r *SessionRetirement) (*pty.Handle, error) {
	release, err := m.acquireOwnedTurn(ctx, r, true)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.original, nil
}
func (m *Manager) promptHandle(ctx context.Context, id string) *pty.Handle {
	if r, ok := ctx.Value(ownedTurnContextKey{}).(*SessionRetirement); ok {
		if r == nil || r.id != id {
			return nil
		}
		h, _ := m.OwnedTurnHandle(ctx, r)
		return h
	}
	return m.LiveHandle(id)
}
func (m *Manager) promptSlot(ctx context.Context, id string) *sessionState {
	if r, ok := ctx.Value(ownedTurnContextKey{}).(*SessionRetirement); ok {
		if r == nil || r.manager != m || r.id != id {
			return nil
		}
		return r.slot
	}
	return m.inputSlot(id)
}

// The shared engine owns its ordinary submit mutex, echo/settle protocol and
// deadlines. Physical writes additionally bind the actual original handle;
// lifecycle locks are never held throughout a potentially long TUI wait.
func (m *Manager) SubmitOwnedPrompt(ctx context.Context, r *SessionRetirement, prompt string) bool {
	if m.OwnedTurnCurrent(ctx, r) != nil {
		return false
	}
	ctx = context.WithValue(ctx, ownedTurnContextKey{}, r)
	_, ok := m.SubmitPromptWhile(ctx, r.id, prompt, SubmitOptions{EchoWait: true}, func(ctx context.Context) bool { return m.OwnedTurnCurrent(ctx, r) == nil })
	return ok && m.OwnedTurnCurrent(ctx, r) == nil
}
func (m *Manager) HoldOwnedTurn(ctx context.Context, r *SessionRetirement) (*TurnHold, error) {
	release, err := m.acquireOwnedTurn(ctx, r, true)
	if err != nil {
		return nil, err
	}
	defer release()
	return m.HoldForTurn(r.id), nil
}
func (m *Manager) OwnedActivityArtifact(ctx context.Context, r *SessionRetirement) (*string, error) {
	release, err := m.acquireOwnedTurn(ctx, r, false)
	if err != nil {
		return nil, err
	}
	defer release()
	return m.ActivityArtifact(ctx, r.id), nil
}
func (m *Manager) OwnedTreeActive(ctx context.Context, r *SessionRetirement) (bool, error) {
	release, err := m.acquireOwnedTurn(ctx, r, true)
	if err != nil {
		return false, err
	}
	defer release()
	return m.TreeActive(ctx, r.id), nil
}
func (m *Manager) RecordOwnedUserMessage(ctx context.Context, r *SessionRetirement, text string) error {
	release, err := m.acquireOwnedTurn(ctx, r, false)
	if err != nil {
		return err
	}
	row, err := m.repo.Get(ctx, r.id)
	// Queue admission can backpressure on the shared writer. The captured row
	// supplies original attribution without holding a lifecycle lock while waiting.
	release()
	if err != nil {
		return err
	}
	if text = strings.TrimSpace(text); text != "" {
		m.recordTrail(row.ID, row.WorkspaceID, activitymodel.TrailSourceUser, activitymodel.TrailKindPrompt, activitymodel.TrailLevelInfo, trailClip(text, 200))
	}
	return nil
}
