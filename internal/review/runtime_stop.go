package review

import (
	"context"
	"fmt"
	"otto/internal/core"
)

func AgentRetryable(status string) bool {
	return status == "done" || status == "error" || status == "skipped"
}
func AgentRetryBlock(review ReviewStatus, index uint64, status string) *string {
	if !AgentRetryable(status) {
		s := fmt.Sprintf("agent %d is still %s — stop it before retrying", index, status)
		return &s
	}
	if review == ReviewRunning {
		s := "the review is still running — retry this agent once the review has finished"
		return &s
	}
	return nil
}
func AgentStopBlock(review ReviewStatus, status string, flagLive bool) *string {
	if status == "running" || status == "waiting" || status == "pending" && !flagLive && review != ReviewRunning {
		return nil
	}
	s := fmt.Sprintf("agent is %s — only a running or waiting agent can be stopped", status)
	return &s
}

// StopAgent is the trusted, source per-reviewer stop. HTTP provides caller
// workspace authority. The trailing summarizer has no recovery flag of its own.
func (r *Runtime) StopAgent(ctx context.Context, id string, index uint64) (Review, error) {
	if e := r.admit(); e != nil {
		return Review{}, e
	}
	defer r.tasks.Done()
	row, e := r.o.Reviews.GetReview(ctx, id)
	if e != nil {
		return row, e
	}
	repo, e := r.gitHost.GetRepo(ctx, row.RepoID)
	if e != nil {
		return row, e
	}
	if index >= uint64(len(row.Agents)) {
		return row, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("no review agent at index %d", index)}
	}
	if index == uint64(len(row.Agents)-1) {
		return row, core.Error{Kind: core.Conflict, Detail: "the summarizer cannot be stopped"}
	}
	if reason := AgentStopBlock(row.Status, row.Agents[index].Status, r.agentRegistered(id, index)); reason != nil {
		return row, core.Error{Kind: core.Conflict, Detail: *reason}
	}
	r.signal(id, &index)
	agent := row.Agents[index]
	if agent.SessionID != nil {
		_ = r.o.Manager.KillSession(ctx, *agent.SessionID)
	}
	agent.Status = "error"
	agent.Note = "stopped by user"
	_ = r.o.Reviews.SetAgentAt(ctx, id, index, agent)
	r.emit(repo.WorkspaceID, id, nil, string(ReviewRunning))
	return r.o.Reviews.GetReview(ctx, id)
}
