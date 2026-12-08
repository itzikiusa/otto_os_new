package improve

import (
	"context"
	"log/slog"
	"otto/internal/events"
)

// processProposalEdits is the shared original feedback application/event loop.
// Reading proposed targets never changes the configured apply authority.
func (s *FeedbackService) processProposalEdits(ctx context.Context, root, ws, id string, edits []ProposedEdit, cfg Config) (int64, int64) {
	var applied, pending int64
	for _, edit := range edits {
		status, err := s.processEdit(ctx, root, ws, id, edit, cfg)
		if err != nil {
			slog.Warn("self-improvement: dropped edit", "error", err)
			continue
		}
		if status == "applied" {
			applied++
		} else {
			pending++
		}
		if rows, err := s.repo.listEdits(ctx, id); err == nil && len(rows) > 0 {
			last := rows[len(rows)-1]
			if status == "applied" {
				s.publish(events.ImprovementEditApplied{WorkspaceID: ws, RunID: id, EditID: last.ID, TargetRef: edit.TargetRef})
			} else {
				s.publish(events.ImprovementApprovalPending{WorkspaceID: ws, RunID: id, EditID: last.ID, TargetRef: edit.TargetRef})
				s.publish(events.ImprovementUpdated{Kind: "approval_pending", ID: &last.ID})
			}
		}
	}
	return applied, pending
}
