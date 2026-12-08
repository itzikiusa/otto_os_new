//go:build darwin || linux

package sessionmanager

import (
	"context"
	"encoding/json"
	"time"

	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

const nativeControlTimeout = 10 * time.Second

type nativeWireTurn struct {
	ID     string            `json:"id"`
	Status string            `json:"status"`
	Items  []json.RawMessage `json:"items"`
}
type nativeThreadResponse struct {
	Thread struct {
		ID        string `json:"id"`
		CWD       string `json:"cwd"`
		Ephemeral bool   `json:"ephemeral"`
		Status    struct {
			Type string `json:"type"`
		} `json:"status"`
		Turns []nativeWireTurn `json:"turns"`
	} `json:"thread"`
	CWD               string `json:"cwd"`
	Model             string `json:"model"`
	ModelProvider     string `json:"modelProvider"`
	ApprovalPolicy    string `json:"approvalPolicy"`
	ApprovalsReviewer string `json:"approvalsReviewer"`
	Sandbox           struct {
		Type          string `json:"type"`
		NetworkAccess bool   `json:"networkAccess"`
	} `json:"sandbox"`
}

// Bootstrap Create remains a process-only operation. This checked method is
// the first point where an actual native conversation is attached to that row.
func (m *Manager) HumanAttachNativeThreadChecked(ctx context.Context, id, user string, scoped bool, epoch uint64, reauthorize func(context.Context) error) (sessionmodel.Session, error) {
	return m.attachNativeThreadChecked(ctx, id, user, scoped, epoch, reauthorize, false)
}

// Internal resume already owns lifecycle and must not wait on submit while a
// retired caller holds submit awaiting lifecycle settlement (lock inversion).
func (m *Manager) attachNativeThreadChecked(ctx context.Context, id, user string, scoped bool, epoch uint64, reauthorize func(context.Context) error, lifecycleHeld bool) (sessionmodel.Session, error) {
	var zero sessionmodel.Session
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return zero, e
	}
	if !lifecycleHeld {
		s.submit.Lock()
		defer s.submit.Unlock()
	}
	a, e := m.nativeAdmission(ctx, id, user, scoped, epoch, reauthorize, func(n sessionsrepo.NativeState) error {
		if n.Phase != "attaching" {
			return failure(core.Conflict, "native thread attachment changed before write")
		}
		return nil
	})
	if e != nil {
		return zero, e
	}
	a.lifecycleHeld = lifecycleHeld
	if a.slot != s {
		return zero, failure(core.Conflict, "native session slot changed")
	}
	n, e := m.repo.NativeState(ctx, id)
	if e != nil {
		return zero, e
	}
	if n.Epoch != epoch {
		return zero, failure(core.Conflict, "native session generation changed")
	}
	if n.ThreadID != "" && a.row.ProviderSessionID != nil && *a.row.ProviderSessionID == n.ThreadID && (n.Phase == "idle" || n.Phase == "working") {
		return m.repo.Get(ctx, id)
	}
	if e = m.nativeCommit(ctx, a, func(ctx context.Context) error { return m.repo.BeginNativeAttach(ctx, id, epoch) }); e != nil {
		return zero, e
	}
	expectedThread := ""
	method := "thread/start"
	params := map[string]any{"cwd": a.row.CWD, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "sandbox": "read-only"}
	if model := stringField(metadata(a.row.Meta), "model"); model != "" {
		params["model"] = model
	}
	if a.row.ProviderSessionID != nil && *a.row.ProviderSessionID != "" {
		method = "thread/resume"
		expectedThread = *a.row.ProviderSessionID
		params["threadId"] = expectedThread
	} else if n.ThreadID != "" {
		// Only the explicit restore-resume adapter can create this process;
		// generic EnsureLive refuses provider-ID-cleared restored rows.
		method = "thread/resume"
		expectedThread = n.ThreadID
		params["threadId"] = expectedThread
	}
	callCtx, cancel := context.WithTimeout(ctx, nativeControlTimeout)
	defer cancel()
	var response nativeThreadResponse
	if e = a.client.CallChecked(callCtx, method, params, &response, a.acquire); e != nil {
		if nativeDefinitiveRequestFailure(e) {
			_ = m.nativeCommit(context.WithoutCancel(ctx), a, func(ctx context.Context) error { return m.repo.RejectNativeAttach(ctx, id, epoch) })
		} else {
			m.failNativeControl(a, true)
		}
		return zero, e
	}
	if expectedThread != "" && response.Thread.ID != expectedThread {
		m.failNativeControl(a, true)
		return zero, failure(core.Conflict, "native restored resume returned another thread")
	}
	if e = validateNativeThreadResponse(a.row, response); e != nil {
		m.failNativeControl(a, true)
		return zero, e
	}
	e = m.nativeCommit(callCtx, a, func(callCtx context.Context) error {
		if e := m.refuseDuplicateNativeThreadLocked(callCtx, a.row, response.Thread.ID); e != nil {
			return e
		}
		if e := m.repo.BindNativeThread(callCtx, id, epoch, response.Thread.ID); e != nil {
			return e
		}
		a.generation.acknowledgedModel = response.Model
		active := 0
		if len(response.Thread.Turns) > 128 {
			return failure(core.Conflict, "native resume history exceeds bounded control projection")
		}
		for _, turn := range response.Thread.Turns {
			if turn.Status == "inProgress" {
				active++
			}
			if active > 1 {
				return failure(core.Conflict, "native resume has multiple active turns")
			}
			if e := m.repo.RestoreNativeTurn(callCtx, id, epoch, response.Thread.ID, turn.ID, turn.Status); e != nil {
				return e
			}
			if len(turn.Items) > 512 {
				return failure(core.Conflict, "native resume item projection exceeds limit")
			}
			for _, raw := range turn.Items {
				var item sessionsrepo.NativeItem
				if e := json.Unmarshal(raw, &item); e != nil {
					return e
				}
				if e := m.repo.ApplyNativeItem(callCtx, id, epoch, response.Thread.ID, turn.ID, item, true, nil); e != nil {
					return e
				}
			}
		}
		if response.Thread.Status.Type == "active" && active != 1 {
			return failure(core.Conflict, "native active turn could not be reconciled from resume history")
		}
		return nil
	})
	if e != nil {
		m.failNativeControl(a, true)
		return zero, e
	}
	m.publishNativeStatus(callCtx, a)
	return m.repo.Get(callCtx, id)
}

