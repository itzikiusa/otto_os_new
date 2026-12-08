package runwithotto

import (
	"context"
	"fmt"
	"log/slog"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
	"time"
)

func (r *Runtime) Launch(ctx context.Context, workspace, creator string, origin Origin, meta LaunchOrigin, req LaunchRequest) (Run, error) {
	ctx, done, err := r.admit(ctx)
	if err != nil {
		return Run{}, err
	}
	defer done()
	source, err := DetermineSource(req, origin, meta)
	if err != nil {
		return Run{}, err
	}
	if req.RepoID != nil && *req.RepoID != "" {
		if err = r.o.Sources.checkRepo(ctx, workspace, creator, *req.RepoID); err != nil {
			return Run{}, err
		}
	}
	goal := ""
	var summary *string
	if source.Kind == SourceChannel {
		seed := ""
		if req.SeedText != nil {
			seed = *req.SeedText
		}
		goal = seed
		if strings.TrimSpace(goal) == "" {
			goal = "Handle this request."
		}
		summary = &seed
	}
	title := fmt.Sprintf("Run: %s %s", source.Kind, source.Ref)
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		title = *req.Title
	}
	provider, err := r.o.Providers.ResolveForWorkspace(ctx, workspace, req.Provider)
	if err != nil {
		return Run{}, err
	}
	model := ""
	if req.Model != nil {
		model = strings.TrimSpace(*req.Model)
	}
	mode := SingleAgent
	if req.Mode != nil {
		mode = *req.Mode
	}
	repo := req.RepoID
	if repo != nil && *repo == "" {
		repo = nil
	}
	auto := req.AutoOpenPR != nil && *req.AutoOpenPR
	run, err := r.o.Service.repo.Create(ctx, NewRun{WorkspaceID: workspace, Title: title, SourceKind: source.Kind, SourceRef: source.Ref, SourceURL: source.URL, Goal: goal, Mode: mode, Provider: provider, Model: model, RepoID: repo, OriginKind: origin, OriginChat: meta.KindChat, OriginThread: meta.Thread, OriginUser: meta.User, CallbackURL: meta.CallbackURL, AutoOpenPR: auto, ContextSummary: summary, CreatedBy: creator})
	if err != nil {
		return Run{}, err
	}
	r.project(ctx, run)
	stage := string(StatusQueued)
	_, _ = r.o.Service.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "note", Status: &stage, Message: "Queued via " + string(origin)})
	r.spawnAdvance(run.ID)
	return run, nil
}
func (r *Runtime) Approve(ctx context.Context, id string, req ApproveRequest, approver string) (Run, error) {
	ctx, done, err := r.admit(ctx)
	if err != nil {
		return Run{}, err
	}
	defer done()
	run, err := r.o.Service.repo.Get(ctx, id)
	if err != nil {
		return run, err
	}
	if run.Status != StatusAwaitingApproval {
		return run, core.Error{Kind: core.Invalid, Detail: "run is not awaiting approval"}
	}
	decision := ParseDecision(req.Decision)
	target := StatusDraftingPR
	verdict := "approved"
	if decision == DecisionReject {
		target = StatusRejected
		verdict = "rejected"
	} else if decision != DecisionApprove {
		return run, core.Error{Kind: core.Invalid, Detail: "decision must be 'approve' or 'reject'"}
	}
	changed, err := r.o.Service.repo.SetStatusCAS(ctx, id, StatusAwaitingApproval, target)
	if err != nil {
		return run, err
	}
	if !changed {
		return run, core.Error{Kind: core.Conflict, Detail: "run already moved"}
	}
	now := chronotime.Now().RFC3339()
	if err = r.o.Service.repo.SetFields(ctx, id, Patch{ApprovalDecision: &verdict, ApprovedBy: &approver, ApprovedAt: &now}); err != nil {
		return run, err
	}
	message := "Run " + verdict
	if req.Note != nil && strings.TrimSpace(*req.Note) != "" {
		message += ": " + *req.Note
	}
	stage := string(run.Status)
	_, _ = r.o.Service.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "approval", Status: &stage, Message: message})
	if fresh, err := r.o.Service.repo.Get(ctx, id); err == nil {
		r.emit(fresh)
		if target == StatusRejected {
			r.project(ctx, fresh)
			r.o.Service.DeliverCallback(ctx, fresh, r.o.CallbackGuard)
		}
	}
	if target == StatusRejected {
		r.o.Service.RemoveWorktree(ctx, run)
	} else {
		r.spawnAdvance(id)
	}
	return r.o.Service.repo.Get(ctx, id)
}
func (r *Runtime) Cancel(ctx context.Context, id string) (Run, error) {
	ctx, done, err := r.admit(ctx)
	if err != nil {
		return Run{}, err
	}
	defer done()
	run, err := r.o.Service.repo.Get(ctx, id)
	if err != nil {
		return run, err
	}
	if run.Status.Terminal() {
		if run.Status == StatusFailed || run.Status == StatusCancelled {
			r.stopOwnedWork(ctx, run)
		}
		return run, nil
	}
	changed, err := r.o.Service.repo.CancelIfActive(ctx, id)
	if err != nil {
		return run, err
	}
	if !changed {
		return r.o.Service.repo.Get(ctx, id)
	}
	stage := string(StatusCancelled)
	_, _ = r.o.Service.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "note", Status: &stage, Message: "Run cancelled"})
	r.engine.Cancel(id)
	if !r.engine.WaitIdle(ctx, id, 10*time.Second) {
		slog.Warn("run stage still in flight 10s after cancel", "run", id)
	}
	if !r.o.Service.AwaitProvisioning(ctx, id, 60*time.Second) {
		slog.Warn("worktree provisioning still running 60s after cancel", "run", id)
	}
	fresh, err := r.o.Service.repo.Get(ctx, id)
	if err != nil {
		fresh = run
	}
	r.stopOwnedWork(ctx, fresh)
	r.emit(fresh)
	r.project(ctx, fresh)
	r.o.Service.DeliverCallback(ctx, fresh, r.o.CallbackGuard)
	r.o.Service.RemoveWorktree(ctx, fresh)
	return r.o.Service.repo.Get(ctx, id)
}
func (r *Runtime) OpenPR(ctx context.Context, id string) (PRSummary, error) {
	ctx, done, err := r.admit(ctx)
	if err != nil {
		return PRSummary{}, err
	}
	defer done()
	return r.o.Service.OpenPR(ctx, id)
}
