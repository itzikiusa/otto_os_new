package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"strings"
	"time"
)

func (m *Manager) ListFiltered(ctx context.Context, scopes []sessionsrepo.Scope, filter sessionsrepo.ListFilter) ([]sessionmodel.Session, error) {
	return m.repo.ListFiltered(ctx, scopes, filter)
}
func (m *Manager) ListByWorkspace(ctx context.Context, workspace string) ([]sessionmodel.Session, error) {
	return m.repo.ListByWorkspace(ctx, workspace)
}
func (m *Manager) ListByWorkspaceForUser(ctx context.Context, workspace, user string) ([]sessionmodel.Session, error) {
	return m.repo.ListByWorkspaceForUser(ctx, workspace, user)
}
func (m *Manager) ListLiveByMeta(ctx context.Context, workspace string, kind *string, key, value string) ([]sessionmodel.Session, error) {
	return m.repo.ListLiveByMeta(ctx, workspace, kind, key, value)
}
func (m *Manager) LiveAgentSessions(ctx context.Context, workspace string) ([]sessionmodel.Session, error) {
	m.mu.Lock()
	ids := []string{}
	for id, s := range m.sessions {
		if s.handle != nil || nativeAliveLocked(s) {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	if len(ids) == 0 {
		return []sessionmodel.Session{}, nil
	}
	archived := false
	kind := "agent"
	return m.repo.ListFiltered(ctx, []sessionsrepo.Scope{{WorkspaceID: workspace}}, sessionsrepo.ListFilter{Archived: &archived, Kind: &kind, IDs: &ids})
}
func (m *Manager) TouchActivity(ctx context.Context, id string) error { return m.repo.Touch(ctx, id) }
func (m *Manager) UpdateTitle(ctx context.Context, id, title string) (sessionmodel.Session, error) {
	if e := m.repo.SetTitle(ctx, id, title); e != nil {
		return sessionmodel.Session{}, e
	}
	_ = m.repo.MergeMeta(ctx, id, json.RawMessage(`{"title_source":"user"}`))
	row, e := m.repo.Get(ctx, id)
	if e == nil {
		m.publish(events.SessionRenamed{SessionID: id, WorkspaceID: row.WorkspaceID, Title: row.Title})
	}
	return row, e
}
func (m *Manager) UpdateMeta(ctx context.Context, id string, patch json.RawMessage) (sessionmodel.Session, error) {
	obj := metadata(patch)
	if _, exists := obj["agent_transport"]; exists {
		return sessionmodel.Session{}, failure(core.Invalid, "a session keeps its original transport; create a new session to choose another")
	}
	if _, exists := obj["native_experimental_api"]; exists {
		return sessionmodel.Session{}, failure(core.Invalid, "a session keeps its experimental protocol profile; create a new session to choose another")
	}
	for _, key := range []string{"account_id", "account_label"} {
		if _, exists := obj[key]; exists {
			return sessionmodel.Session{}, failure(core.Invalid, "a session keeps its original account; create a new session to choose another")
		}
	}
	if _, e := m.repo.Get(ctx, id); e != nil {
		return sessionmodel.Session{}, e
	}
	if e := m.repo.ReplaceMetaKeys(ctx, id, patch); e != nil {
		return sessionmodel.Session{}, e
	}
	row, e := m.repo.Get(ctx, id)
	if e == nil {
		m.publish(events.SessionMetaUpdated{SessionID: id, WorkspaceID: row.WorkspaceID, Meta: row.Meta})
	}
	return row, e
}
func (m *Manager) Archive(ctx context.Context, id string) (sessionmodel.Session, error) {
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	m.networksRuntime().Clear(id)
	m.mu.Lock()
	h := s.handle
	native := m.detachNativeLocked(s)
	s.handle = nil
	s.passive = false
	m.publishGridLocked(s)
	m.mu.Unlock()
	closeNative(native)
	if h != nil {
		_ = h.Kill()
		s.retiring = retireExit(h)
	}
	m.retireCredentials(ctx, row)
	if e = m.repo.SetArchived(ctx, id, true); e != nil {
		return sessionmodel.Session{}, e
	}
	if e = m.repo.UpdateStatus(ctx, id, sessionmodel.Exited); e != nil {
		return sessionmodel.Session{}, e
	}
	m.recordLifecycle(row, "Archived")
	m.publish(events.SessionStatus{SessionID: id, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Exited})
	row, e = m.repo.Get(ctx, id)
	if e == nil {
		m.publish(events.SessionArchiveChanged{Session: row})
	}
	return row, e
}
func (m *Manager) Unarchive(ctx context.Context, id string) (sessionmodel.Session, error) {
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if e := m.repo.SetArchived(ctx, id, false); e != nil {
		return sessionmodel.Session{}, e
	}
	if e := m.repo.UpdateStatus(ctx, id, sessionmodel.Reconnectable); e != nil {
		return sessionmodel.Session{}, e
	}
	row, e := m.repo.Get(ctx, id)
	if e == nil {
		m.recordLifecycle(row, "Unarchived")
		m.publish(events.SessionArchiveChanged{Session: row})
	}
	return row, e
}
func (m *Manager) Remove(ctx context.Context, id string) error {
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return e
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return e
	}
	m.networksRuntime().Clear(id)
	m.mu.Lock()
	h := s.handle
	native := m.detachNativeLocked(s)
	s.handle = nil
	m.mu.Unlock()
	closeNative(native)
	if h != nil {
		_ = h.Kill()
	}
	m.retireCredentials(ctx, row)
	if e = m.repo.Delete(ctx, id); e != nil {
		return e
	}
	m.cancelProviderCapture(id)
	m.removeSessionFiles(id)
	m.mu.Lock()
	delete(m.ingestTokens, id)
	delete(m.deferred, id)
	s.removed = true
	if m.sessions[id] == s {
		delete(m.sessions, id)
		m.slotEpoch++
	}
	s.owner = nil
	s.viewed = time.Time{}
	s.touched = time.Time{}
	s.passive = false
	for sub := range s.grids {
		sub.closed = true
		close(sub.changed)
		delete(s.grids, sub)
	}
	for sub := range s.evictions {
		sub.closed = true
		if sub.pending == 0 {
			close(sub.changed)
		}
		delete(s.evictions, sub)
	}
	m.mu.Unlock()
	s.retiring = nil
	m.publish(events.SessionRemoved{SessionID: id, WorkspaceID: row.WorkspaceID})
	return nil
}
func sessionDir(root, id string) string {
	if id == "" || id == "." || id == ".." || strings.Contains(id, "/") || strings.ContainsRune(id, 0) {
		return ""
	}
	return filepath.Join(root, id)
}
func removeSessionDir(path string) error {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if info.IsDir() {
		return os.RemoveAll(path)
	}
	return os.Remove(path)
}
func (m *Manager) removeSessionFiles(id string) {
	if m.options.DataDir == "" {
		return
	}
	path := sessionDir(filepath.Join(m.options.DataDir, "sessions"), id)
	if path != "" {
		if e := removeSessionDir(path); e != nil {
			slog.Warn("remove session files", "session", id, "error", e)
		}
	}
}
func (m *Manager) SweepOrphanSessionFiles(ctx context.Context, grace time.Duration) int {
	if m.options.DataDir == "" {
		return 0
	}
	root := filepath.Join(m.options.DataDir, "sessions")
	entries, e := os.ReadDir(root)
	if e != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		path := sessionDir(root, entry.Name())
		if path == "" {
			continue
		}
		info, e := os.Lstat(path)
		if e != nil || time.Since(info.ModTime()) < grace {
			continue
		}
		_, e = m.repo.Get(ctx, entry.Name())
		var typed core.Error
		if !errors.As(e, &typed) || typed.Kind != core.NotFound {
			continue
		}
		if removeSessionDir(path) == nil {
			removed++
		}
	}
	return removed
}
