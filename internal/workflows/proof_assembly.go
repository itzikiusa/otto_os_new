package workflows

import (
	"context"
	"otto/internal/proof"
)

// assembleWorkflowProof preserves the source's best-effort evidence policy.
// Artifact title collisions intentionally share the actual Proof upsert key.
func (s *Service) assembleWorkflowProof(ctx context.Context, wf Workflow, runID string, states []NodeRunState) *string {
	host := s.o.Proof
	if host == nil {
		return nil
	}
	pack, e := host.Gate(ctx, proof.WorkItemWorkflowRun, runID, wf.WorkspaceID, wf.Name, "otto")
	if e != nil {
		return nil
	}
	var byValue, noteValue, atValue any
	var by, note, at *string
	if e := s.o.Store.db.Reader.QueryRowContext(ctx, "SELECT approved_by, approval_note, approved_at FROM workflow_runs WHERE id=?", runID).Scan(&byValue, &noteValue, &atValue); e == nil {
		if v, ok := byValue.(string); ok {
			by = &v
		}
		if v, ok := noteValue.(string); ok {
			note = &v
		}
		if v, ok := atValue.(string); ok {
			at = &v
		}
	}
	lookup := map[string]NodeRunState{}
	for _, state := range states {
		lookup[state.NodeID] = state
	}
	for _, node := range wf.Graph.Nodes {
		title := node.Kind
		if node.Name != "" {
			title += ": " + node.Name
		}
		kind, status, body := proof.ArtifactLog, proof.ArtifactInfo, "(no output)"
		metadata := map[string]any{"node_kind": node.Kind, "node_id": node.ID}
		if node.Kind == "human_approval" {
			kind, status, body = proof.ArtifactApproval, proof.ArtifactFailed, "Not approved"
			if by != nil {
				status = proof.ArtifactPassed
				body = "Approved by " + *by
			}
			metadata = map[string]any{"approved_by": by, "approval_note": note, "approved_at": at, "node_id": node.ID}
		} else if st, ok := lookup[node.ID]; ok {
			if st.Status == NodeSuccess {
				status = proof.ArtifactPassed
			} else if st.Status == NodeError {
				status = proof.ArtifactFailed
			}
			if st.Output != nil {
				body = prettyValue(st.Output)
			}
		}
		_, _ = host.UpsertContentArtifact(ctx, pack, kind, title, body, status, metadata, "otto")
	}
	_, _ = host.RecomputeAndEmit(ctx, pack.ID)
	return &pack.ID
}
