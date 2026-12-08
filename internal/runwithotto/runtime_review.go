package runwithotto

import (
	"context"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"strings"
)

const noChangesError = "the agent produced no changes — nothing to review or open a PR for"

func (r *Runtime) stageReview(ctx context.Context, run Run) error {
	if run.RepoID == nil {
		return nil
	} // Source explicitly skips an unresolved repo.
	if run.WorktreePath == nil {
		return noWorktree()
	}
	var base *string
	if run.BaseCommit != nil && strings.TrimSpace(*run.BaseCommit) != "" {
		base = run.BaseCommit
	}
	launched, err := r.o.Reviews.LaunchBranchReview(ctx, review.BranchReviewRequest{RepoID: *run.RepoID, WorktreePath: *run.WorktreePath, Base: base, ForRun: &run.ID}, r.o.Budget, r.o.Service.repo)
	if err != nil {
		return err
	}
	if launched.NoChanges {
		return core.Error{Kind: core.Invalid, Detail: noChangesError}
	}
	budget, err := r.o.Reviews.ReviewWaitBudgetSeconds(ctx, *run.RepoID, int(launched.DiffBytes))
	if err != nil {
		return err
	}
	total, _, blocking, err := r.pollReview(ctx, launched.ReviewID, budget)
	if err != nil {
		return err
	}
	totalCount, blockingCount := int64(total), int64(blocking)
	return r.o.Service.repo.SetFields(ctx, run.ID, Patch{FindingsTotal: &totalCount, FindingsBlocking: &blockingCount})
}
func (r *Runtime) stageDraftPR(ctx context.Context, run Run) error {
	if run.WorktreePath == nil {
		return noWorktree()
	}
	base := ""
	if run.BaseBranch != nil && strings.TrimSpace(*run.BaseBranch) != "" {
		base = *run.BaseBranch
	}
	// Source draft_pr_core takes the run workspace and actual worktree separately
	// from the registered repo. This trusted value selects the same shared core;
	// HTTP cannot override workspace/path or invent a run association.
	if _, err := r.workspaces.Get(ctx, run.WorkspaceID); err != nil {
		return err
	}
	user, err := r.users.Get(ctx, run.CreatedBy)
	if err != nil {
		return err
	}
	draft, err := r.draftPRForRun(ctx, user, run, base)
	if err == nil {
		value := sourceMeta("title", draft.Title, "description", draft.Description, "source_branch", draft.SourceBranch, "target_branch", draft.TargetBranch)
		if draft.SessionID != nil {
			value.Set("session_id", *draft.SessionID)
		}
		raw, _ := orderedjson.Marshal(value)
		serialized := string(raw)
		if err = r.o.Service.repo.SetFields(ctx, run.ID, Patch{PRDraftJSON: &serialized}); err != nil {
			return err
		}
	} else {
		stage := string(StatusDraftingPR)
		_, _ = r.o.Service.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "note", Status: &stage, Message: "PR draft skipped: " + err.Error()})
	}
	r.bestEffortPush(ctx, run)
	return nil
}
func (r *Runtime) bestEffortPush(ctx context.Context, run Run) {
	if run.RepoID == nil || run.WorktreePath == nil {
		return
	}
	repo, err := r.o.Service.gitHost.GetRepo(ctx, *run.RepoID)
	if err != nil || repo.GitAccountID == nil {
		return
	}
	r.o.Service.gitHost.PushBestEffort(ctx, *run.WorktreePath, repo)
}
