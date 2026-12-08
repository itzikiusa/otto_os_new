//go:build darwin || linux

package sessionmanager

import (
	"context"
	"time"

	"otto/internal/core"
	"otto/internal/sessionmcp"
	"otto/internal/sessionmodel"
)

// EnsureLive already owns the spawn-gate read lease and this slot's lifecycle.
// Reuse all normal preparation services; no TUI args, home override, or second
// native session model is invented for resume.
func (m *Manager) resumeNativeLocked(ctx context.Context, row sessionmodel.Session, s *sessionState) error {
	return m.resumeNativePreparedLocked(ctx, row, s, row.CreatedBy, false, func(ctx context.Context) error { return ctx.Err() })
}

// Called with lifecycle and spawn gate; explicit restore resume supplies its
// real current caller and reauthorization closure, never a stored grant.
func (m *Manager) resumeNativePreparedLocked(ctx context.Context, row sessionmodel.Session, s *sessionState, user string, scoped bool, reauthorize func(context.Context) error) error {
	if row.Kind != sessionmodel.Agent || row.Provider != "codex" {
		return failure(core.Invalid, "native resume requires a Codex agent")
	}

	if row.ProviderSessionID == nil || *row.ProviderSessionID == "" {
		return failure(core.Conflict, "native thread identity is unknown; automatic thread creation/replay is refused")
	}
	activation, e := sessionmcp.ActivationGate().Read(ctx)
	if e != nil {
		return e
	}
	defer activation.Release()
	workspace, e := m.repo.Workspace(ctx, row.WorkspaceID)
	if e != nil {
		return e
	}
	if e = m.checkLaunchPolicies(ctx, row.Kind, workspace, row.CWD, metadata(row.Meta)); e != nil {
		return e
	}
	account, e := m.resolveAccount(ctx, row.CreatedBy, row.Provider, metadata(row.Meta))
	if e != nil {
		return e
	}
	active, e := m.codexRolloutActivelyWritten(ctx, row, 750*time.Millisecond)
	if e != nil {
		return e
	}
	if active {
		return failure(core.Conflict, "Codex conversation is active in another process; refusing native resume")
	}
	m.captureMu.Lock()
	defer m.captureMu.Unlock()
	m.mu.Lock()
	e = m.refuseDuplicateNativeThreadLocked(ctx, row, *row.ProviderSessionID)
	m.mu.Unlock()
	if e != nil {
		return e
	}
	spec, e := m.nativeProviderCommand(row.CWD)
	if e != nil {
		return e
	}
	if e = m.prepareAgent(ctx, &spec, row, workspace, account); e != nil {
		return e
	}
	if e = validateLaunchAccount(spec, account); e != nil {
		return e
	}
	if e = applyLaunchAccount(&spec, account); e != nil {
		return e
	}
	network, e := m.networksRuntime().Prepare(ctx, row)
	if e != nil {
		return e
	}
	if network != nil {
		defer network.Close()
	}
	applyNetworkEnv(&spec, network)
	experimental, e := m.prepareNativeExperimental(ctx, row, spec)
	if e != nil {
		return e
	}
	m.applySandbox(ctx, &spec, row)
	if e = m.startNative(ctx, row, s, spec, network, experimental); e != nil {
		m.retireCredentials(context.WithoutCancel(ctx), row)
		return e
	}
	m.mu.Lock()
	g := s.native
	m.mu.Unlock()
	if g == nil {
		return failure(core.Conflict, "native resume process exited before thread attachment")
	}
	if e = lockNativeControl(ctx, s); e != nil {
		m.failNativeControl(nativeAdmission{row: row, slot: s, generation: g, lifecycleHeld: true}, false)
		return e
	}
	e = s.authority.automation(g.epoch)
	s.control.Unlock()
	if e != nil {
		m.failNativeControl(nativeAdmission{row: row, slot: s, generation: g, lifecycleHeld: true}, false)
		return e
	}
	// EnsureLive is an internal authorized lifecycle operation. Attachment still
	// applies room/account/generation authority at the actual pipe writer.
	_, e = m.attachNativeThreadChecked(ctx, row.ID, user, scoped, g.epoch, func(callCtx context.Context) error {
		if e := reauthorize(callCtx); e != nil {
			return e
		}
		if e := callCtx.Err(); e != nil {
			return e
		}
		current, e := m.repo.Get(callCtx, row.ID)
		if e != nil {
			return e
		}
		if current.Archived || current.CreatedBy != row.CreatedBy || current.WorkspaceID != row.WorkspaceID {
			return failure(core.Conflict, "native resume authority changed")
		}
		return nil
	}, true)
	if e != nil {
		return e
	}
	m.recordLifecycle(row, "Native session resumed")
	return nil
}
