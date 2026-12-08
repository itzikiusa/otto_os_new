package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"sort"
	"time"
)

func IsUserStarted(s sessionmodel.Session) bool {
	if !s.IsForegroundAgent() {
		return false
	}
	obj := metadata(s.Meta)
	work := metadata(obj["work"])
	origin := stringField(work, "origin")
	if raw, ok := work["origin"]; ok && string(raw) != "null" {
		var value string
		if json.Unmarshal(raw, &value) == nil {
			return origin == "manual"
		}
	}
	return true
}
func (m *Manager) PersistenceEnabled(ctx context.Context) bool {
	if m.options.Holders == nil {
		return false
	}
	if m.options.Settings == nil {
		return true
	}
	v, e := m.options.Settings.Get(ctx, SessionPersistenceSetting)
	if e != nil {
		return true
	}
	enabled, ok := v.(bool)
	return !ok || enabled
}
func (m *Manager) spawnPTY(ctx context.Context, row sessionmodel.Session, spec pty.CommandSpec, cols, rows uint16) (*pty.Handle, error) {
	if IsUserStarted(row) && m.PersistenceEnabled(ctx) {
		m.mu.Lock()
		token, ok := m.ingestTokens[row.ID]
		m.mu.Unlock()
		var encodedToken any
		if ok {
			encodedToken = token
		}
		raw, _ := json.Marshal(map[string]any{"session_id": row.ID, "workspace_id": row.WorkspaceID, "provider": row.Provider, "ingest_token": encodedToken})
		if h, e := pty.SpawnHeld(*m.options.Holders, spec, cols, rows, raw); e == nil {
			m.trackHolderChild(h)
			return h, nil
		} else {
			slog.Warn("pty holder unavailable; spawning in-process", "session", row.ID, "error", e)
		}
	}
	return pty.SpawnSized(spec, cols, rows)
}
func (m *Manager) RunsInHolder(id string) bool {
	h := m.LiveHandle(id)
	return h != nil && h.Holder() != nil
}
func (m *Manager) clearDeferred(id string) { m.mu.Lock(); delete(m.deferred, id); m.mu.Unlock() }
func (m *Manager) AdoptHolders(ctx context.Context) []string {
	m.spawnGate.RLock()
	defer m.spawnGate.RUnlock()
	if m.refuse() != nil {
		return nil
	}

	if m.options.Holders == nil {
		return nil
	}
	bySession := make(map[string][]*pty.Handle)
	for _, socket := range m.options.Holders.Sockets() {
		if ctx.Err() != nil {
			break
		}
		h, e := pty.Adopt(socket)
		if e != nil {
			var typed *pty.AdoptError
			if errors.As(e, &typed) && typed.Kind == pty.AdoptStale {
				continue
			}
			_ = pty.TerminateHolder(socket)
			continue
		}
		sid := stringField(metadata(h.Holder().Meta), "session_id")
		if sid == "" {
			_ = h.Close()
			continue
		}
		bySession[sid] = append(bySession[sid], h)
	}
	adopted := []string{}
	for sid, handles := range bySession {
		sort.SliceStable(handles, func(i, j int) bool { return handles[i].Holder().StartedAtMS > handles[j].Holder().StartedAtMS })
		for _, dup := range handles[1:] {
			_ = dup.Close()
		}
		s := m.holdSlot(sid)
		s.lifecycle.Lock()
		ok := m.adoptOneLocked(ctx, sid, handles[0], s)
		s.lifecycle.Unlock()
		m.releaseSlot(s)
		if ok {
			adopted = append(adopted, sid)
		}
	}
	return adopted
}
func (m *Manager) adoptOneLocked(ctx context.Context, id string, h *pty.Handle, s *sessionState) bool {
	if h.HasExited() {
		m.clearDeferred(id)
		_ = h.Close()
		return false
	}
	row, e := m.repo.Get(ctx, id)
	for _, pause := range []time.Duration{100 * time.Millisecond, 500 * time.Millisecond} {
		var typed core.Error
		if e == nil || (errors.As(e, &typed) && typed.Kind == core.NotFound) {
			break
		}
		timer := time.NewTimer(pause)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if ctx.Err() != nil {
			break
		}
		row, e = m.repo.Get(ctx, id)
	}
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) && typed.Kind == core.NotFound {
			m.clearDeferred(id)
			_ = h.Close()
			return false
		}
		m.mu.Lock()
		m.deferred[id] = h.HolderSocket()
		m.mu.Unlock()
		h.Detach()
		_ = h.Close()
		return false
	}
	if row.Archived || !IsUserStarted(row) || m.IsLive(id) {
		m.clearDeferred(id)
		_ = h.Close()
		return false
	}
	token := stringField(metadata(h.Holder().Meta), "ingest_token")
	m.mu.Lock()
	if token != "" {
		m.ingestTokens[id] = token
	}
	s.durable = true
	s.handle = h
	s.generation = &sessionGeneration{}
	s.passive = false
	m.publishGridLocked(s)
	delete(m.deferred, id)
	m.mu.Unlock()
	_ = m.repo.UpdateStatusKeepActivity(ctx, id, sessionmodel.Running)
	m.publish(events.SessionStatus{SessionID: id, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Running})
	m.recordLifecycle(row, "Reattached after a daemon restart (process kept running)")
	m.startObserver(row, h, s, true)
	return true
}
func (m *Manager) adoptDeferredLocked(ctx context.Context, id, socket string, s *sessionState) bool {
	if m.IsLive(id) {
		m.clearDeferred(id)
		return false
	}
	h, e := pty.Adopt(socket)
	if e != nil {
		var typed *pty.AdoptError
		if errors.As(e, &typed) && typed.Kind == pty.AdoptFailed {
			return false
		}
		m.clearDeferred(id)
		return false
	}
	return m.adoptOneLocked(ctx, id, h, s)
}
func (m *Manager) RetryDeferredAdoptions(ctx context.Context) []string {
	m.spawnGate.RLock()
	defer m.spawnGate.RUnlock()
	if m.refuse() != nil {
		return nil
	}

	m.mu.Lock()
	ids := []string{}
	for id := range m.deferred {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	adopted := []string{}
	for _, id := range ids {
		s := m.holdSlot(id)
		s.lifecycle.Lock()
		m.mu.Lock()
		socket := m.deferred[id]
		m.mu.Unlock()
		if socket != "" && m.adoptDeferredLocked(ctx, id, socket, s) {
			adopted = append(adopted, id)
		}
		s.lifecycle.Unlock()
		m.releaseSlot(s)
	}
	return adopted
}

type RestoreSummary struct {
	KeptRunning int `json:"kept_running"`
	Suspended   int `json:"suspended"`
}

func (m *Manager) RestoreAll(ctx context.Context) (RestoreSummary, error) {
	adopted := m.AdoptHolders(ctx)
	keep := append([]string{}, adopted...)
	m.mu.Lock()
	for id := range m.deferred {
		keep = append(keep, id)
	}
	m.mu.Unlock()
	m.expireOrphanedCredentials(ctx, keep)
	pass, e := m.repo.MarkDormantExcept(ctx, keep, chronotime.Now().RFC3339())
	if e != nil {
		return RestoreSummary{}, e
	}
	for _, row := range pass.Suspended {
		m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Reconnectable})
		m.publish(events.SessionMetaUpdated{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Meta: row.Meta})
	}
	for _, row := range pass.Resumable {
		m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Reconnectable})
	}
	return RestoreSummary{len(adopted), len(pass.Suspended)}, nil
}
