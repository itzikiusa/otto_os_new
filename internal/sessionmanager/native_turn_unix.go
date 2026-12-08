//go:build darwin || linux

package sessionmanager

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/sessionsrepo"
)

func (m *Manager) HumanStartNativeTurnChecked(ctx context.Context, id, user string, scoped bool, epoch uint64, text string, reauthorize func(context.Context) error) (string, error) {
	return m.HumanStartNativeTurnWithModeChecked(ctx, id, user, scoped, epoch, text, "default", reauthorize)
}
func (m *Manager) HumanStartNativeTurnWithModeChecked(ctx context.Context, id, user string, scoped bool, epoch uint64, text, mode string, reauthorize func(context.Context) error) (string, error) {
	if mode != "default" && mode != "plan" {
		return "", failure(core.Invalid, "native turn mode must be default or plan")
	}

	if strings.TrimSpace(text) == "" || len(text) > 128*1024 || !utf8.ValidString(text) {
		return "", failure(core.Invalid, "native turn requires valid text between 1 and 131072 bytes")
	}
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return "", e
	}
	s.submit.Lock()
	defer s.submit.Unlock()
	a, e := m.nativeAdmission(ctx, id, user, scoped, epoch, reauthorize, func(n sessionsrepo.NativeState) error {
		if n.Phase != "dispatching" || n.ThreadID == "" {
			return failure(core.Conflict, "native turn state changed before write")
		}
		return nil
	})
	if e != nil {
		return "", e
	}
	if a.slot != s {
		return "", failure(core.Conflict, "native session slot changed")
	}
	if a.row.ProviderSessionID == nil || *a.row.ProviderSessionID == "" {
		return "", failure(core.Conflict, "attach an acknowledged native thread before sending input")
	}
	if mode == "plan" && (a.generation.experimental == nil || a.generation.experimental.version != nativeQuestionProtocolVersion || a.generation.acknowledgedModel == "") {
		return "", failure(core.Conflict, "Plan mode requires a qualified native experimental profile and acknowledged model")
	}
	thread := *a.row.ProviderSessionID
	if e = m.nativeCommit(ctx, a, func(ctx context.Context) error { return m.repo.BeginNativeDispatch(ctx, id, epoch, thread) }); e != nil {
		return "", e
	}
	params := map[string]any{"threadId": thread, "input": []any{map[string]any{"type": "text", "text": text, "text_elements": []any{}}}}
	if mode == "plan" {
		params["collaborationMode"] = map[string]any{"mode": "plan", "settings": map[string]any{"model": a.generation.acknowledgedModel, "reasoning_effort": nil, "developer_instructions": nil}}
	}
	callCtx, cancel := context.WithTimeout(ctx, nativeControlTimeout)
	defer cancel()
	var response struct {
		Turn nativeWireTurn `json:"turn"`
	}
	e = a.client.CallChecked(callCtx, "turn/start", params, &response, a.acquire)
	if e != nil {
		if nativeDefinitiveRequestFailure(e) {
			_ = m.nativeCommit(context.WithoutCancel(ctx), a, func(ctx context.Context) error { return m.repo.RejectNativeDispatch(ctx, id, epoch) })
		} else {
			m.failNativeControl(a, true)
		}
		return "", e
	}
	if response.Turn.ID == "" || (response.Turn.Status != "inProgress" && response.Turn.Status != "completed" && response.Turn.Status != "interrupted" && response.Turn.Status != "failed") {
		m.failNativeControl(a, true)
		return "", failure(core.Conflict, "native turn acknowledgement has no valid lifecycle identity")
	}
	e = m.nativeCommit(callCtx, a, func(callCtx context.Context) error {
		inputEpoch := s.inputEpoch
		freshRow, readErr := m.repo.Get(callCtx, id)
		if readErr != nil {
			return readErr
		}
		notice, turnErr := m.repo.ApplyObservedNativeTurn(callCtx, id, epoch, thread, response.Turn.ID, response.Turn.Status, turnAttentionWanted(freshRow))
		if turnErr != nil {
			return turnErr
		}
		m.publishNativeAttentionLocked(callCtx, freshRow, s, a.generation, notice, inputEpoch)
		for _, raw := range response.Turn.Items {
			var item sessionsrepo.NativeItem
			if e := json.Unmarshal(raw, &item); e != nil {
				return e
			}
			if e := m.repo.ApplyNativeItem(callCtx, id, epoch, thread, response.Turn.ID, item, response.Turn.Status != "inProgress", nil); e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil {
		m.failNativeControl(a, true)
		return "", e
	}
	m.noteEngaged(s)
	m.publishNativeStatus(callCtx, a)
	return response.Turn.ID, nil
}

func (m *Manager) HumanInterruptNativeTurnChecked(ctx context.Context, id, user string, scoped bool, epoch uint64, turn string, reauthorize func(context.Context) error) error {
	if turn == "" || len(turn) > 256 {
		return failure(core.Conflict, "native interrupt requires the exact active turn")
	}
	s, e := m.checkedSlot(ctx, id)
	if e != nil {
		return e
	}
	s.submit.Lock()
	defer s.submit.Unlock()
	a, e := m.nativeAdmission(ctx, id, user, scoped, epoch, reauthorize, func(n sessionsrepo.NativeState) error {
		if n.Phase != "interrupting" || n.ActiveTurnID != turn {
			return failure(core.Conflict, "native active turn changed before interrupt")
		}
		return nil
	})
	if e != nil {
		return e
	}
	if a.slot != s {
		return failure(core.Conflict, "native session slot changed")
	}
	if a.row.ProviderSessionID == nil {
		return failure(core.Conflict, "native thread is not attached")
	}
	if e = m.nativeCommit(ctx, a, func(ctx context.Context) error { return m.repo.BeginNativeInterrupt(ctx, id, epoch, turn) }); e != nil {
		return e
	}
	callCtx, cancel := context.WithTimeout(ctx, nativeControlTimeout)
	defer cancel()
	e = a.client.CallChecked(callCtx, "turn/interrupt", map[string]string{"threadId": *a.row.ProviderSessionID, "turnId": turn}, nil, a.acquire)
	if e != nil {
		if nativeDefinitiveRequestFailure(e) {
			_ = m.nativeCommit(context.WithoutCancel(ctx), a, func(ctx context.Context) error { return m.repo.RejectNativeInterrupt(ctx, id, epoch) })
		} else {
			m.failNativeControl(a, true)
		}
		return e
	}
	// `{}` acknowledges interrupt delivery. Status remains working until the
	// actual turn/completed notification is durably reduced by this generation.
	return m.nativeCommit(callCtx, a, func(callCtx context.Context) error { return nil })
}
