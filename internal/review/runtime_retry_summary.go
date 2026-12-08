package review

import (
	"context"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/usage/budget"
)

func (r *Runtime) RetrySummarizer(ctx context.Context, caller auth.Context, id string, budgets *budget.Service, services PRServices) (Review, error) {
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
	review, e := r.o.Reviews.GetReview(setup, id)
	if e != nil {
		return Review{}, e
	}
	repo, e := r.gitHost.GetRepo(setup, review.RepoID)
	if e != nil {
		return Review{}, e
	}
	ws, e := r.o.Workspaces.Get(setup, repo.WorkspaceID)
	if e != nil {
		return Review{}, e
	}
	running := func() error {
		return core.Error{Kind: core.Invalid, Detail: "review is still running — wait for it to finish first"}
	}
	if review.Status == ReviewRunning {
		return Review{}, running()
	}
	if len(review.Agents) < 2 {
		return Review{}, core.Error{Kind: core.Invalid, Detail: "this review has no summarizer stage to retry"}
	}
	if e = ReviewBudgetGate(setup, repo.WorkspaceID, budgets); e != nil {
		return Review{}, e
	}
	hasContent := false
	for _, agent := range review.Agents[:len(review.Agents)-1] {
		for _, f := range agent.Findings {
			if trim(f.Body) != "" {
				hasContent = true
			}
		}
	}
	if !hasContent {
		return Review{}, core.Error{Kind: core.Invalid, Detail: "no stored agent findings with content to summarize — re-run the review instead"}
	}
	claimed, e := r.o.Reviews.TryBeginRerun(setup, id)
	if e != nil {
		return Review{}, e
	}
	if !claimed {
		return Review{}, running()
	}
	settled, e := r.o.Reviews.GetReview(setup, id)
	if e != nil {
		return Review{}, e
	}
	batches := make([][]Finding, 0, len(settled.Agents))
	for i, agent := range settled.Agents {
		if i+1 < len(settled.Agents) {
			batches = append(batches, agent.Findings)
		}
	}
	a, release := r.registerAttempt(r.ctx, id)
	r.emit(ws.ID, id, nil, string(ReviewRunning))
	launched = true
	go func() {
		defer r.tasks.Done()
		defer release()
		defer func() {
			if p := recover(); p != nil {
				slog.Warn("review summarizer retry panicked", "review", id, "panic", p)
			}
		}()
		if r.beforeSummaryRetry != nil {
			r.beforeSummaryRetry()
		}
		if r.cancelled(a.ctx, id) {
			return
		}
		wt, e := r.retryCheckout(a.ctx, repo, id, review.PRNumber, "-sum", services)
		if e == nil {
			defer r.releaseRetryCheckout(repo, wt)
			path := repo.Path
			if wt != nil {
				path = wt.Path
			}
			cfg := r.LoadConfigForRepo(a.ctx, repo.ID)
			if _, err := r.o.Reviews.DeleteDraftComments(a.ctx, id); err != nil {
				slog.Warn("summarizer retry clear drafts failed", "review", id, "error", err)
			}
			skip := "summarizer retry"
			e = r.summarizeAndPersist(a.ctx, RunReviewRequest{ReviewID: id, RepoID: repo.ID, WorkspaceID: ws.ID, RepoPath: path, PRNumber: review.PRNumber, ResolveSkip: &skip}, ws, caller.EffectiveUser, cfg.Summarizer, batches)
		}
		if r.cancelled(a.ctx, id) {
			return
		}
		if e != nil {
			note := e.Error()
			_ = r.transition(context.WithoutCancel(a.ctx), ws.ID, id, ReviewError, &note)
		} else {
			_ = r.transition(context.WithoutCancel(a.ctx), ws.ID, id, ReviewDone, nil)
		}
	}()
	return r.o.Reviews.GetReview(setup, id)
}
