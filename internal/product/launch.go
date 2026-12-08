package product

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
	"strings"
)

type RewriteLaunchRequest struct{ Provider, Model, CWD, Focus *string }
type PlanLaunchRequest struct {
	Provider           *string
	Providers          []string
	SummarizerProvider *string
	Interactive        *bool
	Model, CWD, Focus  *string
}
type AnalyzeLaunchRequest struct {
	Agents                         []AnalyzeAgentRequest
	SummarizerProvider, CWD, Focus *string
}
type LauncherOptions struct {
	SessionTempDir *string
	Store          *state.Store
	Service        *Service
	Runtime        *Runtime
	Budgets        *budget.Service
	Home, TempDir  string
}
type Launcher struct {
	options    LauncherOptions
	roles      *access.RoleChecker
	workspaces *workspaces.Repo
	settings   *settings.SettingsRepo
}

func NewLauncher(o LauncherOptions) (*Launcher, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Service == nil || !o.Service.repo.UsesStore(o.Store) || o.Runtime == nil || o.Runtime.options.Service != o.Service || !o.Budgets.UsesStore(o.Store) || o.Home != o.Runtime.options.Home || o.TempDir != o.Runtime.options.TempDir {
		return nil, errors.New("Product launcher requires actual same service/runtime/store/budget and captured roots")
	}
	if o.SessionTempDir != nil {
		captured := *o.SessionTempDir
		o.SessionTempDir = &captured
	}
	return &Launcher{o, access.NewRoleChecker(o.Store), workspaces.New(o.Store), settings.New(o.Store)}, nil
}
func (l *Launcher) UsesService(s *Service) bool {
	return l != nil && s != nil && l.options.Service == s
}
func (l *Launcher) story(ctx context.Context, user identity.User, workspace, id, label string) (productrepo.ProductStory, error) {
	if e := l.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return productrepo.ProductStory{}, e
	}
	story, e := l.options.Service.repo.GetStory(ctx, id)
	if e != nil {
		return story, e
	}
	if story.WorkspaceID != workspace {
		return story, core.Error{Kind: core.NotFound, Detail: "story not found in workspace"}
	}
	verdict := l.options.Budgets.CheckBudget(ctx, workspace, "")
	if verdict.Blocked {
		reason := "cap reached"
		if verdict.Reason != nil {
			reason = *verdict.Reason
		}
		return story, invalid("Budget exceeded — " + label + " blocked: " + reason)
	}
	return story, nil
}

