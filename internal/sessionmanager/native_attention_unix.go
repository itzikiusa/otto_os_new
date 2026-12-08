//go:build darwin || linux

package sessionmanager

import (
	"context"
	"strconv"

	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

// Caller holds Manager.mu. The actual accepted native transition supplies the
// immutable original tuple; a current snapshot/revision is never a producer.
func (m *Manager) publishNativeAttentionLocked(ctx context.Context, row sessionmodel.Session, s *sessionState, g *nativeGeneration, notice *sessionsrepo.NativeNotice, inputEpoch uint64) {
	if notice == nil {
		return
	}
	owned := m.sessions[row.ID] == s && !s.removed && nativeAliveLocked(s) && s.native == g && s.nativeEpoch == g.epoch && notice.Epoch == g.epoch && s.inputEpoch == inputEpoch
	if !owned || ctx.Err() != nil || m.shuttingDown.Load() || !turnAttentionWanted(row) || m.events == nil {
		_ = m.repo.FinishNativeNotice(context.WithoutCancel(ctx), *notice, true)
		return
	}
	claimed, e := m.repo.ClaimNativeNoticeDelivery(ctx, *notice)
	if e != nil || !claimed {
		return
	}
	epoch, revision := strconv.FormatUint(notice.Epoch, 10), strconv.FormatUint(notice.Revision, 10)
	// Opaque identity and exact decimal ordering are original journal data, never
	// current generic control revision, wall-clock age, or a secret-answer hash.
	_, _ = m.events.Publish(events.SessionAttention{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Reason: notice.Kind, NoticeID: &notice.ID, Epoch: &epoch, Revision: &revision})
}
