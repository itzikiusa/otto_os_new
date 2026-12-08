package product

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"time"
)

// RewriteRequest is a trusted service request, not a public HTTP body. The
// route must authorize the workspace/account and validate cwd before admission.
type RewriteRequest struct {
	Workspace                      workspaces.Workspace
	UserID, StoryID, Provider, CWD string
	Model, Focus                   *string
}

func (r *Runtime) RunRewrite(ctx context.Context, req RewriteRequest) error {
	_, e := completeStudio(ctx, r.tasks, func(work context.Context) (struct{}, error) { r.runRewrite(work, req); return struct{}{}, nil })
	return e
}
func (r *Runtime) runRewrite(ctx context.Context, req RewriteRequest) {
	cwd := SessionCWD(req.CWD, r.options.TempDir)
	story, e := r.options.Service.repo.GetStory(ctx, req.StoryID)
	if e != nil {
		slog.Warn("product rewrite get story", "error", e)
		return
	}
	skill := "rfc-writer"
	if story.SourceKind == "jira" {
		skill = "jira-story-writer"
	}
	id := core.NewID()
	contextPath := filepath.Join(r.options.TempDir, "otto-product-rewrite-"+id+"-context.md")
	md := r.storyContextMD(ctx, req.StoryID, story.Title, req.Focus)
	md = r.appendAnswersAndSummary(ctx, req.StoryID, md)
	if e := os.WriteFile(contextPath, []byte(md), 0644); e != nil {
		slog.Warn("product rewrite write context", "error", e)
	}
	outPath := filepath.Join(r.options.TempDir, "otto-product-rewrite-"+id+".json")
	prompt := AugmentWithOutPath(BuildRewritePrompt(r.skillBody(skill), contextPath), outPath)
	if e := TrustSessionCWD(r.trust, req.Provider, cwd, r.options.TempDir); e != nil {
		slog.Warn("product rewrite pretrust", "error", e)
	}
	result := r.options.Host.RunAgentWithRecovery(ctx, req.Workspace, req.UserID, LensRequest{Provider: req.Provider, Model: req.Model, Work: storyWork(req.StoryID), CWD: cwd, Prompt: prompt, OutPath: outPath, Timeout: 300 * time.Second, Appearance: AnalysisAppearance(req.Provider)})
	r.persistRewriteResult(ctx, req.Workspace.ID, story, skill, result)
}
func (r *Runtime) persistRewriteResult(ctx context.Context, workspace string, story productrepo.ProductStory, skill string, result LensRunResult) {
	var findings RewriteFindings
	ok := false
	if result.Raw != nil {
		findings, ok = extractRewriteFindings(*result.Raw)
	}
	status := "error"
	if ok {
		if _, e := r.options.Service.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "suggested", Title: findings.Title, BodyMD: findings.BodyMarkdown, ChangeNotes: &findings.ChangeNotes, CreatedBy: story.CreatedBy}); e != nil {
			slog.Warn("product rewrite add version", "error", e)
		}
		refined := "refined"
		if _, e := r.options.Service.repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{Stage: &refined}); e != nil {
			slog.Warn("product rewrite stage", "error", e)
		}
		if _, e := r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "rewrite", Kind: "rewrite_suggested", Summary: fmt.Sprintf("Rewrite suggested using skill '%s'; change_notes: %s", skill, findings.ChangeNotes)}); e != nil {
			slog.Warn("product rewrite add event", "error", e)
		}
		status = "done"
	} else {
		reason := "rewrite agent session failed (timeout/exit/start failure)"
		if !result.Errored {
			n := 0
			if result.Raw != nil {
				n = len(*result.Raw)
			}
			reason = fmt.Sprintf("rewrite agent returned unparseable output (len=%d)", n)
		}
		slog.Warn("product rewrite failed", "reason", reason)
		_, _ = r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "rewrite", Kind: "rewrite_error", Summary: reason})
	}
	_, _ = r.options.Host.options.Events.Publish(events.ProductChanged{WorkspaceID: workspace, StoryID: story.ID, Section: "rewrite", Status: status})
}
