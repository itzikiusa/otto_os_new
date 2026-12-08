//go:build darwin || linux

package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"

	"otto/internal/codexapp"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

type nativeAdmission struct {
	lifecycleHeld bool
	row           sessionmodel.Session
	slot          *sessionState
	generation    *nativeGeneration
	client        *codexapp.Client
	acquire       func(context.Context) (func(), error)
}

// Pipe authority takes slot.control -> Manager.mu for reads only. Native
// persistence first reserves writer admission, then TryLocks Manager.mu.
// Reauthorization and account validation run before those locks. No lifecycle
// lock or Manager.mu spans pipe IO/RPC; only control is leased for the write.
func (m *Manager) nativeAdmission(ctx context.Context, id, user string, scoped bool, epoch uint64, reauthorize func(context.Context) error, validate func(sessionsrepo.NativeState) error) (nativeAdmission, error) {
	var a nativeAdmission
	if ctx == nil {
		return a, failure(core.Invalid, "native control requires context")
	}
	if reauthorize == nil || user == "" {
		return a, failure(core.Forbidden, "native control requires checked user authority")
	}
	if e := ctx.Err(); e != nil {
		return a, e
	}
	if e := m.refuse(); e != nil {
		return a, e
	}
	if e := reauthorize(ctx); e != nil {
		return a, e
	}
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return a, e
	}
	if !isNativeSession(row) || row.Archived {
		return a, failure(core.Conflict, "session has no usable native Codex transport")
	}
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return a, e
	}
	if e = lockNativeControl(ctx, s); e != nil {
		return a, e
	}
	m.mu.Lock()
	g := s.native
	if m.sessions[id] != s || !nativeAliveLocked(s) || g.epoch != epoch {
		m.mu.Unlock()
		s.control.Unlock()
		return a, failure(core.Conflict, "native session generation changed")
	}
	client, ok := g.client.(*codexapp.Client)
	m.mu.Unlock()
	if !ok {
		s.control.Unlock()
		return a, failure(core.Internal, "native session has no actual app-server client")
	}
	if e = s.authority.human(user, scoped, false, epoch); e != nil {
		s.control.Unlock()
		return a, e
	}
	expected := s.authority.epoch
	s.control.Unlock()
	if e = m.validateNativeAccount(ctx, row, g); e != nil {
		return a, e
	}
	a = nativeAdmission{row: row, slot: s, generation: g, client: client}
	a.acquire = func(writeCtx context.Context) (func(), error) {
		if e := reauthorize(writeCtx); e != nil {
			return nil, e
		}
		current, e := m.repo.Get(writeCtx, id)
		if e != nil {
			return nil, e
		}
		if current.Archived || current.Provider != row.Provider || current.CWD != row.CWD || current.CreatedBy != row.CreatedBy || current.WorkspaceID != row.WorkspaceID || !sameNativeThreadPointer(current.ProviderSessionID, row.ProviderSessionID) || !isNativeSession(current) {
			return nil, failure(core.Conflict, "native session routing changed")
		}
		if e = m.validateNativeAccount(writeCtx, current, g); e != nil {
			return nil, e
		}
		if e = lockNativeControl(writeCtx, s); e != nil {
			return nil, e
		}
		m.mu.Lock()
		fail := func(e error) (func(), error) {
			m.mu.Unlock()
			s.control.Unlock()
			return nil, e
		}
		if e = writeCtx.Err(); e != nil {
			return fail(e)
		}
		if e = m.refuse(); e != nil {
			return fail(e)
		}
		if m.sessions[id] != s || !nativeAliveLocked(s) || s.native != g || s.nativeEpoch != epoch {
			return fail(failure(core.Conflict, "native session generation changed before write"))
		}
		if s.authority.epoch != expected {
			return fail(failure(core.Forbidden, "native input control changed before write"))
		}
		state, e := m.repo.NativeState(writeCtx, id)
		if e != nil {
			return fail(e)
		}
		if state.Epoch != epoch || state.AccountID != g.accountID || state.ProviderHome != g.providerHome {
			return fail(failure(core.Conflict, "native account/generation state changed"))
		}
		if validate != nil {
			if e = validate(state); e != nil {
				return fail(e)
			}
		}
		m.mu.Unlock()
		return s.control.Unlock, nil
	}
	return a, nil
}
func (m *Manager) validateNativeAccount(ctx context.Context, row sessionmodel.Session, g *nativeGeneration) error {
	if stringField(metadata(row.Meta), "account_id") != g.accountID {
		return failure(core.Conflict, "native session account changed")
	}
	account, e := m.resolveAccount(ctx, row.CreatedBy, row.Provider, metadata(row.Meta))
	if e != nil {
		return e
	}
	if account != nil && account.home != g.providerHome {
		return failure(core.Conflict, "native session account home changed")
	}
	if g.experimental != nil {
		var enabled bool
		if json.Unmarshal(metadata(row.Meta)["native_experimental_api"], &enabled) != nil || !enabled {
			return failure(core.Conflict, "native experimental profile changed")
		}
		if e = m.validateNativeExperimental(ctx, g.experimental); e != nil {
			return e
		}
	}
	return nil
}
func (m *Manager) nativeCommit(ctx context.Context, a nativeAdmission, write func(context.Context) error) error {
	return m.withNativeWriter(ctx, func(scoped context.Context) error {
		if m.sessions[a.row.ID] != a.slot || !nativeAliveLocked(a.slot) || a.slot.native != a.generation || a.slot.nativeEpoch != a.generation.epoch {
			return failure(core.Conflict, "native session generation changed before persistence")
		}
		if e := write(scoped); e != nil {
			return e
		}
		m.publishNativeControlLocked(scoped, a.row.ID, a.slot, a.generation)
		return nil
	})
}