// Source launchers intentionally use the pure default resolver rather than
// filtering candidates through the enabled registry. The actual manager rejects
// an unavailable provider during the subsequently owned session creation.
func (l *Launcher) defaultProvider(ctx context.Context, ws workspaces.Workspace) string {
	global := ""
	if raw, e := l.settings.Get(ctx, "default_provider"); e == nil && raw != nil {
		_ = json.Unmarshal(raw, &global)
	}
	return meta.ResolveProvider([]string{meta.WorkspaceDefault(ws.Settings), global})
}
func (l *Launcher) cwd(request, stored *string, ws workspaces.Workspace) (string, error) {
	if request != nil && strings.TrimSpace(*request) != "" {
		return ValidateAgentCWD(*request, &ws.RootPath, l.options.Home, l.options.TempDir)
	}
	if stored != nil && strings.TrimSpace(*stored) != "" {
		if path, e := ValidateAgentCWD(*stored, &ws.RootPath, l.options.Home, l.options.TempDir); e == nil {
			return path, nil
		}
		slog.Warn("product: stored story cwd rejected; using a temp dir")
	}
	return l.options.TempDir, nil
}
func (l *Launcher) Rewrite(ctx context.Context, user identity.User, workspace, id string, req RewriteLaunchRequest) error {
	return l.launchWriter(ctx, user, workspace, id, req, false)
}
func (l *Launcher) GenerateTests(ctx context.Context, user identity.User, workspace, id string, req RewriteLaunchRequest) error {
	return l.launchWriter(ctx, user, workspace, id, req, true)
}
func (l *Launcher) launchWriter(ctx context.Context, user identity.User, workspace, id string, req RewriteLaunchRequest, tests bool) error {
	label := "rewrite"
	if tests {
		label = "test generation"
	}
	story, e := l.story(ctx, user, workspace, id, label)
	if e != nil {
		return e
	}
	ws, e := l.workspaces.Get(ctx, workspace)
	if e != nil {
		return e
	}
	provider := l.defaultProvider(ctx, ws)
	if req.Provider != nil {
		provider = *req.Provider
	}
	cwd, e := l.cwd(req.CWD, story.CWD, ws)
	if e != nil {
		return e
	}
	run := RewriteRequest{Workspace: ws, UserID: user.ID, StoryID: id, Provider: provider, CWD: cwd, Model: req.Model, Focus: req.Focus}
	l.options.Runtime.ScheduleScratchSweep()
	if tests {
		return l.options.Runtime.StartGenerateTests(ctx, TestGenerationRequest(run))
	}
	return l.options.Runtime.StartRewrite(ctx, run)
}
func (l *Launcher) GeneratePlan(ctx context.Context, user identity.User, workspace, id string, req PlanLaunchRequest) error {
	story, e := l.story(ctx, user, workspace, id, "plan generation")
	if e != nil {
		return e
	}
	ws, e := l.workspaces.Get(ctx, workspace)
	if e != nil {
		return e
	}
	providers, summary := PlanProviders(req.Providers, req.Provider, req.SummarizerProvider, l.defaultProvider(ctx, ws))
	cwd, e := l.cwd(req.CWD, story.CWD, ws)
	if e != nil {
		return e
	}
	interactive := req.Interactive != nil && *req.Interactive
	l.options.Runtime.ScheduleScratchSweep()
	return l.options.Runtime.StartGeneratePlan(ctx, PlanRequest{Workspace: ws, UserID: user.ID, StoryID: id, Providers: providers, SummarizerProvider: summary, Interactive: interactive, Model: req.Model, CWD: cwd, Focus: req.Focus})
}
func (l *Launcher) Analyze(ctx context.Context, user identity.User, workspace, id string, req AnalyzeLaunchRequest) (productrepo.ProductAnalysis, error) {
	var zero productrepo.ProductAnalysis
	story, e := l.story(ctx, user, workspace, id, "analysis")
	if e != nil {
		return zero, e
	}
	if e = ValidateAnalysisFanout(req.Agents); e != nil {
		return zero, e
	}
	guard, e := analysisStartLocks.Lock(ctx, id)
	if e != nil {
		return zero, e
	}
	defer guard.Close()
	analyses, e := l.options.Service.repo.ListAnalyses(ctx, id)
	if e != nil {
		return zero, e
	}
	for _, a := range analyses {
		if a.Status == "running" {
			return zero, core.Error{Kind: core.Conflict, Detail: "an analysis is already running for this story"}
		}
	}
	ws, e := l.workspaces.Get(ctx, workspace)
	if e != nil {
		return zero, e
	}
	provider := l.defaultProvider(ctx, ws)
	summary := provider
	if req.SummarizerProvider != nil && strings.TrimSpace(*req.SummarizerProvider) != "" {
		summary = *req.SummarizerProvider
	}
	cwd, e := l.cwd(req.CWD, story.CWD, ws)
	if e != nil {
		return zero, e
	}
	source, e := l.options.Service.repo.LatestSourceVersion(ctx, id)
	if e != nil {
		return zero, e
	}
	var sourceID *string
	if source != nil {
		sourceID = &source.ID
	}
	analysis, e := l.options.Service.repo.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: id, SourceVersionID: sourceID, Status: "running", CreatedBy: user.ID})
	if e != nil {
		return zero, e
	}
	l.options.Runtime.ScheduleScratchSweep()
	e = l.options.Runtime.StartAnalysis(ctx, AnalysisRequest{Workspace: ws, UserID: user.ID, StoryID: id, AnalysisID: analysis.ID, Specs: AnalysisSpecs(req.Agents, provider), SummarizerProvider: summary, CWD: cwd, Focus: req.Focus})
	if e != nil {
		return zero, e
	}
	return analysis, nil
}
