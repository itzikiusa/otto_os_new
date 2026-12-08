package sessionmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmcp"
	"otto/internal/sessionmodel"
	"otto/internal/textutil"
	"otto/internal/workspaces"
	"time"
)

func retireExit(h *pty.Handle) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		_, _ = h.Wait(context.Background())
		if h.ReleaseHolderForShutdown() {
			_, _ = h.WaitHolderShutdown(context.Background())
		}
		close(done)
	}()
	return done
}
func (m *Manager) Suspend(ctx context.Context, id string) error {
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
	s.passive = false
	m.publishGridLocked(s)
	m.mu.Unlock()
	closeNative(native)
	if h != nil {
		_ = h.Kill()
		s.retiring = retireExit(h)
	}
	m.retireCredentials(ctx, row)
	if e = m.repo.UpdateStatus(ctx, id, sessionmodel.Reconnectable); e != nil {
		return e
	}
	m.publish(events.SessionStatus{SessionID: id, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Reconnectable})
	m.recordLifecycle(row, "Suspended (freed memory, still resumable)")
	m.stampSuspended(ctx, row, "released", nil)
	return nil
}
func (m *Manager) stampSuspended(ctx context.Context, row sessionmodel.Session, reason string, cause error) {
	var value any
	if reason != "" {
		stamp := map[string]any{"reason": reason, "at": chronotime.Now().RFC3339()}
		if cause != nil {
			stamp["error"] = textutil.ClipChars(cause.Error(), 300)
		}
		value = stamp
	}
	patch, _ := json.Marshal(map[string]any{"suspended": value})
	if e := m.repo.MergeMeta(ctx, row.ID, patch); e == nil {
		if updated, e := m.repo.Get(ctx, row.ID); e == nil {
			m.publish(events.SessionMetaUpdated{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Meta: updated.Meta})
		}
	}
}
func (m *Manager) EnsureLive(ctx context.Context, id string) error { return m.ensureLive(ctx, id, nil) }
func (m *Manager) EnsureLiveOwned(ctx context.Context, id string) (*SessionRetirement, error) {
	var captured *SessionRetirement
	err := m.ensureLive(ctx, id, &captured)
	return captured, err
}
func (m *Manager) ensureLive(ctx context.Context, id string, capture **SessionRetirement) (err error) {
	if capture == nil && m.IsLive(id) {
		return nil
	}
	m.spawnGate.RLock()
	defer m.spawnGate.RUnlock()
	if e := m.refuse(); e != nil {
		return e
	}
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return e
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	// The sink is internal assignment only. Public callbacks run after return.
	if capture != nil {
		defer func() {
			m.mu.Lock()
			h, native := s.handle, s.native
			m.mu.Unlock()
			if h != nil && native == nil {
				*capture = m.originalRetirement(s, id, h)
			} else if err == nil {
				err = failure(core.Conflict, "original PTY retirement capability unavailable")
			}
		}()
	}
	if m.IsLive(id) {
		return nil
	}
	m.mu.Lock()
	deferred := m.deferred[id]
	m.mu.Unlock()
	if deferred != "" {
		if m.adoptDeferredLocked(ctx, id, deferred, s) {
			return nil
		}
		m.mu.Lock()
		_, pending := m.deferred[id]
		m.mu.Unlock()
		if pending {
			return failure(core.Conflict, "this session's process is still running but could not be reattached yet — try again shortly")
		}
	}
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return e
	}
	if row.Archived {
		return failure(core.Conflict, "session is archived — unarchive it first")
	}
	if isNativeSession(row) {
		return m.resumeNativeLocked(ctx, row, s)
	}
	// A timed-out spawn capture may have a rollout by reopen time. Recover it
	// under the shared claim lock before evaluating resume/fork protection.
	if row.Kind == sessionmodel.Agent && row.ProviderSessionID == nil && m.providers != nil && m.providers.CapturesSessionID(row.Provider) {
		if sid := m.lateCaptureProviderID(ctx, row); sid != "" {
			row.ProviderSessionID = &sid
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	resumable := row.Kind == sessionmodel.Agent && row.ProviderSessionID != nil && m.providers != nil && m.providers.SupportsResume(row.Provider)
	if resumable {
		if row.Provider == "codex" {
			active, err := m.codexRolloutActivelyWritten(ctx, row, 750*time.Millisecond)
			if err != nil {
				return err
			}
			if active {
				return failure(core.Conflict, "codex conversation is active in another process; refusing to resume a fork of it")
			}
		}
		_, e = m.restartLocked(ctx, row, s, nil, true)
		return e
	}
	if row.Kind == sessionmodel.Agent && row.Provider == "shell" {
		command, typeCommand := nestedResumeCommand(row)
		_, e = m.restartLocked(ctx, row, s, nil, false)
		if e == nil && typeCommand {
			if handle := m.LiveHandle(row.ID); handle != nil {
				m.typeNestedAfterPrompt(row.ID, handle, command)
			}
		}
		return e
	}
	return nil
}
func (m *Manager) Restart(ctx context.Context, id string, override *pty.CommandSpec) (sessionmodel.Session, error) {
	m.spawnGate.RLock()
	defer m.spawnGate.RUnlock()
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
	return m.restartLocked(ctx, row, s, override, false)
}
func (m *Manager) restartLocked(ctx context.Context, row sessionmodel.Session, s *sessionState, override *pty.CommandSpec, passive bool) (sessionmodel.Session, error) {
	zero := sessionmodel.Session{}
	if isNativeSession(row) {
		return zero, failure(core.Conflict, "native Codex thread restart/resume is not enabled; existing transport was left running")
	}
	if e := m.refuse(); e != nil {
		return zero, e
	}
	activation, e := sessionmcp.ActivationGate().Read(ctx)
	if e != nil {
		return zero, e
	}
	defer activation.Release()
	account, accountError := m.resolveAccount(ctx, row.CreatedBy, row.Provider, metadata(row.Meta))
	if accountError != nil {
		return zero, accountError
	}
	if row.Archived {
		return zero, failure(core.Conflict, "session is archived — unarchive it first")
	}
	obj := metadata(row.Meta)
	var workspace workspaces.Workspace
	if row.Kind == sessionmodel.Agent {
		if info, e := os.Stat(row.CWD); row.CWD != "" && row.WorkspaceID != "scratch" && !pathWithin(row.CWD, m.options.DataDir) && (e != nil || !info.IsDir()) {
			return zero, failure(core.Conflict, fmt.Sprintf("folder %s no longer exists — restore it (or move the session's repo back), or read the conversation in History", row.CWD))
		}
		ws, e := m.repo.Workspace(ctx, row.WorkspaceID)
		if e != nil {
			return zero, e
		}
		if e = m.checkLaunchPolicies(ctx, row.Kind, ws, row.CWD, obj); e != nil {
			return zero, e
		}
		workspace = ws
	}
	var spec pty.CommandSpec
	var assigned *string
	if override != nil {
		spec = cloneCommand(*override)
	} else {
		if row.Kind != sessionmodel.Agent {
			return zero, failure(core.Invalid, "connection sessions are reopened via their connection")
		}
		sid := ""
		if row.ProviderSessionID != nil {
			sid = *row.ProviderSessionID
		} else {
			var e error
			sid, e = newUUID()
			if e != nil {
				return zero, e
			}
		}
		resume := row.ProviderSessionID != nil && m.providers.SupportsResume(row.Provider)
		var e error
		spec, e = m.providerCommand(row.Provider, sid, row.CWD, resume, obj)
		if e != nil {
			return zero, e
		}
		if row.ProviderSessionID == nil && m.providers.SupportsResume(row.Provider) && !m.providers.CapturesSessionID(row.Provider) {
			assigned = &sid
		}
	}
	// Source restart rematerializes context before account validation and before
	// retiring the old generation; conflicting updated routing leaves it live.
	if row.Kind == sessionmodel.Agent {
		if e := m.provision(ctx, workspace, row, &spec, account); e != nil {
			return zero, e
		}
	}
	if e := validateLaunchAccount(spec, account); e != nil {
		return zero, e
	}
	// Policies resolve before retiring a working generation; refusal leaves it
	// reachable. No connection command is invented for reopen.
	prepared, e := m.networksRuntime().Prepare(ctx, row)
	if e != nil {
		return zero, e
	}
	if prepared != nil {
		defer prepared.Close()
	}
	m.networksRuntime().Clear(row.ID)
	m.mu.Lock()
	old := s.handle
	s.handle = nil
	s.passive = false
	m.publishGridLocked(s)
	m.mu.Unlock()
	hadLive := old != nil
	if old != nil {
		_ = old.Kill()
		s.retiring = retireExit(old)
	}
	fail := func(e error) (sessionmodel.Session, error) {
		settlement := context.WithoutCancel(ctx)
		m.retireCredentials(settlement, row)
		if hadLive {
			status := sessionmodel.Exited
			if row.Kind == sessionmodel.Agent {
				status = sessionmodel.Reconnectable
			}
			if m.repo.UpdateStatus(settlement, row.ID, status) == nil {
				m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: status})
				if status == sessionmodel.Reconnectable {
					m.stampSuspended(settlement, row, "respawn_failed", e)
				}
			}
		}
		return zero, e
	}
	m.retireCredentials(ctx, row)
	if s.retiring != nil {
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-s.retiring:
			s.retiring = nil
		case <-timer.C:
			// The source bounds the launch delay, not ownership of the old
			// exit join. Retain it until a later lifecycle operation observes it.
		case <-ctx.Done():
			timer.Stop()
			return fail(ctx.Err())
		}
		timer.Stop()
	}
	if e := ctx.Err(); e != nil {
		return fail(e)
	}
	_ = os.MkdirAll(row.CWD, 0755)
	if row.Kind == sessionmodel.Agent {
		m.ensureAgentTrust(row, account)
		if e := m.prepareMCP(ctx, &spec, row); e != nil {
			return fail(e)
		}
		if e := m.injectAgentEnv(&spec, row); e != nil {
			return fail(e)
		}
	}
	if e := applyLaunchAccount(&spec, account); e != nil {
		return fail(e)
	}
	applyNetworkEnv(&spec, prepared)
	m.applySandbox(ctx, &spec, row)
	if e := m.refuse(); e != nil {
		return fail(e)
	}
	saved := func(key string) *uint16 {
		var n uint64
		if raw, ok := obj[key]; ok && string(raw) != "null" && json.Unmarshal(raw, &n) == nil {
			v := uint16(n)
			return &v
		}
		return nil
	}
	cols, rows := pty.ResolveGrid(saved("pty_cols"), saved("pty_rows"))
	h, e := m.spawnPTY(ctx, row, spec, cols, rows)
	if e != nil {
		return fail(e)
	}
	discard := func() { _ = h.Kill(); go func() { _, _ = h.Wait(context.Background()); _ = h.Close() }() }
	if e = m.refuse(); e != nil {
		discard()
		return fail(e)
	}
	if assigned != nil {
		if e = m.repo.SetProviderSession(ctx, row.ID, *assigned); e != nil {
			discard()
			return fail(e)
		}
		row.ProviderSessionID = assigned
	}
	m.mu.Lock()
	s.handle = h
	s.generation = &sessionGeneration{}
	s.passive = passive
	s.touched = time.Now()
	m.publishGridLocked(s)
	m.mu.Unlock()
	// The installed generation is supervised even if its status write fails.
	m.startObserver(row, h, s, false, prepared)
	if e = m.repo.UpdateStatus(ctx, row.ID, sessionmodel.Running); e != nil {
		return zero, e
	}
	m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: sessionmodel.Running})
	if _, exists := obj["suspended"]; exists {
		m.stampSuspended(ctx, row, "", nil)
	}
	m.recordLifecycle(row, "Session resumed")
	return m.repo.Get(ctx, row.ID)
}
func (m *Manager) IsPassiveResume(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	return s != nil && s.passive
}
func (m *Manager) noteEngaged(s *sessionState) {
	m.mu.Lock()
	s.inputEpoch++
	s.passive = false
	s.touched = time.Now()
	m.mu.Unlock()
}

