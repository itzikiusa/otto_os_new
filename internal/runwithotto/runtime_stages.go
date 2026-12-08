package runwithotto

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/agentrun"
	"otto/internal/automation"
	"otto/internal/core"
	"otto/internal/proof"
)

const executionNoProgress = 300 * time.Second
const goalLoopPollMax = 7200
const goalLoopPollEvery = 2 * time.Second

func noResolvedRepo() error {
	return core.Error{Kind: core.Internal, Detail: "run has no resolved repo"}
}
func noWorktree() error { return core.Error{Kind: core.Internal, Detail: "run has no worktree"} }
func (r *Runtime) stageResolve(ctx context.Context, run Run) error {
	repo, err := r.o.Sources.ResolveRepo(ctx, run.WorkspaceID, run.CreatedBy, run.RepoID, run.SourceKind, run.SourceRef)
	if err != nil {
		return err
	}
	base := r.o.Service.gitHost.CurrentOrDefaultBranch(ctx, repo.Path)
	if err = r.o.Service.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID, RepoPath: &repo.Path, BaseBranch: base}); err != nil {
		return err
	}
	resolved, err := r.o.Sources.Resolve(ctx, run, repo)
	if err != nil {
		return err
	}
	var title *string
	if strings.TrimSpace(run.Title) == "" {
		title = &resolved.Title
	}
	return r.o.Service.repo.SetFields(ctx, run.ID, Patch{Title: title, Goal: &resolved.Goal, SourceURL: resolved.SourceURL, ContextSummary: &resolved.BodyMD})
}
func (r *Runtime) stageProvision(ctx context.Context, run Run) error {
	if run.Mode != SingleAgent {
		return nil
	} // Source goal mode provisions in Start.
	if run.RepoID == nil {
		return noResolvedRepo()
	}
	repo, err := r.o.Service.gitHost.GetRepo(ctx, *run.RepoID)
	if err != nil {
		return err
	}
	branch, path, base, err := r.o.Service.ProvisionWorktree(ctx, run, repo)
	if err != nil {
		return err
	}
	return r.o.Service.repo.SetFields(ctx, run.ID, Patch{Branch: &branch, WorktreePath: &path, BaseCommit: &base})
}
func reconstructSource(run Run) ResolvedSource {
	body := ""
	if run.ContextSummary != nil {
		body = *run.ContextSummary
	}
	return ResolvedSource{Title: run.Title, BodyMD: body, Goal: run.Goal, SourceURL: run.SourceURL}
}
func (r *Runtime) stageExecute(ctx context.Context, run Run) error {
	if run.Mode == GoalLoop {
		return r.executeGoalLoop(ctx, run)
	}
	return r.executeSingleAgent(ctx, run)
}
func (r *Runtime) executeSingleAgent(ctx context.Context, run Run) error {
	if run.WorktreePath == nil {
		return noWorktree()
	}
	if run.RepoID == nil {
		return noResolvedRepo()
	}
	repo, err := r.o.Service.gitHost.GetRepo(ctx, *run.RepoID)
	if err != nil {
		return err
	}
	packet := BuildPacket(run, reconstructSource(run), repo)
	var model *string
	if value := strings.TrimSpace(run.Model); value != "" {
		model = &value
	}
	provider := strings.TrimSpace(run.Provider)
	if provider == "" {
		provider = "claude"
	}
	var reply string
	if provider == "claude" {
		reply, err = r.o.Orchestrator.RunAgent(ctx, packet.Prompt, *run.WorktreePath, model, executionNoProgress)
	} else {
		ws, e := r.workspaces.Get(ctx, run.WorkspaceID)
		if e != nil {
			return e
		}
		user, e := r.users.Get(ctx, run.CreatedBy)
		if e != nil {
			return e
		}
		meta := sourceMeta("source", "run_with_otto", "run_id", run.ID, "cwd", *run.WorktreePath)
		if model != nil {
			meta.Set("model", *model)
		}
		raw, e := json.Marshal(meta)
		if e != nil {
			return e
		}
		short := run.ID
		if len(short) > 8 {
			short = short[:8]
		}
		result, e := r.o.Turns.RunSessionTurn(ctx, ws, user, agentrun.TurnRequest{Title: "Run with Otto · " + short, CWD: *run.WorktreePath, Provider: provider, Prompt: packet.Prompt, Meta: raw, StuckAfter: executionNoProgress})
		reply, err = result.Reply, e
	}
	if err != nil {
		return err
	}
	summary := clipUTF8(reply, 4000)
	return r.o.Service.repo.SetFields(ctx, run.ID, Patch{ContextSummary: &packet.Summary, ResultSummary: &summary})
}
func (r *Runtime) executeGoalLoop(ctx context.Context, run Run) error {
	if run.RepoID == nil {
		return noResolvedRepo()
	}
	repo, err := r.o.Service.gitHost.GetRepo(ctx, *run.RepoID)
	if err != nil {
		return err
	}
	definition := automation.GoalLoopDefinition{Title: run.Title, Summary: run.Goal, Objectives: []string{}, AcceptanceCriteria: []automation.AcceptanceCriterion{{ID: "c1", Text: run.Goal, Verify: "A reviewer confirms the goal is met.", VerifyKind: "manual"}}, Constraints: []string{}, OutOfScope: []string{}}
	config := automation.DefaultGoalLoopConfig()
	for i := range config.Executors {
		if p := strings.TrimSpace(run.Provider); p != "" {
			config.Executors[i].Provider = p
		}
		if m := strings.TrimSpace(run.Model); m != "" {
			config.Executors[i].Model = m
		}
	}
	loop, err := r.goals.Create(ctx, automation.NewGoalLoop{WorkspaceID: run.WorkspaceID, Name: run.Title, RepoPath: repo.Path, Definition: definition, Limits: automation.DefaultGoalLoopLimits(), Config: config, CreatedBy: run.CreatedBy})
	if err != nil {
		return err
	}
	if err = r.o.Service.repo.SetFields(ctx, run.ID, Patch{GoalLoopID: &loop.ID}); err != nil {
		return err
	}
	if err = r.o.Goals.Start(ctx, loop.ID); err != nil {
		return err
	}
	loop, err = r.pollGoalLoop(ctx, loop.ID)
	if err != nil {
		return err
	}
	if loop.Branch == nil {
		return core.Error{Kind: core.Internal, Detail: "goal loop produced no branch"}
	}
	base := ""
	if loop.BaseCommit != nil {
		base = *loop.BaseCommit
	}
	path := filepath.Join(r.o.Service.o.DataDir, "otto-runs", run.ID, "work")
	if err = r.o.Service.gitHost.WorktreeAttach(ctx, repo.Path, path, *loop.Branch); err != nil {
		return err
	}
	return r.o.Service.repo.SetFields(ctx, run.ID, Patch{Branch: loop.Branch, BaseCommit: &base, WorktreePath: &path, ResultSummary: loop.Summary})
}
func (r *Runtime) pollGoalLoop(ctx context.Context, id string) (automation.GoalLoop, error) {
	for i := 0; i < goalLoopPollMax; i++ {
		loop, err := r.goals.Get(ctx, id)
		if err != nil {
			return loop, err
		}
		if loop.Status == automation.GoalSucceeded {
			return loop, nil
		}
		if loop.Status.IsTerminal() {
			return loop, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("goal loop ended as %s — execution did not succeed", loop.Status)}
		}
		timer := time.NewTimer(goalLoopPollEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return automation.GoalLoop{}, ctx.Err()
		case <-timer.C:
		}
	}
	_ = r.o.Goals.Stop(ctx, id)
	return automation.GoalLoop{}, core.Error{Kind: core.Internal, Detail: "goal loop exceeded 4h — stopped"}
}
func (r *Runtime) stageProve(ctx context.Context, run Run) error {
	if run.WorktreePath == nil {
		return noWorktree()
	}
	base := ""
	if run.BaseCommit != nil {
		base = *run.BaseCommit
	}
	pack, err := r.o.Service.o.Proof.Gate(ctx, proof.WorkItemTask, run.ID, run.WorkspaceID, run.Title, run.CreatedBy)
	if err != nil {
		return err
	}
	if err = r.o.Service.o.Proof.Repository().SetRepoLink(ctx, pack.ID, run.RepoID, nil); err != nil {
		return err
	}
	reader, closeGit := r.o.Service.gitHost.OpenProofGitReader(*run.WorktreePath)
	if closeGit != nil {
		defer closeGit()
	}
	if _, err = r.o.Service.o.Proof.AssembleDiffFrom(ctx, pack, reader, &base); err != nil {
		return err
	}
	if run.ResultSummary != nil && *run.ResultSummary != "" {
		_, _ = r.o.Service.o.Proof.UpsertContentArtifact(ctx, pack, proof.ArtifactSelfReview, "Agent self-review", *run.ResultSummary, proof.ArtifactInfo, sourceMeta("source", "run_with_otto"), "otto")
	}
	pack, err = r.o.Service.o.Proof.RecomputeAndEmit(ctx, pack.ID)
	if err != nil {
		return err
	}
	status, risk := string(pack.Status), int64(pack.RiskScore)
	return r.o.Service.repo.SetFields(ctx, run.ID, Patch{ProofPackID: &pack.ID, ProofStatus: &status, RiskScore: &risk})
}