// Retire only this operation's owner. An old response can still close/reap its
// own process, but cannot change a replacement row/status/token/network owner.
func (m *Manager) failNativeControl(a nativeAdmission, unknown bool) {
	if !a.lifecycleHeld {
		a.slot.lifecycle.Lock()
		defer a.slot.lifecycle.Unlock()
	}
	m.mu.Lock()
	owned := m.sessions[a.row.ID] == a.slot && !a.slot.removed && a.slot.native == a.generation && a.slot.nativeEpoch == a.generation.epoch
	if owned {
		m.detachNativeLocked(a.slot)
		m.publishGridLocked(a.slot)
	}
	m.mu.Unlock()
	closeNative(a.generation)
	if !owned {
		return
	}
	ctx := context.Background()
	_ = m.repo.DisconnectNative(ctx, a.row.ID, a.generation.epoch, unknown)
	m.networksRuntime().Clear(a.row.ID)
	m.retireCredentials(ctx, a.row)
	status := sessionmodel.Reconnectable
	if fresh, e := m.repo.Get(ctx, a.row.ID); e == nil && fresh.ProviderSessionID == nil {
		status = sessionmodel.Exited
	}
	if m.repo.UpdateStatus(ctx, a.row.ID, status) == nil {
		m.publish(events.SessionStatus{SessionID: a.row.ID, WorkspaceID: a.row.WorkspaceID, Status: status})
	}
}
func nativeUncertain(e error) bool {
	var uncertain *codexapp.DeliveryError
	return errors.As(e, &uncertain) || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded)
}
func (m *Manager) publishNativeStatus(ctx context.Context, a nativeAdmission) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[a.row.ID] != a.slot || a.slot.native != a.generation || a.slot.nativeEpoch != a.generation.epoch {
		return
	}
	if fresh, e := m.repo.Get(ctx, a.row.ID); e == nil {
		m.publish(events.SessionStatus{SessionID: fresh.ID, WorkspaceID: fresh.WorkspaceID, Status: fresh.Status})
	}
}

func sameNativeThreadPointer(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func nativeDefinitiveRequestFailure(e error) bool {
	if nativeUncertain(e) {
		return false
	}
	var rpc *codexapp.RPCError
	if errors.As(e, &rpc) {
		return true
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return domain.Kind == core.Forbidden || domain.Kind == core.Invalid || domain.Kind == core.Conflict
	}
	return errors.Is(e, codexapp.ErrPendingLimit) || errors.Is(e, codexapp.ErrFrameTooLarge)
}
