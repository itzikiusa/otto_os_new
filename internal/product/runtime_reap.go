package product

import (
	"context"
	"log/slog"
	"otto/internal/events"
	"otto/internal/workspaces"
	"strings"
)

const InterruptedSummary = "Interrupted by a daemon restart before the summary — re-run the analysis to consolidate."
const maxResumeAttempts int64 = 2

func IsSummarizerAgent(name string) bool { return strings.HasPrefix(name, SummarizerNamePrefix) }

// ReapOrphanedAgentsOnStartup is a boot-only operation, not a periodic sweep.
// It finalizes old analysis rows and registers each real retry with this same
// Runtime before returning; Close owns their cancellation and completion.
func (r *Runtime) ReapOrphanedAgentsOnStartup(ctx context.Context) error {
	_, e := completeStudio(ctx, r.tasks, func(work context.Context) (struct{}, error) { r.reapOrphanedAgents(work); return struct{}{}, nil })
	return e
}
func (r *Runtime) reapOrphanedAgents(ctx context.Context) {
	repo := r.options.Service.repo
	running, e := repo.ListRunningAnalyses(ctx)
	if e != nil {
		slog.Warn("product reaper analyses", "error", e)
	} else {
		for _, a := range running {
			summary := InterruptedSummary
			_ = repo.SetAnalysisStatus(ctx, a.ID, "partial", &summary, true)
		}
	}
	agents, e := repo.ListUnfinishedAgents(ctx)
	if e != nil {
		slog.Warn("product reaper agents", "error", e)
		return
	}
	for _, agent := range agents {
		fail := func(problem string) { _ = repo.SetAgentStatus(ctx, agent.ID, "error", nil, &problem, true) }
		if IsSummarizerAgent(agent.Name) {
			fail("interrupted by daemon restart — re-run the analysis to re-summarize")
			continue
		}
		analysis, e := repo.GetAnalysis(ctx, agent.AnalysisID)
		if e != nil {
			fail("interrupted (restart); analysis gone")
			continue
		}
		story, e := repo.GetStory(ctx, analysis.StoryID)
		if e != nil {
			fail("interrupted (restart); story gone")
			continue
		}
		if agent.ResumeCount >= maxResumeAttempts {
			fail("interrupted by daemon restart — gave up after auto-resumes")
			_, _ = r.options.Host.options.Events.Publish(events.Notice{Level: "warn", Title: "Analysis agent abandoned: " + agent.Name, Body: "Restarted too many times to auto-resume."})
			continue
		}
		ws, e := workspaces.New(r.options.Host.options.Store).Get(ctx, story.WorkspaceID)
		if e != nil {
			slog.Warn("product reaper workspace", "error", e)
			continue
		}
		_ = repo.BumpResumeCount(ctx, agent.ID)
		_, _ = r.options.Host.options.Events.Publish(events.Notice{Level: "info", Title: "Resuming analysis agent: " + agent.Name, Body: "Re-running after a daemon restart."})
		req := RetryRequest{Workspace: ws, UserID: story.CreatedBy, AnalysisID: analysis.ID, AgentID: agent.ID}
		if _, e := startStudio(r.tasks, func(work context.Context) (struct{}, error) {
			guard, e := claimAgentAttempt(req.AgentID)
			if e != nil {
				return struct{}{}, nil
			}
			defer guard.Close()
			r.retryAnalysisAgentOwned(work, req, guard)
			return struct{}{}, nil
		}); e != nil {
			slog.Warn("product reaper retry admission", "error", e)
		}
	}
}
