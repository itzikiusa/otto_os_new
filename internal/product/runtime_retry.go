package product

import (
	"context"
	"fmt"
	"github.com/google/uuid"
	"os"
	"otto/internal/events"
	"otto/internal/keyedlocks"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"time"
)

type RetryRequest struct {
	Workspace                   workspaces.Workspace
	UserID, AnalysisID, AgentID string
}

func retryModel(model string) *string {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	return &model
}

// retryPath is source confine_join on the host's Unix path grammar. It rejects
// parent components before filepath.Join can erase them; it does not introduce
// symlink resolution or stricter single-component validation than the source.
func retryPath(root, name string) (string, bool) {
	if filepath.IsAbs(name) || strings.ContainsRune(name, 0) {
		return "", false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", false
		}
	}
	return filepath.Join(root, name), true
}
func (r *Runtime) RetryAnalysisAgent(ctx context.Context, req RetryRequest) error {
	_, e := completeStudio(ctx, r.tasks, func(work context.Context) (struct{}, error) {
		owner, e := claimAgentAttempt(req.AgentID)
		if e != nil {
			return struct{}{}, nil
		}
		defer owner.Close()
		r.retryAnalysisAgentOwned(work, req, owner)
		return struct{}{}, nil
	})
	return e
}
func (r *Runtime) retryAnalysisAgentOwned(ctx context.Context, req RetryRequest, _ *keyedlocks.Guard[string]) {
	repo := r.options.Service.repo
	agent, e := repo.GetAnalysisAgent(ctx, req.AgentID)
	if e != nil || agent.AnalysisID != req.AnalysisID {
		return
	}
	fail := func(problem string) { _ = repo.SetAgentStatus(ctx, req.AgentID, "error", nil, &problem, true) }
	analysis, e := repo.GetAnalysis(ctx, req.AnalysisID)
	if e != nil {
		fail("retry: analysis not found")
		return
	}
	story, e := repo.GetStory(ctx, analysis.StoryID)
	if e != nil {
		fail("retry: story not found")
		return
	}
	// Source SetAgentStatus COALESCE retains an old error despite the retry's
	// comment about clearing it; do not silently replace that SQL behavior.
	_ = repo.SetAgentStatus(ctx, req.AgentID, "running", nil, nil, false)
	cwd := r.options.TempDir
	if story.CWD != nil {
		cwd = *story.CWD
	}
	cwd = SessionCWD(cwd, r.options.TempDir)
	_ = r.trust.Ensure(agent.Provider, cwd)
	contextPath, ok := retryPath(r.options.TempDir, "otto-product-"+req.AnalysisID+"-context.md")
	if !ok {
		fail("retry: unsafe analysis id")
		return
	}
	if _, e := os.Stat(contextPath); e != nil {
		_ = os.WriteFile(contextPath, []byte(r.storyContextMD(ctx, story.ID, story.Title, nil)), 0644)
	}
	outPath, ok := retryPath(r.options.TempDir, "otto-product-"+req.AnalysisID+"-retry-"+req.AgentID+"-"+uuid.NewString()+".json")
	if !ok {
		fail("retry: unsafe agent id")
		return
	}
	prompt := AugmentWithOutPath(BuildAnalysisPrompt(r.skillBody(agent.Skill), contextPath, nil), outPath)
	result := r.options.Host.RunAgentWithRecovery(ctx, req.Workspace, req.UserID, LensRequest{Provider: agent.Provider, Model: retryModel(agent.Model), Work: storyWork(story.ID), CWD: cwd, Prompt: prompt, OutPath: outPath, Timeout: 600 * time.Second, AgentID: &req.AgentID, Appearance: AnalysisAppearance(agent.Provider)})
	if result.SessionID != nil {
		_ = repo.SetAgentSession(ctx, req.AgentID, *result.SessionID)
	}
	if !result.Errored && result.Raw != nil {
		if f, ok := extractFindings(*result.Raw); ok {
			raw := findingsJSON(f)
			_ = repo.SetAgentStatus(ctx, req.AgentID, "done", &raw, nil, true)
			return
		}
	}
	if result.Reason != nil && *result.Reason == "superseded" {
		return
	}
	problem := "retry: session produced no output (timeout/exit/start failure)"
	if !result.Errored {
		n := 0
		if result.Raw != nil {
			n = len(*result.Raw)
		}
		problem = fmt.Sprintf("retry: could not parse Findings JSON from agent output (len=%d)", n)
	}
	fail(problem)
	if result.Reason == nil || *result.Reason != "stopped" {
		_, _ = r.options.Host.options.Events.Publish(events.Notice{Level: "warn", Title: "Analysis agent failed: " + agent.Name, Body: problem})
	}
}
