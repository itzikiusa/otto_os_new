package review

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/core"
	"otto/internal/usage/budget"
)

func ReviewBudgetGate(ctx context.Context, workspace string, budgets *budget.Service) error {
	if budgets == nil {
		return core.Error{Kind: core.Upstream, Detail: "review budget service unavailable"}
	}
	verdict := budgets.CheckBudget(ctx, workspace, "")
	if verdict.Blocked {
		reason := "cap reached"
		if verdict.Reason != nil {
			reason = *verdict.Reason
		}
		return core.Error{Kind: core.Invalid, Detail: "Budget exceeded — review blocked: " + reason}
	}
	return nil
}

// StartLocalReview is trusted service orchestration; HTTP checks caller feature
// and workspace authority first. It never mutates the working checkout.
func (r *Runtime) StartLocalReview(ctx context.Context, repo RepoRef, base string, budgets *budget.Service) (Review, error) {
	if e := r.admit(); e != nil {
		return Review{}, e
	}
	launched := false
	defer func() {
		if !launched {
			r.tasks.Done()
		}
	}()
	setup, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	if e := ReviewBudgetGate(setup, repo.WorkspaceID, budgets); e != nil {
		return Review{}, e
	}
	var want *string
	if trim(base) != "" {
		want = &base
	}
	resolved, e := r.gitHost.ResolveBase(setup, repo.Path, want)
	if e != nil {
		return Review{}, e
	}
	diff, e := r.gitHost.ReviewDiffText(setup, repo.Path, resolved.DiffRef)
	if e != nil {
		return Review{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("git diff failed: %v", e)}
	}
	row, e := r.o.Reviews.CreateReview(setup, repo.ID, 0)
	if e != nil {
		return Review{}, e
	}
	if trim(diff) == "" {
		r.emit(repo.WorkspaceID, row.ID, nil, string(ReviewRunning))
		launched = true
		go func() { defer r.tasks.Done(); _ = r.transition(r.ctx, repo.WorkspaceID, row.ID, ReviewDone, nil) }()
		return row, nil
	}
	ws, e := r.o.Workspaces.Get(setup, repo.WorkspaceID)
	if e != nil {
		return Review{}, e
	}
	var branches *Branches
	if source, e := r.gitHost.CurrentBranch(setup, repo.Path); e == nil && source != "" {
		branches = &Branches{Source: source, Dest: base, CheckedOut: true}
	}
	r.emit(ws.ID, row.ID, nil, string(ReviewRunning))
	request := RunReviewRequest{ReviewID: row.ID, RepoID: repo.ID, WorkspaceID: ws.ID, RepoPath: repo.Path, DiffText: diff, PRNumber: 0, Branches: branches}
	launched = true
	go func() {
		defer r.tasks.Done()
		defer func() {
			if p := recover(); p != nil {
				slog.Warn("review task panicked", "review", row.ID, "panic", p)
			}
		}()
		if e := r.runReviewAccepted(r.ctx, request); e != nil {
			slog.Warn("local review failed", "review", row.ID, "error", e)
		}
	}()
	return row, nil
}
