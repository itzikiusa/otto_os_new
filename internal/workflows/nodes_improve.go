package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/improve"
	"otto/internal/textutil"
	"strings"
)

// WorkflowImproveProviders preserves nodes/self_improve.rs's Value access:
// an array, including an empty one, wins over provider. Trimming filters only;
// it does not change the retained provider string or split commas.
func WorkflowImproveProviders(params json.RawMessage) []string {
	fields := bindingFields(params)
	out := []string{}
	var array []json.RawMessage
	raw := fields["providers"]
	if len(raw) > 0 && raw[0] == '[' && json.Unmarshal(raw, &array) == nil {
		for _, item := range array {
			var value string
			if len(item) > 0 && item[0] == '"' && json.Unmarshal(item, &value) == nil && strings.TrimSpace(value) != "" {
				out = append(out, value)
			}
		}
		return out
	}
	if value, ok := stringSpec(fields, "provider"); ok && strings.TrimSpace(value) != "" {
		out = append(out, value)
	}
	return out
}
func workflowImproveReply(runID, summary string, edits []improve.Edit) (json.RawMessage, []string) {
	type offer struct {
		ID        string           `json:"id"`
		Target    improve.Target   `json:"target"`
		TargetRef string           `json:"target_ref"`
		Kind      improve.EditKind `json:"kind"`
		Risk      improve.Risk     `json:"risk"`
		Rationale string           `json:"rationale"`
	}
	offered := make([]offer, 0, len(edits))
	logs := []string{fmt.Sprintf("self_improve: offered %d improvement(s) — none applied (run %s)", len(edits), runID)}
	for _, edit := range edits {
		offered = append(offered, offer{edit.ID, edit.Target, edit.TargetRef, edit.Kind, edit.Risk, edit.Rationale})
		logs = append(logs, fmt.Sprintf("  offer: [%s] %s — %s", edit.Risk, edit.TargetRef, textutil.ClipBytes(edit.Rationale, 160)))
	}
	return encodeRaw(struct {
		RunID   string  `json:"run_id"`
		Summary string  `json:"summary"`
		Offered int     `json:"offered"`
		Edits   []offer `json:"edits"`
	}{runID, summary, len(offered), offered}), logs
}
func (s *Service) executeSelfImprove(ctx context.Context, runID string, node Node) (json.RawMessage, []string, error) {
	engine := s.o.Improve
	if engine == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: self_improve (actual improvement engine unavailable)")
	}
	workspace, e := s.o.Store.RunWorkspaceID(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	run, e := engine.CreateRun(ctx, workspace, improve.TriggerManual)
	if e != nil {
		return nil, nil, core.Error{Kind: core.Internal, Detail: "self_improve: create run: " + e.Error()}
	}
	// The source node always proposes. Neither workspace Auto nor arbitrary node
	// autonomy fields may turn a workflow offer into an applied file edit.
	if e = engine.ExecuteRunWithAutonomyProviders(ctx, run.ID, workspace, improve.TriggerManual, improve.Propose, WorkflowImproveProviders(node.Params)); e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "self_improve: " + e.Error()}
	}
	summary := ""
	if settled, e := engine.GetRun(ctx, run.ID); e == nil {
		summary = settled.Summary
	}
	edits, e := engine.ListEditsByRun(ctx, run.ID)
	if e != nil {
		edits = nil
	}
	out, logs := workflowImproveReply(run.ID, summary, edits)
	return out, logs, nil
}
