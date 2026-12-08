package product

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/productrepo"
)

// ProductLens is the source's read-only curated catalog wire shape.
type ProductLens struct {
	Skill       string `json:"skill"`
	Label       string `json:"label"`
	Description string `json:"description"`
	DefaultOn   bool   `json:"default_on"`
}

func AnalysisLenses() []ProductLens {
	return []ProductLens{
		{"po-story-overview", "PO Overview", "Product-owner read: value, clarity, scope, and acceptance-criteria completeness.", true},
		{"story-architecture-overview", "Architecture", "Map the story to the codebase: repos, integration points, data impact, technical risks.", true},
		{"story-clarifying-questions", "Clarifying Questions", "The fewest, sharpest questions that make the story unambiguous.", true},
		{"grill", "Grill", "Adversarial interrogation: scope holes, ambiguities, untestable criteria, hidden dependencies.", false},
	}
}

// SavePlan preserves the latest plan version's title/identity/history. Host
// authorization and workspace membership are checked before this repository seam.
func (s *Service) SavePlan(ctx context.Context, id, body string) error {
	plan, e := s.repo.LatestPlanVersion(ctx, id)
	if e != nil {
		return e
	}
	if plan == nil {
		return core.Error{Kind: core.NotFound, Detail: "no plan version for story"}
	}
	_, e = s.repo.UpdateVersionBody(ctx, plan.ID, plan.Title, body)
	return e
}
func (l *Launcher) SavePlan(ctx context.Context, user identity.User, workspace, id, body string) error {
	if e := l.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return e
	}
	story, e := l.options.Service.repo.GetStory(ctx, id)
	if e != nil {
		return e
	}
	if story.WorkspaceID != workspace {
		return core.Error{Kind: core.NotFound, Detail: "story not found in workspace"}
	}
	return l.options.Service.SavePlan(ctx, id, body)
}
func (l *Launcher) analysisStory(ctx context.Context, user identity.User, aid string) (productrepo.ProductStory, error) {
	a, e := l.options.Service.repo.GetAnalysis(ctx, aid)
	if e != nil {
		return productrepo.ProductStory{}, e
	}
	story, e := l.options.Service.repo.GetStory(ctx, a.StoryID)
	if e != nil {
		return story, e
	}
	return story, l.roles.Check(ctx, user, story.WorkspaceID, auth.Editor)
}

// Retry reserves the same process-wide attempt guard before reading status and
// handing the accepted job to Runtime. Failed admission releases that guard.
func (l *Launcher) RetryAnalysisAgent(ctx context.Context, user identity.User, aid, id string) error {
	story, e := l.analysisStory(ctx, user, aid)
	if e != nil {
		return e
	}
	ws, e := l.workspaces.Get(ctx, story.WorkspaceID)
	if e != nil {
		return e
	}
	owner, e := claimAgentAttempt(id)
	if e != nil {
		return e
	}
	handedOff := false
	defer func() {
		if !handedOff {
			owner.Close()
		}
	}()
	row, e := l.options.Service.repo.GetAnalysisAgent(ctx, id)
	if e != nil {
		return e
	}
	if row.AnalysisID != aid {
		return core.Error{Kind: core.NotFound, Detail: "analysis agent " + id}
	}
	if IsSummarizerAgent(row.Name) {
		return invalid("the summarizer can't be retried on its own — re-run the analysis")
	}
	switch row.Status {
	case "running", "waiting", "pending":
		return core.Error{Kind: core.Conflict, Detail: "stop the active analysis agent before retrying"}
	}
	_, e = startStudio(l.options.Runtime.tasks, func(work context.Context) (struct{}, error) {
		defer owner.Close()
		l.options.Runtime.retryAnalysisAgentOwned(auth.CarryRequestCredential(ctx, work), RetryRequest{Workspace: ws, UserID: user.ID, AnalysisID: aid, AgentID: id}, owner)
		return struct{}{}, nil
	})
	handedOff = e == nil
	return e
}
func (l *Launcher) StopAnalysisAgent(ctx context.Context, user identity.User, aid, id string) error {
	if _, e := l.analysisStory(ctx, user, aid); e != nil {
		return e
	}
	repo := l.options.Service.repo
	row, e := repo.GetAnalysisAgent(ctx, id)
	if e != nil {
		return e
	}
	if row.AnalysisID != aid {
		return core.Error{Kind: core.NotFound, Detail: "analysis agent " + id}
	}
	host := l.options.Runtime.options.Host
	host.AgentCancels().Signal(id)
	interrupt := func(work context.Context) {
		if current, e := repo.GetAnalysisAgent(work, id); e == nil && current.SessionID != nil {
			_ = host.options.Manager.KillSession(work, *current.SessionID)
		}
	}
	owner, e := stopAgentAttempt(ctx, host.AgentCancels(), id, interrupt)
	if e != nil {
		return e
	}
	defer owner.Close()
	row, e = repo.GetAnalysisAgent(ctx, id)
	if e != nil {
		return e
	}
	if row.SessionID != nil {
		_ = host.options.Manager.KillSession(ctx, *row.SessionID)
	}
	message := "stopped by user"
	_ = repo.SetAgentStatus(ctx, id, "error", nil, &message, true)
	return nil
}

// Approval preserves the source's independent SQL writes then detached genuine
// improvement. The existing Runtime owns this worker through cancellation/join;
// the passed Engine is borrowed and must outlive Runtime.Close.
func (l *Launcher) ApproveTestcaseRun(ctx context.Context, user identity.User, id string, engine *improve.Engine) (productrepo.ProductTestcaseRun, error) {
	var zero productrepo.ProductTestcaseRun
	if !l.UsesImprovement(engine) {
		return zero, errors.New("Product approval requires actual same-store improvement engine")
	}
	repo := l.options.Service.repo
	run, e := repo.GetTestcaseRun(ctx, id)
	if e != nil {
		return zero, e
	}
	story, e := repo.GetStory(ctx, run.StoryID)
	if e != nil {
		return zero, e
	}
	if e = l.roles.Check(ctx, user, story.WorkspaceID, auth.Editor); e != nil {
		return zero, e
	}
	if e = repo.ApproveRunTestcases(ctx, id); e != nil {
		return zero, e
	}
	status := "approved"
	if _, e = repo.SetTestcaseRun(ctx, id, &status, nil, nil); e != nil {
		return zero, e
	}
	cases, e := repo.ListTestcases(ctx, id)
	if e != nil {
		return zero, e
	}
	narrative := BuildImproveNarrativeFromTests(story, cases)
	if _, e = startStudio(l.options.Runtime.tasks, func(work context.Context) (struct{}, error) {
		_, err := engine.RunForNarrative(auth.CarryRequestCredential(ctx, work), story.WorkspaceID, "test-cases", narrative, []string{"story-test-cases"}, improve.TriggerManual)
		if err != nil {
			slog.Warn("test-case skill improvement failed", "error", err)
		}
		return struct{}{}, err
	}); e != nil {
		return zero, e
	}
	return repo.GetTestcaseRun(ctx, id)
}

// UsesImprovement checks the actual selected SQL and event authorities. A matching
// database cannot substitute for the shared bus carrying approval run/edit events.
func (l *Launcher) UsesImprovement(engine *improve.Engine) bool {
	return l != nil && l.options.Runtime != nil && l.options.Runtime.options.Host != nil && engine.UsesStore(l.options.Store) && engine.UsesEvents(l.options.Runtime.options.Host.options.Events)
}
