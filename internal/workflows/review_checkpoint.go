package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"strings"
)

// WorkflowReviewCheckpoint records the original node request as well as the
// exact content/configuration actually resolved by the shared Review runtime.
func WorkflowReviewCheckpoint(node Node, input json.RawMessage, iteration *uint64, targetIndex int, label string, snapshot review.BranchReviewSnapshot) WorkflowCheckpoint {
	iter := uint64(0)
	if iteration != nil {
		iter = *iteration
	}
	cp := WorkflowCheckpoint{NodeID: fmt.Sprintf("%s#review.%d", node.ID, targetIndex), LoopID: strings.SplitN(node.ID, "#", 2)[0], Iteration: iter, StepIndex: uint64(targetIndex), Kind: node.Kind, Name: displayName(node) + " — " + label, Status: NodePending, Input: encodeRaw(map[string]any{
		"request": map[string]any{"params": json.RawMessage(cloneRaw(node.Params)), "input": json.RawMessage(cloneRaw(input)), "iteration": iteration, "target": targetIndex},
		"repo_id": snapshot.Request.RepoID, "worktree": snapshot.Request.WorktreePath, "base": snapshot.Resolved.DiffRef, "head": snapshot.Head, "diff_sha256": snapshot.DiffSHA256, "config": snapshot.Request.ConfigOverride, "mode": snapshot.Request.ModeOverride, "jira_context": snapshot.Request.JiraContext, "run_context": snapshot.Request.RunContext,
	}), Logs: []string{}, UpdatedAt: chronotime.Now()}
	return cp
}

type workflowReviewLaunch struct {
	ID, Base           string
	NoChanges, Adopted bool
	Done               <-chan struct{}
}

// launchWorkflowReview prepares through the actual Git/Review runtime, adopts
// only identical durable requests, and saves its child association before Start.
func (s *Service) launchWorkflowReview(ctx context.Context, h *WorkflowReviewHost, runID string, node Node, input json.RawMessage, iteration *uint64, targetIndex int, label string, q review.BranchReviewRequest) (workflowReviewLaunch, error) {
	q.FreezeForWorkflow = true
	prepared, e := h.Runtime.PrepareBranchReview(ctx, q)
	if e != nil {
		return workflowReviewLaunch{}, e
	}
	snapshot := prepared.Snapshot()
	cp := WorkflowReviewCheckpoint(node, input, iteration, targetIndex, label, snapshot)
	canceled := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.o.Store.IsCanceled(ctx, runID) {
			return conflict("workflow canceled before review launch")
		}
		return nil
	}
	if e = canceled(); e != nil {
		return workflowReviewLaunch{}, e
	}
	prior, e := s.o.Store.Checkpoint(ctx, runID, cp.NodeID)
	if e != nil {
		return workflowReviewLaunch{}, e
	}
	if prior != nil {
		old, oldErr := orderedjson.Decode(prior.Input)
		current, currentErr := orderedjson.Decode(cp.Input)
		if oldErr == nil && currentErr == nil && expr.ValueEqual(old, current) {
			if id, ok := stringSpec(bindingFields(prior.Output), "review_id"); ok {
				if row, e := h.Runtime.Repository().ReviewHead(ctx, id); e == nil && review.ReviewAdoptable(row) {
					rememberSkipReview(ctx, row.ID)
					return workflowReviewLaunch{ID: row.ID, Base: snapshot.Resolved.Branch, NoChanges: snapshot.NoChanges, Adopted: true}, nil
				}
			}
		}
	}
	if e = canceled(); e != nil {
		return workflowReviewLaunch{}, e
	}
	row, e := prepared.Create(ctx, h.Budgets)
	if e != nil {
		return workflowReviewLaunch{}, e
	}
	rememberSkipReview(ctx, row.ID)
	cp.Status = NodeSuccess
	cp.Attempts = 1
	cp.Output = encodeRaw(map[string]any{"review_id": row.ID, "base": snapshot.Resolved.Branch, "no_changes": snapshot.NoChanges})
	cp.UpdatedAt = chronotime.Now()
	if e = s.o.Store.SaveCheckpoint(ctx, runID, cp); e != nil {
		_ = prepared.AssociationFailed(ctx)
		return workflowReviewLaunch{}, e
	}
	if e = canceled(); e != nil {
		_ = h.Runtime.Cancel(ctx, row.ID)
		return workflowReviewLaunch{}, e
	}
	launch, e := prepared.Start(ctx)
	if e != nil {
		return workflowReviewLaunch{}, e
	}
	return workflowReviewLaunch{ID: launch.ReviewID, Base: launch.Resolved.Branch, NoChanges: launch.NoChanges, Done: launch.Done}, nil
}
