package runwithotto

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/core"
)

// Advance is actual source stage orchestration. Duplicate drives return without
// running a stage; every successful state change still requires the durable CAS.
func (r *Runtime) Advance(ctx context.Context, id string) {
	ctx, done, err := r.admit(ctx)
	if err != nil {
		return
	}
	defer done()
	token, release, ok := r.engine.claim(id)
	if !ok {
		return
	}
	defer func() { release(); r.retireOwnedRun(ctx, id) }()
	stage, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(token, cancel)
	defer func() { stop(); cancel() }()
	for {
		run, err := r.o.Service.repo.Get(stage, id)
		if err != nil || run.Status.Terminal() || run.Status == StatusAwaitingApproval {
			return
		}
		current := run.Status
		err = r.runStage(stage, run)
		if stage.Err() != nil {
			return
		}
		if err != nil {
			r.fail(stage, run, err.Error())
			return
		}
		next, ok := current.NextOnSuccess()
		if !ok {
			return
		}
		changed, err := r.o.Service.repo.SetStatusCAS(stage, id, current, next)
		if err != nil || !changed {
			return
		}
		r.afterTransition(stage, id, next)
	}
}
func (r *Runtime) spawnAdvance(id string) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return
	}
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		if r.ctx.Err() == nil {
			r.Advance(r.ctx, id)
		}
	}()
}
func (r *Runtime) runStage(ctx context.Context, run Run) error {
	switch run.Status {
	case StatusQueued, StatusBuildingContext:
		return nil // Exact source transition-only stages; packet is rebuilt at execute.
	case StatusResolvingSource:
		return r.stageResolve(ctx, run)
	case StatusProvisioning:
		return r.stageProvision(ctx, run)
	case StatusExecuting:
		return r.stageExecute(ctx, run)
	case StatusProving:
		return r.stageProve(ctx, run)
	case StatusReviewing:
		return r.stageReview(ctx, run)
	case StatusDraftingPR:
		return r.stageDraftPR(ctx, run)
	case StatusAwaitingApproval, StatusCompleted, StatusFailed, StatusRejected, StatusCancelled:
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: "unknown run stage"}
}
func (r *Runtime) afterTransition(ctx context.Context, id string, status Status) {
	run, err := r.o.Service.repo.Get(ctx, id)
	if err != nil {
		return
	}
	stage := string(status)
	_, _ = r.o.Service.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "stage_enter", Status: &stage, Message: stageMessage(run, status)})
	r.emit(run)
	r.project(ctx, run)
	switch status {
	case StatusAwaitingApproval:
		r.postOrigin(ctx, run, approvalPrompt(run))
		r.o.Service.DeliverCallback(ctx, run, r.o.CallbackGuard)
	case StatusCompleted:
		r.postOrigin(ctx, run, completionMessage(run))
		r.o.Service.DeliverCallback(ctx, run, r.o.CallbackGuard)
	}
}
func (r *Runtime) fail(ctx context.Context, run Run, message string) {
	changed, err := r.o.Service.repo.SetError(ctx, run.ID, message)
	if err != nil {
		slog.Warn("set run error", "run", run.ID, "error", err)
		return
	}
	if !changed {
		slog.Info("stage error after run ended ignored", "run", run.ID)
		return
	}
	stage := string(StatusFailed)
	_, _ = r.o.Service.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "stage_error", Status: &stage, Message: fmt.Sprintf("Failed during %s: %s", run.Status, message)})
	if fresh, err := r.o.Service.repo.Get(ctx, run.ID); err == nil {
		r.stopOwnedWork(ctx, fresh)
		r.emit(fresh)
		r.project(ctx, fresh)
		r.postOrigin(ctx, fresh, "❌ Run failed: "+message)
		r.o.Service.DeliverCallback(ctx, fresh, r.o.CallbackGuard)
	}
}