// ShutdownAndRetire permanently joins a disposable owner's sessions. Unlike a
// daemon restart, its final exit must not detach persistent PTY holders.
func (m *Manager) ShutdownAndRetire(ctx context.Context) (int, error) {
	killed, _, err := m.shutdownPermanently(ctx, false)
	return killed, err
}

func (m *Manager) ShutdownForRestart(ctx context.Context) (killed, kept int, err error) {
	return m.shutdownPermanently(ctx, true)
}

func (m *Manager) shutdownPermanently(ctx context.Context, preserveHolders bool) (killed, kept int, err error) {
	m.shutdownMu.Lock()
	defer m.shutdownMu.Unlock()
	// Permanent teardown owns the children and borrowed store users, independent
	// of caller cancellation. Join observers before closing trail admission so
	// any final activity they accept also drains before the store can close.
	defer m.closeActivityTasks()
	defer m.closeOutputScanner()
	defer m.closeObservers()
	defer m.closeProviderCaptures()
	defer m.closeNestedResumes()
	shutdownCtx := context.WithoutCancel(ctx)
	m.permanentShutdown.Store(true)
	m.shuttingDown.Store(true)
	// Block publication while selecting and detaching held generations. Unlike
	// Rust Drop, Go Close is explicit; each owned handle is detached before
	// its observer is cancelled, without a process-global test-breaking latch.
	m.spawnGate.Lock()
	m.spawnGate.Unlock()
	if preserveHolders && m.PersistenceEnabled(shutdownCtx) {
		m.mu.Lock()
		ids := []string{}
		for id, s := range m.sessions {
			if s.handle != nil && s.handle.Holder() != nil {
				ids = append(ids, id)
			}
		}
		m.mu.Unlock()
		for _, id := range ids {
			s := m.inputSlot(id)
			s.lifecycle.Lock()
			m.networksRuntime().Clear(id)
			m.mu.Lock()
			h := s.handle
			if h != nil && h.Holder() != nil {
				h.Detach()
				s.handle = nil
				if s.observeCancel != nil {
					s.observeCancel()
				}
				m.publishGridLocked(s)
				kept++
			}
			m.mu.Unlock()
			if h != nil && h.Holder() != nil {
				_ = h.Close()
			}
			s.lifecycle.Unlock()
		}
	}
	killed, err = m.shutdown(shutdownCtx)
	m.networksRuntime().Close()
	return killed, kept, err
}
