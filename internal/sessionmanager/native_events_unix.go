//go:build darwin || linux

package sessionmanager

import (
	"context"
	"encoding/json"

	"otto/internal/codexapp"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

// The sole incoming consumer reduces the exact 0.165 stable wire profile.
// Writer admission precedes the short Manager.mu generation fence;
// lifecycle/submit are not acquired, so notifications can precede RPC replies.
func (m *Manager) reduceNativeMessage(ctx context.Context, row sessionmodel.Session, s *sessionState, g *nativeGeneration, message codexapp.Message) error {
	if message.Method == "serverRequest/resolved" {
		return m.resolveNativeRequest(ctx, row, s, g, message.Params)
	}
	switch message.Method {
	case "turn/started", "turn/completed", "item/started", "item/completed", "item/agentMessage/delta":
	default:
		return nil
	}
	var p struct {
		ThreadID string                  `json:"threadId"`
		TurnID   string                  `json:"turnId"`
		ItemID   string                  `json:"itemId"`
		Delta    string                  `json:"delta"`
		Turn     nativeWireTurn          `json:"turn"`
		Item     sessionsrepo.NativeItem `json:"item"`
	}
	if json.Unmarshal(message.Params, &p) != nil || p.ThreadID == "" {
		return failure(core.Conflict, "malformed native lifecycle notification")
	}
	return m.withNativeWriter(ctx, func(ctx context.Context) error {
		if m.sessions[row.ID] != s || !nativeAliveLocked(s) || s.native != g || s.nativeEpoch != g.epoch {
			return nil
		}
		state, e := m.repo.NativeState(ctx, row.ID)
		if e != nil {
			return e
		}
		if state.ThreadID == "" || p.ThreadID != state.ThreadID {
			return nil
		}
		var status sessionmodel.Status
		switch message.Method {
		case "turn/started", "turn/completed":
			if message.Method == "turn/started" && p.Turn.Status != "inProgress" || message.Method == "turn/completed" && p.Turn.Status != "completed" && p.Turn.Status != "interrupted" && p.Turn.Status != "failed" {
				return failure(core.Conflict, "invalid native lifecycle notification status")
			}
			inputEpoch := s.inputEpoch
			freshRow, readErr := m.repo.Get(ctx, row.ID)
			if readErr != nil {
				return readErr
			}
			var notice *sessionsrepo.NativeNotice
			notice, e = m.repo.ApplyObservedNativeTurn(ctx, row.ID, g.epoch, p.ThreadID, p.Turn.ID, p.Turn.Status, turnAttentionWanted(freshRow))
			if e == nil {
				m.publishNativeAttentionLocked(ctx, freshRow, s, g, notice, inputEpoch)
				if p.Turn.Status != "inProgress" {
					for handle, pending := range g.requests {
						if pending.view.TurnID == p.Turn.ID {
							delete(g.requests, handle)
						}
					}
				}
			}
			if e == nil {
				for _, raw := range p.Turn.Items {
					var item sessionsrepo.NativeItem
					if e = json.Unmarshal(raw, &item); e != nil {
						break
					}
					if e = m.repo.ApplyNativeItem(ctx, row.ID, g.epoch, p.ThreadID, p.Turn.ID, item, p.Turn.Status != "inProgress", nil); e != nil {
						break
					}
				}
				if e == nil {
					if fresh, readErr := m.repo.Get(ctx, row.ID); readErr == nil {
						status = fresh.Status
					} else {
						e = readErr
					}
				}
			}
		case "item/started", "item/completed":
			e = m.repo.ApplyNativeItem(ctx, row.ID, g.epoch, p.ThreadID, p.TurnID, p.Item, message.Method == "item/completed", nil)
		case "item/agentMessage/delta":
			e = m.repo.ApplyNativeItem(ctx, row.ID, g.epoch, p.ThreadID, p.TurnID, sessionsrepo.NativeItem{ID: p.ItemID, Type: "agentMessage"}, false, &p.Delta)
		}
		if e != nil {
			_ = m.repo.DisconnectNative(context.WithoutCancel(ctx), row.ID, g.epoch, true)
		}
		if e == nil && status != "" {
			m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: status})
		}
		if e == nil {
			m.publishNativeControlLocked(ctx, row.ID, s, g)
		}
		return e
	})
}
