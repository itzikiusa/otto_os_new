package sessionmanager

import (
	"context"
	"errors"
	"otto/internal/core"
	"strconv"
)

// Epoch/revision are strings at the wire boundary. Both are signed-SQLite-safe
// counters and must not pass through a lossy JavaScript number conversion.
type NativeControlCapabilities struct {
	StartTurn       bool `json:"start_turn"`
	Interrupt       bool `json:"interrupt"`
	Resume          bool `json:"resume"`
	NativeQuestions bool `json:"native_questions"`
	PlanMode        bool `json:"plan_mode,omitempty"`
	CommandApproval bool `json:"command_approval"`
	FileApproval    bool `json:"file_approval"`
	Steer           bool `json:"steer"`
	TurnEvents      bool `json:"turn_events"`
}
type NativeControlSnapshot struct {
	SessionID    string                    `json:"session_id"`
	Transport    string                    `json:"transport"`
	Epoch        string                    `json:"epoch"`
	State        string                    `json:"state"`
	ThreadID     *string                   `json:"thread_id"`
	ActiveTurnID *string                   `json:"active_turn_id"`
	Revision     string                    `json:"revision"`
	Capabilities NativeControlCapabilities `json:"capabilities"`
}

// Read-only: the outer HTTP service applies its existing viewer/session gate.
// Reading never starts/resumes a provider or changes room/input authority.
func (m *Manager) NativeControl(ctx context.Context, id string) (NativeControlSnapshot, error) {
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return NativeControlSnapshot{}, e
	}
	snapshot := NativeControlSnapshot{SessionID: id, Transport: "pty", State: "pty", Epoch: "0", Revision: "0"}
	if !isNativeSession(row) {
		return snapshot, nil
	}
	snapshot.Transport = nativeCodexTransport
	snapshot.State = "disconnected"
	m.mu.Lock()
	defer m.mu.Unlock()
	n, e := m.repo.NativeState(ctx, id)
	if e != nil {
		var domain core.Error
		if errors.As(e, &domain) && domain.Kind == core.NotFound {
			return snapshot, nil
		}
		return snapshot, e
	}
	snapshot.Epoch = strconv.FormatUint(n.Epoch, 10)
	snapshot.Revision = strconv.FormatUint(n.Revision, 10)
	if n.ThreadID != "" {
		v := n.ThreadID
		snapshot.ThreadID = &v
	}
	if n.ActiveTurnID != "" {
		v := n.ActiveTurnID
		snapshot.ActiveTurnID = &v
	}
	s := m.sessions[id]
	if nativeAliveLocked(s) && s.native.epoch == n.Epoch {
		snapshot.State = n.Phase
	}
	if n.DeliveryUnknown {
		snapshot.State = "delivery_unknown"
	}
	if snapshot.State != "disconnected" && snapshot.State != "delivery_unknown" && n.ThreadID != "" && row.ProviderSessionID != nil && *row.ProviderSessionID == n.ThreadID {
		snapshot.Capabilities = NativeControlCapabilities{StartTurn: true, Interrupt: true, Resume: true, TurnEvents: true, NativeQuestions: nativeAliveLocked(s) && s.native.experimental != nil, PlanMode: s.native.experimental != nil && s.native.experimental.version == nativeQuestionProtocolVersion && s.native.acknowledgedModel != ""}
	}
	if (snapshot.State == "disconnected" || snapshot.State == "delivery_unknown") && n.ThreadID != "" && n.Epoch > 0 {
		// An explicit checked resume is supported. GET itself never launches.
		snapshot.Capabilities.Resume = true
	}
	return snapshot, nil
}