func validateNativeThreadResponse(row sessionmodel.Session, r nativeThreadResponse) error {
	if r.Thread.ID == "" || len(r.Thread.ID) > 256 || r.Thread.Ephemeral || r.Thread.CWD != row.CWD || r.CWD != row.CWD || r.Model == "" || r.ModelProvider == "" {
		return failure(core.Conflict, "native thread response does not match prepared durable session")
	}
	if row.ProviderSessionID != nil && *row.ProviderSessionID != r.Thread.ID {
		return failure(core.Conflict, "native resume returned another thread")
	}
	if r.ApprovalPolicy != "untrusted" || r.ApprovalsReviewer != "user" || r.Sandbox.Type != "readOnly" || r.Sandbox.NetworkAccess {
		return failure(core.Conflict, "native thread did not retain requested read-only approval policy")
	}
	if r.Thread.Status.Type != "idle" && r.Thread.Status.Type != "active" {
		return failure(core.Conflict, "native thread is not usable")
	}
	return nil
}

// Caller owns Manager.mu. The existing row and account namespace remain the
// authority; a second live PTY or native session cannot resume its conversation.
func (m *Manager) refuseDuplicateNativeThreadLocked(ctx context.Context, row sessionmodel.Session, thread string) error {
	rows, e := m.repo.ListAll(ctx)
	if e != nil {
		return e
	}
	account := stringField(metadata(row.Meta), "account_id")
	for _, other := range rows {
		if other.ID == row.ID || other.Provider != "codex" || other.ProviderSessionID == nil || *other.ProviderSessionID != thread || stringField(metadata(other.Meta), "account_id") != account {
			continue
		}
		s := m.sessions[other.ID]
		if s != nil && (s.handle != nil || nativeAliveLocked(s)) {
			return failure(core.Conflict, "native conversation is already owned by another live session")
		}
	}
	return nil
}
